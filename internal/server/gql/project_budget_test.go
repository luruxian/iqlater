// 职责: 验证部门预算 GraphQL 接口的权限、GUID 校验，以及预算字段不出现在 Project 类型和 updateProject 输入里。
// 关联文件:
//   internal/server/gql/project_budget.graphql
//   internal/server/gql/project_budget.resolvers.go
//   internal/server/gql/foreign_company_readonly.go
//   internal/server/biz/project_budget.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package gql

import (
	"context"
	"fmt"
	"testing"

	"github.com/99designs/gqlgen/graphql"
	"github.com/stretchr/testify/require"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"

	"github.com/looplj/axonhub/internal/contexts"
)

func TestProjectBudgets_AdminOnly(t *testing.T) {
	fx := newPluginEndpointFixture(t, "project_budget_admin_only")
	org := newCustomerOrg(t, fx, "alpha")
	query := `{ projectBudgets { projectID projectName monthlyBudget warnPercent monthSpent monthUnpricedCount suspended suspendedAt level } }`

	// This engine has no company middleware, so even the fixture owner has no company scope:
	// the list fails closed instead of spanning every company. The positive path is covered in biz.
	payload, raw := postAs(t, fx, fx.ownerToken, org.project.ID, query)
	require.Equal(t, "FORBIDDEN", graphqlErrorCode(t, payload), raw)

	// A department owner is not a company admin.
	payload, raw = postAs(t, fx, org.ownerJWT, org.project.ID, query)
	require.Equal(t, "FORBIDDEN", graphqlErrorCode(t, payload), raw)
}

func TestCurrentProjectBudget_OwnerSees(t *testing.T) {
	fx := newPluginEndpointFixture(t, "project_budget_current")
	org := newCustomerOrg(t, fx, "alpha")
	query := `{ currentProjectBudget { projectID projectName level suspended } }`

	payload, raw := postAs(t, fx, org.ownerJWT, org.project.ID, query)
	require.NotContains(t, payload, "errors", raw)
	require.Contains(t, raw, `"projectName":"alpha"`, raw)
	require.Contains(t, raw, gid("Project", org.project.ID), raw)

	payload, raw = postAs(t, fx, org.employeeJWT, org.project.ID, query)
	require.Equal(t, "FORBIDDEN", graphqlErrorCode(t, payload), raw)
}

func TestProjectBudgetMutations_AdminOnlyAndGUIDType(t *testing.T) {
	fx := newPluginEndpointFixture(t, "project_budget_mutations")
	org := newCustomerOrg(t, fx, "alpha")
	target := gid("Project", org.project.ID)
	update := fmt.Sprintf(`mutation { updateProjectBudget(projectID: %q, monthlyBudget: 100, warnPercent: 70) }`, target)
	suspend := fmt.Sprintf(`mutation { setProjectSpendSuspended(projectID: %q, suspended: true) }`, target)

	for name, query := range map[string]string{"update": update, "suspend": suspend} {
		payload, raw := postAs(t, fx, org.ownerJWT, org.project.ID, query)
		require.Equal(t, "FORBIDDEN", graphqlErrorCode(t, payload), "%s: %s", name, raw)
	}

	payload, raw := postAs(t, fx, fx.ownerToken, org.project.ID, update)
	require.NotContains(t, payload, "errors", raw)
	payload, raw = postAs(t, fx, fx.ownerToken, org.project.ID, suspend)
	require.NotContains(t, payload, "errors", raw)

	_, raw = postAs(t, fx, org.ownerJWT, org.project.ID, `{ currentProjectBudget { monthlyBudget warnPercent suspended suspendedAt } }`)
	require.Contains(t, raw, `"monthlyBudget":100`, raw)
	require.Contains(t, raw, `"warnPercent":70`, raw)
	require.Contains(t, raw, `"suspended":true`, raw)

	// A GUID of the wrong type is rejected.
	wrong := fmt.Sprintf(`mutation { setProjectSpendSuspended(projectID: %q, suspended: false) }`, gid("User", org.owner.ID))
	payload, raw = postAs(t, fx, fx.ownerToken, org.project.ID, wrong)
	require.Contains(t, payload, "errors", raw)
}

func TestUpdateProject_DoesNotExposeBudgetFields(t *testing.T) {
	fx := newPluginEndpointFixture(t, "project_budget_hidden_fields")
	org := newCustomerOrg(t, fx, "alpha")

	payload, raw := postAs(t, fx, fx.ownerToken, org.project.ID,
		fmt.Sprintf(`mutation { updateProject(id: %q, input: {monthlyBudget: 5}) { id } }`, gid("Project", org.project.ID)))
	require.Contains(t, payload, "errors", raw)
	require.Contains(t, raw, "monthlyBudget", raw)

	payload, raw = postAs(t, fx, fx.ownerToken, org.project.ID,
		`{ projects { edges { node { monthlyBudget } } } }`)
	require.Contains(t, payload, "errors", raw)
	require.Contains(t, raw, "monthlyBudget", raw)
}

func TestSetProjectSpendSuspended_ForeignViewRejected(t *testing.T) {
	for _, query := range []string{
		`mutation { setProjectSpendSuspended(projectID: "gid://axonhub/Project/1", suspended: true) }`,
		`mutation { updateProjectBudget(projectID: "gid://axonhub/Project/1", monthlyBudget: 1) }`,
	} {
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
		require.False(t, called, query)
		require.Len(t, resp.Errors, 1)
		require.Equal(t, "permission denied", resp.Errors[0].Message)
	}
}

func TestCompanyMonthCosts_AdminOnly(t *testing.T) {
	fx := newPluginEndpointFixture(t, "company_month_costs_admin_only")
	org := newCustomerOrg(t, fx, "alpha")
	query := `{ companyMonthCosts { totalCost unpricedCount lines { kind cost unpricedCount } } }`

	// Without a company scope the summary fails closed, as projectBudgets does. The positive path is covered in biz.
	for _, token := range []string{fx.ownerToken, org.ownerJWT, org.employeeJWT} {
		payload, raw := postAs(t, fx, token, org.project.ID, query)
		require.Equal(t, "FORBIDDEN", graphqlErrorCode(t, payload), raw)
	}
}
