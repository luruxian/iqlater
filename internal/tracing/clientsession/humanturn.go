// 职责: 从请求体的 messages 或 input 中找出最后一条员工发言，返回其序号与去噪后的文字。
// 关联文件:
//   internal/tracing/clientsession/codex.go
//   internal/tracing/clientsession/claudecode.go
//   internal/tracing/clientsession/opencode.go
//   internal/tracing/clientsession/opening.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   含 tool_result 块的 user 消息是工具回传，不算员工发言，也不计入序号。
//   只含 <system-reminder> 且无图片等非文本块的 user 消息不算员工发言。
//   <system-reminder> 每次请求都可能变化，必须先去除再参与轮次派生。

package clientsession

import (
	"regexp"
	"strings"

	"github.com/tidwall/gjson"
)

var systemReminderPattern = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)

// lastHumanTurn 返回最后一条员工发言的序号（从 1 开始，只数员工发言）和去掉 system-reminder 后的文字。
// 支持 body.messages（Anthropic / OpenAI Chat）和 body.input（Responses：字符串或条目数组）。
func lastHumanTurn(body []byte) (ordinal int, text string, ok bool) {
	if messages := gjson.GetBytes(body, "messages"); messages.IsArray() {
		messages.ForEach(func(_, msg gjson.Result) bool {
			if msg.Get("role").String() != "user" || hasToolResult(msg.Get("content")) {
				return true
			}

			if isReminderOnly(msg.Get("content")) {
				return true
			}

			ordinal++
			text = contentText(msg.Get("content"))
			ok = true

			return true
		})

		if ok {
			return ordinal, cleanText(text), true
		}
	}

	input := gjson.GetBytes(body, "input")
	switch {
	case input.Type == gjson.String:
		return 1, cleanText(input.String()), true
	case input.IsArray():
		input.ForEach(func(_, item gjson.Result) bool {
			typ := item.Get("type").String()
			if (typ != "" && typ != "message") || item.Get("role").String() != "user" {
				return true
			}

			if isReminderOnly(item.Get("content")) {
				return true
			}

			ordinal++
			text = contentText(item.Get("content"))
			ok = true

			return true
		})

		if ok {
			return ordinal, cleanText(text), true
		}
	}

	return 0, "", false
}

// isReminderOnly 判断内容去噪后文字为空且不含图片、文档等非文本块，这类消息不是员工发言。
func isReminderOnly(content gjson.Result) bool {
	if cleanText(contentText(content)) != "" {
		return false
	}

	if !content.IsArray() {
		return true
	}

	nonText := false

	content.ForEach(func(_, block gjson.Result) bool {
		if t := block.Get("type").String(); t != "text" && t != "input_text" {
			nonText = true
			return false
		}

		return true
	})

	return !nonText
}

func hasToolResult(content gjson.Result) bool {
	if !content.IsArray() {
		return false
	}

	found := false

	content.ForEach(func(_, block gjson.Result) bool {
		if block.Get("type").String() == "tool_result" {
			found = true
			return false
		}

		return true
	})

	return found
}

func contentText(content gjson.Result) string {
	if content.Type == gjson.String {
		return content.String()
	}

	var parts []string

	content.ForEach(func(_, block gjson.Result) bool {
		if t := block.Get("type").String(); t == "text" || t == "input_text" {
			parts = append(parts, block.Get("text").String())
		}

		return true
	})

	return strings.Join(parts, "\n")
}

func cleanText(s string) string {
	return strings.TrimSpace(systemReminderPattern.ReplaceAllString(s, ""))
}
