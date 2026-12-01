// 职责: 平台管理员只读进入别家公司时，在 HTTP 入口拒绝所有非只读方法的请求。
// 关联文件:
//   internal/server/middleware/company.go
//   internal/server/gql/foreign_company_readonly.go
//   internal/server/db/foreign_company_readonly.go
// 注意事项:
//   很多写操作经 RunAsHost 执行，数据库钩子拦不到，所以入口必须先拦。
//   GraphQL 端点统一用 POST，是否为 mutation 交给 gql 的 AroundOperations 拦截器判断，这里放行。

package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/looplj/axonhub/internal/contexts"
)

// WithForeignCompanyReadOnly rejects non-GET/HEAD/OPTIONS requests in a foreign company view.
func WithForeignCompanyReadOnly() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !contexts.IsForeignCompanyView(c.Request.Context()) {
			c.Next()
			return
		}

		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}

		if isGraphqlPath(c) {
			c.Next()
			return
		}

		AbortWithError(c, http.StatusForbidden, errPermissionDenied)
	}
}

func isGraphqlPath(c *gin.Context) bool {
	path := c.FullPath()
	if path == "" {
		path = c.Request.URL.Path
	}

	return strings.HasSuffix(path, "/graphql")
}
