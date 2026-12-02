// 职责: 比较相邻两轮请求的非回答消息哈希链，找出旧消息被客户端改写的位置。
// 关联文件:
//
//	internal/server/chathistory/normalize.go
//	cmd/chathistory-probe/main.go
package main

import (
	"fmt"
	"strings"

	"github.com/looplj/axonhub/internal/server/chathistory"
	"github.com/looplj/axonhub/llm"
)

const previewLimit = 80

// side 是同一位置上某一轮请求里的消息摘要，只含长度和前 80 个字符。
type side struct {
	Length  int
	Preview string
}

// pairResult 是相邻两轮请求的比较结果。
type pairResult struct {
	EarlierCount int // 前一轮的非回答消息数
	LaterCount   int // 后一轮的非回答消息数
	DivergedAt   int // 第一个哈希不同的非回答位置，-1 表示前一轮链是后一轮的前缀
	Role         string
	Earlier      side
	Later        side
}

// nonAnswer 过滤出非回答消息，保持顺序。
func nonAnswer(msgs []llm.Message) []llm.Message {
	var out []llm.Message
	for _, m := range msgs {
		if !chathistory.IsAnswer(m) {
			out = append(out, m)
		}
	}
	return out
}

// comparePair 逐位置比较前一轮非回答消息与后一轮同位置消息的内容哈希。
func comparePair(earlier, later []llm.Message) pairResult {
	e, l := nonAnswer(earlier), nonAnswer(later)
	res := pairResult{EarlierCount: len(e), LaterCount: len(l), DivergedAt: -1}

	for i := range e {
		if i >= len(l) {
			// 后一轮比前一轮更短，旧消息被丢弃（例如上下文压缩）。
			res.DivergedAt = i
			res.Role = string(e[i].Role)
			res.Earlier = summarize(e[i])
			return res
		}
		if chathistory.ContentHash(e[i]) != chathistory.ContentHash(l[i]) {
			res.DivergedAt = i
			res.Role = string(e[i].Role)
			if l[i].Role != e[i].Role {
				res.Role = fmt.Sprintf("%s -> %s", e[i].Role, l[i].Role)
			}
			res.Earlier, res.Later = summarize(e[i]), summarize(l[i])
			return res
		}
	}
	return res
}

// summarize 只返回长度和截断后的前 80 个字符，绝不输出更多内容。
func summarize(m llm.Message) side {
	text := messageText(m)
	runes := []rune(text)
	preview := text
	if len(runes) > previewLimit {
		preview = string(runes[:previewLimit])
	}
	preview = strings.NewReplacer("\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(preview)
	return side{Length: len(runes), Preview: preview}
}

// messageText 拼出消息的可读文本；tool 调用与结果也折算成文本，仅用于摘要。
func messageText(m llm.Message) string {
	var b strings.Builder
	if m.Content.Content != nil {
		b.WriteString(*m.Content.Content)
	}
	for _, p := range m.Content.MultipleContent {
		switch {
		case p.Text != nil:
			b.WriteString(*p.Text)
		default:
			b.WriteString("[" + p.Type + "]")
		}
	}
	for _, tc := range m.ToolCalls {
		b.WriteString("[tool_call " + tc.Function.Name + "] " + tc.Function.Arguments)
	}
	if m.ToolCallID != nil {
		b.WriteString("[tool_result]")
	}
	return b.String()
}
