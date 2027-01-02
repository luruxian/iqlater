// 职责: 从可见轮次定位整个会话的请求快照，只返回每轮最后一步的元数据。
// 关联文件:
//   internal/server/biz/round_sessions.go
//   internal/server/biz/round_insight.go
//   internal/server/biz/ri_attribution.go
//   internal/server/biz/round_load_limit.go
//   internal/server/gql/round_insight.graphql
// 注意事项: 会话按线程、客户端、成员及辅助任务分组；Codex 子代理再按自己的 thread_id 摘要区分；不能把客户端提供的会话键当作授权依据。

package biz

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/objects"
)

type RoundSnapshot struct {
	RoundID, RequestID objects.GUID
	StartedAt          time.Time
	StepCount          int
}

type RoundSnapshotIndex struct {
	Rounds    []*RoundSnapshot
	Truncated bool
	// key is the stable session identity (see roundSessionKey); it never reaches the browser.
	key string
}

func (s *RoundInsightService) SessionSnapshots(ctx context.Context, anchor objects.GUID) (*RoundSnapshotIndex, error) {
	return s.sessionIndex(ctx, anchor, nil)
}

// Reuse the same authorized segments for the snapshot picker and attribution.
// Callers must not retain the request objects beyond this query.
func (s *RoundInsightService) sessionIndex(ctx context.Context, anchor objects.GUID, visit func(objects.GUID, []*riCall)) (*RoundSnapshotIndex, error) {
	tr, segments, n, err := s.resolveRound(ctx, anchor)
	if err != nil || len(segments) == 0 {
		return nil, err
	}
	first := segments[n].calls[0]
	key := roundSessionKey(tr, segments[n])
	out := &RoundSnapshotIndex{key: key}
	appendRounds := func(t riTrace, parts []harnessSegment) {
		for i, part := range parts {
			start := part.calls[0]
			if roundSessionKey(t, part) != key {
				continue
			}
			last := part.calls[len(part.calls)-1].req
			id := roundIdentity(t.id, start.req.ID, i)
			if visit != nil {
				visit(id, part.calls)
			}
			out.Rounds = append(out.Rounds, &RoundSnapshot{
				RoundID:   id,
				RequestID: objects.GUID{Type: ent.TypeRequest, ID: last.ID},
				StartedAt: last.CreatedAt, StepCount: len(part.calls),
			})
		}
	}
	appendRounds(tr, segments)
	if tr.threadID == 0 {
		return out, nil
	}

	// Include sibling traces only through authorized project requests. Entire traces
	// are segmented, never a time slice that could change a round's canonical ID.
	client := s.entFromContext(ctx)
	project := first.req.ProjectID
	rows, err := client.Request.Query().Where(request.ProjectIDEQ(project), request.TraceIDNEQ(tr.id),
		request.HasTraceWith(trace.ThreadIDEQ(tr.threadID), trace.ProjectIDEQ(project)), visibleRoundRequest()).
		Select(request.FieldID, request.FieldTraceID).Order(ent.Desc(request.FieldCreatedAt), ent.Desc(request.FieldID)).
		Limit(roundInsightMaxCalls + 1).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("query session requests: %w", err)
	}
	out.Truncated = len(rows) > roundInsightMaxCalls
	seen := make(map[int]bool)
	var ids []int
	for _, row := range rows[:min(len(rows), roundInsightMaxCalls)] {
		if !seen[row.TraceID] {
			ids = append(ids, row.TraceID)
			seen[row.TraceID] = true
		}
	}
	// The anchor trace is already loaded, so its calls come out of the budget first.
	budget := s.loadLimits.total
	for _, part := range segments {
		budget -= len(part.calls)
	}
	selection, err := s.selectLoadableTraces(ctx, client, ids, max(budget, 0))
	if err != nil {
		return nil, err
	}
	ids = selection.ids
	out.Truncated = out.Truncated || selection.cut || selection.oversized > 0
	traces, err := s.loadTraces(ctx, client, ids)
	if err != nil {
		return nil, err
	}
	calls, err := s.loadCalls(ctx, client, ids)
	if err != nil {
		return nil, err
	}
	agents, err := s.loadRoundAgents(ctx, client, calls, traces)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		t, ok := traces[id]
		if !ok || t.threadID != tr.threadID {
			continue
		}
		parts, err := s.sessionSegments(ctx, client, calls[id], t, agents)
		if err != nil {
			return nil, err
		}
		appendRounds(t, parts)
	}
	sort.Slice(out.Rounds, func(i, j int) bool {
		a, b := out.Rounds[i], out.Rounds[j]
		if a.StartedAt.Equal(b.StartedAt) {
			return a.RequestID.ID < b.RequestID.ID
		}
		return a.StartedAt.Before(b.StartedAt)
	})
	return out, nil
}
