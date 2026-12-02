// 职责: 验证聊天履历只接入对话接口和 Playground 的 orchestrator，安全审查分类器和停用的服务不接入。
// 关联文件:
//   internal/server/api/chat_history.go
//   internal/server/api/safeguards_classifier.go
//   internal/server/chathistory/service.go

package api

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/internal/server/chathistory"
	"github.com/looplj/axonhub/internal/server/orchestrator"
	"github.com/looplj/axonhub/llm/httpclient"
)

type nopChatHistorySink struct{ name string }

func (*nopChatHistorySink) Enqueue(*chathistory.Event) {}

func newChatHistoryTestOpenAIHandlers(t *testing.T, svc *chathistory.Service) *OpenAIHandlers {
	t.Helper()

	client := enttest.NewEntClient(t, "sqlite3", "file:ent?mode=memory&_fk=0")
	t.Cleanup(func() { _ = client.Close() })

	channelService, requestService, systemService, usageLogService := setupSpeechAPITestServices(t, client)

	return NewOpenAIHandlers(OpenAIHandlersParams{
		ChannelService:        channelService,
		RequestService:        requestService,
		SystemService:         systemService,
		UsageLogService:       usageLogService,
		HttpClient:            httpclient.NewHttpClient(),
		LiveStreamRegistry:    biz.NewLiveStreamRegistry(),
		ChannelLimiterManager: orchestrator.NewChannelLimiterManager(),
		ChatHistory:           svc,
	})
}

func TestOpenAIChatHistoryOnlyOnConversationEndpoints(t *testing.T) {
	h := newChatHistoryTestOpenAIHandlers(t, nil)

	sink := &nopChatHistorySink{name: "history"}
	attachOpenAIChatHistory(h, sink)

	recorded := map[string]*ChatCompletionHandlers{
		"chat completions": h.ChatCompletionHandlers,
		"responses":        h.ResponseCompletionHandlers,
	}
	for name, hs := range recorded {
		require.Equal(t, chathistory.Sink(sink), hs.ChatCompletionOrchestrator.ChatHistory, name)
	}

	skipped := map[string]*ChatCompletionHandlers{
		"completions":       h.CompletionHandlers,
		"responses compact": h.CompactHandlers,
		"embeddings":        h.EmbeddingHandlers,
		"moderations":       h.ModerationHandlers,
		"image generation":  h.ImageGenerationHandlers,
		"image edit":        h.ImageEditHandlers,
		"video":             h.VideoHandlers,
		"speech":            h.SpeechHandlers,
		"transcription":     h.TranscriptionHandlers,
	}
	for name, hs := range skipped {
		if hs != nil {
			require.Nil(t, hs.ChatCompletionOrchestrator.ChatHistory, name)
		}
	}
}

func TestDisabledChatHistoryServiceAttachesNothing(t *testing.T) {
	svc, err := chathistory.NewService(chathistory.DefaultConfig(), nil, "sqlite3", nil)
	require.NoError(t, err)

	h := newChatHistoryTestOpenAIHandlers(t, svc)
	require.Nil(t, h.ChatCompletionHandlers.ChatCompletionOrchestrator.ChatHistory)
	require.Nil(t, h.ResponseCompletionHandlers.ChatCompletionOrchestrator.ChatHistory)
}

func TestPlaygroundChatHistoryAttached(t *testing.T) {
	h := &PlaygroundHandlers{ChatCompletionOrchestrator: &orchestrator.ChatCompletionOrchestrator{}}

	attachPlaygroundChatHistory(h, nil)
	require.Nil(t, h.ChatCompletionOrchestrator.ChatHistory)

	sink := &nopChatHistorySink{name: "history"}
	attachPlaygroundChatHistory(h, sink)
	require.Equal(t, chathistory.Sink(sink), h.ChatCompletionOrchestrator.ChatHistory)
}

func TestSafeguardsClassifierRecordsNoChatHistory(t *testing.T) {
	sink := &nopChatHistorySink{name: "history"}
	parent := (&orchestrator.ChatCompletionOrchestrator{}).WithChatHistory(sink)

	classifier := safeguardsClassifierOrchestrator(parent)

	require.Nil(t, classifier.ChatHistory)
	require.Equal(t, chathistory.Sink(sink), parent.ChatHistory, "the parent keeps recording")
}
