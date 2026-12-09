// 职责: 验证部门成员预算、项目级停用的授权与花费汇总（项目、月窗口、历史记录归属）。
// 关联文件:
//   internal/server/biz/project_member_budget.go
//   internal/server/biz/user_test.go
//   internal/server/biz/api_key_creator_auth_test.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package biz

import (
	"context"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/ent/userproject"
	"github.com/looplj/axonhub/internal/pkg/xcache"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
)

func TestMemberSuspendedInProject_EmptyStatusIsActive(t *testing.T) {
	u := &ent.User{Edges: ent.UserEdges{ProjectUsers: []*ent.UserProject{{ProjectID: 1, MemberStatus: ""}}}}
	require.False(t, memberSuspendedInProject(u, 1))
}

func TestMemberSuspendedInProject_OwnerIsNeverSuspended(t *testing.T) {
	u := &ent.User{Edges: ent.UserEdges{ProjectUsers: []*ent.UserProject{{ProjectID: 1, IsOwner: true, MemberStatus: userproject.MemberStatusSuspended}}}}
	require.False(t, memberSuspendedInProject(u, 1))
}

type memberBudgetFixture struct {
	svc      *UserService
	client   *ent.Client
	ctx      context.Context
	projectA *ent.Project
	projectB *ent.Project
	owner    *ent.User
	emp      *ent.User
	peer     *ent.User
	empKey   *ent.APIKey
}

func setupMemberBudgetFixture(t *testing.T) *memberBudgetFixture {
	t.Helper()

	svc, client := setupTestUserService(t)
	t.Cleanup(func() { _ = client.Close() })

	return setupMemberBudgetFixtureOn(t, svc, client)
}

// setupMemberBudgetFixtureOn seeds the member-budget fixture on the given client.
func setupMemberBudgetFixtureOn(t *testing.T, svc *UserService, client *ent.Client) *memberBudgetFixture {
	t.Helper()

	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), client))
	svc.AbstractService = &AbstractService{db: client}

	mkProject := func(name string) *ent.Project {
		p, err := client.Project.Create().SetName(name).SetStatus(project.StatusActive).Save(ctx)
		require.NoError(t, err)

		return p
	}
	mkUser := func(email string) *ent.User {
		u, err := client.User.Create().SetEmail(email).SetPassword("x").SetStatus(user.StatusActivated).Save(ctx)
		require.NoError(t, err)

		return u
	}
	join := func(u *ent.User, p *ent.Project, isOwner bool) {
		_, err := client.UserProject.Create().SetUserID(u.ID).SetProjectID(p.ID).SetIsOwner(isOwner).Save(ctx)
		require.NoError(t, err)
	}

	f := &memberBudgetFixture{svc: svc, client: client, ctx: ctx, projectA: mkProject("A"), projectB: mkProject("B")}
	f.owner = mkUser("owner@a.test")
	f.emp = mkUser("emp@a.test")
	f.peer = mkUser("peer@a.test")
	join(f.owner, f.projectA, true)
	join(f.emp, f.projectA, false)
	join(f.emp, f.projectB, false)
	join(f.peer, f.projectA, false)

	key, err := client.APIKey.Create().SetKey("ah-emp-personal").SetName("emp").SetType(apikey.TypePersonal).
		SetUser(f.emp).SetProject(f.projectA).Save(ctx)
	require.NoError(t, err)
	f.empKey = key

	return f
}

func (f *memberBudgetFixture) callerCtx(t *testing.T, u *ent.User) context.Context {
	t.Helper()

	loaded, err := f.client.User.Query().Where(user.IDEQ(u.ID)).WithRoles().WithProjectUsers().Only(f.ctx)
	require.NoError(t, err)

	ctx := authz.NewUserContext(ent.NewContext(context.Background(), f.client), u.ID)

	return contexts.WithUser(ctx, loaded)
}

func (f *memberBudgetFixture) membership(t *testing.T, u *ent.User, p *ent.Project) *ent.UserProject {
	t.Helper()

	m, err := f.client.UserProject.Query().
		Where(userproject.UserIDEQ(u.ID), userproject.ProjectIDEQ(p.ID)).Only(f.ctx)
	require.NoError(t, err)

	return m
}

func (f *memberBudgetFixture) addUsage(t *testing.T, p *ent.Project, userID int, keyID int, cost *float64, at time.Time) {
	t.Helper()

	req, err := f.client.Request.Create().SetProjectID(p.ID).SetModelID("gpt-4").
		SetFormat("openai/chat_completions").SetSource("api").SetStatus("completed").
		SetRequestBody([]byte(`{}`)).Save(f.ctx)
	require.NoError(t, err)

	c := f.client.UsageLog.Create().SetRequestID(req.ID).SetProjectID(p.ID).SetModelID("gpt-4").
		SetCreatedAt(at).SetUpdatedAt(at)
	if userID != 0 {
		c.SetUserID(userID)
	}

	if keyID != 0 {
		c.SetAPIKeyID(keyID)
	}

	if cost != nil {
		c.SetTotalCost(*cost)
	}

	_, err = c.Save(f.ctx)
	require.NoError(t, err)
}

func requireCode(t *testing.T, err error, code xerrors.ErrorCode) {
	t.Helper()

	coded, ok := err.(*xerrors.CodedError)
	require.True(t, ok, "expected *xerrors.CodedError, got %v", err)
	require.Equal(t, code, coded.Code)
}

func TestSetProjectMemberSuspended_OwnerSuspendsAndRestores(t *testing.T) {
	f := setupMemberBudgetFixture(t)
	ctx := f.callerCtx(t, f.owner)

	require.NoError(t, f.svc.SetProjectMemberSuspended(ctx, f.projectA.ID, f.emp.ID, true))

	a := f.membership(t, f.emp, f.projectA)
	require.Equal(t, userproject.MemberStatusSuspended, a.MemberStatus)
	require.NotNil(t, a.SuspendedAt)
	require.Equal(t, userproject.MemberStatusActive, f.membership(t, f.emp, f.projectB).MemberStatus)

	require.NoError(t, f.svc.SetProjectMemberSuspended(ctx, f.projectA.ID, f.emp.ID, false))

	a = f.membership(t, f.emp, f.projectA)
	require.Equal(t, userproject.MemberStatusActive, a.MemberStatus)
	require.Nil(t, a.SuspendedAt)
}

func TestSetProjectMemberSuspended_RejectsNonOwnerCaller(t *testing.T) {
	f := setupMemberBudgetFixture(t)

	err := f.svc.SetProjectMemberSuspended(f.callerCtx(t, f.peer), f.projectA.ID, f.emp.ID, true)
	requireCode(t, err, xerrors.ErrCodeForbidden)
}

func TestSetProjectMemberSuspended_RejectsSelfAndOwnerTarget(t *testing.T) {
	f := setupMemberBudgetFixture(t)

	err := f.svc.SetProjectMemberSuspended(f.callerCtx(t, f.owner), f.projectA.ID, f.owner.ID, true)
	requireCode(t, err, xerrors.ErrCodeValidationFailed)

	_, err = f.client.UserProject.Update().
		Where(userproject.UserIDEQ(f.peer.ID), userproject.ProjectIDEQ(f.projectA.ID)).
		SetIsOwner(true).Save(f.ctx)
	require.NoError(t, err)

	err = f.svc.SetProjectMemberSuspended(f.callerCtx(t, f.owner), f.projectA.ID, f.peer.ID, true)
	requireCode(t, err, xerrors.ErrCodeValidationFailed)
}

func TestSetProjectMemberSuspended_RejectsSystemOwnerTarget(t *testing.T) {
	f := setupMemberBudgetFixture(t)

	_, err := f.client.User.UpdateOneID(f.peer.ID).SetIsOwner(true).Save(f.ctx)
	require.NoError(t, err)

	err = f.svc.SetProjectMemberSuspended(f.callerCtx(t, f.owner), f.projectA.ID, f.peer.ID, true)
	requireCode(t, err, xerrors.ErrCodeValidationFailed)
}

func TestListProjectMemberBudgets_SystemOwnerMemberReportedAsOwner(t *testing.T) {
	f := setupMemberBudgetFixture(t)

	_, err := f.client.User.UpdateOneID(f.peer.ID).SetIsOwner(true).Save(f.ctx)
	require.NoError(t, err)
	_, err = f.client.UserProject.Update().
		Where(userproject.UserIDEQ(f.peer.ID), userproject.ProjectIDEQ(f.projectA.ID)).
		SetMemberStatus(userproject.MemberStatusSuspended).Save(f.ctx)
	require.NoError(t, err)

	rows, err := f.svc.ListProjectMemberBudgets(f.callerCtx(t, f.owner), f.projectA.ID, time.UTC)
	require.NoError(t, err)

	byID := lo.KeyBy(rows, func(r ProjectMemberBudget) int { return r.UserID })
	require.True(t, byID[f.peer.ID].IsOwner)
	require.False(t, byID[f.peer.ID].Suspended)
}

func TestMemberSuspendedInProject_SystemOwnerIsNeverSuspended(t *testing.T) {
	u := &ent.User{IsOwner: true, Edges: ent.UserEdges{ProjectUsers: []*ent.UserProject{{ProjectID: 1, MemberStatus: userproject.MemberStatusSuspended}}}}
	require.False(t, memberSuspendedInProject(u, 1))
}

func TestSetProjectMemberSuspended_NonMemberNotFound(t *testing.T) {
	f := setupMemberBudgetFixture(t)

	err := f.svc.SetProjectMemberSuspended(f.callerCtx(t, f.owner), f.projectB.ID, f.emp.ID, true)
	requireCode(t, err, xerrors.ErrCodeForbidden)

	other, err := f.client.User.Create().SetEmail("x@x.test").SetPassword("x").SetStatus(user.StatusActivated).Save(f.ctx)
	require.NoError(t, err)

	err = f.svc.SetProjectMemberSuspended(f.callerCtx(t, f.owner), f.projectA.ID, other.ID, true)
	requireCode(t, err, xerrors.ErrCodeNotFound)
}

func TestSetProjectMemberBudget_ZeroAndClear(t *testing.T) {
	f := setupMemberBudgetFixture(t)
	ctx := f.callerCtx(t, f.owner)

	zero := 0.0
	require.NoError(t, f.svc.SetProjectMemberBudget(ctx, f.projectA.ID, f.emp.ID, &zero))

	m := f.membership(t, f.emp, f.projectA)
	require.NotNil(t, m.MonthlyBudget)
	require.Equal(t, 0.0, *m.MonthlyBudget)

	require.NoError(t, f.svc.SetProjectMemberBudget(ctx, f.projectA.ID, f.emp.ID, nil))
	require.Nil(t, f.membership(t, f.emp, f.projectA).MonthlyBudget)

	neg := -1.0
	err := f.svc.SetProjectMemberBudget(ctx, f.projectA.ID, f.emp.ID, &neg)
	requireCode(t, err, xerrors.ErrCodeValidationFailed)
}

func fp(v float64) *float64 { return &v }

func TestListProjectMemberBudgets_SumsOnlyThisProjectAndMonth(t *testing.T) {
	f := setupMemberBudgetFixture(t)
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)

	f.addUsage(t, f.projectA, f.emp.ID, f.empKey.ID, fp(1.5), now.Add(-time.Hour))
	f.addUsage(t, f.projectA, f.emp.ID, f.empKey.ID, fp(2.0), now.Add(-2*time.Hour))
	f.addUsage(t, f.projectA, f.emp.ID, f.empKey.ID, nil, now.Add(-3*time.Hour))
	f.addUsage(t, f.projectA, f.emp.ID, f.empKey.ID, fp(100), time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC))
	f.addUsage(t, f.projectB, f.emp.ID, 0, fp(50), now.Add(-time.Hour))

	rows, err := f.svc.listProjectMemberBudgetsAt(f.callerCtx(t, f.owner), f.projectA.ID, now, time.UTC)
	require.NoError(t, err)
	require.Len(t, rows, 3)

	byID := map[int]ProjectMemberBudget{}
	for _, r := range rows {
		byID[r.UserID] = r
	}

	require.InDelta(t, 3.5, byID[f.emp.ID].MonthSpent, 1e-9)
	require.Equal(t, 1, byID[f.emp.ID].MonthUnpricedCount)
	require.Contains(t, byID, f.peer.ID)
	require.Equal(t, 0.0, byID[f.peer.ID].MonthSpent)
	require.True(t, byID[f.owner.ID].IsOwner)
	require.Equal(t, "emp@a.test", byID[f.emp.ID].UserName)
	require.Less(t, rows[0].UserID, rows[1].UserID)
}

func TestListProjectMemberBudgets_MonthWindowUsesSystemTimezone(t *testing.T) {
	f := setupMemberBudgetFixture(t)
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)

	now := time.Date(2026, 12, 1, 1, 0, 0, 0, loc)
	f.addUsage(t, f.projectA, f.emp.ID, 0, fp(7), time.Date(2026, 11, 30, 23, 30, 0, 0, loc).UTC())
	f.addUsage(t, f.projectA, f.emp.ID, 0, fp(2), time.Date(2026, 12, 1, 0, 10, 0, 0, loc).UTC())

	rows, err := f.svc.listProjectMemberBudgetsAt(f.callerCtx(t, f.owner), f.projectA.ID, now, loc)
	require.NoError(t, err)

	byID := lo.KeyBy(rows, func(r ProjectMemberBudget) int { return r.UserID })
	got, ok := byID[f.emp.ID]
	require.True(t, ok, "employee row missing")
	require.InDelta(t, 2.0, got.MonthSpent, 1e-9)
}

func TestListProjectMemberBudgets_AttributesLegacyRowsByKeyCreator(t *testing.T) {
	f := setupMemberBudgetFixture(t)
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)

	f.addUsage(t, f.projectA, 0, f.empKey.ID, fp(4), now.Add(-time.Hour))

	rows, err := f.svc.listProjectMemberBudgetsAt(f.callerCtx(t, f.owner), f.projectA.ID, now, time.UTC)
	require.NoError(t, err)

	byID := lo.KeyBy(rows, func(r ProjectMemberBudget) int { return r.UserID })
	got, ok := byID[f.emp.ID]
	require.True(t, ok, "employee row missing")
	require.InDelta(t, 4.0, got.MonthSpent, 1e-9)
}

func TestListProjectMemberBudgets_MemberSeesOnlyOwnRow(t *testing.T) {
	f := setupMemberBudgetFixture(t)
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)

	f.addUsage(t, f.projectA, f.emp.ID, f.empKey.ID, fp(3), now.Add(-time.Hour))
	f.addUsage(t, f.projectA, f.peer.ID, 0, fp(9), now.Add(-time.Hour))

	rows, err := f.svc.listProjectMemberBudgetsAt(f.callerCtx(t, f.emp), f.projectA.ID, now, time.UTC)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, f.emp.ID, rows[0].UserID)
	require.InDelta(t, 3.0, rows[0].MonthSpent, 1e-9)

	outsider, err := f.client.User.Create().SetEmail("out@x.test").SetPassword("x").SetStatus(user.StatusActivated).Save(f.ctx)
	require.NoError(t, err)

	_, err = f.svc.listProjectMemberBudgetsAt(f.callerCtx(t, outsider), f.projectA.ID, now, time.UTC)
	requireCode(t, err, xerrors.ErrCodeForbidden)
}

func (f *memberBudgetFixture) keyService() *APIKeyService {
	return NewAPIKeyService(APIKeyServiceParams{
		CacheConfig:    xcache.Config{Mode: xcache.ModeMemory},
		Ent:            f.client,
		ProjectService: &ProjectService{ProjectCache: xcache.NewFromConfig[xcache.Entry[ent.Project]](xcache.Config{Mode: xcache.ModeMemory})},
		KeyPrefix:      "ah",
	})
}

func TestCreatePersonalAPIKey_RejectsSuspendedMember(t *testing.T) {
	f := setupMemberBudgetFixture(t)
	keys := f.keyService()
	t.Cleanup(keys.Stop)

	require.NoError(t, f.svc.SetProjectMemberSuspended(f.callerCtx(t, f.owner), f.projectA.ID, f.emp.ID, true))

	require.NoError(t, f.client.UserProject.Update().
		Where(userproject.UserIDEQ(f.emp.ID), userproject.ProjectIDEQ(f.projectB.ID)).
		SetScopes([]string{"read_api_keys", "write_api_keys"}).Exec(f.ctx))

	personal := apikey.TypePersonal
	_, err := keys.CreateAPIKey(contexts.WithProjectID(f.callerCtx(t, f.emp), f.projectA.ID),
		ent.CreateAPIKeyInput{Name: "mine", ProjectID: f.projectA.ID, Type: &personal})
	requireCode(t, err, xerrors.ErrCodeForbidden)

	_, err = keys.CreateAPIKey(contexts.WithProjectID(f.callerCtx(t, f.emp), f.projectB.ID),
		ent.CreateAPIKeyInput{Name: "mine", ProjectID: f.projectB.ID, Type: &personal})
	require.NoError(t, err)
}

func TestCreatePersonalAPIKeyForUser_RejectsSuspendedTarget(t *testing.T) {
	f := setupMemberBudgetFixture(t)
	keys := f.keyService()
	t.Cleanup(keys.Stop)

	require.NoError(t, f.svc.SetProjectMemberSuspended(f.callerCtx(t, f.owner), f.projectA.ID, f.emp.ID, true))

	_, err := keys.CreatePersonalAPIKeyForUser(f.callerCtx(t, f.owner), f.projectA.ID, f.emp.ID, "laptop")
	requireCode(t, err, xerrors.ErrCodeValidationFailed)
}
