// 职责: 验证上下文分块的跨协议兼容、字节守恒、工具关联与敏感内容隔离。
// 关联文件:
//   internal/server/biz/ri_context_parse.go

package biz

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRIContextParseResponses(t *testing.T) {
	src := `{"instructions":"You are helpful","input":[
      {"type":"additional_tools","tools":[{"type":"custom","name":"exec"},{"type":"function","name":"sleep"}]},
      {"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,NEVER"},{"type":"input_text","text":"你好"}]},
      {"type":"reasoning","summary":"NEVER","encrypted_content":"NEVER"},
      {"type":"custom_tool_call","call_id":"c","name":"exec","input":"run()"},
      {"type":"custom_tool_call_output","call_id":"c","output":[{"type":"input_text","text":"Wall time: 3.5 seconds"},{"type":"input_text","text":"ok"}]},
      {"type":"function_call","call_id":"f","name":"read","arguments":"{\"file_path\":\"C:\\\\private\\\\code.go\"}"},
      {"type":"function_call_output","call_id":"f","output":"contents"},
      {"type":"compaction","encrypted_content":"NEVER"}]}`
	got := parseRIContext([]byte(src))
	var kinds []string
	total := 0
	for _, b := range got {
		kinds = append(kinds, b.Kind)
		require.Positive(t, b.Bytes)
		total += b.Bytes
		require.NotContains(t, b.Text+b.Arguments, "NEVER")
	}
	require.Equal(t, []string{"system", "tool_definition", "tool_definition", "image", "user", "opaque", "tool_call", "tool_result", "tool_call", "tool_result", "summary"}, kinds)
	expected := len(gjson.Get(src, "instructions").Raw)
	for _, m := range gjson.Get(src, "input").Array() {
		expected += len(m.Raw)
	}
	require.Equal(t, expected, total)
	require.Equal(t, "run()", got[6].Arguments)
	require.Equal(t, "exec", got[7].Name)
	require.Equal(t, 3500, *got[7].WallMs)
	require.Equal(t, "read", got[8].Action)
	require.Equal(t, "code.go", got[9].File)
	require.Equal(t, "compact", got[10].Action)
	encoded, err := json.Marshal(got)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "private")
	require.NotContains(t, string(encoded), "run()")
}

func TestRIContextParseChatAndMCP(t *testing.T) {
	src := `{"tools":[{"type":"function","function":{"name":"mcp__warehouse__query","parameters":{}}}],"messages":[{"role":"system","content":"rules"},{"role":"user","content":"talk about <skill_instructions>x</skill_instructions>"},{"role":"assistant","content":"checking","tool_calls":[{"id":"a","type":"function","function":{"name":"mcp__warehouse__query","arguments":"{}"}}]},{"role":"tool","tool_call_id":"a","content":"[1,2]"}]}`
	b := parseRIContext([]byte(src))
	require.Len(t, b, 6)
	require.Equal(t, "mcp_definition", b[0].Kind)
	require.Equal(t, "user", b[2].Kind)
	require.Equal(t, "assistant", b[3].Kind)
	require.Equal(t, "mcp_call", b[4].Kind)
	require.Equal(t, "mcp_result", b[5].Kind)
	require.Equal(t, "json", b[5].Format)
	m := parseRIContext([]byte(`{"input":[{"type":"mcp_call","id":"mcp1","server_label":"api","name":"get","arguments":"{}","output":"OK"}]}`))
	require.Len(t, m, 2)
	require.Equal(t, "mcp_result", m[1].Kind)
	require.Equal(t, "get", m[1].Name)
}

func TestRIContextParseAnthropicSkills(t *testing.T) {
	src := `{"system":[{"type":"text","text":"intro<available_skills>example</available_skills>"}],"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"NEVER"},{"type":"tool_use","name":"skill","id":"c","input":{"name":"office"}},{"type":"mcp_tool_use","id":"m","name":"query","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"c","content":[{"type":"text","text":"# Office"}]},{"type":"mcp_tool_result","tool_use_id":"m","content":"ok"}]}]}`
	b := parseRIContext([]byte(src))
	require.Len(t, b, 7)
	require.Equal(t, "skill_catalog", b[1].Kind)
	require.Empty(t, b[2].Text)
	require.Equal(t, "skill", b[5].Kind)
	require.Equal(t, "office", b[5].Name)
	require.Equal(t, "# Office", b[5].Text)
	require.Equal(t, "mcp_result", b[6].Kind)
	in := parseRIContext([]byte(`{"input":[{"role":"user","content":"<skill_content name=\"office\"><skill_instructions>Text</skill_instructions></skill_content>"}]}`))
	require.Equal(t, "skill", in[0].Kind)
	require.Equal(t, "office", in[0].Name)
	require.Len(t, in, 1)
	require.Contains(t, in[0].Text, "</skill_content>")
}

func TestRIContextParseSummaryAndFailure(t *testing.T) {
	b := parseRIContext([]byte(`{"input":[{"role":"user","content":"<system-reminder data-role=\"compact-summary\">small</system-reminder>"},{"type":"function_call","name":"skill","call_id":"a","arguments":"{\"name\":\"demo\"}"},{"type":"function_call_output","call_id":"a","output":"Error: missing"},{"type":"function_call","name":"exec","arguments":"{\"type\":\"image\",\"data\":\"NEVER\"}"}]}`))
	require.Len(t, b, 4)
	require.Equal(t, "summary", b[0].Kind)
	require.Equal(t, "compact", b[0].Action)
	require.Equal(t, "tool_result", b[2].Kind)
	require.Empty(t, b[3].Arguments)
}

func TestRIContextParsePrivacy(t *testing.T) {
	require.Empty(t, parseRIContext([]byte(`{"messages":`)))
	require.Empty(t, parseRIContext(nil))
	require.Equal(t, "user", parseRIContext([]byte(`{"input":"ok"}`))[0].Kind)
	for _, name := range []string{"../../secret", "id_rsa", ".env", "secret.json", "sk-hidden-value", "foo bar", "test@company.org", "my.key"} {
		require.Empty(t, riSafeName(name))
	}
	b := parseRIContext([]byte(`{"tools":[{"type":"mcp","server_url":"https://example.org","headers":{"Authorization":"NEVER"}}],"input":[{"type":"function_call","name":"pwsh","arguments":"{\"command\":\"do not display\"}"},{"type":"function_call_output","output":"unknown"}]}`))
	require.Empty(t, b[0].Text)
	require.Empty(t, b[2].Name)
}

func TestRIContextParseSources(t *testing.T) {
	src := []byte(`{"messages":[
		{"role":"user","source":{"kind":"user"},"content":"<system-reminder>example</system-reminder>"},
		{"role":"user","source":{"kind":"user","form":"notice"},"content":"notice"},
		{"role":"user","source":{"kind":"plugin-NEVER","name":"NEVER","plugin":"NEVER"},"content":"notice"},
		{"role":"user","source":{"form":"snapshot"},"content":"snapshot"},
		{"role":"user","source":{"kind":"skill-invocation","name":"demo"},"content":"# Guide"},
		{"role":"user","source":{"kind":"compact-summary"},"content":"brief"},
		{"role":"user","content":[{"type":"text","source":{"kind":"plugin"},"text":"notice"},{"type":"text","text":"actual"}]},
		{"role":"user","content":"{\"source\":{\"kind\":\"plugin\"}}"},
		{"role":"user","source":{"kind":true,"form":null},"content":"actual"},
		{"role":"assistant","content":"<system-reminder>example</system-reminder>"},
		{"role":"developer","content":"rules"},
		{"role":"user","content":[{"type":"input_text","text":"Agent lead sent a message:"},{"type":"input_text","text":"task"}]},
		{"role":"user","content":"Background subagent demo finished with result"},
		{"role":"user","content":"background job test (pwsh: example) finished [status: completed]"},
		{"role":"user","content":"The user changed the approval policy from A to B"},
		{"role":"user","content":[{"type":"input_text","text":"Image 1. Normalized copy (read-only)"},{"type":"input_text","text":"review this"}]}
	]}`)
	blocks := parseRIContext(src)
	var kinds []string
	for _, b := range blocks {
		kinds = append(kinds, b.Kind)
	}
	require.Equal(t, []string{"user", "inject", "inject", "inject", "skill", "summary", "inject", "user", "user", "user", "assistant", "inject", "inject", "inject", "inject", "inject", "inject", "inject", "user"}, kinds)
	require.Equal(t, "demo", blocks[4].Name)
	encoded, err := json.Marshal(blocks)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "NEVER")
}

func TestRIContextParseMediaSources(t *testing.T) {
	cache := newRIParseCache()
	for _, tc := range []struct{ role, source, action string }{
		{"user", "user", "attachment"},
		{"user", "plugin", "inject_attachment"},
		{"user", "skill", "skill_attachment"},
		{"developer", "", "inject_attachment"},
		{"assistant", "", "assistant_attachment"},
		{"system", "", "system_attachment"},
	} {
		src := []byte(`{"messages":[{"role":"` + tc.role + `","source":{"kind":"` + tc.source + `"},"content":[{"type":"input_image","image_url":"data:image/png;base64,` + strings.Repeat("QUJD", 1024) + `"}]}]}`)
		blocks := fastRIContext(src, cache)
		require.Equal(t, parseRIContext(src), blocks)
		require.Len(t, blocks, 1)
		require.Equal(t, tc.action, blocks[0].Action)
		require.Zero(t, blocks[0].TextEstimate)
	}
}
