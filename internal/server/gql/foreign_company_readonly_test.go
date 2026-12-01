// 职责: 验证 ForeignCompanyReadOnlyOperation 只在别家公司只读视图里拒绝非 query 操作。
// 关联文件:
//   internal/server/gql/foreign_company_readonly.go

package gql

import (
	"context"
	"testing"

	"github.com/99designs/gqlgen/graphql"
	"github.com/stretchr/testify/require"
	"github.com/vektah/gqlparser/v2/ast"

	"github.com/looplj/axonhub/internal/contexts"
)

func TestForeignCompanyReadOnlyOperation(t *testing.T) {
	run := func(op ast.Operation, foreign bool) (called bool, resp *graphql.Response) {
		ctx := contexts.WithCompany(context.Background(), contexts.CompanyScope{CompanyID: 2, Foreign: foreign})
		ctx = graphql.WithOperationContext(ctx, &graphql.OperationContext{
			Operation: &ast.OperationDefinition{Operation: op},
		})

		next := func(ctx context.Context) graphql.ResponseHandler {
			called = true
			return graphql.OneShot(&graphql.Response{})
		}

		resp = ForeignCompanyReadOnlyOperation(ctx, next)(ctx)

		return called, resp
	}

	called, resp := run(ast.Mutation, false)
	require.True(t, called)
	require.Empty(t, resp.Errors)

	called, resp = run(ast.Mutation, true)
	require.False(t, called)
	require.Len(t, resp.Errors, 1)
	require.Equal(t, "permission denied", resp.Errors[0].Message)

	called, resp = run(ast.Query, true)
	require.True(t, called)
	require.Empty(t, resp.Errors)
}
