// 职责: Responses WebSocket 每个 response.create 前重新检查 Key 所属部门是否被暂停调用。
// 关联文件:
//   internal/server/api/responses_websocket.go
//   internal/server/api/openai.go
//   internal/server/biz/project_budget.go
//   internal/server/middleware/project_spend_suspended.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   连接建立时中间件只检查一次；长连接上的每个请求都是新的计费调用，必须在这里逐个再查。
//   部门从 ProjectCache 读取，暂停时缓存在事务提交后失效，所以下一个请求立即被拒。
//   被拒返回 403，不能落到编排器的错误转换里变成 500。

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/internal/server/orchestrator"
	"github.com/looplj/axonhub/llm/httpclient"
)

// guardProjectSpend rejects each request whose API key's project is suspended from spending.
func guardProjectSpend(projects *biz.ProjectService, process responsesWebSocketProcessFunc) responsesWebSocketProcessFunc {
	if projects == nil {
		return process
	}

	return func(ctx context.Context, request *httpclient.Request) (orchestrator.ChatCompletionResult, error) {
		apiKey, ok := contexts.GetAPIKey(ctx)
		if !ok || apiKey.ProjectID == 0 {
			return process(ctx, request)
		}

		proj, err := authz.RunWithSystemBypass(ctx, "responses-ws-project-spend", func(bypassCtx context.Context) (*ent.Project, error) {
			return projects.GetProjectByID(bypassCtx, apiKey.ProjectID)
		})
		if err != nil {
			return orchestrator.ChatCompletionResult{}, fmt.Errorf("failed to check project spend status: %w", err)
		}

		if biz.ProjectSpendSuspended(proj) {
			return orchestrator.ChatCompletionResult{}, biz.ErrProjectSpendSuspended
		}

		return process(ctx, request)
	}
}

// projectSpendSuspendedWebSocketError maps a spend suspension to a 403 WebSocket error, or returns nil.
func projectSpendSuspendedWebSocketError(_ context.Context, err error) *httpclient.Error {
	if !errors.Is(err, biz.ErrProjectSpendSuspended) {
		return nil
	}

	body, _ := json.Marshal(gin.H{"error": gin.H{
		"message": biz.ErrProjectSpendSuspended.Error(),
		"type":    "permission_error",
		"code":    "project_spend_suspended",
	}})

	return &httpclient.Error{
		StatusCode: http.StatusForbidden,
		Status:     http.StatusText(http.StatusForbidden),
		Body:       body,
	}
}
