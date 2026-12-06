// 职责: Responses WebSocket 每个 response.create 前重新校验 API Key：Key 被停用或删除、创建者被停用、
//   被移出或在部门内停用、公司被暂停后，同一长连接上的下一个请求立即被拒。
// 关联文件:
//   internal/server/api/responses_websocket_project_guard.go
//   internal/server/api/openai.go
//   internal/server/biz/auth.go
//   internal/server/middleware/auth.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   连接建立时鉴权中间件只跑一次，长连接只有空闲超时，没有这层检查停用就要等断线才生效。
//   AuthenticateAPIKey 读 Key 与用户缓存，状态变更在提交后使缓存失效，所以重复调用很便宜。
//   错误码与 HTTP 鉴权中间件一致：失效的 Key 401，停用成员和暂停公司 403，不能落到编排器错误转换里变成 500。

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/internal/server/orchestrator"
	"github.com/looplj/axonhub/llm/httpclient"
)

// apiKeyAuthenticator is the part of biz.AuthService the WebSocket key guard needs.
type apiKeyAuthenticator interface {
	AuthenticateAPIKey(ctx context.Context, key string) (*ent.APIKey, error)
}

// errSessionAPIKeyRejected marks a key that was valid at connect time but no longer authenticates.
var errSessionAPIKeyRejected = errors.New("api key is no longer valid for this session")

// guardAPIKeyActive re-authenticates the session's API key before each request.
func guardAPIKeyActive(auth apiKeyAuthenticator, process responsesWebSocketProcessFunc) responsesWebSocketProcessFunc {
	if auth == nil {
		return process
	}

	return func(ctx context.Context, request *httpclient.Request) (orchestrator.ChatCompletionResult, error) {
		apiKey, ok := contexts.GetAPIKey(ctx)
		if !ok || apiKey == nil || apiKey.Key == "" {
			return process(ctx, request)
		}

		if _, err := auth.AuthenticateAPIKey(ctx, apiKey.Key); err != nil {
			return orchestrator.ChatCompletionResult{}, fmt.Errorf("%w: %w", errSessionAPIKeyRejected, err)
		}

		return process(ctx, request)
	}
}

// sessionAPIKeyWebSocketError maps a rejected session key to the status HTTP auth would return, or returns nil.
func sessionAPIKeyWebSocketError(_ context.Context, err error) *httpclient.Error {
	if !errors.Is(err, errSessionAPIKeyRejected) {
		return nil
	}

	status, code, message := http.StatusUnauthorized, "invalid_api_key", "Invalid API key"

	switch {
	case errors.Is(err, biz.ErrMemberSuspended):
		status, code, message = http.StatusForbidden, "member_suspended", biz.ErrMemberSuspended.Error()
	case errors.Is(err, biz.ErrCompanySuspended):
		status, code, message = http.StatusForbidden, "company_suspended", biz.ErrCompanySuspended.Error()
	case errors.Is(err, biz.ErrInvalidAPIKey), ent.IsNotFound(err):
	default:
		status, code, message = http.StatusInternalServerError, "api_key_validation_failed", "Failed to validate API key"
	}

	body, _ := json.Marshal(gin.H{"error": gin.H{
		"message": message,
		"type":    "authentication_error",
		"code":    code,
	}})

	return &httpclient.Error{
		StatusCode: status,
		Status:     http.StatusText(status),
		Body:       body,
	}
}

// authenticatorOrNil keeps a nil *biz.AuthService from becoming a non-nil interface.
func authenticatorOrNil(auth *biz.AuthService) apiKeyAuthenticator {
	if auth == nil {
		return nil
	}

	return auth
}
