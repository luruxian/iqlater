// 职责: 在真实 PostgreSQL 上验证轮次诊断的聚合与查看路径：时间窗、项目隔离、辅助轮次排除、筛选、排序、工具解析。
// 关联文件:
//   internal/server/biz/round_insight.go
//   internal/server/biz/trace_test.go
//   internal/pkg/pgtest/pgtest.go
// 注意事项:
//   连不上 AXONHUB_TEST_PG_DSN 指定的库时失败，不会跳过。
//   请求体用真实的 Chat Completions JSON，经过和生产相同的解析路径取出工具调用和结果。

package biz

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/requestexecution"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/objects"
)

type roundFixture struct {
	t      *testing.T
	svc    *RoundInsightService
	client *ent.Client
	ctx    context.Context
	projA  int
	projB  int
	t0     time.Time
}

func newRoundFixture(t *testing.T) *roundFixture {
	t.Helper()

	traceService, client := setupTestTraceService(t, nil)
	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), client))

	a := client.Project.Create().SetName("dept-a").SetStatus(project.StatusActive).SaveX(ctx)
	b := client.Project.Create().SetName("dept-b").SetStatus(project.StatusActive).SaveX(ctx)

	return &roundFixture{
		t:      t,
		svc:    NewRoundInsightService(client, traceService.requestService),
		client: client,
		ctx:    contexts.WithProjectID(ctx, a.ID),
		projA:  a.ID,
		projB:  b.ID,
		t0:     time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC),
	}
}

func (f *roundFixture) trace(proj int, id string, kind trace.Kind) *ent.Trace {
	return f.client.Trace.Create().SetProjectID(proj).SetTraceID(id).SetKind(kind).SaveX(f.ctx)
}

type callSpec struct {
	at      time.Duration
	latency int64
	status  request.Status
	model   string
	userID  int
	body    string
	format  string
	agent   string
	usage   *[2]int64 // prompt, completion
	execs   []execSpec
}

type execSpec struct {
	status requestexecution.Status
	code   int
	msg    string
	ms     int64
}

func (f *roundFixture) call(proj int, tr *ent.Trace, c callSpec) *ent.Request {
	body := c.body
	if body == "" {
		body = `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
	}

	model := c.model
	if model == "" {
		model = "gpt-x"
	}

	at := f.t0.Add(c.at)

	cr := f.client.Request.Create().SetProjectID(proj).SetTraceID(tr.ID).SetModelID(model).
		SetFormat("openai/chat_completions").SetRequestBody(objects.JSONRawMessage(body)).
		SetStatus(c.status).SetStream(true).SetMetricsLatencyMs(c.latency).SetMetricsFirstTokenLatencyMs(c.latency / 4).
		SetCreatedAt(at).SetUpdatedAt(at.Add(time.Duration(c.latency) * time.Millisecond))
	if c.agent != "" {
		cr.SetUserAgent(c.agent)
	}
	if c.format != "" {
		cr.SetFormat(c.format)
	}
	if c.userID != 0 {
		cr.SetUserID(c.userID)
	}

	req := cr.SaveX(f.ctx)

	for _, e := range c.execs {
		ec := f.client.RequestExecution.Create().SetProjectID(proj).SetRequestID(req.ID).SetModelID(model).
			SetFormat("openai/chat_completions").SetRequestBody(objects.JSONRawMessage(`{}`)).
			SetStatus(e.status).SetMetricsLatencyMs(e.ms)
		if e.code != 0 {
			ec.SetResponseStatusCode(e.code)
		}

		if e.msg != "" {
			ec.SetErrorMessage(e.msg)
		}

		ec.SaveX(f.ctx)
	}

	if c.usage != nil {
		f.client.UsageLog.Create().SetRequestID(req.ID).SetProjectID(proj).SetModelID(model).
			SetPromptTokens(c.usage[0]).SetCompletionTokens(c.usage[1]).SetTotalTokens(c.usage[0] + c.usage[1]).
			SetPromptCachedTokens(c.usage[0] / 2).SaveX(f.ctx)
	}

	return req
}

func (f *roundFixture) window() RoundInsightsInput {
	return RoundInsightsInput{StartTime: f.t0.Add(-time.Hour), EndTime: f.t0.Add(2 * time.Hour)}
}

func ok(execMs int64) []execSpec {
	return []execSpec{{status: requestexecution.StatusCompleted, ms: execMs}}
}

func traceGUID(id int) objects.GUID { return objects.GUID{Type: ent.TypeTrace, ID: id} }

func tokens(in, out int64) *[2]int64 { return &[2]int64{in, out} }

const (
	toolFirstBody = `{"model":"m","messages":[{"role":"user","content":"do it"}]}`
	toolLastBody  = `{"model":"m","messages":[
	  {"role":"user","content":"do it"},
	  {"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"bash","arguments":"{\"cmd\":\"ls\"}"}}]},
	  {"role":"tool","tool_call_id":"c1","content":"Exit code: 1\nWall time: 2.5 seconds\nOutput:\nfail"},
	  {"role":"assistant","content":null,"tool_calls":[{"id":"c2","type":"function","function":{"name":"read_file","arguments":"{}"}}]},
	  {"role":"tool","tool_call_id":"c2","content":"file contents"}]}`
)

func TestRoundInsight_ToolDiagnostic(t *testing.T) {
	f := newRoundFixture(t)
	tr := f.trace(f.projA, "tool-diagnostic", trace.KindUser)
	first := f.call(f.projA, tr, callSpec{status: request.StatusCompleted, body: toolFirstBody, latency: 50})
	last := `{"model":"m","messages":[{"role":"user","content":"do it"},{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"pwsh","arguments":"{\"description\":\"运行轮次状态边界单测并核对失败分类\",\"command\":\"go test ./...\"}"}}]},{"role":"tool","tool_call_id":"c1","content":"--- FAIL: TestRoundOutcomeBoundaries/stream_interrupted\nprivate@example.test\nexpected: \"failed\"\nactual: \"canceled\"\n[exit code: 1]"}]}`
	second := f.call(f.projA, tr, callSpec{status: request.StatusCompleted, body: last, latency: 50, at: time.Second})
	id := traceGUID(tr.ID)
	req := objects.GUID{Type: ent.TypeRequest, ID: first.ID}
	detail, err := f.svc.RoundDetail(f.ctx, id)
	require.NoError(t, err)
	require.True(t, detail.ToolAttribution)
	require.Len(t, detail.Calls[0].Tools, 1)
	require.Equal(t, strp("test_failed"), detail.Calls[0].Tools[0].Category)
	require.Equal(t, "completed", detail.Round.Status)
	d, err := f.svc.ToolDiagnostic(f.ctx, id, req, 0)
	require.NoError(t, err)
	require.NotNil(t, d)
	require.Equal(t, strp("运行轮次状态边界单测并核对失败分类"), d.Description)
	require.Equal(t, strp("go test ./..."), d.Command)
	require.Contains(t, *d.ErrorExcerpt, `expected: "failed"`)
	require.Contains(t, *d.ErrorExcerpt, `actual: "canceled"`)
	require.Contains(t, *d.Output, "private@example.test")
	// 非管理员只拿到失败摘要，原始描述、命令与输出必须为空。
	member := contexts.WithUser(contexts.WithProjectID(authz.NewUserContext(ent.NewContext(context.Background(), f.client), 7), f.projA), &ent.User{ID: 7, Scopes: []string{"read_requests"}})
	require.False(t, riCanInspect(member))
	limited, err := f.svc.ToolDiagnostic(member, id, req, 0)
	require.NoError(t, err)
	require.NotNil(t, limited)
	require.Nil(t, limited.Description)
	require.Nil(t, limited.Command)
	require.Nil(t, limited.Output)
	require.False(t, limited.Truncated)
	require.Equal(t, d.ErrorExcerpt, limited.ErrorExcerpt)
	for _, bad := range []struct {
		ctx     context.Context
		request objects.GUID
		index   int
	}{
		{f.ctx, req, -1}, {f.ctx, req, 1}, {f.ctx, id, 0}, {f.ctx, objects.GUID{Type: ent.TypeRequest, ID: second.ID}, 0}, {contexts.WithProjectID(f.ctx, f.projB), req, 0},
	} {
		got, err := f.svc.ToolDiagnostic(bad.ctx, id, bad.request, bad.index)
		require.NoError(t, err)
		require.Nil(t, got)
	}
	log := "exit code: 0\n" + strings.Repeat("x", 5000) + "\n[exit code: 1]\n"
	require.Equal(t, RoundOutcomeFailure, analyzeToolResult("pwsh", &log, false, true).Outcome)
}

func TestRoundInsight_DelegationAndEnglishUserSessions(t *testing.T) {
	f := newRoundFixture(t)
	add := func(id, body string, user int, at time.Duration) *ent.Trace {
		tr := f.trace(f.projA, id, trace.KindUser)
		f.call(f.projA, tr, callSpec{agent: "deepseek-harness", format: "openai/responses", body: body, userID: user, at: at, status: request.StatusCompleted, latency: 500, usage: tokens(10, 2)})
		return tr
	}
	parent := `{"input":[{"role":"user","content":"Write a report"},{"type":"function_call","call_id":"call_1","name":"subagent_fork","arguments":"{\"description\":\"数据核对\",\"prompt\":\"check data\"}"}]}`
	child := `{"input":[{"role":"user","content":[{"type":"input_text","text":"Agent lead sent a message: "},{"type":"input_text","text":"check data"},{"type":"input_text","text":"Your final answer is delivered automatically if your parent is still online."}]}]}`
	main := add("main", parent, 7, 0)
	add("worker", child, 7, time.Second)
	add("another-user", child, 8, 2*time.Second)
	add("probe", `{"input":"Connectivity test. Do not use tools. Reply with exactly RELAY_OK and nothing else."}`, 7, 3*time.Second)
	add("file", `{"input":"Read the file probe.txt in the current directory with your file reading tool and reply with only its first word."}`, 7, 4*time.Second)
	res, err := f.svc.ListRounds(f.ctx, f.window())
	require.NoError(t, err)
	require.Len(t, res.Sessions, 5)
	require.Equal(t, 50, res.Summary.InputTokens)
	for _, g := range res.Sessions[:2] {
		require.Nil(t, g.TestKind)
		require.False(t, g.Auxiliary)
		require.NotEmpty(t, *g.Rounds[0].OpeningPreview)
	}
	require.Nil(t, res.Sessions[2].ParentKey)
	worker := res.Sessions[3]
	require.True(t, worker.Auxiliary)
	require.Equal(t, &res.Sessions[4].Key, worker.ParentKey)
	require.Equal(t, traceGUID(main.ID), *worker.ParentRoundID)
	require.Equal(t, strp("数据核对"), worker.TaskName)
	require.Nil(t, res.Sessions[4].TestKind)
	add("duplicate", parent, 7, 5*time.Second)
	res, err = f.svc.ListRounds(f.ctx, f.window())
	require.NoError(t, err)
	for _, g := range res.Sessions {
		require.Nil(t, g.ParentKey)
	}
}

func TestRoundInsight_ChunkedSessions(t *testing.T) {
	f := newRoundFixture(t)
	tr := f.trace(f.projA, "session-chunk", trace.KindUser)
	for i, suffix := range []string{"", `,{"role":"user","content":"second"}`} {
		body := `{"input":[{"role":"developer","content":"` + strings.Repeat("a", 50000) + `"},{"role":"user","content":"first"}` + suffix + `]}`
		plan := PrepareChunkedRequestBody([]byte(body))
		require.NotNil(t, plan)
		err := f.svc.RunInTransaction(f.ctx, func(ctx context.Context) error {
			tx := ent.FromContext(ctx)
			at := f.t0.Add(time.Duration(i) * time.Minute)
			r := tx.Request.Create().SetProjectID(f.projA).SetTraceID(tr.ID).SetModelID("m").SetUserAgent("DeepSeek-Harness").SetCreatedAt(at).SetUpdatedAt(at).SetRequestBodyChunked(true).SetRequestBody(plan.Manifest).SetStatus(request.StatusCompleted).SaveX(ctx)
			return plan.Save(ctx, tx, f.projA, r.ID, 0)
		})
		require.NoError(t, err)
	}
	res, err := f.svc.ListRounds(f.ctx, f.window())
	require.NoError(t, err)
	require.Len(t, res.Sessions, 1)
	require.Len(t, res.Sessions[0].Rounds, 2)
	require.Equal(t, strp("second"), res.Sessions[0].Rounds[1].OpeningPreview)
}

func TestRoundInsight_SessionsAndDetails(t *testing.T) {
	f := newRoundFixture(t)
	tr := f.trace(f.projA, "session-1", trace.KindUser)
	first := `{"model":"m","input":[{"role":"user","content":"first"}]}`
	second := `{"model":"m","input":[{"role":"user","content":"first"},{"role":"assistant","content":"ok"},{"role":"user","content":"next"}]}`
	for i, body := range []string{first, first, second} {
		f.call(f.projA, tr, callSpec{agent: "DeepSeek-Harness", format: "openai/responses", body: body, at: time.Duration(i) * time.Minute, status: request.StatusCompleted, latency: 500, usage: tokens(20, 5)})
	}
	thread := f.client.Thread.Create().SetThreadID("thread-a").SetProjectID(f.projA).SaveX(f.ctx)
	for i, id := range []string{"cx-first", "cx-second"} {
		traceRow := f.client.Trace.Create().SetProjectID(f.projA).SetThreadID(thread.ID).SetTraceID(id).SetKind(trace.KindUser).SaveX(f.ctx)
		f.call(f.projA, traceRow, callSpec{at: time.Duration(i) * time.Hour, status: request.StatusCompleted, latency: 1000})
	}
	in := f.window()
	limit := 1
	in.Limit = &limit
	res, err := f.svc.ListRounds(f.ctx, in)
	require.NoError(t, err)
	require.Len(t, res.Rounds, 1)
	require.Equal(t, 4, res.Summary.RoundCount)
	require.Len(t, res.Sessions, 2)
	require.Equal(t, "codex", res.Sessions[0].Client)
	require.Equal(t, 2, res.Sessions[0].Summary.RoundCount)
	g := res.Sessions[1]
	require.Equal(t, 2, g.Summary.RoundCount)
	require.Equal(t, 3, g.Summary.Coverage.CallsWithUsage)
	require.Equal(t, 60, g.Summary.InputTokens)
	require.Equal(t, 15, g.Summary.OutputTokens)
	require.Equal(t, 60500, g.Rounds[0].DurationMs)
	require.Equal(t, 500, g.Rounds[1].DurationMs)
	require.Equal(t, strp("next"), g.Rounds[1].OpeningPreview)
	for _, round := range g.Rounds {
		detail, err := f.svc.RoundDetail(f.ctx, round.ID)
		require.NoError(t, err)
		require.NotNil(t, detail)
		require.Len(t, detail.Calls, round.CallCount)
		require.Equal(t, round.OpeningPreview, detail.Round.OpeningPreview)
	}
}

func TestRoundInsight_ClientAndModelOptions(t *testing.T) {
	f := newRoundFixture(t)
	tr := f.trace(f.projA, "session-example", trace.KindUser)
	for i, model := range []string{"retired", "a", "a", "b"} {
		f.call(f.projA, tr, callSpec{at: time.Duration(i) * time.Minute, agent: "DeepSeek-Harness/1", userID: 7, model: model, status: request.StatusCompleted})
	}
	f.call(f.projA, tr, callSpec{at: time.Hour, agent: "codex_cli_rs/1", userID: 7, model: "c", status: request.StatusCompleted})
	in := f.window()
	in.Client = strp("harness")
	in.ModelIDs = []string{"retired", "b"}
	res, err := f.svc.ListRounds(f.ctx, in)
	require.NoError(t, err)
	require.Equal(t, 1, res.Summary.RoundCount)
	require.Equal(t, 4, res.Summary.CallCount)
	require.Equal(t, []*RoundModelOption{{"a", 2}, {"b", 1}, {"retired", 1}}, res.ModelOptions)
	in.Client = strp("codex")
	res, err = f.svc.ListRounds(f.ctx, in)
	require.NoError(t, err)
	require.Empty(t, res.Rounds)
	require.Equal(t, []*RoundModelOption{{"c", 1}}, res.ModelOptions)
	in.ModelIDs = []string{"missing", "c"}
	res, err = f.svc.ListRounds(f.ctx, in)
	require.NoError(t, err)
	require.Equal(t, 1, res.Summary.CallCount)
	in.Client = strp("invalid")
	_, err = f.svc.ListRounds(f.ctx, in)
	require.Error(t, err)
}

func TestRoundInsight_ListAggregatesScopesAndFilters(t *testing.T) {
	f := newRoundFixture(t)

	// Round 1: three calls, a retried one and a failed one.
	r1 := f.trace(f.projA, "round-1", trace.KindUser)
	f.call(f.projA, r1, callSpec{at: 0, latency: 2000, status: request.StatusCompleted, userID: 7, usage: tokens(100, 10), execs: ok(2000)})
	f.call(f.projA, r1, callSpec{at: 5 * time.Second, latency: 1000, status: request.StatusCompleted, userID: 7, usage: tokens(300, 20), execs: []execSpec{
		{status: requestexecution.StatusFailed, code: 503, msg: "No available accounts", ms: 400},
		{status: requestexecution.StatusCompleted, ms: 600},
	}})
	f.call(f.projA, r1, callSpec{at: 70 * time.Second, latency: 500, status: request.StatusFailed, userID: 7})

	// Round 2: one quick call without usage, another model, another user.
	r2 := f.trace(f.projA, "round-2", trace.KindUser)
	f.call(f.projA, r2, callSpec{at: time.Minute, latency: 800, status: request.StatusCompleted, model: "claude-x", userID: 8, execs: ok(800)})

	// Excluded: auxiliary round, other project, and a request outside the window.
	aux := f.trace(f.projA, "aux-1", trace.KindAuxiliary)
	f.call(f.projA, aux, callSpec{at: 0, latency: 300, status: request.StatusCompleted, usage: tokens(1, 1), execs: ok(300)})

	other := f.trace(f.projB, "other-project", trace.KindUser)
	f.call(f.projB, other, callSpec{at: 0, latency: 300, status: request.StatusCompleted, usage: tokens(1, 1), execs: ok(300)})

	old := f.trace(f.projA, "too-old", trace.KindUser)
	f.call(f.projA, old, callSpec{at: -48 * time.Hour, latency: 300, status: request.StatusCompleted, usage: tokens(1, 1), execs: ok(300)})

	res, err := f.svc.ListRounds(f.ctx, f.window())
	require.NoError(t, err)

	require.Equal(t, 2, res.Summary.RoundCount, "auxiliary, foreign project and out-of-window rounds are excluded")
	require.Equal(t, 4, res.Summary.CallCount)
	require.Len(t, res.Rounds, 2)
	require.Equal(t, "round-1", res.Rounds[0].TraceID, "default order is by duration, longest first")
	require.Equal(t, 70500, res.Rounds[0].DurationMs)
	require.Equal(t, 67000, res.Rounds[0].GapMs)
	require.Equal(t, 64000, res.Rounds[0].LongGapMs)
	require.Equal(t, 400, res.Rounds[0].InputTokens)
	require.Equal(t, 30, res.Rounds[0].OutputTokens)
	require.Equal(t, 1, res.Rounds[0].RetryCount)
	require.Equal(t, 1, res.Rounds[0].FailedCalls)
	require.Equal(t, 1, res.Rounds[1].UnknownUsageCalls)
	require.Equal(t, 1, res.Summary.AnomalyRoundCount, "round 1 has an upstream failure; round 2 has none")

	require.Equal(t, 4, res.Summary.Coverage.CallCount)
	require.Equal(t, 2, res.Summary.Coverage.CallsWithUsage)
	require.Equal(t, 4, res.Summary.Coverage.CallsWithLatency)
	require.False(t, res.Summary.Coverage.Truncated)

	byTokens := f.window()
	sortBy := "tokens"
	byTokens.Sort = &sortBy
	res, err = f.svc.ListRounds(f.ctx, byTokens)
	require.NoError(t, err)
	require.Equal(t, "round-1", res.Rounds[0].TraceID)

	model := "claude-x"
	byModel := f.window()
	byModel.ModelID = &model
	res, err = f.svc.ListRounds(f.ctx, byModel)
	require.NoError(t, err)
	require.Equal(t, 1, res.Summary.RoundCount)
	require.Equal(t, "round-2", res.Rounds[0].TraceID)

	byUser := f.window()
	byUser.UserID = &objects.GUID{Type: ent.TypeUser, ID: 7}
	res, err = f.svc.ListRounds(f.ctx, byUser)
	require.NoError(t, err)
	require.Equal(t, 1, res.Summary.RoundCount)
	require.Equal(t, "round-1", res.Rounds[0].TraceID)

	require.Equal(t, []*RoundModelOption{{"gpt-x", 3}}, res.ModelOptions)
	limited := f.window()
	one := 1
	limited.Limit = &one
	res, err = f.svc.ListRounds(f.ctx, limited)
	require.NoError(t, err)
	require.Len(t, res.Rounds, 1)
	require.Equal(t, 2, res.Summary.RoundCount, "the summary covers every round, not only the returned ones")

	bad := f.window()
	bad.EndTime = bad.StartTime
	_, err = f.svc.ListRounds(f.ctx, bad)
	require.Error(t, err)

	_, err = f.svc.ListRounds(ent.NewContext(authz.WithTestBypass(context.Background()), f.client), f.window())
	require.Error(t, err, "a project is required")
}

func TestRoundInsight_DetailTimelineAttemptsAndTools(t *testing.T) {
	f := newRoundFixture(t)

	tr := f.trace(f.projA, "round-tools", trace.KindUser)
	f.call(f.projA, tr, callSpec{at: 0, latency: 2000, status: request.StatusCompleted, body: toolFirstBody, usage: tokens(100, 10), execs: ok(2000)})
	f.call(f.projA, tr, callSpec{at: 10 * time.Second, latency: 1000, status: request.StatusCompleted, body: toolLastBody, usage: tokens(200, 20), execs: []execSpec{
		{status: requestexecution.StatusFailed, code: 502, msg: "gipchat: Upstream service temporarily unavailable", ms: 300},
		{status: requestexecution.StatusCompleted, ms: 700},
	}})
	f.call(f.projA, tr, callSpec{at: 20 * time.Second, latency: 1500, status: request.StatusCompleted, body: toolLastBody, usage: tokens(300, 30), execs: ok(1500)})

	detail, err := f.svc.RoundDetail(f.ctx, traceGUID(tr.ID))
	require.NoError(t, err)
	require.NotNil(t, detail)

	require.Len(t, detail.Calls, 3)
	require.Equal(t, 8000, *detail.Calls[1].GapBeforeMs)
	require.Len(t, detail.Calls[1].Attempts, 2)
	require.Equal(t, "failed", detail.Calls[1].Attempts[0].Status)
	require.Equal(t, RoundClassUnavailable, detail.Calls[1].Attempts[0].Failure.Class)
	require.Equal(t, 502, *detail.Calls[1].Attempts[0].StatusCode)
	require.Nil(t, detail.Calls[1].Failure)

	require.True(t, detail.ToolsAvailable)
	require.True(t, detail.ToolAttribution, "two tool turns line up with the first two of three completed calls")
	require.Len(t, detail.Calls[0].Tools, 1)
	require.Equal(t, "bash", detail.Calls[0].Tools[0].Name)
	require.Equal(t, RoundOutcomeFailure, detail.Calls[0].Tools[0].Outcome)
	require.Equal(t, RoundConfidenceCertain, detail.Calls[0].Tools[0].Confidence)
	require.Equal(t, 1, *detail.Calls[0].Tools[0].ExitCode)
	require.Equal(t, 2500, *detail.Calls[0].Tools[0].WallTimeMs)
	require.Len(t, detail.Calls[1].Tools, 1)
	require.Equal(t, "read_file", detail.Calls[1].Tools[0].Name)
	require.Equal(t, RoundOutcomeUnknown, detail.Calls[1].Tools[0].Outcome)
	require.Empty(t, detail.Calls[2].Tools)

	stats := map[string]*RoundToolStat{}
	for _, s := range detail.ToolStats {
		stats[s.Name] = s
	}

	require.Equal(t, 1, stats["bash"].CertainFailures)
	require.Equal(t, 2500, *stats["bash"].WallTimeMs)
	require.Nil(t, stats["read_file"].WallTimeMs)

	toolFailures := 0

	for _, fc := range detail.Round.Failures {
		if fc.Layer == RoundLayerTool {
			toolFailures += fc.Count
		}
	}

	require.Equal(t, 1, toolFailures)

	query, err := f.svc.FirstUserQuery(f.ctx, traceGUID(tr.ID))
	require.NoError(t, err)
	require.NotNil(t, query)
	require.Equal(t, "do it", *query)

	missing, err := f.svc.RoundDetail(f.ctx, traceGUID(tr.ID+9999))
	require.NoError(t, err)
	require.Nil(t, missing)
}

func TestRoundInsight_DetailWithoutStoredBodiesStillShowsTiming(t *testing.T) {
	f := newRoundFixture(t)

	tr := f.trace(f.projA, "no-bodies", trace.KindUser)
	f.call(f.projA, tr, callSpec{at: 0, latency: 1000, status: request.StatusCompleted, body: `{}`, usage: tokens(10, 1), execs: ok(1000)})
	f.call(f.projA, tr, callSpec{at: 4 * time.Second, latency: 1000, status: request.StatusCompleted, body: `{}`, usage: tokens(20, 2), execs: ok(1000)})

	detail, err := f.svc.RoundDetail(f.ctx, traceGUID(tr.ID))
	require.NoError(t, err)
	require.NotNil(t, detail)
	require.False(t, detail.ToolsAvailable, "cleaned request bodies mean tools are unknown, not empty")
	require.Equal(t, 3000, detail.Round.GapMs)
	require.Empty(t, detail.ToolStats)
}

func TestRoundInsight_LongRunningTraceIsSplitAtIdleGaps(t *testing.T) {
	f := newRoundFixture(t)

	// One trace that stays open for hours: three bursts of work separated by long idle periods.
	tr := f.trace(f.projA, "session-long", trace.KindUser)
	first := f.call(f.projA, tr, callSpec{at: 0, latency: 2000, status: request.StatusCompleted, usage: tokens(10, 1), execs: ok(2000)})
	f.call(f.projA, tr, callSpec{at: 10 * time.Second, latency: 2000, status: request.StatusCompleted, usage: tokens(20, 2), execs: ok(2000)})
	secondStart := f.call(f.projA, tr, callSpec{at: 3 * time.Hour, latency: 1000, status: request.StatusCompleted, usage: tokens(30, 3), execs: ok(1000)})
	f.call(f.projA, tr, callSpec{at: 3*time.Hour + 5*time.Second, latency: 1000, status: request.StatusCompleted, usage: tokens(40, 4), execs: ok(1000)})
	thirdStart := f.call(f.projA, tr, callSpec{at: 20 * time.Hour, latency: 500, status: request.StatusCompleted, usage: tokens(50, 5), execs: ok(500)})

	in := f.window()
	in.EndTime = f.t0.Add(30 * time.Hour)

	res, err := f.svc.ListRounds(f.ctx, in)
	require.NoError(t, err)
	require.Equal(t, 3, res.Summary.RoundCount, "idle time of 30 minutes or more splits a trace into rounds")
	require.Equal(t, 5, res.Summary.CallCount)
	require.Less(t, res.Summary.GapMs, 60000, "hours of idle time must not be counted as gap")
	require.Zero(t, res.Summary.LongGapMs)

	byFirstCall := map[int]*RoundInsight{}

	for _, r := range res.Rounds {
		require.Less(t, r.DurationMs, 20000)

		if r.ID.Type == ent.TypeTrace {
			byFirstCall[first.ID] = r
		} else {
			require.Equal(t, ent.TypeRequest, r.ID.Type)
			byFirstCall[r.ID.ID] = r
		}
	}

	require.Len(t, byFirstCall, 3)
	require.Equal(t, 2, byFirstCall[first.ID].CallCount)
	require.Equal(t, traceGUID(tr.ID), byFirstCall[first.ID].ID, "the first round keeps the trace id")
	require.Equal(t, 2, byFirstCall[secondStart.ID].CallCount)
	require.Equal(t, 1, byFirstCall[thirdStart.ID].CallCount)

	// A later round opens by the id of its first request and only contains its own calls.
	detail, err := f.svc.RoundDetail(f.ctx, objects.GUID{Type: ent.TypeRequest, ID: secondStart.ID})
	require.NoError(t, err)
	require.NotNil(t, detail)
	require.Len(t, detail.Calls, 2)
	require.Equal(t, secondStart.ID, detail.Calls[0].RequestID.ID)

	// A request that does not start a round is not a round id.
	notStart, err := f.svc.RoundDetail(f.ctx, objects.GUID{Type: ent.TypeRequest, ID: secondStart.ID + 1})
	require.NoError(t, err)
	require.Nil(t, notStart)

	whole, err := f.svc.RoundDetail(f.ctx, traceGUID(tr.ID))
	require.NoError(t, err)
	require.Len(t, whole.Calls, 2, "the trace id opens the first round only")
}

func TestRoundInsight_FirstUserQueryIsTheNewestHumanMessageOfTheRound(t *testing.T) {
	f := newRoundFixture(t)

	// The second round of a conversation: every request carries the whole history and the new message is the last one.
	body := `{"model":"m","messages":[
	  {"role":"user","content":"first question"},
	  {"role":"assistant","content":"first answer"},
	  {"role":"user","content":"second question"}]}`

	tr := f.trace(f.projA, "second-round", trace.KindUser)
	f.call(f.projA, tr, callSpec{at: 0, latency: 1000, status: request.StatusCompleted, body: body, usage: tokens(10, 1), execs: ok(1000)})

	query, err := f.svc.FirstUserQuery(f.ctx, traceGUID(tr.ID))
	require.NoError(t, err)
	require.NotNil(t, query)
	require.Equal(t, "second question", *query, "not the first message of the whole conversation")

	// A later round of a long trace is opened by its first request.
	later := f.call(f.projA, tr, callSpec{at: 3 * time.Hour, latency: 1000, status: request.StatusCompleted, usage: tokens(10, 1), execs: ok(1000),
		body: `{"model":"m","messages":[{"role":"user","content":"after a long break"}]}`})

	query, err = f.svc.FirstUserQuery(f.ctx, objects.GUID{Type: ent.TypeRequest, ID: later.ID})
	require.NoError(t, err)
	require.NotNil(t, query)
	require.Equal(t, "after a long break", *query)

	// No stored body means no query, not an error.
	empty := f.trace(f.projA, "no-body", trace.KindUser)
	f.call(f.projA, empty, callSpec{at: 0, latency: 1000, status: request.StatusCompleted, body: `{}`, execs: ok(1000)})

	query, err = f.svc.FirstUserQuery(f.ctx, traceGUID(empty.ID))
	require.NoError(t, err)
	require.Nil(t, query)
}

func TestRoundInsight_FirstUserQueryHarnessResponses(t *testing.T) {
	f := newRoundFixture(t)
	tr := f.trace(f.projA, "harness", trace.KindUser)
	body := `{"model":"m","input":[{"role":"developer","content":"title"},{"role":"user","content":[{"type":"input_text","text":"Generate the session title from this JSON array of human messages:\n[{\"seq\":8,\"text\":\"检查网络\"}]"}]}]}`
	f.call(f.projA, tr, callSpec{status: request.StatusCompleted, format: "openai/responses", body: body, execs: ok(100)})
	f.call(f.projA, tr, callSpec{at: time.Second, status: request.StatusCompleted, execs: ok(100)})

	got, err := f.svc.FirstUserQuery(f.ctx, traceGUID(tr.ID))
	require.NoError(t, err)
	require.Equal(t, strp("检查网络"), got)
}

func TestRoundInsight_FirstUserQueryUnwrapsClientContext(t *testing.T) {
	f := newRoundFixture(t)

	// Shape taken from a real WorkBuddy request: content is an array of text parts, the person's words sit inside
	// <user_query> after a system reminder, and earlier messages are only injected context.
	body := `{"model":"m","messages":[
	  {"role":"system","content":"sys"},
	  {"role":"user","content":[{"type":"text","text":"<system-reminder data-role=\"compact-summary\">This session continues a previous conversation</system-reminder>"}]},
	  {"role":"user","content":[{"type":"text","text":"<system-reminder data-role=\"user-context\"><user_info>OS Version: win32</user_info></system-reminder>"}]},
	  {"role":"assistant","content":"ok"},
	  {"role":"user","content":[{"type":"text","text":"<system-reminder data-role=\"additional-data\"><current_time>Thursday</current_time></system-reminder>\n<user_query>我的管理员账号密码是多少</user_query>"}]}]}`

	tr := f.trace(f.projA, "workbuddy", trace.KindUser)
	f.call(f.projA, tr, callSpec{at: 0, latency: 1000, status: request.StatusCompleted, body: body, usage: tokens(10, 1), execs: ok(1000)})

	query, err := f.svc.FirstUserQuery(f.ctx, traceGUID(tr.ID))
	require.NoError(t, err)
	require.NotNil(t, query)
	require.Equal(t, "我的管理员账号密码是多少", *query)
}

const ccTitleRequestBody = `{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"<tools-used-before-summary>x</tools-used-before-summary>\n<session>\nhi\n</session>"}]}],
 "output_config":{"format":{"type":"json_schema","schema":{"type":"object","required":["title"],"properties":{"title":{"type":"string"}}}}}}`

func TestRoundInsight_SessionFirstQuerySkipsTitleRequest(t *testing.T) {
	f := newRoundFixture(t)
	for _, onlyTitle := range []bool{false, true} {
		id := "claude-title-" + map[bool]string{false: "a", true: "b"}[onlyTitle]
		th := f.client.Thread.Create().SetProjectID(f.projA).SetThreadID(id).SaveX(f.ctx)
		add := func(name, body string, at time.Duration) {
			tr := f.client.Trace.Create().SetProjectID(f.projA).SetTraceID("cc-" + id + name).SetKind(trace.KindUser).SetThreadID(th.ID).SaveX(f.ctx)
			f.call(f.projA, tr, callSpec{at: at, latency: 100, status: request.StatusCompleted, body: body, agent: "claude-cli/2.1", execs: ok(100)})
		}
		add("title", ccTitleRequestBody, 0)
		if !onlyTitle {
			add("question", `{"model":"m","messages":[{"role":"user","content":"修复登录超时"}]}`, time.Second)
		}
	}

	res, err := f.svc.ListRounds(f.ctx, f.window())
	require.NoError(t, err)
	require.Len(t, res.Sessions, 2)

	for _, sess := range res.Sessions {
		got, err := f.svc.SessionFirstUserQuery(f.ctx, sess)
		require.NoError(t, err)

		if sess.Summary.RoundCount == 1 {
			require.Nil(t, got)
		} else {
			// Counting is out of scope: the title round is still counted.
			require.Equal(t, 2, sess.Summary.RoundCount)
			require.Equal(t, strp("修复登录超时"), got)
		}
	}
}

const ccSecurityCheckBody = `{"model":"m","system":[{"type":"text","text":"You are a security monitor for autonomous AI coding agents."}],"messages":[{"role":"user","content":"The following is the user's CLAUDE.md configuration."},{"role":"user","content":"<tools-used-before-summary>x</tools-used-before-summary>\n<transcript>\n"}]}`

func TestRoundInsight_SessionFirstQuerySkipsClientNotes(t *testing.T) {
	const note = `{"role":"user","content":[{"type":"text","text":"Time sampled while preparing turn 1, step 1: 2026-12-08T17:27:54+08:00[Asia/Shanghai]\nElapsed since the preceding model-visible message: unavailable."}]}`

	f := newRoundFixture(t)
	th := f.client.Thread.Create().SetProjectID(f.projA).SetThreadID("client-notes").SaveX(f.ctx)
	for i, body := range []string{ccSecurityCheckBody, `{"model":"m","messages":[{"role":"user","content":"下载并安装插件"},` + note + `]}`} {
		tr := f.client.Trace.Create().SetProjectID(f.projA).SetTraceID("cc-note-" + strconv.Itoa(i)).SetKind(trace.KindUser).SetThreadID(th.ID).SaveX(f.ctx)
		f.call(f.projA, tr, callSpec{at: time.Duration(i) * time.Second, latency: 100, status: request.StatusCompleted, body: body, agent: "claude-cli/2.1", execs: ok(100)})
	}

	res, err := f.svc.ListRounds(f.ctx, f.window())
	require.NoError(t, err)
	require.Len(t, res.Sessions, 1)

	got, err := f.svc.SessionFirstUserQuery(f.ctx, res.Sessions[0])
	require.NoError(t, err)
	require.Equal(t, strp("下载并安装插件"), got)
}
