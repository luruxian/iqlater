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
//   HumanText 只用于展示，不参与会话或轮次的哈希；<user_query> 的拆包只在 HumanText 里做，cleanText 保持原样，否则已有会话的摘要会变。

package clientsession

import (
	"regexp"
	"strings"

	"github.com/tidwall/gjson"
)

var systemReminderPattern = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)

// displayReminderPattern also matches reminders that carry attributes, such as <system-reminder data-role="user-context">.
// systemReminderPattern must stay as it is because it feeds the thread and turn hashes.
var displayReminderPattern = regexp.MustCompile(`(?s)<system-reminder(?:\s[^>]*)?>.*?</system-reminder>`)

// ideContextPattern matches what an IDE extension puts in front of the words a person typed. Display only, like the above.
var ideContextPattern = regexp.MustCompile(`(?s)<ide_opened_file>.*?</ide_opened_file>|<ide_selection>.*?</ide_selection>`)

// localCommandPattern matches the record of a command a person ran inside Claude Code, such as /model. Without the caveat
// the command was sent to the model and may carry the person's words.
var localCommandPattern = regexp.MustCompile(`(?s)<local-command-caveat>.*?</local-command-caveat>(?:\s*(?:<command-name>.*?</command-name>|` +
	`<command-message>.*?</command-message>|<command-args>.*?</command-args>|<local-command-stdout>.*?</local-command-stdout>|` +
	`<local-command-stderr>.*?</local-command-stderr>))*`)

// harnessTimeNote opens the clock reading deepseek-harness appends as its own user message after the question.
// It is not in openingInjectedPrefixes because that list feeds the thread hash.
const harnessTimeNote = "time sampled while preparing turn "

// userQueryPattern matches the wrapper some clients put around the words a person typed.
var userQueryPattern = regexp.MustCompile(`(?s)<user_query>(.*?)</user_query>`)

// HumanText returns what a person actually wrote in one user message, for display.
// It drops <system-reminder> blocks, IDE context and local commands, unwraps <user_query>, and reports false for messages a client injected
// (reminders only, environment context, task notifications, clock readings) so the caller can look at an earlier message.
func HumanText(raw string) (string, bool) {
	text := displayReminderPattern.ReplaceAllString(raw, "")
	text = localCommandPattern.ReplaceAllString(text, "")
	text = strings.TrimSpace(ideContextPattern.ReplaceAllString(text, ""))

	if found := userQueryPattern.FindAllStringSubmatch(text, -1); len(found) > 0 {
		parts := make([]string, 0, len(found))

		for _, m := range found {
			if part := strings.TrimSpace(m[1]); part != "" {
				parts = append(parts, part)
			}
		}

		text = strings.Join(parts, "\n")
	}

	if text == "" {
		return "", false
	}

	lower := strings.ToLower(text)
	if strings.HasPrefix(lower, harnessTimeNote) {
		return "", false
	}

	for _, prefix := range openingInjectedPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return "", false
		}
	}

	return text, true
}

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
