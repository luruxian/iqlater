// 职责: 在真实 PostgreSQL 上验证 Claude Code 子代理的读取、成会话与父轮次关联。
// 关联文件:
//   internal/server/biz/round_insight.go
//   internal/server/biz/cc_subagent.go
//   internal/server/biz/cc_links.go
//   internal/server/biz/round_insight_pg_test.go
// 注意事项:
//   请求正文用 Claude Code 真实的 Anthropic Messages 结构；子代理只靠 X-Claude-Code-Agent-Id 请求头或 trace kind 区分。

package biz

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/objects"
)

const ccMainBody = `{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hello"}]}]}`

func (f *roundFixture) ccThread(id string) *ent.Thread {
	return f.client.Thread.Create().SetThreadID(id).SetProjectID(f.projA).SaveX(f.ctx)
}

func (f *roundFixture) ccTrace(th *ent.Thread, id string, kind trace.Kind) *ent.Trace {
	return f.client.Trace.Create().SetProjectID(f.projA).SetThreadID(th.ID).SetTraceID(id).SetKind(kind).SaveX(f.ctx)
}

func (f *roundFixture) ccCall(tr *ent.Trace, at time.Duration, body string, agentID string) *ent.Request {
	r := f.call(f.projA, tr, callSpec{agent: "claude-cli/2.1.346", format: "anthropic/messages", body: body, userID: 7, at: at, status: request.StatusCompleted, latency: 500, usage: tokens(10, 2)})
	if agentID != "" {
		r = f.client.Request.UpdateOne(r).SetRequestHeaders(objects.JSONRawMessage(`{"X-Claude-Code-Agent-Id":["` + agentID + `"]}`)).SaveX(f.ctx)
	}
	return r
}

func TestCCSubagent_AuxiliaryTracesVisible(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cc-th")
	f.ccCall(f.ccTrace(th, "cc-main", trace.KindUser), 0, ccMainBody, "")
	f.ccCall(f.ccTrace(th, "cc-sub", trace.KindAuxiliary), time.Second, ccMainBody, "a0000000000000001")
	f.call(f.projA, f.trace(f.projA, "01a-codex", trace.KindAuxiliary), callSpec{agent: "Codex Desktop/1.0", at: 2 * time.Second, status: request.StatusCompleted, latency: 500})
	f.call(f.projA, f.trace(f.projA, "gn-title", trace.KindAuxiliary), callSpec{agent: "deepseek-harness/1.0", at: 3 * time.Second, status: request.StatusCompleted, latency: 500})

	res, err := f.svc.ListRounds(f.ctx, f.window())
	require.NoError(t, err)
	var ids []string
	for _, r := range res.Rounds {
		ids = append(ids, r.TraceID)
	}
	require.ElementsMatch(t, []string{"cc-main", "cc-sub"}, ids)
}
