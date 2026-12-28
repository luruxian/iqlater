// 职责: 识别 Claude Code 子代理请求并读取其 agentId。
// 关联文件:
//   internal/server/biz/round_sessions.go
//   internal/tracing/clientsession/claudecode.go
// 遵循的 Rules:
//   .agents/rules/biz-services.md
// 注意事项:
//   只读 X-Claude-Code-Agent-Id 一个请求头；整列 request_headers 含已遮蔽的凭证，不能进入洞察查询。
//   agentId 只用于关联父调用，不写入会话 key、GraphQL 输出或日志。

package biz

import (
	"context"
	"fmt"

	"entgo.io/ent/dialect/sql"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
)

// ccAgentIDQueryHook lets tests observe that the header query is skipped.
var ccAgentIDQueryHook func()

// ccAgentIDs returns request ID -> agentId for the Claude Code calls among the
// already-authorized calls of all given traces, in one batch. Requests without
// the header are absent from the result.
func (s *RoundInsightService) ccAgentIDs(ctx context.Context, client *ent.Client, callsByTrace map[int][]*riCall, traces map[int]riTrace) (map[int]string, error) {
	var calls []*riCall
	for id, list := range callsByTrace {
		for _, c := range list {
			if roundClient(c.req.UserAgent, traces[id].traceID) == "claude-code" {
				calls = append(calls, c)
			}
		}
	}
	if len(calls) == 0 {
		return nil, nil
	}
	if ccAgentIDQueryHook != nil {
		ccAgentIDQueryHook()
	}
	project := calls[0].req.ProjectID
	ids := make([]int, 0, len(calls))
	for _, c := range calls {
		if c.req.ProjectID == project {
			ids = append(ids, c.req.ID)
		}
	}
	out := make(map[int]string)
	for _, chunk := range chunkInts(ids, roundInsightChunk) {
		var rows []struct {
			ID      int    `json:"id"`
			AgentID string `json:"agent_id"`
		}
		err := client.Request.Query().Where(request.ProjectIDEQ(project), request.IDIn(chunk...)).Modify(func(sel *sql.Selector) {
			expr := fmt.Sprintf("%s->'X-Claude-Code-Agent-Id'->>0", sel.C(request.FieldRequestHeaders))
			sel.Select(sel.C(request.FieldID), sql.As(expr, "agent_id"))
			sel.Where(sql.ExprP(expr + " IS NOT NULL"))
		}).Scan(ctx, &rows)
		if err != nil {
			return nil, fmt.Errorf("load Claude Code agent ids: %w", err)
		}
		for _, r := range rows {
			if r.AgentID != "" {
				out[r.ID] = r.AgentID
			}
		}
	}
	return out, nil
}

// ccSegments splits Claude Code calls by idle time and marks subagent segments.
// The header corrects traces recorded before ingestion learned it; the trace
// kind covers requests stored without headers.
func ccSegments(calls []*riCall, tr riTrace, agents map[int]string) []harnessSegment {
	var out []harnessSegment
	for _, part := range splitSegments(calls) {
		seg := harnessSegment{calls: part, auxiliary: tr.kind == trace.KindAuxiliary}
		for _, c := range part {
			if id := agents[c.req.ID]; id != "" {
				seg.auxiliary = true
				if seg.agentID == "" {
					seg.agentID = id
				}
			}
		}
		out = append(out, seg)
	}
	return out
}
