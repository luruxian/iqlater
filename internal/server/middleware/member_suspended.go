// 职责: 把"成员在项目内被停用"映射为 403，区别于无效 Key 的 401。
// 关联文件:
//   internal/server/middleware/auth.go
//   internal/server/middleware/error.go
//   internal/server/biz/project_member_budget.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   ErrMemberSuspended 不能再包 ErrInvalidAPIKey，否则调用方会拿到 401。

package middleware

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/looplj/axonhub/internal/server/biz"
)

// abortIfMemberSuspended aborts with 403 when err says the key's creator is suspended
// in the project, and reports whether it did.
func abortIfMemberSuspended(c *gin.Context, err error) bool {
	if !errors.Is(err, biz.ErrMemberSuspended) {
		return false
	}

	AbortWithError(c, http.StatusForbidden, biz.ErrMemberSuspended)

	return true
}
