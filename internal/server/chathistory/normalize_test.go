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

func billingHeader(cch string) string {
	return "x-anthropic-billing-header: cc_version=2.1.170.725; cc_entrypoint=claude-vscode; cch=" + cch + ";"
}

func TestContentHashIgnoresAnthropicBillingHeader(t *testing.T) {
	require.Equal(t, ContentHash(textMsg("system", billingHeader("2b0e6"))), ContentHash(textMsg("system", billingHeader("01e0c"))))

	parts := func(cch string) llm.Message {
		return llm.Message{Role: "system", Content: llm.MessageContent{MultipleContent: []llm.MessageContentPart{
			{Type: "text", Text: ptr(billingHeader(cch))}, {Type: "text", Text: ptr("You are Claude Code.")},
		}}}
	}
	require.Equal(t, ContentHash(parts("2b0e6")), ContentHash(parts("01e0c")))
	require.Equal(t, ContentHash(textMsg("system", "You are Claude Code.")), ContentHash(parts("2b0e6")))

	// 只认 system 里的 billing header，用户贴进来的同样文本照常参与哈希。
	require.NotEqual(t, ContentHash(textMsg("user", billingHeader("2b0e6"))), ContentHash(textMsg("user", billingHeader("01e0c"))))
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

func goldenMessages() []llm.Message {
	b64 := base64.StdEncoding.EncodeToString([]byte("pixels"))
	user := llm.Message{Role: "user", Content: llm.MessageContent{MultipleContent: []llm.MessageContentPart{
		{Type: "text", Text: ptr("  look <here>\n  & now ")},
		{Type: "image_url", ImageURL: &llm.ImageURL{URL: "data:image/png;base64," + b64}},
	}}}
	asst := llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.FunctionCall{Name: "get", Arguments: `{"b":2,"a":"<x>"}`}}}}
	tool := textMsg("tool", "ok  done")
	tool.ToolCallID = ptr("c1")

	return []llm.Message{textMsg("system", "Be brief."), user, asst, tool}
}

// 冻结格式的黄金向量：这些值变化意味着已存储数据无法再匹配。
func TestGoldenVectors(t *testing.T) {
	msgs := goldenMessages()
	want := []string{"7d7118a1f4d21a83279ba342a3368ec52482079a0f01f382456a14dbb68fb06d", "6589b845021976c7abd0e1ad2998595f0f5f05b73e67b6d5fada6483c6af92a2", "79b8f258161a8476613278d27d4b452c22832b885b7db389193956fc4fcf8caa", "d40ecfa858a742bae2095ab68098984b7a98baa7ab485167ba898635a71e0f3e"}
	for i, m := range msgs {
		require.Equal(t, want[i], ContentHash(m), "content hash %d", i)
	}

	wantPrefix := []string{"516bb29cc5c65bd792798f6103ea95b5b719f27424bd9ef486139691011d04a6", "5569719a54f768b3d87eac03d7264a0c00b390898e66dde69a7ac3f527af98a6", "5569719a54f768b3d87eac03d7264a0c00b390898e66dde69a7ac3f527af98a6", "0dea38882e51470c115f3e29c6b9b637e099ca5f4e61c7fac365d3c4a0f43a8c"}
	require.Equal(t, wantPrefix, PrefixHashes(msgs))
}
