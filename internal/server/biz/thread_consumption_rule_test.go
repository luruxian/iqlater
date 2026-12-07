// 职责: 验证当前部门高消耗规则的就绪状态、阈值来源、窗口裁剪和读取权限。
// 关联文件:
//   internal/server/biz/thread_consumption_rule.go
//   internal/server/biz/thread_consumption_judge_test.go
//   internal/server/biz/pg_test_helper_test.go
// 注意事项:
//   依赖 PostgreSQL 测试库，未设置 AXONHUB_TEST_PG_DSN 时会 SKIP。

package biz

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
)

// adminCtx returns a signed-in company-admin context on the fixture's database.
func (f *judgeFixture) adminCtx() context.Context {
	co := f.client.Company.Create().SetName("co").SaveX(f.ctx)
	u := f.client.User.Create().SetEmail("admin@rule.test").SetPassword("x").SetStatus(user.StatusActivated).
		SetCompanyID(co.ID).SetIsOwner(true).SaveX(f.ctx)
	loaded := f.client.User.Query().Where(user.IDEQ(u.ID)).WithRoles().WithProjectUsers().OnlyX(f.ctx)
	ctx := authz.NewUserContext(ent.NewContext(context.Background(), f.client), u.ID)

	return contexts.WithUser(ctx, loaded)
}

func TestCurrentRule_BeforeFirstRun(t *testing.T) {
	f := newJudgeFixture(t)
	admin := f.adminCtx()
	p := f.project("a")

	rule, err := f.svc.CurrentRule(admin, p)
	require.NoError(t, err)
	require.True(t, rule.Enabled)
	require.False(t, rule.ThresholdsReady)
	require.Nil(t, rule.CostPerTurnThreshold)
	require.Nil(t, rule.TokensPerTurnThreshold)
	require.Equal(t, 30, rule.WindowDays)
	require.False(t, rule.WindowClipped)
}

func TestCurrentRule_AfterJudge(t *testing.T) {
	f := newJudgeFixture(t)
	admin := f.adminCtx()
	p := f.project("a")

	for i := 1; i <= 25; i++ {
		f.thread(p, 3, float64(i), 1000)
	}

	require.NoError(t, f.svc.JudgeAll(f.ctx, DefaultHighConsumptionSettings, f.windowStart()))

	want, ok := f.svc.Threshold(p)
	require.True(t, ok)

	rule, err := f.svc.CurrentRule(admin, p)
	require.NoError(t, err)
	require.True(t, rule.ThresholdsReady)
	require.Equal(t, want.SampleSize, rule.SampleSize)
	require.Equal(t, want.InsufficientSample, rule.InsufficientSample)
	require.Equal(t, want.CostPerTurn, rule.CostPerTurnThreshold)
	require.Equal(t, want.TokensPerTurn, rule.TokensPerTurnThreshold)
	require.NotNil(t, rule.CostPerTurnThreshold)

	// A department the run did not see is ready but has no sample.
	other := f.project("empty")
	rule, err = f.svc.CurrentRule(admin, other)
	require.NoError(t, err)
	require.True(t, rule.ThresholdsReady)
	require.True(t, rule.InsufficientSample)
	require.Zero(t, rule.SampleSize)
	require.Nil(t, rule.CostPerTurnThreshold)

	// Disabled: thresholds are not reported even though the cache is ready.
	h := DefaultHighConsumptionSettings
	h.Enabled = false
	require.NoError(t, f.svc.system.SetHighConsumptionSettings(f.ctx, h))

	rule, err = f.svc.CurrentRule(admin, p)
	require.NoError(t, err)
	require.False(t, rule.Enabled)
	require.False(t, rule.ThresholdsReady)
	require.Nil(t, rule.CostPerTurnThreshold)
	require.Nil(t, rule.TokensPerTurnThreshold)
}

func TestCurrentRule_ClippedWindow(t *testing.T) {
	f := newJudgeFixture(t)
	admin := f.adminCtx()
	p := f.project("a")

	require.NoError(t, f.svc.system.SetStoragePolicy(f.ctx, &StoragePolicy{
		CleanupOptions: []CleanupOption{{ResourceType: CleanupResourceUsageLogs, Enabled: true, CleanupDays: 14}},
	}))

	rule, err := f.svc.CurrentRule(admin, p)
	require.NoError(t, err)
	require.Equal(t, 14, rule.WindowDays)
	require.True(t, rule.WindowClipped)
}

func TestCurrentRule_Permission(t *testing.T) {
	svc, client := newPGTestConsumptionService(t)
	seed := authz.WithTestBypass(ent.NewContext(context.Background(), client))

	coA := client.Company.Create().SetName("A").SaveX(seed)
	coB := client.Company.Create().SetName("B").SaveX(seed)
	projA := client.Project.Create().SetName("A1").SetStatus(project.StatusActive).SetCompanyID(coA.ID).SaveX(seed)
	projA2 := client.Project.Create().SetName("A2").SetStatus(project.StatusActive).SetCompanyID(coA.ID).SaveX(seed)
	projB := client.Project.Create().SetName("B1").SetStatus(project.StatusActive).SetCompanyID(coB.ID).SaveX(seed)

	mkUser := func(email string, isOwner bool) *ent.User {
		return client.User.Create().SetEmail(email).SetPassword("x").SetStatus(user.StatusActivated).
			SetCompanyID(coA.ID).SetIsOwner(isOwner).SaveX(seed)
	}
	member := mkUser("member@a.test", false)
	otherMember := mkUser("other@a.test", false)
	admin := mkUser("admin@a.test", true)
	client.UserProject.Create().SetUserID(member.ID).SetProjectID(projA.ID).SaveX(seed)
	client.UserProject.Create().SetUserID(otherMember.ID).SetProjectID(projA2.ID).SaveX(seed)

	callerCtx := func(u *ent.User) context.Context {
		loaded := client.User.Query().Where(user.IDEQ(u.ID)).WithRoles().WithProjectUsers().OnlyX(seed)
		ctx := authz.NewUserContext(ent.NewContext(context.Background(), client), u.ID)
		ctx = contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: coA.ID})

		return contexts.WithUser(ctx, loaded)
	}

	_, err := svc.CurrentRule(callerCtx(member), projA.ID)
	require.NoError(t, err)

	_, err = svc.CurrentRule(callerCtx(admin), projA.ID)
	require.NoError(t, err)

	_, err = svc.CurrentRule(callerCtx(otherMember), projA.ID)
	requireCode(t, err, xerrors.ErrCodeForbidden)

	_, err = svc.CurrentRule(callerCtx(member), projB.ID)
	requireCode(t, err, xerrors.ErrCodeForbidden)
}
