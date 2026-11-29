// 职责: 验证 WithClientSession 在开关、请求体和内容类型各种情况下的识别与请求体恢复。
// 关联文件:
//   internal/server/middleware/client_session.go
//   internal/tracing/clientsession/clientsession.go

package middleware

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/tracing"
	"github.com/looplj/axonhub/internal/tracing/clientsession"
)

func runClientSession(t *testing.T, enabled bool, path string, headers map[string]string, body string) (clientsession.Result, bool, string, int) {
	t.Helper()

	gin.SetMode(gin.TestMode)

	var (
		got     clientsession.Result
		found   bool
		rawBody string
	)

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(contexts.WithProjectID(c.Request.Context(), 1))
		c.Next()
	})
	router.Use(WithClientSession(tracing.Config{ClientSessionThreads: enabled}))
	router.POST(path, func(c *gin.Context) {
		got, found = clientSessionResult(c.Request.Context())
		b, _ := io.ReadAll(c.Request.Body)
		rawBody = string(b)
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")

	for k, v := range headers {
		req.Header.Set(k, v)
	}

	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	return got, found, rawBody, w.Code
}

var codexHeaders = map[string]string{
	"X-Codex-Window-Id":     "w1",
	"X-Codex-Turn-Metadata": `{"thread_id":"T1","turn_id":"U1","session_id":"T1"}`,
}

func TestWithClientSession_StoresResultWhenEnabled(t *testing.T) {
	got, found, _, code := runClientSession(t, true, "/v1/responses", codexHeaders, `{"model":"m"}`)
	require.Equal(t, http.StatusOK, code)
	require.True(t, found)
	require.Equal(t, "T1", got.ThreadID)
}

func TestWithClientSession_DisabledStoresNothing(t *testing.T) {
	_, found, _, code := runClientSession(t, false, "/v1/responses", codexHeaders, `{"model":"m"}`)
	require.Equal(t, http.StatusOK, code)
	require.False(t, found)
}

func TestWithClientSession_RestoresBody(t *testing.T) {
	body := `{"model":"claude","metadata":{"user_id":"{\"device_id\":\"d\",\"account_uuid\":\"\",\"session_id\":\"f25958b8-e75c-455d-8b40-f006d87cc2a4\"}"},"messages":[{"role":"user","content":"hi"}]}`
	got, found, raw, _ := runClientSession(t, true, "/v1/messages", nil, body)
	require.Equal(t, body, raw)
	require.True(t, found)
	require.Equal(t, "f25958b8-e75c-455d-8b40-f006d87cc2a4", got.ThreadID)
}

func TestWithClientSession_SkipsEmbeddings(t *testing.T) {
	_, found, _, _ := runClientSession(t, true, "/v1/embeddings", codexHeaders, `{"model":"m"}`)
	require.False(t, found)
}

func TestWithClientSession_MalformedBodyPassesThrough(t *testing.T) {
	_, found, raw, code := runClientSession(t, true, "/v1/responses", map[string]string{"X-Codex-Window-Id": "w1"}, "{not json")
	require.Equal(t, http.StatusOK, code)
	require.False(t, found)
	require.Equal(t, "{not json", raw)
}

func TestWithClientSession_SkipsNonJSONContentType(t *testing.T) {
	headers := map[string]string{
		"X-Codex-Window-Id":     "w1",
		"X-Codex-Turn-Metadata": `{"thread_id":"T1","turn_id":"U1","session_id":"T1"}`,
		"Content-Type":          "multipart/form-data; boundary=x",
	}
	body := `--x
Content-Disposition: form-data; name="a"

b
--x--
`
	_, found, raw, code := runClientSession(t, true, "/v1/responses", headers, body)
	require.Equal(t, http.StatusOK, code)
	require.False(t, found)
	require.Equal(t, body, raw)
}

type failingBody struct {
	data []byte
	read bool
	err  error
}

func (b *failingBody) Read(p []byte) (int, error) {
	if b.read {
		return 0, b.err
	}

	b.read = true

	return copy(p, b.data), nil
}

func (b *failingBody) Close() error { return nil }

func TestWithClientSession_BodyReadErrorPropagatesDownstream(t *testing.T) {
	gin.SetMode(gin.TestMode)

	readErr := errors.New("boom")

	var (
		found   bool
		rawBody string
		gotErr  error
	)

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(contexts.WithProjectID(c.Request.Context(), 1))
		c.Next()
	})
	router.Use(WithClientSession(tracing.Config{ClientSessionThreads: true}))
	router.POST("/v1/responses", func(c *gin.Context) {
		_, found = clientSessionResult(c.Request.Context())
		b, err := io.ReadAll(c.Request.Body)
		rawBody, gotErr = string(b), err
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	req.Body = &failingBody{data: []byte(`{"a":`), err: readErr}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range codexHeaders {
		req.Header.Set(k, v)
	}

	router.ServeHTTP(httptest.NewRecorder(), req)

	require.False(t, found)
	require.Equal(t, `{"a":`, rawBody)
	require.ErrorIs(t, gotErr, readErr)
}
