// 职责: 验证消息规范化、content_hash 和 prefix_hash 链的稳定性。
// 关联文件:
//
//	internal/server/chathistory/normalize.go
package chathistory

import (
	"encoding/base64"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/llm"
)

func ptr[T any](v T) *T { return &v }

func textMsg(role, text string) llm.Message {
	return llm.Message{Role: role, Content: llm.MessageContent{Content: ptr(text)}}
}

func TestContentHashFormat(t *testing.T) {
	h := ContentHash(textMsg("user", "hi"))
	require.Len(t, h, 64)
	require.Equal(t, h, ContentHash(textMsg("user", "hi")))
	require.NotEqual(t, h, ContentHash(textMsg("system", "hi")))
	require.Equal(t, ContentHash(textMsg("system", "hi")), ContentHash(textMsg("developer", "hi")))
}

func TestContentHashIgnoresReasoningAndSignature(t *testing.T) {
	base := textMsg("assistant", "answer")
	with := base
	with.ReasoningContent = ptr("think")
	with.Reasoning = ptr("think2")
	with.ReasoningSignature = ptr("sig")
	with.ReasoningItems = []llm.ReasoningItem{{ID: "r1", Content: "c", Signature: "s"}}
	with.RedactedReasoningContent = ptr("red")
	require.Equal(t, ContentHash(base), ContentHash(with))
}

func TestContentHashIgnoresToolCallIDs(t *testing.T) {
	mk := func(id, name, args string) llm.Message {
		return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: id, Type: "function", Function: llm.FunctionCall{Name: name, Arguments: args}}}}
	}
	require.Equal(t, ContentHash(mk("a", "f", `{"x":1}`)), ContentHash(mk("b", "f", `{"x":1}`)))
	require.NotEqual(t, ContentHash(mk("a", "f", `{"x":1}`)), ContentHash(mk("a", "g", `{"x":1}`)))
	require.NotEqual(t, ContentHash(mk("a", "f", `{"x":1}`)), ContentHash(mk("a", "f", `{"x":2}`)))

	res := func(id string) llm.Message {
		m := textMsg("tool", "result")
		m.ToolCallID = ptr(id)
		return m
	}
	require.Equal(t, ContentHash(res("1")), ContentHash(res("2")))
	require.NotEqual(t, ContentHash(res("1")), ContentHash(textMsg("tool", "other")))
}

func TestContentHashToolArgsKeyOrder(t *testing.T) {
	mk := func(args string) llm.Message {
		return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{Function: llm.FunctionCall{Name: "f", Arguments: args}}}}
	}
	require.Equal(t, ContentHash(mk(`{"a":1,"b":2}`)), ContentHash(mk(`{"b":2,"a":1}`)))
	require.Equal(t, ContentHash(mk(`{"o":{"y":1,"x":2}}`)), ContentHash(mk(`{ "o": {"x":2,"y":1} }`)))
	require.NotEqual(t, ContentHash(mk(`{not json`)), ContentHash(mk(`{not  json`)))
	require.Equal(t, ContentHash(mk(`{not json`)), ContentHash(mk(`{not json`)))
}

func TestContentHashWhitespace(t *testing.T) {
	require.Equal(t, ContentHash(textMsg("user", "  hi\n\n there ")), ContentHash(textMsg("user", "hi there")))
	a := llm.Message{Role: "user", Content: llm.MessageContent{MultipleContent: []llm.MessageContentPart{
		{Type: "text", Text: ptr("hi")}, {Type: "text", Text: ptr("  \n ")}, {Type: "text", Text: ptr("there")},
	}}}
	b := llm.Message{Role: "user", Content: llm.MessageContent{MultipleContent: []llm.MessageContentPart{
		{Type: "text", Text: ptr("hi")}, {Type: "text", Text: ptr("there")},
	}}}
	require.Equal(t, ContentHash(a), ContentHash(b))
}

func TestContentHashStringEqualsSingleTextPart(t *testing.T) {
	s := textMsg("user", "hello")
	p := llm.Message{Role: "user", Content: llm.MessageContent{MultipleContent: []llm.MessageContentPart{{Type: "text", Text: ptr("hello")}}}}
	require.Equal(t, ContentHash(s), ContentHash(p))
}

func TestContentHashIgnoresCacheControl(t *testing.T) {
	a := textMsg("user", "x")
	b := textMsg("user", "x")
	b.CacheControl = &llm.CacheControl{Type: "ephemeral"}
	require.Equal(t, ContentHash(a), ContentHash(b))
	pa := llm.Message{Role: "user", Content: llm.MessageContent{MultipleContent: []llm.MessageContentPart{{Type: "text", Text: ptr("x")}}}}
	pb := llm.Message{Role: "user", Content: llm.MessageContent{MultipleContent: []llm.MessageContentPart{{Type: "text", Text: ptr("x"), CacheControl: &llm.CacheControl{Type: "ephemeral"}}}}}
	require.Equal(t, ContentHash(pa), ContentHash(pb))
}

func imgMsg(url string) llm.Message {
	return llm.Message{Role: "user", Content: llm.MessageContent{MultipleContent: []llm.MessageContentPart{{Type: "image_url", ImageURL: &llm.ImageURL{URL: url}}}}}
}

func TestContentHashInlineImageBySHA(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString([]byte("pixels"))
	require.Equal(t, ContentHash(imgMsg("data:image/png;base64,"+b64)), ContentHash(imgMsg("data:image/jpeg;base64,"+b64)))
	other := base64.StdEncoding.EncodeToString([]byte("pixels2"))
	require.NotEqual(t, ContentHash(imgMsg("data:image/png;base64,"+b64)), ContentHash(imgMsg("data:image/png;base64,"+other)))
}

type panicTransport struct{}

func (panicTransport) RoundTrip(*http.Request) (*http.Response, error) { panic("network used") }

func TestContentHashURLImageByURL(t *testing.T) {
	orig := http.DefaultTransport
	http.DefaultTransport = panicTransport{}
	defer func() { http.DefaultTransport = orig }()
	a := ContentHash(imgMsg("https://example.com/a.png"))
	require.Equal(t, a, ContentHash(imgMsg("https://example.com/a.png")))
	require.NotEqual(t, a, ContentHash(imgMsg("https://example.com/b.png")))
}

func TestContentHashOtherPartTypesNotDropped(t *testing.T) {
	mk := func(p llm.MessageContentPart) llm.Message {
		return llm.Message{Role: "user", Content: llm.MessageContent{MultipleContent: []llm.MessageContentPart{p}}}
	}
	empty := ContentHash(llm.Message{Role: "user"})
	parts := []llm.MessageContentPart{
		{Type: "video_url", VideoURL: &llm.VideoURL{URL: "https://e.com/v.mp4"}},
		{Type: "document", Document: &llm.DocumentURL{URL: "https://e.com/d.pdf"}},
		{Type: "document", Document: &llm.DocumentURL{FileID: "file-1"}},
		{Type: "input_audio", InputAudio: &llm.InputAudio{Format: "wav", Data: base64.StdEncoding.EncodeToString([]byte("snd"))}},
		{Type: "compaction", Compact: &llm.CompactContent{ID: "c1", EncryptedContent: "enc"}},
	}
	seen := map[string]bool{empty: true}
	for _, p := range parts {
		h := ContentHash(mk(p))
		require.False(t, seen[h], p.Type)
		seen[h] = true
	}
	// compaction id does not matter
	c2 := parts[4]
	c2.Compact = &llm.CompactContent{ID: "c2", EncryptedContent: "enc"}
	c2.ID = "x"
	require.Equal(t, ContentHash(mk(parts[4])), ContentHash(mk(c2)))
}

func TestPrefixHashesSkipAnswers(t *testing.T) {
	sys, u1, a1, u2 := textMsg("system", "s"), textMsg("user", "q1"), textMsg("assistant", "a1"), textMsg("user", "q2")
	h := PrefixHashes([]llm.Message{sys, u1, a1, u2})
	require.Len(t, h, 4)
	require.Equal(t, NextPrefixHash("", ContentHash(sys)), h[0])
	require.Equal(t, h[1], h[2])
	require.Equal(t, NextPrefixHash(h[1], ContentHash(u2)), h[3])

	h2 := PrefixHashes([]llm.Message{sys, u1, textMsg("assistant", "totally different"), u2})
	require.Equal(t, h[3], h2[3])

	// leading answer has empty prefix
	h3 := PrefixHashes([]llm.Message{a1, u1})
	require.Equal(t, "", h3[0])
	require.Empty(t, PrefixHashes(nil))
	require.True(t, IsAnswer(a1))
	require.False(t, IsAnswer(u1))
}
