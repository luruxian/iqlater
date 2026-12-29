// 职责: 用合成会话（Responses/Chat 请求体，历史 2 万到 65 万 Token）度量会话归因的 CPU 耗时随历史长度的变化，并给出“优化前后结果必须逐字节一致”的摘要口径。
// 关联文件:
//   internal/server/biz/ri_attribution.go
//   internal/server/biz/ri_context.go
//   internal/server/biz/ri_fast_parse.go
//   internal/server/biz/ri_attribution_engine.go
//   internal/server/biz/request_body_chunks.go
// 注意事项: 不连接数据库，只度量解析、估算和归因的 CPU；数据库与存储读取的分段计时见 riPerfTimedBatch，需由隔离 PG 回放测试调用。
//   耗时较长的报告和基准只在 RI_PERF=1 时运行，输出目录由 RI_PERF_OUT 指定（默认 tmp/perf）；普通 go test 只跑小规模一致性检查。
//   合成文本全是 ASCII，每 4 字节约 1 Token；真实会话含中文、base64 等内容，绝对耗时只能参考趋势。

package biz

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/tidwall/gjson"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/objects"
)

var riPerfWords = strings.Fields(`func return err nil ctx context.Context := if for range struct type interface string int bool map append len make go defer
select case default switch break continue package import const var "id" "name" "status": {"ok":true} [ ] ( ) { } // TODO <T> a<b x==y && || != => ->
0 1 42 3.14 foo bar baz handler request response token cache prefix digest session round attribution usage tool result error warning info debug
C:\repo\internal\server\biz\file.go /repo/internal/pkg/file.go "path": "line": 128 ok FAIL PASS ---`)

type riPerfGen struct{ rng *rand.Rand }

func (g *riPerfGen) text(n int) string {
	if n <= 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(n + 32)
	for b.Len() < n {
		b.WriteString(riPerfWords[g.rng.IntN(len(riPerfWords))])
		switch g.rng.IntN(9) {
		case 0:
			b.WriteByte('\n')
		case 1:
			b.WriteString("\n\t")
		default:
			b.WriteByte(' ')
		}
	}
	return b.String()[:n]
}

func (g *riPerfGen) base64(n int) string {
	raw := make([]byte, n)
	for i := 0; i+8 <= n; i += 8 {
		v := g.rng.Uint64()
		for j := 0; j < 8; j++ {
			raw[i+j] = byte(v >> (8 * j))
		}
	}
	return base64.StdEncoding.EncodeToString(raw)
}

// lognormal draws a positive weight with the given median.
func (g *riPerfGen) lognormal(median, sigma float64) float64 {
	return median * math.Exp(sigma*g.rng.NormFloat64())
}

// riPerfQuote encodes s as a JSON string the way JSON.stringify does: no HTML escaping.
func riPerfQuote(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(b.String(), "\n")
}

func riPerfJSON(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimSuffix(b.String(), "\n")
}

// riPerfSession is a synthetic session: request i carries items[:upto[i]] after a fixed head.
type riPerfSession struct {
	style      string // "responses" or "chat"
	head, tail string
	items      []string
	upto       []int // request i carries items[:upto[i]]
	round      []int // round index of request i
	step       []int // one-based step inside the round
	size       []int // body bytes of request i
	counted    []int // text bytes the estimator counts in request i (about tokens*4)
	calls      []*riCall
	acalls     []riAttributionCall
}

func (s *riPerfSession) requests() int { return len(s.upto) }

func (s *riPerfSession) body(i int) []byte {
	b := make([]byte, 0, s.size[i])
	b = append(b, s.head...)
	for k, item := range s.items[:s.upto[i]] {
		if k > 0 {
			b = append(b, ',')
		}
		b = append(b, item...)
	}
	return append(b, s.tail...)
}

// bodyRange is the envelope plus items[lo:hi]; it models "parse only the new tail".
func (s *riPerfSession) bodyRange(lo, hi int) []byte {
	return []byte(s.head + strings.Join(s.items[lo:hi], ",") + s.tail)
}

type riPerfBuilt struct {
	sess     *riPerfSession
	lastText int
}

func riPerfToolDefs(g *riPerfGen, style string) (string, int) {
	names := []string{"read", "edit", "write", "pwsh", "grep", "glob", "web_fetch", "web_search", "todo_write", "skill", "subagent", "cua_run_code", "job_output", "list_agents", "send_message", "wait_agent"}
	for i := len(names); i < 34; i++ {
		names = append(names, fmt.Sprintf("tool_%02d", i))
	}
	names = append(names, "mcp__docs__search", "mcp__docs__fetch", "mcp__github__issue", "mcp__github__pr", "mcp__db__query", "mcp__db__schema")
	var defs []string
	counted := 0
	for _, name := range names {
		props := map[string]any{}
		for _, p := range []string{"file_path", "pattern", "command", "query"} {
			props[p] = map[string]any{"type": "string", "description": g.text(110 + g.rng.IntN(60))}
		}
		params := map[string]any{"type": "object", "properties": props, "required": []string{"file_path"}, "additionalProperties": false}
		desc := g.text(260 + g.rng.IntN(240))
		var def string
		if style == "chat" {
			def = riPerfJSON(map[string]any{"type": "function", "function": map[string]any{"name": name, "description": desc, "parameters": params}})
		} else {
			def = riPerfJSON(map[string]any{"type": "function", "name": name, "description": desc, "strict": false, "parameters": params})
		}
		counted += len(def)
		defs = append(defs, def)
	}
	return "[" + strings.Join(defs, ",") + "]", counted
}

// riPerfBuild builds one session for a fixed output-size scale k. The random draws do not depend on k,
// so the structure stays identical while the sizes scale.
func riPerfBuild(style string, requests, rounds int, k float64, seed uint64) riPerfBuilt {
	g := &riPerfGen{rng: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))}
	s := &riPerfSession{style: style}
	instructions := g.text(14000)
	defs, defBytes := riPerfToolDefs(g, style)
	fixed := len(instructions) + defBytes
	switch style {
	case "chat":
		s.head = `{"model":"gpt-5","tools":` + defs + `,"messages":[` + `{"role":"system","content":` + riPerfQuote(instructions) + `},`
		s.tail = `],"stream":true,"temperature":1}`
	default:
		s.head = `{"model":"gpt-5","instructions":` + riPerfQuote(instructions) + `,"tools":` + defs + `,"input":[`
		s.tail = `],"stream":true,"store":false,"prompt_cache_key":"perf"}`
	}
	var starts []int
	for len(starts) < rounds-1 {
		if p := 1 + g.rng.IntN(requests-1); !slices.Contains(starts, p) {
			starts = append(starts, p)
		}
	}
	slices.Sort(starts)
	starts = append([]int{0}, starts...)

	pool := make([]string, 25)
	poolPath := make([]string, len(pool))
	for i := range pool {
		pool[i] = g.text(int(math.Min(400000, g.lognormal(16000, 0.8)*k)) + 200)
		poolPath[i] = fmt.Sprintf("/repo/internal/pkg%02d/file%02d.go", i%7, i)
	}
	counted := fixed
	var items []string
	add := func(item string, text int) {
		items = append(items, item)
		counted += text
	}
	user := func(text string) {
		if style == "chat" {
			add(`{"role":"user","content":`+riPerfQuote(text)+`}`, len(text))
		} else {
			add(`{"type":"message","role":"user","content":[{"type":"input_text","text":`+riPerfQuote(text)+`}]}`, len(text))
		}
	}
	assistant := func(text string) {
		if style == "chat" {
			add(`{"role":"assistant","content":`+riPerfQuote(text)+`}`, len(text))
		} else {
			add(`{"type":"message","role":"assistant","content":[{"type":"output_text","text":`+riPerfQuote(text)+`}]}`, len(text))
		}
	}
	// Initial injected context, like an environment block and an AGENTS.md wrapper.
	user("<environment_context>\n  <cwd>/repo</cwd>\n  <shell>pwsh</shell>\n</environment_context>")
	user("# AGENTS.md instructions for /repo\n\n<INSTRUCTIONS>\n" + g.text(10000) + "\n</INSTRUCTIONS>")
	tools := []string{"read", "pwsh", "edit", "grep", "glob", "web_fetch", "mcp__docs__search", "skill"}
	weights := []float64{28, 25, 15, 10, 5, 4, 4, 1}
	pick := func() string {
		x := g.rng.Float64() * 100
		for i, w := range weights {
			if x -= w; x < 0 {
				return tools[i]
			}
		}
		return "read"
	}
	round, next := -1, 0
	s.upto, s.round, s.step, s.counted = make([]int, requests), make([]int, requests), make([]int, requests), make([]int, requests)
	for i := 0; i < requests; i++ {
		if next < len(starts) && i == starts[next] {
			round, next = round+1, next+1
			text := g.text(150 + g.rng.IntN(1200))
			if g.rng.IntN(10) < 3 {
				text += "\n<system-reminder>\n" + g.text(2000+g.rng.IntN(4000)) + "\n</system-reminder>"
			}
			user(text)
		}
		s.upto[i], s.round[i], s.counted[i] = len(items), round, counted
		if i > 0 && s.round[i-1] == round {
			s.step[i] = s.step[i-1] + 1
		} else {
			s.step[i] = 1
		}
		// The response of request i becomes history for request i+1.
		size := int(math.Min(400000, math.Max(80, g.lognormal(1500, 1.3)*k)))
		tool, id := pick(), fmt.Sprintf("call_%04d", i)
		var args, out string
		switch tool {
		case "read":
			if g.rng.IntN(100) < 36 {
				f := int(math.Pow(g.rng.Float64(), 2) * float64(len(pool)))
				if g.rng.IntN(4) == 0 {
					pool[f] += "\n// edited " + g.text(60)
				}
				args, out = riPerfJSON(map[string]any{"file_path": poolPath[f]}), pool[f]
			} else {
				args, out = riPerfJSON(map[string]any{"file_path": fmt.Sprintf("/repo/internal/new%d/f%d.go", i%11, i)}), g.text(size)
			}
		case "pwsh":
			args, out = riPerfJSON(map[string]any{"command": g.text(60 + g.rng.IntN(240))}), "Wall time: 0.4 seconds\n"+g.text(size)
		case "edit":
			args, out = riPerfJSON(map[string]any{"file_path": poolPath[g.rng.IntN(len(pool))], "old_string": g.text(100 + g.rng.IntN(700)), "new_string": g.text(100 + g.rng.IntN(700))}), "ok"
		default:
			args, out = riPerfJSON(map[string]any{"pattern": g.text(20 + g.rng.IntN(40)), "path": "/repo"}), g.text(size)
		}
		reasoning := g.rng.IntN(10) < 7
		message := g.rng.IntN(4) == 0
		reasoningText, messageText := "", ""
		if reasoning {
			reasoningText = g.base64(600 + g.rng.IntN(1200))
		}
		if message {
			messageText = g.text(100 + g.rng.IntN(1100))
		}
		if style == "chat" {
			call := fmt.Sprintf(`{"role":"assistant","content":%s,"tool_calls":[{"id":%q,"type":"function","function":{"name":%q,"arguments":%s}}]}`, map[bool]string{true: riPerfQuote(messageText), false: "null"}[message], id, tool, riPerfQuote(args))
			add(call, len(messageText)+len(args))
			add(fmt.Sprintf(`{"role":"tool","tool_call_id":%q,"content":%s}`, id, riPerfQuote(out)), len(out))
		} else {
			if reasoning {
				add(fmt.Sprintf(`{"type":"reasoning","id":"rs_%04d","summary":[],"encrypted_content":%q}`, i, reasoningText), 0)
			}
			if message {
				assistant(messageText)
			}
			add(fmt.Sprintf(`{"type":"function_call","id":"fc_%04d","call_id":%q,"name":%q,"arguments":%s,"status":"completed"}`, i, id, tool, riPerfQuote(args)), len(args))
			add(fmt.Sprintf(`{"type":"function_call_output","call_id":%q,"output":%s}`, id, riPerfQuote(out)), len(out))
		}
	}
	s.items = items
	s.size = make([]int, requests)
	prefix := make([]int, len(items)+1)
	for i, item := range items {
		prefix[i+1] = prefix[i] + len(item) + 1
	}
	for i := range s.size {
		s.size[i] = len(s.head) + len(s.tail) + max(0, prefix[s.upto[i]]-1)
	}
	// Usage: prompt tokens follow the estimate (plus a little for hidden reasoning); the cache serves the previous prompt.
	start := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	prev := int64(0)
	for i := 0; i < requests; i++ {
		prompt := int64(float64(s.counted[i]/4+8*s.upto[i]) * 1.03)
		cached := int64(float64(prev) * 0.96)
		if i == 0 {
			cached = 0
		}
		at := start.Add(time.Duration(i) * 40 * time.Second)
		u := &ent.UsageLog{ID: i + 1, UpdatedAt: at, PromptTokens: prompt, PromptCachedTokens: cached, CompletionTokens: 300}
		u.CostItems = []objects.CostItem{
			{ItemCode: objects.PriceItemCodeUsage, Quantity: prompt - cached, Subtotal: decimal.NewFromFloat(float64(prompt-cached) * 3e-6)},
			{ItemCode: objects.PriceItemCodePromptCachedToken, Quantity: cached, Subtotal: decimal.NewFromFloat(float64(cached) * 3e-7)},
		}
		cost := float64(prompt) * 2e-6
		u.TotalCost = &cost
		call := &riCall{req: &ent.Request{ID: i + 1, UpdatedAt: at, UserAgent: "codex_cli_rs/0.1", ModelID: "gpt-5"}, usage: u, start: at}
		s.calls = append(s.calls, call)
		s.acalls = append(s.acalls, riAttributionCall{call, objects.GUID{Type: "trace", ID: 1000 + s.round[i]}, s.step[i]})
		prev = prompt
	}
	return riPerfBuilt{s, s.counted[requests-1]}
}

// riPerfNew builds a session whose last request carries about endTokens tokens and whose first carries about startTokens.
func riPerfNew(style string, requests, rounds, endTokens int, seed uint64) *riPerfSession {
	k := 1.0
	var built riPerfBuilt
	for range 4 {
		built = riPerfBuild(style, requests, rounds, k, seed)
		ratio := float64(endTokens*4) / float64(built.lastText)
		if math.Abs(ratio-1) < 0.02 {
			break
		}
		// Only the scalable part (outputs) responds to k; damp the correction.
		k *= 1 + (ratio-1)*1.05
	}
	return built.sess
}

type riPerfRow struct {
	Index, Items, Blocks, BodyBytes, Tokens int
	Parse, Add                              time.Duration
	NewTexts                                int
}

func riPerfCacheEntries(c *riParseCache) int {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.textStats)
}

// run replays the first n requests the way TokenAttribution does: parse with one shared cache, then feed the engine in order.
func (s *riPerfSession) run(n int, cache *riParseCache, inspect bool) (*riAttributionEngine, []riPerfRow) {
	e := newRIAttributionEngine()
	e.setSession(true)
	rows := make([]riPerfRow, 0, n)
	for i := 0; i < n; i++ {
		body := s.body(i)
		before := riPerfCacheEntries(cache)
		t0 := time.Now()
		blocks := fastRIContext(body, cache)
		t1 := time.Now()
		e.add(s.calls[i], s.acalls[i].round, s.acalls[i].step, blocks, inspect)
		t2 := time.Now()
		raw := 0
		for k := range blocks {
			raw += riRawTokens(&blocks[k])
		}
		rows = append(rows, riPerfRow{i, s.upto[i], len(blocks), len(body), raw, t1.Sub(t0), t2.Sub(t1), riPerfCacheEntries(cache) - before})
	}
	return e, rows
}

// riPerfFinish mirrors the tail of TokenAttribution: result, bookkeeping and the facts document.
func riPerfFinish(e *riAttributionEngine, done, total, rounds int) *RoundAttribution {
	out := e.result()
	out.Total, out.Processed, out.Rounds, out.CanInspect = total, done, rounds, true
	if done < total || out.Truncated {
		for _, row := range out.Rows {
			row.Unused = false
		}
	}
	out.SessionRounds, out.SessionTotal = rounds, total
	out.Facts = e.facts(out)
	return out
}

func riPerfDigest(out *RoundAttribution) [32]byte {
	raw, err := json.Marshal(out)
	if err != nil {
		panic(err)
	}
	return sha256.Sum256(raw)
}

// riPerfOracle returns the digest of the final result for a complete replay. It is the oracle an optimized
// implementation must reproduce: feed the same synthetic session and compare digests.
func riPerfOracle(s *riPerfSession, cache *riParseCache, batch int) [32]byte {
	e := newRIAttributionEngine()
	e.setSession(true)
	n, rounds := s.requests(), s.round[s.requests()-1]+1
	var out *RoundAttribution
	for i := 0; i < n; i++ {
		e.add(s.calls[i], s.acalls[i].round, s.acalls[i].step, fastRIContext(s.body(i), cache), true)
		if (i+1)%batch == 0 && i+1 < n {
			riPerfFinish(e, i+1, n, rounds) // an intermediate query must not disturb later results
		}
	}
	out = riPerfFinish(e, n, n, rounds)
	return riPerfDigest(out)
}

func TestRIPerfEquivalence(t *testing.T) {
	for _, style := range []string{"responses", "chat"} {
		s := riPerfNew(style, 36, 4, 30000, 7)
		cache := newRIParseCache()
		for i := 0; i < s.requests(); i++ {
			body := s.body(i)
			want, got := parseRIContext(body), fastRIContext(body, cache)
			if len(want) != len(got) {
				t.Fatalf("%s request %d: %d blocks without cache, %d with", style, i, len(want), len(got))
			}
			for k := range want {
				// A cache hit on an attachment drops Raw; every other field must match.
				want[k].Raw, got[k].Raw = "", ""
				if !reflect.DeepEqual(want[k], got[k]) {
					t.Fatalf("%s request %d block %d differs between cached and uncached parse", style, i, k)
				}
			}
		}
		base := riPerfOracle(s, nil, 1<<30)
		if got := riPerfOracle(s, newRIParseCache(), 16); got != base {
			t.Fatalf("%s: cached parse with intermediate queries changed the result", style)
		}
		if got := riPerfOracle(s, newRIParseCache(), 4); got != base {
			t.Fatalf("%s: batch size changed the result", style)
		}
	}
}

func riPerfEnabled(t testing.TB) {
	if os.Getenv("RI_PERF") != "1" {
		t.Skip("set RI_PERF=1 to run the attribution performance report")
	}
}

func riPerfOutDir(t testing.TB) string {
	dir := os.Getenv("RI_PERF_OUT")
	if dir == "" {
		dir = filepath.Join("..", "..", "..", "tmp", "perf")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func riPerfSessionFor(t testing.TB) *riPerfSession {
	style := os.Getenv("RI_PERF_STYLE")
	if style == "" {
		style = "responses"
	}
	return riPerfNew(style, 818, 40, 650000, 20260501)
}

func riPerfMedianDur(v []time.Duration) time.Duration {
	slices.Sort(v)
	return v[len(v)/2]
}

func riPerfTime(runs int, f func()) time.Duration {
	d := make([]time.Duration, runs)
	for i := range d {
		t := time.Now()
		f()
		d[i] = time.Since(t)
	}
	return riPerfMedianDur(d)
}

func riPerfAssembleInput(body []byte) (requestBodyManifest, []*ent.RequestBodyChunkRef) {
	prepared := PrepareChunkedRequestBody(body)
	var m requestBodyManifest
	_ = json.Unmarshal(prepared.Manifest, &m)
	refs := make([]*ent.RequestBodyChunkRef, len(prepared.chunks))
	for i, c := range prepared.chunks {
		refs[i] = &ent.RequestBodyChunkRef{Position: i, Edges: ent.RequestBodyChunkRefEdges{Chunk: &ent.RequestBodyChunk{Data: c, Hash: requestBodyHash(c)}}}
	}
	return m, refs
}

func riPerfCommonPrefix(a, b []byte) int {
	n, i := min(len(a), len(b)), 0
	for i+4096 <= n && bytes.Equal(a[i:i+4096], b[i:i+4096]) {
		i += 4096
	}
	for i < n && a[i] == b[i] {
		i++
	}
	return i
}

// TestRIPerfReport writes tmp/perf/queries.csv (one row per query, as the UI drives it), requests.csv (one row per
// request, median of RI_PERF_RUNS runs) and samples.csv (component costs at sampled requests).
func TestRIPerfReport(t *testing.T) {
	riPerfEnabled(t)
	dir := riPerfOutDir(t)
	s := riPerfSessionFor(t)
	n := s.requests()
	rounds := s.round[n-1] + 1
	t.Logf("style=%s requests=%d rounds=%d items=%d first_body=%d last_body=%d", s.style, n, rounds, len(s.items), s.size[0], s.size[n-1])
	runs := 3
	if v := os.Getenv("RI_PERF_RUNS"); v != "" {
		fmt.Sscan(v, &runs)
	}

	// 1. Query-structured replay: what the CPU part of 52 TokenAttribution calls costs.
	var q strings.Builder
	q.WriteString("query,done,body_mb,parse_ms,add_ms,prefix_ms,result_ms,facts_json_kb,new_texts,blocks_last\n")
	var perRun [][]riPerfRow
	var totalParse, totalAdd, totalFixed time.Duration
	for run := 0; run < runs; run++ {
		runtime.GC()
		cache := newRIParseCache()
		e := newRIAttributionEngine()
		e.setSession(true)
		var rows []riPerfRow
		done := 0
		for query := 1; done < n; query++ {
			t0 := time.Now()
			_ = riAttributionPrefix(s.acalls[:done])
			prefix := time.Since(t0)
			var parse, add time.Duration
			var bytesSum, newTexts, lastBlocks int
			end := min(done+riAttributionBatch, n)
			for ; done < end; done++ {
				body := s.body(done)
				before := riPerfCacheEntries(cache)
				a := time.Now()
				blocks := fastRIContext(body, cache)
				b := time.Now()
				e.add(s.calls[done], s.acalls[done].round, s.acalls[done].step, blocks, true)
				c := time.Now()
				parse += b.Sub(a)
				add += c.Sub(b)
				bytesSum += len(body)
				newTexts += riPerfCacheEntries(cache) - before
				lastBlocks = len(blocks)
				raw := 0
				for k := range blocks {
					raw += riRawTokens(&blocks[k])
				}
				rows = append(rows, riPerfRow{done, s.upto[done], len(blocks), len(body), raw, b.Sub(a), c.Sub(b), riPerfCacheEntries(cache) - before})
			}
			t1 := time.Now()
			out := riPerfFinish(e, done, n, rounds)
			result := time.Since(t1)
			totalParse += parse
			totalAdd += add
			totalFixed += prefix + result
			if run == runs-1 {
				fmt.Fprintf(&q, "%d,%d,%.2f,%.1f,%.1f,%.2f,%.1f,%.1f,%d,%d\n", query, done, float64(bytesSum)/1e6, riPerfMS(parse), riPerfMS(add), riPerfMS(prefix), riPerfMS(result), float64(len(out.Facts))/1024, newTexts, lastBlocks)
			}
		}
		perRun = append(perRun, rows)
	}
	t.Logf("CPU totals per replay (mean of %d runs): parse=%.1fs add=%.1fs prefix+result+facts=%.2fs", runs, totalParse.Seconds()/float64(runs), totalAdd.Seconds()/float64(runs), totalFixed.Seconds()/float64(runs))
	riPerfWrite(t, filepath.Join(dir, "queries.csv"), q.String())

	var r strings.Builder
	r.WriteString("index,items,blocks,body_bytes,raw_tokens,parse_us,add_us,new_texts,prefix_reuse\n")
	var prev []byte
	for i := 0; i < n; i++ {
		var parse, add []time.Duration
		for _, rows := range perRun {
			parse, add = append(parse, rows[i].Parse), append(add, rows[i].Add)
		}
		row := perRun[0][i]
		body := s.body(i)
		reuse := 0.0
		if prev != nil {
			reuse = float64(riPerfCommonPrefix(prev, body)) / float64(len(body))
		}
		prev = body
		fmt.Fprintf(&r, "%d,%d,%d,%d,%d,%d,%d,%d,%.4f\n", i, row.Items, row.Blocks, row.BodyBytes, row.Tokens, riPerfMedianDur(parse).Microseconds(), riPerfMedianDur(add).Microseconds(), row.NewTexts, reuse)
	}
	riPerfWrite(t, filepath.Join(dir, "requests.csv"), r.String())

	// 2. Component costs at sampled requests, each measured in isolation on the same body.
	var c strings.Builder
	c.WriteString("index,body_mb,blocks,assemble_ms,chunks,valid_ms,sha256_ms,parse_cold_nocache_ms,parse_warm_ms,parse_tail_only_ms,digest_all_blocks_ms,calibrate_ms,add_ms,parse_alloc_mb,warm_new_texts_cap\n")
	warm := newRIParseCache()
	live := newRIAttributionEngine()
	live.setSession(true)
	for i := 0; i < n; i++ {
		body := s.body(i)
		if i%100 != 0 && i != n-1 {
			live.add(s.calls[i], s.acalls[i].round, s.acalls[i].step, fastRIContext(body, warm), true)
			continue
		}
		blocks := fastRIContext(body, warm) // warm: all earlier requests were parsed through the same cache
		m, refs := riPerfAssembleInput(body)
		assemble := riPerfTime(5, func() { _, _ = assembleRequestBody(m, refs) })
		valid := riPerfTime(5, func() { gjson.ValidBytes(body) })
		shaT := riPerfTime(5, func() { sha256.Sum256(body) })
		cold := riPerfTime(3, func() { fastRIContext(body, nil) })
		warmT := riPerfTime(5, func() { fastRIContext(body, warm) })
		tailBody := s.bodyRange(max(0, s.upto[i]-3), s.upto[i])
		tail := riPerfTime(5, func() { fastRIContext(tailBody, nil) })
		digest := riPerfTime(5, func() {
			for k := range blocks {
				riAttributionDigest(&blocks[k])
			}
		})
		calibrate := riPerfTime(5, func() { riCalibrate(blocks, int(s.calls[i].usage.PromptTokens)) })
		// The live engine has seen requests 0..i-1; a repeated add of request i costs about the same as the first one.
		addT := riPerfTime(3, func() { live.add(s.calls[i], s.acalls[i].round, s.acalls[i].step, blocks, true) })
		var m0, m1 runtime.MemStats
		runtime.ReadMemStats(&m0)
		fastRIContext(body, warm)
		runtime.ReadMemStats(&m1)
		live.add(s.calls[i], s.acalls[i].round, s.acalls[i].step, blocks, true)
		fmt.Fprintf(&c, "%d,%.2f,%d,%.2f,%d,%.2f,%.2f,%.2f,%.2f,%.2f,%.2f,%.3f,%.2f,%.1f,%d\n", i, float64(len(body))/1e6, len(blocks), riPerfMS(assemble), len(refs), riPerfMS(valid), riPerfMS(shaT), riPerfMS(cold), riPerfMS(warmT), riPerfMS(tail), riPerfMS(digest), riPerfMS(calibrate), riPerfMS(addT), float64(m1.TotalAlloc-m0.TotalAlloc)/1e6, riMaxTextEntries)
	}
	riPerfWrite(t, filepath.Join(dir, "samples.csv"), c.String())
	t.Logf("distinct texts in the warm cache at the end: %d of %d allowed", riPerfCacheEntries(warm), riMaxTextEntries)
	warm.mu.RLock()
	t.Logf("media cache entries: attachments=%d (cap %d) toolAttachments=%d timings=%d", len(warm.attachments), riMaxMediaEntries, len(warm.toolAttachments), len(warm.timings))
	warm.mu.RUnlock()
}

func riPerfMS(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func riPerfWrite(t testing.TB, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestRIPerfParallel measures how far parsing a batch of 16 requests scales across goroutines.
func TestRIPerfParallel(t *testing.T) {
	riPerfEnabled(t)
	s := riPerfSessionFor(t)
	cache := newRIParseCache()
	bodies := make([][]byte, 0, 16)
	at := 700
	for i := 0; i < at; i++ {
		fastRIContext(s.body(i), cache) // warm like a running job
	}
	for i := at; i < at+16; i++ {
		bodies = append(bodies, s.body(i))
	}
	var out strings.Builder
	out.WriteString("workers,parse16_ms,speedup\n")
	var base time.Duration
	for _, workers := range []int{1, 2, 4, 6, 8, 12} {
		d := riPerfTime(5, func() {
			var wg sync.WaitGroup
			sem := make(chan struct{}, workers)
			for _, body := range bodies {
				wg.Add(1)
				sem <- struct{}{}
				go func() {
					defer wg.Done()
					defer func() { <-sem }()
					fastRIContext(body, cache)
				}()
			}
			wg.Wait()
		})
		if workers == 1 {
			base = d
		}
		fmt.Fprintf(&out, "%d,%.1f,%.2f\n", workers, riPerfMS(d), float64(base)/float64(d))
	}
	riPerfWrite(t, filepath.Join(riPerfOutDir(t), "parallel.csv"), out.String())
	t.Log("\n" + out.String())
}

// TestRIPerfCacheThrash measures what the 4096-entry text cap and 256-entry media cap cost on a long session.
func TestRIPerfCacheThrash(t *testing.T) {
	riPerfEnabled(t)
	s := riPerfNew("responses", 2600, 80, 650000, 11)
	cache := newRIParseCache()
	var out strings.Builder
	out.WriteString("index,parse_ms,text_entries,attachment_entries\n")
	for i := 0; i < s.requests(); i++ {
		body := s.body(i)
		t0 := time.Now()
		fastRIContext(body, cache)
		d := time.Since(t0)
		if i%25 == 0 {
			cache.mu.RLock()
			fmt.Fprintf(&out, "%d,%.1f,%d,%d\n", i, riPerfMS(d), len(cache.textStats), len(cache.attachments))
			cache.mu.RUnlock()
		}
	}
	riPerfWrite(t, filepath.Join(riPerfOutDir(t), "thrash.csv"), out.String())
}

// TestRIPerfPrefixProperty checks the premise of any incremental parser: on an append-only history the blocks of
// request i-1 are exactly the leading blocks of request i. It fails (and says where) as soon as a request rewrites
// an earlier item, which is the case an incremental implementation must detect and fall back from.
func TestRIPerfPrefixProperty(t *testing.T) {
	for _, style := range []string{"responses", "chat"} {
		s := riPerfNew(style, 30, 3, 30000, 3)
		var prev []riBlock
		for i := 0; i < s.requests(); i++ {
			blocks := fastRIContext(s.body(i), nil)
			if i > 0 {
				if len(blocks) < len(prev) {
					t.Fatalf("%s request %d has fewer blocks than request %d", style, i, i-1)
				}
				for k := range prev {
					a, b := prev[k], blocks[k]
					a.Raw, b.Raw = "", ""
					if !reflect.DeepEqual(a, b) {
						t.Fatalf("%s request %d: block %d differs from the previous request", style, i, k)
					}
				}
			}
			prev = blocks
		}
	}
}

// BenchmarkRIPerfTail is the parse cost an incremental parser could not avoid: the envelope (instructions and
// tool definitions) plus the three newest items, with a warm cache.
func BenchmarkRIPerfTail(b *testing.B) {
	riPerfEnabled(b)
	s := riPerfSessionFor(b)
	for _, at := range []int{0, 400, 817} {
		cache := newRIParseCache()
		for i := max(0, at-1); i <= at; i++ { // the previous request leaves the cache as a running job would
			fastRIContext(s.body(i), cache)
		}
		tail := s.bodyRange(max(0, s.upto[at]-3), s.upto[at])
		b.Run(fmt.Sprintf("req%03d", at), func(b *testing.B) {
			b.SetBytes(int64(len(tail)))
			for i := 0; i < b.N; i++ {
				fastRIContext(tail, cache)
			}
		})
	}
}

func BenchmarkRIPerfSession(b *testing.B) {
	riPerfEnabled(b)
	s := riPerfSessionFor(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.run(s.requests(), newRIParseCache(), true)
	}
}

func BenchmarkRIPerfParse(b *testing.B) {
	riPerfEnabled(b)
	s := riPerfSessionFor(b)
	for _, at := range []int{0, 100, 200, 400, 600, 817} {
		cache := newRIParseCache()
		for i := max(0, at-1); i <= at; i++ { // the previous request leaves the cache as a running job would
			fastRIContext(s.body(i), cache)
		}
		body := s.body(at)
		b.Run(fmt.Sprintf("warm/req%03d", at), func(b *testing.B) {
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				fastRIContext(body, cache)
			}
		})
		b.Run(fmt.Sprintf("nocache/req%03d", at), func(b *testing.B) {
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				fastRIContext(body, nil)
			}
		})
	}
}

func BenchmarkRIPerfAdd(b *testing.B) {
	riPerfEnabled(b)
	s := riPerfSessionFor(b)
	cache := newRIParseCache()
	for _, at := range []int{0, 200, 400, 817} {
		e := newRIAttributionEngine()
		e.setSession(true)
		var blocks []riBlock
		for i := max(0, at-1); i <= at; i++ { // the previous request leaves the cache as a running job would
			blocks = fastRIContext(s.body(i), cache)
			if i < at {
				e.add(s.calls[i], s.acalls[i].round, s.acalls[i].step, blocks, true)
			}
		}
		b.Run(fmt.Sprintf("req%03d", at), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				e.add(s.calls[at], s.acalls[at].round, s.acalls[at].step, blocks, true)
			}
		})
	}
}

func BenchmarkRIPerfPrimitives(b *testing.B) {
	riPerfEnabled(b)
	g := &riPerfGen{rng: rand.New(rand.NewPCG(1, 2))}
	text := g.text(1 << 20)
	body := []byte(`{"input":[{"type":"function_call_output","call_id":"a","output":` + riPerfQuote(text) + `}]}`)
	b.Run("sha256", func(b *testing.B) {
		b.SetBytes(int64(len(body)))
		for i := 0; i < b.N; i++ {
			sha256.Sum256(body)
		}
	})
	b.Run("riParseDigest", func(b *testing.B) {
		b.SetBytes(int64(len(text)))
		for i := 0; i < b.N; i++ {
			riParseDigest(text)
		}
	})
	b.Run("gjson.ValidBytes", func(b *testing.B) {
		b.SetBytes(int64(len(body)))
		for i := 0; i < b.N; i++ {
			gjson.ValidBytes(body)
		}
	})
	b.Run("gjson.Valid(text)", func(b *testing.B) {
		b.SetBytes(int64(len(text)))
		for i := 0; i < b.N; i++ {
			gjson.Valid(text)
		}
	})
	b.Run("gjson.Get(role)", func(b *testing.B) {
		b.SetBytes(int64(len(body)))
		item := gjson.GetBytes(body, "input.0")
		for i := 0; i < b.N; i++ {
			item.Get("role")
		}
	})
	b.Run("riBinaryText(miss)", func(b *testing.B) {
		b.SetBytes(int64(len(text)))
		for i := 0; i < b.N; i++ {
			riBinaryText(text)
		}
	})
	b.Run("riOpaqueContent+Private(miss)", func(b *testing.B) {
		b.SetBytes(int64(len(text)))
		for i := 0; i < b.N; i++ {
			riOpaqueContent.MatchString(text)
			riPrivateEnvelope.MatchString(text)
		}
	})
	b.Run("riUTF16Length", func(b *testing.B) {
		b.SetBytes(int64(len(text)))
		for i := 0; i < b.N; i++ {
			riUTF16Length(text)
		}
	})
	b.Run("riSplitMessage(<tag>)", func(b *testing.B) {
		withTag := "<environment_context>x</environment_context>\n" + text[:200000] + "\n<system-reminder>" + text[:500] + "</system-reminder>"
		b.SetBytes(int64(len(withTag)))
		for i := 0; i < b.N; i++ {
			riSplitMessage(riMessageOrigin{kind: "user", evidence: "message"}, withTag)
		}
	})
	b.Run("riAttributionDigest", func(b *testing.B) {
		blk := riBlock{Kind: "tool_result", Text: text, Name: "read", CallID: "x"}
		b.SetBytes(int64(len(text)))
		for i := 0; i < b.N; i++ {
			riAttributionDigest(&blk)
		}
	})
	b.Run("riFingerprint", func(b *testing.B) {
		b.SetBytes(int64(len(text)))
		for i := 0; i < b.N; i++ {
			riFingerprint(text)
		}
	})
}

// riPerfBatchTiming splits one parseContextBatch call into database/storage time and CPU time.
type riPerfBatchTiming struct {
	Rows, Refs, Assemble, Parse time.Duration
	Bytes, Chunks               int
}

// riPerfTimedBatch repeats parseContextBatch step by step with timers. Call it from an isolated PG replay test
// (build tag ri_local_replay) to measure the part this file cannot: the row query, the chunk reference query
// with its eager chunk load (Rows+Refs), the checksum/assembly (Assemble) and the parser (Parse).
// It must stay in step with parseContextBatch; it is not used by production code.
func (s *RoundInsightService) riPerfTimedBatch(ctx context.Context, client *ent.Client, project int, ids []int, parser *riParseCache) (riPerfBatchTiming, error) {
	var tm riPerfBatchTiming
	t0 := time.Now()
	rows, err := client.Request.Query().Where(request.IDIn(ids...), request.ProjectIDEQ(project)).Select(request.FieldID, request.FieldProjectID, request.FieldUpdatedAt, request.FieldRequestBody, request.FieldRequestBodyChunked, request.FieldDataStorageID).Order(ent.Asc(request.FieldID)).All(ctx)
	tm.Rows = time.Since(t0)
	if err != nil {
		return tm, err
	}
	manifests := make(map[int]requestBodyManifest)
	for _, r := range rows {
		var m requestBodyManifest
		if r.RequestBodyChunked && json.Unmarshal(r.RequestBody, &m) == nil && m.Version == 1 {
			manifests[r.ID] = m
		}
	}
	t0 = time.Now()
	refs, err := visibleTurnChunks(ctx, client, rows, project)
	tm.Refs = time.Since(t0)
	if err != nil {
		return tm, err
	}
	for _, r := range rows {
		var body []byte
		t0 = time.Now()
		if r.RequestBodyChunked {
			body, err = assembleRequestBody(manifests[r.ID], refs[r.ID])
			tm.Chunks += len(refs[r.ID])
		} else {
			body, err = s.requestService.LoadRequestBody(ctx, r)
		}
		tm.Assemble += time.Since(t0)
		if err != nil {
			continue
		}
		tm.Bytes += len(body)
		t0 = time.Now()
		fastRIContext(body, parser)
		tm.Parse += time.Since(t0)
	}
	return tm, nil
}
