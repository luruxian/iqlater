// 职责: 验证分批归因、跨轮共享历史、权限变化、缺失用量与缓存失效。
// 关联文件:
//   internal/server/biz/ri_attribution.go
//   internal/server/biz/round_insight_pg_test.go
//   internal/server/biz/ri_snapshots.go

package biz

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/ent/usagelog"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/scopes"
)

func TestRIAttributionMemberVisibility(t *testing.T) {
	f := newRoundFixture(t)
	co := f.client.Company.Create().SetName("scope").SaveX(f.ctx)
	project := f.client.Project.Create().SetName("shared").SetCompanyID(co.ID).SaveX(f.ctx)
	member := f.client.User.Create().SetEmail("member@example.invalid").SetPassword("example").SetStatus(user.StatusActivated).SetCompanyID(co.ID).SaveX(f.ctx)
	f.client.UserProject.Create().SetUserID(member.ID).SetProjectID(project.ID).SetScopes([]string{string(scopes.ScopeReadRequests)}).SaveX(f.ctx)
	tr := f.trace(project.ID, "member-only", trace.KindUser)
	const body = `{"input":[{"type":"function_call","name":"read","arguments":"{\"path\":\"private.txt\"}","call_id":"original-id"},{"type":"function_call_output","output":"hidden text","call_id":"original-id"}]}`
	f.call(project.ID, tr, callSpec{status: request.StatusCompleted, userID: member.ID, body: body, usage: tokens(500, 1)})
	other := f.trace(project.ID, "other-member", trace.KindUser)
	f.call(project.ID, other, callSpec{status: request.StatusCompleted, userID: member.ID + 1, body: body, usage: tokens(9900, 1)})
	admin := contexts.WithProjectID(f.ctx, project.ID)
	for _, id := range []int{tr.ID, other.ID} {
		value, err := f.svc.TokenAttribution(admin, traceGUID(id), true, false, nil, nil)
		require.NoError(t, err)
		require.NotNil(t, value)
		require.True(t, value.CanInspect)
		encoded, err := json.Marshal(value)
		require.NoError(t, err)
		require.Contains(t, string(encoded), "private.txt")
	}
	loaded := f.client.User.Query().Where(user.IDEQ(member.ID)).WithRoles().WithProjectUsers().OnlyX(f.ctx)
	ctx := authz.NewUserContext(ent.NewContext(context.Background(), f.client), member.ID)
	ctx = contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: co.ID})
	ctx = contexts.WithProjectID(contexts.WithUser(ctx, loaded), project.ID)
	result, err := f.svc.TokenAttribution(ctx, traceGUID(tr.ID), true, false, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.False(t, result.CanInspect)
	require.Equal(t, 500, result.CoveredInput)
	encoded, err := json.Marshal(result)
	require.NoError(t, err)
	for _, secret := range []string{"private.txt", "hidden text", "original-id"} {
		require.NotContains(t, string(encoded), secret)
	}
	denied, err := f.svc.TokenAttribution(ctx, traceGUID(other.ID), true, false, nil, nil)
	require.NoError(t, err)
	require.Nil(t, denied)
}

func TestRIAttributionSessionPaging(t *testing.T) {
	f := newRoundFixture(t)
	thread := f.client.Thread.Create().SetProjectID(f.projA).SetThreadID("one").SaveX(f.ctx)
	makeTrace := func(name string) *ent.Trace {
		return f.client.Trace.Create().SetProjectID(f.projA).SetThreadID(thread.ID).SetKind(trace.KindUser).SetTraceID(name).SaveX(f.ctx)
	}
	a, b := makeTrace("a"), makeTrace("b")
	const same = `{"tools":[{"name":"fetch"}],"input":"private-prompt"}`
	add := func(tr *ent.Trace, sec int, agent string) *ent.Request {
		return f.call(f.projA, tr, callSpec{at: time.Duration(sec) * time.Second, agent: agent, status: request.StatusCompleted, latency: 10, usage: tokens(100, 5), body: same})
	}
	// The later trace in DB order starts earlier, overlapping the anchor.
	for i := 1; i <= riAttributionBatch; i++ {
		add(a, i, "codex")
	}
	first := add(b, 0, "codex")
	add(makeTrace("sibling"), 2, "claude-code")
	anchor := traceGUID(a.ID)
	read := func(session, refresh bool) *RoundAttribution {
		v, err := f.svc.TokenAttribution(f.ctx, anchor, session, refresh, nil, nil)
		require.NoError(t, err)
		require.NotNil(t, v)
		return v
	}
	v := read(true, false)
	require.Equal(t, 2, v.Rounds)
	require.Equal(t, riAttributionBatch+1, v.Total)
	require.Equal(t, riAttributionBatch, v.Processed)
	require.Equal(t, 100, v.First)
	require.Equal(t, (riAttributionBatch-1)*100, v.Repeated)
	for _, r := range v.Rows {
		require.False(t, r.Unused)
	}
	done := read(true, false)
	require.Equal(t, done.Total, done.Processed)
	require.Equal(t, 100, done.First)
	require.Equal(t, riAttributionBatch*100, done.Repeated)
	require.Equal(t, riAttributionBatch, v.Processed)
	require.Equal(t, done, read(true, false))
	require.Nil(t, done.InputCost)
	round := read(false, false)
	require.Equal(t, 1, round.Rounds)
	require.Equal(t, riAttributionBatch*100, round.Input)
	require.Equal(t, 100, round.First)
	// Visibility is resolved again even when a previous result has been cached.
	// WithProjectID mutates its request container; use a separate one for the other project.
	otherCtx := contexts.WithProjectID(ent.NewContext(authz.WithTestBypass(context.Background()), f.client), f.projB)
	foreign, err := f.svc.TokenAttribution(otherCtx, anchor, true, false, nil, nil)
	require.NoError(t, err)
	require.Nil(t, foreign)
	missing, err := f.svc.TokenAttribution(ent.NewContext(authz.WithTestBypass(context.Background()), f.client), anchor, true, false, nil, nil)
	require.NoError(t, err)
	require.Nil(t, missing)
	_, err = f.client.UsageLog.Update().Where(usagelog.RequestIDEQ(first.ID)).SetPromptTokens(120).SetTotalCost(0.08).SetCostItems([]objects.CostItem{
		{ItemCode: objects.PriceItemCodeUsage, Quantity: 70, Subtotal: decimal.NewFromFloat(0.04)},
		{ItemCode: objects.PriceItemCodePromptCachedToken, Quantity: 50, Subtotal: decimal.NewFromFloat(0.01)},
		{ItemCode: objects.PriceItemCodeCompletion, Quantity: 5, Subtotal: decimal.NewFromFloat(0.03)},
	}).Save(f.ctx)
	require.NoError(t, err)
	revised := read(true, false)
	require.Equal(t, riAttributionBatch, revised.Processed)
	require.Equal(t, 120, revised.First)
	require.NotNil(t, revised.InputCost)
	require.InDelta(t, 0.05, *revised.InputCost, 1e-9)
	require.NotNil(t, revised.TotalCost)
	require.InDelta(t, 0.08, *revised.TotalCost, 1e-9)
	require.Equal(t, 1, revised.Priced)
	require.Equal(t, 1, revised.Costed)
	_ = read(true, false)
	require.Equal(t, riAttributionBatch, read(true, true).Processed)
	encoded, err := json.Marshal(done)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "private-prompt")
}

func TestRIAttributionGapsAndAppend(t *testing.T) {
	f := newRoundFixture(t)
	tr := f.trace(f.projA, "gaps", trace.KindUser)
	add := func(at int, body string, usage *[2]int64) {
		f.call(f.projA, tr, callSpec{at: time.Duration(at) * time.Second, agent: "codex", status: request.StatusCompleted, usage: usage, body: body})
	}
	add(0, `{"input":"demo"}`, tokens(123, 12))
	add(1, `{}`, tokens(38, 5))
	add(2, `{"input":"demo"}`, nil)
	get := func() *RoundAttribution {
		v, err := f.svc.TokenAttribution(f.ctx, traceGUID(tr.ID), false, false, nil, nil)
		require.NoError(t, err)
		require.NotNil(t, v)
		return v
	}
	v := get()
	require.Equal(t, 3, v.Total)
	require.Equal(t, 2, v.Measured)
	require.Equal(t, 1, v.Covered)
	require.Equal(t, 161, v.Input)
	require.Equal(t, 123, v.CoveredInput)
	add(3, `{"input":"demo"}`, tokens(50, 2))
	v = get()
	require.Equal(t, 4, v.Total)
	require.Equal(t, 123, v.First)
	require.Equal(t, 50, v.Repeated)
}

func TestRIAttributionCountsUnsuccessfulRequests(t *testing.T) {
	f := newRoundFixture(t)
	tr := f.trace(f.projA, "unsuccessful", trace.KindUser)
	add := func(at int, status request.Status, usage *[2]int64) {
		f.call(f.projA, tr, callSpec{at: time.Duration(at) * time.Second, agent: "codex", status: status, usage: usage, body: `{"input":"demo"}`})
	}
	get := func(since *time.Time) *RoundAttribution {
		v, err := f.svc.TokenAttribution(f.ctx, traceGUID(tr.ID), true, false, since, nil)
		require.NoError(t, err)
		require.NotNil(t, v)

		return v
	}

	add(0, request.StatusFailed, nil)
	add(1, request.StatusFailed, nil)
	add(2, request.StatusCanceled, nil)
	v := get(nil)
	require.Equal(t, []int{3, 2, 1, 0}, []int{v.Total, v.Failed, v.Canceled, v.Measured})

	add(3, request.StatusCompleted, tokens(50, 2))
	v = get(nil)
	require.Equal(t, []int{4, 2, 1, 1}, []int{v.Total, v.Failed, v.Canceled, v.Measured})

	later := time.Now().AddDate(1, 0, 0)
	v = get(&later)
	require.Equal(t, []int{0, 0, 0}, []int{v.Total, v.Failed, v.Canceled})
}
