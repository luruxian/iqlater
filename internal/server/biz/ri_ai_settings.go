// 职责: 平台自有 AI 分析的设置存取：默认值、校验、密钥加密存放、管理员视图，以及防 SSRF 的地址检查。
// 关联文件:
//   internal/server/biz/ri_ai_types.go
//   internal/server/biz/ri_ai_advisor.go
//   internal/server/biz/ri_ai_client.go
//   internal/server/biz/ri_disk_index.go
//   internal/server/biz/thread_consumption_settings.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md
//   .agents/rules/logging.md
// 注意事项:
//   API 密钥只以 riDiskIndex.seal 加密后的 base64 存入同一份 JSON，读视图只给 HasAPIKey，错误与日志里也不得出现密钥。
//   没有私有目录（s.index == nil）时拒绝保存密钥；变更上游地址时须同时更换或清除原密钥。
//   riAIAllowLocalEndpoints 仅供包内测试放开 https 与内网地址限制，不对外暴露；真实拨号时 riAIControl 还会再检查一次，防 DNS 重绑定。

package biz

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/scopes"
)

// riAISettingsKey is the system key of one company's JSON-encoded advisor settings.
func riAISettingsKey(companyID int) string { return fmt.Sprintf("ai_advisor:company:%d", companyID) }

// riAICompany returns the company on the context, whose advisor an administrator manages.
func riAICompany(ctx context.Context) (int, error) {
	companyID, ok := contexts.GetCompanyID(ctx)
	if !ok || companyID <= 0 {
		return 0, errors.New("company is required")
	}

	return companyID, nil
}

const (
	riAIKeyAAD         = "platform-ai-key"
	riAIMinInputBudget = 6000
	riAIMaxSuffix      = 1500
)

// riAISettings is the stored form. APIKeySealed is the base64 of riDiskIndex.seal(riAIKeyAAD, key).
type riAISettings struct {
	Enabled            bool   `json:"enabled"`
	BaseURL            string `json:"base_url"`
	Model              string `json:"model"`
	APIKeySealed       string `json:"api_key_sealed,omitempty"`
	ContextWindow      int    `json:"context_window"`
	MaxOutputTokens    int    `json:"max_output_tokens"`
	InputBudgetPercent int    `json:"input_budget_percent"`
	TimeoutSeconds     int    `json:"timeout_seconds"`
	Concurrency        int    `json:"concurrency"`
	DailyCallLimit     int    `json:"daily_call_limit"`
	DailyTokenLimit    int    `json:"daily_token_limit"`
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
		DailyCallLimit:     500,
		DailyTokenLimit:    5_000_000,
		MinRequests:        3,
		MinInputTokens:     50000,
		RegenerateMinutes:  10,
		SendNames:          true,
	}
}

// configured reports whether every field needed to call the model is present.
func (c riAISettings) configured() bool {
	return c.APIKeySealed != "" && c.BaseURL != "" && c.Model != "" && c.ContextWindow > 0
}

// inputBudget is the token budget left for the digest after the fixed prompt and the reserved output.
func (c riAISettings) inputBudget() int {
	return c.ContextWindow*c.InputBudgetPercent/100 - riAIPromptTokens(c.PromptSuffix) - c.MaxOutputTokens
}

// riAIAllowLocalEndpoints lets in-package tests use http and loopback servers. Never set in production code.
var riAIAllowLocalEndpoints atomic.Bool

// riAILookupIP resolves a host for the SSRF check; tests replace it.
var riAILookupIP = func(ctx context.Context, host string) ([]net.IP, error) {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}

	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		ips = append(ips, a.IP)
	}

	return ips, nil
}

var riAIBlockedNets = func() []*net.IPNet {
	var nets []*net.IPNet

	// 198.18.0.0/15 is deliberately not listed: it is the benchmarking range that fake-IP transparent
	// proxies map domain names into, and no internal service is placed there.
	for _, c := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "240.0.0.0/4", "64:ff9b::/96", "2002::/16"} {
		_, n, err := net.ParseCIDR(c)
		if err == nil {
			nets = append(nets, n)
		}
	}

	return nets
}()

// riAIBlockedIP reports addresses the platform model client must never connect to.
func riAIBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}

	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}

	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}

	for _, n := range riAIBlockedNets {
		if n.Contains(ip) {
			return true
		}
	}

	return false
}

// riAIControl runs on every outgoing connection, after DNS resolution.
func riAIControl(_, address string, _ syscall.RawConn) error {
	if riAIAllowLocalEndpoints.Load() {
		return nil
	}

	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return errors.New("blocked address")
	}

	if riAIBlockedIP(net.ParseIP(host)) {
		return errors.New("blocked address")
	}

	return nil
}

var riAIBlockedHostSuffixes = []string{".localhost", ".local", ".internal", ".localdomain", ".lan", ".home.arpa"}

// riAIValidateBaseURL returns the normalized base URL or a clear English error.
func riAIValidateBaseURL(ctx context.Context, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 300 {
		return "", errors.New("base URL must be between 1 and 300 characters")
	}

	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return "", errors.New("base URL is not a valid URL")
	}

	relax := riAIAllowLocalEndpoints.Load()
	if u.Scheme != "https" && !(relax && u.Scheme == "http") {
		return "", errors.New("base URL must use https")
	}

	if u.User != nil || strings.ContainsAny(raw, "?# \t\r\n") {
		return "", errors.New("base URL must not contain credentials, a query string or a fragment")
	}

	if !relax {
		if err := riAICheckHost(ctx, u.Hostname()); err != nil {
			return "", err
		}
	}

	return strings.TrimRight(u.String(), "/"), nil
}

func riAICheckHost(ctx context.Context, host string) error {
	errBlocked := errors.New("base URL must not point to a private, loopback or link-local address")

	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if strings.Contains(host, "%") {
		return errBlocked
	}

	if host == "localhost" || host == "metadata" {
		return errBlocked
	}

	for _, suffix := range riAIBlockedHostSuffixes {
		if strings.HasSuffix(host, suffix) {
			return errBlocked
		}
	}

	if ip := net.ParseIP(host); ip != nil {
		if riAIBlockedIP(ip) {
			return errBlocked
		}

		return nil
	}

	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	ips, err := riAILookupIP(lookupCtx, host)
	if err != nil || len(ips) == 0 {
		return errors.New("base URL host cannot be resolved")
	}

	for _, ip := range ips {
		if riAIBlockedIP(ip) {
			return errBlocked
		}
	}

	return nil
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
func riAIValidate(ctx context.Context, c *riAISettings) error {
	if c.BaseURL != "" {
		normalized, err := riAIValidateBaseURL(ctx, c.BaseURL)
		if err != nil {
			return err
		}

		c.BaseURL = normalized
	}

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
		{"daily call limit", c.DailyCallLimit, 1, 100000},
		{"daily token limit", c.DailyTokenLimit, 100000, 1_000_000_000},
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
	case c.APIKeySealed == "":
		return errors.New("an API key is required before enabling")
	case c.BaseURL == "":
		return errors.New("a base URL is required before enabling")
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
		return cfg, errors.New("failed to load platform AI settings")
	}

	if ok && raw != "" {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return defaultRIAISettings(), errors.New("failed to parse platform AI settings")
		}
	}

	return cfg, nil
}

// aiKey decrypts the stored API key. The result must never be logged or returned to callers.
func (s *RoundInsightService) aiKey(cfg riAISettings) (string, error) {
	if cfg.APIKeySealed == "" || s.index == nil {
		return "", errors.New("api key unavailable")
	}

	sealed, err := base64.StdEncoding.DecodeString(cfg.APIKeySealed)
	if err != nil {
		return "", errors.New("api key unavailable")
	}

	plain, err := s.index.open(riAIKeyAAD, sealed)
	if err != nil || len(plain) == 0 {
		return "", errors.New("api key unavailable")
	}

	return string(plain), nil
}

// PlatformAIAdvisorSettings returns the admin view of the settings. The API key is never included.
func (s *RoundInsightService) PlatformAIAdvisorSettings(ctx context.Context) (*PlatformAIAdvisorSettings, error) {
	if err := scopes.RequirePlatformAdmin(ctx); err != nil {
		return nil, err
	}

	companyID, err := riAICompany(ctx)
	if err != nil {
		return nil, err
	}

	cfg, err := s.aiSettings(ctx, companyID)
	if err != nil {
		return nil, err
	}

	return &PlatformAIAdvisorSettings{
		Enabled:            cfg.Enabled,
		BaseURL:            cfg.BaseURL,
		Model:              cfg.Model,
		HasAPIKey:          cfg.APIKeySealed != "",
		KeyStorageReady:    s.index != nil,
		ContextWindow:      cfg.ContextWindow,
		MaxOutputTokens:    cfg.MaxOutputTokens,
		InputBudgetPercent: cfg.InputBudgetPercent,
		TimeoutSeconds:     cfg.TimeoutSeconds,
		Concurrency:        cfg.Concurrency,
		DailyCallLimit:     cfg.DailyCallLimit,
		DailyTokenLimit:    cfg.DailyTokenLimit,
		MinRequests:        cfg.MinRequests,
		MinInputTokens:     cfg.MinInputTokens,
		RegenerateMinutes:  cfg.RegenerateMinutes,
		SendNames:          cfg.SendNames,
		PromptSuffix:       cfg.PromptSuffix,
		Usage:              s.aiState(companyID).usageView(s.index, time.Now()),
	}, nil
}

// SetPlatformAIAdvisorSettings merges the set fields into the stored settings, validates and saves them.
func (s *RoundInsightService) SetPlatformAIAdvisorSettings(ctx context.Context, in UpdatePlatformAIAdvisorSettingsInput) error {
	if err := scopes.RequirePlatformAdmin(ctx); err != nil {
		return err
	}

	companyID, err := riAICompany(ctx)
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
	setInt(&cfg.DailyCallLimit, in.DailyCallLimit)
	setInt(&cfg.DailyTokenLimit, in.DailyTokenLimit)
	setInt(&cfg.MinRequests, in.MinRequests)
	setInt(&cfg.MinInputTokens, in.MinInputTokens)
	setInt(&cfg.RegenerateMinutes, in.RegenerateMinutes)

	previousURL := cfg.BaseURL
	if in.BaseURL != nil {
		cfg.BaseURL = strings.TrimSpace(*in.BaseURL)
	}

	if in.Model != nil {
		cfg.Model = *in.Model
	}

	if in.PromptSuffix != nil {
		cfg.PromptSuffix = strings.TrimSpace(*in.PromptSuffix)
	}

	clearKey := in.ClearAPIKey != nil && *in.ClearAPIKey
	newKey := ""

	if in.APIKey != nil {
		newKey = strings.TrimSpace(*in.APIKey)
	}

	switch {
	case clearKey && newKey != "":
		return errors.New("cannot set and clear the API key in one update")
	case clearKey:
		cfg.APIKeySealed = ""
	case newKey != "":
		if s.index == nil {
			return errors.New("the API key cannot be stored because no private index directory is configured on the server")
		}

		if len(newKey) < 8 || len(newKey) > 512 || strings.ContainsFunc(newKey, func(r rune) bool { return r <= ' ' || r > '~' }) {
			return errors.New("API key must be 8 to 512 printable ASCII characters without spaces")
		}

		sealed := s.index.seal(riAIKeyAAD, []byte(newKey))
		if len(sealed) == 0 {
			return errors.New("the API key could not be stored")
		}

		cfg.APIKeySealed = base64.StdEncoding.EncodeToString(sealed)
	}

	if err := riAIValidate(ctx, &cfg); err != nil {
		return err
	}
	// The secret is write-only. A saved credential must not silently follow
	// a new endpoint, including a different path on the same HTTP host.
	if cfg.BaseURL != previousURL && cfg.APIKeySealed != "" && newKey == "" {
		return errors.New("replace or clear the API key when changing the base URL")
	}

	if cfg.Enabled {
		if err := riAIValidateEnabled(cfg); err != nil {
			return err
		}
	}

	raw, err := json.Marshal(cfg)
	if err != nil {
		return errors.New("failed to encode platform AI settings")
	}

	if s.aiStore == nil {
		return errors.New("settings storage is unavailable")
	}

	if err := s.aiStore.save(ctx, companyID, string(raw)); err != nil {
		return errors.New("failed to save platform AI settings")
	}

	st.settingsChanged()

	// Until the transaction commits, other requests still load the old settings and may cache results made with them.
	if ent.TxFromContext(ctx) != nil {
		runAfterCommit(ctx, func(context.Context) { st.settingsChanged() })
	}

	return nil
}
