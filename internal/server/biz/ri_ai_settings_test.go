// 职责: 校验平台模型的密钥换址保护和并发调用的额度预留。
// 关联文件:
//   internal/server/biz/ri_ai_settings.go
//   internal/server/biz/ri_ai_advisor.go
//   internal/server/biz/ri_ai_test.go

package biz

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRIAIChangingEndpointRequiresKeyDecision(t *testing.T) {
	first, second := newRIAIUpstream(t), newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, first)
	before, err := svc.aiSettings(ctx, 1)
	require.NoError(t, err)
	require.NoError(t, svc.SetPlatformAIAdvisorSettings(ctx, UpdatePlatformAIAdvisorSettingsInput{BaseURL: ptr(first.srv.URL + "/")}))
	for _, url := range []string{first.srv.URL + "/other", second.srv.URL, ""} {
		err := svc.SetPlatformAIAdvisorSettings(ctx, UpdatePlatformAIAdvisorSettingsInput{BaseURL: &url, Enabled: ptr(false), APIKey: ptr(" ")})
		require.ErrorContains(t, err, "replace or clear")
		after, err := svc.aiSettings(ctx, 1)
		require.NoError(t, err)
		require.Equal(t, before, after)
	}
	for _, suffix := range []string{"?", "#", "?value=1", "#fragment"} {
		_, err := riAIValidateBaseURL(ctx, first.srv.URL+suffix)
		require.Error(t, err)
	}
	require.NoError(t, svc.SetPlatformAIAdvisorSettings(ctx, UpdatePlatformAIAdvisorSettingsInput{BaseURL: ptr(second.srv.URL), APIKey: ptr("replacement-test-value")}))
	updated, err := svc.aiSettings(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, second.srv.URL, updated.BaseURL)
	require.NotEqual(t, before.APIKeySealed, updated.APIKeySealed)
	require.NoError(t, svc.SetPlatformAIAdvisorSettings(ctx, UpdatePlatformAIAdvisorSettingsInput{BaseURL: ptr(first.srv.URL), ClearAPIKey: ptr(true), Enabled: ptr(false)}))
	view, err := svc.PlatformAIAdvisorSettings(ctx)
	require.NoError(t, err)
	require.False(t, view.HasAPIKey)
	require.Zero(t, second.calls.Load())
}

func TestRIAIReserveBeforeDispatch(t *testing.T) {
	up := newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, up)
	riAIPatch(t, svc, func(c *riAISettings) { c.DailyTokenLimit = 100000 })
	cfg, err := svc.aiSettings(ctx, 1)
	require.NoError(t, err)
	st := svc.aiState(1)
	require.True(t, st.reserve(svc.index, cfg, 99999))
	require.False(t, st.reserve(svc.index, cfg, 2))
	advice, err := riAIAdviseAtt(svc, ctx, riAITestScope, riAISmallAtt(100000))
	require.NoError(t, err)
	require.Equal(t, riAIReasonQuota, advice.Reason)
	probe, err := svc.TestPlatformAIAdvisor(ctx)
	require.NoError(t, err)
	require.False(t, probe.Success)
	require.Zero(t, up.calls.Load())
	st.finishCall(svc.index, 99999, 0, 4000, 30, "")
	require.True(t, st.quotaLeft(svc.index, cfg, 95970))
	require.False(t, st.quotaLeft(svc.index, cfg, 95971))
	probe, err = svc.TestPlatformAIAdvisor(ctx)
	require.NoError(t, err)
	require.True(t, probe.Success)
	require.EqualValues(t, 1, up.calls.Load())
	require.Equal(t, 0, st.reserved)
}
