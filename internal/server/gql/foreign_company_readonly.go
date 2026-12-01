// 职责: 平台管理员只读进入别家公司时，在 GraphQL 入口拒绝 mutation 和 subscription，公司管理 mutation 除外。
// 关联文件:
//   internal/server/gql/graphql.go
//   internal/server/gql/company.resolvers.go
//   internal/server/middleware/foreign_company_readonly.go
//   internal/contexts/company.go
// 注意事项:
//   很多 mutation 经 RunAsHost 执行，RunAsHost 剥离了当前公司，数据库钩子拦不到，必须在这里拦。
//   白名单只放平台自身的公司管理操作（spec 第 11 节例外），按根字段名判断；一次请求里只要有一个根字段不在白名单就整体拒绝。
//   白名单里的 resolver 必须用 scopes.RequireCompanyManagementAdmin 自行鉴权。

package gql

import (
	"context"

	"github.com/99designs/gqlgen/graphql"
	"github.com/vektah/gqlparser/v2/ast"

	"github.com/looplj/axonhub/internal/contexts"
)

// foreignViewAllowedMutations are platform company-management mutations that are not
// operations inside the viewed company, so they stay available in a foreign view.
var foreignViewAllowedMutations = map[string]bool{
	"createCompany":                true,
	"setCompanyStatus":             true,
	"createCompanyAdminInvitation": true,
	"__typename":                   true,
}

// ForeignCompanyReadOnlyOperation refuses every non-query operation in a foreign company view,
// except mutations made only of company-management fields.
func ForeignCompanyReadOnlyOperation(ctx context.Context, next graphql.OperationHandler) graphql.ResponseHandler {
	if !contexts.IsForeignCompanyView(ctx) {
		return next(ctx)
	}

	opCtx := graphql.GetOperationContext(ctx)
	if opCtx == nil || opCtx.Operation == nil || opCtx.Operation.Operation == ast.Query {
		return next(ctx)
	}

	if opCtx.Operation.Operation == ast.Mutation && onlyCompanyManagementMutations(opCtx) {
		return next(ctx)
	}

	return graphql.OneShot(graphql.ErrorResponse(ctx, "permission denied"))
}

func onlyCompanyManagementMutations(opCtx *graphql.OperationContext) bool {
	fields := graphql.CollectFields(opCtx, opCtx.Operation.SelectionSet, []string{"Mutation"})
	if len(fields) == 0 {
		return false
	}

	for _, f := range fields {
		if !foreignViewAllowedMutations[f.Name] {
			return false
		}
	}

	return true
}
