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
	"fmt"
	"testing"
	"time"

	"entgo.io/ent/dialect/sql"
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

// cxSet changes a column that ent treats as immutable.
func (f *roundFixture) cxSet(r *ent.Request, column string, value any) {
	f.client.Request.UpdateOne(r).Modify(func(u *sql.UpdateBuilder) { u.Set(column, value) }).ExecX(f.ctx)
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

func TestCxSubagent_VisibleKinds(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cx-th")
	main := f.ccTrace(th, "01a-main", trace.KindUser)
	f.cxCall(main, 0, "", cxMeta("cx-th", "", "/root"))
	f.cxCall(f.ccTrace(th, "01a-sub", trace.KindAuxiliary), time.Second, "collab_spawn", cxMeta("th-a", "01a-main", "/root/a"))
	// The empty kind stands for title requests, which carry no subagent header.
	for i, kind := range []string{"review", "compact", "memory_consolidation", "guardian", ""} {
		f.cxCall(f.ccTrace(th, fmt.Sprintf("01a-x%d", i), trace.KindAuxiliary), time.Duration(i+2)*time.Second, kind, cxMeta("th-x", "01a-main", "/root"))
	}

	res, err := f.svc.ListRounds(f.ctx, f.window())
	require.NoError(t, err)
	var ids []string
	for _, r := range res.Rounds {
		ids = append(ids, r.TraceID)
	}
	require.ElementsMatch(t, []string{"01a-main", "01a-sub"}, ids)

	snap, err := f.svc.SessionSnapshots(f.ctx, traceGUID(main.ID))
	require.NoError(t, err)
	require.Len(t, snap.Rounds, 1)
}

func TestCxSubagent_SessionsPerAgent(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cx-th")
	f.cxCall(f.ccTrace(th, "01a-main", trace.KindUser), 0, "", cxMeta("cx-th", "", "/root"))
	a1 := f.ccTrace(th, "01a-a1", trace.KindAuxiliary)
	a2 := f.ccTrace(th, "01a-a2", trace.KindAuxiliary)
	f.cxCall(a1, time.Second, "collab_spawn", cxMeta("th-a", "01a-main", "/root/a"))
	f.cxCall(f.ccTrace(th, "01a-b", trace.KindAuxiliary), 2*time.Second, "collab_spawn", cxMeta("th-b", "01a-main", "/root/b"))
	f.cxCall(a2, 3*time.Second, "collab_spawn", cxMeta("th-a", "01a-main", "/root/a"))

	got := f.ccList(f.window())
	require.Len(t, got.user, 1)
	require.Len(t, got.aux, 2)
	counts := map[int]int{}
	for _, g := range got.aux {
		counts[len(g.Rounds)]++
		require.Regexp(t, `^agent:\d+:codex:7:[0-9a-f]{16}:true$`, g.Key)
		require.NotContains(t, g.Key, "th-")
		require.Nil(t, g.FirstUserQuery)
		for _, r := range g.Rounds {
			require.Equal(t, strp(""), r.OpeningPreview)
		}
	}
	require.Equal(t, map[int]int{1: 1, 2: 1}, counts)

	// Opening either round lists all rounds of this subagent and nothing else.
	for _, tr := range []*ent.Trace{a1, a2} {
		snap, err := f.svc.SessionSnapshots(f.ctx, traceGUID(tr.ID))
		require.NoError(t, err)
		require.Len(t, snap.Rounds, 2)
		require.Equal(t, traceGUID(a1.ID), snap.Rounds[0].RoundID)
		require.Equal(t, traceGUID(a2.ID), snap.Rounds[1].RoundID)
	}
}

func TestCxSubagent_MissingThreadID(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cx-th")
	f.cxCall(f.ccTrace(th, "01a-a", trace.KindAuxiliary), 0, "collab_spawn", cxMeta("", "01a-main", "/root/a"))
	f.cxCall(f.ccTrace(th, "01a-b", trace.KindAuxiliary), time.Second, "collab_spawn", `{"thread_id":`)

	got := f.ccList(f.window())
	require.Empty(t, got.user)
	require.Len(t, got.aux, 2)
	for _, g := range got.aux {
		require.Regexp(t, `^trace:\d+:codex:7:true$`, g.Key)
	}
}

func TestCxSubagent_OtherUserAgent(t *testing.T) {
	f := newRoundFixture(t)
	r := f.cxCall(f.ccTrace(f.ccThread("cx-th"), "01a-sub", trace.KindAuxiliary), 0, "collab_spawn", cxMeta("th-a", "01a-main", "/root/a"))
	f.cxSet(r, request.FieldUserAgent, "my-tool/1.0")

	got := f.ccList(f.window())
	require.Empty(t, got.user)
	require.Len(t, got.aux, 1)
	require.Equal(t, "other", got.aux[0].Client)
}

func TestCxSubagent_HeaderQueryIsBatched(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cx-th")
	var first *ent.Trace
	for i := 0; i < 5; i++ {
		tr := f.ccTrace(th, fmt.Sprintf("01a-p%d", i), trace.KindUser)
		if first == nil {
			first = tr
		}
		f.cxCall(tr, time.Duration(i)*time.Minute, "", cxMeta("cx-th", "", "/root"))
	}
	queries := countCxQueries(t)

	f.ccList(f.window())
	require.Equal(t, 1, *queries, "one query per window, not per trace")

	*queries = 0
	snap, err := f.svc.SessionSnapshots(f.ctx, traceGUID(first.ID))
	require.NoError(t, err)
	require.Len(t, snap.Rounds, 5)
	require.Equal(t, 2, *queries, "one for the anchor trace, one for all siblings")
}

// cxPair stores one main round and one subagent round /root/a spawned by it.
func (f *roundFixture) cxPair() (main, sub *ent.Request) {
	th := f.ccThread("cx-th")
	main = f.cxCall(f.ccTrace(th, "01a-main", trace.KindUser), 0, "", cxMeta("cx-th", "", "/root"))
	sub = f.cxCall(f.ccTrace(th, "01a-a", trace.KindAuxiliary), time.Second, "collab_spawn", cxMeta("th-a", "01a-main", "/root/a"))
	return main, sub
}

// cxFollowup stores two main rounds that both gave work to the same subagent.
func (f *roundFixture) cxFollowup() (m1, m2 *ent.Trace) {
	th := f.ccThread("cx-th")
	m1 = f.ccTrace(th, "01a-m1", trace.KindUser)
	f.cxCall(m1, 0, "", cxMeta("cx-th", "", "/root"))
	f.cxCall(f.ccTrace(th, "01a-a1", trace.KindAuxiliary), time.Second, "collab_spawn", cxMeta("th-a", "01a-m1", "/root/a"))
	m2 = f.ccTrace(th, "01a-m2", trace.KindUser)
	f.cxCall(m2, time.Minute, "", cxMeta("cx-th", "", "/root"))
	f.cxCall(f.ccTrace(th, "01a-a2", trace.KindAuxiliary), 2*time.Minute, "collab_spawn", cxMeta("th-a", "01a-m2", "/root/a"))
	return m1, m2
}

func TestCxLinks_NamesParentAndFollowup(t *testing.T) {
	f := newRoundFixture(t)
	m1, _ := f.cxFollowup()

	got := f.ccList(f.window())
	require.Len(t, got.user, 1)
	require.Len(t, got.aux, 1)
	require.Len(t, got.aux[0].Rounds, 2)
	require.Equal(t, strp("a"), got.aux[0].TaskName)
	require.Equal(t, &got.user[0].Key, got.aux[0].ParentKey)
	require.Equal(t, traceGUID(m1.ID), *got.aux[0].ParentRoundID)
}

func TestCxLinks_WindowOnlyHasFollowup(t *testing.T) {
	f := newRoundFixture(t)
	_, m2 := f.cxFollowup()
	in := f.window()
	in.StartTime = f.t0.Add(30 * time.Second)

	got := f.ccList(in)
	require.Len(t, got.aux, 1)
	require.Len(t, got.aux[0].Rounds, 1)
	require.NotNil(t, got.aux[0].ParentRoundID)
	require.Equal(t, traceGUID(m2.ID), *got.aux[0].ParentRoundID)
}

func TestCxLinks_Nested(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cx-th")
	f.cxCall(f.ccTrace(th, "01a-main", trace.KindUser), 0, "", cxMeta("cx-th", "", "/root"))
	child := f.ccTrace(th, "01a-child", trace.KindAuxiliary)
	f.cxCall(child, time.Second, "collab_spawn", cxMeta("th-child", "01a-main", "/root/child"))
	// Ingestion puts a grandchild under the child's own thread.
	f.cxCall(f.ccTrace(f.ccThread("th-child"), "01a-grand", trace.KindAuxiliary), 2*time.Second, "collab_spawn", cxMeta("th-grand", "01a-child", "/root/child/grandchild"))

	byName := map[string]*RoundSession{}
	for _, g := range f.ccList(f.window()).aux {
		require.NotNil(t, g.TaskName)
		byName[*g.TaskName] = g
	}
	require.Len(t, byName, 2)
	require.Equal(t, &byName["child"].Key, byName["grandchild"].ParentKey)
	require.Equal(t, traceGUID(child.ID), *byName["grandchild"].ParentRoundID)
}

func TestCxLinks_SplitParentLinksSessionOnly(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cx-th")
	main := f.ccTrace(th, "01a-main", trace.KindUser)
	f.cxCall(main, 0, "", cxMeta("cx-th", "", "/root"))
	f.cxCall(main, 31*time.Minute, "", cxMeta("cx-th", "", "/root"))
	f.cxCall(f.ccTrace(th, "01a-a", trace.KindAuxiliary), 32*time.Minute, "collab_spawn", cxMeta("th-a", "01a-main", "/root/a"))

	got := f.ccList(f.window())
	require.Len(t, got.user, 1)
	require.Len(t, got.user[0].Rounds, 2)
	require.Equal(t, &got.user[0].Key, got.aux[0].ParentKey)
	require.Nil(t, got.aux[0].ParentRoundID)
}

func TestCxLinks_RootName(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cx-th")
	main := f.ccTrace(th, "01a-main", trace.KindUser)
	f.cxCall(main, 0, "", cxMeta("cx-th", "", "/root"))
	f.cxCall(f.ccTrace(th, "01a-a", trace.KindAuxiliary), time.Second, "collab_spawn", cxMeta("th-a", "01a-main", "/root"))
	f.cxCall(f.ccTrace(th, "01a-b", trace.KindAuxiliary), 2*time.Second, "collab_spawn", cxMeta("th-b", "01a-main", ""))

	got := f.ccList(f.window())
	require.Len(t, got.aux, 2)
	for _, g := range got.aux {
		require.Nil(t, g.TaskName)
		require.NotNil(t, g.ParentRoundID)
		require.Equal(t, traceGUID(main.ID), *g.ParentRoundID)
	}
}

func TestCxLinks_BadMetadata(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cx-th")
	f.cxCall(f.ccTrace(th, "01a-main", trace.KindUser), 0, "", cxMeta("cx-th", "", "/root"))
	f.cxCall(f.ccTrace(th, "01a-a", trace.KindAuxiliary), time.Second, "collab_spawn", `{"thread_id":`)

	got := f.ccList(f.window())
	require.Len(t, got.aux, 1)
	require.Nil(t, got.aux[0].TaskName)
	require.Nil(t, got.aux[0].ParentKey)
}

// requireCxUnlinked expects one named subagent without a parent.
func requireCxUnlinked(t *testing.T, got ccLinkResult) {
	t.Helper()
	require.Len(t, got.aux, 1)
	require.Equal(t, strp("a"), got.aux[0].TaskName)
	require.Nil(t, got.aux[0].ParentKey)
	require.Nil(t, got.aux[0].ParentRoundID)
}

func TestCxLinks_OtherScope(t *testing.T) {
	t.Run("member", func(t *testing.T) {
		f := newRoundFixture(t)
		main, _ := f.cxPair()
		f.cxSet(main, request.FieldUserID, 8)
		got := f.ccList(f.window())
		require.Len(t, got.user, 1)
		requireCxUnlinked(t, got)
	})
	t.Run("api key", func(t *testing.T) {
		f := newRoundFixture(t)
		main, _ := f.cxPair()
		key := f.client.APIKey.Create().SetKey("ah-cx-other").SetName("other").SetProjectID(f.projA).SaveX(f.ctx)
		f.cxSet(main, request.FieldAPIKeyID, key.ID)
		got := f.ccList(f.window())
		require.Len(t, got.user, 1)
		requireCxUnlinked(t, got)
	})
	t.Run("project", func(t *testing.T) {
		f := newRoundFixture(t)
		f.call(f.projB, f.trace(f.projB, "01a-main", trace.KindUser), callSpec{agent: "Codex Desktop/0.180.0", userID: 7, status: request.StatusCompleted, latency: 500})
		f.cxCall(f.ccTrace(f.ccThread("cx-th"), "01a-a", trace.KindAuxiliary), time.Second, "collab_spawn", cxMeta("th-a", "01a-main", "/root/a"))
		requireCxUnlinked(t, f.ccList(f.window()))
	})
}

func TestCxLinks_ChildBeforeParent(t *testing.T) {
	f := newRoundFixture(t)
	th := f.ccThread("cx-th")
	f.cxCall(f.ccTrace(th, "01a-main", trace.KindUser), time.Minute, "", cxMeta("cx-th", "", "/root"))
	f.cxCall(f.ccTrace(th, "01a-a", trace.KindAuxiliary), 0, "collab_spawn", cxMeta("th-a", "01a-main", "/root/a"))
	requireCxUnlinked(t, f.ccList(f.window()))
}

func TestCxLinks_SelfParent(t *testing.T) {
	f := newRoundFixture(t)
	f.cxCall(f.ccTrace(f.ccThread("cx-th"), "01a-a", trace.KindAuxiliary), 0, "collab_spawn", cxMeta("th-a", "01a-a", "/root/a"))
	requireCxUnlinked(t, f.ccList(f.window()))
}

func TestCxLinks_ParentFilteredOut(t *testing.T) {
	f := newRoundFixture(t)
	main, sub := f.cxPair()
	f.cxSet(main, request.FieldModelID, "m-parent")
	f.cxSet(sub, request.FieldModelID, "m-sub")
	in := f.window()
	in.ModelIDs = []string{"m-sub"}

	got := f.ccList(in)
	require.Empty(t, got.user)
	requireCxUnlinked(t, got)
}

func TestCxLinks_SameNameInTwoSessions(t *testing.T) {
	f := newRoundFixture(t)
	want := map[int]bool{}
	for i := 1; i <= 2; i++ {
		th := f.ccThread(fmt.Sprintf("cx-th%d", i))
		main := f.ccTrace(th, fmt.Sprintf("01a-main%d", i), trace.KindUser)
		want[main.ID] = true
		f.cxCall(main, time.Duration(i)*time.Minute, "", cxMeta(th.ThreadID, "", "/root"))
		f.cxCall(f.ccTrace(th, fmt.Sprintf("01a-a%d", i), trace.KindAuxiliary), time.Duration(i)*time.Minute+time.Second, "collab_spawn", cxMeta(fmt.Sprintf("th-a%d", i), main.TraceID, "/root/a"))
	}

	got := f.ccList(f.window())
	require.Len(t, got.aux, 2)
	parents := map[int]bool{}
	for _, g := range got.aux {
		require.Equal(t, strp("a"), g.TaskName)
		require.NotNil(t, g.ParentRoundID)
		parents[g.ParentRoundID.ID] = true
	}
	require.Equal(t, want, parents)
}

func TestCxLinks_ParentTraceInTwoSessions(t *testing.T) {
	f := newRoundFixture(t)
	main, _ := f.cxPair()
	tr := f.client.Trace.GetX(f.ctx, main.TraceID)
	// Another client in the same trace makes a second session of the same member and key.
	f.cxSet(f.cxCall(tr, 500*time.Millisecond, "", ""), request.FieldUserAgent, "my-tool/1.0")

	got := f.ccList(f.window())
	require.Len(t, got.user, 2)
	requireCxUnlinked(t, got)
}

func TestCxLinks_ParentCutFromResult(t *testing.T) {
	at := time.Unix(1000, 0)
	parent, child := &RoundSession{Key: "p"}, &RoundSession{Key: "c", Auxiliary: true}
	calls := []*riCall{{req: &ent.Request{ProjectID: 1}, userID: 7}}
	var l cxLinks
	l.observe(parent, &RoundInsight{StartedAt: at}, riTrace{traceID: "main"}, harnessSegment{calls: calls}, 1)
	l.observe(child, &RoundInsight{StartedAt: at.Add(time.Second)}, riTrace{traceID: "sub"}, harnessSegment{calls: calls, auxiliary: true, cx: &cxAgent{parentTurnID: "main", name: "a"}}, 1)

	l.resolve([]*RoundSession{child})
	require.Equal(t, strp("a"), child.TaskName)
	require.Nil(t, child.ParentKey, "the session cap removed the parent")

	l.resolve([]*RoundSession{parent, child})
	require.Equal(t, &parent.Key, child.ParentKey)
}

func TestCxSubagent_NoThreadStaysPerTrace(t *testing.T) {
	f := newRoundFixture(t)
	for i := 0; i < 2; i++ {
		tr := f.trace(f.projA, fmt.Sprintf("01a-a%d", i), trace.KindAuxiliary)
		f.cxCall(tr, time.Duration(i)*time.Second, "collab_spawn", cxMeta("th-a", "01a-main", "/root/a"))
	}

	got := f.ccList(f.window())
	require.Len(t, got.aux, 2, "snapshots cannot find siblings without a thread")
}

func TestCxSubagent_LaterSegmentWithoutHeader(t *testing.T) {
	for _, kind := range []string{"", "compact"} {
		t.Run("kind="+kind, func(t *testing.T) {
			f := newRoundFixture(t)
			main, sub := f.cxPair()
			tr := f.client.Trace.GetX(f.ctx, sub.TraceID)
			f.cxCall(tr, 40*time.Minute, kind, "")

			got := f.ccList(f.window())
			require.Len(t, got.user, 1)
			require.Len(t, got.user[0].Rounds, 1, "the subagent's later round is not an employee round")
			require.Len(t, got.aux, 1)
			require.Len(t, got.aux[0].Rounds, 2)
			for _, r := range got.aux[0].Rounds {
				require.Equal(t, strp(""), r.OpeningPreview)
			}
			require.Equal(t, traceGUID(main.TraceID), *got.aux[0].ParentRoundID)

			snap, err := f.svc.SessionSnapshots(f.ctx, traceGUID(tr.ID))
			require.NoError(t, err)
			require.Len(t, snap.Rounds, 2)
		})
	}
}
