// 职责: 验证跨轮重复携带、两级校准、资源关联、费用范围、隐私和有界聚合。
// 关联文件:
//   internal/server/biz/ri_attribution_engine.go
//   internal/server/biz/ri_attribution_engine_weights.go
//   internal/server/biz/ri_context_parse.go
//   frontend/src/features/round-insights/data/attribution.test.mjs

package biz

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/objects"
)

func riEngineRow(t *testing.T, out *RoundAttribution, dim, key string) *RoundAttributionRow {
	t.Helper()
	for _, r := range out.Rows {
		if r.Dimension != dim {
			continue
		}
		if dim == "category" || dim == "detail" {
			if r.Kind == key {
				return r
			}
		} else if r.Name == key {
			return r
		}
	}
	t.Fatalf("missing %s row %q", dim, key)
	return nil
}

func riEngineCall(tokens int64) *riCall {
	return &riCall{usage: &ent.UsageLog{PromptTokens: tokens}}
}

func TestRIAttributionEngineCalibration(t *testing.T) {
	// These fixtures are shared numerically with the browser's DSH image tests.
	for _, tc := range [][3]int{{1, 1, 184}, {128, 256, 211}, {1536, 960, 876}, {960, 1536, 890}, {4032, 3024, 1001}, {1, 999999, 1024}, {999999, 1, 1024}} {
		for _, size := range []int{1, 3000000} {
			require.Equal(t, tc[2]+4, riRawTokens(&riBlock{Kind: "image", Width: tc[0], Height: tc[1], Bytes: size, TextEstimate: size}))
		}
	}
	for _, kind := range []string{"image", "audio", "file", "video", "opaque", "other"} {
		require.Zero(t, riRawTokens(&riBlock{Kind: kind, Bytes: 3000000, TextEstimate: 400}))
	}
	blocks := []riBlock{{Kind: "tool_result", TextEstimate: 120}, {Kind: "image", Action: "tool_attachment", Width: 1536, Height: 960}, {Kind: "summary", TextEstimate: 1000}}
	parts, raw := riCalibrate(blocks, 500)
	require.Equal(t, 2000, raw)
	require.Equal(t, []riShare{{riCatResults, 120, 30}, {riCatResults, 880, 220}, {riCatInjected, 1000, 250}}, parts)
	for _, usage := range []int{0, 1, 7, 16, 3000, 580961, 620433} {
		many := make([]riBlock, 2000)
		for i := range many {
			many[i] = riBlock{Kind: []string{"tool_call", "tool_result"}[i%2], TextEstimate: 1}
		}
		parts, _ := riCalibrate(many, usage)
		sums := [2]int{}
		for i, p := range parts {
			sums[i%2] += p.tokens
		}
		require.Equal(t, [2]int{(usage + 1) / 2, usage / 2}, sums)
	}
}

func TestRIAttributionEngineIdentity(t *testing.T) {
	e := newRIAttributionEngine()
	a, b := traceGUID(10), traceGUID(11)
	first := []riBlock{{Kind: "user", Text: "hello", TextEstimate: 20}, {Kind: "user", Text: "hello", TextEstimate: 20}}
	e.add(riEngineCall(100), a, 1, first, false)
	prior := e.result()
	first[0].Bytes = 500
	first[0].TextEstimate = 5
	e.add(riEngineCall(100), b, 1, first[:1], false)
	e.add(riEngineCall(150), b, 2, append(first, first[1]), false)
	got := e.result()
	require.Equal(t, 100, prior.First)
	require.Zero(t, prior.Repeated)
	require.Equal(t, 167, got.First)
	require.Equal(t, 183, got.Repeated)
	require.Equal(t, 350, got.CoveredInput)
	require.Equal(t, 90, got.Raw)
	r := riEngineRow(t, got, "category", "user")
	require.Equal(t, 3, r.Occurrences)
	require.Equal(t, a, r.RoundID)
	require.Equal(t, 1, r.Step)
	require.Equal(t, 1, prior.Rows[0].Occurrences)
}

func TestRIAttributionEngineTools(t *testing.T) {
	const defs = `{"tools":[{"type":"function","function":{"name":"mcp__files__read_file"}},{"type":"function","name":"mcp.files.write"},{"name":"read"},{"name":"skill"},{"type":"mcp","server_label":"unused","server_url":"https://private.invalid/auth"}],"input":[`
	const invocation = `{"type":"function_call","call_id":"A-private","name":"mcp.files.read_file","arguments":"{\"path\":\"/private/ledger.csv\"}"},{"type":"function_call_output","call_id":"A-private","output":"alpha"}`
	const skill = `{"type":"function_call","call_id":"B-private","name":"skill","arguments":"{\"name\":\"reports\"}"},{"type":"function_call_output","call_id":"B-private","output":"# PRIVATE GUIDE"}`
	first := parseRIContext([]byte(defs + `{"role":"user","content":"private prompt"}]}`))
	second := parseRIContext([]byte(defs + invocation + `,` + strings.ReplaceAll(invocation, "A-private", "C-private") + `,` + skill + `]}`))
	e := newRIAttributionEngine()
	e.add(riEngineCall(100), traceGUID(1), 1, first, true)
	e.add(riEngineCall(3000), traceGUID(1), 2, second, true)
	e.add(riEngineCall(3000), traceGUID(2), 1, second, true)
	got := e.result()
	service := riEngineRow(t, got, "mcp", "files")
	require.Equal(t, 2, service.Tools)
	require.Equal(t, 2, service.Calls)
	require.Equal(t, 3, service.Occurrences)
	require.Equal(t, traceGUID(1), service.RoundID)
	require.Equal(t, 2, service.Step)
	require.Equal(t, 6, service.Position)
	require.False(t, service.Unused)
	require.Equal(t, service.First+service.Repeated, service.Arguments+service.Results+service.Definitions)
	require.True(t, riEngineRow(t, got, "mcp", "unused").Unused)
	require.True(t, riEngineRow(t, got, "tool", "mcp__files__write").Unused)
	require.True(t, riEngineRow(t, got, "tool", "read").Unused)
	tool := riEngineRow(t, got, "tool", "mcp__files__read_file")
	file := riEngineRow(t, got, "file", "ledger.csv")
	require.Equal(t, 2, tool.Calls)
	require.Equal(t, 2, file.Calls)
	require.Equal(t, tool.Results, file.Results)
	require.Equal(t, tool.Arguments, file.Arguments)
	require.Equal(t, file.First, file.Repeated)
	require.Equal(t, 2, file.Occurrences)
	require.Positive(t, file.Results)
	r := riEngineRow(t, got, "skill", "reports")
	require.Equal(t, 1, r.Calls)
	require.Equal(t, 1, riEngineRow(t, got, "tool", "skill").Calls)
	require.Positive(t, r.Arguments)
	require.Positive(t, r.Results)
	require.Equal(t, r.Results, riEngineRow(t, got, "category", "skill").Results)
	require.Equal(t, got.CoveredInput, got.First+got.Repeated)
	restricted := newRIAttributionEngine()
	restricted.add(riEngineCall(2000), traceGUID(1), 1, second, false)
	for _, out := range []*RoundAttribution{got, restricted.result()} {
		encoded, err := json.Marshal(out)
		require.NoError(t, err)
		for _, secret := range []string{"private", "alpha", "PRIVATE GUIDE", "/private/", "server_url"} {
			require.NotContains(t, string(encoded), secret)
		}
		if out != got {
			require.NotContains(t, string(encoded), "ledger.csv")
		}
	}
}

func TestRIAttributionEngineCostAndCoverage(t *testing.T) {
	a := traceGUID(1)
	blocks := []riBlock{{Kind: "system", Text: "a", TextEstimate: 10}, {Kind: "user", Text: "b", TextEstimate: 30}}
	items := []objects.CostItem{
		{ItemCode: objects.PriceItemCodeUsage, Quantity: 30, Subtotal: decimal.NewFromFloat(0.6)},
		{ItemCode: objects.PriceItemCodePromptCachedToken, Quantity: 50, Subtotal: decimal.NewFromFloat(0.1)},
		{ItemCode: objects.PriceItemCodeWriteCachedTokens, Quantity: 10, Subtotal: decimal.NewFromFloat(0.2)},
		{ItemCode: objects.PriceItemCodeWriteCachedTokens, Quantity: 10, Subtotal: decimal.NewFromFloat(0.3)},
		{ItemCode: objects.PriceItemCodeCompletion, Quantity: 8, Subtotal: decimal.NewFromFloat(0.5)},
	}
	good := &riCall{usage: &ent.UsageLog{PromptTokens: 100, PromptCachedTokens: 50, CompletionTokens: 8, CostItems: items, TotalCost: new(1.7)}}
	e := newRIAttributionEngine()
	e.add(good, a, 1, blocks, false)
	snap := e.result()
	require.InDelta(t, 1.2, *snap.InputCost, 1e-12)
	require.InDelta(t, 0.3, *riEngineRow(t, snap, "category", "system").Cost, 1e-12)
	require.InDelta(t, 0.9, *riEngineRow(t, snap, "category", "user").Cost, 1e-12)
	e.add(good, a, 2, blocks[:1], false)
	e.add(good, a, 3, nil, false)
	e.add(&riCall{}, a, 4, blocks, false)
	e.add(riEngineCall(1), a, 5, []riBlock{{Kind: "opaque", Bytes: 500}}, false)
	v := e.result()
	require.Equal(t, 4, v.Measured)
	require.Equal(t, 2, v.Covered)
	require.Equal(t, 2, v.Priced)
	require.Equal(t, 3, v.Costed)
	require.Equal(t, 301, v.Input)
	require.Equal(t, 150, v.Cached)
	require.Equal(t, 24, v.Output)
	require.Equal(t, 200, v.CoveredInput)
	require.Equal(t, 100, v.First)
	require.Equal(t, 100, v.Repeated)
	require.InDelta(t, 2.4, *v.InputCost, 1e-12)
	require.InDelta(t, 5.1, *v.TotalCost, 1e-12)
	require.InDelta(t, 1.5, *riEngineRow(t, v, "category", "system").Cost, 1e-12)
	require.InDelta(t, 1.2, *snap.InputCost, 1e-12)
	require.InDelta(t, 1.7, *snap.TotalCost, 1e-12)
	require.InDelta(t, 0.3, *riEngineRow(t, snap, "category", "system").Cost, 1e-12)
	*snap.TotalCost = 99
	*riEngineRow(t, snap, "category", "system").Cost = 99
	require.Equal(t, v, e.result())
	for _, invalid := range [][]objects.CostItem{nil, items[4:], items[:3], append(items, items[0]), {{ItemCode: objects.PriceItemCodeUsage, Quantity: 100, Subtotal: decimal.NewFromInt(-1)}}} {
		bad := newRIAttributionEngine()
		bad.add(&riCall{usage: &ent.UsageLog{PromptTokens: 100, CostItems: invalid, TotalCost: new(math.NaN())}}, a, 1, blocks, true)
		r := bad.result()
		require.Nil(t, r.InputCost)
		require.Nil(t, r.TotalCost)
		require.Nil(t, r.Rows[0].Cost)
		require.Zero(t, r.Priced)
	}
	free := newRIAttributionEngine()
	free.add(&riCall{usage: &ent.UsageLog{CostItems: []objects.CostItem{{ItemCode: objects.PriceItemCodeUsage}}, TotalCost: new(0.0)}}, a, 1, blocks, true)
	r := free.result()
	require.Equal(t, 1, r.Covered)
	require.Equal(t, 1, r.Priced)
	require.Zero(t, *r.InputCost)
	require.Zero(t, *r.Rows[0].Cost)
}

func TestRIAttributionEngineUncertain(t *testing.T) {
	defs := parseRIContext([]byte(`{"tools":[{"name":"load"},{"name":"mcp__hub__list"}]}`))
	for _, tc := range []struct {
		body              string
		unused, unusedMCP bool
	}{
		{`{"input":"hello"}`, true, true},
		{`{"input":[{"type":"function_call","name":"load","arguments":"{}"}]}`, false, true},
		{`{"input":[{"type":"mcp_call","name":"list"}]}`, true, false},
		{`{"input":[{"type":"mcp_call","name":"password","server_label":"hub"}]}`, true, false},
		{`{"input":[{"type":"function_call_output","name":"load","output":"done"}]}`, false, true},
		{`{"input":[{"type":"function_call","name":"bad name"}]}`, false, false},
		{`{"input":[{"type":"unsupported_call"}]}`, false, false},
		{`{}`, false, false},
	} {
		e := newRIAttributionEngine()
		e.add(riEngineCall(100), traceGUID(1), 1, defs, false)
		e.add(&riCall{}, traceGUID(1), 2, parseRIContext([]byte(tc.body)), false)
		v := e.result()
		require.Equal(t, 1, v.Measured)
		require.Equal(t, 1, v.Covered)
		require.Equal(t, tc.unused, riEngineRow(t, v, "tool", "load").Unused, tc.body)
		require.Equal(t, tc.unusedMCP, riEngineRow(t, v, "mcp", "hub").Unused, tc.body)
	}
}

func TestRIAttributionEngineLimits(t *testing.T) {
	e := newRIAttributionEngine()
	var blocks []riBlock
	for i := 0; i < riMaxAttributionBuckets+1; i++ {
		name := fmt.Sprintf("tool_%d", i)
		blocks = append(blocks, riBlock{Kind: "tool_definition", Name: name, TextEstimate: 1, tool: riToolOrigin{name: name}})
	}
	e.add(riEngineCall(5000), traceGUID(1), 1, blocks, true)
	v := e.result()
	require.True(t, v.Truncated)
	require.Len(t, e.buckets["tool"], riMaxAttributionBuckets)
	require.Len(t, v.Rows, riMaxAttributionRows+2)
	for _, row := range v.Rows {
		require.False(t, row.Unused)
	}
	require.Equal(t, v, e.result())
	e.add(riEngineCall(1), traceGUID(1), 2, make([]riBlock, riMaxAttributionIDs), true)
	require.Equal(t, 5000, e.result().CoveredInput)
	require.Equal(t, 5001, e.result().Input)
	require.True(t, e.exhausted)
}
