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
	"os"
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

// ccParentBody builds a Claude Code main-session body: a user turn, then each
// part as one assistant tool_use block or user tool_result block.
func ccParentBody(parts ...string) string {
	body := `{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"go"}]}`
	for _, p := range parts {
		role := "assistant"
		if strings.Contains(p, `"tool_result"`) {
			role = "user"
		}
		body += `,{"role":"` + role + `","content":[` + p + `]}`
	}
	return body + `]}`
}

func ccAgentUse(id, desc, prompt string) string {
	return fmt.Sprintf(`{"type":"tool_use","id":%q,"name":"Agent","input":{"description":%q,"prompt":%q}}`, id, desc, prompt)
}

func ccSkillUse(id, skill string) string {
	return fmt.Sprintf(`{"type":"tool_use","id":%q,"name":"Skill","input":{"skill":%q}}`, id, skill)
}

func ccResult(id, text string) string {
	return fmt.Sprintf(`{"type":"tool_result","tool_use_id":%q,"content":[{"type":"text","text":%q}]}`, id, text)
}

type ccLinkResult struct {
	user, aux []*RoundSession
}

func (f *roundFixture) ccList(in RoundInsightsInput) ccLinkResult {
	f.t.Helper()
	res, err := f.svc.ListRounds(f.ctx, in)
	require.NoError(f.t, err)
	var out ccLinkResult
	for _, g := range res.Sessions {
		if g.Auxiliary {
			out.aux = append(out.aux, g)
		} else {
			out.user = append(out.user, g)
		}
	}
	return out
}

func countCCBodyLoads(t *testing.T) *int {
	n := 0
	ccBodyLoadHook = func() { n++ }
	t.Cleanup(func() { ccBodyLoadHook = nil })
	return &n
}

func TestCCLinks_ByAgentID(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cc-th")
	main := f.ccTrace(th, "cc-main", trace.KindUser)
	f.ccCall(main, 0, ccParentBody(ccAgentUse("t1", "Find docs", "look"), ccResult("t1", "done\nagentId: a0000000000000001 (internal ID)")), "")
	f.ccCall(f.ccTrace(th, "cc-sub", trace.KindAuxiliary), time.Second, ccUserBody("different\n"), "a0000000000000001")

	got := f.ccList(f.window())
	require.Len(t, got.user, 1)
	require.Len(t, got.aux, 1)
	require.Equal(t, &got.user[0].Key, got.aux[0].ParentKey)
	require.Equal(t, traceGUID(main.ID), *got.aux[0].ParentRoundID)
	require.Equal(t, strp("Find docs"), got.aux[0].TaskName)
}

func TestCCLinks_ResultInLaterTrace(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cc-th")
	p1 := f.ccTrace(th, "cc-p1", trace.KindUser)
	f.ccCall(p1, 0, ccParentBody(ccAgentUse("t1", "Find docs", "look")), "")
	// Claude Code bodies are cumulative: the next turn repeats the call and adds its result.
	f.ccCall(f.ccTrace(th, "cc-p2", trace.KindUser), time.Minute, ccParentBody(ccAgentUse("t1", "Find docs", "look"), ccResult("t1", "agentId: a0000000000000001")), "")
	f.ccCall(f.ccTrace(th, "cc-sub", trace.KindAuxiliary), time.Second, ccUserBody("different\n"), "a0000000000000001")

	got := f.ccList(f.window())
	require.Len(t, got.aux, 1)
	require.NotNil(t, got.aux[0].ParentRoundID)
	require.Equal(t, traceGUID(p1.ID), *got.aux[0].ParentRoundID)
}

func TestCCLinks_RepeatedCallLinkedOnce(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cc-th")
	body := ccParentBody(ccAgentUse("t1", "Find docs", "look"), ccResult("t1", "agentId: a0000000000000001"))
	p1 := f.ccTrace(th, "cc-p1", trace.KindUser)
	f.ccCall(p1, 0, body, "")
	f.ccCall(f.ccTrace(th, "cc-p2", trace.KindUser), time.Minute, body, "")
	f.ccCall(f.ccTrace(th, "cc-p3", trace.KindUser), 2*time.Minute, body, "")
	f.ccCall(f.ccTrace(th, "cc-sub", trace.KindAuxiliary), time.Second, ccUserBody("different\n"), "a0000000000000001")

	got := f.ccList(f.window())
	require.Len(t, got.aux, 1)
	require.NotNil(t, got.aux[0].ParentRoundID)
	require.Equal(t, traceGUID(p1.ID), *got.aux[0].ParentRoundID)
}

func TestCCLinks_ByDigest(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cc-th")
	main := f.ccTrace(th, "cc-main", trace.KindUser)
	f.ccCall(main, 0, ccParentBody(ccAgentUse("t1", "Find docs", "look")), "")
	f.ccCall(f.ccTrace(th, "cc-sub", trace.KindAuxiliary), time.Second, ccUserBody("look\n"), "")

	got := f.ccList(f.window())
	require.Len(t, got.aux, 1)
	require.NotNil(t, got.aux[0].ParentRoundID)
	require.Equal(t, traceGUID(main.ID), *got.aux[0].ParentRoundID)
	require.Equal(t, strp("Find docs"), got.aux[0].TaskName)
}

func TestCCLinks_AmbiguousDigest(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cc-th")
	f.ccCall(f.ccTrace(th, "cc-main", trace.KindUser), 0, ccParentBody(ccAgentUse("t1", "Find docs", "look")), "")
	f.ccCall(f.ccTrace(th, "cc-sub1", trace.KindAuxiliary), time.Second, ccUserBody("look\n"), "")
	f.ccCall(f.ccTrace(th, "cc-sub2", trace.KindAuxiliary), 2*time.Second, ccUserBody("look\n"), "")

	got := f.ccList(f.window())
	require.Len(t, got.aux, 2)
	for _, g := range got.aux {
		require.Nil(t, g.ParentKey)
		require.Nil(t, g.TaskName)
	}
}

func TestCCLinks_ForkSkill(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cc-th")
	f.ccCall(f.ccTrace(th, "cc-main", trace.KindUser), 0, ccParentBody(ccSkillUse("t3", "code-review"), ccResult("t3", `Skill "code-review" completed (forked execution). Result: ok`)), "")
	f.ccCall(f.ccTrace(th, "cc-sub", trace.KindAuxiliary), time.Second, ccUserBody("review the diff\n"), "a0000000000000001")

	got := f.ccList(f.window())
	require.Len(t, got.aux, 1)
	require.Equal(t, strp("code-review"), got.aux[0].TaskName)
	require.Nil(t, got.aux[0].ParentKey)
	require.Nil(t, got.aux[0].ParentRoundID)

	f.ccCall(f.ccTrace(th, "cc-main2", trace.KindUser), time.Minute, ccParentBody(ccSkillUse("t3", "code-review"), ccResult("t3", `Skill "code-review" completed (forked execution).`), ccSkillUse("t5", "code-review"), ccResult("t5", `Skill "code-review" completed (forked execution).`)), "")
	got = f.ccList(f.window())
	require.Len(t, got.aux, 1)
	require.Nil(t, got.aux[0].TaskName)
}

func TestCCLinks_ThreadCap(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cc-th")
	for i := 0; i < 65; i++ {
		f.ccCall(f.ccTrace(th, fmt.Sprintf("cc-p%02d", i), trace.KindUser), time.Duration(i)*time.Second, ccParentBody(ccAgentUse("t1", "Find docs", "look"), ccResult("t1", "agentId: a0000000000000001")), "")
	}
	f.ccCall(f.ccTrace(th, "cc-sub", trace.KindAuxiliary), 70*time.Second, ccUserBody("look\n"), "a0000000000000001")
	loads := countCCBodyLoads(t)

	got := f.ccList(f.window())
	require.Len(t, got.aux, 1)
	require.Nil(t, got.aux[0].ParentKey)
	require.Zero(t, *loads)
}

func TestCCLinks_NoSubagentNoBodyRead(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cc-th")
	f.ccCall(f.ccTrace(th, "cc-main", trace.KindUser), 0, ccParentBody(ccAgentUse("t1", "Find docs", "look")), "")
	loads := countCCBodyLoads(t)

	got := f.ccList(f.window())
	require.Len(t, got.user, 1)
	require.Zero(t, *loads)
}

func TestCCLinks_SplitParentTraceNotLinked(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cc-th")
	main := f.ccTrace(th, "cc-main", trace.KindUser)
	body := ccParentBody(ccAgentUse("t1", "Find docs", "look"), ccResult("t1", "agentId: a0000000000000001"))
	f.ccCall(main, 0, body, "")
	f.ccCall(main, 31*time.Minute, body, "")
	f.ccCall(f.ccTrace(th, "cc-sub", trace.KindAuxiliary), 32*time.Minute, ccUserBody("look\n"), "a0000000000000001")

	got := f.ccList(f.window())
	require.Len(t, got.user, 1)
	require.Len(t, got.user[0].Rounds, 2, "idle split produced two rounds")
	require.Len(t, got.aux, 1)
	require.Nil(t, got.aux[0].ParentKey)
}

func TestCCLinks_ParentFilteredOut(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cc-th")
	f.call(f.projA, f.ccTrace(th, "cc-main", trace.KindUser), callSpec{agent: "claude-cli/2.1.346", format: "anthropic/messages", model: "m-parent", body: ccParentBody(ccAgentUse("t1", "Find docs", "look"), ccResult("t1", "agentId: a0000000000000001")), userID: 7, status: request.StatusCompleted, latency: 500})
	sub := f.call(f.projA, f.ccTrace(th, "cc-sub", trace.KindAuxiliary), callSpec{agent: "claude-cli/2.1.346", format: "anthropic/messages", model: "m-sub", body: ccUserBody("look\n"), userID: 7, at: time.Second, status: request.StatusCompleted, latency: 500})
	f.client.Request.UpdateOne(sub).SetRequestHeaders(objects.JSONRawMessage(`{"X-Claude-Code-Agent-Id":["a0000000000000001"]}`)).ExecX(f.ctx)

	in := f.window()
	in.ModelIDs = []string{"m-sub"}
	got := f.ccList(in)
	require.Empty(t, got.user)
	require.Len(t, got.aux, 1)
	require.Nil(t, got.aux[0].ParentKey)
}

func TestCCLinks_MissingParentBody(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cc-th")
	f.ccCall(f.ccTrace(th, "cc-main", trace.KindUser), 0, `{}`, "")
	f.ccCall(f.ccTrace(th, "cc-sub", trace.KindAuxiliary), time.Second, ccUserBody("look\n"), "a0000000000000001")

	got := f.ccList(f.window())
	require.Len(t, got.aux, 1)
	require.Nil(t, got.aux[0].ParentKey)
}

func TestCCLinks_OtherProjectIgnored(t *testing.T) {
	f := newRoundFixture(t)
	other := f.client.Thread.Create().SetThreadID("cc-th-b").SetProjectID(f.projB).SaveX(f.ctx)
	otherTrace := f.client.Trace.Create().SetProjectID(f.projB).SetThreadID(other.ID).SetTraceID("cc-main-b").SetKind(trace.KindUser).SaveX(f.ctx)
	f.call(f.projB, otherTrace, callSpec{agent: "claude-cli/2.1.346", format: "anthropic/messages", body: ccParentBody(ccAgentUse("t1", "Find docs", "look"), ccResult("t1", "agentId: a0000000000000001")), userID: 7, status: request.StatusCompleted, latency: 500})
	th := f.ccThread("cc-th")
	f.ccCall(f.ccTrace(th, "cc-sub", trace.KindAuxiliary), time.Second, ccUserBody("look\n"), "a0000000000000001")

	got := f.ccList(f.window())
	require.Len(t, got.aux, 1)
	require.Nil(t, got.aux[0].ParentKey)
	require.Nil(t, got.aux[0].TaskName)
}

func TestCCLinks_OtherMemberIgnored(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cc-th")
	f.call(f.projA, f.ccTrace(th, "cc-main", trace.KindUser), callSpec{agent: "claude-cli/2.1.346", format: "anthropic/messages", body: ccParentBody(ccAgentUse("t1", "Find docs", "look"), ccResult("t1", "agentId: a0000000000000001")), userID: 8, status: request.StatusCompleted, latency: 500})
	f.ccCall(f.ccTrace(th, "cc-sub", trace.KindAuxiliary), time.Second, ccUserBody("look\n"), "a0000000000000001")

	got := f.ccList(f.window())
	require.Len(t, got.user, 1)
	require.Len(t, got.aux, 1)
	require.Nil(t, got.aux[0].ParentKey)
}

func (f *roundFixture) ccLinkedPair() (*ent.Trace, *ent.Request) {
	th := f.ccThread("cc-th")
	main := f.ccTrace(th, "cc-main", trace.KindUser)
	parent := f.ccCall(main, 0, ccParentBody(ccAgentUse("t1", "Find docs", "look"), ccResult("t1", "agentId: a0000000000000001")), "")
	f.ccCall(f.ccTrace(th, "cc-sub", trace.KindAuxiliary), time.Second, ccUserBody("different\n"), "a0000000000000001")
	return main, parent
}

func ccIndexFiles(t *testing.T, dir, prefix string) []string {
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestCCTurnCache_HitsMemoryThenDisk(t *testing.T) {
	f := newRoundFixture(t)
	dir := t.TempDir() + "/index"
	require.NoError(t, f.svc.enableIndex(dir))
	main, _ := f.ccLinkedPair()
	loads := countCCBodyLoads(t)

	got := f.ccList(f.window())
	require.Equal(t, traceGUID(main.ID), *got.aux[0].ParentRoundID)
	require.Equal(t, 1, *loads)
	require.Len(t, ccIndexFiles(t, dir, "cc-turn-v1-"), 1)

	*loads = 0
	got = f.ccList(f.window())
	require.Equal(t, traceGUID(main.ID), *got.aux[0].ParentRoundID)
	require.Zero(t, *loads, "memory hit")

	fresh := NewRoundInsightService(f.client, f.svc.requestService)
	require.NoError(t, fresh.enableIndex(dir))
	f.svc = fresh
	got = f.ccList(f.window())
	require.Equal(t, traceGUID(main.ID), *got.aux[0].ParentRoundID)
	require.Equal(t, strp("Find docs"), got.aux[0].TaskName)
	require.Zero(t, *loads, "disk hit")
}

func TestCCTurnCache_IgnoresHarnessRecord(t *testing.T) {
	f := newRoundFixture(t)
	dir := t.TempDir() + "/index"
	require.NoError(t, f.svc.enableIndex(dir))
	main, parent := f.ccLinkedPair()
	// FirstUserQuery parses any client's body with the Harness parser and saves a turn-v2 record.
	_, _, err := f.svc.turnInfos(f.ctx, f.client, []*riCall{{req: parent}})
	require.NoError(t, err)
	harness := ccIndexFiles(t, dir, "turn-v2-")
	require.Len(t, harness, 1)
	before, err := os.ReadFile(dir + "/" + harness[0])
	require.NoError(t, err)

	got := f.ccList(f.window())
	require.Equal(t, traceGUID(main.ID), *got.aux[0].ParentRoundID)
	after, err := os.ReadFile(dir + "/" + harness[0])
	require.NoError(t, err)
	require.Equal(t, before, after)
	require.Len(t, ccIndexFiles(t, dir, "cc-turn-v1-"), 1)
}

func TestCCTurnCache_ProcessingNotCached(t *testing.T) {
	f := newRoundFixture(t)
	dir := t.TempDir() + "/index"
	require.NoError(t, f.svc.enableIndex(dir))
	_, parent := f.ccLinkedPair()
	f.client.Request.UpdateOne(parent).SetStatus(request.StatusProcessing).ExecX(f.ctx)
	loads := countCCBodyLoads(t)

	got := f.ccList(f.window())
	require.Nil(t, got.aux[0].ParentKey)
	require.Empty(t, ccIndexFiles(t, dir, "cc-turn-v1-"))
	require.Equal(t, 1, *loads, "only the child prompt is read; the unfinished parent is not")
}

func TestCCTurnCache_PruneRemovesExpired(t *testing.T) {
	svc := &RoundInsightService{}
	dir := t.TempDir() + "/index"
	require.NoError(t, svc.enableIndex(dir))
	old := time.Now().Add(-9 * 24 * time.Hour)
	for _, name := range []string{"cc-turn-v1-1-1-1.idx", "cc-turn-v1-1-2-1.idx", "turn-v1-1-3-1.idx", "turn-v2-1-4-1.idx", "other.idx"} {
		require.NoError(t, os.WriteFile(dir+"/"+name, []byte("x"), 0600))
	}
	for _, name := range []string{"cc-turn-v1-1-1-1.idx", "turn-v1-1-3-1.idx", "turn-v2-1-4-1.idx", "other.idx"} {
		require.NoError(t, os.Chtimes(dir+"/"+name, old, old))
	}

	svc.index.prune()
	require.Equal(t, []string{"cc-turn-v1-1-2-1.idx"}, ccIndexFiles(t, dir, "cc-turn-v1-"))
	require.Empty(t, ccIndexFiles(t, dir, "turn-v1-"), "harness pruning unchanged")
	require.Empty(t, ccIndexFiles(t, dir, "turn-v2-"))
	require.Len(t, ccIndexFiles(t, dir, "other.idx"), 1, "unknown files are left alone")
}

func TestCCSubagent_HeaderQueryIsBatched(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cc-th")
	var first *ent.Trace
	for i := 0; i < 5; i++ {
		tr := f.ccTrace(th, fmt.Sprintf("cc-p%d", i), trace.KindUser)
		if first == nil {
			first = tr
		}
		f.ccCall(tr, time.Duration(i)*time.Minute, ccMainBody, "")
	}
	queries := 0
	ccAgentIDQueryHook = func() { queries++ }
	t.Cleanup(func() { ccAgentIDQueryHook = nil })

	f.ccList(f.window())
	require.Equal(t, 1, queries, "one query per window, not per trace")

	queries = 0
	snap, err := f.svc.SessionSnapshots(f.ctx, traceGUID(first.ID))
	require.NoError(t, err)
	require.Len(t, snap.Rounds, 5)
	require.Equal(t, 2, queries, "one for the anchor trace, one for all siblings")
}

func TestCCLinks_HiddenParentBodyNotRead(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cc-th")
	f.ccCall(f.ccTrace(th, "cc-main", trace.KindUser), 0, ccParentBody(ccAgentUse("t1", "Find docs", "look"), ccResult("t1", "agentId: a0000000000000001")), "")
	// 200 newer sessions push the parent session past the session cap.
	for i := 0; i < 200; i++ {
		f.call(f.projA, f.trace(f.projA, fmt.Sprintf("filler-%03d", i), trace.KindUser), callSpec{at: time.Duration(i+10) * time.Second, status: request.StatusCompleted, latency: 100})
	}
	f.ccCall(f.ccTrace(th, "cc-sub", trace.KindAuxiliary), 10*time.Minute, ccUserBody("look\n"), "a0000000000000001")
	loads := countCCBodyLoads(t)

	got := f.ccList(f.window())
	require.Len(t, got.aux, 1)
	for _, g := range got.user {
		require.NotEqual(t, "claude-code", g.Client, "parent session is truncated away")
	}
	require.Nil(t, got.aux[0].ParentKey)
	require.Zero(t, *loads)
}

func TestCCLinks_BodyReadBudget(t *testing.T) {
	f := newRoundFixture(t)
	old := ccLinkMaxBodyReads
	ccLinkMaxBodyReads = 1
	t.Cleanup(func() { ccLinkMaxBodyReads = old })
	for i := 0; i < 2; i++ {
		th := f.ccThread(fmt.Sprintf("cc-th%d", i))
		agent := fmt.Sprintf("a000000000000000%d", i+1)
		at := time.Duration(i) * time.Minute
		f.ccCall(f.ccTrace(th, fmt.Sprintf("cc-main%d", i), trace.KindUser), at, ccParentBody(ccAgentUse("t1", "Find docs", "look"), ccResult("t1", "agentId: "+agent)), "")
		f.ccCall(f.ccTrace(th, fmt.Sprintf("cc-sub%d", i), trace.KindAuxiliary), at+time.Second, ccUserBody("different\n"), agent)
	}
	loads := countCCBodyLoads(t)
	linked := func() int {
		n := 0
		for _, g := range f.ccList(f.window()).aux {
			if g.ParentKey != nil {
				n++
			}
		}
		return n
	}

	require.Equal(t, 1, linked())
	require.Equal(t, 1, *loads)
	require.Equal(t, 2, linked(), "cached parents are free, so a reload links the rest")
	require.Equal(t, 2, *loads)
}
