// 职责: 验证各类请求的原始 Token 估算、拆块守恒和隐藏内容的计量边界。
// 关联文件:
//   internal/server/biz/ri_estimate.go
//   internal/server/biz/ri_context_parse.go
//   internal/server/biz/ri_context_parse_source.go
//   internal/server/biz/ri_media.go

package biz

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRIEstimateMessages(t *testing.T) {
	src := `{"instructions":"甲乙😀","input":[
		{"role":"developer","content":"甲乙丙😀"},
		{"role":"user","content":[{"type":"input_text","text":"ab"},{"type":"input_image","image_url":"data:image/jpeg;base64,QUJD"},{"type":"input_text","text":"甲乙丙丁"}]},
		{"role":"assistant","content":"ok","tool_calls":[{"id":"x","function":{"name":"skill","arguments":"{\"name\":\"abc\"}"}}]},
		{"role":"tool","tool_call_id":"x","content":[{"type":"text","text":"one"},{"type":"text","text":"two"}]},
		{"type":"function_call","name":"exec","arguments":"{}"},
		{"type":"tool_use","name":"read","input": { "a"  :   "b"  }},
		{"type":"context_summary","content":"tiny"}
	]}`
	blocks := parseRIContext([]byte(src))
	var estimates []int
	for _, b := range blocks {
		estimates = append(estimates, b.TextEstimate)
	}
	require.Equal(t, []int{5, 10, 9, 0, 5, 9, 10, 14, 10, 12, 9}, estimates)
	require.Equal(t, "abc", blocks[6].Name)
	require.Equal(t, "skill", blocks[7].Kind)
	require.Equal(t, 6, blocks[7].TextBytes)
	require.Equal(t, "one\ntwo", blocks[7].Text)
	require.Equal(t, 9, parseRIContext([]byte(`{"input":"😀😀"}`))[0].TextEstimate)
}

func TestRIEstimateSystemAndTools(t *testing.T) {
	src := `{"system":[{"type":"text","text":" hello "},{"type":"text","text":"    "},{"type":"text","text":" 😃😃 \n"}],
		"tools":[ { "name": "demo", "description": "\u4e2d \/ \ud83d\ude00" },
		{"name":"mcp__demo__echo","headers":{"authorization":"NEVER"}} ]}`
	blocks := parseRIContext([]byte(src))
	require.Len(t, blocks, 5)
	require.Equal(t, 7, blocks[0].TextEstimate+blocks[1].TextEstimate+blocks[2].TextEstimate)
	require.Zero(t, blocks[1].TextEstimate)
	tools := `[{"name":"demo","description":"中 / 😀"},{"name":"mcp__demo__echo","headers":{"authorization":"NEVER"}}]`
	require.Equal(t, 4+(len(utf16.Encode([]rune(tools)))+3)/4, blocks[3].TextEstimate+blocks[4].TextEstimate)
	require.Empty(t, blocks[4].Text)
	require.Positive(t, blocks[4].TextEstimate)
	require.Equal(t, "mcp_definition", blocks[4].Kind)
}

func TestRIEstimateSplitConservation(t *testing.T) {
	for _, tc := range []struct {
		text  string
		kinds []string
	}{
		{`<system-reminder>policy</system-reminder><user_query>😀</user_query><system-reminder data-role="compact-summary">brief</system-reminder>`, []string{"inject", "user", "summary"}},
		{"# AGENTS.md instructions for X\n\n<INSTRUCTIONS>rules</INSTRUCTIONS>\n<environment_context>ctx</environment_context>\n请检查", []string{"inject", "inject", "user"}},
		{"# Context from my IDE setup:\n\n## Active file: a.go\n\n## My request for Codex:\n请检查", []string{"inject", "user"}},
		{"<skill>\n<name>demo</name>\n<path>/private/demo</path>\nbody\n</skill>", []string{"skill"}},
		{"继续<system-reminder>now</system-reminder>", []string{"user", "inject"}},
		{"<user_query>explain <system-reminder>test</system-reminder></user_query>", []string{"user"}},
		{`<system-reminder>tools <available_skills>x</available_skills></system-reminder>`, []string{"inject", "skill_catalog", "inject"}},
		{`<skill_content name="demo"><skill_instructions>x</skill_instructions></skill_content> continue`, []string{"skill", "user"}},
		{`please discuss <system-reminder>abc</system-reminder> syntax`, []string{"user"}},
		{`please explain <environment_context>abc</environment_context>`, []string{"user"}},
		{`<system-reminder>unclosed`, []string{"user"}},
	} {
		data, err := json.Marshal(tc.text)
		require.NoError(t, err)
		src := `{"messages":[{"role":"user","content":` + string(data) + `}]}`
		blocks := parseRIContext([]byte(src))
		var kinds []string
		var size, tokens int
		var full strings.Builder
		for _, block := range blocks {
			kinds = append(kinds, block.Kind)
			tokens += block.TextEstimate
			size += block.Bytes
			full.WriteString(block.Text)
		}
		require.Equal(t, tc.kinds, kinds, tc.text)
		require.Equal(t, tc.text, full.String())
		require.Equal(t, len(gjson.Get(src, "messages.0").Raw), size)
		require.Equal(t, 8+(len(utf16.Encode([]rune(tc.text)))+3)/4, tokens)
	}
}

func TestRIEstimateMediaIsolation(t *testing.T) {
	cache := newRIParseCache()
	for _, payload := range []string{
		`{"nested":{"image_base64":"QUJD"}}`,
		`{"data":"SGVsbG8="}`,
		`{"nested":{"media_type":"image/png","data":"QUJD"}}`,
		`{"nested":"{\"type\":\"image\",\"data\":\"QUJD\"}"}`,
		`{"data":"` + strings.Repeat("QUJD", 1024) + `"}`,
		`{"nested":{"type":"output_image","data":"QUJD"}}`,
		`{"payload":"data:audio/wav;base64,SGVsbG8="}`,
	} {
		encoded, err := json.Marshal(payload)
		require.NoError(t, err)
		src := []byte(`{"input":[{"type":"function_call","name":"read","arguments":` + string(encoded) + `},{"type":"function_call_output","output":` + string(encoded) + `},{"role":"user","content":` + string(encoded) + `}]}`)
		blocks := parseRIContext(src)
		require.Equal(t, riNoRaw(blocks), riNoRaw(fastRIContext(src, cache)))
		require.Equal(t, riNoRaw(blocks), riNoRaw(fastRIContext(src, cache)))
		for i, b := range blocks {
			require.Empty(t, b.Text+b.Arguments)
			require.Zero(t, b.TextBytes)
			if i == 0 {
				require.Equal(t, 9, b.TextEstimate) // read, block, role only
			} else {
				require.Zero(t, b.TextEstimate)
			}
		}
	}
}

func TestRIEstimateLongProse(t *testing.T) {
	for _, text := range []string{strings.Repeat("a", 200), strings.Repeat("-", 120) + "\nLog: ok", "Example: " + strings.Repeat("abc0123", 30) + " end"} {
		encoded, err := json.Marshal(text)
		require.NoError(t, err)
		blocks := parseRIContext([]byte(`{"input":[{"type":"function_call_output","output":` + string(encoded) + `}]}`))
		require.Len(t, blocks, 1)
		require.Equal(t, text, blocks[0].Text)
		require.Equal(t, 8+(len(text)+3)/4, blocks[0].TextEstimate)
	}
}
