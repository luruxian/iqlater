// 职责: 验证按部门计算阈值、classify 判定与 JudgeAll 的写回行为。
// 关联文件:
//   internal/server/biz/thread_consumption_judge.go
//   internal/server/biz/pg_test_helper_test.go
// 注意事项:
//   只用 PostgreSQL 测试库；未设置 AXONHUB_TEST_PG_DSN 时跳过。判定类测试直接写汇总列造数。

package biz

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/thread"
)

type judgeFixture struct {
	t      *testing.T
	svc    *ThreadConsumptionService
	client *ent.Client
	ctx    context.Context
	now    time.Time
	seq    int
}

func newJudgeFixture(t *testing.T) *judgeFixture {
	svc, client := newPGTestConsumptionService(t)
	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), client))

	return &judgeFixture{t: t, svc: svc, client: client, ctx: ctx, now: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
}

func (f *judgeFixture) windowStart() time.Time { return f.now.AddDate(0, 0, -30) }

func (f *judgeFixture) project(name string) int {
	return f.client.Project.Create().SetName(name).SetStatus(project.StatusActive).SaveX(f.ctx).ID
}

// thread creates an in-window thread with the given summary columns.
func (f *judgeFixture) thread(projectID int, turns int64, costPerTurn, tokensPerTurn float64) *ent.Thread {
	f.seq++

	return f.client.Thread.Create().SetProjectID(projectID).SetThreadID(fmt.Sprintf("t%d", f.seq)).
		SetUserTurnCount(turns).SetCostPerTurn(costPerTurn).SetTokensPerTurn(tokensPerTurn).
		SetLastUsageAt(f.now.Add(-time.Hour)).SaveX(f.ctx)
}

func (f *judgeFixture) mark(th *ent.Thread) thread.HighConsumption {
	return f.client.Thread.GetX(f.ctx, th.ID).HighConsumption
}

func judgeSettings() HighConsumptionSettings {
	h := DefaultHighConsumptionSettings
	h.MinSampleSize = 4
	h.TopPercent = 50

	return h
}

func TestProjectThresholds_Percentile(t *testing.T) {
	f := newJudgeFixture(t)
	p := f.project("a")

	for _, c := range []float64{1, 2, 3, 4} {
		f.thread(p, 3, c, c*1000)
	}

	h := judgeSettings()
	got, err := f.svc.projectThresholds(f.ctx, h, f.windowStart())
	require.NoError(t, err)
	require.False(t, got[p].InsufficientSample)
	require.InDelta(t, 2.5, *got[p].CostPerTurn, 1e-9)
	require.InDelta(t, 2500, *got[p].TokensPerTurn, 1e-6)

	h.TopPercent = 5
	got, err = f.svc.projectThresholds(f.ctx, h, f.windowStart())
	require.NoError(t, err)
	require.InDelta(t, 3.85, *got[p].CostPerTurn, 1e-9)
}

func TestProjectThresholds_InsufficientSample(t *testing.T) {
	f := newJudgeFixture(t)
	p := f.project("a")

	for i := 0; i < 19; i++ {
		f.thread(p, 3, float64(i+1), 1000)
	}

	h := judgeSettings()
	h.MinSampleSize = 20
	got, err := f.svc.projectThresholds(f.ctx, h, f.windowStart())
	require.NoError(t, err)
	require.True(t, got[p].InsufficientSample)
	require.Nil(t, got[p].CostPerTurn)
	require.Nil(t, got[p].TokensPerTurn)
	require.Equal(t, 19, got[p].SampleSize)
}

func TestProjectThresholds_ExcludesFewTurns(t *testing.T) {
	f := newJudgeFixture(t)
	p := f.project("a")

	for i := 0; i < 20; i++ {
		f.thread(p, 3, 1, 1000)
	}

	for i := 0; i < 5; i++ {
		f.thread(p, 2, 1000, 1000000)
	}

	h := judgeSettings()
	h.MinSampleSize = 20
	got, err := f.svc.projectThresholds(f.ctx, h, f.windowStart())
	require.NoError(t, err)
	require.Equal(t, 20, got[p].SampleSize)
	require.InDelta(t, 1.0, *got[p].CostPerTurn, 1e-9)
}

func TestProjectThresholds_NoQualifyingSampleStillListed(t *testing.T) {
	f := newJudgeFixture(t)
	p := f.project("a")
	f.thread(p, 1, 5, 5)

	got, err := f.svc.projectThresholds(f.ctx, judgeSettings(), f.windowStart())
	require.NoError(t, err)
	require.Contains(t, got, p)
	require.Equal(t, 0, got[p].SampleSize)
	require.True(t, got[p].InsufficientSample)
	require.Nil(t, got[p].CostPerTurn)
}

func TestClassify(t *testing.T) {
	h := DefaultHighConsumptionSettings
	h.MinCostPerTurn = 1.0
	h.MinTokensPerTurn = 250000
	full := ProjectConsumptionThreshold{CostPerTurn: fp(2.0), TokensPerTurn: fp(300000)}
	low := ProjectConsumptionThreshold{CostPerTurn: fp(0.8), TokensPerTurn: fp(300000)}
	insufficient := ProjectConsumptionThreshold{InsufficientSample: true}

	tests := []struct {
		name string
		th   threadPerTurn
		pt   ProjectConsumptionThreshold
		want thread.HighConsumption
	}{
		{"cost at threshold", threadPerTurn{Turns: 3, CostPerTurn: 2.0, TokensPerTurn: 1000}, full, thread.HighConsumptionCost},
		{"tokens at threshold", threadPerTurn{Turns: 3, CostPerTurn: 0.5, TokensPerTurn: 300000}, full, thread.HighConsumptionTokens},
		{"both", threadPerTurn{Turns: 3, CostPerTurn: 3, TokensPerTurn: 400000}, full, thread.HighConsumptionBoth},
		{"above minimum below threshold", threadPerTurn{Turns: 3, CostPerTurn: 1.5, TokensPerTurn: 1000}, full, thread.HighConsumptionNone},
		{"above threshold below minimum", threadPerTurn{Turns: 3, CostPerTurn: 0.9, TokensPerTurn: 1000}, low, thread.HighConsumptionNone},
		{"insufficient sample uses minimum", threadPerTurn{Turns: 3, CostPerTurn: 1.0, TokensPerTurn: 1000}, insufficient, thread.HighConsumptionCost},
		{"zero turns", threadPerTurn{Turns: 0, CostPerTurn: 9, TokensPerTurn: 9e6}, full, thread.HighConsumptionNone},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, classify(tt.th, tt.pt, h))
		})
	}
}

func TestJudge_ProjectsIsolated(t *testing.T) {
	f := newJudgeFixture(t)
	a, b := f.project("a"), f.project("b")
	h := DefaultHighConsumptionSettings
	h.MinSampleSize = 20
	h.TopPercent = 5
	h.MinCostPerTurn = 1
	h.MinTokensPerTurn = 1e12

	var as, bs []*ent.Thread

	for i := 1; i <= 25; i++ {
		as = append(as, f.thread(a, 3, float64(i), 1))
		bs = append(bs, f.thread(b, 3, float64(99+i), 1))
	}

	require.NoError(t, f.svc.JudgeAll(f.ctx, h, f.windowStart()))

	// P95 of 1..25 is 23.8, so only 24 and 25 qualify.
	for i, th := range as {
		want := thread.HighConsumptionNone
		if i+1 >= 24 {
			want = thread.HighConsumptionCost
		}

		require.Equal(t, want, f.mark(th), "A cost %d", i+1)
	}

	// P95 of 100..124 is 122.8, so only 123 and 124 qualify.
	for i, th := range bs {
		want := thread.HighConsumptionNone
		if i+1 >= 24 {
			want = thread.HighConsumptionCost
		}

		require.Equal(t, want, f.mark(th), "B cost %d", i+100)
	}

	th, ok := f.svc.Threshold(a)
	require.True(t, ok)
	require.Equal(t, 25, th.SampleSize)
	require.True(t, f.svc.ThresholdsReady())
}

func TestJudge_AllUnpriced(t *testing.T) {
	f := newJudgeFixture(t)
	p := f.project("a")
	h := judgeSettings()
	h.MinTokensPerTurn = 1000

	var ths []*ent.Thread

	for i := 0; i < 5; i++ {
		th := f.client.Thread.Create().SetProjectID(p).SetThreadID(fmt.Sprintf("u%d", i)).
			SetUserTurnCount(3).SetTotalCost(0).SetUnpricedCallCount(4).
			SetCostPerTurn(0).SetTokensPerTurn(float64(1000000 * (i + 1))).
			SetLastUsageAt(f.now.Add(-time.Hour)).SaveX(f.ctx)
		ths = append(ths, th)
	}

	require.NoError(t, f.svc.JudgeAll(f.ctx, h, f.windowStart()))

	for _, th := range ths {
		got := f.mark(th)
		require.NotEqual(t, thread.HighConsumptionCost, got)
		require.NotEqual(t, thread.HighConsumptionBoth, got)
	}

	require.Equal(t, thread.HighConsumptionTokens, f.mark(ths[4]))
}

func TestJudge_OutOfWindowCleared(t *testing.T) {
	f := newJudgeFixture(t)
	p := f.project("a")
	old := f.client.Thread.Create().SetProjectID(p).SetThreadID("old").
		SetHighConsumption(thread.HighConsumptionBoth).
		SetLastUsageAt(f.windowStart().Add(-time.Hour)).SaveX(f.ctx)
	never := f.client.Thread.Create().SetProjectID(p).SetThreadID("never").
		SetHighConsumption(thread.HighConsumptionCost).SaveX(f.ctx)

	require.NoError(t, f.svc.JudgeAll(f.ctx, judgeSettings(), f.windowStart()))
	require.Equal(t, thread.HighConsumptionNone, f.mark(old))
	require.Equal(t, thread.HighConsumptionNone, f.mark(never))
}

func TestJudge_DisabledClearsAll(t *testing.T) {
	f := newJudgeFixture(t)
	p := f.project("a")
	th := f.thread(p, 3, 5, 5)
	f.client.Thread.UpdateOneID(th.ID).SetHighConsumption(thread.HighConsumptionBoth).ExecX(f.ctx)

	h := judgeSettings()
	require.NoError(t, f.svc.JudgeAll(f.ctx, h, f.windowStart()))
	_, ok := f.svc.Threshold(p)
	require.True(t, ok)

	h.Enabled = false
	require.NoError(t, f.svc.JudgeAll(f.ctx, h, f.windowStart()))
	require.Equal(t, thread.HighConsumptionNone, f.mark(th))

	_, ok = f.svc.Threshold(p)
	require.False(t, ok)
}

func TestJudge_MarksKeepUpdatedAt(t *testing.T) {
	f := newJudgeFixture(t)
	p := f.project("a")
	past := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	var ths []*ent.Thread

	for _, c := range []float64{1, 2, 3, 4} {
		ths = append(ths, f.client.Thread.Create().SetProjectID(p).SetThreadID(fmt.Sprintf("k%v", c)).
			SetUserTurnCount(3).SetCostPerTurn(c).SetTokensPerTurn(c*1e6).
			SetLastUsageAt(f.now.Add(-time.Hour)).SetUpdatedAt(past).SaveX(f.ctx))
	}

	old := f.client.Thread.Create().SetProjectID(p).SetThreadID("old").
		SetHighConsumption(thread.HighConsumptionBoth).
		SetLastUsageAt(f.windowStart().Add(-time.Hour)).SetUpdatedAt(past).SaveX(f.ctx)

	require.NoError(t, f.svc.JudgeAll(f.ctx, judgeSettings(), f.windowStart()))

	require.Equal(t, thread.HighConsumptionBoth, f.mark(ths[3]))
	require.Equal(t, thread.HighConsumptionNone, f.mark(old))

	for _, th := range append(ths, old) {
		require.True(t, past.Equal(f.client.Thread.GetX(f.ctx, th.ID).UpdatedAt), "thread %s", th.ThreadID)
	}
}
