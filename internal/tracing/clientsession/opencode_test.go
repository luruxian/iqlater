// 职责: 验证 OpenCode 请求的识别，以及与 Codex 的优先级。
// 关联文件:
//   internal/tracing/clientsession/opencode.go
//   internal/tracing/clientsession/clientsession.go

package clientsession

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenCode_SessionHeaderAndDerivedTurn(t *testing.T) {
	h := http.Header{}
	h.Set("X-Opencode-Session", "S")

	res, ok := Recognize(Request{
		Method: http.MethodPost, Path: "/v1/chat/completions", Header: h, ProjectID: 1,
		Body: []byte(`{"messages":[{"role":"user","content":"hi"}]}`),
	})
	require.True(t, ok)
	require.Equal(t, "opencode", res.Client)
	require.Equal(t, "S", res.ThreadID)
	require.Equal(t, "S", res.VendorSessionID)
	require.True(t, strings.HasPrefix(res.TraceID, "oc-"))
	require.Equal(t, KindUser, res.Kind)
}

func TestRecognize_PrefersCodexOverOpenCode(t *testing.T) {
	h := http.Header{}
	h.Set("X-Codex-Window-Id", sampleThread+":0")
	h.Set("Session_id", sampleThread)
	h.Set("X-Session-Id", "S")

	res, ok := Recognize(Request{
		Method: http.MethodPost, Path: "/v1/responses", Header: h, ProjectID: 1,
		Body: []byte(`{"input":"hi"}`),
	})
	require.True(t, ok)
	require.Equal(t, "codex", res.Client)
}
