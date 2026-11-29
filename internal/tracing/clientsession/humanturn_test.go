// 职责: 验证最后一条员工发言的序号与文字提取。
// 关联文件:
//   internal/tracing/clientsession/humanturn.go

package clientsession

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLastHumanTurn_SkipsToolResultMessages(t *testing.T) {
	body := `{"messages":[
		{"role":"user","content":"改登录页"},
		{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"x","input":{}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}]}`
	n, text, ok := lastHumanTurn([]byte(body))
	require.True(t, ok)
	require.Equal(t, 1, n)
	require.Equal(t, "改登录页", text)
}

func TestLastHumanTurn_CountsOnlyHumanMessages(t *testing.T) {
	body := `{"messages":[
		{"role":"user","content":"a"},
		{"role":"assistant","content":"x"},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]},
		{"role":"assistant","content":"y"},
		{"role":"user","content":[{"type":"text","text":"b"}]}]}`
	n, text, ok := lastHumanTurn([]byte(body))
	require.True(t, ok)
	require.Equal(t, 2, n)
	require.Equal(t, "b", text)
}

func TestLastHumanTurn_OpenAIChatIgnoresToolRole(t *testing.T) {
	body := `{"messages":[
		{"role":"user","content":"a"},
		{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"c1","content":"r"}]}`
	n, text, ok := lastHumanTurn([]byte(body))
	require.True(t, ok)
	require.Equal(t, 1, n)
	require.Equal(t, "a", text)
}

func TestLastHumanTurn_ResponsesInput(t *testing.T) {
	n, text, ok := lastHumanTurn([]byte(`{"input":"hi"}`))
	require.True(t, ok)
	require.Equal(t, 1, n)
	require.Equal(t, "hi", text)

	body := `{"input":[
		{"type":"message","role":"user","content":[{"type":"input_text","text":"a"}]},
		{"type":"function_call_output","call_id":"c1","output":"r"}]}`
	n, text, ok = lastHumanTurn([]byte(body))
	require.True(t, ok)
	require.Equal(t, 1, n)
	require.Equal(t, "a", text)
}

func TestLastHumanTurn_NoHumanMessage(t *testing.T) {
	_, _, ok := lastHumanTurn([]byte(`{"messages":[{"role":"assistant","content":"x"}]}`))
	require.False(t, ok)
}

func TestLastHumanTurn_ReminderOnlyMessageIgnored(t *testing.T) {
	body := `{"messages":[
		{"role":"user","content":"改登录页"},
		{"role":"assistant","content":"ok"},
		{"role":"user","content":[{"type":"text","text":"<system-reminder>x</system-reminder>"}]}]}`
	n, text, ok := lastHumanTurn([]byte(body))
	require.True(t, ok)
	require.Equal(t, 1, n)
	require.Equal(t, "改登录页", text)
}
