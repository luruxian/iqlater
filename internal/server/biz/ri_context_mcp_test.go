// 职责: 验证按需 MCP 命名空间的定义、调用、回传、重复计量与隔离边界。
// 关联文件:
//   internal/server/biz/ri_context_mcp.go
//   internal/server/biz/ri_context_parse.go
//   internal/server/biz/ri_attribution_engine.go

package biz

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRIContextMCPToolLabels(t *testing.T) {
	for _, tc := range []struct{ name, label string }{
		{"read", "harness_tool"}, {"skill", "skill_loader"}, {"subagent_fork", "agent_tool"}, {"custom", "tool"}, {"list_mcp_resources", "tool"},
	} {
		origin := riToolOrigin{name: tc.name}
		require.Equal(t, tc.label, riToolKind(origin, true))
		require.Equal(t, "tool", riToolKind(origin, false))
		origin.mcp = true
		require.Equal(t, "mcp_tool", riToolKind(origin, true))
	}
}

func TestRIContextMCPNamespace(t *testing.T) {
	const schema = `{"type":"namespace","name":"mcp__demo_tools","description":"清单","tools":[{"type":"function","name":"query"},{"type":"function","name":"list"}]}`
	const call = `{"type":"function_call","call_id":"id-1","namespace":"mcp__demo_tools","name":"query","arguments":"{}"}`
	const result = `{"type":"function_call_output","call_id":"id-1","output":"reply"}`
	const item = `{"type":"additional_tools","tools":[` + schema + `]}`
	src := []byte(`{"input":[` + item + `,` + call + `,` + result + `]}`)
	blocks := parseRIContext(src)
	require.Len(t, blocks, 4)
	require.Equal(t, []string{"mcp_definition", "mcp_definition", "mcp_call", "mcp_result"}, []string{blocks[0].Kind, blocks[1].Kind, blocks[2].Kind, blocks[3].Kind})
	require.Equal(t, len(item), blocks[0].Bytes+blocks[1].Bytes)
	require.Equal(t, len(schema), blocks[0].TextBytes+blocks[1].TextBytes)
	require.Equal(t, riTokens(riUTF16Length(schema)+2)+riBlockTokens, blocks[0].TextEstimate+blocks[1].TextEstimate)
	for _, i := range []int{0, 2, 3} {
		require.Equal(t, "mcp__demo_tools__query", blocks[i].Name)
		require.Equal(t, blocks[0].tool, blocks[i].tool)
	}
	cache := newRIParseCache()
	e := newRIAttributionEngine()
	for i := 1; i <= 3; i++ {
		parsed := fastRIContext(src, cache)
		require.Equal(t, blocks, parsed)
		e.add(riEngineCall(300), traceGUID(i), 1, parsed, true)
	}
	out := e.result()
	service := riEngineRow(t, out, "mcp", "demo_tools")
	require.Equal(t, 2, service.Tools)
	require.Equal(t, 1, service.Calls)
	require.Equal(t, 3, service.Occurrences)
	require.Equal(t, 300, service.First)
	require.Equal(t, 600, service.Repeated)
	require.Equal(t, 900, service.Definitions+service.Arguments+service.Results)
	require.Positive(t, service.Results)
	require.False(t, service.Unused)
	require.True(t, riEngineRow(t, out, "tool", "mcp__demo_tools__list").Unused)
	used := riEngineRow(t, out, "tool", "mcp__demo_tools__query")
	require.Equal(t, "mcp_tool", used.Kind)
	require.False(t, used.Unused)
	for _, key := range []string{"tools", "additional_tools"} {
		defs := parseRIContext([]byte(`{"` + key + `":[` + schema + `]}`))
		require.Len(t, defs, 2)
		require.Equal(t, blocks[0].tool, defs[0].tool)
	}
}

func TestRIContextMCPNamespaceScope(t *testing.T) {
	const input = `{"tools":[{"type":"namespace","name":"mcp__one","tools":[{"name":"read"}]},{"type":"namespace","name":"mcp__two","tools":[{"name":"read"}]},{"type":"function","name":"read"}],"input":[{"type":"function_call","name":"read","namespace":"mcp__one","call_id":"a"},{"type":"function_call","name":"read","namespace":"mcp.two","call_id":"b"},{"type":"function_call","name":"read","namespace":"functions","call_id":"c"},{"type":"function_call_output","call_id":"b","output":"B"},{"type":"function_call_output","call_id":"a","output":"A"},{"type":"function_call_output","call_id":"c","output":"C"}]}`
	blocks := parseRIContext([]byte(input))
	require.Len(t, blocks, 9)
	for i, server := range []string{"one", "two", "", "one", "two", "", "two", "one", ""} {
		require.Equal(t, server, blocks[i].tool.server)
		require.Equal(t, server != "", blocks[i].tool.mcp)
	}
	for _, ns := range []string{"mcp.", "mcp__", "mcp__sk-secret", "mcp__https://private.invalid", "mcp__a__b"} {
		b := parseRIContext([]byte(`{"input":[{"type":"function_call","name":"read","namespace":"` + ns + `","call_id":"masked"},{"type":"function_call_output","call_id":"masked","output":"test"}]}`))
		require.Equal(t, "mcp_call", b[0].Kind)
		require.Empty(t, b[0].tool.server)
		require.Equal(t, "mcp_result", b[1].Kind)
		e := newRIAttributionEngine()
		e.add(riEngineCall(50), traceGUID(1), 1, b, false)
		out := e.result()
		require.Equal(t, 1, riEngineRow(t, out, "mcp", "").Calls)
		require.Equal(t, "mcp_tool", riEngineRow(t, out, "tool", "").Kind)
		encoded, err := json.Marshal(out)
		require.NoError(t, err)
		require.NotContains(t, string(encoded), ns)
	}
	for _, raw := range []string{`{"name":"x","namespace":"mcp__one","server_label":"two"}`, `{"function":{"name":"mcp__two__x","namespace":"mcp__one"}}`} {
		origin := riResolveTool(gjson.Parse(raw), riVal(gjson.Parse(raw), "function.name", "name"), "", false)
		require.True(t, origin.mcp)
		require.Empty(t, origin.server)
	}
	ordinary := parseRIContext([]byte(`{"tools":[{"type":"namespace","name":"functions","tools":[{"name":"read"}]},{"name":"list_mcp_resources"}],"input":[{"type":"function_call","name":"list_mcp_resources","arguments":"{}"}]}`))
	for _, b := range ordinary {
		require.False(t, b.tool.mcp)
	}
}
