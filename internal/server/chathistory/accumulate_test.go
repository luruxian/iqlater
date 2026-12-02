// 职责: 验证流式分片拼接：文本、推理、tool_call 与自定义工具输入合并，空流不产生消息。
// 关联文件:
//   internal/server/chathistory/accumulate.go

package chathistory

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/llm"
)

func sp(s string) *string { return &s }

func delta(m llm.Message, fin string) *llm.Response {
	ch := llm.Choice{Delta: &m}
	if fin != "" {
		ch.FinishReason = &fin
	}

	return &llm.Response{Choices: []llm.Choice{ch}}
}

func TestAccumulatorMergesTextReasoningAndToolCalls(t *testing.T) {
	var a answerAccumulator

	a.Add(delta(llm.Message{Role: "assistant", ReasoningContent: sp("think ")}, ""))
	a.Add(delta(llm.Message{ReasoningContent: sp("more")}, ""))
	a.Add(delta(llm.Message{Content: llm.MessageContent{Content: sp("Hel")}}, ""))
	a.Add(delta(llm.Message{Content: llm.MessageContent{Content: sp("lo")}}, ""))
	a.Add(delta(llm.Message{ToolCalls: []llm.ToolCall{{Index: 0, ID: "c0", Type: "function", Function: llm.FunctionCall{Name: "f", Arguments: `{"a"`}}}}, ""))
	a.Add(delta(llm.Message{ToolCalls: []llm.ToolCall{{Index: 1, ID: "c1", Function: llm.FunctionCall{Name: "g"}}}}, ""))
	a.Add(delta(llm.Message{ToolCalls: []llm.ToolCall{{Index: 0, Function: llm.FunctionCall{Arguments: `:1}`}}}}, ""))
	a.Add(delta(llm.Message{}, "stop"))
	a.Add(delta(llm.Message{ToolCalls: []llm.ToolCall{{Index: 1, Function: llm.FunctionCall{Arguments: `{}`}}}}, "tool_calls"))
	a.Add(&llm.Response{Usage: &llm.Usage{}})

	m, fin := a.Message()
	require.NotNil(t, m)
	require.Equal(t, "tool_calls", fin)
	require.Equal(t, "assistant", m.Role)
	require.Equal(t, "Hello", *m.Content.Content)
	require.Equal(t, "think more", *m.ReasoningContent)
	require.Len(t, m.ToolCalls, 2)
	require.Equal(t, "f", m.ToolCalls[0].Function.Name)
	require.Equal(t, `{"a":1}`, m.ToolCalls[0].Function.Arguments)
	require.Equal(t, "c0", m.ToolCalls[0].ID)
	require.Equal(t, "g", m.ToolCalls[1].Function.Name)
	require.Equal(t, "c1", m.ToolCalls[1].ID)
	require.Equal(t, "function", m.ToolCalls[0].Type)
	require.Equal(t, "", m.ToolCalls[1].Type)
	require.Equal(t, `{}`, m.ToolCalls[1].Function.Arguments)
}

func TestAccumulatorEmpty(t *testing.T) {
	var a answerAccumulator
	a.Add(&llm.Response{Usage: &llm.Usage{}})
	a.Add(nil)

	m, _ := a.Message()
	require.Nil(t, m)
}

func TestAccumulatorKeepsTypeWhenLaterDeltaEmpty(t *testing.T) {
	var a answerAccumulator
	a.Add(delta(llm.Message{ToolCalls: []llm.ToolCall{{Index: 0, ID: "c", Type: "function", Function: llm.FunctionCall{Name: "f"}}}}, ""))
	a.Add(delta(llm.Message{ToolCalls: []llm.ToolCall{{Index: 0, Function: llm.FunctionCall{Arguments: "x"}}}}, ""))

	m, _ := a.Message()
	require.Equal(t, "function", m.ToolCalls[0].Type)
	require.Equal(t, "c", m.ToolCalls[0].ID)
}

func TestAccumulatorMergesCustomToolCallInput(t *testing.T) {
	var a answerAccumulator
	a.Add(delta(llm.Message{ToolCalls: []llm.ToolCall{{Index: 0, ID: "c", Type: "custom", ResponseCustomToolCall: &llm.ResponseCustomToolCall{CallID: "cid", Name: "patch", Input: "ab"}}}}, ""))
	a.Add(delta(llm.Message{ToolCalls: []llm.ToolCall{{Index: 0, ResponseCustomToolCall: &llm.ResponseCustomToolCall{Input: "cd"}}}}, ""))

	m, _ := a.Message()
	c := m.ToolCalls[0].ResponseCustomToolCall
	require.NotNil(t, c)
	require.Equal(t, "abcd", c.Input)
	require.Equal(t, "cid", c.CallID)
	require.Equal(t, "patch", c.Name)
}
