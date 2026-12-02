// 职责: 验证 HTTP 响应带上聊天履历的 AH-Chat-Request-Id / AH-Chat-Message-Id。
// 关联文件:
//
//	internal/server/api/chat.go
//	internal/server/orchestrator/orchestrator.go
package api

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/server/orchestrator"
)

func TestWriteChatHistoryHeaders(t *testing.T) {
	requestID, messageID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())

	h := http.Header{}
	writeChatHistoryHeaders(h, orchestrator.ChatCompletionResult{
		ChatHistoryRequestID: requestID,
		ChatHistoryMessageID: messageID,
	})
	require.Equal(t, requestID.String(), h.Get("AH-Chat-Request-Id"))
	require.Equal(t, messageID.String(), h.Get("AH-Chat-Message-Id"))
}

func TestWriteChatHistoryHeadersSkipsZeroIDs(t *testing.T) {
	h := http.Header{}
	writeChatHistoryHeaders(h, orchestrator.ChatCompletionResult{})
	require.Empty(t, h.Values("AH-Chat-Request-Id"))
	require.Empty(t, h.Values("AH-Chat-Message-Id"))

	// A failed or empty answer has no message ID; the request ID is still returned.
	requestID := uuid.Must(uuid.NewV7())
	writeChatHistoryHeaders(h, orchestrator.ChatCompletionResult{ChatHistoryRequestID: requestID})
	require.Equal(t, requestID.String(), h.Get("AH-Chat-Request-Id"))
	require.Empty(t, h.Values("AH-Chat-Message-Id"))
}
