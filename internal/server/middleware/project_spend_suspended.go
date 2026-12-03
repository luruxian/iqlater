// 职责: 把"部门已暂停花费"映射为 403，拦截模型调用入口。
// 关联文件:
//   internal/server/middleware/auth.go
//   internal/server/middleware/error.go
//   internal/server/biz/project_budget.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   ErrProjectSpendSuspended 不能包 ErrInvalidAPIKey，否则调用方会拿到 401。
//   只在模型调用中间件（withAPIKeyConfig、WithGeminiKeyAuth）里调用；
//   WithOpenAPIAuth 与 WithAdminGraphqlAuth 的读访问有意不拦截。

package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/server/biz"
)

// abortIfProjectSpendSuspended aborts with 403 when the key's project is suspended from
// spending, and reports whether it did.
func abortIfProjectSpendSuspended(c *gin.Context, apiKey *ent.APIKey) bool {
	if !biz.ProjectSpendSuspended(apiKey.Edges.Project) {
		return false
	}

	AbortWithError(c, http.StatusForbidden, biz.ErrProjectSpendSuspended)

	return true
}
