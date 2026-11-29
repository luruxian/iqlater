// 职责: 验证成员预算 GraphQL 接口仅项目所有者可用，且 UserProject 类型不暴露预算字段。
// 关联文件:
//   internal/server/gql/project_member_budget.graphql
//   internal/server/gql/project_member_budget.resolvers.go
//   internal/server/biz/project_member_budget.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package gql

import (
	"fmt"
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProjectMemberBudgets_OwnerSeesAllMembers(t *testing.T) {
	fx := newPluginEndpointFixture(t, "member_budget_owner_list")
	org := newCustomerOrg(t, fx, "alpha")
	colleague := addColleague(t, fx, org, "carol")
	_ = colleague

	payload, raw := postAs(t, fx, org.ownerJWT, org.project.ID,
		`{ projectMemberBudgets { userID userName isOwner monthlyBudget monthSpent monthUnpricedCount suspended } }`)
	require.NotContains(t, payload, "errors", raw)

	// owner, employee and carol, none of whom has any usage.
	for _, id := range []int{org.owner.ID, org.employee.ID} {
		require.Contains(t, raw, gid("User", id), raw)
	}
	require.Contains(t, raw, `"userName":"carol"`, raw)
	require.Contains(t, raw, `"isOwner":true`, raw)
	require.Contains(t, raw, `"monthlyBudget":null`, raw)

	// Owner can set and clear a budget, and suspend a member.
	target := gid("User", org.employee.ID)
	payload, raw = postAs(t, fx, org.ownerJWT, org.project.ID,
		fmt.Sprintf(`mutation { updateProjectMemberBudget(userID: %q, monthlyBudget: 12.5) }`, target))
	require.NotContains(t, payload, "errors", raw)

	_, raw = postAs(t, fx, org.ownerJWT, org.project.ID, `{ projectMemberBudgets { userID monthlyBudget } }`)
	require.Contains(t, raw, `"monthlyBudget":12.5`, raw)

	payload, raw = postAs(t, fx, org.ownerJWT, org.project.ID,
		fmt.Sprintf(`mutation { setProjectMemberSuspended(userID: %q, suspended: true) }`, target))
	require.NotContains(t, payload, "errors", raw)

	_, raw = postAs(t, fx, org.ownerJWT, org.project.ID, `{ projectMemberBudgets { userID suspended } }`)
	require.Contains(t, raw, `"suspended":true`, raw)

	payload, raw = postAs(t, fx, org.ownerJWT, org.project.ID,
		fmt.Sprintf(`mutation { updateProjectMemberBudget(userID: %q, monthlyBudget: null) }`, target))
	require.NotContains(t, payload, "errors", raw)

	// A user ID of the wrong GUID type is rejected.
	payload, raw = postAs(t, fx, org.ownerJWT, org.project.ID,
		fmt.Sprintf(`mutation { setProjectMemberSuspended(userID: %q, suspended: true) }`, gid("Project", org.project.ID)))
	require.Contains(t, payload, "errors", raw)
}

func TestProjectMemberBudgets_NonOwnerForbidden(t *testing.T) {
	fx := newPluginEndpointFixture(t, "member_budget_non_owner")
	org := newCustomerOrg(t, fx, "alpha")
	target := gid("User", org.employee.ID)

	queries := map[string]string{
		"list":    `{ projectMemberBudgets { userID } }`,
		"budget":  fmt.Sprintf(`mutation { updateProjectMemberBudget(userID: %q, monthlyBudget: 1) }`, target),
		"suspend": fmt.Sprintf(`mutation { setProjectMemberSuspended(userID: %q, suspended: true) }`, target),
	}
	for name, query := range queries {
		payload, raw := postAs(t, fx, org.employeeJWT, org.project.ID, query)
		require.Contains(t, payload, "errors", "%s: %s", name, raw)
		require.NotContains(t, raw, `"projectMemberBudgets":[`, "%s: %s", name, raw)
	}

	// The refused mutations changed nothing.
	_, raw := postAs(t, fx, org.ownerJWT, org.project.ID, `{ projectMemberBudgets { monthlyBudget suspended } }`)
	require.NotContains(t, raw, `"suspended":true`, raw)
	require.NotContains(t, raw, `"monthlyBudget":1`, raw)
}

func TestUserProjectType_DoesNotExposeBudgetFields(t *testing.T) {
	src, err := os.ReadFile("ent.graphql")
	require.NoError(t, err)

	block := regexp.MustCompile(`(?s)type UserProject\b.*?\n}\n`).Find(src)
	require.NotEmpty(t, block, "type UserProject not found in ent.graphql")

	for _, field := range []string{"monthlyBudget", "memberStatus", "suspendedAt"} {
		require.NotContains(t, string(block), field)
	}
}
