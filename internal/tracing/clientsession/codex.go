// 职责: 识别 Codex 请求，依据客户端元数据得到会话、轮次与辅助调用归属。
// 关联文件:
//   internal/tracing/clientsession/clientsession.go
//   llm/transformer/openai/codex/headers.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   元数据按 请求体 client_metadata.x-codex-turn-metadata、client_metadata、请求头 的顺序取第一个可解析的 JSON 对象。
//   缺少 turn_id 时由 input 中最后一条用户消息派生，追加工具调用输出不改变结果。
package clientsession

import (
	"strings"

	"github.com/tidwall/gjson"

	"github.com/looplj/axonhub/llm/transformer/openai/codex"
)

const (
	codexClient    = "codex"
	subagentHeader = "X-Openai-Subagent"
)

func recognizeCodex(req Request) (Result, bool) {
	h := req.Header
	if strings.TrimSpace(h.Get(codex.TurnMetadataHeader)) == "" && strings.TrimSpace(h.Get(codex.WindowIDHeader)) == "" {
		return Result{}, false
	}

	meta := codexMetadata(req)
	field := func(key string) string { return strings.TrimSpace(meta.Get(key).String()) }

	vendorSession := codex.GetSessionIDFromHeaders(h)
	sessionID := field("session_id")
	ownThread := firstNonEmpty(
		field("thread_id"),
		sessionID,
		vendorSession,
		strings.TrimSpace(h.Get(codex.ThreadIDHeader)),
		strings.TrimSpace(gjson.GetBytes(req.Body, "prompt_cache_key").String()),
	)

	if ownThread == "" {
		return Result{}, false
	}

	subagent := strings.TrimSpace(h.Get(subagentHeader))
	source := field("thread_source")
	auxiliary := subagent != "" || (source != "" && source != "user" && source != "subagent")

	threadID := ownThread
	kind := KindUser

	if auxiliary {
		kind = KindAuxiliary

		collabRoot := ""
		if subagent == "collab_spawn" && field("thread_id") != sessionID {
			collabRoot = sessionID
		}

		threadID = firstNonEmpty(field("parent_thread_id"), field("forked_from_thread_id"), collabRoot, ownThread)
	}

	traceID := field("turn_id")
	if traceID == "" {
		if ordinal, text, ok := lastResponsesUserTurn(req.Body); ok {
			traceID = deriveTurnID("cx-", req.ProjectID, threadID, ordinal, text)
		}
	}

	return Result{
		Client:          codexClient,
		ThreadID:        threadID,
		TraceID:         traceID,
		Kind:            kind,
		VendorSessionID: firstNonEmpty(vendorSession, threadID),
	}, true
}

// codexMetadata 返回第一个能解析成 JSON 对象的元数据来源，都没有则返回零值 Result。
func codexMetadata(req Request) gjson.Result {
	if raw := gjson.GetBytes(req.Body, `client_metadata.x-codex-turn-metadata`); raw.Type == gjson.String {
		if m := gjson.Parse(raw.String()); m.IsObject() {
			return m
		}
	}

	if m := gjson.GetBytes(req.Body, "client_metadata"); m.IsObject() {
		return m
	}

	if raw := strings.TrimSpace(req.Header.Get(codex.TurnMetadataHeader)); raw != "" && gjson.Valid(raw) {
		if m := gjson.Parse(raw); m.IsObject() {
			return m
		}
	}

	return gjson.Result{}
}

// lastResponsesUserTurn 在 Responses 的 input 中找最后一条用户消息，
// 返回它在用户消息中的序号(从 1 起)与文字。
func lastResponsesUserTurn(body []byte) (ordinal int, text string, ok bool) {
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return 0, "", false
	}

	input.ForEach(func(_, item gjson.Result) bool {
		typ := item.Get("type").String()
		if (typ != "" && typ != "message") || item.Get("role").String() != "user" {
			return true
		}

		ordinal++
		text = responsesItemText(item.Get("content"))
		ok = true

		return true
	})

	return ordinal, text, ok
}

func responsesItemText(content gjson.Result) string {
	if content.Type == gjson.String {
		return content.String()
	}

	var sb strings.Builder

	content.ForEach(func(_, block gjson.Result) bool {
		if t := block.Get("type").String(); t == "input_text" || t == "text" {
			sb.WriteString(block.Get("text").String())
		}

		return true
	})

	return sb.String()
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}

	return ""
}
