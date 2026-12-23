// 职责: 验证预热任务按项目分组、可取消、按更新时间增量扫描并跳过不可见追踪。
// 关联文件:
//   internal/server/biz/ri_preheat.go
//   internal/server/biz/round_insight_pg_test.go

package biz

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
)

type riTestHooks []fx.Hook

func (h *riTestHooks) Append(hook fx.Hook) { *h = append(*h, hook) }

func TestRoundPreheatLifecycle(t *testing.T) {
	var h riTestHooks
	s := &RoundInsightService{}
	registerRoundPreheat(&h, s)
	require.Empty(t, h)
	s.index = &riDiskIndex{}
	registerRoundPreheat(&h, s)
	require.Len(t, h, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	require.NoError(t, h[0].OnStart(ctx))
	require.NoError(t, h[0].OnStop(ctx))
	cancel()
	require.False(t, riPreheatWait(ctx, time.Minute))
}

func TestRoundPreheatGroups(t *testing.T) {
	rows := []*ent.Request{{ProjectID: 0, TraceID: 1, UserAgent: "deepseek-harness"}, {ProjectID: 1, TraceID: 1, UserAgent: "tool-deepseek-harness"}, {ProjectID: 1, UserAgent: "deepseek-harness"}}
	for i := 1; i <= 18; i++ {
		rows = append(rows, &ent.Request{ID: i, ProjectID: 1 + i%2, TraceID: 3, UserAgent: " DeepSeek-Harness/1.0"})
	}
	groups := riPreheatGroups(rows)
	require.Len(t, groups, 4)
	seen := map[int]bool{}
	for _, batch := range groups {
		require.LessOrEqual(t, len(batch), riPreheatBatch)
		for _, r := range batch {
			require.Equal(t, batch[0].ProjectID, r.ProjectID)
			require.Positive(t, r.ID)
			require.False(t, seen[r.ID])
			seen[r.ID] = true
		}
	}
	require.Len(t, seen, 18)
}

func TestRoundPreheatPG(t *testing.T) {
	f := newRoundFixture(t)
	f.t0 = time.Now().UTC().Add(-time.Hour)
	tr := f.trace(f.projA, "ri-preheat", trace.KindUser)
	aux := f.trace(f.projA, "ri-preheat-aux", trace.KindAuxiliary)
	early := f.call(f.projA, tr, callSpec{agent: "DeepSeek-Harness/2", status: request.StatusCompleted, latency: 1})
	recent := f.call(f.projA, tr, callSpec{agent: "deepseek-harness", at: 10 * time.Minute, status: request.StatusCanceled, latency: 1})
	f.call(f.projA, tr, callSpec{agent: "codex", status: request.StatusCompleted})
	f.call(f.projA, tr, callSpec{agent: "deepseek-harness", status: request.StatusProcessing})
	f.call(f.projA, tr, callSpec{agent: "deepseek-harness", at: -8 * 24 * time.Hour, status: request.StatusCompleted})
	f.call(f.projA, aux, callSpec{agent: "deepseek-harness", status: request.StatusCompleted})
	end := f.t0.Add(30 * time.Minute)
	rows, err := riPreheatRows(context.Background(), f.client, time.Time{}, end, 0)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, recent.ID, rows[0].ID)
	require.Empty(t, rows[0].RequestBody)
	rows, err = riPreheatRows(context.Background(), f.client, time.Time{}, end, recent.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, early.ID, rows[0].ID)
	rows, err = riPreheatRows(context.Background(), f.client, f.t0.Add(time.Minute), end, 0)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, recent.ID, rows[0].ID)
	require.NoError(t, f.svc.enableIndex(t.TempDir() + "/index"))
	for _, want := range []int{2, 0} {
		next, n, added, err := f.svc.preheatRoundPage(context.Background(), time.Time{}, end, 0)
		require.NoError(t, err)
		require.Zero(t, next)
		require.Equal(t, 2, n)
		require.Equal(t, want, added)
		f.svc.turns.Purge()
	}
}
