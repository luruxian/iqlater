// 职责: 验证 Anthropic document 块（PDF 与纯文本）在入站和出站转换中不被丢弃，包括用户消息与 tool_result 内的文档。
// 关联文件:
//   llm/transformer/anthropic/inbound_convert.go
//   llm/transformer/anthropic/outbound_convert.go
//   internal/server/chathistory/attachments.go
// 注意事项:
//   入站产出的 document 片段必须是 data URL，聊天履历才能把 PDF 存进对象存储。
//   Anthropic 的 base64 document 只接受 PDF，text/* 文档出站时必须还原成 text source。

package anthropic

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
)

const testPDFBase64 = "JVBERi0xLjQK"

func inboundRequest(t *testing.T, body string) *llm.Request {
	t.Helper()

	result, err := NewInboundTransformer().TransformRequest(t.Context(), &httpclient.Request{
		Headers: http.Header{"Content-Type": []string{"application/json"}},
		Body:    []byte(body),
	})
	require.NoError(t, err)

	return result
}

func outboundMessages(t *testing.T, messages []llm.Message) []MessageParam {
	t.Helper()

	outbound, err := NewOutboundTransformer("https://api.anthropic.com", "test-api-key")
	require.NoError(t, err)

	result, err := outbound.TransformRequest(t.Context(), &llm.Request{
		Model:     "claude-sonnet-4-5",
		MaxTokens: lo.ToPtr(int64(1024)),
		Messages:  messages,
	})
	require.NoError(t, err)

	var req MessageRequest
	require.NoError(t, json.Unmarshal(result.Body, &req))

	return req.Messages
}

// Claude Code attaches PDFs as document blocks in user messages. Dropping them
// means the model never sees the file and chat history cannot store it.
func TestInboundTransformer_UserDocumentBlock(t *testing.T) {
	req := inboundRequest(t, `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"messages": [{
			"role": "user",
			"content": [
				{"type": "document", "title": "report.pdf", "source": {"type": "base64", "media_type": "application/pdf", "data": "`+testPDFBase64+`"}},
				{"type": "text", "text": "summarize"}
			]
		}]
	}`)

	require.Len(t, req.Messages, 1)
	parts := req.Messages[0].Content.MultipleContent
	require.Len(t, parts, 2)
	require.Equal(t, "document", parts[0].Type)
	require.NotNil(t, parts[0].Document)
	require.Equal(t, "data:application/pdf;base64,"+testPDFBase64, parts[0].Document.URL)
	require.Equal(t, "application/pdf", parts[0].Document.MIMEType)
	require.Equal(t, "report.pdf", parts[0].Document.Filename)
	require.Equal(t, "text", parts[1].Type)
}

// Claude Code's Read tool returns a PDF as a document block inside tool_result.
func TestInboundTransformer_ToolResultDocumentBlock(t *testing.T) {
	req := inboundRequest(t, `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"messages": [{
			"role": "user",
			"content": [{
				"type": "tool_result",
				"tool_use_id": "toolu_1",
				"content": [
					{"type": "text", "text": "PDF file read: a.pdf"},
					{"type": "document", "source": {"type": "base64", "media_type": "application/pdf", "data": "`+testPDFBase64+`"}}
				]
			}]
		}]
	}`)

	require.Len(t, req.Messages, 1)
	require.Equal(t, "tool", req.Messages[0].Role)
	parts := req.Messages[0].Content.MultipleContent
	require.Len(t, parts, 2)
	require.Equal(t, "document", parts[1].Type)
	require.NotNil(t, parts[1].Document)
	require.Equal(t, "data:application/pdf;base64,"+testPDFBase64, parts[1].Document.URL)
	require.Equal(t, "application/pdf", parts[1].Document.MIMEType)
}

// A PDF referenced by URL keeps the URL.
func TestInboundTransformer_URLDocumentBlock(t *testing.T) {
	req := inboundRequest(t, `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"messages": [{
			"role": "user",
			"content": [
				{"type": "document", "source": {"type": "url", "url": "https://example.com/a.pdf"}},
				{"type": "text", "text": "summarize"}
			]
		}]
	}`)

	parts := req.Messages[0].Content.MultipleContent
	require.Len(t, parts, 2)
	require.Equal(t, "document", parts[0].Type)
	require.Equal(t, "https://example.com/a.pdf", parts[0].Document.URL)
}

// Sending to an Anthropic upstream must turn the document part back into a
// document block, in both user content and tool results.
func TestOutboundTransformer_DocumentBlocks(t *testing.T) {
	doc := llm.MessageContentPart{
		Type: "document",
		Document: &llm.DocumentURL{
			URL:      "data:application/pdf;base64," + testPDFBase64,
			MIMEType: "application/pdf",
			Filename: "report.pdf",
		},
	}

	msgs := outboundMessages(t, []llm.Message{
		{
			Role: "user",
			Content: llm.MessageContent{MultipleContent: []llm.MessageContentPart{
				doc,
				{Type: "text", Text: lo.ToPtr("summarize")},
			}},
		},
		{
			Role: "assistant",
			ToolCalls: []llm.ToolCall{{
				ID: "toolu_1", Type: "function",
				Function: llm.FunctionCall{Name: "Read", Arguments: `{}`},
			}},
		},
		{
			Role:       "tool",
			ToolCallID: lo.ToPtr("toolu_1"),
			Content: llm.MessageContent{MultipleContent: []llm.MessageContentPart{
				{Type: "text", Text: lo.ToPtr("PDF file read")},
				doc,
			}},
		},
	})

	require.Len(t, msgs, 3)

	userBlocks := msgs[0].Content.MultipleContent
	require.Len(t, userBlocks, 2)
	require.Equal(t, "document", userBlocks[0].Type)
	require.NotNil(t, userBlocks[0].Source)
	require.Equal(t, "base64", userBlocks[0].Source.Type)
	require.Equal(t, "application/pdf", userBlocks[0].Source.MediaType)
	require.Equal(t, testPDFBase64, userBlocks[0].Source.Data)
	require.Equal(t, "report.pdf", userBlocks[0].Title)

	toolBlocks := msgs[2].Content.MultipleContent
	require.Len(t, toolBlocks, 1)
	require.Equal(t, "tool_result", toolBlocks[0].Type)
	inner := toolBlocks[0].Content.MultipleContent
	require.Len(t, inner, 2)
	require.Equal(t, "document", inner[1].Type)
	require.Equal(t, testPDFBase64, inner[1].Source.Data)
}

// A document referenced by URL goes out as a url source.
func TestOutboundTransformer_URLDocumentBlock(t *testing.T) {
	msgs := outboundMessages(t, []llm.Message{{
		Role: "user",
		Content: llm.MessageContent{MultipleContent: []llm.MessageContentPart{{
			Type:     "document",
			Document: &llm.DocumentURL{URL: "https://example.com/a.pdf"},
		}}},
	}})

	blocks := msgs[0].Content.MultipleContent
	require.Len(t, blocks, 1)
	require.Equal(t, "document", blocks[0].Type)
	require.Equal(t, "url", blocks[0].Source.Type)
	require.Equal(t, "https://example.com/a.pdf", blocks[0].Source.URL)
}

// Plain-text files (.txt, .json, ...) arrive as a text source with raw text in
// data. They must survive as a text/plain data URL instead of being skipped.
func TestInboundTransformer_TextDocumentBlock(t *testing.T) {
	req := inboundRequest(t, `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"messages": [{
			"role": "user",
			"content": [
				{"type": "document", "title": "openapi.json", "source": {"type": "text", "media_type": "text/plain", "data": "{\"a\": 1}"}},
				{"type": "text", "text": "summarize"}
			]
		}]
	}`)

	parts := req.Messages[0].Content.MultipleContent
	require.Len(t, parts, 2)
	require.Equal(t, "document", parts[0].Type)
	require.NotNil(t, parts[0].Document)
	require.Equal(t, "text/plain", parts[0].Document.MIMEType)
	require.Equal(t, "openapi.json", parts[0].Document.Filename)
	require.Equal(t,
		"data:text/plain;base64,"+base64.StdEncoding.EncodeToString([]byte(`{"a": 1}`)),
		parts[0].Document.URL,
	)
}

func TestInboundTransformer_ToolResultTextDocumentBlock(t *testing.T) {
	req := inboundRequest(t, `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": "read it"},
			{"role": "assistant", "content": [{"type": "tool_use", "id": "toolu_1", "name": "Read", "input": {}}]},
			{"role": "user", "content": [{
				"type": "tool_result",
				"tool_use_id": "toolu_1",
				"content": [{"type": "document", "source": {"type": "text", "media_type": "text/plain", "data": "hello"}}]
			}]}
		]
	}`)

	var toolMsg *llm.Message
	for i := range req.Messages {
		if req.Messages[i].Role == "tool" {
			toolMsg = &req.Messages[i]
		}
	}

	require.NotNil(t, toolMsg)
	parts := toolMsg.Content.MultipleContent
	require.Len(t, parts, 1)
	require.Equal(t, "document", parts[0].Type)
	require.Equal(t, "data:text/plain;base64,aGVsbG8=", parts[0].Document.URL)
}

// Anthropic rejects text/plain in a base64 source, so a text document must go
// out as a text source carrying the decoded text.
func TestOutboundTransformer_TextDocumentBlock(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want string
	}{
		{name: "base64", url: "data:text/plain;base64,aGVsbG8=", want: "hello"},
		{name: "percent encoded", url: "data:text/plain,a%20b", want: "a b"},
		{name: "charset parameter", url: "data:text/plain;charset=utf-8;base64,aGVsbG8=", want: "hello"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msgs := outboundMessages(t, []llm.Message{{
				Role: "user",
				Content: llm.MessageContent{MultipleContent: []llm.MessageContentPart{{
					Type:     "document",
					Document: &llm.DocumentURL{URL: tt.url, Filename: "notes.txt"},
				}}},
			}})

			blocks := msgs[0].Content.MultipleContent
			require.Len(t, blocks, 1)
			require.Equal(t, "document", blocks[0].Type)
			require.Equal(t, "notes.txt", blocks[0].Title)
			require.Equal(t, "text", blocks[0].Source.Type)
			require.Equal(t, "text/plain", blocks[0].Source.MediaType)
			require.Equal(t, tt.want, blocks[0].Source.Data)
		})
	}
}

// A JSON file with non-ASCII text, commas and quotes must reach the upstream
// byte for byte after inbound and outbound conversion.
func TestTextDocumentBlock_RoundTrip(t *testing.T) {
	original := `{"title": "石油价格", "tags": ["a,b", "c"]}`

	body, err := json.Marshal(map[string]any{
		"model":      "claude-sonnet-4-5",
		"max_tokens": 1024,
		"messages": []any{map[string]any{
			"role": "user",
			"content": []any{
				map[string]any{
					"type":   "document",
					"source": map[string]any{"type": "text", "media_type": "text/plain", "data": original},
				},
				map[string]any{"type": "text", "text": "look"},
			},
		}},
	})
	require.NoError(t, err)

	req := inboundRequest(t, string(body))
	msgs := outboundMessages(t, req.Messages)

	blocks := msgs[0].Content.MultipleContent
	require.Len(t, blocks, 2)
	require.Equal(t, "document", blocks[0].Type)
	require.Equal(t, "text", blocks[0].Source.Type)
	require.Equal(t, original, blocks[0].Source.Data)
}

// An undecodable text data URL is dropped rather than sent as garbage; a
// message left with nothing else must fail loudly.
func TestOutboundTransformer_InvalidTextDocumentRejected(t *testing.T) {
	outbound, err := NewOutboundTransformer("https://api.anthropic.com", "test-api-key")
	require.NoError(t, err)

	_, err = outbound.TransformRequest(t.Context(), &llm.Request{
		Model:     "claude-sonnet-4-5",
		MaxTokens: lo.ToPtr(int64(1024)),
		Messages: []llm.Message{{
			Role: "user",
			Content: llm.MessageContent{MultipleContent: []llm.MessageContentPart{{
				Type:     "document",
				Document: &llm.DocumentURL{URL: "data:text/plain;base64,!!!"},
			}}},
		}},
	})
	require.Error(t, err)
}
