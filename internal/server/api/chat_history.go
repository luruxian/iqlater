// 职责: 决定哪些 API handler 的 orchestrator 接入聊天履历：只接对话接口（spec 3.1）和 Playground。
// 关联文件:
//   internal/server/chathistory/service.go
//   internal/server/orchestrator/orchestrator.go
//   internal/server/api/openai.go
//   internal/server/api/anthropic.go
//   internal/server/api/playground.go
// 注意事项:
//   Embeddings、图片、视频、语音、Completions、Responses compact 不接入；compact 是压缩上下文的辅助调用。
//   Anthropic 的安全审查分类器从对话 orchestrator 复制而来，必须去掉履历 sink（见 safeguardsClassifierOrchestrator），
//   否则网关自己发起的审查调用会进入履历。

package api

import (
	"github.com/looplj/axonhub/internal/server/chathistory"
)

// attachChatHistory makes the orchestrators of hs record chat history to sink; a nil sink leaves them unchanged.
func attachChatHistory(sink chathistory.Sink, hs ...*ChatCompletionHandlers) {
	if sink == nil {
		return
	}

	for _, h := range hs {
		h.ChatCompletionOrchestrator = h.ChatCompletionOrchestrator.WithChatHistory(sink)
	}
}

// attachOpenAIChatHistory covers Chat Completions and Responses (HTTP and WebSocket share ResponseCompletionHandlers).
func attachOpenAIChatHistory(h *OpenAIHandlers, sink chathistory.Sink) {
	attachChatHistory(sink, h.ChatCompletionHandlers, h.ResponseCompletionHandlers)
}

// attachPlaygroundChatHistory covers the Playground chat.
func attachPlaygroundChatHistory(h *PlaygroundHandlers, sink chathistory.Sink) {
	if sink != nil {
		h.ChatCompletionOrchestrator = h.ChatCompletionOrchestrator.WithChatHistory(sink)
	}
}
