// 职责: 验证成员预算 GraphQL 接口仅项目所有者可用、成员只能查自己的预算状态，且 UserProject 类型不暴露预算字段。
// 关联文件:
//   internal/server/gql/project_member_budget.graphql
//   internal/server/gql/project_member_budget.resolvers.go
//   internal/server/biz/project_member_budget.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package gql

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent/userproject"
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

// memberBudgetOps returns the three owner-only operations aimed at target.
func memberBudgetOps(target string) map[string]string {
	return map[string]string{
		"list":    `{ projectMemberBudgets { userID } }`,
		"budget":  fmt.Sprintf(`mutation { updateProjectMemberBudget(userID: %q, monthlyBudget: 1) }`, target),
		"suspend": fmt.Sprintf(`mutation { setProjectMemberSuspended(userID: %q, suspended: true) }`, target),
	}
}

func requireBudgetUnchanged(t *testing.T, fx *pluginEndpointFixture, org *customerOrg) {
	t.Helper()

	_, raw := postAs(t, fx, org.ownerJWT, org.project.ID, `{ projectMemberBudgets { monthlyBudget suspended } }`)
	require.NotContains(t, raw, `"suspended":true`, raw)
	require.NotContains(t, raw, `"monthlyBudget":1`, raw)
}

func TestProjectMemberBudgets_NonOwnerForbidden(t *testing.T) {
	fx := newPluginEndpointFixture(t, "member_budget_non_owner")
	org := newCustomerOrg(t, fx, "alpha")
	other := newCustomerOrg(t, fx, "beta")
	target := gid("User", org.employee.ID)

	callers := map[string]string{
		// A plain member holding read_users in this project.
		"member": org.employeeJWT,
		// The owner of a different project, aiming at this project's X-Project-ID.
		"foreign owner": other.ownerJWT,
	}
	for who, token := range callers {
		for name, query := range memberBudgetOps(target) {
			if who == "member" && name == "list" {
				continue // members may list their own row; covered below
			}
			payload, raw := postAs(t, fx, token, org.project.ID, query)
			require.Equal(t, "FORBIDDEN", graphqlErrorCode(t, payload), "%s %s: %s", who, name, raw)
			require.Contains(t, raw, "permission denied", "%s %s: %s", who, name, raw)
		}
	}

	// A plain member's list returns only their own row.
	_, raw := postAs(t, fx, org.employeeJWT, org.project.ID, `{ projectMemberBudgets { userID } }`)
	require.NotContains(t, raw, `"errors"`, raw)
	require.Contains(t, raw, fmt.Sprintf(`"userID":%q`, target), raw)
	require.NotContains(t, raw, gid("User", org.owner.ID), raw)

	requireBudgetUnchanged(t, fx, org)
}

func TestPluginGraphqlCannotManageMemberBudgets(t *testing.T) {
	fx := newPluginEndpointFixture(t, "member_budget_plugin")
	require.NoError(t, fx.manager.Enable(fx.setupCtx, fx.pages.ID, []string{"read_channels"}, nil))
	org := newCustomerOrg(t, fx, "alpha")
	target := gid("User", org.employee.ID)

	for name, query := range memberBudgetOps(target) {
		encoded, err := json.Marshal(map[string]any{"query": query})
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/admin/plugins/"+pluginPagesID+"/graphql", bytes.NewReader(encoded))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+org.ownerJWT)
		req.Header.Set("X-Project-ID", gid("Project", org.project.ID))

		recorder := httptest.NewRecorder()
		fx.engine.ServeHTTP(recorder, req)

		var payload map[string]any
		_ = json.Unmarshal(recorder.Body.Bytes(), &payload)
		require.Equal(t, "FORBIDDEN", graphqlErrorCode(t, payload), "%s: %s", name, recorder.Body.String())
	}

	requireBudgetUnchanged(t, fx, org)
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

func TestMyMemberBudget_ReportsOwnBudgetOnly(t *testing.T) {
	fx := newPluginEndpointFixture(t, "my_member_budget")
	org := newCustomerOrg(t, fx, "alpha")
	ctx := fx.setupCtx
	query := `{ myMemberBudget { monthlyBudget monthSpent overBudget } }`

	// No budget set: nothing to show.
	payload, raw := postAs(t, fx, org.employeeJWT, org.project.ID, query)
	require.NotContains(t, payload, "errors", raw)
	require.Contains(t, raw, `"myMemberBudget":null`, raw)

	fx.db.UserProject.Update().
		Where(userproject.UserIDEQ(org.employee.ID), userproject.ProjectIDEQ(org.project.ID)).
		SetMonthlyBudget(1).ExecX(ctx)
	fx.db.UsageLog.UpdateOne(org.usage).SetTotalCost(1.5).ExecX(ctx)

	payload, raw = postAs(t, fx, org.employeeJWT, org.project.ID, query)
	require.NotContains(t, payload, "errors", raw)
	require.Contains(t, raw, `"monthlyBudget":1`, raw)
	require.Contains(t, raw, `"monthSpent":1.5`, raw)
	require.Contains(t, raw, `"overBudget":true`, raw)

	// A department owner with a budget recorded is capped like any member.
	fx.db.UserProject.Update().
		Where(userproject.UserIDEQ(org.owner.ID), userproject.ProjectIDEQ(org.project.ID)).
		SetMonthlyBudget(0).ExecX(ctx)

	payload, raw = postAs(t, fx, org.ownerJWT, org.project.ID, query)
	require.NotContains(t, payload, "errors", raw)
	require.Contains(t, raw, `"monthlyBudget":0`, raw)
	require.Contains(t, raw, `"overBudget":false`, raw)
}
