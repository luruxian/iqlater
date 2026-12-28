// 职责: 识别 Codex 主动派出的子代理请求，并读取其会话、父轮次与名称。
// 关联文件:
//   internal/server/biz/round_insight.go
//   internal/server/biz/round_sessions.go
//   internal/tracing/clientsession/codex.go
// 遵循的 Rules:
//   .agents/rules/biz-services.md
// 注意事项:
//   只读 X-Openai-Subagent 和 X-Codex-Turn-Metadata；整列 request_headers 含已遮蔽的凭证，不能进入洞察查询。
//   元数据在 Go 里解析，不在 SQL 里转 jsonb：一条格式错误的元数据会让整个查询报错。
//   原始 thread_id、parent_turn_id 只用于归组和关联，不写入会话 key、GraphQL 输出或日志。
//   识别依据是 collab_spawn 请求头而不是 User-Agent，否则改过 User-Agent 的子代理会显示成员工会话。

package biz

import (
	"context"
	"fmt"
	"strings"

	"entgo.io/ent/dialect/sql"
	"github.com/tidwall/gjson"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/predicate"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
)

// cxAgent is what one spawned Codex subagent request says about itself. The
// zero value is a subagent whose metadata is missing or unusable.
type cxAgent struct {
	threadID, parentTurnID string
	name                   string // display name, already shortened
}

// cxAgentQueryHook lets tests count the header queries.
var cxAgentQueryHook func()

// cxSpawnedRequest admits only agents spawned on purpose, not reviews,
// compaction, memory consolidation or title requests.
func cxSpawnedRequest() predicate.Request {
	return func(s *sql.Selector) {
		s.Where(sql.ExprP(s.C(request.FieldRequestHeaders) + "->'X-Openai-Subagent'->>0 = 'collab_spawn'"))
	}
}

func parseCxAgent(meta string) cxAgent {
	if !gjson.Valid(meta) {
		return cxAgent{}
	}
	m := gjson.Parse(meta)
	if !m.IsObject() {
		return cxAgent{}
	}
	field := func(key string) string {
		v := m.Get(key)
		if v.Type != gjson.String {
			return ""
		}
		// Clone so that the small fields don't keep the whole metadata alive.
		return strings.Clone(strings.TrimSpace(v.String()))
	}
	return cxAgent{threadID: field("thread_id"), parentTurnID: field("parent_turn_id"), name: cxTaskName(field("agent_name"))}
}

// cxTaskName returns the last segment of an agent path; the root agent has no name.
func cxTaskName(path string) string {
	path = strings.TrimRight(strings.TrimSpace(path), "/")
	if path == "/root" {
		return ""
	}
	name := strings.TrimSpace(path[strings.LastIndexByte(path, '/')+1:])
	if r := []rune(name); len(r) > 80 {
		name = string(r[:80]) + "…"
	}
	return name
}

// cxAgents returns request ID -> subagent info for the spawned Codex subagent
// calls among the already-authorized calls of all given traces, in one batch.
// Other calls of a subagent's own trace share its info.
func (s *RoundInsightService) cxAgents(ctx context.Context, client *ent.Client, callsByTrace map[int][]*riCall, traces map[int]riTrace) (map[int]cxAgent, error) {
	var ids []int
	project := 0
	for id, list := range callsByTrace {
		tr := traces[id]
		for _, c := range list {
			switch roundClient(c.req.UserAgent, tr.traceID) {
			case "codex":
			case "claude-code", "harness":
				continue
			default:
				if tr.kind != trace.KindAuxiliary {
					continue
				}
			}
			if project == 0 {
				project = c.req.ProjectID
			}
			if c.req.ProjectID == project {
				ids = append(ids, c.req.ID)
			}
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	if cxAgentQueryHook != nil {
		cxAgentQueryHook()
	}
	out := make(map[int]cxAgent)
	for _, chunk := range chunkInts(ids, roundInsightChunk) {
		var rows []struct {
			ID   int    `json:"id"`
			Meta string `json:"meta"`
		}
		err := client.Request.Query().Where(request.ProjectIDEQ(project), request.IDIn(chunk...), cxSpawnedRequest()).Modify(func(sel *sql.Selector) {
			expr := fmt.Sprintf("COALESCE(%s->'X-Codex-Turn-Metadata'->>0, '')", sel.C(request.FieldRequestHeaders))
			sel.Select(sel.C(request.FieldID), sql.As(expr, "meta"))
		}).Scan(ctx, &rows)
		if err != nil {
			return nil, fmt.Errorf("load Codex subagent metadata: %w", err)
		}
		for _, r := range rows {
			out[r.ID] = parseCxAgent(r.Meta)
		}
	}
	for id, list := range callsByTrace {
		if traces[id].kind == trace.KindAuxiliary {
			fillCxAgents(out, list)
		}
	}
	return out, nil
}

// fillCxAgents gives the unmarked calls of a subagent trace the agent of that
// trace. Without it, a later segment lacking the header would show up as an
// employee round with the subagent's task as its question.
func fillCxAgents(agents map[int]cxAgent, calls []*riCall) {
	var agent cxAgent
	found := false
	for _, c := range calls {
		if a, ok := agents[c.req.ID]; ok && (!found || (agent.threadID == "" && a.threadID != "")) {
			agent, found = a, true
		}
	}
	if !found {
		return
	}
	for _, c := range calls {
		if _, ok := agents[c.req.ID]; !ok {
			agents[c.req.ID] = agent
		}
	}
}

// cxSegments splits calls by idle time and marks the segments of spawned Codex
// subagents. Segments of any other client pass through unmarked.
func cxSegments(calls []*riCall, agents map[int]cxAgent) []harnessSegment {
	var out []harnessSegment
	for _, part := range splitSegments(calls) {
		seg := harnessSegment{calls: part}
		for _, c := range part {
			a, ok := agents[c.req.ID]
			if ok && (seg.cx == nil || (seg.cx.threadID == "" && a.threadID != "")) {
				seg.auxiliary = true
				seg.cx = &a
			}
		}
		out = append(out, seg)
	}
	return out
}
