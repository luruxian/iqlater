// 职责: 验证按开场内容派生摘要与开场识别器的会话、轮次编号。
// 关联文件:
//   internal/tracing/clientsession/opening.go
//   internal/tracing/clientsession/clientsession.go

package clientsession

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpeningDigest_StableAcrossTurns(t *testing.T) {
	t1 := `{"messages":[{"role":"system","content":"sys"},{"role":"user","content":"写个排序"}]}`
	t2 := `{"messages":[{"role":"system","content":"sys"},{"role":"user","content":"写个排序"},{"role":"assistant","content":"好"},{"role":"user","content":"改成降序"}]}`
	t3 := `{"messages":[{"role":"user","content":"写个排序"},{"role":"assistant","content":[{"type":"tool_use","id":"a","name":"x","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"ok"}]}]}`
	d1, ok1 := openingDigest([]byte(t1))
	d2, ok2 := openingDigest([]byte(t2))
	d3, ok3 := openingDigest([]byte(t3))
	require.True(t, ok1 && ok2 && ok3)
	require.Equal(t, d1, d2)
	require.Equal(t, d1, d3)
	require.Len(t, d1, 64)
}

func TestOpeningDigest_IgnoresCacheControlAndTextShape(t *testing.T) {
	plain := `{"messages":[{"role":"user","content":"hi"}]}`
	marked := `{"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}]}`
	d1, _ := openingDigest([]byte(plain))
	d2, _ := openingDigest([]byte(marked))
	require.Equal(t, d1, d2)
}

func TestOpeningDigest_IgnoresSystemReminder(t *testing.T) {
	a := `{"messages":[{"role":"user","content":"<system-reminder>x1</system-reminder>hi"}]}`
	b := `{"messages":[{"role":"user","content":"<system-reminder>x2</system-reminder>hi"}]}`
	d1, _ := openingDigest([]byte(a))
	d2, _ := openingDigest([]byte(b))
	require.Equal(t, d1, d2)
}

func TestOpeningDigest_InjectedFirstMessageExtendsOpening(t *testing.T) {
	a := `{"messages":[{"role":"user","content":"<environment_context>cwd=/p</environment_context>"},{"role":"user","content":"任务A"}]}`
	b := `{"messages":[{"role":"user","content":"<environment_context>cwd=/p</environment_context>"},{"role":"user","content":"任务B"}]}`
	d1, _ := openingDigest([]byte(a))
	d2, _ := openingDigest([]byte(b))
	require.NotEqual(t, d1, d2)
}

func TestOpeningDigest_InjectedThenAssistantFallsBackToFirst(t *testing.T) {
	a := `{"messages":[{"role":"user","content":"<environment_context>cwd=/p</environment_context>"},{"role":"assistant","content":"ok"},{"role":"user","content":"任务A"}]}`
	only := `{"messages":[{"role":"user","content":"<environment_context>cwd=/p</environment_context>"}]}`
	d1, ok := openingDigest([]byte(a))
	require.True(t, ok)
	d2, _ := openingDigest([]byte(only))
	require.Equal(t, d1, d2)
}

func TestOpeningDigest_ImageOnlyFirstMessageIsOwnContent(t *testing.T) {
	a := `{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"AAA"}}]},{"role":"user","content":"任务A"}]}`
	b := `{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"AAA"}}]},{"role":"user","content":"任务B"}]}`
	d1, _ := openingDigest([]byte(a))
	d2, _ := openingDigest([]byte(b))
	require.Equal(t, d1, d2) // 图片一条就是开场，后面的消息不参与
}

func TestOpeningDigest_ResponsesInput(t *testing.T) {
	arr1 := `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`
	arr2 := `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},{"type":"function_call_output","call_id":"c","output":"x"}]}`
	d1, ok1 := openingDigest([]byte(arr1))
	d2, ok2 := openingDigest([]byte(arr2))
	require.True(t, ok1 && ok2)
	require.Equal(t, d1, d2)

	s1, _ := openingDigest([]byte(`{"input":"问题1"}`))
	s2, _ := openingDigest([]byte(`{"input":"问题2"}`))
	require.NotEqual(t, s1, s2)
}

func TestOpeningDigest_NoOpening(t *testing.T) {
	for _, body := range []string{`{"model":"m"}`, `{"messages":[]}`, `{"messages":[{"role":"system","content":"s"}]}`} {
		_, ok := openingDigest([]byte(body))
		require.False(t, ok, body)
	}
}

func dshReq(apiKeyID int, body string) Request {
	return Request{Method: http.MethodPost, Path: "/anthropic/v1/messages", Header: http.Header{}, Body: []byte(body), ProjectID: 1, APIKeyID: apiKeyID}
}

func TestRecognizeOpening_ThreadStableTraceChangesPerHumanTurn(t *testing.T) {
	r1, ok1 := Recognize(dshReq(7, `{"messages":[{"role":"user","content":"写个排序"}]}`))
	r1b, _ := Recognize(dshReq(7, `{"messages":[{"role":"user","content":"写个排序"},{"role":"assistant","content":[{"type":"tool_use","id":"a","name":"x","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"ok"}]}]}`))
	r2, _ := Recognize(dshReq(7, `{"messages":[{"role":"user","content":"写个排序"},{"role":"assistant","content":"好"},{"role":"user","content":"改成降序"}]}`))
	require.True(t, ok1)
	require.Equal(t, OpeningClient, r1.Client)
	require.Equal(t, KindUser, r1.Kind)
	require.True(t, strings.HasPrefix(r1.ThreadID, "gn-"))
	require.Len(t, r1.ThreadID, 35)
	require.Equal(t, r1.ThreadID, r1.VendorSessionID)
	require.Equal(t, r1.ThreadID, r2.ThreadID)
	require.Equal(t, r1.TraceID, r1b.TraceID) // 工具往返仍是同一轮
	require.NotEqual(t, r1.TraceID, r2.TraceID)
	require.True(t, strings.HasPrefix(r1.TraceID, "gn-"))
}

func TestRecognizeOpening_DifferentAPIKeysDoNotCollide(t *testing.T) {
	body := `{"messages":[{"role":"user","content":"你好"}]}`
	a, _ := Recognize(dshReq(7, body))
	b, _ := Recognize(dshReq(8, body))
	require.NotEqual(t, a.ThreadID, b.ThreadID)
}

func TestRecognizeOpening_RequiresAPIKey(t *testing.T) {
	_, ok := Recognize(dshReq(0, `{"messages":[{"role":"user","content":"hi"}]}`))
	require.False(t, ok)
}

func TestRecognizeOpening_InvalidJSONNotRecognized(t *testing.T) {
	_, ok := Recognize(dshReq(7, `{"messages":[`))
	require.False(t, ok)
}

// 已能识别的三种客户端：开场识别开着（有 API Key）与关着（APIKeyID 为 0）时，识别结果必须完全相同。
func TestRecognizeOpening_NeverOverridesKnownClients(t *testing.T) {
	cc := dshReq(7, `{"metadata":{"user_id":"{\"device_id\":\"d\",\"account_uuid\":\"\",\"session_id\":\"f25958b8-e75c-455d-8b40-f006d87cc2a4\"}"},"messages":[{"role":"user","content":"hi"}]}`)

	cx := dshReq(7, `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
	cx.Path = "/v1/responses"
	cx.Header.Set("X-Codex-Window-Id", "w1")
	cx.Header.Set("X-Codex-Turn-Metadata", `{"thread_id":"T1","turn_id":"U1","session_id":"T1"}`)

	cxNoTurn := dshReq(7, `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
	cxNoTurn.Path = "/v1/responses"
	cxNoTurn.Header.Set("X-Codex-Turn-Metadata", `{"thread_id":"T1"}`)

	oc := dshReq(7, `{"messages":[{"role":"user","content":"hi"}]}`)
	oc.Path = "/v1/chat/completions"
	oc.Header.Set("X-Opencode-Session", "ses_1")

	cases := map[string]struct {
		req    Request
		client string
	}{
		"claude_code":        {cc, claudeCodeClient},
		"codex":              {cx, codexClient},
		"codex_without_turn": {cxNoTurn, codexClient},
		"opencode":           {oc, openCodeClient},
	}

	for name, tc := range cases {
		withKey, ok := Recognize(tc.req)
		require.True(t, ok, name)
		require.Equal(t, tc.client, withKey.Client, name)

		noKey := tc.req
		noKey.APIKeyID = 0
		without, ok := Recognize(noKey)
		require.True(t, ok, name)
		require.Equal(t, without, withKey, name)
	}
}

func TestRecognizeOpening_GoldenThreadID(t *testing.T) {
	r, _ := Recognize(dshReq(7, `{"messages":[{"role":"user","content":"hi"}]}`))
	require.Equal(t, "gn-c5609f3b1009f00adce4332f62689807", r.ThreadID)
}

func TestRecognizeOpening_OnlyConversationEndpoints(t *testing.T) {
	for _, path := range []string{"/v1/audio/speech", "/v1/moderations", "/v1/images/generations"} {
		req := dshReq(7, `{"model":"m","input":"你好","voice":"alloy"}`)
		req.Path = path
		_, ok := Recognize(req)
		require.False(t, ok, path)
	}

	for _, path := range []string{"/v1/chat/completions", "/v1/messages", "/anthropic/v1/messages", "/v1/responses", "/v1/responses/compact"} {
		req := dshReq(7, `{"messages":[{"role":"user","content":"hi"}]}`)
		req.Path = path
		_, ok := Recognize(req)
		require.True(t, ok, path)
	}
}

// deepseek-harness 的起标题请求（结构取自本地请求 594 / 595）。
const dshTitleBody = `{"model":"m","max_tokens":4096,"system":[{"text":"Create a concise title for an AI coding-assistant session from the supplied human messages.","type":"text"}],` +
	`"messages":[{"role":"user","content":[{"text":"Generate the session title from this JSON array of human messages:\n[{\"seq\":8,\"text\":\"你是谁？\"}]","type":"text","cache_control":{"type":"ephemeral"}}]}]}`

const dshFirstTurnBody = `{"model":"m","max_tokens":128000,"system":[{"text":"dsh sys","type":"text"}],"messages":[` +
	`{"role":"user","content":"你是谁？"},` +
	`{"role":"user","content":"<system-reminder>\nThe following information describes your current session\n</system-reminder>"}]}`

func TestRecognizeOpening_DshTitleJoinsConversationAsAuxiliary(t *testing.T) {
	conv, ok := Recognize(dshReq(7, dshFirstTurnBody))
	require.True(t, ok)
	require.Equal(t, KindUser, conv.Kind)

	title, ok := Recognize(dshReq(7, dshTitleBody))
	require.True(t, ok)
	require.Equal(t, OpeningClient, title.Client)
	require.Equal(t, KindAuxiliary, title.Kind)
	require.Equal(t, conv.ThreadID, title.ThreadID)
	require.Equal(t, conv.ThreadID, title.VendorSessionID)
	require.NotEmpty(t, title.TraceID)
	require.NotEqual(t, conv.TraceID, title.TraceID)
}

func TestRecognizeOpening_DshTitleUsesLowestSeq(t *testing.T) {
	body := `{"messages":[{"role":"user","content":"Generate the session title from this JSON array of human messages:\n[{\"seq\":12,\"text\":\"后来的问题\"},{\"seq\":8,\"text\":\"你是谁？\"}]"}]}`
	conv, _ := Recognize(dshReq(7, dshFirstTurnBody))
	title, ok := Recognize(dshReq(7, body))
	require.True(t, ok)
	require.Equal(t, conv.ThreadID, title.ThreadID)
	require.Equal(t, KindAuxiliary, title.Kind)
}

func TestRecognizeOpening_DshTitleUnparsableFallsBackToOpening(t *testing.T) {
	body := `{"messages":[{"role":"user","content":"Generate the session title from this JSON array of human messages:\nnot json"}]}`
	r, ok := Recognize(dshReq(7, body))
	require.True(t, ok)
	require.Equal(t, KindUser, r.Kind)

	plain, _ := openingDigest([]byte(body))
	require.Equal(t, openingThreadID(1, 7, plain), r.ThreadID)
}

func TestRecognizeOpening_DshTitleNeedsSingleMessage(t *testing.T) {
	body := `{"messages":[{"role":"user","content":"Generate the session title from this JSON array of human messages:\n[{\"seq\":8,\"text\":\"你是谁？\"}]"},{"role":"assistant","content":"x"},{"role":"user","content":"y"}]}`
	r, ok := Recognize(dshReq(7, body))
	require.True(t, ok)
	require.Equal(t, KindUser, r.Kind)
}
