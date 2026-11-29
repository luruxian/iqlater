// 职责: 验证 Codex 请求的会话、轮次与辅助调用识别。
// 关联文件:
//   internal/tracing/clientsession/codex.go
//   internal/tracing/clientsession/clientsession.go

package clientsession

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	sampleThread = "01a2272e-32fe-7bb1-bfc8-7b17cc7535fc"
	sampleTurn1  = "01a2272e-33c3-7502-9999-03d57775e870"
	sampleTurn2  = "01a22737-3df8-7942-8298-20314c1d0254"
)

func meta(t *testing.T, kv map[string]string) string {
	t.Helper()

	b, err := json.Marshal(kv)
	require.NoError(t, err)

	return string(b)
}

func codexReq(metadata string, body string) Request {
	h := http.Header{}
	h.Set("X-Codex-Window-Id", sampleThread+":0")

	if metadata != "" {
		h.Set("X-Codex-Turn-Metadata", metadata)
	}

	return Request{Method: http.MethodPost, Path: "/v1/responses", Header: h, Body: []byte(body), ProjectID: 1}
}

func TestCodex_UserTurnFromHeaderMetadata(t *testing.T) {
	m := meta(t, map[string]string{"session_id": sampleThread, "thread_id": sampleThread, "turn_id": sampleTurn1, "thread_source": "user"})
	got, ok := Recognize(codexReq(m, `{"model":"x"}`))
	require.True(t, ok)
	require.Equal(t, "codex", got.Client)
	require.Equal(t, sampleThread, got.ThreadID)
	require.Equal(t, sampleTurn1, got.TraceID)
	require.Equal(t, KindUser, got.Kind)
	require.Equal(t, sampleThread, got.VendorSessionID)
}

func TestCodex_TwoTurnsSameThread(t *testing.T) {
	m1 := meta(t, map[string]string{"thread_id": sampleThread, "turn_id": sampleTurn1, "thread_source": "user"})
	m2 := meta(t, map[string]string{"thread_id": sampleThread, "turn_id": sampleTurn2, "thread_source": "user"})
	a, ok := Recognize(codexReq(m1, `{}`))
	require.True(t, ok)
	b, ok := Recognize(codexReq(m2, `{}`))
	require.True(t, ok)
	require.Equal(t, a.ThreadID, b.ThreadID)
	require.Equal(t, sampleTurn1, a.TraceID)
	require.Equal(t, sampleTurn2, b.TraceID)
}

func TestCodex_BodyClientMetadataWinsOverHeader(t *testing.T) {
	hm := meta(t, map[string]string{"thread_id": "TH", "turn_id": "UH"})
	bm := meta(t, map[string]string{"thread_id": "TB", "turn_id": "UB"})
	body, err := json.Marshal(map[string]any{"client_metadata": map[string]string{"x-codex-turn-metadata": bm}})
	require.NoError(t, err)

	got, ok := Recognize(codexReq(hm, string(body)))
	require.True(t, ok)
	require.Equal(t, "TB", got.ThreadID)
	require.Equal(t, "UB", got.TraceID)
}

func TestCodex_FlatClientMetadata(t *testing.T) {
	got, ok := Recognize(codexReq("", `{"client_metadata":{"thread_id":"TF","turn_id":"UF"}}`))
	require.True(t, ok)
	require.Equal(t, "TF", got.ThreadID)
	require.Equal(t, "UF", got.TraceID)
}

func TestCodex_ThreadTitleIsAuxiliaryStandalone(t *testing.T) {
	m := meta(t, map[string]string{"thread_id": "T9", "turn_id": "U9", "thread_source": "thread_title"})
	got, ok := Recognize(codexReq(m, `{}`))
	require.True(t, ok)
	require.Equal(t, KindAuxiliary, got.Kind)
	require.Equal(t, "T9", got.ThreadID)
}

func TestCodex_AuxiliaryAttachesToParent(t *testing.T) {
	m := meta(t, map[string]string{"thread_id": "T9", "thread_source": "thread_title", "parent_thread_id": "P"})
	got, ok := Recognize(codexReq(m, `{}`))
	require.True(t, ok)
	require.Equal(t, "P", got.ThreadID)
	require.Equal(t, KindAuxiliary, got.Kind)
	require.Equal(t, "P", got.VendorSessionID)
}

func TestCodex_CollabSpawnSubagentAttachesToRootSession(t *testing.T) {
	m := meta(t, map[string]string{"thread_id": "C", "session_id": "R", "thread_source": "subagent"})
	req := codexReq(m, `{}`)
	req.Header.Set("X-Openai-Subagent", "collab_spawn")
	got, ok := Recognize(req)
	require.True(t, ok)
	require.Equal(t, "R", got.ThreadID)
	require.Equal(t, KindAuxiliary, got.Kind)
}

func TestCodex_MissingTurnIDDerivesFromInput(t *testing.T) {
	m := meta(t, map[string]string{"thread_id": "T1", "thread_source": "user"})
	base := `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},{"type":"function_call_output","call_id":"a","output":"x"}`
	a, ok := Recognize(codexReq(m, base+`]}`))
	require.True(t, ok)
	require.Contains(t, a.TraceID, "cx-")
	require.Equal(t, "cx-", a.TraceID[:3])

	b, ok := Recognize(codexReq(m, base+`,{"type":"function_call_output","call_id":"b","output":"y"}]}`))
	require.True(t, ok)
	require.Equal(t, a.TraceID, b.TraceID)

	c, ok := Recognize(codexReq(m, `{"input":[{"role":"user","content":"hi"},{"role":"assistant","content":"yo"},{"role":"user","content":"again"}]}`))
	require.True(t, ok)
	require.NotEqual(t, a.TraceID, c.TraceID)
}

func TestCodex_MissingTurnIDWithoutUserInputLeavesTraceEmpty(t *testing.T) {
	m := meta(t, map[string]string{"thread_id": "T1"})
	got, ok := Recognize(codexReq(m, `{"input":[]}`))
	require.True(t, ok)
	require.Empty(t, got.TraceID)
}

func TestCodex_MalformedMetadataFallsBack(t *testing.T) {
	req := codexReq("{bad", `{"model":"x"}`)
	req.Header.Set("Session-Id", "S")
	got, ok := Recognize(req)
	require.True(t, ok)
	require.Equal(t, "S", got.ThreadID)
	require.Equal(t, "S", got.VendorSessionID)
}

func TestCodex_NoThreadIDReturnsFalse(t *testing.T) {
	_, ok := Recognize(codexReq("{bad", `{}`))
	require.False(t, ok)
}

func TestRecognize_SkipsNonPostAndNonJSON(t *testing.T) {
	m := meta(t, map[string]string{"thread_id": "T1"})
	req := codexReq(m, `{}`)
	req.Method = http.MethodGet
	_, ok := Recognize(req)
	require.False(t, ok)

	_, ok = Recognize(codexReq(m, ""))
	require.False(t, ok)
}

func TestRecognize_CodexHeaderOnlyWhenBodyNotJSON(t *testing.T) {
	m := meta(t, map[string]string{"thread_id": "T1", "turn_id": "U1", "session_id": "T1"})
	got, ok := Recognize(codexReq(m, "\x1f\x8bnot json"))
	require.True(t, ok)
	require.Equal(t, "T1", got.ThreadID)
	require.Equal(t, "U1", got.TraceID)

	req := ccReq(t, 1, `[{"role":"user","content":"hi"}]`)
	req.Body = []byte("\x1f\x8bnot json")
	_, ok = Recognize(req)
	require.False(t, ok)
}
