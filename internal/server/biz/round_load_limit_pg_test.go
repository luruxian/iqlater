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
