// 职责: 校验 Codex 累积输入中的按需服务、脚本调用、技能注入、图片与轮次标题。
// 关联文件:
//   internal/server/biz/ri_codex_deferred.go
//   internal/server/biz/ri_context_parse.go
//   internal/server/biz/ri_attribution_engine.go
//   internal/server/biz/round_session_split.go
//   internal/server/biz/round_insight.go

package biz

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRICodexFlow(t *testing.T) {
	const listing = "<tools>\nDeferred tool namespaces:\n- goals: Goals.\n- mcp__iqprobe\n- other\n</tools>"
	value, _ := json.Marshal(listing)
	base := `{"input":[{"type":"additional_tools","tools":[{"type":"namespace","name":"functions","tools":[{"name":"exec","type":"custom"},{"name":"wait","type":"function"}]}]},{"role":"developer","content":[{"type":"input_text","text":` + string(value) + `}]},{"role":"user","content":"test"}`
	first := parseRIContext([]byte(base + `]}`))
	require.Len(t, first, 6)
	require.Equal(t, "exec", first[0].Name)
	require.Equal(t, "wait", first[1].Name)
	require.Equal(t, "mcp_deferred", first[3].Evidence)
	require.Equal(t, riTokens(riUTF16Length(listing))+8, first[2].TextEstimate+first[3].TextEstimate+first[4].TextEstimate)
	require.Equal(t, len(gjson.Get(base+`]}`, "input.1").Raw), first[2].Bytes+first[3].Bytes+first[4].Bytes)
	e := newRIAttributionEngine()
	e.add(riEngineCall(200), traceGUID(1), 1, first, false)
	deferred := riEngineRow(t, e.result(), "mcp", "iqprobe")
	require.Zero(t, deferred.Calls)
	require.False(t, deferred.Unused)
	require.Equal(t, "mcp_deferred", deferred.Kind)
	const find = `,{"type":"custom_tool_call","call_id":"a","name":"exec","input":"text(ALL_TOOLS.filter(x=>x.name.includes('mcp__iqprobe')))"},{"type":"custom_tool_call_output","call_id":"a","output":"mcp__iqprobe__parcel"}`
	const useMCP = `,{"type":"custom_tool_call","call_id":"b","name":"exec","input":"const r = await tools.mcp__iqprobe__parcel({}); text(r.content);"},{"type":"custom_tool_call_output","call_id":"b","output":"value"}`
	const skill = `,{"role":"user","content":"<skill><name>demo</name><path>/demo/SKILL.md</path>abc</skill>"}`
	for i, suffix := range []string{find, find + useMCP + skill, find + useMCP + skill} {
		body := []byte(base + suffix + `]}`)
		blocks := parseRIContext(body)
		require.Equal(t, blocks, fastRIContext(body, newRIParseCache()))
		e.add(riEngineCall(200), traceGUID(1), i+2, blocks, false)
		if i == 0 {
			require.Zero(t, riEngineRow(t, e.result(), "mcp", "iqprobe").Calls)
			continue
		}
		require.Equal(t, "mcp_call", blocks[8].Kind)
		require.Equal(t, "mcp_result", blocks[9].Kind)
		require.Equal(t, "mcp__iqprobe__parcel", blocks[9].Name)
	}
	out := e.result()
	m := riEngineRow(t, out, "mcp", "iqprobe")
	require.Equal(t, 1, m.Calls)
	require.Positive(t, m.Arguments)
	require.Positive(t, m.Results)
	require.Equal(t, 1, riEngineRow(t, out, "skill", "demo").Calls)
	require.Equal(t, 1, riEngineRow(t, out, "tool", "exec").Calls)
	require.Equal(t, 800, out.First+out.Repeated)
	require.Empty(t, riDeferredMCP("<tools>\n- mcp__unsafe\n</tools>", 100))
}

func TestRICodexPreviewAndOutcome(t *testing.T) {
	for _, body := range []string{
		`{"input":[{"role":"user","content":"ask"},{"role":"user","content":"<skill><name>demo</name><path>/private/SKILL.md</path>injected</skill>"}]}`,
		`{"input":[{"role":"user","content":[{"type":"input_text","text":"<image name=[Image #1] path=\"private\">"},{"type":"input_image"},{"type":"input_text","text":"</image>"},{"type":"input_text","text":"ask"}]}]}`,
	} {
		v := harnessTurn([]byte(body))
		require.Equal(t, "ask", v.query)
		require.Equal(t, 1, v.ordinal)
	}
	cmd := use("c1", "exec")
	code := `const r=await tools.exec_command({cmd:"exit 7"});text(r.exit_code);`
	cmd.Value.ToolUse.Arguments = &code
	result := toolGroups([]Span{cmd, res("c1", "Script completed\nWall time 0.2 seconds\nOutput:\n", false), res("c1", "7", false)})[0][0]
	require.Equal(t, "exec_command", result.name)
	require.Equal(t, RoundOutcomeFailure, result.result.Outcome)
	require.Equal(t, 7, *result.result.ExitCode)
}

func TestRICodexMCPOutcome(t *testing.T) {
	const direct = `text(await tools.mcp__probe__call({}));`
	const timing = "Script completed\nWall time 0.0 seconds\nOutput:\n"
	for _, tc := range []struct{ code, output, want string }{
		{direct, `{"content":[{"text":"exit code: 7"}],"isError":false}`, RoundOutcomeSuccess},
		{direct, `{"content":[],"isError":true}`, RoundOutcomeFailure},
		{direct, `{"content":[],"isError":"false"}`, RoundOutcomeUnknown},
		{direct, `{"content":[]}`, RoundOutcomeUnknown},
		{`const r=await tools.mcp__probe__call({});text(r.content);`, `{"content":[],"isError":false}`, RoundOutcomeUnknown},
	} {
		cmd := use("m", "exec")
		cmd.Value.ToolUse.Arguments = &tc.code
		a := toolGroups([]Span{cmd, res("m", timing, false), res("m", tc.output, false)})[0][0].result
		require.Equal(t, tc.want, a.Outcome)
		require.Nil(t, a.ExitCode)
	}
}
