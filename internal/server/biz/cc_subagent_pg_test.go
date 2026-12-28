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
	"fmt"
	"strings"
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

func ccUserBody(text string) string {
	return fmt.Sprintf(`{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>ctx</system-reminder>"},{"type":"text","text":%q}]}]}`, text)
}

func TestCCSubagent_SessionsPerTrace(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cc-th")
	main := f.ccTrace(th, "cc-main", trace.KindUser)
	f.ccCall(main, 0, ccMainBody, "")
	sub1 := f.ccTrace(th, "cc-sub1", trace.KindAuxiliary)
	f.ccCall(sub1, time.Second, ccUserBody("do task 1\n"), "a0000000000000001")
	f.ccCall(f.ccTrace(th, "cc-sub2", trace.KindAuxiliary), 2*time.Second, ccUserBody("do task 2\n"), "a0000000000000002")
	f.ccCall(f.ccTrace(th, "cc-old", trace.KindUser), 3*time.Second, ccUserBody("do task 3\n"), "a0000000000000003")
	f.ccCall(f.ccTrace(th, "cc-noheader", trace.KindAuxiliary), 4*time.Second, ccUserBody("do task 4\n"), "")

	res, err := f.svc.ListRounds(f.ctx, f.window())
	require.NoError(t, err)
	var aux, user []*RoundSession
	for _, g := range res.Sessions {
		if g.Auxiliary {
			aux = append(aux, g)
		} else {
			user = append(user, g)
		}
	}
	require.Len(t, user, 1)
	require.Len(t, aux, 4)
	keys := map[string]bool{}
	for _, g := range aux {
		keys[g.Key] = true
		require.True(t, strings.HasPrefix(g.Key, "trace:"), g.Key)
		require.NotContains(t, g.Key, "a0000")
		require.Nil(t, g.FirstUserQuery)
		// A non-nil empty preview stops the round resolver from falling back to the subagent prompt.
		require.Equal(t, strp(""), g.Rounds[0].OpeningPreview)
	}
	require.Len(t, keys, 4)

	snap, err := f.svc.SessionSnapshots(f.ctx, traceGUID(sub1.ID))
	require.NoError(t, err)
	require.Len(t, snap.Rounds, 1)
	snap, err = f.svc.SessionSnapshots(f.ctx, traceGUID(main.ID))
	require.NoError(t, err)
	require.Len(t, snap.Rounds, 1, "subagents of the same thread stay out of the main session snapshots")
}

func TestCCSubagent_NoClaudeCodeNoHeaderQuery(t *testing.T) {
	f := newRoundFixture(t)
	queries := 0
	ccAgentIDQueryHook = func() { queries++ }
	t.Cleanup(func() { ccAgentIDQueryHook = nil })
	tr := f.trace(f.projA, "harness-only", trace.KindUser)
	f.call(f.projA, tr, callSpec{agent: "deepseek-harness", format: "openai/responses", body: `{"input":"hi"}`, at: 0, status: request.StatusCompleted, latency: 500})

	_, err := f.svc.ListRounds(f.ctx, f.window())
	require.NoError(t, err)
	require.Zero(t, queries)
}
