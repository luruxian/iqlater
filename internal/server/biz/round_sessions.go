// 职责: 归组会话并为轮次列表与详情提供相同的边界。
// 关联文件:
//
//	internal/server/biz/round_insight.go
//	internal/server/biz/round_session_split.go
//	internal/server/biz/cx_subagent.go
//	internal/server/biz/request.go
//
// 注意事项: 缓存只存已授权请求的提取结果，使用前必须先通过请求可见性查询。
package biz

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/requestbodychunk"
	"github.com/looplj/axonhub/internal/ent/requestbodychunkref"
	"github.com/looplj/axonhub/internal/objects"
)

type turnCacheKey struct {
	project, id int
	updated     int64
}

type cachedTurn struct {
	info    harnessTurnInfo
	expires time.Time
}

// roundAgents holds what request headers say about subagents, by request ID.
type roundAgents struct {
	cc map[int]string
	cx map[int]cxAgent
}

func (s *RoundInsightService) loadRoundAgents(ctx context.Context, client *ent.Client, callsByTrace map[int][]*riCall, traces map[int]riTrace) (roundAgents, error) {
	cc, err := s.ccAgentIDs(ctx, client, callsByTrace, traces)
	if err != nil {
		return roundAgents{}, err
	}
	cx, err := s.cxAgents(ctx, client, callsByTrace, traces)
	if err != nil {
		return roundAgents{}, err
	}
	return roundAgents{cc: cc, cx: cx}, nil
}

// sessionSegments splits one trace into rounds. agents comes from loadRoundAgents, queried once for all traces.
func (s *RoundInsightService) sessionSegments(ctx context.Context, client *ent.Client, calls []*riCall, tr riTrace, agents roundAgents) ([]harnessSegment, error) {
	if len(calls) == 0 {
		return nil, nil
	}
	sortCalls(calls)
	var segments []harnessSegment
	for start := 0; start < len(calls); {
		end := start + 1
		for end < len(calls) && calls[end].userID == calls[start].userID && roundClient(calls[end].req.UserAgent, "") == roundClient(calls[start].req.UserAgent, "") {
			end++
		}
		parts, err := s.clientSegments(ctx, client, calls[start:end], tr, agents)
		if err != nil {
			return nil, err
		}
		segments = append(segments, parts...)
		start = end
	}
	return segments, nil
}

func (s *RoundInsightService) clientSegments(ctx context.Context, client *ent.Client, calls []*riCall, tr riTrace, agents roundAgents) ([]harnessSegment, error) {
	if roundClient(calls[0].req.UserAgent, tr.traceID) == "claude-code" {
		return ccSegments(calls, tr, agents.cc), nil
	}
	if roundClient(calls[0].req.UserAgent, "") != "harness" {
		return cxSegments(calls, agents.cx), nil
	}

	infos, _, err := s.turnInfos(ctx, client, calls)
	if err != nil {
		return nil, err
	}
	return splitHarnessCalls(calls, func(id int) harnessTurnInfo { return infos[id] }), nil
}

func (s *RoundInsightService) turnInfos(ctx context.Context, client *ent.Client, calls []*riCall) (map[int]harnessTurnInfo, int, error) {
	// Only authorized IDs from loadCalls are eligible. Don't hold full histories in memory.
	count := 0
	infos := make(map[int]harnessTurnInfo, len(calls))
	var missing []int
	now := time.Now()
	for _, c := range calls {
		r := c.req
		key := turnCacheKey{r.ProjectID, r.ID, r.UpdatedAt.UnixNano()}
		if entry, ok := s.turns.Get(key); ok && entry.expires.After(now) {
			infos[r.ID] = entry.info
		} else if info, ok := s.index.load(key); ok {
			infos[r.ID] = info
			s.turns.Add(key, cachedTurn{info, now.Add(30 * time.Minute)})
		} else {
			missing = append(missing, r.ID)
		}
	}
	for _, ids := range chunkInts(missing, 16) {
		rows, err := client.Request.Query().Where(request.ProjectIDEQ(calls[0].req.ProjectID), request.IDIn(ids...)).Select(request.FieldID, request.FieldProjectID, request.FieldUpdatedAt, request.FieldStatus, request.FieldRequestBody, request.FieldRequestBodyChunked, request.FieldDataStorageID).All(ctx)
		if err != nil {
			return nil, count, fmt.Errorf("load visible turn metadata: %w", err)
		}
		refs, err := visibleTurnChunks(ctx, client, rows, calls[0].req.ProjectID)
		if err != nil {
			return nil, count, err
		}
		for _, r := range rows {
			if err := ctx.Err(); err != nil {
				return nil, count, err
			}
			body, ok := s.assembleTurnBody(ctx, r, refs[r.ID])
			if !ok {
				continue
			}
			info := harnessTurn(body)
			infos[r.ID] = info
			count++
			key := turnCacheKey{r.ProjectID, r.ID, r.UpdatedAt.UnixNano()}
			if r.Status == request.StatusCompleted || r.Status == request.StatusFailed || r.Status == request.StatusCanceled {
				s.index.save(key, info)
			}
			s.turns.Add(key, cachedTurn{info, now.Add(30 * time.Minute)})
		}
	}
	return infos, count, nil
}

// assembleTurnBody reads an authorized request's own body, inline, chunked or external.
// A missing, corrupt or placeholder body reports false.
func (s *RoundInsightService) assembleTurnBody(ctx context.Context, r *ent.Request, refs []*ent.RequestBodyChunkRef) ([]byte, bool) {
	var body []byte
	var err error
	if r.RequestBodyChunked {
		var m requestBodyManifest
		if json.Unmarshal(r.RequestBody, &m) != nil || m.Version != 1 || m.Size < requestBodyChunkThreshold || m.Chunks < 1 {
			return nil, false
		}
		body, err = assembleRequestBody(m, refs)
	} else {
		body, err = s.requestService.LoadRequestBody(ctx, r)
	}
	if err != nil || len(body) <= 4 {
		return nil, false
	}
	return body, true
}

// ccBodyLoadHook lets tests count Claude Code body reads.
var ccBodyLoadHook func()

// loadTurnBody reads one authorized request's body for delegation parsing.
// A missing or unusable body is nil without an error.
func (s *RoundInsightService) loadTurnBody(ctx context.Context, client *ent.Client, r *ent.Request) ([]byte, error) {
	if ccBodyLoadHook != nil {
		ccBodyLoadHook()
	}
	row, err := client.Request.Query().Where(request.ProjectIDEQ(r.ProjectID), request.IDEQ(r.ID)).Select(request.FieldID, request.FieldProjectID, request.FieldUpdatedAt, request.FieldStatus, request.FieldRequestBody, request.FieldRequestBodyChunked, request.FieldDataStorageID).Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("load turn body: %w", err)
	}
	refs, err := visibleTurnChunks(ctx, client, []*ent.Request{row}, r.ProjectID)
	if err != nil {
		return nil, fmt.Errorf("load turn body chunks: %w", err)
	}
	body, _ := s.assembleTurnBody(ctx, row, refs[row.ID])
	return body, nil
}

// Only fetch chunks belonging to previously authorized request rows, never execution bodies.
// Eager loading deduplicates the large common prefix across consecutive calls.
func visibleTurnChunks(ctx context.Context, client *ent.Client, rows []*ent.Request, project int) (map[int][]*ent.RequestBodyChunkRef, error) {
	var ids []int
	for _, r := range rows {
		if r.RequestBodyChunked && r.ProjectID == project {
			ids = append(ids, r.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return authz.RunAsHost(ctx, client, "load authorized round history chunks", func(host context.Context) (map[int][]*ent.RequestBodyChunkRef, error) {
		refs, err := client.RequestBodyChunkRef.Query().Where(requestbodychunkref.RequestIDIn(ids...), requestbodychunkref.ExecutionIDIsNil()).
			Order(ent.Asc(requestbodychunkref.FieldPosition)).WithChunk(func(q *ent.RequestBodyChunkQuery) { q.Where(requestbodychunk.ProjectIDEQ(project)) }).All(host)
		if err != nil {
			return nil, err
		}
		out := make(map[int][]*ent.RequestBodyChunkRef)
		for _, ref := range refs {
			out[*ref.RequestID] = append(out[*ref.RequestID], ref)
		}
		return out, nil
	})
}

func setTurnPreview(round *RoundInsight, seg harnessSegment) {
	round.Estimated = seg.estimated
	if seg.query != "" || seg.auxiliary {
		round.OpeningPreview = &seg.query
	}
}

func sessionFor(groups map[string]*RoundSession, tr riTrace, seg harnessSegment) *RoundSession {
	key := roundSessionKey(tr, seg)
	if g := groups[key]; g != nil {
		return g
	}
	g := &RoundSession{Key: key, Client: roundClient(seg.calls[0].req.UserAgent, tr.traceID), Auxiliary: seg.auxiliary, Summary: &RoundInsightSummary{Coverage: &RoundInsightCoverage{}}}
	if !seg.auxiliary && tr.threadID != 0 {
		g.ThreadID = &objects.GUID{Type: ent.TypeThread, ID: tr.threadID}
	}
	groups[key] = g
	return g
}

func roundSessionKey(tr riTrace, seg harnessSegment) string {
	first, auxiliary := seg.calls[0], seg.auxiliary
	client := roundClient(first.req.UserAgent, tr.traceID)
	if seg.cx != nil {
		// A Codex subagent keeps its own thread_id across tasks. Hash it: keys reach the browser.
		// Without a thread, snapshots cannot find sibling traces, so don't merge them here either.
		if seg.cx.threadID != "" && tr.threadID != 0 {
			sum := sha256.Sum256([]byte(seg.cx.threadID))
			return fmt.Sprintf("agent:%d:%s:%d:%x:true", tr.threadID, client, first.userID, sum[:8])
		}
		return fmt.Sprintf("trace:%d:%s:%d:true", tr.id, client, first.userID)
	}
	// Session-Id is persisted as the trace identity for Harness Responses.
	kind, id := "trace", tr.id
	// Claude Code subagents share the parent's thread; each subagent trace is its own session.
	if tr.threadID != 0 && !(auxiliary && client == "claude-code") {
		kind, id = "thread", tr.threadID
	}
	return fmt.Sprintf("%s:%d:%s:%d:%t", kind, id, client, first.userID, auxiliary)
}

func orderedSessions(groups map[string]*RoundSession, truncated bool) ([]*RoundSession, bool) {
	out := make([]*RoundSession, 0, len(groups))
	last := make(map[string]time.Time, len(groups))
	for _, g := range groups {
		sort.SliceStable(g.Rounds, func(i, j int) bool { return g.Rounds[i].StartedAt.Before(g.Rounds[j].StartedAt) })
		for _, r := range g.Rounds {
			if r.EndedAt.After(last[g.Key]) {
				last[g.Key] = r.EndedAt
			}
		}
		coverage := g.Summary.Coverage
		coverage.Truncated = truncated
		g.Summary = summarizeRounds(g.Rounds)
		g.Summary.Coverage = coverage
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := last[out[i].Key], last[out[j].Key]
		if a.Equal(b) {
			return out[i].Key < out[j].Key
		}
		return a.After(b)
	})
	n := 0
	for i, g := range out {
		n += len(g.Rounds)
		if i >= 200 || (i > 0 && n > 1000) {
			return out[:i], true
		}
	}
	return out, truncated
}
