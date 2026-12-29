// 职责: 全链路验证诊断请求只计入公司费用，不影响部门、员工、API Key、其他公司和 Token 诊断自身的统计。
// 关联文件:
//   internal/server/orchestrator/ai_advisor.go
//   internal/server/orchestrator/ai_advisor_test.go
//   internal/server/biz/ri_ai_advisor.go
//   internal/server/biz/ai_advisor_cost.go
// 注意事项: contexts 的用户、部门等存在可变容器里，每个身份都要从新的 ctx 建立，不能互相派生。

package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/ent/usagelog"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/xcache"
	"github.com/looplj/axonhub/internal/server/biz"
)

type advisorTotals struct {
	Requests, Usages int
	Cost             float64
}

func TestAIAdvisorIsolation(t *testing.T) {
	advice, err := json.Marshal(`{"summary":"Trim results first.","items":[{"ref":"f1","title":"Trim the tool result","why":"A large result entered the context.","action":"Return only the needed lines.","confidence":"high"}]}`)
	require.NoError(t, err)

	reply := strings.Replace(advisorOpenAIReply, `"REPLY-MARK"`, string(advice), 1)
	f := newAdvisorFixture(t, channel.TypeOpenai, false, advisorReply("application/json", http.StatusOK, reply))
	db, paying := f.client, f.call.CompanyID

	unit := decimal.NewFromFloat(1000)
	db.ChannelModelPrice.Create().SetChannelID(f.channel.ID).SetModelID("test-model").SetReferenceID("ref-1").
		SetPrice(objects.ModelPrice{Items: []objects.ModelPriceItem{
			{ItemCode: objects.PriceItemCodeUsage, Pricing: objects.Pricing{Mode: objects.PricingModeUsagePerUnit, UsagePerUnit: &unit}},
			{ItemCode: objects.PriceItemCodeCompletion, Pricing: objects.Pricing{Mode: objects.PricingModeUsagePerUnit, UsagePerUnit: &unit}},
		}}).SaveX(f.ctx)

	priced, err := f.usage.ChannelService.GetChannel(f.ctx, f.channel.ID)
	require.NoError(t, err)
	f.usage.ChannelService.PreloadModelPricesForTest(f.ctx, priced)
	f.usage.ChannelService.SetEnabledChannelsForTest([]*biz.Channel{priced})

	// seed returns a fresh privileged context of one company.
	seed := func(companyID int) context.Context {
		ctx := authz.WithTestBypass(ent.NewContext(context.Background(), db))

		return contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: companyID})
	}

	other := db.Company.Create().SetName("Other Company").SaveX(seed(paying)).ID

	// Both companies have a channel, a department and priced usage of their own.
	department := func(companyID int, ch *ent.Channel) (*ent.Project, *ent.Trace, *ent.User, *ent.APIKey) {
		ctx := seed(companyID)
		p := db.Project.Create().SetName(fmt.Sprintf("dept-%d", companyID)).SaveX(ctx)
		u := db.User.Create().SetEmail(fmt.Sprintf("staff%d@example.com", companyID)).SetPassword("x").SaveX(ctx)
		db.UserProject.Create().SetUserID(u.ID).SetProjectID(p.ID).SaveX(ctx)
		k := db.APIKey.Create().SetName("k").SetKey(fmt.Sprintf("ah-%d", companyID)).SetUserID(u.ID).SetProjectID(p.ID).SaveX(ctx)
		tr := db.Trace.Create().SetTraceID(fmt.Sprintf("round-%d", companyID)).SetKind(trace.KindUser).SetProjectID(p.ID).SaveX(ctx)

		big := strings.Repeat("line of tool output with several words\n", 3000)
		messages := []map[string]any{{"role": "user", "content": "question"}}

		for i := range 4 {
			id := fmt.Sprintf("call-%d", i)
			messages = append(messages,
				map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": id, "type": "function", "function": map[string]any{"name": "read", "arguments": `{"path":"a.txt"}`}}}},
				map[string]any{"role": "tool", "tool_call_id": id, "content": big})

			body, err := json.Marshal(map[string]any{"model": "m", "messages": messages})
			require.NoError(t, err)

			at := time.Now().Add(time.Duration(i-10) * time.Minute)
			tokens := int64(30000 * (i + 1))
			req := db.Request.Create().SetProjectID(p.ID).SetTraceID(tr.ID).SetUserID(u.ID).SetAPIKeyID(k.ID).SetChannelID(ch.ID).
				SetModelID("m").SetFormat("openai/chat_completions").SetRequestBody(body).SetStatus(request.StatusCompleted).
				SetMetricsLatencyMs(1000).SetCreatedAt(at).SetUpdatedAt(at.Add(time.Second)).SaveX(ctx)
			db.UsageLog.Create().SetRequestID(req.ID).SetProjectID(p.ID).SetUserID(u.ID).SetAPIKeyID(k.ID).SetChannelID(ch.ID).
				SetModelID("m").SetPromptTokens(tokens).SetTotalTokens(tokens).SetTotalCost(0.5).SaveX(ctx)
		}

		return p, tr, u, k
	}

	otherChannel := db.Channel.Create().SetType(channel.TypeOpenai).SetName("other").SetBaseURL("https://example.com/v1").
		SetCredentials(objects.ChannelCredentials{APIKeys: []string{"k"}}).SetSupportedModels([]string{"test-model"}).
		SetDefaultTestModel("test-model").SetStatus(channel.StatusEnabled).SaveX(seed(other))
	department(other, otherChannel)
	dept, round, staff, key := department(paying, f.channel)

	owner := db.User.Create().SetEmail("owner@example.com").SetPassword("x").SetIsOwner(true).SaveX(seed(paying))
	admin := func() context.Context {
		ctx := authz.NewUserContext(ent.NewContext(context.Background(), db), owner.ID)
		ctx = contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: paying})

		return contexts.WithUser(ctx, owner)
	}

	system := f.caller.systemService
	svc := biz.NewRoundInsightServiceWithSystem(db, f.caller.requestService, system, f.caller.channelService)
	svc.SetAIAdvisorCaller(f.caller)
	require.NoError(t, svc.SetAIAdvisorSettings(admin(), biz.UpdateAIAdvisorSettingsInput{
		Enabled: lo.ToPtr(true), ChannelID: &objects.GUID{Type: ent.TypeChannel, ID: f.channel.ID}, Model: lo.ToPtr("test-model"),
		ContextWindow: lo.ToPtr(200000), MinRequests: lo.ToPtr(1), MinInputTokens: lo.ToPtr(0),
	}))

	cacheConfig := xcache.Config{Mode: xcache.ModeMemory}
	projects := biz.NewProjectService(biz.ProjectServiceParams{CacheConfig: cacheConfig, Ent: db})
	users := biz.NewUserService(biz.UserServiceParams{CacheConfig: cacheConfig, Ent: db})
	quotas := biz.NewQuotaService(db, system)

	totals := func(companyID int) advisorTotals {
		ctx := seed(companyID)
		rows := db.UsageLog.Query().AllX(ctx)

		return advisorTotals{db.Request.Query().CountX(ctx), len(rows), lo.SumBy(rows, func(u *ent.UsageLog) float64 { return lo.FromPtr(u.TotalCost) })}
	}

	// staffSide is everything a department, its employees and its keys are measured by.
	type staffSide struct {
		Budgets       []biz.ProjectBudget
		Members       []biz.ProjectMemberBudget
		Key           biz.QuotaUsage
		Rounds, Calls int
		Traces        int
		Threads       int
		LastRequestAt any
	}

	measure := func() staffSide {
		budgets, err := projects.ListProjectBudgets(admin(), time.UTC)
		require.NoError(t, err)
		members, err := users.ListProjectMemberBudgets(admin(), dept.ID, time.UTC)
		require.NoError(t, err)
		quota, err := quotas.GetQuota(seed(paying), key.ID, &objects.APIKeyQuota{Period: objects.APIKeyQuotaPeriod{Type: objects.APIKeyQuotaPeriodTypeAllTime}})
		require.NoError(t, err)
		rounds, err := svc.ListRounds(contexts.WithProjectID(seed(paying), dept.ID), biz.RoundInsightsInput{StartTime: time.Now().Add(-time.Hour), EndTime: time.Now().Add(time.Hour)})
		require.NoError(t, err)

		return staffSide{
			Budgets: budgets, Members: members, Key: quota.Usage,
			Rounds: rounds.Summary.RoundCount, Calls: rounds.Summary.CallCount,
			Traces: db.Trace.Query().CountX(seed(paying)), Threads: db.Thread.Query().CountX(seed(paying)),
			LastRequestAt: db.Trace.GetX(seed(paying), round.ID).LastRequestAt,
		}
	}

	before, payingBefore, otherBefore := measure(), totals(paying), totals(other)
	require.InDelta(t, 2.0, before.Budgets[0].MonthSpent, 1e-9)
	require.Equal(t, 1, before.Rounds)
	require.Equal(t, 4, before.Calls)

	// An employee opens the page with a key and trace of their own on the context.
	trigger := contexts.WithCompany(authz.WithTestBypass(ent.NewContext(context.Background(), db)), contexts.CompanyScope{CompanyID: paying})
	trigger = contexts.WithProjectID(trigger, dept.ID)
	trigger = contexts.WithUser(trigger, staff)
	trigger = contexts.WithAPIKey(trigger, key)
	trigger = contexts.WithTrace(trigger, round)

	var got *biz.RoundAIAdvice

	require.Eventually(t, func() bool {
		got, err = svc.AdviseRound(trigger, objects.GUID{Type: ent.TypeTrace, ID: round.ID}, false, nil, nil, "en")
		require.NoError(t, err)
		require.NotNil(t, got)

		return got.Status != biz.RoundAIAdvicePending
	}, 20*time.Second, 20*time.Millisecond)
	require.Equal(t, biz.RoundAIAdviceReady, got.Status, got.Reason)
	require.Len(t, f.received(), 1)

	row := db.Request.Query().Where(request.SourceEQ(request.SourceAiAdvisor)).OnlyX(seed(paying))
	require.Equal(t, f.channel.ID, row.ChannelID)
	require.Zero(t, row.ProjectID)

	require.Equal(t, before, measure())
	require.Equal(t, otherBefore, totals(other))

	view, err := svc.AIAdvisorSettings(admin())
	require.NoError(t, err)
	require.Equal(t, 1, view.CostToday.Calls)
	require.Positive(t, view.CostToday.Cost)

	payingAfter := totals(paying)
	require.Equal(t, payingBefore.Requests+1, payingAfter.Requests)
	require.Equal(t, payingBefore.Usages+1, payingAfter.Usages)
	require.InDelta(t, view.CostToday.Cost, payingAfter.Cost-payingBefore.Cost, 1e-9)

	// Even if such a row carried only one of the two links, the diagnostics would not count it.
	for _, link := range []func(*ent.RequestCreate) *ent.RequestCreate{
		func(c *ent.RequestCreate) *ent.RequestCreate { return c.SetProjectID(0).SetTraceID(round.ID) },
		func(c *ent.RequestCreate) *ent.RequestCreate { return c.SetProjectID(dept.ID) },
	} {
		req := link(db.Request.Create().SetChannelID(f.channel.ID).SetModelID("m").SetSource(request.SourceAiAdvisor).
			SetRequestBody(objects.JSONRawMessage(`{}`)).SetStatus(request.StatusCompleted)).SaveX(seed(paying))
		db.UsageLog.Create().SetRequestID(req.ID).SetProjectID(0).SetChannelID(f.channel.ID).SetModelID("m").
			SetSource(usagelog.SourceAiAdvisor).SetPromptTokens(10).SetTotalTokens(10).SaveX(seed(paying))
	}

	after := measure()
	require.Equal(t, before.Rounds, after.Rounds)
	require.Equal(t, before.Calls, after.Calls)
}
