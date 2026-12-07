// 职责: 验证 RefreshThreads 按窗口汇总会话消耗的口径与批量边界。
// 关联文件:
//   internal/server/biz/thread_consumption.go
//   internal/server/biz/pg_test_helper_test.go
// 注意事项:
//   只用 PostgreSQL 测试库；未设置 AXONHUB_TEST_PG_DSN 时跳过。

package biz

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/objects"
)

type refreshFixture struct {
	t      *testing.T
	svc    *ThreadConsumptionService
	client *ent.Client
	ctx    context.Context
	projID int
	now    time.Time
	seq    int
}

func newRefreshFixture(t *testing.T) *refreshFixture {
	svc, client := newPGTestConsumptionService(t)
	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), client))
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	proj := client.Project.Create().SetName("dept").SetStatus(project.StatusActive).SaveX(ctx)

	return &refreshFixture{t: t, svc: svc, client: client, ctx: ctx, projID: proj.ID, now: now}
}

func (f *refreshFixture) windowStart() time.Time { return f.now.AddDate(0, 0, -30) }

func (f *refreshFixture) thread(name string) *ent.Thread {
	return f.client.Thread.Create().SetProjectID(f.projID).SetThreadID(name).SaveX(f.ctx)
}

func (f *refreshFixture) trace(th *ent.Thread, kind trace.Kind) *ent.Trace {
	f.seq++

	return f.client.Trace.Create().SetProjectID(f.projID).SetThreadID(th.ID).
		SetTraceID("trace-" + string(rune('a'+f.seq))).SetKind(kind).SaveX(f.ctx)
}

// usage adds one request with one usage log; cost nil means unpriced.
func (f *refreshFixture) usage(tr *ent.Trace, status request.Status, at time.Time, tokens int64, cost *float64) {
	req := f.client.Request.Create().SetProjectID(f.projID).SetTraceID(tr.ID).SetModelID("m").
		SetRequestBody(objects.JSONRawMessage(`{}`)).SetStatus(status).SetCreatedAt(at).SaveX(f.ctx)
	c := f.client.UsageLog.Create().SetRequestID(req.ID).SetProjectID(f.projID).SetModelID("m").
		SetTotalTokens(tokens).SetCreatedAt(at)
	if cost != nil {
		c.SetTotalCost(*cost)
	}

	c.SaveX(f.ctx)
}

func (f *refreshFixture) reload(th *ent.Thread) *ent.Thread {
	return f.client.Thread.GetX(f.ctx, th.ID)
}

func TestRefresh_SumsWindowedUsage(t *testing.T) {
	f := newRefreshFixture(t)
	th := f.thread("s1")
	at := f.now.Add(-time.Hour)
	f.usage(f.trace(th, trace.KindUser), request.StatusCompleted, at, 1000, fp(1.5))
	f.usage(f.trace(th, trace.KindUser), request.StatusCompleted, at, 3000, fp(2.5))

	require.NoError(t, f.svc.RefreshThreads(f.ctx, []int{th.ID}, f.windowStart()))

	got := f.reload(th)
	require.EqualValues(t, 2, got.UserTurnCount)
	require.InDelta(t, 4.0, got.TotalCost, 1e-9)
	require.EqualValues(t, 4000, got.TotalTokens)
	require.InDelta(t, 2.0, got.CostPerTurn, 1e-9)
	require.InDelta(t, 2000, got.TokensPerTurn, 1e-9)
	require.True(t, f.now.Equal(*got.UsageRefreshedAt))
	require.True(t, at.Equal(*got.LastUsageAt))
}

func TestRefresh_UnpricedCounted(t *testing.T) {
	f := newRefreshFixture(t)
	th := f.thread("s1")
	at := f.now.Add(-time.Hour)
	f.usage(f.trace(th, trace.KindUser), request.StatusCompleted, at, 1000, fp(1.5))
	f.usage(f.trace(th, trace.KindUser), request.StatusCompleted, at, 3000, fp(2.5))
	f.usage(f.trace(th, trace.KindUser), request.StatusCompleted, at, 500, nil)

	require.NoError(t, f.svc.RefreshThreads(f.ctx, []int{th.ID}, f.windowStart()))

	got := f.reload(th)
	require.InDelta(t, 4.0, got.TotalCost, 1e-9)
	require.EqualValues(t, 1, got.UnpricedCallCount)
	require.EqualValues(t, 4500, got.TotalTokens)
}

func TestRefresh_FailedRequestIgnored(t *testing.T) {
	f := newRefreshFixture(t)
	th := f.thread("s1")
	f.usage(f.trace(th, trace.KindUser), request.StatusFailed, f.now.Add(-time.Hour), 999, fp(9))

	require.NoError(t, f.svc.RefreshThreads(f.ctx, []int{th.ID}, f.windowStart()))

	got := f.reload(th)
	require.Zero(t, got.UserTurnCount)
	require.Zero(t, got.TotalTokens)
	require.Zero(t, got.TotalCost)
	require.NotNil(t, got.UsageRefreshedAt)
}

func TestRefresh_AuxiliaryOnlyThread(t *testing.T) {
	f := newRefreshFixture(t)
	th := f.thread("s1")
	f.usage(f.trace(th, trace.KindAuxiliary), request.StatusCompleted, f.now.Add(-time.Hour), 300, fp(0.1))

	require.NoError(t, f.svc.RefreshThreads(f.ctx, []int{th.ID}, f.windowStart()))

	got := f.reload(th)
	require.Zero(t, got.UserTurnCount)
	require.Zero(t, got.CostPerTurn)
	require.Zero(t, got.TokensPerTurn)
	require.EqualValues(t, 300, got.TotalTokens)
	require.InDelta(t, 0.1, got.TotalCost, 1e-9)
}

func TestRefresh_UsageOutsideWindowExcluded(t *testing.T) {
	f := newRefreshFixture(t)
	th := f.thread("s1")
	f.usage(f.trace(th, trace.KindUser), request.StatusCompleted, f.now.AddDate(0, 0, -31), 7000, fp(7))
	f.usage(f.trace(th, trace.KindUser), request.StatusCompleted, f.now.AddDate(0, 0, -1), 1000, fp(1))

	require.NoError(t, f.svc.RefreshThreads(f.ctx, []int{th.ID}, f.windowStart()))

	got := f.reload(th)
	require.EqualValues(t, 1, got.UserTurnCount)
	require.EqualValues(t, 1000, got.TotalTokens)
	require.InDelta(t, 1.0, got.TotalCost, 1e-9)
}

func TestRefresh_TurnStartedBeforeWindowNotCounted(t *testing.T) {
	f := newRefreshFixture(t)
	th := f.thread("s1")
	tr := f.trace(th, trace.KindUser)
	f.usage(tr, request.StatusCompleted, f.now.AddDate(0, 0, -31), 7000, fp(7))
	f.usage(tr, request.StatusCompleted, f.now.AddDate(0, 0, -1), 1000, fp(1))

	require.NoError(t, f.svc.RefreshThreads(f.ctx, []int{th.ID}, f.windowStart()))

	got := f.reload(th)
	require.Zero(t, got.UserTurnCount)
	require.EqualValues(t, 1000, got.TotalTokens)
}

func TestRefresh_SlidOutClearsValues(t *testing.T) {
	f := newRefreshFixture(t)
	th := f.thread("s1")
	at := f.now.Add(-time.Hour)
	f.usage(f.trace(th, trace.KindUser), request.StatusCompleted, at, 1000, fp(1.5))

	require.NoError(t, f.svc.RefreshThreads(f.ctx, []int{th.ID}, f.windowStart()))
	require.NotZero(t, f.reload(th).TotalTokens)

	require.NoError(t, f.svc.RefreshThreads(f.ctx, []int{th.ID}, f.now))

	got := f.reload(th)
	require.Zero(t, got.UserTurnCount)
	require.Zero(t, got.TotalTokens)
	require.Zero(t, got.TotalCost)
	require.Zero(t, got.UnpricedCallCount)
	require.Zero(t, got.CostPerTurn)
	require.Zero(t, got.TokensPerTurn)
	require.True(t, at.Equal(*got.LastUsageAt))
}

func TestRefresh_OnlyTouchesGivenThreads(t *testing.T) {
	f := newRefreshFixture(t)
	a, b := f.thread("a"), f.thread("b")
	f.usage(f.trace(a, trace.KindUser), request.StatusCompleted, f.now.Add(-time.Hour), 10, fp(1))
	f.usage(f.trace(b, trace.KindUser), request.StatusCompleted, f.now.Add(-time.Hour), 10, fp(1))

	require.NoError(t, f.svc.RefreshThreads(f.ctx, []int{a.ID}, f.windowStart()))

	require.NotNil(t, f.reload(a).UsageRefreshedAt)
	require.Nil(t, f.reload(b).UsageRefreshedAt)
}

func TestRefresh_FindHelpers(t *testing.T) {
	f := newRefreshFixture(t)
	a, b := f.thread("a"), f.thread("b")
	f.usage(f.trace(a, trace.KindUser), request.StatusCompleted, f.now.Add(-time.Hour), 10, fp(1))
	f.usage(f.trace(b, trace.KindUser), request.StatusCompleted, f.now.AddDate(0, 0, -40), 10, fp(1))

	ids, err := f.svc.threadsWithUsageSince(f.ctx, f.windowStart())
	require.NoError(t, err)
	require.Equal(t, []int{a.ID}, ids)

	require.NoError(t, f.svc.RefreshThreads(f.ctx, []int{a.ID, b.ID}, f.windowStart()))

	ids, err = f.svc.threadsWithNonzeroConsumption(f.ctx)
	require.NoError(t, err)
	require.Equal(t, []int{a.ID}, ids)
}
