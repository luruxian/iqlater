// 职责: 识别未传会话号的客户端：按“项目 + API Key + 对话开场”派生会话，按最后一条员工发言派生轮次。
// 关联文件:
//   internal/tracing/clientsession/clientsession.go
//   internal/tracing/clientsession/humanturn.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   只在 Codex、Claude Code、OpenCode 都未命中时运行，不能改变这三者的识别结果。
//   只对对话接口生效（openingPaths）；TTS、审核等接口的字符串 input 不能建成会话。
//   开场在每轮请求里原样重复，所以摘要必须对 cache_control 移动、单段文本的两种写法、<system-reminder> 变化保持不变。
//   第一条员工消息是客户端注入的固定内容时继续往后拼，否则同一目录下的所有对话会并成一个会话。
//   摘要公式一旦上线不能改，否则已有会话在升级后会断开。
//   deepseek-harness 的起标题请求按其中 seq 最小的员工消息还原开场，挂到所属对话下并标为辅助；还原写法必须与正式对话第一条消息的规范化结果一致。

package clientsession

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
)

// openingInjectedPrefixes 是客户端以员工身份注入的固定内容的开头；以此开头的文字不算员工自己的内容。
var openingInjectedPrefixes = []string{
	"<system-reminder", "<environment_context>", "<user_instructions>", "<session-context",
	"<turn_aborted>", "<user_shell_command>", "<task-notification>", "<subagent-notification>",
}

// openingPaths 是对话接口；语音、审核、图片等接口的 input 不是对话开场。
var openingPaths = map[string]bool{
	"/v1/chat/completions": true, "/v1/messages": true, "/anthropic/v1/messages": true,
	"/v1/responses": true, "/v1/responses/compact": true,
}

// openingMediaTypes 是员工附带的图片、文件、音频块类型。
var openingMediaTypes = map[string]bool{
	"image": true, "image_url": true, "input_image": true, "document": true,
	"file": true, "input_file": true, "input_audio": true,
}

// openingDigest 返回对话开场规范化后的 sha256（hex）。找不到员工开场时返回 false。
func openingDigest(body []byte) (string, bool) {
	opening, ok := openingMessages(body)
	if !ok {
		return "", false
	}

	return digestOpening(opening), true
}

// digestOpening 返回开场消息逐条规范化、以换行连接后的 sha256（hex）。
func digestOpening(opening []string) string {
	parts := make([]string, 0, len(opening))
	for _, raw := range opening {
		parts = append(parts, string(normalizeOpeningMessage([]byte(raw))))
	}

	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))

	return hex.EncodeToString(sum[:])
}

// dshTitlePrefix 是 deepseek-harness 起标题请求的固定开头，后面跟员工消息的 JSON 数组。
const dshTitlePrefix = "Generate the session title from this JSON array of human messages:"

// dshTitleOpening 识别 deepseek-harness 的起标题请求，返回它所属对话的开场摘要：
// 取数组中 seq 最小的员工消息，按正式对话第一条消息的写法还原后计算。不是这种请求或解析失败时返回 false。
func dshTitleOpening(body []byte) (string, bool) {
	messages := gjson.GetBytes(body, "messages")
	if !messages.IsArray() {
		return "", false
	}

	items := messages.Array()
	if len(items) != 1 || items[0].Get("role").String() != "user" {
		return "", false
	}

	text, ok := HarnessTitleOpeningText(cleanText(contentText(items[0].Get("content"))))
	if !ok {
		return "", false
	}

	raw, err := json.Marshal(map[string]string{"role": "user", "content": text})
	if err != nil {
		return "", false
	}

	return digestOpening([]string{string(raw)}), true
}

// HarnessTitleOpeningText extracts the earliest human message from a Harness title prompt.
// Responses and Messages share the prompt but not the request envelope.
func HarnessTitleOpeningText(text string) (string, bool) {
	rest, found := strings.CutPrefix(strings.TrimSpace(text), dshTitlePrefix)
	if !found {
		return "", false
	}

	var humans []struct {
		Seq  *int64  `json:"seq"`
		Text *string `json:"text"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(rest)), &humans); err != nil {
		return "", false
	}

	first := -1
	for i, h := range humans {
		if h.Seq == nil || h.Text == nil {
			continue
		}

		if first < 0 || *h.Seq < *humans[first].Seq {
			first = i
		}
	}

	if first < 0 {
		return "", false
	}

	return *humans[first].Text, true
}

// openingMessages 返回构成开场的消息原文（JSON）。
func openingMessages(body []byte) ([]string, bool) {
	var items []gjson.Result

	if messages := gjson.GetBytes(body, "messages"); messages.IsArray() {
		items = messages.Array()
	} else {
		input := gjson.GetBytes(body, "input")
		switch {
		case input.Type == gjson.String:
			return []string{input.Raw}, true
		case input.IsArray():
			items = input.Array()
		}
	}

	start := -1
	for i, item := range items {
		if isMessageItem(item) && item.Get("role").String() == "user" {
			start = i
			break
		}
	}

	if start < 0 {
		return nil, false
	}

	first := items[start]
	if hasOwnContent(first.Get("content")) {
		return []string{first.Raw}, true
	}

	opening := []string{first.Raw}
	for _, item := range items[start+1:] {
		if !isMessageItem(item) {
			break
		}

		role := item.Get("role").String()
		if role == "system" || role == "developer" {
			continue
		}

		if role != "user" || hasToolResult(item.Get("content")) {
			break
		}

		opening = append(opening, item.Raw)
		if hasOwnContent(item.Get("content")) {
			return opening, true
		}
	}

	return opening[:1], true
}

// isMessageItem 判断条目是消息（Responses 的 input 里还有工具调用输出等其他条目）。
func isMessageItem(item gjson.Result) bool {
	typ := item.Get("type").String()
	return typ == "" || typ == "message"
}

// hasOwnContent 判断消息内容里有员工自己的文字或附件，而不只是客户端注入的固定内容。
func hasOwnContent(content gjson.Result) bool {
	media := false

	if content.IsArray() {
		content.ForEach(func(_, block gjson.Result) bool {
			if openingMediaTypes[block.Get("type").String()] {
				media = true
				return false
			}

			return true
		})
	}

	if media {
		return true
	}

	text := cleanText(contentText(content))
	if text == "" {
		return false
	}

	for _, prefix := range openingInjectedPrefixes {
		if strings.HasPrefix(text, prefix) {
			return false
		}
	}

	return true
}

// normalizeOpeningMessage 去掉 cache_control 和 <system-reminder>，把单段文本数组写成字符串，按 key 排序输出。
func normalizeOpeningMessage(raw []byte) []byte {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}

	out, err := json.Marshal(normalizeOpeningValue(v))
	if err != nil {
		return raw
	}

	return out
}

func normalizeOpeningValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		delete(x, "cache_control")

		for k, child := range x {
			x[k] = normalizeOpeningValue(child)
		}

		if text, ok := singleTextBlock(x["content"]); ok {
			x["content"] = text
		}

		return x
	case []any:
		for i, child := range x {
			x[i] = normalizeOpeningValue(child)
		}

		return x
	case string:
		return cleanText(x)
	default:
		return v
	}
}

// singleTextBlock 判断 content 是否为只含一段文本的数组，是则返回那段文本。
func singleTextBlock(content any) (string, bool) {
	blocks, ok := content.([]any)
	if !ok || len(blocks) != 1 {
		return "", false
	}

	block, ok := blocks[0].(map[string]any)
	if !ok || len(block) != 2 {
		return "", false
	}

	if typ, _ := block["type"].(string); typ != "text" && typ != "input_text" {
		return "", false
	}

	text, ok := block["text"].(string)

	return text, ok
}

// OpeningClient 是开场识别结果的 Client 值。
const OpeningClient = "opening"

// recognizeOpening 是兜底识别器：没有 API Key 或找不到员工开场时返回 false。
func recognizeOpening(req Request) (Result, bool) {
	if req.APIKeyID == 0 || !openingPaths[req.Path] {
		return Result{}, false
	}

	kind := KindUser

	digest, ok := dshTitleOpening(req.Body)
	if ok {
		kind = KindAuxiliary
	} else if digest, ok = openingDigest(req.Body); !ok {
		return Result{}, false
	}

	threadID := openingThreadID(req.ProjectID, req.APIKeyID, digest)

	traceID := ""
	if ordinal, text, ok := lastHumanTurn(req.Body); ok {
		traceID = deriveTurnID("gn-", req.ProjectID, threadID, ordinal, text)
	}

	return Result{
		Client:          OpeningClient,
		ThreadID:        threadID,
		TraceID:         traceID,
		Kind:            kind,
		VendorSessionID: threadID,
	}, true
}

// openingThreadID 返回 "gn-" + hex(sha256("projectID|apiKeyID|digest"))[:32]。
func openingThreadID(projectID, apiKeyID int, digest string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d|%d|%s", projectID, apiKeyID, digest)))
	return "gn-" + hex.EncodeToString(sum[:])[:32]
}
