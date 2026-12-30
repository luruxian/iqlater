// 职责: 用真实数据库验证公司管理员配置诊断渠道：权限、公司隔离、渠道选项和失效原因。
// 关联文件:
//   internal/server/biz/ai_advisor_channels.go
//   internal/server/biz/ri_ai_settings.go
//   internal/server/biz/ri_ai_test.go

package biz

import (
	"context"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/model"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/pgtest"
	"github.com/looplj/axonhub/internal/pkg/xcache"
)

type advisorPG struct {
	client *ent.Client
	svc    *RoundInsightService
	up     *riAIUpstream
	seed   [3]context.Context // by company ID; bypasses privacy
	admin  [3]context.Context // by company ID; that company's administrator
}

func newAdvisorPG(t *testing.T) *advisorPG {
	t.Helper()

	client := pgtest.NewClient(t)
	t.Cleanup(func() { client.Close() })

	root := ent.NewContext(context.Background(), client)
	f := &advisorPG{client: client, up: newRIAIUpstream(t)}

	for id := 1; id <= 2; id++ {
		seed := authz.WithTestBypass(root)
		company := client.Company.Create().SetName([]string{"", "First", "Second"}[id]).SaveX(seed)
		require.Equal(t, id, company.ID)

		scope := contexts.CompanyScope{CompanyID: id}
		f.seed[id] = contexts.WithCompany(seed, scope)
		f.admin[id] = contexts.WithUser(contexts.WithCompany(root, scope), &ent.User{ID: id, CompanyID: id, IsOwner: true})
	}

	system := NewSystemService(SystemServiceParams{CacheConfig: xcache.Config{Mode: xcache.ModeMemory}, Ent: client})
	f.svc = NewRoundInsightServiceWithSystem(client, nil, system, NewChannelServiceForTest(client))
	f.svc.index = newRIAITestIndex(t)
	f.svc.SetAIAdvisorCaller(f.up)

	return f
}

func (f *advisorPG) addChannel(company int, name string, status channel.Status, settings *objects.ChannelSettings, models ...string) *ent.Channel {
	create := f.client.Channel.Create().SetType(channel.TypeOpenai).SetName(name).SetBaseURL("https://example.com/v1").
		SetCredentials(objects.ChannelCredentials{APIKeys: []string{"k"}}).SetSupportedModels(models).SetDefaultTestModel(models[0]).SetStatus(status)
	if settings != nil {
		create.SetSettings(settings)
	}

	return create.SaveX(f.seed[company])
}

func advisorInput(ch *ent.Channel, model string) UpdateAIAdvisorSettingsInput {
	return UpdateAIAdvisorSettingsInput{
		Enabled: ptr(true), ChannelID: riAIChannelGUID(ch.ID), Model: &model,
		ContextWindow: ptr(200000), MinRequests: ptr(1), MinInputTokens: ptr(0),
	}
}

func TestAIAdvisorSettings_NonPlatformCompany(t *testing.T) {
	f := newAdvisorPG(t)
	ch := f.addChannel(2, "two", channel.StatusEnabled, nil, "m")

	require.NoError(t, f.svc.SetAIAdvisorSettings(f.admin[2], advisorInput(ch, "m")))

	view, err := f.svc.AIAdvisorSettings(f.admin[2])
	require.NoError(t, err)
	require.True(t, view.Enabled)
	require.Equal(t, riAIChannelGUID(ch.ID), view.ChannelID)
	require.Equal(t, "m", view.Model)
	require.Empty(t, view.Problem)

	first, err := f.svc.AIAdvisorSettings(f.admin[1])
	require.NoError(t, err)
	require.Equal(t, AIAdvisorSettings{
		MaxOutputTokens: 2500, InputBudgetPercent: 55, TimeoutSeconds: 90, Concurrency: 2,
		MinRequests: 3, MinInputTokens: 50000, RegenerateMinutes: 10, SendNames: true,
	}, *first)

	// An ordinary employee of the same company can neither read nor change anything.
	employee := contexts.WithUser(f.admin[2], &ent.User{ID: 9, CompanyID: 2})
	_, err = f.svc.AIAdvisorSettings(employee)
	require.ErrorContains(t, err, "permission denied")
	_, err = f.svc.AIAdvisorChannels(employee)
	require.ErrorContains(t, err, "permission denied")
	require.ErrorContains(t, f.svc.SetAIAdvisorSettings(employee, UpdateAIAdvisorSettingsInput{Enabled: ptr(false)}), "permission denied")
	_, err = f.svc.TestAIAdvisor(employee)
	require.ErrorContains(t, err, "permission denied")
	_, err = f.svc.PurgeAIAdvice(employee)
	require.ErrorContains(t, err, "permission denied")
}

func TestAIAdvisorSettings_RejectsBadChannel(t *testing.T) {
	f := newAdvisorPG(t)
	good := f.addChannel(1, "good", channel.StatusEnabled, nil, "m")
	disabled := f.addChannel(1, "disabled", channel.StatusDisabled, nil, "m")
	foreign := f.addChannel(2, "foreign", channel.StatusEnabled, nil, "m")

	require.NoError(t, f.svc.SetAIAdvisorSettings(f.admin[1], advisorInput(good, "m")))
	before, err := f.svc.aiSettings(f.admin[1], 1)
	require.NoError(t, err)

	for name, in := range map[string]UpdateAIAdvisorSettingsInput{
		"does not exist": advisorInput(foreign, "m"),
		"is disabled":    advisorInput(disabled, "m"),
		"does not offer": advisorInput(good, "other"),
	} {
		require.ErrorContains(t, f.svc.SetAIAdvisorSettings(f.admin[1], in), name)

		// The same holds while the advisor stays off.
		in.Enabled = ptr(false)
		require.ErrorContains(t, f.svc.SetAIAdvisorSettings(f.admin[1], in), name)
	}

	after, err := f.svc.aiSettings(f.admin[1], 1)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestAIAdvisorSettings_ContextWindowRequired(t *testing.T) {
	f := newAdvisorPG(t)
	in := advisorInput(f.addChannel(1, "c", channel.StatusEnabled, nil, "m"), "m")
	in.ContextWindow = nil

	require.ErrorContains(t, f.svc.SetAIAdvisorSettings(f.admin[1], in), "context window")

	in.Enabled = nil
	require.NoError(t, f.svc.SetAIAdvisorSettings(f.admin[1], in))
	require.ErrorContains(t, f.svc.SetAIAdvisorSettings(f.admin[1], UpdateAIAdvisorSettingsInput{Enabled: ptr(true)}), "context window")
}

func TestAdvisorChannelOptions(t *testing.T) {
	f := newAdvisorPG(t)
	unit := decimal.NewFromFloat(0.01)

	mapped := &objects.ChannelSettings{ModelMappings: []objects.ModelMapping{{From: "alias", To: "priced"}, {From: "free", To: "free"}}}
	b := f.addChannel(1, "b", channel.StatusEnabled, mapped, "priced", "library", "free")
	a := f.addChannel(1, "a", channel.StatusEnabled, nil, "library")
	f.addChannel(1, "off", channel.StatusDisabled, nil, "priced")
	f.addChannel(2, "foreign", channel.StatusEnabled, nil, "priced")

	f.client.ChannelModelPrice.Create().SetChannelID(b.ID).SetModelID("priced").SetReferenceID("r").
		SetPrice(objects.ModelPrice{Items: []objects.ModelPriceItem{{ItemCode: objects.PriceItemCodeUsage, Pricing: objects.Pricing{Mode: objects.PricingModeUsagePerUnit, UsagePerUnit: &unit}}}}).
		SaveX(f.seed[1])

	addModel := func(company int, id string, card *objects.ModelCard) {
		f.client.Model.Create().SetDeveloper("d").SetModelID(id).SetName(id).SetIcon("i").SetGroup("g").
			SetModelCard(card).SetSettings(&objects.ModelSettings{}).SetStatus(model.StatusEnabled).SaveX(f.seed[company])
	}
	addModel(1, "library", &objects.ModelCard{Cost: objects.ModelCardCost{Input: 1, Output: 2}, Limit: objects.ModelCardLimit{Context: 128000}})
	addModel(2, "free", &objects.ModelCard{Cost: objects.ModelCardCost{Input: 1, Output: 2}, Limit: objects.ModelCardLimit{Context: 64000}})

	got, err := f.svc.AIAdvisorChannels(f.admin[1])
	require.NoError(t, err)
	require.Equal(t, []AIAdvisorChannelOption{
		{ID: *riAIChannelGUID(a.ID), Name: "a", Models: []AIAdvisorModelOption{{Model: "library", Priced: true, ContextLength: 128000}}},
		{ID: *riAIChannelGUID(b.ID), Name: "b", Models: []AIAdvisorModelOption{
			{Model: "alias", Priced: true},
			{Model: "free"},
			{Model: "library", Priced: true, ContextLength: 128000},
			{Model: "priced", Priced: true},
		}},
	}, got)
}

func TestRIAIChannelProblemSkipsCall(t *testing.T) {
	f := newAdvisorPG(t)
	ch := f.addChannel(1, "c", channel.StatusEnabled, nil, "m")
	require.NoError(t, f.svc.SetAIAdvisorSettings(f.admin[1], advisorInput(ch, "m")))

	f.client.Channel.UpdateOne(ch).SetStatus(channel.StatusDisabled).ExecX(f.seed[1])

	got := riAIWait(t, f.svc, f.admin[1], riAITestScope, riAISmallAtt(100000))
	require.Equal(t, RoundAIAdviceFailed, got.Status)
	require.Equal(t, riAIReasonUnavailable, got.Reason)
	require.Zero(t, f.up.calls.Load())
	require.Zero(t, f.svc.aiState(1).fails)

	view, err := f.svc.AIAdvisorSettings(f.admin[1])
	require.NoError(t, err)
	require.Equal(t, "channel_disabled", view.Problem)
	require.Zero(t, view.Usage.CallsToday)

	probe, err := f.svc.TestAIAdvisor(f.admin[1])
	require.NoError(t, err)
	require.False(t, probe.Success)
	require.Equal(t, "channel_disabled", probe.Message)
	require.Zero(t, f.up.calls.Load())

	// A broken channel must not keep the administrator from switching the advisor off.
	require.Error(t, f.svc.SetAIAdvisorSettings(f.admin[1], UpdateAIAdvisorSettingsInput{Concurrency: ptr(3)}))
	require.NoError(t, f.svc.SetAIAdvisorSettings(f.admin[1], UpdateAIAdvisorSettingsInput{Enabled: ptr(false)}))
}

// Every way a saved channel can stop being usable is caught before a call, and the settings page says why.
func TestRIAIChannelProblemReasons(t *testing.T) {
	for name, tc := range map[string]struct {
		breakIt func(f *advisorPG, ch *ent.Channel)
		problem string
	}{
		"deleted": {func(f *advisorPG, ch *ent.Channel) { f.client.Channel.DeleteOne(ch).ExecX(f.seed[1]) }, "channel_missing"},
		"model removed": {func(f *advisorPG, ch *ent.Channel) {
			f.client.Channel.UpdateOne(ch).SetSupportedModels([]string{"other"}).SetDefaultTestModel("other").ExecX(f.seed[1])
		}, "model_missing"},
		"other company": {func(f *advisorPG, _ *ent.Channel) {
			foreign := f.addChannel(2, "foreign", channel.StatusEnabled, nil, "m")
			riAIPatch(t, f.svc, func(c *riAISettings) { c.ChannelID = foreign.ID })
		}, "channel_missing"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAdvisorPG(t)
			ch := f.addChannel(1, "c", channel.StatusEnabled, nil, "m")
			require.NoError(t, f.svc.SetAIAdvisorSettings(f.admin[1], advisorInput(ch, "m")))
			tc.breakIt(f, ch)

			got := riAIWait(t, f.svc, f.admin[1], riAITestScope, riAISmallAtt(100000))
			require.Equal(t, RoundAIAdviceFailed, got.Status)
			require.Equal(t, riAIReasonUnavailable, got.Reason)

			view, err := f.svc.AIAdvisorSettings(f.admin[1])
			require.NoError(t, err)
			require.Equal(t, tc.problem, view.Problem)
			require.Zero(t, f.up.calls.Load())
		})
	}
}
