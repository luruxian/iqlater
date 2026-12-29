// 职责: 验证 AI 分析设置的字段范围和启用条件，不需要数据库。
// 关联文件:
//   internal/server/biz/ri_ai_settings.go
//   internal/server/biz/ri_ai_test.go

package biz

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRIAISettingsValidation(t *testing.T) {
	svc := &RoundInsightService{index: newRIAITestIndex(t), aiStore: &riAIMemStore{}, aiChannels: &riAIFakeChannels{}}
	ctx := riAIAdminCtx()
	ch, model := riAIChannelGUID(9), ptr("m")

	bad := map[string]UpdateAIAdvisorSettingsInput{
		"model too long":         {Model: ptr(strings.Repeat("m", 101))},
		"window small":           {ContextWindow: ptr(1000)},
		"window huge":            {ContextWindow: ptr(3_000_000)},
		"output small":           {MaxOutputTokens: ptr(100)},
		"output big":             {MaxOutputTokens: ptr(20000)},
		"output vs window":       {ContextWindow: ptr(8192), MaxOutputTokens: ptr(4096)},
		"percent low":            {InputBudgetPercent: ptr(10)},
		"percent high":           {InputBudgetPercent: ptr(90)},
		"timeout low":            {TimeoutSeconds: ptr(5)},
		"timeout high":           {TimeoutSeconds: ptr(500)},
		"concurrency":            {Concurrency: ptr(9)},
		"min requests":           {MinRequests: ptr(0)},
		"min input":              {MinInputTokens: ptr(-1)},
		"regenerate":             {RegenerateMinutes: ptr(2000)},
		"suffix long":            {PromptSuffix: ptr(strings.Repeat("a", 1501))},
		"suffix control":         {PromptSuffix: ptr("a\x07b")},
		"enable without channel": {Enabled: ptr(true), Model: model, ContextWindow: ptr(200000)},
		"enable without model":   {Enabled: ptr(true), ChannelID: ch, ContextWindow: ptr(200000)},
		"enable without window":  {Enabled: ptr(true), ChannelID: ch, Model: model},
		"enable small budget":    {Enabled: ptr(true), ChannelID: ch, Model: model, ContextWindow: ptr(8192), InputBudgetPercent: ptr(20)},
	}
	bad["not a channel id"] = UpdateAIAdvisorSettingsInput{ChannelID: riAIChannelGUID(9)}
	bad["not a channel id"].ChannelID.Type = "User"

	for name, in := range bad {
		require.Error(t, svc.SetAIAdvisorSettings(ctx, in), name)
	}

	cfg, err := svc.aiSettings(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, defaultRIAISettings(), cfg, "a rejected update stores nothing")

	require.ErrorContains(t, svc.SetAIAdvisorSettings(ctx, bad["enable small budget"]), "usable input budget")
	require.NoError(t, svc.SetAIAdvisorSettings(ctx, UpdateAIAdvisorSettingsInput{Enabled: ptr(true), ChannelID: ch, Model: model, ContextWindow: ptr(200000)}))
}
