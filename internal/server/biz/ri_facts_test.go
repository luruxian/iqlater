// 职责: 验证缓存感知事实层的断点判定、大块、增长、重复读取、发现排序、有界输出与隐私。
// 关联文件:
//   internal/server/biz/ri_facts.go
//   internal/server/biz/ri_attribution_engine.go
//   internal/server/biz/ri_attribution.go
// 注意事项: 合成数据让估算 token 等于输入，校准不改变数值；私有字符串不得出现在序列化结果中。

package biz

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/objects"
)

const (
	riFactsSecretText = "PRIVATE-BODY-ALPHA"
	riFactsSecretArgs = "PRIVATE-ARGS-BETA"
	riFactsSecretCall = "call-PRIVATE-GAMMA"
	riFactsSecretPath = "/home/PRIVATE-DIR-DELTA/"
	riFactsSecretMode = "private-model-epsilon"
)

type riFactsScenario struct {
	e       *riAttributionEngine
	inspect bool
	history []riBlock
	calls   int
	// Optional: completion tokens and request duration of the next step.
	out     int
	latency time.Duration
}

func (s *riFactsScenario) block(kind, text string, tokens int) {
	s.history = append(s.history, riBlock{Kind: kind, Text: text + riFactsSecretText, TextEstimate: tokens})
}

func (s *riFactsScenario) tool(name, action, file, args string, call, result int) {
	s.calls++
	id := fmt.Sprintf("%s-%d", riFactsSecretCall, s.calls)
	origin := riToolOrigin{name: name}
	s.history = append(s.history,
		riBlock{Kind: "tool_call", Name: name, Action: action, File: file, Arguments: args, CallID: id, tool: origin, TextEstimate: call},
		riBlock{Kind: "tool_result", Name: name, Action: action, File: file, Arguments: args, CallID: id, tool: origin, Text: "result-" + id + riFactsSecretText, TextEstimate: result},
	)
}

// step sends the whole history. Estimates equal the usage, so calibration is exact.
func (s *riFactsScenario) step(round objects.GUID, step int, model string, start time.Time, cached int) int {
	input := 0
	for _, b := range s.history {
		input += b.TextEstimate
	}
	call := &riCall{req: &ent.Request{ModelID: model}, start: start, usage: &ent.UsageLog{PromptTokens: int64(input), PromptCachedTokens: int64(cached), CompletionTokens: int64(s.out)}}
	if s.latency > 0 {
		call.end = start.Add(s.latency)
	}
	s.e.add(call, round, step, append([]riBlock(nil), s.history...), s.inspect)
	return input
}

func (s *riFactsScenario) facts(t *testing.T) (*riFactsDoc, string) {
	t.Helper()
	out := s.e.result()
	out.Total, out.Processed = s.e.seq, s.e.seq
	return riFactsDecode(t, s.e.facts(out)), string(s.e.facts(out))
}

func riFactsDecode(t *testing.T, raw objects.JSONRawMessage) *riFactsDoc {
	t.Helper()
	require.NotNil(t, raw)
	var doc riFactsDoc
	require.NoError(t, json.Unmarshal(raw, &doc))
	return &doc
}

func riFactsKinds(doc *riFactsDoc) map[string]int {
	kinds := map[string]int{}
	for _, f := range doc.Findings {
		kinds[f.Kind]++
	}
	return kinds
}

// riFactsRun builds a ten-step session with every phenomenon the facts layer reports.
func riFactsRun(t *testing.T, inspect bool) (*riFactsDoc, string, int) {
	t.Helper()
	e := newRIAttributionEngine()
	e.setSession(true)
	s := &riFactsScenario{e: e, inspect: inspect}
	r1, r2 := traceGUID(1), traceGUID(2)
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	model := riFactsSecretMode
	path := `{"path":"` + riFactsSecretPath + `notes.txt","key":"` + riFactsSecretArgs + `"}`

	s.block("system", "sys", 2000)
	s.history = append(s.history,
		riBlock{Kind: "tool_definition", Name: "read", Text: "def-read" + riFactsSecretText, TextEstimate: 400, tool: riToolOrigin{name: "read"}},
		riBlock{Kind: "tool_definition", Name: "unused_tool", Text: "def-unused" + riFactsSecretText, TextEstimate: 4000, tool: riToolOrigin{name: "unused_tool"}},
	)
	s.block("user", "ask", 600)
	require.Equal(t, 7000, s.step(r1, 1, model, t0, 0))

	// The same file is read three times; each step only misses its new tail.
	prev, at := 7000, t0
	for i := 2; i <= 4; i++ {
		s.tool("read", "read", "notes.txt", path, 150, 900)
		at = at.Add(10 * time.Second)
		prev = s.step(r1, i, model, at, prev)
	}
	require.Equal(t, 10150, prev)

	// A 30k-token result enters at the tail: an uncached spike caused by a new block.
	s.tool("bash", "exec", "", `{"cmd":"`+riFactsSecretArgs+`"}`, 100, 30000)
	bigPosition := len(s.history)
	at = at.Add(10 * time.Second)
	require.Equal(t, 40250, s.step(r1, 5, model, at, prev))

	// Ten minutes later the cache is cold.
	s.block("user", "again", 200)
	at = at.Add(10 * time.Minute)
	prev = s.step(r1, 6, model, at, 0)
	s.block("user", "more", 200)
	at = at.Add(10 * time.Second)
	require.Equal(t, 40650, s.step(r1, 7, model, at, prev))

	// Another round on a different model starts uncached.
	s.block("user", "second", 50)
	at = at.Add(time.Minute)
	require.Equal(t, 40700, s.step(r2, 1, "private-model-zeta", at, 0))

	// History rewritten: nearly the same size, but only 12k tokens are cached.
	s.block("user", "third", 200)
	at = at.Add(time.Minute)
	require.Equal(t, 40900, s.step(r2, 2, "private-model-zeta", at, 12000))

	// Compaction: the context shrinks to a summary.
	s.history = append([]riBlock(nil), s.history[:4]...)
	s.block("summary", "compacted", 1000)
	at = at.Add(time.Minute)
	require.Equal(t, 8000, s.step(r2, 3, "private-model-zeta", at, 8000))

	doc, raw := s.facts(t)
	return doc, raw, bigPosition
}

func TestRIFactsScenario(t *testing.T) {
	doc, raw, bigPosition := riFactsRun(t, true)
	require.Equal(t, 1, doc.V)
	require.Equal(t, "session", doc.Scope)
	require.False(t, doc.Truncated)
	require.False(t, doc.Partial)
	require.Equal(t, 10, doc.Steps)
	require.Less(t, len(raw), riFactsMaxBytes)

	// Cache totals.
	require.Equal(t, 245250, doc.Cache.Input)
	require.Equal(t, 94750, doc.Cache.Cached)
	require.Equal(t, 150500, doc.Cache.Uncached)
	require.InDelta(t, 0.3863, doc.Cache.HitRate, 0.00005)
	for _, legacy := range []string{"impactTokens", "cachedCostShare", "cacheReadWeight", "equivalent"} {
		require.NotContains(t, raw, legacy)
	}

	// Four breaks, ranked by uncached increment, each with its cause.
	require.Equal(t, 4, doc.Cache.TotalBreaks)
	require.Len(t, doc.Cache.Breaks, 4)
	byCause := map[string]riFactBreak{}
	for i, b := range doc.Cache.Breaks {
		byCause[b.Cause] = b
		if i > 0 {
			require.GreaterOrEqual(t, doc.Cache.Breaks[i-1].UncachedDelta, b.UncachedDelta)
		}
	}
	require.Len(t, byCause, 4)
	spike := byCause["new_large_block"]
	require.Equal(t, 5, spike.Step)
	require.Equal(t, bigPosition, spike.Position)
	require.Equal(t, 30100, spike.UncachedDelta)
	require.Zero(t, spike.LostCached)
	require.Equal(t, "gid://axonhub/Trace/1", spike.RoundID)
	idle := byCause["idle_gap"]
	require.Equal(t, 6, idle.Step)
	require.Equal(t, 40450, idle.UncachedDelta)
	require.Equal(t, 40250, idle.LostCached)
	require.Equal(t, 600, idle.GapSec)
	sw := byCause["model_switch"]
	require.Equal(t, 1, sw.Step)
	require.Equal(t, "gid://axonhub/Trace/2", sw.RoundID)
	rewrite := byCause["history_rewritten"]
	require.Equal(t, 2, rewrite.Step)
	require.Equal(t, 28900, rewrite.UncachedDelta)
	require.Equal(t, 28700, rewrite.LostCached)

	// The biggest carried block is the 30k result, carried by five requests.
	big := doc.BigBlocks[0]
	require.Equal(t, "tool_result", big.Kind)
	require.Equal(t, "bash", big.Name)
	require.Equal(t, 30000, big.Tokens)
	require.Equal(t, 5, big.Carried)
	require.Equal(t, 150000, big.CarriedTokens)
	require.Equal(t, 118250, big.UncachedExtra) // 30000 + 30000 + 30000 + 28250
	require.Equal(t, 5, big.Step)
	require.Equal(t, bigPosition, big.Position)
	require.LessOrEqual(t, len(doc.BigBlocks), 15)
	for i := 1; i < len(doc.BigBlocks); i++ {
		require.GreaterOrEqual(t, doc.BigBlocks[i-1].CarriedTokens, doc.BigBlocks[i].CarriedTokens)
	}

	// Growth: the whole series is kept, with a peak, a fastest span and the compaction.
	require.Equal(t, 10, doc.Growth.Steps)
	require.Len(t, doc.Growth.Series, 10)
	require.Equal(t, 40900, doc.Growth.Peak.Input)
	require.Equal(t, 9, doc.Growth.Peak.Seq)
	require.Equal(t, 33900, doc.Growth.Fastest.Delta)
	require.Equal(t, 8, doc.Growth.Fastest.Steps)
	require.Len(t, doc.Growth.Events, 1)
	require.Equal(t, riFactEvent{Type: "compaction", Seq: 10, RoundID: "gid://axonhub/Trace/2", Step: 3, From: 40900, To: 8000}, doc.Growth.Events[0])

	// The same basename was read three times; the data does not prove redundancy.
	require.Len(t, doc.Repeats, 1)
	require.Equal(t, riFactRepeat{Kind: "file_read", Name: "notes.txt", Count: 3, RoundID: "gid://axonhub/Trace/1", Step: 2, Position: 5}, doc.Repeats[0])

	// Rounds ranked by uncached input; share is of the whole scope's input.
	require.Equal(t, []riFactRound{
		{RoundID: "gid://axonhub/Trace/1", Index: 1, Steps: 7, Input: 155650, Uncached: 80900, Share: 0.6347},
		{RoundID: "gid://axonhub/Trace/2", Index: 2, Steps: 3, Input: 89600, Uncached: 69600, Share: 0.3653},
	}, doc.Rounds)

	// Findings are observations, not a second allocation of the same tokens.
	kinds := riFactsKinds(doc)
	for _, kind := range []string{"cache_break", "big_block", "growth", "repeat_file", "unused_definitions", "tool_result"} {
		require.NotZero(t, kinds[kind], kind)
	}
	var wire struct {
		Findings []map[string]any `json:"findings"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &wire))
	seen := map[string]bool{}
	for i, f := range doc.Findings {
		require.Equal(t, fmt.Sprintf("f%d", i+1), f.ID)
		require.False(t, seen[f.ID])
		seen[f.ID] = true
		require.NotContains(t, wire.Findings[i], "share")
		require.NotContains(t, wire.Findings[i], "impactTokens")
		require.Zero(t, f.PeakTokens)
		require.NotEmpty(t, f.RoundID)
	}
	for _, f := range doc.Findings {
		switch f.Kind {
		case "unused_definitions":
			require.Equal(t, "unused_tool", f.Label)
			require.Equal(t, 1, f.Count)
		case "repeat_file":
			require.Equal(t, "notes.txt", f.Label)
			require.Equal(t, 3, f.Count)
		case "growth":
			require.Equal(t, doc.Growth.Fastest.Delta, f.ObservedTokens)
		}
	}
	require.Equal(t, 150000, riFactsFinding(doc, "tool_result").ObservedTokens)
	require.Equal(t, 30000, riFactsFinding(doc, "big_block").ObservedTokens)
	require.Zero(t, kinds["context_size"]) // ten steps are too few
	misses := map[string]int{}
	for _, f := range doc.Findings {
		if f.Kind == "cache_break" {
			misses[f.Label] = f.ObservedTokens
		}
	}
	require.Equal(t, map[string]int{"idle_gap": 40450, "model_switch": 40700, "history_rewritten": 28900}, misses)
	// A spike that merely introduces new content lost no cache, so it is no cache_break finding.
	for _, f := range doc.Findings {
		if f.Kind == "cache_break" {
			require.NotEqual(t, "new_large_block", f.Label)
		}
	}
}

func TestRIFactsPrivacy(t *testing.T) {
	for _, inspect := range []bool{false, true} {
		doc, raw, _ := riFactsRun(t, inspect)
		for _, secret := range []string{
			riFactsSecretText, riFactsSecretArgs, riFactsSecretCall, riFactsSecretPath, riFactsSecretMode, "private-model",
			"PRIVATE", "result-", "call-", "def-unused", "http", "/home", `\\`,
		} {
			require.NotContains(t, raw, secret)
		}
		if inspect {
			require.Equal(t, "notes.txt", doc.Repeats[0].Name)
			require.Contains(t, raw, "notes.txt")
		} else {
			require.Equal(t, "file-1", doc.Repeats[0].Name)
			require.NotContains(t, raw, "notes")
			for _, f := range doc.Findings {
				require.NotEqual(t, "notes.txt", f.Label)
			}
		}
	}
}

func TestRIFactsRepeatedToolCalls(t *testing.T) {
	e := newRIAttributionEngine()
	s := &riFactsScenario{e: e}
	s.block("system", "sys", 1000)
	round := traceGUID(7)
	prev := 0
	for i := 1; i <= 3; i++ {
		s.tool("bash", "exec", "", `{"cmd":"`+riFactsSecretArgs+`"}`, 100, 1900)
		prev = s.step(round, i, "m", time.Time{}, prev)
	}
	doc, raw := s.facts(t)
	require.Equal(t, "round", doc.Scope)
	require.Empty(t, doc.Rounds)
	require.Len(t, doc.Repeats, 1)
	require.Equal(t, riFactRepeat{Kind: "tool_call", Name: "bash", Count: 3, RoundID: "gid://axonhub/Trace/7", Step: 1, Position: 2}, doc.Repeats[0])
	require.Equal(t, 3, riFactsFinding(doc, "repeat").Count)
	require.NotContains(t, raw, riFactsSecretArgs)
	require.NotContains(t, raw, riFactsSecretCall)
	require.NotContains(t, raw, `"rounds"`)
}

// facts() is recomputed after every processed batch, so it must not depend on how often it ran.
func TestRIFactsAreIdempotent(t *testing.T) {
	feed := func(s *riFactsScenario, upTo func(i int)) {
		s.block("system", "sys", 1000)
		prev := 0
		for i := 1; i <= 6; i++ {
			s.tool("read", "read", "/src/a.go", `{"p":"a"}`, 100, 1900)
			s.tool("bash", "exec", "", `{"cmd":"x"}`, 50, 450)
			prev = s.step(traceGUID(9), i, "m", time.Time{}, prev)
			upTo(i)
		}
	}

	e := newRIAttributionEngine()
	s := &riFactsScenario{e: e, inspect: true}
	feed(s, func(i int) {
		out := e.result()
		out.Total, out.Processed = 6, i
		// Each intermediate batch is recomputed, as happens while a session is analyzed.
		a, b := string(e.facts(out)), string(e.facts(out))
		require.Equal(t, a, b, "recomputing the same state must give the same result")
	})

	final := e.result()
	final.Total, final.Processed = 6, 6
	first := string(e.facts(final))
	for range 5 {
		require.Equal(t, first, string(e.facts(final)))
	}

	// A fresh engine that computed facts only once must agree with the one recomputed along the way.
	e2 := newRIAttributionEngine()
	feed(&riFactsScenario{e: e2, inspect: true}, func(int) {})
	once := e2.result()
	once.Total, once.Processed = 6, 6
	require.Equal(t, string(e2.facts(once)), first)

	// Count only newly introduced calls, not repeated history or intermediate results.
	doc := riFactsDecode(t, e.facts(final))
	require.Len(t, doc.Repeats, 2)
	for _, r := range doc.Repeats {
		require.Equal(t, 6, r.Count)
	}
}

// With a warm cache, carrying a large prompt over and over is not waste.
func TestRIFactsWarmCacheIsNotWaste(t *testing.T) {
	e := newRIAttributionEngine()
	s := &riFactsScenario{e: e}
	s.block("system", "sys", 98000)
	s.history = append(s.history, riBlock{Kind: "tool_definition", Name: "tiny_unused", Text: "tiny" + riFactsSecretText, TextEstimate: 100, tool: riToolOrigin{name: "tiny_unused"}})
	s.block("user", "ask", 1900)
	round := traceGUID(3)
	prev := 0
	for i := 1; i <= 30; i++ {
		s.block("user", fmt.Sprintf("turn-%d", i), 1000)
		prev = s.step(round, i, "m", time.Time{}, prev)
	}
	doc, _ := s.facts(t)
	require.GreaterOrEqual(t, doc.Cache.HitRate, 0.95)
	require.Empty(t, doc.Cache.Breaks)
	require.Equal(t, "system", doc.BigBlocks[0].Kind)
	require.Equal(t, 30, doc.BigBlocks[0].Carried)
	// Distinguish one occurrence's volume from all the carried history.
	sys := doc.BigBlocks[0]
	require.Equal(t, 98000, sys.UncachedExtra)
	require.Equal(t, 98000*30, sys.CarriedTokens)
	block := riFactsFinding(doc, "big_block")
	require.Equal(t, 98000, block.ObservedTokens)
	require.Equal(t, 30, block.Count)
	require.Equal(t, "system", block.Label)
	for _, f := range doc.Findings {
		require.NotContains(t, []string{"repeat", "cache_break", "unused_definitions"}, f.Kind, f.Label)
	}
}

// A long task can have high cache reuse and a large volume of carried tool results.
func TestRIFactsLongWarmSession(t *testing.T) {
	e := newRIAttributionEngine()
	e.setSession(true)
	s := &riFactsScenario{e: e}
	s.block("system", "sys", 60000)
	s.block("user", "ask", 4000)
	round := traceGUID(5)
	start := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	prev, toolAt := 0, 0
	for i := 1; i <= 300; i++ {
		switch i {
		case 50: // one large tool result is carried by steps 50..249
			toolAt = len(s.history)
			s.tool("bash", "exec", "", `{"cmd":"`+riFactsSecretArgs+`"}`, 100, 20000)
		case 250:
			s.history = append(s.history[:toolAt], s.history[toolAt+2:]...)
		}
		s.block("user", fmt.Sprintf("turn-%d", i), 400)
		prev = s.step(round, i, "m", start.Add(time.Duration(i)*time.Second), prev)
	}
	doc, raw := s.facts(t)

	require.GreaterOrEqual(t, doc.Cache.HitRate, 0.99)
	require.Equal(t, 300, doc.Growth.Steps)
	require.Less(t, len(raw), riFactsMaxBytes)

	c := doc.Cache
	require.Equal(t, c.Input-c.Cached, c.Uncached)

	kinds := riFactsKinds(doc)
	for _, kind := range []string{"context_size", "big_block", "tool_result"} {
		require.NotZero(t, kinds[kind], kind)
	}
	require.Zero(t, kinds["cache_break"])
	require.Zero(t, kinds["repeat"])

	var growth, bash riFactFinding
	for _, f := range doc.Findings {
		switch {
		case f.Kind == "context_size":
			growth = f
		case f.Kind == "tool_result" && f.Label == "bash":
			bash = f
		}
	}
	require.Equal(t, 184000, growth.PeakTokens)
	require.Equal(t, 300, growth.Step)
	require.Equal(t, doc.Growth.Peak.Input, growth.PeakTokens)
	require.Equal(t, 300, growth.Count)
	require.Equal(t, "gid://axonhub/Trace/5", growth.RoundID)
	// The 20k result appears 200 times. This volume is not a savings estimate.
	require.Equal(t, 20000*200, bash.ObservedTokens)
	require.Equal(t, 50, bash.Step)
	require.Zero(t, growth.ObservedTokens)
	require.Equal(t, doc.Findings[0].ID, "f1")
	for _, f := range doc.Findings {
		if f.Kind != "context_size" {
			require.Zero(t, f.PeakTokens)
		}
	}
	for _, secret := range []string{riFactsSecretText, riFactsSecretArgs, riFactsSecretCall, "PRIVATE", "turn-"} {
		require.NotContains(t, raw, secret)
	}
}

// A short warm session has little to say; at least it must not report context growth.
func TestRIFactsShortWarmSession(t *testing.T) {
	e := newRIAttributionEngine()
	s := &riFactsScenario{e: e}
	s.block("system", "sys", 150000)
	round := traceGUID(6)
	prev := 0
	for i := 1; i <= 19; i++ {
		s.block("user", fmt.Sprintf("t%d", i), 100)
		prev = s.step(round, i, "m", time.Time{}, prev)
	}
	doc, _ := s.facts(t)
	require.Zero(t, riFactsKinds(doc)["context_size"])
	require.Equal(t, doc.Cache.Input, doc.Cache.Uncached+doc.Cache.Cached)
}

func TestRIFactsBounded(t *testing.T) {
	e := newRIAttributionEngine()
	e.setSession(true)
	start := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 300; i++ {
		blocks := []riBlock{{Kind: "user", Text: fmt.Sprintf("distinct-%d", i), TextEstimate: 20000 + i}}
		call := &riCall{req: &ent.Request{ModelID: "m"}, start: start.Add(time.Duration(i) * time.Second), usage: &ent.UsageLog{PromptTokens: int64(20000 + i)}}
		e.add(call, traceGUID(i/2+1), i%2+1, blocks, false)
	}
	out := e.result()
	out.Total, out.Processed, out.Truncated = 300, 300, true
	raw := e.facts(out)
	require.Less(t, len(raw), riFactsMaxBytes)
	doc := riFactsDecode(t, raw)
	require.True(t, doc.Truncated)
	require.Contains(t, string(raw), `"truncated":true`)
	require.Len(t, doc.Growth.Series, 60) // 300 steps in segments of five
	steps := 0
	for _, p := range doc.Growth.Series {
		steps += p.Steps
		require.LessOrEqual(t, p.Min, p.Max)
		require.Equal(t, 5, p.Steps)
	}
	require.Equal(t, 300, steps)
	require.Equal(t, 299, doc.Cache.TotalBreaks)
	require.Len(t, doc.Cache.Breaks, 20)
	require.Len(t, doc.Rounds, 30)
	require.LessOrEqual(t, len(doc.BigBlocks), 15)
	require.LessOrEqual(t, len(doc.Findings), 30)
	require.NotEmpty(t, doc.Findings)
	unique := map[string]bool{}
	for _, f := range doc.Findings {
		require.False(t, unique[f.ID])
		unique[f.ID] = true
	}
}

func TestRIFactsPartialAndEmpty(t *testing.T) {
	e := newRIAttributionEngine()
	require.Nil(t, e.facts(e.result()))
	call := &riCall{usage: &ent.UsageLog{PromptTokens: 100}}
	e.add(call, traceGUID(1), 1, []riBlock{{Kind: "user", Text: "x", TextEstimate: 100}}, false)
	out := e.result()
	out.Total, out.Processed = 5, 1
	doc := riFactsDecode(t, e.facts(out))
	require.True(t, doc.Partial)
	require.Equal(t, "round", doc.Scope)
	require.NotContains(t, string(e.facts(out)), "null")
	require.Nil(t, (*riAttributionEngine).facts(e, nil))
}

func TestRIAttributionWindow(t *testing.T) {
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	call := func(round, offsetMin int) riAttributionCall {
		c := &riCall{}
		if offsetMin >= 0 {
			c.start = base.Add(time.Duration(offsetMin) * time.Minute)
		}
		return riAttributionCall{call: c, round: traceGUID(round), step: 1}
	}
	// Round 1 starts at +0 (its second request is later), round 2 at +30, round 3 at +60.
	calls := []riAttributionCall{call(1, 0), call(1, 40), call(2, 30), call(3, 60), call(4, -1)}
	since, until := base.Add(10*time.Minute), base.Add(60*time.Minute)

	all, rounds := riAttributionWindow(calls, nil, nil)
	require.Len(t, all, 5)
	require.Equal(t, 4, rounds)

	got, rounds := riAttributionWindow(calls, &since, &until)
	require.Equal(t, 2, rounds)
	require.Len(t, got, 2)
	require.Equal(t, traceGUID(2), got[0].round)
	require.Equal(t, traceGUID(3), got[1].round) // the boundary is inclusive

	// Only the first request decides the round's start, not a later one inside the window.
	got, rounds = riAttributionWindow(calls, &since, nil)
	require.Equal(t, 2, rounds)
	require.Len(t, got, 2)
	got, rounds = riAttributionWindow(calls, nil, &since)
	require.Equal(t, 1, rounds)
	require.Len(t, got, 2)
	require.Equal(t, traceGUID(1), got[0].round)

	// A round without a start time can never be placed inside a bounded window.
	got, _ = riAttributionWindow([]riAttributionCall{call(9, -1)}, nil, &until)
	require.Empty(t, got)
	require.True(t, strings.HasPrefix(riFactRoundID(traceGUID(2)), "gid://axonhub/"))
}
