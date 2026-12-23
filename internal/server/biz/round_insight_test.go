// 职责: 验证轮次诊断的纯逻辑：失败归类、工具结果判断、轮次聚合口径、工具分组与分位数。
// 关联文件:
//   internal/server/biz/round_insight.go
//   internal/server/biz/round_insight_classify.go
// 注意事项:
//   不依赖数据库；需要数据库的聚合路径见 round_insight_pg_test.go。
//   错误文本样例取自线上真实记录（已去掉请求号和密钥）。

package biz

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/requestexecution"
)

func intp(v int) *int { return &v }

func strp(v string) *string { return &v }

func TestClassifyExecutionFailure(t *testing.T) {
	cases := []struct {
		name   string
		status string
		code   *int
		msg    string
		layer  string
		class  string
	}{
		{"disabled gateway key", "failed", intp(401), "the API key ending in -000 is not an enabled magpie gateway key: it is disabled, removed or mistyped", RoundLayerUpstream, RoundClassAuth},
		{"context canceled", "canceled", nil, "failed to stream request: HTTP stream request failed: context canceled", RoundLayerUpstream, RoundClassCanceled},
		{"cancel with failed status but context canceled text", "failed", nil, "context canceled", RoundLayerUpstream, RoundClassCanceled},
		{"first event timeout", "failed", nil, "failed to stream request: stream first event timeout", RoundLayerUpstream, RoundClassTimeout},
		{"bad json", "failed", intp(400), "invalid input: unexpected end of JSON input", RoundLayerUpstream, RoundClassInvalidRequest},
		{"upstream 502", "failed", intp(502), "gipchat: Upstream service temporarily unavailable (HTTP 502, upstream_error)", RoundLayerUpstream, RoundClassUnavailable},
		{"no available accounts", "failed", intp(503), "No available accounts: no available accounts", RoundLayerUpstream, RoundClassUnavailable},
		{"max tokens too large", "failed", nil, "gipchat: max_tokens: 64000 > 32000, which is the maximum allowed number of output tokens for claude-opus-4-5", RoundLayerUpstream, RoundClassContextLength},
		{"rate limit", "failed", intp(429), "too many requests", RoundLayerUpstream, RoundClassRateLimit},
		{"stream without terminal", "failed", nil, "stream ended without terminal event or completed response", RoundLayerOutput, RoundClassIncomplete},
		{"content filter", "failed", nil, "response.incomplete: content_filter", RoundLayerOutput, RoundClassIncomplete},
		{"unknown", "failed", nil, "something odd", RoundLayerUpstream, RoundClassOther},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			layer, class := classifyExecutionFailure(tc.status, tc.code, tc.msg)
			require.Equal(t, tc.layer, layer)
			require.Equal(t, tc.class, class)
		})
	}
}

func TestSanitizeRoundMessage(t *testing.T) {
	got := sanitizeRoundMessage("call failed with key sk-c13cc974915b4096e32bcb34d9bdd7ad and Bearer abcdefghijklmnop\n  at   line")
	require.NotContains(t, got, "c13cc974915b")
	require.NotContains(t, got, "abcdefghijklmnop")
	require.Contains(t, got, "line")
	require.NotContains(t, got, "\n")

	long := sanitizeRoundMessage(string(make([]rune, 0)) + repeat("x", 500))
	require.LessOrEqual(t, len([]rune(long)), roundFailureMessageMax+1)
}

func repeat(s string, n int) string {
	out := ""
	for range n {
		out += s
	}

	return out
}

func TestAnalyzeToolResult(t *testing.T) {
	t.Run("no result stays unknown", func(t *testing.T) {
		got := analyzeToolResult("bash", nil, false, false)
		require.Equal(t, RoundOutcomeUnknown, got.Outcome)
		require.Equal(t, RoundConfidenceNone, got.Confidence)
	})

	t.Run("error flag is certain", func(t *testing.T) {
		got := analyzeToolResult("read_file", strp("whatever"), true, true)
		require.Equal(t, RoundOutcomeFailure, got.Outcome)
		require.Equal(t, RoundConfidenceCertain, got.Confidence)
		require.Equal(t, RoundClassErrorFlag, got.FailureClass)
	})

	t.Run("codex shell with exit code and wall time", func(t *testing.T) {
		got := analyzeToolResult("shell", strp("Exit code: 1\nWall time: 4.4571 seconds\nOutput:\nboom"), false, true)
		require.Equal(t, RoundOutcomeFailure, got.Outcome)
		require.Equal(t, RoundConfidenceCertain, got.Confidence)
		require.Equal(t, RoundClassExitCode, got.FailureClass)
		require.Equal(t, 1, *got.ExitCode)
		require.Equal(t, 4457, *got.WallTimeMs)
	})

	t.Run("exit code zero is a certain success", func(t *testing.T) {
		got := analyzeToolResult("bash", strp("Process exited with code 0\nok"), false, true)
		require.Equal(t, RoundOutcomeSuccess, got.Outcome)
		require.Equal(t, RoundConfidenceCertain, got.Confidence)
		require.Equal(t, 0, *got.ExitCode)
	})

	t.Run("wall time without exit code stays unknown but keeps the time", func(t *testing.T) {
		got := analyzeToolResult("js", strp("Wall time: 0.2575 seconds\nOutput:\nBrowser rejected"), false, true)
		require.Equal(t, RoundOutcomeUnknown, got.Outcome)
		require.Equal(t, 257, *got.WallTimeMs)
	})

	t.Run("background poll is running", func(t *testing.T) {
		got := analyzeToolResult("bash_poll", strp("status: running"), false, true)
		require.Equal(t, RoundOutcomeRunning, got.Outcome)
		started := analyzeToolResult("bash_start", strp("Started background job bg-3. Collect output with fetch_output"), false, true)
		require.Equal(t, RoundOutcomeRunning, started.Outcome)
	})

	t.Run("text rules apply to exec tools only and are inferred", func(t *testing.T) {
		text := strp("bash: foo: command not found")
		exec := analyzeToolResult("bash", text, false, true)
		require.Equal(t, RoundOutcomeFailure, exec.Outcome)
		require.Equal(t, RoundConfidenceInferred, exec.Confidence)
		require.Equal(t, RoundClassErrorText, exec.FailureClass)

		read := analyzeToolResult("read_file", text, false, true)
		require.Equal(t, RoundOutcomeUnknown, read.Outcome, "file contents mentioning errors must not count as failures")
	})

	t.Run("a result that starts with Error is inferred for any tool", func(t *testing.T) {
		got := analyzeToolResult("read_file", strp("Error: file not found: a.txt"), false, true)
		require.Equal(t, RoundOutcomeFailure, got.Outcome)
		require.Equal(t, RoundConfidenceInferred, got.Confidence)
	})

	t.Run("long file content with error words is not a failure", func(t *testing.T) {
		body := "package main\n// error: handled below\nfunc main() {}\n"
		got := analyzeToolResult("read_file", &body, false, true)
		require.Equal(t, RoundOutcomeUnknown, got.Outcome)
	})

	t.Run("plain successful output without evidence is unknown", func(t *testing.T) {
		got := analyzeToolResult("bash", strp("total 8\ndrwxr-xr-x 2 root root 4096 a"), false, true)
		require.Equal(t, RoundOutcomeUnknown, got.Outcome)
		require.Equal(t, RoundConfidenceNone, got.Confidence)
		require.Positive(t, got.ResultChars)
	})
}

func TestParseWallTimeMs(t *testing.T) {
	ms, ok := parseWallTimeMs("Wall time: 120 ms")
	require.True(t, ok)
	require.Equal(t, 120, ms)

	ms, ok = parseWallTimeMs("wall_time 2 seconds")
	require.True(t, ok)
	require.Equal(t, 2000, ms)

	_, ok = parseWallTimeMs("nothing here")
	require.False(t, ok)
}

func TestPercentileInt(t *testing.T) {
	require.Equal(t, 0, percentileInt(nil, 0.5))
	require.Equal(t, 7, percentileInt([]int{7}, 0.95))

	data := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	require.Equal(t, 5, percentileInt(data, 0.5))
	require.Equal(t, 10, percentileInt(data, 0.95))
}

func rc(id int, start time.Time, latencyMs *int64, status request.Status, execs ...*ent.RequestExecution) *riCall {
	r := &ent.Request{
		ID:               id,
		CreatedAt:        start,
		UpdatedAt:        start,
		ModelID:          "gpt-x",
		Status:           status,
		MetricsLatencyMs: latencyMs,
		TraceID:          1,
	}
	c := newRiCall(r)
	c.execs = execs

	return c
}

func exec(status requestexecution.Status, code *int, msg string, latencyMs int64) *ent.RequestExecution {
	return &ent.RequestExecution{Status: status, ResponseStatusCode: code, ErrorMessage: msg, MetricsLatencyMs: &latencyMs}
}

func ms(v int64) *int64 { return &v }

func TestBuildRound(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

	c1 := rc(1, t0, ms(2000), request.StatusCompleted, exec(requestexecution.StatusCompleted, nil, "", 2000))
	c1.usage = &ent.UsageLog{PromptTokens: 100, PromptCachedTokens: 40, CompletionTokens: 10}
	c1.req.Stream = true
	c1.req.MetricsFirstTokenLatencyMs = ms(300)

	// Succeeded after one failed upstream attempt; ends at t0+6s, 3s after c1 ended.
	c2 := rc(2, t0.Add(5*time.Second), ms(1000), request.StatusCompleted,
		exec(requestexecution.StatusFailed, intp(503), "No available accounts", 400),
		exec(requestexecution.StatusCompleted, nil, "", 600))

	// Starts 64s after c2 ended and failed without ever reaching an upstream.
	c3 := rc(3, t0.Add(70*time.Second), ms(500), request.StatusFailed)

	round, calls := buildRound(riTrace{id: 9, traceID: "t-1", threadID: 4}, []*riCall{c3, c1, c2}, 0)

	require.Equal(t, 3, round.CallCount)
	require.Equal(t, t0, round.StartedAt)
	require.Equal(t, 70500, round.DurationMs)
	require.Equal(t, 3500, round.ModelMs)
	require.Equal(t, 300, round.FirstTokenMs)
	require.Equal(t, 67000, round.GapMs)
	require.Equal(t, 64000, round.LongGapMs, "only gaps of at least 60s are long")
	require.Equal(t, 1, round.FailedCalls)
	require.Equal(t, 1, round.RetryCount)
	require.Equal(t, 400, round.FailedMs)
	require.Equal(t, 100, round.InputTokens)
	require.Equal(t, 40, round.CachedTokens)
	require.Equal(t, 10, round.OutputTokens)
	require.Equal(t, 1, round.UnknownUsageCalls, "c2 completed without usage; c3 failed and is not counted as unknown")
	require.Nil(t, round.TotalCost)
	require.Equal(t, []string{"gpt-x"}, round.Models)
	require.NotNil(t, round.ThreadID)

	require.True(t, roundIsAnomalous(round))
	require.Equal(t, 2, roundFailureTotal(round))

	classes := map[string]int{}
	for _, f := range round.Failures {
		classes[f.Layer+"/"+f.Class] += f.Count
	}

	require.Equal(t, map[string]int{"upstream/unavailable": 1, "upstream/other": 1}, classes)

	require.Len(t, calls, 3)
	require.Equal(t, []int{1, 2, 3}, []int{calls[0].Seq, calls[1].Seq, calls[2].Seq}, "calls are ordered by time, not input order")
	require.Nil(t, calls[0].GapBeforeMs)
	require.Equal(t, 3000, *calls[1].GapBeforeMs)
	require.Equal(t, 100, *calls[0].InputTokens)
	require.Nil(t, calls[1].InputTokens, "a call without usage keeps unknown tokens instead of zero")
	require.NotNil(t, calls[2].Failure)
	require.Equal(t, RoundClassOther, calls[2].Failure.Class)
	require.Len(t, calls[1].Attempts, 2)
	require.Equal(t, RoundClassUnavailable, calls[1].Attempts[0].Failure.Class)
	require.Nil(t, calls[1].Failure, "a call that finally succeeded has no call-level failure")
}

func TestBuildRoundIgnoresNegativeGapsAndCancels(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

	// Parallel calls overlap, which must not create a negative gap.
	a := rc(1, t0, ms(10000), request.StatusCompleted)
	b := rc(2, t0.Add(2*time.Second), ms(1000), request.StatusCanceled,
		exec(requestexecution.StatusCanceled, nil, "context canceled", 1000))

	round, _ := buildRound(riTrace{id: 1, traceID: "t"}, []*riCall{a, b}, 0)

	require.Equal(t, 0, round.GapMs)
	require.Equal(t, 10000, round.DurationMs)
	require.False(t, roundIsAnomalous(round), "a client cancel alone is not an anomaly")
}

func TestSummarizeAndSortRounds(t *testing.T) {
	mk := func(id, dur, in, out, fails int) *RoundInsight {
		r := &RoundInsight{DurationMs: dur, InputTokens: in, OutputTokens: out, CallCount: 2, ModelMs: dur / 2, GapMs: dur / 2, usageCalls: 2}
		if fails > 0 {
			r.Failures = []*RoundInsightFailureCount{{Layer: RoundLayerUpstream, Class: RoundClassUnavailable, Confidence: RoundConfidenceCertain, Count: fails}}
		}

		_ = id

		return r
	}

	rounds := []*RoundInsight{mk(1, 1000, 10, 1, 0), mk(2, 9000, 5, 5, 2), mk(3, 5000, 100, 20, 1)}
	// A failed round has no usage at all; it must not drag the token median down to zero.
	rounds = append(rounds, &RoundInsight{DurationMs: 300, CallCount: 1, FailedCalls: 1})

	sum := summarizeRounds(rounds)
	require.Equal(t, 4, sum.RoundCount)
	require.Equal(t, 7, sum.CallCount)
	require.Equal(t, 1000, sum.DurationP50Ms, "nearest-rank median of 300, 1000, 5000, 9000")
	require.Equal(t, 9000, sum.DurationP95Ms)
	require.Equal(t, 2, sum.AnomalyRoundCount)
	require.Len(t, sum.Failures, 1)
	require.Equal(t, 3, sum.Failures[0].Count)
	require.Equal(t, 11, sum.TokensPerRoundMedian)

	sortRounds(rounds, "tokens")
	require.Equal(t, 120, rounds[0].InputTokens+rounds[0].OutputTokens)

	sortRounds(rounds, "anomalies")
	require.Equal(t, 9000, rounds[0].DurationMs)

	sortRounds(rounds, "")
	require.Equal(t, 9000, rounds[0].DurationMs)
	require.Equal(t, 1000, rounds[2].DurationMs)
}

func use(id, name string) Span {
	return Span{Type: "tool_use", Value: &SpanValue{ToolUse: &SpanToolUse{ID: id, Name: name}}}
}

func res(id, text string, isErr bool) Span {
	return Span{Type: "tool_result", Value: &SpanValue{ToolResult: &SpanToolResult{ToolCallID: id, IsError: isErr, Text: &text}}}
}

func query(text string) Span {
	return Span{Type: "user_query", Value: &SpanValue{UserQuery: &SpanUserQuery{Text: text}}}
}

func TestRoundSpansAndToolGroups(t *testing.T) {
	history := []Span{{Type: "system_instruction", Value: &SpanValue{SystemInstruction: &SpanSystemInstruction{Instruction: "sys"}}}, query("earlier"), query("do it")}

	last := append(append([]Span{}, history...),
		use("a", "bash"), res("a", "Exit code: 2\nboom", false),
		use("b", "read_file"), res("b", "contents", false),
		// Parallel calls in one turn, one of them without a result yet.
		use("c", "grep"), use("d", "bash"), res("c", "hit", false),
	)

	added := roundSpans(history, last)
	require.Len(t, added, 7)

	groups := toolGroups(added)
	require.Len(t, groups, 3, "a tool call after a tool result starts the next assistant turn")
	require.Equal(t, "bash", groups[0][0].name)
	require.Equal(t, RoundOutcomeFailure, groups[0][0].result.Outcome)
	require.Equal(t, "read_file", groups[1][0].name)
	require.Len(t, groups[2], 2)
	require.Equal(t, RoundOutcomeUnknown, groups[2][1].result.Outcome, "d never got a result")

	stats := aggregateToolStats(groups)
	byName := map[string]*RoundToolStat{}

	for _, s := range stats {
		byName[s.Name] = s
	}

	require.Equal(t, 2, byName["bash"].Calls)
	require.Equal(t, 1, byName["bash"].CertainFailures)
	require.Equal(t, 1, byName["bash"].Unknown)

	round := &RoundInsight{}
	addToolFailures(round, groups)
	require.Len(t, round.Failures, 1)
	require.Equal(t, RoundLayerTool, round.Failures[0].Layer)
	require.Equal(t, RoundClassExitCode, round.Failures[0].Class)
}

func TestRoundSpansFallsBackAfterLastUserQueryWhenHistoryWasRewritten(t *testing.T) {
	first := []Span{query("old"), query("ask")}
	// The history was compacted, so the first request is no longer a prefix of the last one.
	last := []Span{{Type: "compaction", Value: &SpanValue{Compaction: &SpanCompaction{Summary: "s"}}}, query("ask"), use("a", "bash"), res("a", "ok", false)}

	added := roundSpans(first, last)
	require.Len(t, added, 2)
	require.Equal(t, "tool_use", added[0].Type)
}

func TestRoundHumanQuery(t *testing.T) {
	uq := func(text string) Span { return query(text) }

	// A WorkBuddy style first request: injected context messages first, then the person's message wrapped in context.
	spans := []Span{
		{Type: "system_instruction", Value: &SpanValue{SystemInstruction: &SpanSystemInstruction{Instruction: "sys"}}},
		uq("<system-reminder data-role=\"compact-summary\">This session continues a previous conversation</system-reminder>"),
		uq("<system-reminder data-role=\"user-context\"><user_info>OS Version: win32</user_info></system-reminder>"),
		uq("<system-reminder data-role=\"additional-data\"><current_time>Thursday</current_time></system-reminder>\n<user_query>我的管理员账号密码是多少</user_query>"),
	}

	got := roundHumanQuery(spans)
	require.NotNil(t, got)
	require.Equal(t, "我的管理员账号密码是多少", *got)

	// The newest message is only context: fall back to the previous message a person wrote.
	spans = append(spans, uq("<system-reminder data-role=\"additional-data\"><current_time>Friday</current_time></system-reminder>"))
	got = roundHumanQuery(spans)
	require.NotNil(t, got)
	require.Equal(t, "我的管理员账号密码是多少", *got)

	// Nothing a person wrote at all.
	require.Nil(t, roundHumanQuery([]Span{uq("<system-reminder>ctx</system-reminder>")}))
	require.Nil(t, roundHumanQuery(nil))

	// Long text is cut.
	long := roundHumanQuery([]Span{uq(repeat("字", 500))})
	require.NotNil(t, long)
	require.Equal(t, roundQueryMaxRunes+1, len([]rune(*long)))
}
// Real output of the Codex CLI (0.178) tool "exec": two text parts per call, a timing line and a JSON body.
const (
	codexTimingPart  = "Script completed\nWall time 0.5 seconds\nOutput:\n"
	codexFailedBody  = `{"chunk_id":"09c864","wall_time_seconds":0.0143125,"exit_code":1,"original_token_count":0,"output":""}`
	codexSuccessBody = `{"chunk_id":"d84875","wall_time_seconds":0.0186757,"exit_code":0,"original_token_count":8,"output":"round insights codex test file\r\n"}`
)

func TestAnalyzeCodexToolResult(t *testing.T) {
	failed := analyzeToolResult("exec", strp(codexTimingPart+"\n"+codexFailedBody), false, true)
	require.Equal(t, RoundOutcomeFailure, failed.Outcome)
	require.Equal(t, RoundConfidenceCertain, failed.Confidence)
	require.Equal(t, 1, *failed.ExitCode)
	require.Equal(t, 500, *failed.WallTimeMs, "the whole-call time is preferred over the command's own time")

	ok := analyzeToolResult("exec", strp(codexTimingPart+"\n"+codexSuccessBody), false, true)
	require.Equal(t, RoundOutcomeSuccess, ok.Outcome)
	require.Equal(t, 0, *ok.ExitCode)

	// When only the JSON part is present, the command's own time is used.
	only := analyzeToolResult("exec", strp(codexSuccessBody), false, true)
	require.Equal(t, RoundOutcomeSuccess, only.Outcome)
	require.Equal(t, 18, *only.WallTimeMs)

	// "wall_time_seconds" must not be mistaken for the "Wall time N" line.
	ms, found := parseWallTimeMs(`{"wall_time_seconds":2}`)
	require.True(t, found)
	require.Equal(t, 2000, ms)
}

func TestToolGroupsJoinsPartsOfOneResult(t *testing.T) {
	spans := []Span{
		query("run it"),
		use("c1", "exec"), res("c1", codexTimingPart, false), res("c1", codexFailedBody, false),
		use("c2", "exec"), res("c2", codexTimingPart, false), res("c2", codexSuccessBody, false),
	}

	groups := toolGroups(spans)
	require.Len(t, groups, 2)
	require.Equal(t, RoundOutcomeFailure, groups[0][0].result.Outcome)
	require.Equal(t, 500, *groups[0][0].result.WallTimeMs, "the timing part must not be dropped")
	require.Equal(t, RoundOutcomeSuccess, groups[1][0].result.Outcome)

	stats := aggregateToolStats(groups)
	require.Len(t, stats, 1)
	require.Equal(t, 2, stats[0].Calls)
	require.Equal(t, 1, stats[0].CertainFailures)
	require.Equal(t, 1000, *stats[0].WallTimeMs)
}

func TestRoundHumanQueryHarnessTitle(t *testing.T) {
	const prefix = "Generate the session title from this JSON array of human messages:\n"
	const titleWithoutTags = prefix + `[{"seq":8,"text":"检查网络"}]`
	require.Equal(t, strp("检查网络"), roundHumanQuery([]Span{query(titleWithoutTags)}))
	title := prefix + `[{"seq":12,"text":"后续问题"},{"seq":8,"text":"<user_query>检查\n网络</user_query><system-reminder>context</system-reminder>"}]`
	require.Equal(t, strp("检查\n网络"), roundHumanQuery([]Span{query(title)}))
	require.Equal(t, strp("正式请求"), roundHumanQuery([]Span{query(title), query("正式请求")}))
	require.Equal(t, strp(prefix+"not JSON"), roundHumanQuery([]Span{query(prefix + "not JSON")}))
	require.Equal(t, strp("解释 "+titleWithoutTags), roundHumanQuery([]Span{query("解释 " + titleWithoutTags)}))
}

func TestRoundHumanQuerySkipsCodexEnvironmentContext(t *testing.T) {
	// Codex sends its environment as a user message before the person's message.
	spans := []Span{
		query("<environment_context>\n  <cwd>C:\\work</cwd>\n  <shell>powershell</shell>\n</environment_context>"),
		query("请依次执行：1) 用 shell 运行 echo codex-round-ok"),
	}

	got := roundHumanQuery(spans)
	require.NotNil(t, got)
	require.Equal(t, "请依次执行：1) 用 shell 运行 echo codex-round-ok", *got)
}
func TestAnalyzeCodexScriptFailed(t *testing.T) {
	// Real result of a command Codex's sandbox refused: a failed marker, a timing line and an error body, no exit code.
	text := "Script failed\nWall time 0.1 seconds\nOutput:\n\nScript error:\nexec_command failed: CreateProcess { message: \"Rejected(\\\"approval request failed\\\")\" }"
	got := analyzeToolResult("exec", &text, false, true)

	require.Equal(t, RoundOutcomeFailure, got.Outcome)
	require.Equal(t, RoundConfidenceCertain, got.Confidence, "the client states the failure itself")
	require.Equal(t, RoundClassErrorFlag, got.FailureClass)
	require.Nil(t, got.ExitCode)
	require.Equal(t, 100, *got.WallTimeMs)

	// A completed script is not a failure unless its exit code says so.
	done := "Script completed\nWall time 0.1 seconds\nOutput:\nhello"
	require.Equal(t, RoundOutcomeUnknown, analyzeToolResult("exec", &done, false, true).Outcome)
}
func TestAnalyzeCodexCompletedScriptWithInnerFailure(t *testing.T) {
	// The model wrapped the commands in try/catch: the script completed, but the JSON body carries the command error.
	text := "Script completed\nWall time 0.0 seconds\nOutput:\n\n{\"cmd\":\"cmd /c exit 7\",\"error\":\"exec_command failed: CreateProcess { message: \\\"Rejected\\\" }\"}"
	got := analyzeToolResult("exec", &text, false, true)

	require.Equal(t, RoundOutcomeFailure, got.Outcome)
	require.Equal(t, RoundConfidenceInferred, got.Confidence, "the script itself said it completed, so this is a judgement, not a certainty")
	require.Equal(t, RoundClassErrorText, got.FailureClass)
}
