// 职责: 在真实 PostgreSQL 上验证轮次洞察的加载上限：按 trace 计数、跳过超大 trace、总量截断与可见范围。
// 关联文件:
//   internal/server/biz/round_load_limit.go
//   internal/server/biz/round_insight.go
//   internal/server/biz/ri_snapshots.go
//   internal/server/biz/round_insight_pg_test.go
// 注意事项:
//   通过改小 loadLimits 触发上限，不造几万条数据。

package biz

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
)

// sizedTrace stores a user trace with the given number of completed requests and returns its database ID.
func sizedTrace(f *roundFixture, id string, calls int) int {
	f.t.Helper()
	tr := f.trace(f.projA, id, trace.KindUser)
	for i := range calls {
		f.call(f.projA, tr, callSpec{at: time.Duration(i) * time.Second, status: request.StatusCompleted, latency: 100})
	}
	return tr.ID
}

func TestSelectLoadableTraces(t *testing.T) {
	tests := []struct {
		name      string
		sizes     []int
		budget    int
		keep      []int
		oversized int
		cut       bool
	}{
		{"at_trace_limit", []int{3}, 10, []int{0}, 0, false},
		{"over_trace_limit", []int{4}, 10, nil, 1, false},
		{"oversized_in_the_middle", []int{1, 4, 2}, 10, []int{0, 2}, 1, false},
		{"at_total_limit", []int{2, 3}, 5, []int{0, 1}, 0, false},
		{"stops_at_total_limit", []int{2, 3, 1}, 4, []int{0}, 0, true},
		{"no_visible_requests", []int{0, 1}, 10, []int{1}, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRoundFixture(t)
			f.svc.loadLimits.perTrace = 3
			ids := make([]int, 0, len(tt.sizes))
			for i, n := range tt.sizes {
				ids = append(ids, sizedTrace(f, fmt.Sprintf("trace-%d", i), n))
			}

			got, err := f.svc.selectLoadableTraces(f.ctx, f.client, ids, tt.budget)
			require.NoError(t, err)

			var want []int
			for _, i := range tt.keep {
				want = append(want, ids[i])
			}
			require.Equal(t, want, got.ids)
			require.Equal(t, tt.oversized, got.oversized)
			require.Equal(t, tt.cut, got.cut)
		})
	}
}

// Another member's calls must not hide a member's own rounds.
func TestSelectLoadableTraces_CountsOnlyVisibleRequests(t *testing.T) {
	f := newRoundFixture(t)
	f.svc.loadLimits.perTrace = 3
	tr := f.trace(f.projA, "shared", trace.KindUser)
	for i, user := range []int{7, 7, 8, 8, 8} {
		f.call(f.projA, tr, callSpec{at: time.Duration(i) * time.Second, status: request.StatusCompleted, latency: 100, userID: user})
	}
	member := contexts.WithUser(contexts.WithProjectID(authz.NewUserContext(ent.NewContext(context.Background(), f.client), 7), f.projA), &ent.User{
		ID:    7,
		Edges: ent.UserEdges{ProjectUsers: []*ent.UserProject{{UserID: 7, ProjectID: f.projA, Scopes: []string{"read_requests"}}}},
	})

	got, err := f.svc.selectLoadableTraces(member, f.client, []int{tr.ID}, 10)
	require.NoError(t, err)
	require.Equal(t, roundTraceSelection{ids: []int{tr.ID}}, got)

	got, err = f.svc.selectLoadableTraces(f.ctx, f.client, []int{tr.ID}, 10)
	require.NoError(t, err)
	require.Equal(t, roundTraceSelection{oversized: 1}, got)
}

// windowed narrows the list to the hour that starts at t0, so calls stored before t0 are history.
func (f *roundFixture) windowed() RoundInsightsInput {
	return RoundInsightsInput{StartTime: f.t0, EndTime: f.t0.Add(time.Hour)}
}

// callsAt stores one completed request per offset from t0.
func (f *roundFixture) callsAt(tr *ent.Trace, offsets ...time.Duration) []*ent.Request {
	f.t.Helper()
	out := make([]*ent.Request, 0, len(offsets))
	for _, at := range offsets {
		out = append(out, f.call(f.projA, tr, callSpec{at: at, status: request.StatusCompleted, latency: 100}))
	}
	return out
}

func listedTraces(res *RoundInsightsResult) []int {
	var ids []int
	for _, r := range res.Rounds {
		ids = append(ids, r.TraceGUID.ID)
	}
	return ids
}

func TestListRounds_SkipsOversizedTrace(t *testing.T) {
	f := newRoundFixture(t)
	f.svc.loadLimits = roundLoadLimits{perTrace: 3, total: 10}
	big := f.trace(f.projA, "big", trace.KindUser)
	f.callsAt(big, -3*time.Minute, -2*time.Minute, -time.Minute, time.Minute)
	small := f.trace(f.projA, "small", trace.KindUser)
	f.callsAt(small, 2*time.Minute)

	res, err := f.svc.ListRounds(f.ctx, f.windowed())
	require.NoError(t, err)
	require.Equal(t, []int{small.ID}, listedTraces(res))
	require.Equal(t, 1, res.OversizedTraces)
	// Truncated tells people to narrow the time range, which cannot bring an oversized trace back.
	require.False(t, res.Summary.Coverage.Truncated)
	require.False(t, res.SessionsTruncated)
}

func TestListRounds_KeepsNewestTracesWithinTotal(t *testing.T) {
	f := newRoundFixture(t)
	f.svc.loadLimits = roundLoadLimits{perTrace: 3, total: 3}
	// The newer trace is stored first, so database order cannot pass for recency.
	newer := f.trace(f.projA, "newer", trace.KindUser)
	f.callsAt(newer, 10*time.Minute, 11*time.Minute)
	older := f.trace(f.projA, "older", trace.KindUser)
	f.callsAt(older, time.Minute, 2*time.Minute)

	res, err := f.svc.ListRounds(f.ctx, f.windowed())
	require.NoError(t, err)
	require.Equal(t, []int{newer.ID}, listedTraces(res))
	require.True(t, res.Summary.Coverage.Truncated)
	require.Zero(t, res.OversizedTraces)
}

func TestListRounds_AllTracesOversized(t *testing.T) {
	f := newRoundFixture(t)
	f.svc.loadLimits = roundLoadLimits{perTrace: 1, total: 10}
	f.callsAt(f.trace(f.projA, "big", trace.KindUser), time.Minute, 2*time.Minute)

	res, err := f.svc.ListRounds(f.ctx, f.windowed())
	require.NoError(t, err)
	require.Empty(t, res.Rounds)
	require.Empty(t, res.Sessions)
	require.False(t, res.SessionsTruncated)
	require.Equal(t, 1, res.OversizedTraces)
}

func TestListRounds_WithinLimits(t *testing.T) {
	f := newRoundFixture(t)
	f.svc.loadLimits = roundLoadLimits{perTrace: 2, total: 4}
	f.callsAt(f.trace(f.projA, "a", trace.KindUser), time.Minute, 2*time.Minute)
	f.callsAt(f.trace(f.projA, "b", trace.KindUser), 3*time.Minute, 4*time.Minute)

	res, err := f.svc.ListRounds(f.ctx, f.windowed())
	require.NoError(t, err)
	require.Len(t, res.Rounds, 2)
	require.False(t, res.Summary.Coverage.Truncated)
	require.False(t, res.SessionsTruncated)
	require.Zero(t, res.OversizedTraces)
}

func TestRoundDetail_OversizedTrace(t *testing.T) {
	f := newRoundFixture(t)
	tr := f.trace(f.projA, "big", trace.KindUser)
	calls := f.callsAt(tr, 0, time.Minute, 2*time.Minute, 33*time.Minute)
	ids := []objects.GUID{traceGUID(tr.ID), {Type: ent.TypeRequest, ID: calls[3].ID}}

	f.svc.loadLimits.perTrace = 3
	for _, id := range ids {
		_, err := f.svc.RoundDetail(f.ctx, id)
		var coded *xerrors.CodedError
		require.ErrorAs(t, err, &coded)
		require.Contains(t, err.Error(), "this session has too many calls to analyze")
	}

	f.svc.loadLimits.perTrace = 4
	for i, want := range []int{3, 1} {
		detail, err := f.svc.RoundDetail(f.ctx, ids[i])
		require.NoError(t, err)
		require.NotNil(t, detail)
		require.Len(t, detail.Calls, want)
	}
}

// siblingTraces stores an anchor and a newer sibling trace in one thread.
func (f *roundFixture) siblingTraces(anchorCalls, siblingCalls int) (anchor, sibling *ent.Trace) {
	f.t.Helper()
	th := f.client.Thread.Create().SetProjectID(f.projA).SetThreadID("shared-thread").SaveX(f.ctx)
	create := func(id string, calls int, from time.Duration) *ent.Trace {
		tr := f.client.Trace.Create().SetProjectID(f.projA).SetThreadID(th.ID).SetTraceID(id).SetKind(trace.KindUser).SaveX(f.ctx)
		for i := range calls {
			f.callsAt(tr, from+time.Duration(i)*time.Second)
		}
		return tr
	}
	return create("anchor", anchorCalls, 0), create("sibling", siblingCalls, 10*time.Minute)
}

func TestSessionSnapshots_OversizedSibling(t *testing.T) {
	f := newRoundFixture(t)
	f.svc.loadLimits = roundLoadLimits{perTrace: 3, total: 10}
	anchor, _ := f.siblingTraces(1, 4)

	snap, err := f.svc.SessionSnapshots(f.ctx, traceGUID(anchor.ID))
	require.NoError(t, err)
	require.True(t, snap.Truncated)
	require.Len(t, snap.Rounds, 1)
	require.Equal(t, traceGUID(anchor.ID), snap.Rounds[0].RoundID)
}

func TestSessionSnapshots_AnchorUsesBudgetFirst(t *testing.T) {
	f := newRoundFixture(t)
	f.svc.loadLimits = roundLoadLimits{perTrace: 3, total: 4}
	anchor, _ := f.siblingTraces(3, 2)

	snap, err := f.svc.SessionSnapshots(f.ctx, traceGUID(anchor.ID))
	require.NoError(t, err)
	require.True(t, snap.Truncated)
	require.Len(t, snap.Rounds, 1)
	require.Equal(t, traceGUID(anchor.ID), snap.Rounds[0].RoundID)
}
