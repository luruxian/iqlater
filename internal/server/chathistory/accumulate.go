// 职责: 把流式统一分片拼接成一条完整的回答消息。
// 关联文件:
//
//	llm/model.go
//	internal/server/chathistory/collector.go
//
// 注意事项:
//
//	tool_call 按分片里的 Index 合并；只拼接第一个 choice。
//	非 nil 的回答只在收到过任何内容时返回，纯 usage 分片不会产生空消息。
package chathistory

import (
	"sort"
	"strings"

	"github.com/looplj/axonhub/llm"
)

type answerAccumulator struct {
	role      string
	text      strings.Builder
	parts     []llm.MessageContentPart
	reasoning strings.Builder
	refusal   strings.Builder
	signature *string
	toolCalls map[int]*toolCallAcc
	finish    string
	has       bool
}

type toolCallAcc struct {
	call  llm.ToolCall
	args  strings.Builder
	input strings.Builder
}

// Add 合并一个分片（Delta）；非流式的 Message 也按同样方式处理。
func (a *answerAccumulator) Add(resp *llm.Response) {
	if a == nil || resp == nil {
		return
	}

	for i := range resp.Choices {
		ch := &resp.Choices[i]
		if ch.Index != 0 {
			continue
		}

		if ch.FinishReason != nil && *ch.FinishReason != "" {
			a.finish = *ch.FinishReason
		}

		d := ch.Delta
		if d == nil {
			d = ch.Message
		}

		if d == nil {
			continue
		}

		a.addMessage(d)
	}
}

func (a *answerAccumulator) addMessage(d *llm.Message) {
	if d.Role != "" {
		a.role = d.Role
	}

	if d.Content.Content != nil && *d.Content.Content != "" {
		a.text.WriteString(*d.Content.Content)
		a.has = true
	}

	if len(d.Content.MultipleContent) > 0 {
		a.parts = append(a.parts, d.Content.MultipleContent...)
		a.has = true
	}

	if s := firstNonEmpty(d.ReasoningContent, d.Reasoning); s != "" {
		a.reasoning.WriteString(s)
		a.has = true
	}

	if d.ReasoningSignature != nil && *d.ReasoningSignature != "" {
		sig := *d.ReasoningSignature
		a.signature = &sig
	}

	if d.Refusal != "" {
		a.refusal.WriteString(d.Refusal)
		a.has = true
	}

	for _, tc := range d.ToolCalls {
		if a.toolCalls == nil {
			a.toolCalls = map[int]*toolCallAcc{}
		}

		acc := a.toolCalls[tc.Index]
		if acc == nil {
			acc = &toolCallAcc{}
			acc.call.Index = tc.Index
			a.toolCalls[tc.Index] = acc
		}

		if tc.ID != "" {
			acc.call.ID = tc.ID
		}

		if tc.Type != "" {
			acc.call.Type = tc.Type
		}

		if tc.Function.Name != "" {
			acc.call.Function.Name = tc.Function.Name
		}

		if tc.Function.Namespace != "" {
			acc.call.Function.Namespace = tc.Function.Namespace
		}

		acc.args.WriteString(tc.Function.Arguments)

		if c := tc.ResponseCustomToolCall; c != nil {
			if acc.call.ResponseCustomToolCall == nil {
				acc.call.ResponseCustomToolCall = &llm.ResponseCustomToolCall{}
			}

			if c.CallID != "" {
				acc.call.ResponseCustomToolCall.CallID = c.CallID
			}

			if c.Name != "" {
				acc.call.ResponseCustomToolCall.Name = c.Name
			}

			acc.input.WriteString(c.Input)
		}
		a.has = true
	}
}

func firstNonEmpty(ps ...*string) string {
	for _, p := range ps {
		if p != nil && *p != "" {
			return *p
		}
	}

	return ""
}

// Message 返回拼接后的回答和最后的 finish_reason；没有任何内容时返回 nil。
func (a *answerAccumulator) Message() (*llm.Message, string) {
	if a == nil || !a.has {
		return nil, ""
	}

	m := &llm.Message{Role: a.role}
	if m.Role == "" {
		m.Role = "assistant"
	}

	switch {
	case len(a.parts) > 0:
		parts := a.parts
		if a.text.Len() > 0 {
			t := a.text.String()
			parts = append([]llm.MessageContentPart{{Type: "text", Text: &t}}, parts...)
		}

		m.Content.MultipleContent = parts
	case a.text.Len() > 0:
		t := a.text.String()
		m.Content.Content = &t
	}

	if a.reasoning.Len() > 0 {
		r := a.reasoning.String()
		m.ReasoningContent = &r
		m.ReasoningSignature = a.signature
	}

	m.Refusal = a.refusal.String()

	if len(a.toolCalls) > 0 {
		idx := make([]int, 0, len(a.toolCalls))
		for k := range a.toolCalls {
			idx = append(idx, k)
		}

		sort.Ints(idx)

		for _, k := range idx {
			acc := a.toolCalls[k]
			acc.call.Function.Arguments = acc.args.String()
			if acc.call.ResponseCustomToolCall != nil {
				acc.call.ResponseCustomToolCall.Input = acc.input.String()
			}

			m.ToolCalls = append(m.ToolCalls, acc.call)
		}
	}

	return m, a.finish
}
