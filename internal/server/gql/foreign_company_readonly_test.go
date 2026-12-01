// 职责: 验证 ForeignCompanyReadOnlyOperation 只在别家公司只读视图里拒绝非 query 操作，且只放行公司管理 mutation。
// 关联文件:
//   internal/server/gql/foreign_company_readonly.go

package gql

import (
	"context"
	"testing"

	"github.com/99designs/gqlgen/graphql"
	"github.com/stretchr/testify/require"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"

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

func TestForeignCompanyReadOnlyAllowsOnlyCompanyManagementMutations(t *testing.T) {
	run := func(query string) bool {
		t.Helper()

		doc, err := parser.ParseQuery(&ast.Source{Input: query})
		require.NoError(t, err)

		ctx := contexts.WithCompany(context.Background(), contexts.CompanyScope{CompanyID: 2, Foreign: true})
		ctx = graphql.WithOperationContext(ctx, &graphql.OperationContext{Doc: doc, Operation: doc.Operations[0]})

		called := false
		next := func(ctx context.Context) graphql.ResponseHandler {
			called = true
			return graphql.OneShot(&graphql.Response{})
		}

		resp := ForeignCompanyReadOnlyOperation(ctx, next)(ctx)
		if !called {
			require.Len(t, resp.Errors, 1)
			require.Equal(t, "permission denied", resp.Errors[0].Message)
		}

		return called
	}

	require.True(t, run(`mutation { createCompany(name: "x") { id } }`))
	require.True(t, run(`mutation { setCompanyStatus(id: "gid://axonhub/Company/3", status: suspended) }`))
	require.True(t, run(`mutation { a: createCompanyAdminInvitation(companyID: "gid://axonhub/Company/3") { token } __typename }`))
	require.True(t, run(`mutation { ...F } fragment F on Mutation { createCompany(name: "x") { id } }`))

	// Anything else, alone or mixed with an allowed field, is still refused.
	require.False(t, run(`mutation { updateMe(input: {firstName: "x"}) { id } }`))
	require.False(t, run(`mutation { createCompany(name: "x") { id } updateMe(input: {firstName: "x"}) { id } }`))
	require.False(t, run(`mutation { createCompany: updateMe(input: {firstName: "x"}) { id } }`))
	require.False(t, run(`mutation { ...F } fragment F on Mutation { updateMe(input: {firstName: "x"}) { id } }`))
	require.False(t, run(`subscription { createCompany }`))
}
