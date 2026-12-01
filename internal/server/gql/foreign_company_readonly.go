// 职责: 平台管理员只读进入别家公司时，在 GraphQL 入口拒绝所有 mutation 和 subscription。
// 关联文件:
//   internal/server/gql/graphql.go
//   internal/server/middleware/foreign_company_readonly.go
//   internal/contexts/company.go
// 注意事项:
//   很多 mutation 经 RunAsHost 执行，RunAsHost 剥离了当前公司，数据库钩子拦不到，必须在这里拦。

package gql

import (
	"context"

	"github.com/99designs/gqlgen/graphql"
	"github.com/vektah/gqlparser/v2/ast"

	"github.com/looplj/axonhub/internal/contexts"
)

// ForeignCompanyReadOnlyOperation refuses every non-query operation in a foreign company view.
func ForeignCompanyReadOnlyOperation(ctx context.Context, next graphql.OperationHandler) graphql.ResponseHandler {
	if !contexts.IsForeignCompanyView(ctx) {
		return next(ctx)
	}

	opCtx := graphql.GetOperationContext(ctx)
	if opCtx == nil || opCtx.Operation == nil || opCtx.Operation.Operation == ast.Query {
		return next(ctx)
	}

	return graphql.OneShot(graphql.ErrorResponse(ctx, "permission denied"))
}
