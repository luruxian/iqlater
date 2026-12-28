// 职责: 在真实 PostgreSQL 上验证 Codex 子代理的读取、成会话与父轮次关联。
// 关联文件:
//   internal/server/biz/cx_subagent.go
//   internal/server/biz/round_insight.go
//   internal/server/biz/round_insight_pg_test.go
//   internal/server/biz/cc_subagent_pg_test.go
// 注意事项:
//   请求头按真实 Codex 请求的结构保存（值为单元素数组）；子代理只靠 X-Openai-Subagent=collab_spawn 区分。

package biz

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/objects"
)

// cxMeta builds an X-Codex-Turn-Metadata value; empty arguments omit their field.
func cxMeta(thread, parentTurn, name string) string {
	m := map[string]string{}
	for k, v := range map[string]string{"thread_id": thread, "parent_turn_id": parentTurn, "agent_name": name} {
		if v != "" {
			m[k] = v
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// cxCall stores one Codex request; empty subagent or meta omits that header.
func (f *roundFixture) cxCall(tr *ent.Trace, at time.Duration, subagent, meta string) *ent.Request {
	f.t.Helper()
	r := f.call(f.projA, tr, callSpec{agent: "Codex Desktop/0.180.0", format: "openai/responses", body: `{"input":"secret task"}`, userID: 7, at: at, status: request.StatusCompleted, latency: 500, usage: tokens(10, 2)})
	h := map[string][]string{}
	if subagent != "" {
		h["X-Openai-Subagent"] = []string{subagent}
	}
	if meta != "" {
		h["X-Codex-Turn-Metadata"] = []string{meta}
	}
	b, err := json.Marshal(h)
	require.NoError(f.t, err)
	return f.client.Request.UpdateOne(r).SetRequestHeaders(objects.JSONRawMessage(b)).SaveX(f.ctx)
}

func countCxQueries(t *testing.T) *int {
	n := 0
	cxAgentQueryHook = func() { n++ }
	t.Cleanup(func() { cxAgentQueryHook = nil })
	return &n
}

func (f *roundFixture) cxAgentsOf(ids ...int) map[int]cxAgent {
	f.t.Helper()
	calls, err := f.svc.loadCalls(f.ctx, f.client, ids)
	require.NoError(f.t, err)
	traces, err := f.svc.loadTraces(f.ctx, f.client, ids)
	require.NoError(f.t, err)
	got, err := f.svc.cxAgents(f.ctx, f.client, calls, traces)
	require.NoError(f.t, err)
	return got
}

func TestCxAgents_BatchedAndFiltered(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cx-th")
	t1 := f.ccTrace(th, "01a-1", trace.KindAuxiliary)
	t2 := f.ccTrace(th, "01a-2", trace.KindAuxiliary)
	t3 := f.ccTrace(th, "01a-3", trace.KindAuxiliary)
	good := f.cxCall(t1, 0, "collab_spawn", cxMeta("th-a", "01a-main", "/root/a"))
	bad := f.cxCall(t2, time.Second, "collab_spawn", `{"thread_id":`)
	f.cxCall(t3, 2*time.Second, "review", cxMeta("th-r", "01a-main", ""))
	queries := countCxQueries(t)

	got := f.cxAgentsOf(t1.ID, t2.ID, t3.ID)
	require.Equal(t, map[int]cxAgent{good.ID: {"th-a", "01a-main", "a"}, bad.ID: {}}, got)
	require.Equal(t, 1, *queries)
}

func TestCxAgents_NoCandidateNoQuery(t *testing.T) {
	f := newRoundFixture(t)
	cc := f.ccTrace(f.ccThread("cc-th"), "cc-sub", trace.KindAuxiliary)
	f.ccCall(cc, 0, ccMainBody, "a0000000000000001")
	hn := f.trace(f.projA, "harness-only", trace.KindUser)
	f.call(f.projA, hn, callSpec{agent: "deepseek-harness", format: "openai/responses", body: `{"input":"hi"}`, status: request.StatusCompleted, latency: 500})
	queries := countCxQueries(t)

	require.Empty(t, f.cxAgentsOf(cc.ID, hn.ID))
	require.Zero(t, *queries)
}
