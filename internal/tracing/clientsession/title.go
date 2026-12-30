// 职责: 识别客户端自己发出的起标题请求和安全审查请求，并从起标题响应中取出标题。
// 关联文件:
//   internal/tracing/clientsession/opening.go
//   internal/tracing/clientsession/humanturn.go
//   internal/server/biz/session_title.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   只用于展示和标题，不参与会话或轮次的识别与哈希。
//   Claude Code 靠“单条消息 + <session> + 只含 title 的输出 schema”识别，缺一不可，否则会误伤员工自己的结构化请求。
//   Claude Code 的标题响应有纯文本和 {"title": "..."} 两种写法。

package clientsession

import (
	"encoding/json"
	"strings"

	"github.com/tidwall/gjson"
)

// IsTitleRequest reports whether a client sent this request to name a session.
func IsTitleRequest(body []byte) bool {
	messages := gjson.GetBytes(body, "messages")
	if !messages.IsArray() {
		messages = gjson.GetBytes(body, "input")
	}

	if !messages.IsArray() {
		return false
	}

	var (
		last  string
		count int
	)

	messages.ForEach(func(_, item gjson.Result) bool {
		if item.Get("role").String() == "user" {
			last = contentText(item.Get("content"))
			count++
		}

		return true
	})

	if _, ok := HarnessTitleOpeningText(cleanText(last)); ok {
		return true
	}

	return count == 1 && len(messages.Array()) == 1 && strings.Contains(last, "<session>") && asksOnlyForTitle(body)
}

func asksOnlyForTitle(body []byte) bool {
	properties := gjson.GetBytes(body, "output_config.format.schema.properties").Map()
	_, ok := properties["title"]

	return ok && len(properties) == 1
}

// IsSecurityCheck reports whether Claude Code's auto mode sent this request to have an action reviewed.
// The messages quote the conversation, so only the system prompt identifies it.
func IsSecurityCheck(body []byte) bool {
	return strings.Contains(contentText(gjson.GetBytes(body, "system")), "You are a security monitor for autonomous AI coding agents")
}

// TitleFromResponse returns the title in the response to a title request. The caller must sanitize it.
// It reads Anthropic Messages, OpenAI Responses and Chat Completions bodies.
func TitleFromResponse(body []byte) (string, bool) {
	var parts []string

	collect := func(blocks gjson.Result) {
		blocks.ForEach(func(_, block gjson.Result) bool {
			if t := block.Get("type").String(); t == "text" || t == "output_text" {
				parts = append(parts, block.Get("text").String())
			}

			return true
		})
	}

	collect(gjson.GetBytes(body, "content"))
	gjson.GetBytes(body, "output").ForEach(func(_, item gjson.Result) bool {
		if item.Get("type").String() == "message" {
			collect(item.Get("content"))
		}

		return true
	})

	text := strings.Join(parts, "")
	if text == "" {
		text = gjson.GetBytes(body, "choices.0.message.content").String()
	}

	text = strings.TrimSpace(text)
	if fenced, ok := strings.CutPrefix(text, "```"); ok {
		text = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(fenced, "json"), "```"))
	}

	if strings.HasPrefix(text, "{") {
		var named struct {
			Title string `json:"title"`
		}
		if json.Unmarshal([]byte(text), &named) != nil {
			return "", false
		}

		text = strings.TrimSpace(named.Title)
	}

	return text, text != ""
}
