// 职责: 模型调用前拦截本月已超个人预算的成员：个人 Key、项目级 Key（按创建者）调用与在线调试返回 403。
// 关联文件:
//   internal/server/biz/member_budget_enforce.go
//   internal/server/orchestrator/quota.go
//   internal/server/orchestrator/orchestrator.go
//   internal/server/api/playground.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   放在编排器里而不是鉴权中间件，Responses WebSocket 长连接上的每个请求才会逐个检查。
//   项目级 Key（type=user）按创建者计，与用量记录的 user_id 归属一致；服务账号与 noauth Key 不按个人预算拦截。
//   没有 API Key 时按登录用户与 X-Project-ID 检查（在线调试）。

package orchestrator

import (
	"context"
	"fmt"
	"net/http"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/log"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/pipeline"
)

// memberBudgetSubject returns the project and member whose personal budget governs this call.
func memberBudgetSubject(ctx context.Context, state *PersistenceState) (projectID, userID int, ok bool) {
	if apiKey := state.APIKey; apiKey != nil {
		// Personal and project-level keys count against their creator's budget.
		if apiKey.Type != apikey.TypePersonal && apiKey.Type != apikey.TypeUser {
			return 0, 0, false
		}

		return apiKey.ProjectID, apiKey.UserID, apiKey.ProjectID != 0 && apiKey.UserID != 0
	}

	u, hasUser := contexts.GetUser(ctx)
	projectID, hasProject := contexts.GetProjectID(ctx)
	if !hasUser || !hasProject || u == nil {
		return 0, 0, false
	}

	return projectID, u.ID, true
}

func enforceMemberBudget(inbound *PersistentInboundTransformer, quotaService *biz.QuotaService) pipeline.Middleware {
	return pipeline.OnLlmRequest("enforce-member-budget", func(ctx context.Context, llmRequest *llm.Request) (*llm.Request, error) {
		if quotaService == nil {
			return llmRequest, nil
		}

		projectID, userID, ok := memberBudgetSubject(ctx, inbound.state)
		if !ok {
			return llmRequest, nil
		}

		result, err := quotaService.CheckMemberBudget(ctx, projectID, userID)
		if err != nil {
			return nil, err
		}

		if result.Allowed {
			return llmRequest, nil
		}

		requestID, _ := contexts.GetRequestID(ctx)
		log.Info(ctx, "member monthly budget exceeded",
			log.Int("project_id", projectID),
			log.Int("user_id", userID),
			log.Float64("month_spent", result.Spent),
			log.Float64("monthly_budget", result.Budget),
		)

		return nil, &llm.ResponseError{
			StatusCode: http.StatusForbidden,
			Detail: llm.ErrorDetail{
				Code:      "member_budget_exceeded",
				Message:   fmt.Sprintf("%s: spent %.2f of %.2f; calls resume next month or when the department admin raises the budget", biz.ErrMemberOverBudget.Error(), result.Spent, result.Budget),
				Type:      "quota_exceeded_error",
				RequestID: requestID,
			},
			Cause: biz.ErrMemberOverBudget,
		}
	})
}
