// 职责: 验证 ThreadConsumptionService 的运行编排：首次全量、增量、跨天全量、单飞补跑与窗口裁剪。
// 关联文件:
//   internal/server/biz/thread_consumption.go
//   internal/server/biz/thread_consumption_refresh_test.go
// 注意事项:
//   只用 PostgreSQL 测试库；未设置 AXONHUB_TEST_PG_DSN 时跳过。
//   通过注入 svc.now 驱动时间，不依赖真实时钟；通过替换 svc.spawn 让后台运行同步执行。

package biz

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
)

func (f *refreshFixture) setNow(t time.Time) {
	f.now = t
	f.svc.now = func() time.Time { return t }
}

func TestRun_FirstRunIsFull(t *testing.T) {
	f := newRefreshFixture(t)
	th := f.thread("s1")
	f.usage(f.trace(th, trace.KindUser), request.StatusCompleted, f.now.Add(-time.Hour), 1000, fp(1.5))
	require.Zero(t, f.reload(th).TotalTokens)

	f.svc.RunScheduled(f.ctx)

	got := f.reload(th)
	require.EqualValues(t, 1000, got.TotalTokens)
	require.EqualValues(t, 1, got.UserTurnCount)
}

func TestRun_IncrementalOnlyNewUsage(t *testing.T) {
	f := newRefreshFixture(t)
	old := f.thread("old")
	fresh := f.thread("fresh")
	f.usage(f.trace(old, trace.KindUser), request.StatusCompleted, f.now.Add(-time.Hour), 1000, fp(1))

	f.svc.RunScheduled(f.ctx)

	oldRefreshed := *f.reload(old).UsageRefreshedAt

	next := f.now.Add(5 * time.Minute)
	f.setNow(next)
	f.usage(f.trace(fresh, trace.KindUser), request.StatusCompleted, next.Add(-time.Minute), 500, fp(1))

	f.svc.RunScheduled(f.ctx)

	require.True(t, oldRefreshed.Equal(*f.reload(old).UsageRefreshedAt))
	require.True(t, next.Equal(*f.reload(fresh).UsageRefreshedAt))
}

func TestRun_NewDayIsFull(t *testing.T) {
	f := newRefreshFixture(t)
	f.setNow(time.Date(2026, 12, 7, 23, 58, 0, 0, time.UTC))
	loc := f.svc.system.TimeLocation(f.ctx)

	th := f.thread("s1")
	f.usage(f.trace(th, trace.KindUser), request.StatusCompleted, f.now.Add(-time.Hour), 1000, fp(1))

	f.svc.RunScheduled(f.ctx)

	first := *f.reload(th).UsageRefreshedAt

	// Same local day: incremental, untouched.
	f.setNow(f.now.Add(time.Minute))

	if f.now.In(loc).Format(time.DateOnly) == first.In(loc).Format(time.DateOnly) {
		f.svc.RunScheduled(f.ctx)
		require.True(t, first.Equal(*f.reload(th).UsageRefreshedAt))
	}

	// Cross local midnight.
	next := f.now.In(loc).Truncate(24*time.Hour).AddDate(0, 0, 2)
	next = time.Date(next.Year(), next.Month(), next.Day(), 0, 3, 0, 0, loc)
	f.setNow(next)

	f.svc.RunScheduled(f.ctx)

	require.True(t, next.Equal(*f.reload(th).UsageRefreshedAt))
}

func TestRun_TriggerDuringRunSchedulesRerun(t *testing.T) {
	f := newRefreshFixture(t)
	th := f.thread("s1")
	f.usage(f.trace(th, trace.KindUser), request.StatusCompleted, f.now.Add(-time.Hour), 1000, fp(1))

	f.svc.mu.Lock()
	require.NoError(t, f.svc.run(f.ctx, true))
	require.True(t, f.svc.pendingFull.Load())
	require.Nil(t, f.reload(th).UsageRefreshedAt)
	f.svc.mu.Unlock()

	require.NoError(t, f.svc.run(f.ctx, false))

	require.False(t, f.svc.pendingFull.Load())
	got := f.reload(th)
	require.NotNil(t, got.UsageRefreshedAt)
	require.EqualValues(t, 1000, got.TotalTokens)

	f.svc.stateMu.Lock()
	require.NotEmpty(t, f.svc.lastFullDate)
	f.svc.stateMu.Unlock()
}

func TestRun_ClippedWindow(t *testing.T) {
	f := newRefreshFixture(t)
	require.NoError(t, f.svc.system.SetStoragePolicy(f.ctx, &StoragePolicy{
		CleanupOptions: []CleanupOption{{ResourceType: CleanupResourceUsageLogs, Enabled: true, CleanupDays: 7}},
	}))
	require.NoError(t, f.svc.system.setSystemValue(f.ctx, SystemKeyHighConsumptionSettings,
		`{"enabled":true,"top_percent":5,"window_days":30,"min_turns":3,"min_sample_size":20,"min_cost_per_turn":1,"min_tokens_per_turn":250000}`))

	th := f.thread("s1")
	f.usage(f.trace(th, trace.KindUser), request.StatusCompleted, f.now.AddDate(0, 0, -10), 9000, fp(9))
	f.usage(f.trace(th, trace.KindUser), request.StatusCompleted, f.now.AddDate(0, 0, -2), 100, fp(1))

	f.svc.RunScheduled(f.ctx)

	got := f.reload(th)
	require.EqualValues(t, 100, got.TotalTokens)
	require.InDelta(t, 1.0, got.TotalCost, 1e-9)
}

// collectSpawns makes background runs observable: they are queued instead of started.
func (f *refreshFixture) collectSpawns() *[]func() {
	var spawned []func()

	f.svc.spawn = func(fn func()) { spawned = append(spawned, fn) }

	return &spawned
}

func TestRun_TriggerFullRunAfterCommitSeesNewSettings(t *testing.T) {
	f := newRefreshFixture(t)
	th := f.thread("s1")
	// 10 days ago is inside the default 30-day window but outside the new 5-day one.
	f.usage(f.trace(th, trace.KindUser), request.StatusCompleted, f.now.AddDate(0, 0, -10), 1000, fp(1))
	f.usage(f.trace(th, trace.KindUser), request.StatusCompleted, f.now.Add(-time.Hour), 500, fp(1))

	// Fill the settings cache with the old (default) settings.
	h, err := f.svc.system.HighConsumptionSettings(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 30, h.WindowDays)

	spawned := f.collectSpawns()

	tx, err := f.client.Tx(f.ctx)
	require.NoError(t, err)

	txCtx := ent.NewContext(ent.NewTxContext(f.ctx, tx), tx.Client())
	h.WindowDays = 5
	require.NoError(t, f.svc.system.SetHighConsumptionSettings(txCtx, h))
	f.svc.TriggerFullRun(txCtx)

	require.Empty(t, *spawned, "run must not start before commit")
	require.NoError(t, tx.Commit())
	require.Len(t, *spawned, 1)

	(*spawned)[0]()

	got := f.reload(th)
	require.NotNil(t, got.UsageRefreshedAt)
	require.EqualValues(t, 500, got.TotalTokens)
	require.EqualValues(t, 1, got.UserTurnCount)
}

func TestRun_TriggerFullRunSkippedOnRollback(t *testing.T) {
	f := newRefreshFixture(t)
	spawned := f.collectSpawns()

	tx, err := f.client.Tx(f.ctx)
	require.NoError(t, err)

	txCtx := ent.NewContext(ent.NewTxContext(f.ctx, tx), tx.Client())
	f.svc.TriggerFullRun(txCtx)
	require.NoError(t, tx.Rollback())

	require.Empty(t, *spawned)
}

func TestRun_PanicReleasesLock(t *testing.T) {
	f := newRefreshFixture(t)
	f.svc.now = func() time.Time { panic("boom") }

	require.Panics(t, func() { _ = f.svc.run(f.ctx, true) })
	require.True(t, f.svc.mu.TryLock(), "mutex must be released after a panicking run")
	f.svc.mu.Unlock()

	// The background path recovers the panic and also leaves the lock free.
	f.svc.spawn = func(fn func()) { fn() }
	require.NotPanics(t, func() { f.svc.TriggerFullRun(f.ctx) })
	require.True(t, f.svc.mu.TryLock())
	f.svc.mu.Unlock()
}
