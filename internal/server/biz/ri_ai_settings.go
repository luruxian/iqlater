// 职责: 各公司 AI 分析设置的存取：默认值、校验、公司管理员视图，以及保存时的渠道检查。
// 关联文件:
//   internal/server/biz/ri_ai_types.go
//   internal/server/biz/ri_ai_advisor.go
//   internal/server/biz/ai_advisor_channels.go
//   internal/server/biz/ai_advisor_cost.go
//   internal/scopes/platform.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md
//   .agents/rules/logging.md
// 注意事项:
//   设置按公司存在系统表里，读写都绕过系统设置权限，调用前必须先通过 RequireCompanyAdmin。
//   渠道失效后仍允许只做停用；其他保存都要求渠道和模型当前可用。

package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/scopes"
)

// riAISettingsKey is the system key of one company's JSON-encoded advisor settings.
func riAISettingsKey(companyID int) string { return fmt.Sprintf("ai_advisor:company:%d", companyID) }

const (
	riAIMinInputBudget = 6000
	riAIMaxSuffix      = 1500
)

// riAISettings is the stored form.
type riAISettings struct {
	Enabled            bool   `json:"enabled"`
	ChannelID          int    `json:"channel_id"`
	Model              string `json:"model"`
	ContextWindow      int    `json:"context_window"`
	MaxOutputTokens    int    `json:"max_output_tokens"`
	InputBudgetPercent int    `json:"input_budget_percent"`
	TimeoutSeconds     int    `json:"timeout_seconds"`
	Concurrency        int    `json:"concurrency"`
	MinRequests        int    `json:"min_requests"`
	MinInputTokens     int    `json:"min_input_tokens"`
	RegenerateMinutes  int    `json:"regenerate_minutes"`
	SendNames          bool   `json:"send_names"`
	PromptSuffix       string `json:"prompt_suffix"`
}

func defaultRIAISettings() riAISettings {
	return riAISettings{
		MaxOutputTokens:    2500,
		InputBudgetPercent: 55,
		TimeoutSeconds:     90,
		Concurrency:        2,
		MinRequests:        3,
		MinInputTokens:     50000,
		RegenerateMinutes:  10,
		SendNames:          true,
	}
}

// configured reports whether every field needed to call the model is present.
func (c riAISettings) configured() bool {
	return c.ChannelID > 0 && c.Model != "" && c.ContextWindow > 0
}

// inputBudget is the token budget left for the digest after the fixed prompt and the reserved output.
func (c riAISettings) inputBudget() int {
	return c.ContextWindow*c.InputBudgetPercent/100 - riAIPromptTokens(c.PromptSuffix) - c.MaxOutputTokens
}

func riAIHasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return true
		}
	}

	return false
}

func riAIRange(name string, v, lo, hi int) error {
	if v < lo || v > hi {
		return fmt.Errorf("%s must be between %d and %d", name, lo, hi)
	}

	return nil
}

// riAIValidate checks field ranges only; riAIValidateEnabled adds the cross-field rules for enabling.
func riAIValidate(c *riAISettings) error {
	c.Model = strings.TrimSpace(c.Model)
	if len([]rune(c.Model)) > 100 || riAIHasControl(c.Model) || strings.ContainsAny(c.Model, " \t") {
		return errors.New("model must be at most 100 characters without spaces or control characters")
	}

	if c.ContextWindow != 0 {
		if err := riAIRange("context window", c.ContextWindow, 8192, 2_000_000); err != nil {
			return err
		}
	}

	checks := []struct {
		name   string
		v      int
		lo, hi int
	}{
		{"max output tokens", c.MaxOutputTokens, 256, 16000},
		{"input budget percent", c.InputBudgetPercent, 20, 80},
		{"timeout seconds", c.TimeoutSeconds, 10, 300},
		{"concurrency", c.Concurrency, 1, 8},
		{"minimum requests", c.MinRequests, 1, 1000},
		{"minimum input tokens", c.MinInputTokens, 0, 1_000_000_000},
		{"regenerate minutes", c.RegenerateMinutes, 1, 1440},
	}
	for _, x := range checks {
		if err := riAIRange(x.name, x.v, x.lo, x.hi); err != nil {
			return err
		}
	}

	if c.ContextWindow > 0 && c.MaxOutputTokens >= c.ContextWindow/2 {
		return errors.New("max output tokens must be less than half of the context window")
	}

	if len([]rune(c.PromptSuffix)) > riAIMaxSuffix || strings.ContainsFunc(c.PromptSuffix, func(r rune) bool {
		return (unicode.IsControl(r) && r != '\n') || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029'
	}) {
		return fmt.Errorf("prompt suffix must be at most %d characters without control characters", riAIMaxSuffix)
	}

	return nil
}

func riAIValidateEnabled(c riAISettings) error {
	switch {
	case c.ChannelID == 0:
		return errors.New("a channel is required before enabling")
	case c.Model == "":
		return errors.New("a model is required before enabling")
	case c.ContextWindow == 0:
		return errors.New("the context window must be configured before enabling")
	}

	if budget := c.inputBudget(); budget < riAIMinInputBudget {
		return fmt.Errorf("the usable input budget is %d tokens after the prompt and reserved output, but at least %d are required; raise the context window or input budget percent, or lower max output tokens", budget, riAIMinInputBudget)
	}

	return nil
}

// riAISettingsStore abstracts the system table so tests need no database.
type riAISettingsStore interface {
	load(ctx context.Context, companyID int) (string, bool, error)
	save(ctx context.Context, companyID int, value string) error
}

type riAISystemStore struct{ system *SystemService }

func (st riAISystemStore) load(ctx context.Context, companyID int) (string, bool, error) {
	if st.system == nil {
		return "", false, nil
	}

	value, err := st.system.getSystemValue(ctx, riAISettingsKey(companyID))
	if err != nil {
		if ent.IsNotFound(err) {
			return "", false, nil
		}

		return "", false, err
	}

	return value, true, nil
}

func (st riAISystemStore) save(ctx context.Context, companyID int, value string) error {
	if st.system == nil {
		return errors.New("settings storage is unavailable")
	}

	// The caller has authorized the company administrator, who holds no system scope.
	return authz.RunWithSystemBypassVoid(ctx, "ai-advisor-settings-write", func(ctx context.Context) error {
		return st.system.setSystemValue(ctx, riAISettingsKey(companyID), value)
	})
}

// aiSettings loads a company's stored settings over the defaults. Host read: callers authorize at their own boundary.
func (s *RoundInsightService) aiSettings(ctx context.Context, companyID int) (riAISettings, error) {
	cfg := defaultRIAISettings()
	if s.aiStore == nil {
		return cfg, nil
	}

	raw, ok, err := s.aiStore.load(ctx, companyID)
	if err != nil {
		return cfg, errors.New("failed to load AI advisor settings")
	}

	if ok && raw != "" {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return defaultRIAISettings(), errors.New("failed to parse AI advisor settings")
		}
	}

	return cfg, nil
}

// riAIChannelProblemText explains a channel problem code to the administrator.
var riAIChannelProblemText = map[string]string{
	AIAdvisorProblemChannelMissing:  "the selected channel does not exist",
	AIAdvisorProblemChannelDisabled: "the selected channel is disabled",
	AIAdvisorProblemModelMissing:    "the selected channel does not offer this model",
}

// aiChannelProblem returns why the configured channel cannot serve the configured model, or "" when it can.
func (s *RoundInsightService) aiChannelProblem(ctx context.Context, companyID int, cfg riAISettings) (string, error) {
	if cfg.ChannelID == 0 {
		return "", nil
	}

	if s.aiChannels == nil {
		return "", errors.New("channels are unavailable")
	}

	return s.aiChannels.AdvisorChannelProblem(ctx, companyID, cfg.ChannelID, cfg.Model)
}

// AIAdvisorSettings returns the settings of the current company. Company admin only.
func (s *RoundInsightService) AIAdvisorSettings(ctx context.Context) (*AIAdvisorSettings, error) {
	companyID, err := scopes.RequireCompanyAdmin(ctx)
	if err != nil {
		return nil, err
	}

	cfg, err := s.aiSettings(ctx, companyID)
	if err != nil {
		return nil, err
	}

	problem, err := s.aiChannelProblem(ctx, companyID, cfg)
	if err != nil {
		return nil, err
	}

	st := s.aiState(companyID)

	today, last30, err := s.advisorCosts(ctx, companyID, st.now(), st.location())
	if err != nil {
		return nil, err
	}

	view := &AIAdvisorSettings{
		Enabled:            cfg.Enabled,
		Model:              cfg.Model,
		Problem:            problem,
		ContextWindow:      cfg.ContextWindow,
		MaxOutputTokens:    cfg.MaxOutputTokens,
		InputBudgetPercent: cfg.InputBudgetPercent,
		TimeoutSeconds:     cfg.TimeoutSeconds,
		Concurrency:        cfg.Concurrency,
		MinRequests:        cfg.MinRequests,
		MinInputTokens:     cfg.MinInputTokens,
		RegenerateMinutes:  cfg.RegenerateMinutes,
		SendNames:          cfg.SendNames,
		PromptSuffix:       cfg.PromptSuffix,
		Usage:              st.usageView(s.index),
		CostToday:          today,
		CostLast30Days:     last30,
	}
	if cfg.ChannelID > 0 {
		view.ChannelID = &objects.GUID{Type: ent.TypeChannel, ID: cfg.ChannelID}
	}

	return view, nil
}

// AIAdvisorChannels lists the channels and models the current company can choose from. Company admin only.
func (s *RoundInsightService) AIAdvisorChannels(ctx context.Context) ([]AIAdvisorChannelOption, error) {
	companyID, err := scopes.RequireCompanyAdmin(ctx)
	if err != nil {
		return nil, err
	}

	if s.aiChannels == nil {
		return nil, errors.New("channels are unavailable")
	}

	return s.aiChannels.AdvisorChannelOptions(ctx, companyID)
}

// SetAIAdvisorSettings merges the set fields into the settings of the current company, validates and saves them.
func (s *RoundInsightService) SetAIAdvisorSettings(ctx context.Context, in UpdateAIAdvisorSettingsInput) error {
	companyID, err := scopes.RequireCompanyAdmin(ctx)
	if err != nil {
		return err
	}

	st := s.aiState(companyID)
	st.settingsMu.Lock()
	defer st.settingsMu.Unlock()

	cfg, err := s.aiSettings(ctx, companyID)
	if err != nil {
		return err
	}

	setInt := func(dst *int, v *int) {
		if v != nil {
			*dst = *v
		}
	}
	setBool := func(dst *bool, v *bool) {
		if v != nil {
			*dst = *v
		}
	}

	setBool(&cfg.Enabled, in.Enabled)
	setBool(&cfg.SendNames, in.SendNames)
	setInt(&cfg.ContextWindow, in.ContextWindow)
	setInt(&cfg.MaxOutputTokens, in.MaxOutputTokens)
	setInt(&cfg.InputBudgetPercent, in.InputBudgetPercent)
	setInt(&cfg.TimeoutSeconds, in.TimeoutSeconds)
	setInt(&cfg.Concurrency, in.Concurrency)
	setInt(&cfg.MinRequests, in.MinRequests)
	setInt(&cfg.MinInputTokens, in.MinInputTokens)
	setInt(&cfg.RegenerateMinutes, in.RegenerateMinutes)

	previous := cfg

	if in.ChannelID != nil {
		if in.ChannelID.Type != ent.TypeChannel || in.ChannelID.ID <= 0 {
			return errors.New("invalid channel")
		}

		cfg.ChannelID = in.ChannelID.ID
	}

	if in.Model != nil {
		cfg.Model = *in.Model
	}

	if in.PromptSuffix != nil {
		cfg.PromptSuffix = strings.TrimSpace(*in.PromptSuffix)
	}

	if err := riAIValidate(&cfg); err != nil {
		return err
	}

	if cfg.Enabled {
		if err := riAIValidateEnabled(cfg); err != nil {
			return err
		}
	}

	// A channel that broke after it was chosen must not block switching the advisor off.
	if cfg.Enabled || cfg.ChannelID != previous.ChannelID || cfg.Model != previous.Model {
		problem, err := s.aiChannelProblem(ctx, companyID, cfg)
		if err != nil {
			return err
		}

		if problem != "" {
			return errors.New(riAIChannelProblemText[problem])
		}
	}

	raw, err := json.Marshal(cfg)
	if err != nil {
		return errors.New("failed to encode AI advisor settings")
	}

	if s.aiStore == nil {
		return errors.New("settings storage is unavailable")
	}

	if err := s.aiStore.save(ctx, companyID, string(raw)); err != nil {
		return errors.New("failed to save AI advisor settings")
	}

	st.settingsChanged()

	// Until the transaction commits, other requests still load the old settings and may cache results made with them.
	if ent.TxFromContext(ctx) != nil {
		runAfterCommit(ctx, func(context.Context) { st.settingsChanged() })
	}

	return nil
}
