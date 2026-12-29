// 职责: 验证逐步时间线的事件映射与压缩，以及重试循环、反复失败、改文件、长探索、慢请求等确定性模式。
// 关联文件:
//   internal/server/biz/ri_facts_timeline.go
//   internal/server/biz/ri_facts_patterns.go
//   internal/server/biz/ri_facts_test.go
// 注意事项: 合成数据让估算 token 等于输入；私有字符串不得出现在时间线或 findings 的序列化结果中。

package biz

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/objects"
)

const riFactsFailText = "boom exit code: 2 "

// run appends one tool call and its result; text decides whether the result reads as a failure.
func (s *riFactsScenario) run(name, action, file, args string, call, result int, text string) {
	s.calls++
	id := fmt.Sprintf("%s-%d", riFactsSecretCall, s.calls)
	origin := riToolOrigin{name: name}
	s.history = append(s.history,
		riBlock{Kind: "tool_call", Name: name, Action: action, File: file, Arguments: args, CallID: id, tool: origin, TextEstimate: call},
		riBlock{Kind: "tool_result", Name: name, Action: action, File: file, Arguments: args, CallID: id, tool: origin, Text: text + id + riFactsSecretText, TextEstimate: result},
	)
}

func (s *riFactsScenario) timeline(t *testing.T) (*riTLDoc, string) {
	t.Helper()
	out := s.e.result()
	out.Total, out.Processed = s.e.seq, s.e.seq
	raw := s.e.timeline(out)
	require.NotNil(t, raw)
	var doc riTLDoc
	require.NoError(t, json.Unmarshal(raw, &doc))
	return &doc, string(raw)
}

// riFactsPatternRun feeds a session of the given length: step one only carries the prompt,
// every later step first calls act, which adds the blocks that newly enter the context.
func riFactsPatternRun(t *testing.T, inspect bool, steps int, round func(step int) objects.GUID, act func(s *riFactsScenario, step int)) (*riFactsDoc, *riFactsScenario) {
	t.Helper()
	s := &riFactsScenario{e: newRIAttributionEngine(), inspect: inspect}
	s.block("system", "sys", 1000)
	s.block("user", "ask", 300)
	start := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	prev := 0
	for i := 1; i <= steps; i++ {
		r := traceGUID(1)
		if round != nil {
			r = round(i)
		}
		if i > 1 {
			act(s, i)
		}
		prev = s.step(r, i, "m", start.Add(time.Duration(i)*time.Second), prev)
	}
	doc, _ := s.facts(t)
	return doc, s
}

func riFactsFinding(doc *riFactsDoc, kind string) *riFactFinding {
	for i := range doc.Findings {
		if doc.Findings[i].Kind == kind {
			return &doc.Findings[i]
		}
	}
	return nil
}

func TestRIFactsTimelineEvents(t *testing.T) {
	for _, inspect := range []bool{false, true} {
		s := &riFactsScenario{e: newRIAttributionEngine(), inspect: inspect, out: 77, latency: 1500 * time.Millisecond}
		round := traceGUID(4)
		t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		s.block("system", "sys", 1000)
		s.block("user", "ask", 150)
		s.block("user", "more", 50)
		require.Equal(t, 1200, s.step(round, 1, riFactsSecretMode, t0, 0))

		path := `{"path":"` + riFactsSecretPath + `a.go","cmd":"` + riFactsSecretArgs + `"}`
		s.history = append(s.history, riBlock{Kind: "assistant", Text: "think" + riFactsSecretText, TextEstimate: 50})
		s.run("read", "read", "a.go", path, 100, 400, "ok ")
		s.run("bash", "exec", "", path, 80, 300, "boom exit code: 7 ")
		s.block("inject", "note", 60)
		require.Equal(t, 2190, s.step(round, 2, riFactsSecretMode, t0.Add(time.Minute), 1200))

		doc, raw := s.timeline(t)
		require.Equal(t, 1, doc.V)
		require.Equal(t, "round", doc.Scope)
		require.Equal(t, 2, doc.Steps)
		require.False(t, doc.Compressed)
		require.Len(t, doc.Rows, 2)

		first := doc.Rows[0]
		require.Equal(t, riTLRow{Seq: 1, R: "gid://axonhub/Trace/4", S: 1, In: 1200, Miss: 1200, Out: 77, Ms: 1500,
			Ev: []riTLEvent{{T: "user", Tok: 200, N: 2}}}, first) // adjacent user blocks merge, system is not an event

		tgt := "file-1"
		if inspect {
			tgt = "a.go"
		}
		second := doc.Rows[1]
		require.Equal(t, 2, second.Seq)
		require.Equal(t, 2, second.S)
		require.Equal(t, 2190, second.In)
		require.Equal(t, 990, second.Miss)
		require.Equal(t, []riTLEvent{
			{T: "asst", Tok: 50},
			{T: "call", Tool: "read", Act: "read", Tgt: tgt, Tok: 100},
			{T: "res", Tool: "read", Tok: 400},
			{T: "call", Tool: "bash", Act: "exec", Tok: 80},
			{T: "res", Tool: "bash", Tok: 300, Bad: true, Exit: 7},
			{T: "inj", Tok: 60},
		}, second.Ev)

		if inspect {
			require.Contains(t, raw, `"tgt":"a.go"`)
		} else {
			require.NotContains(t, raw, "a.go")
			require.Contains(t, raw, `"tgt":"file-1"`)
		}
		for _, secret := range []string{riFactsSecretText, riFactsSecretArgs, riFactsSecretCall, riFactsSecretPath, riFactsSecretMode, "exit code", "boom", "cmd", "think"} {
			require.NotContains(t, raw, secret)
		}
	}
}

func TestRIFactsTimelineMoreEvents(t *testing.T) {
	s := &riFactsScenario{e: newRIAttributionEngine()}
	s.block("system", "sys", 1000)
	for i := 0; i < 12; i++ { // alternating kinds never merge
		if i%2 == 0 {
			s.block("user", fmt.Sprintf("u%d", i), 10)
		} else {
			s.history = append(s.history, riBlock{Kind: "assistant", Text: fmt.Sprintf("a%d", i), TextEstimate: 10})
		}
	}
	s.step(traceGUID(1), 1, "m", time.Time{}, 0)
	doc, _ := s.timeline(t)
	ev := doc.Rows[0].Ev
	require.Len(t, ev, riTLMaxEvents)
	last := ev[len(ev)-1]
	require.Equal(t, riTLEvent{T: "more", Tok: 50, N: 5}, last) // events 8..12 of the twelve
	total := 0
	for _, e := range ev {
		total += e.Tok
	}
	require.Equal(t, 120, total) // nothing is lost, only grouped
}

func TestRIFactsRetryLoop(t *testing.T) {
	failing := func(at ...int) func(*riFactsScenario, int) {
		return func(s *riFactsScenario, i int) {
			text := "ok "
			for _, n := range at {
				if n == i {
					text = riFactsFailText
				}
			}
			s.run("bash", "exec", "", fmt.Sprintf(`{"n":%d}`, i), 50, 300, text)
		}
	}
	for _, tc := range []struct {
		name     string
		steps    int
		at       []int
		from, to int
	}{
		{"three in a row", 8, []int{2, 3, 4}, 2, 4},
		{"widest span of six steps", 10, []int{2, 5, 7}, 2, 7},
		{"one step too wide", 10, []int{2, 5, 8}, 0, 0},
		{"two failures only", 8, []int{2, 3}, 0, 0},
	} {
		doc, _ := riFactsPatternRun(t, true, tc.steps, nil, failing(tc.at...))
		f := riFactsFinding(doc, "retry_loop")
		if tc.from == 0 {
			require.Nil(t, f, tc.name)
			continue
		}
		require.NotNil(t, f, tc.name)
		require.Equal(t, tc.from, f.Step)
		require.Equal(t, tc.from, f.FromStep)
		require.Equal(t, tc.to, f.ToStep)
		require.Equal(t, "bash", f.Label)
		require.Equal(t, 3, f.Count)
		require.Equal(t, "gid://axonhub/Trace/1", f.RoundID)
		require.Zero(t, f.ObservedTokens, "the window is a locator, not a quantity of wasted tokens")
	}

	// The same tool failing on different files is not one loop; on one file it is.
	file := func(same bool) func(*riFactsScenario, int) {
		return func(s *riFactsScenario, i int) {
			name := "a.go"
			if !same {
				name = fmt.Sprintf("f%d.go", i)
			}
			s.run("read", "read", name, fmt.Sprintf(`{"n":%d}`, i), 50, 300, "Error: file not found ")
		}
	}
	doc, _ := riFactsPatternRun(t, true, 6, nil, file(false))
	require.Nil(t, riFactsFinding(doc, "retry_loop"))
	doc, _ = riFactsPatternRun(t, true, 6, nil, file(true))
	require.NotNil(t, riFactsFinding(doc, "retry_loop"))

	// A round boundary ends the loop: the pattern never spans two rounds.
	split := func(i int) objects.GUID { return traceGUID(1 + i/3) }
	doc, _ = riFactsPatternRun(t, true, 6, split, failing(2, 3, 4))
	require.Nil(t, riFactsFinding(doc, "retry_loop"))
}

func TestRIFactsFailedRun(t *testing.T) {
	failing := func(at ...int) func(*riFactsScenario, int) {
		return func(s *riFactsScenario, i int) {
			text := "ok "
			for _, n := range at {
				if n == i {
					text = riFactsFailText
				}
			}
			s.run("bash", "exec", "", fmt.Sprintf(`{"n":%d}`, i), 50, 300, text)
		}
	}
	doc, _ := riFactsPatternRun(t, true, 15, nil, failing(2, 5, 8, 11, 14))
	f := riFactsFinding(doc, "failed_run")
	require.NotNil(t, f)
	require.Equal(t, riFactFinding{ID: f.ID, Kind: "failed_run", RoundID: "gid://axonhub/Trace/1", Step: 2, FromStep: 2, ToStep: 14, Label: "bash", Count: 5}, *f)
	require.Nil(t, riFactsFinding(doc, "retry_loop"), "failures this far apart are not a retry loop")

	doc, _ = riFactsPatternRun(t, true, 15, nil, failing(2, 5, 8, 11))
	require.Nil(t, riFactsFinding(doc, "failed_run"))
}

// A sparse span reproduces the misleading 62–204 diagnostic. Neither an
// unrelated huge input nor quoted shell output between errors is a failure.
func TestRIFactsSparseReadEvidence(t *testing.T) {
	for _, extra := range []int{0, 750000} {
		doc, _ := riFactsPatternRun(t, true, 205, nil, func(s *riFactsScenario, i int) {
			switch i {
			case 62, 85, 108, 131, 154, 177, 204:
				s.run("read", "read", "a.go", "{}", 50, 300, "Error: file not found ")
			case 100:
				s.block("user", "unrelated input", 100+extra)
			default:
				s.run("read", "read", "a.go", "{}", 50, 300, "source example: [exit code: 1] ")
			}
		})
		fd := riFactsFinding(doc, "failed_run")
		require.NotNil(t, fd)
		require.Equal(t, 62, fd.Step)
		require.Equal(t, 204, fd.ToStep)
		require.Equal(t, 7, fd.Count)
		require.Nil(t, riFactsFinding(doc, "retry_loop"))
		wire, err := json.Marshal(fd)
		require.NoError(t, err)
		for _, key := range []string{"share", "impactTokens", "observedTokens", "peakTokens"} {
			require.NotContains(t, string(wire), key)
		}
	}
	body := []byte(`{"messages":[{"role":"assistant","content":[{"type":"tool_use","name":"read","id":"c","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"c","is_error":true,"content":""}]}]}`)
	blocks := parseRIContext(body)
	require.Len(t, blocks, 2)
	bad, _ := riTimelineFailure(&blocks[1], "read")
	require.True(t, bad)
}

func TestRIFactsEditChurn(t *testing.T) {
	writes := func(until int) func(*riFactsScenario, int) {
		return func(s *riFactsScenario, i int) {
			if i <= until {
				s.run("edit", "write", "main.go", fmt.Sprintf(`{"n":%d}`, i), 60, 200, "ok ")
			} else {
				s.run("bash", "exec", "", fmt.Sprintf(`{"n":%d}`, i), 60, 200, "ok ")
			}
		}
	}
	doc, _ := riFactsPatternRun(t, true, 9, nil, writes(6)) // steps 2..6: five writes
	f := riFactsFinding(doc, "edit_churn")
	require.NotNil(t, f)
	require.Equal(t, "main.go", f.Label)
	require.Equal(t, 2, f.FromStep)
	require.Equal(t, 6, f.ToStep)
	require.Equal(t, 5, f.Count)

	doc, _ = riFactsPatternRun(t, false, 9, nil, writes(6))
	require.Equal(t, "file-1", riFactsFinding(doc, "edit_churn").Label)

	doc, _ = riFactsPatternRun(t, true, 9, nil, writes(5)) // only four writes
	require.Nil(t, riFactsFinding(doc, "edit_churn"))

	// Three writes in each of two rounds are not five writes of one round.
	split := func(i int) objects.GUID { return traceGUID(1 + i/5) }
	doc, _ = riFactsPatternRun(t, true, 9, split, writes(7))
	require.Nil(t, riFactsFinding(doc, "edit_churn"))
}

func TestRIFactsExplorationRun(t *testing.T) {
	explore := func(breakAt int, act string) func(*riFactsScenario, int) {
		return func(s *riFactsScenario, i int) {
			if i == breakAt {
				s.run("bash", act, "", fmt.Sprintf(`{"n":%d}`, i), 60, 200, "ok ")
				return
			}
			s.run("grep", "search", "", fmt.Sprintf(`{"n":%d}`, i), 60, 200, "ok ")
		}
	}
	doc, _ := riFactsPatternRun(t, true, 14, nil, explore(0, "exec")) // steps 2..14: thirteen
	f := riFactsFinding(doc, "exploration_run")
	require.NotNil(t, f)
	require.Equal(t, 2, f.FromStep)
	require.Equal(t, 14, f.ToStep)
	require.Equal(t, 13, f.Count)
	require.Equal(t, "exploration", f.Label)

	doc, _ = riFactsPatternRun(t, true, 13, nil, explore(0, "exec")) // exactly twelve
	require.NotNil(t, riFactsFinding(doc, "exploration_run"))
	doc, _ = riFactsPatternRun(t, true, 12, nil, explore(0, "exec")) // eleven
	require.Nil(t, riFactsFinding(doc, "exploration_run"))

	// Anything that runs or writes ends the run, leaving two short ones.
	doc, _ = riFactsPatternRun(t, true, 14, nil, explore(8, "exec"))
	require.Nil(t, riFactsFinding(doc, "exploration_run"))
	doc, _ = riFactsPatternRun(t, true, 14, nil, explore(8, "write"))
	require.Nil(t, riFactsFinding(doc, "exploration_run"))
}

func TestRIFactsSlowStep(t *testing.T) {
	slow := func(base, outlier time.Duration, at int) func(*riFactsScenario, int) {
		return func(s *riFactsScenario, i int) {
			s.latency = base
			if i == at {
				s.latency = outlier
			}
			s.run("bash", "exec", "", fmt.Sprintf(`{"n":%d}`, i), 60, 200, "ok ")
		}
	}
	doc, _ := riFactsPatternRun(t, true, 30, nil, slow(2*time.Second, 200*time.Second, 17))
	f := riFactsFinding(doc, "slow_step")
	require.NotNil(t, f)
	require.Equal(t, 17, f.Step)
	require.Equal(t, 17, f.ToStep)
	require.Equal(t, 200, f.Count)
	require.Equal(t, "slow_step", f.Label)

	// Below 90 seconds, or not far above everything else, is not slow.
	doc, _ = riFactsPatternRun(t, true, 30, nil, slow(2*time.Second, 89*time.Second, 17))
	require.Nil(t, riFactsFinding(doc, "slow_step"))
	doc, _ = riFactsPatternRun(t, true, 30, nil, slow(60*time.Second, 100*time.Second, 17))
	require.Nil(t, riFactsFinding(doc, "slow_step"))
}

// riFactsBigSession is eight hundred requests of varied shape across many rounds.
func riFactsBigSession(t *testing.T, uniform bool) *riFactsScenario {
	t.Helper()
	s := &riFactsScenario{e: newRIAttributionEngine(), inspect: true}
	s.block("system", "sys", 1000)
	start := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	prev := 0
	for i := 1; i <= 800; i++ {
		kind := i % 5
		if uniform {
			kind = 1
		}
		switch kind {
		case 0:
			s.block("user", fmt.Sprintf("u%d", i), 30)
		case 1:
			s.run("bash", "exec", "", fmt.Sprintf(`{"n":%d}`, i), 20, 40, "ok ")
		case 2:
			s.history = append(s.history, riBlock{Kind: "assistant", Text: fmt.Sprintf("a%d", i), TextEstimate: 15})
			s.run("read", "read", fmt.Sprintf("f%d.go", i%7), fmt.Sprintf(`{"n":%d}`, i), 20, 40, "ok ")
		case 3:
			s.run(fmt.Sprintf("tool%d", i%11), "", "", fmt.Sprintf(`{"n":%d}`, i), 20, 40, riFactsFailText)
			s.block("user", fmt.Sprintf("v%d", i), 12)
		default:
			s.block("inject", fmt.Sprintf("n%d", i), 25)
		}
		s.out, s.latency = 10+i%9, time.Duration(100+i%13)*time.Millisecond
		prev = s.step(traceGUID(1+i/8), i%8+1, "m", start.Add(time.Duration(i)*time.Second), prev)
	}
	return s
}

func TestRIFactsMixedRoundBucketsDoNotInventEvidence(t *testing.T) {
	rows := riTLBuckets([]riTLRow{
		{Seq: 1, R: "r1", S: 80, In: 4000, Miss: 40},
		{Seq: 2, R: "r2", S: 1, In: 6000, Miss: 60},
		{Seq: 3, R: "r2", S: 2, In: 2000, Miss: 20},
		{Seq: 4, R: "r2", S: 3, In: 7000, Miss: 70},
	}, 3)
	require.Len(t, rows, 2)
	require.Empty(t, rows[0].R)
	require.Zero(t, rows[0].S)
	require.Zero(t, rows[0].Se)
	require.Equal(t, 6000, rows[0].In)
	require.Equal(t, 120, rows[0].Miss)
	raw, err := json.Marshal(riTLDoc{Rows: rows, Compressed: true})
	require.NoError(t, err)
	lines := riAIRenderTimeline(raw, -1, false, false, newRIAIAnon())
	require.Len(t, lines, 4)
	require.Contains(t, lines[0], "mixed rounds")
	require.NotContains(t, lines[1], "#")
	require.Contains(t, lines[2], "r2")
	require.Contains(t, lines[3], "#3 ")
}

// The compressed timeline must keep every total of the full one.
func TestRIFactsTimelineCompression(t *testing.T) {
	for _, uniform := range []bool{true, false} {
		s := riFactsBigSession(t, uniform)
		full := s.e.fx.tlRows()
		require.Len(t, full, 800)
		wantIn, wantMiss, wantOut, wantMs, wantTok := 0, 0, 0, 0, 0
		for _, r := range full {
			wantIn = max(wantIn, r.In)
			wantMiss += r.Miss
			wantOut += r.Out
			wantMs += r.Ms
			for _, ev := range r.Ev {
				wantTok += ev.Tok
			}
		}
		require.Positive(t, wantMiss)

		doc, raw := s.timeline(t)
		require.True(t, doc.Compressed, uniform)
		require.Equal(t, 800, doc.Steps)
		require.LessOrEqual(t, len(doc.Rows), riTLMaxRows)
		require.LessOrEqual(t, len(raw), riTLMaxBytes)
		gotIn, gotMiss, gotOut, gotMs, gotTok, steps := 0, 0, 0, 0, 0, 0
		next := 1
		for _, r := range doc.Rows {
			require.Equal(t, next, r.Seq, "rows keep their order without gaps")
			next = r.end() + 1
			steps += r.steps()
			gotIn = max(gotIn, r.In)
			gotMiss += r.Miss
			gotOut += r.Out
			gotMs += r.Ms
			for _, ev := range r.Ev {
				gotTok += ev.Tok
			}
		}
		require.Equal(t, 800, steps)
		require.Equal(t, wantIn, gotIn)
		require.Equal(t, wantMiss, gotMiss)
		require.Equal(t, wantOut, gotOut)
		require.Equal(t, wantMs, gotMs)
		require.Equal(t, wantTok, gotTok)
		if uniform {
			require.LessOrEqual(t, len(doc.Rows), 101) // identical shapes collapse to one row per round
			require.NotEmpty(t, doc.Rows[0].Ev[0].Tool)
		}
	}

	// A short session is kept row for row.
	small := &riFactsScenario{e: newRIAttributionEngine()}
	small.block("user", "x", 100)
	small.step(traceGUID(1), 1, "m", time.Time{}, 0)
	doc, _ := small.timeline(t)
	require.False(t, doc.Compressed)
	require.Len(t, doc.Rows, 1)
}

func TestRIFactsTimelineAndFindingsPrivacy(t *testing.T) {
	for _, inspect := range []bool{false, true} {
		doc, s := riFactsPatternRun(t, inspect, 14, nil, func(s *riFactsScenario, i int) {
			args := `{"command":"` + riFactsSecretArgs + `","path":"` + riFactsSecretPath + `secret.txt","url":"https://private.invalid/x"}`
			s.run("edit", "write", "secret.txt", args, 60, 200, riFactsFailText+riFactsSecretText)
			s.run("bash", "exec", "", args, 60, 200, riFactsFailText+riFactsSecretText)
		})
		out := s.e.result()
		out.Total, out.Processed = s.e.seq, s.e.seq
		raw := string(s.e.facts(out)) + string(s.e.timeline(out))
		require.NotNil(t, riFactsFinding(doc, "edit_churn"))
		require.NotNil(t, riFactsFinding(doc, "retry_loop"))
		for _, secret := range []string{riFactsSecretText, riFactsSecretArgs, riFactsSecretCall, riFactsSecretPath, "private.invalid", "https:", "command", "boom", "exit code", "/home"} {
			require.NotContains(t, raw, secret)
		}
		if inspect {
			require.Contains(t, raw, "secret.txt")
		} else {
			require.NotContains(t, raw, "secret")
			require.NotContains(t, raw, ".txt")
			require.Contains(t, raw, "file-1")
		}
	}
}

// Both documents are recomputed after every batch; running them again must change nothing.
func TestRIFactsTimelineAndPatternsAreIdempotent(t *testing.T) {
	feed := func(s *riFactsScenario, each func(i int)) {
		s.block("system", "sys", 1000)
		prev := 0
		for i := 1; i <= 16; i++ {
			s.run("bash", "exec", "", fmt.Sprintf(`{"n":%d}`, i), 50, 300, riFactsFailText)
			s.run("edit", "write", "main.go", fmt.Sprintf(`{"n":%d}`, i), 50, 100, "ok ")
			s.out, s.latency = 20, time.Duration(i)*time.Second
			prev = s.step(traceGUID(2), i, "m", time.Date(2026, 1, 1, 0, 0, i, 0, time.UTC), prev)
			each(i)
		}
	}
	snapshot := func(e *riAttributionEngine, i int) (string, string) {
		out := e.result()
		out.Total, out.Processed = 16, i
		return string(e.facts(out)), string(e.timeline(out))
	}
	e := newRIAttributionEngine()
	s := &riFactsScenario{e: e, inspect: true}
	feed(s, func(i int) {
		f1, t1 := snapshot(e, i)
		f2, t2 := snapshot(e, i)
		require.Equal(t, f1, f2)
		require.Equal(t, t1, t2)
	})
	f1, t1 := snapshot(e, 16)
	e2 := newRIAttributionEngine()
	feed(&riFactsScenario{e: e2, inspect: true}, func(int) {})
	f2, t2 := snapshot(e2, 16)
	require.Equal(t, f2, f1)
	require.Equal(t, t2, t1)
	require.Contains(t, f1, `"retry_loop"`)
	require.Contains(t, f1, `"edit_churn"`)
	require.True(t, strings.Contains(t1, `"rows"`))
}
