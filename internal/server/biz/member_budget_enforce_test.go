// 职责: 验证调用前的成员个人预算拦截：等于不算超、负责人豁免、只算本部门本月、历史与已删 Key 的花费归属。
// 关联文件:
//   internal/server/biz/member_budget_enforce.go
//   internal/server/biz/project_member_budget_test.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package biz

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func (f *memberBudgetFixture) quotaService() *QuotaService {
	return NewQuotaService(f.client, NewSystemService(SystemServiceParams{Ent: f.client}))
}

func TestCheckMemberBudget_EqualAllowedOverBlocked(t *testing.T) {
	f := setupMemberBudgetFixture(t)
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	svc := f.quotaService()

	f.membership(t, f.emp, f.projectA).Update().SetMonthlyBudget(10).ExecX(f.ctx)
	f.addUsage(t, f.projectA, f.emp.ID, f.empKey.ID, fp(10), now.Add(-time.Hour))

	res, err := svc.checkMemberBudgetAt(f.ctx, f.projectA.ID, f.emp.ID, now)
	require.NoError(t, err)
	require.True(t, res.Allowed, "spend equal to the budget is not over budget")

	f.addUsage(t, f.projectA, f.emp.ID, f.empKey.ID, fp(0.01), now.Add(-time.Minute))

	res, err = svc.checkMemberBudgetAt(f.ctx, f.projectA.ID, f.emp.ID, now)
	require.NoError(t, err)
	require.False(t, res.Allowed)
	require.InDelta(t, 10.01, res.Spent, 1e-9)

	// Raising the budget restores calls at once.
	f.membership(t, f.emp, f.projectA).Update().SetMonthlyBudget(20).ExecX(f.ctx)

	res, err = svc.checkMemberBudgetAt(f.ctx, f.projectA.ID, f.emp.ID, now)
	require.NoError(t, err)
	require.True(t, res.Allowed)

	// Clearing the budget removes the cap.
	f.membership(t, f.emp, f.projectA).Update().ClearMonthlyBudget().ExecX(f.ctx)
	f.addUsage(t, f.projectA, f.emp.ID, f.empKey.ID, fp(1000), now.Add(-time.Minute))

	res, err = svc.checkMemberBudgetAt(f.ctx, f.projectA.ID, f.emp.ID, now)
	require.NoError(t, err)
	require.True(t, res.Allowed)
}

func TestCheckMemberBudget_ZeroBudgetBlocksAnyPricedSpend(t *testing.T) {
	f := setupMemberBudgetFixture(t)
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	svc := f.quotaService()

	f.membership(t, f.emp, f.projectA).Update().SetMonthlyBudget(0).ExecX(f.ctx)
	f.addUsage(t, f.projectA, f.emp.ID, f.empKey.ID, nil, now.Add(-time.Hour))

	res, err := svc.checkMemberBudgetAt(f.ctx, f.projectA.ID, f.emp.ID, now)
	require.NoError(t, err)
	require.True(t, res.Allowed, "unpriced usage does not count")

	f.addUsage(t, f.projectA, f.emp.ID, f.empKey.ID, fp(0.001), now.Add(-time.Hour))

	res, err = svc.checkMemberBudgetAt(f.ctx, f.projectA.ID, f.emp.ID, now)
	require.NoError(t, err)
	require.False(t, res.Allowed)
}

func TestCheckMemberBudget_CountsOnlyThisProjectThisMonthAndThisMember(t *testing.T) {
	f := setupMemberBudgetFixture(t)
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	svc := f.quotaService()

	f.membership(t, f.emp, f.projectA).Update().SetMonthlyBudget(5).ExecX(f.ctx)
	f.addUsage(t, f.projectB, f.emp.ID, 0, fp(50), now.Add(-time.Hour))
	f.addUsage(t, f.projectA, f.emp.ID, f.empKey.ID, fp(50), time.Date(2026, 10, 31, 23, 0, 0, 0, time.UTC))
	f.addUsage(t, f.projectA, f.peer.ID, 0, fp(50), now.Add(-time.Hour))

	res, err := svc.checkMemberBudgetAt(f.ctx, f.projectA.ID, f.emp.ID, now)
	require.NoError(t, err)
	require.True(t, res.Allowed)
	require.Zero(t, res.Spent)

	// Next month the cap resets on its own.
	f.addUsage(t, f.projectA, f.emp.ID, f.empKey.ID, fp(6), now.Add(-time.Hour))

	res, err = svc.checkMemberBudgetAt(f.ctx, f.projectA.ID, f.emp.ID, now)
	require.NoError(t, err)
	require.False(t, res.Allowed)

	res, err = svc.checkMemberBudgetAt(f.ctx, f.projectA.ID, f.emp.ID, time.Date(2026, 12, 1, 0, 0, 1, 0, time.UTC))
	require.NoError(t, err)
	require.True(t, res.Allowed)

	// Another department of the same employee has no budget and stays open.
	res, err = svc.checkMemberBudgetAt(f.ctx, f.projectB.ID, f.emp.ID, now)
	require.NoError(t, err)
	require.True(t, res.Allowed)
}

func TestCheckMemberBudget_LegacyRowsAndDeletedKeysCountForCreator(t *testing.T) {
	f := setupMemberBudgetFixture(t)
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	svc := f.quotaService()

	f.membership(t, f.emp, f.projectA).Update().SetMonthlyBudget(5).ExecX(f.ctx)
	f.addUsage(t, f.projectA, 0, f.empKey.ID, fp(6), now.Add(-time.Hour))
	f.client.APIKey.DeleteOneID(f.empKey.ID).ExecX(f.ctx)
	require.Zero(t, f.client.APIKey.Query().CountX(f.ctx), "key is soft deleted")

	res, err := svc.checkMemberBudgetAt(f.ctx, f.projectA.ID, f.emp.ID, now)
	require.NoError(t, err)
	require.False(t, res.Allowed)
	require.InDelta(t, 6.0, res.Spent, 1e-9)
}

func TestCheckMemberBudget_OwnersAreCappedToo(t *testing.T) {
	f := setupMemberBudgetFixture(t)
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	svc := f.quotaService()

	f.membership(t, f.owner, f.projectA).Update().SetMonthlyBudget(1).ExecX(f.ctx)
	f.addUsage(t, f.projectA, f.owner.ID, 0, fp(5), now.Add(-time.Hour))

	res, err := svc.checkMemberBudgetAt(f.ctx, f.projectA.ID, f.owner.ID, now)
	require.NoError(t, err)
	require.False(t, res.Allowed, "project owner")
	require.True(t, res.Capped)

	f.client.User.UpdateOne(f.peer).SetIsOwner(true).ExecX(f.ctx)
	f.membership(t, f.peer, f.projectA).Update().SetMonthlyBudget(1).ExecX(f.ctx)
	f.addUsage(t, f.projectA, f.peer.ID, 0, fp(5), now.Add(-time.Hour))

	res, err = svc.checkMemberBudgetAt(f.ctx, f.projectA.ID, f.peer.ID, now)
	require.NoError(t, err)
	require.False(t, res.Allowed, "system owner")
	require.True(t, res.Capped)
}

func TestCheckMemberBudget_NonMemberIsLeftToMembershipChecks(t *testing.T) {
	f := setupMemberBudgetFixture(t)
	svc := f.quotaService()

	res, err := svc.CheckMemberBudget(f.ctx, f.projectB.ID, f.peer.ID)
	require.NoError(t, err)
	require.True(t, res.Allowed)
}
