// 职责: 在 WithThread / WithTrace 之前识别 Codex、Claude Code、OpenCode 请求的客户端会话，以及未传会话号的客户端（开场哈希），并把结果放进 context。
// 关联文件:
//   internal/tracing/clientsession/clientsession.go
//   internal/tracing/tracing.go
//   internal/server/middleware/trace.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   读取请求体后必须立即恢复 c.Request.Body，下游转换器还要再读。
//   识别失败或未命中时不报错，请求按原有逻辑继续。

package middleware

import (
	"bytes"
	"context"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/tracing"
	"github.com/looplj/axonhub/internal/tracing/clientsession"
)

type clientSessionContextKey struct{}

// WithClientSession 在开关打开时识别客户端会话，命中则把结果存入请求 context。
func WithClientSession(config tracing.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !config.ClientSessionThreads || c.Request.Method != http.MethodPost || isNonMessageEndpoint(c.Request.URL.Path) || !isJSONContentType(c.Request.Header.Get("Content-Type")) {
			c.Next()
			return
		}

		ctx := c.Request.Context()

		projectID, ok := contexts.GetProjectID(ctx)
		if !ok || c.Request.Body == nil {
			c.Next()
			return
		}

		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			// 保留已读内容并让下游读到同一个错误，然后跳过识别。
			c.Request.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), errReader{err: err}))
			c.Next()

			return
		}

		c.Request.Body = io.NopCloser(bytes.NewReader(body))

		apiKeyID := 0
		if apiKey, ok := contexts.GetAPIKey(ctx); ok && apiKey != nil {
			apiKeyID = apiKey.ID
		}

		if result, matched := clientsession.Recognize(clientsession.Request{
			Method:    c.Request.Method,
			Path:      c.Request.URL.Path,
			Header:    c.Request.Header,
			Body:      body,
			ProjectID: projectID,
			APIKeyID:  apiKeyID,
		}); matched {
			c.Request = c.Request.WithContext(withClientSessionResult(ctx, result))
		}

		c.Next()
	}
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

func withClientSessionResult(ctx context.Context, r clientsession.Result) context.Context {
	return context.WithValue(ctx, clientSessionContextKey{}, r)
}

func clientSessionResult(ctx context.Context) (clientsession.Result, bool) {
	r, ok := ctx.Value(clientSessionContextKey{}).(clientsession.Result)
	return r, ok
}

// isJSONContentType 仅放行 JSON 请求体，避免把 multipart 等大请求整体读入内存。
func isJSONContentType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}

	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}
