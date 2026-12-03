// 职责: 验证部门预算的暂停判定、预警阈值、授权、月花费汇总、暂停后的缓存失效，以及暂停对建 Key 与 Playground 的拦截。
// 关联文件:
//   internal/server/biz/project_budget.go
//   internal/server/biz/api_key.go
//   internal/server/biz/api_key_issue.go
//   internal/server/biz/playground_access.go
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
	"github.com/looplj/axonhub/internal/pkg/xcache"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
	"github.com/looplj/axonhub/internal/scopes"
)

func TestProjectSpendSuspended(t *testing.T) {
	require.False(t, ProjectSpendSuspended(nil))
	require.False(t, ProjectSpendSuspended(&ent.Project{}))
	require.True(t, ProjectSpendSuspended(&ent.Project{SpendSuspendedAt: lo.ToPtr(time.Now())}))
}

func TestEffectiveWarnPercent(t *testing.T) {
	require.Equal(t, 80, effectiveWarnPercent(&ent.Project{}))
	require.Equal(t, 90, effectiveWarnPercent(&ent.Project{BudgetWarnPercent: lo.ToPtr(90)}))
}

func TestProjectBudgetLevel(t *testing.T) {
	cases := []struct {
		name   string
		budget *float64
		warn   int
		spent  float64
		want   ProjectBudgetLevel
	}{
		{"no budget", nil, 80, 10, ProjectBudgetLevelNone},
		{"below warn", lo.ToPtr(100.0), 80, 79, ProjectBudgetLevelNormal},
		{"at warn", lo.ToPtr(100.0), 80, 80, ProjectBudgetLevelWarning},
		{"at budget", lo.ToPtr(100.0), 80, 100, ProjectBudgetLevelExceeded},
		{"just below budget", lo.ToPtr(100.0), 80, 99.99, ProjectBudgetLevelWarning},
		{"over budget", lo.ToPtr(100.0), 80, 100.01, ProjectBudgetLevelExceeded},
		{"zero budget zero spent", lo.ToPtr(0.0), 80, 0, ProjectBudgetLevelNormal},
		{"zero budget any spent", lo.ToPtr(0.0), 80, 0.01, ProjectBudgetLevelExceeded},
		{"warn 50", lo.ToPtr(100.0), 50, 50, ProjectBudgetLevelWarning},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, projectBudgetLevel(c.budget, c.warn, c.spent))
		})
	}
}

type projectBudgetFixture struct {
	svc      *ProjectService
	client   *ent.Client
	seed     context.Context
	coA, coB *ent.Company
	projA    *ent.Project
	projA2   *ent.Project
	archived *ent.Project
	projX    *ent.Project
	admin    *ent.User
	owner    *ent.User
	member   *ent.User
	ownerB   *ent.User
}

func setupProjectBudgetFixture(t *testing.T) *projectBudgetFixture {
	t.Helper()

	svc, client := setupTestProjectService(t, xcache.Config{Mode: xcache.ModeMemory})
	t.Cleanup(func() { _ = client.Close() })

	svc.AbstractService = &AbstractService{db: client}
	seed := authz.WithTestBypass(ent.NewContext(context.Background(), client))

	f := &projectBudgetFixture{svc: svc, client: client, seed: seed}
	f.coA = client.Company.Create().SetName("A").SaveX(seed)
	f.coB = client.Company.Create().SetName("B").SaveX(seed)

	mkProject := func(name string, co *ent.Company, status project.Status) *ent.Project {
		return client.Project.Create().SetName(name).SetStatus(status).SetCompanyID(co.ID).SaveX(seed)
	}
	mkUser := func(email string, co *ent.Company, isOwner bool) *ent.User {
		return client.User.Create().SetEmail(email).SetPassword("x").SetStatus(user.StatusActivated).
			SetCompanyID(co.ID).SetIsOwner(isOwner).SaveX(seed)
	}
	join := func(u *ent.User, p *ent.Project, isOwner bool) {
		client.UserProject.Create().SetUserID(u.ID).SetProjectID(p.ID).SetIsOwner(isOwner).SaveX(seed)
	}

	f.projA = mkProject("A1", f.coA, project.StatusActive)
	f.projA2 = mkProject("A2", f.coA, project.StatusActive)
	f.archived = mkProject("A3", f.coA, project.StatusArchived)
	f.projX = mkProject("X1", f.coB, project.StatusActive)
	f.admin = mkUser("admin@a.test", f.coA, true)
	f.owner = mkUser("owner@a.test", f.coA, false)
	f.member = mkUser("member@a.test", f.coA, false)
	f.ownerB = mkUser("ownerb@a.test", f.coA, false)
	join(f.owner, f.projA, true)
	join(f.member, f.projA, false)
	join(f.ownerB, f.projA2, true)

	return f
}

func (f *projectBudgetFixture) callerCtx(t *testing.T, u *ent.User) context.Context {
	t.Helper()

	loaded := f.client.User.Query().Where(user.IDEQ(u.ID)).WithRoles().WithProjectUsers().OnlyX(f.seed)
	ctx := authz.NewUserContext(ent.NewContext(context.Background(), f.client), u.ID)
	ctx = contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: f.coA.ID})

	return contexts.WithUser(ctx, loaded)
}

func (f *projectBudgetFixture) addUsage(t *testing.T, p *ent.Project, cost *float64, at time.Time) {
	t.Helper()

	req := f.client.Request.Create().SetProjectID(p.ID).SetModelID("gpt-4").
		SetFormat("openai/chat_completions").SetSource("api").SetStatus("completed").
		SetRequestBody([]byte(`{}`)).SaveX(f.seed)

	c := f.client.UsageLog.Create().SetRequestID(req.ID).SetProjectID(p.ID).SetModelID("gpt-4").
		SetCreatedAt(at).SetUpdatedAt(at)
	if cost != nil {
		c.SetTotalCost(*cost)
	}

	c.SaveX(f.seed)
}

func TestUpdateProjectBudget_Permissions(t *testing.T) {
	f := setupProjectBudgetFixture(t)
	admin := f.callerCtx(t, f.admin)

	require.NoError(t, f.svc.UpdateProjectBudget(admin, f.projA.ID, lo.ToPtr(100.0), lo.ToPtr(70)))

	got, err := f.svc.GetProjectBudget(admin, f.projA.ID, time.UTC)
	require.NoError(t, err)
	require.Equal(t, 100.0, *got.MonthlyBudget)
	require.Equal(t, 70, got.WarnPercent)

	// nil clears the budget and falls back to the default threshold.
	require.NoError(t, f.svc.UpdateProjectBudget(admin, f.projA.ID, nil, nil))

	got, err = f.svc.GetProjectBudget(admin, f.projA.ID, time.UTC)
	require.NoError(t, err)
	require.Nil(t, got.MonthlyBudget)
	require.Equal(t, DefaultBudgetWarnPercent, got.WarnPercent)
	require.Equal(t, ProjectBudgetLevelNone, got.Level)

	for _, u := range []*ent.User{f.owner, f.member} {
		err = f.svc.UpdateProjectBudget(f.callerCtx(t, u), f.projA.ID, lo.ToPtr(1.0), nil)
		requireCode(t, err, xerrors.ErrCodeForbidden)
	}

	err = f.svc.UpdateProjectBudget(admin, f.projX.ID, lo.ToPtr(1.0), nil)
	requireCode(t, err, xerrors.ErrCodeForbidden)

	err = f.svc.UpdateProjectBudget(admin, f.projA.ID, lo.ToPtr(-1.0), nil)
	requireCode(t, err, xerrors.ErrCodeValidationFailed)

	for _, w := range []int{0, 101} {
		err = f.svc.UpdateProjectBudget(admin, f.projA.ID, lo.ToPtr(1.0), lo.ToPtr(w))
		requireCode(t, err, xerrors.ErrCodeValidationFailed)
	}
}

func TestSetProjectSpendSuspended_InvalidatesCache(t *testing.T) {
	f := setupProjectBudgetFixture(t)
	admin := f.callerCtx(t, f.admin)

	p, err := f.svc.GetProjectByID(admin, f.projA.ID)
	require.NoError(t, err)
	require.Nil(t, p.SpendSuspendedAt)

	require.NoError(t, f.svc.SetProjectSpendSuspended(admin, f.projA.ID, true))

	p, err = f.svc.GetProjectByID(admin, f.projA.ID)
	require.NoError(t, err)
	require.NotNil(t, p.SpendSuspendedAt)

	require.NoError(t, f.svc.SetProjectSpendSuspended(admin, f.projA.ID, false))

	p, err = f.svc.GetProjectByID(admin, f.projA.ID)
	require.NoError(t, err)
	require.Nil(t, p.SpendSuspendedAt)

	err = f.svc.SetProjectSpendSuspended(f.callerCtx(t, f.owner), f.projA.ID, true)
	requireCode(t, err, xerrors.ErrCodeForbidden)

	err = f.svc.SetProjectSpendSuspended(admin, f.projX.ID, true)
	requireCode(t, err, xerrors.ErrCodeForbidden)
}

func TestListProjectBudgets_MonthSpend(t *testing.T) {
	f := setupProjectBudgetFixture(t)

	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	f.addUsage(t, f.projA, lo.ToPtr(1.5), now.Add(-time.Hour))
	f.addUsage(t, f.projA, lo.ToPtr(2.5), now.Add(-2*time.Hour))
	f.addUsage(t, f.projA, nil, now.Add(-3*time.Hour))
	f.addUsage(t, f.projA, lo.ToPtr(9.0), time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC))
	f.addUsage(t, f.projA2, lo.ToPtr(7.0), now.Add(-time.Hour))
	f.addUsage(t, f.archived, lo.ToPtr(5.0), now.Add(-time.Hour))

	require.NoError(t, f.svc.UpdateProjectBudget(f.callerCtx(t, f.admin), f.projA.ID, lo.ToPtr(5.0), nil))

	rows, err := f.svc.listProjectBudgetsAt(f.callerCtx(t, f.admin), now, time.UTC)
	require.NoError(t, err)
	require.Len(t, rows, 2)

	require.Equal(t, f.projA.ID, rows[0].ProjectID)
	require.InDelta(t, 4.0, rows[0].MonthSpent, 1e-9)
	require.Equal(t, 1, rows[0].MonthUnpricedCount)
	require.Equal(t, ProjectBudgetLevelWarning, rows[0].Level)
	require.Equal(t, f.projA2.ID, rows[1].ProjectID)
	require.InDelta(t, 7.0, rows[1].MonthSpent, 1e-9)
	require.Equal(t, ProjectBudgetLevelNone, rows[1].Level)

	_, err = f.svc.ListProjectBudgets(f.callerCtx(t, f.owner), time.UTC)
	requireCode(t, err, xerrors.ErrCodeForbidden)
}

func TestListProjectBudgets_NoCompanyScopeForbidden(t *testing.T) {
	f := setupProjectBudgetFixture(t)

	loaded := f.client.User.Query().Where(user.IDEQ(f.admin.ID)).WithRoles().WithProjectUsers().OnlyX(f.seed)
	ctx := authz.NewUserContext(ent.NewContext(context.Background(), f.client), f.admin.ID)
	ctx = contexts.WithUser(ctx, loaded)

	_, err := f.svc.ListProjectBudgets(ctx, time.UTC)
	requireCode(t, err, xerrors.ErrCodeForbidden)
}

func TestListProjectBudgets_ForeignCompanyViewReadOnly(t *testing.T) {
	f := setupProjectBudgetFixture(t)

	// A platform admin viewing another company is not that company's owner.
	ctx := contexts.WithCompany(f.callerCtx(t, f.member), contexts.CompanyScope{CompanyID: f.coA.ID, Foreign: true})

	rows, err := f.svc.ListProjectBudgets(ctx, time.UTC)
	require.NoError(t, err)
	require.Len(t, rows, 2)
}

func TestGetProjectBudget_OwnerAndAdmin(t *testing.T) {
	f := setupProjectBudgetFixture(t)

	got, err := f.svc.GetProjectBudget(f.callerCtx(t, f.owner), f.projA.ID, time.UTC)
	require.NoError(t, err)
	require.Equal(t, f.projA.ID, got.ProjectID)
	require.Equal(t, "A1", got.ProjectName)

	_, err = f.svc.GetProjectBudget(f.callerCtx(t, f.admin), f.projA.ID, time.UTC)
	require.NoError(t, err)

	_, err = f.svc.GetProjectBudget(f.callerCtx(t, f.member), f.projA.ID, time.UTC)
	requireCode(t, err, xerrors.ErrCodeForbidden)

	_, err = f.svc.GetProjectBudget(f.callerCtx(t, f.ownerB), f.projA.ID, time.UTC)
	requireCode(t, err, xerrors.ErrCodeForbidden)

	_, err = f.svc.GetProjectBudget(f.callerCtx(t, f.admin), f.projX.ID, time.UTC)
	requireCode(t, err, xerrors.ErrCodeForbidden)
}

func TestProjectBudgetWrites_ForeignCompanyViewForbidden(t *testing.T) {
	f := setupProjectBudgetFixture(t)

	// The admin's own is_owner flag must not grant writes in a foreign view.
	ctx := contexts.WithCompany(f.callerCtx(t, f.admin), contexts.CompanyScope{CompanyID: f.coA.ID, Foreign: true})

	err := f.svc.UpdateProjectBudget(ctx, f.projA.ID, lo.ToPtr(1.0), nil)
	requireCode(t, err, xerrors.ErrCodeForbidden)

	err = f.svc.SetProjectSpendSuspended(ctx, f.projA.ID, true)
	requireCode(t, err, xerrors.ErrCodeForbidden)
}

func (f *projectBudgetFixture) keyService(t *testing.T) *APIKeyService {
	t.Helper()

	keys := NewAPIKeyService(APIKeyServiceParams{
		CacheConfig: xcache.Config{Mode: xcache.ModeMemory}, Ent: f.client, ProjectService: f.svc, KeyPrefix: "ah",
	})
	t.Cleanup(keys.Stop)

	return keys
}

func (f *projectBudgetFixture) serviceAccountKey(t *testing.T, owner *ent.User, p *ent.Project) *ent.APIKey {
	t.Helper()

	value, err := GenerateAPIKey("ah")
	require.NoError(t, err)

	return f.client.APIKey.Create().SetName("sa-" + value[len(value)-6:]).SetKey(value).
		SetUserID(owner.ID).SetProjectID(p.ID).SetType(apikey.TypeServiceAccount).
		SetScopes([]string{string(scopes.ScopeWriteAPIKeys)}).SaveX(f.seed)
}

func TestCreateKeys_RejectedWhenProjectSuspended(t *testing.T) {
	f := setupProjectBudgetFixture(t)
	keys := f.keyService(t)
	f.client.UserProject.Create().SetUserID(f.member.ID).SetProjectID(f.projA2.ID).SaveX(f.seed)

	require.NoError(t, f.svc.SetProjectSpendSuspended(f.callerCtx(t, f.admin), f.projA.ID, true))

	personal := apikey.TypePersonal
	serviceAccount := apikey.TypeServiceAccount

	cases := []struct {
		name string
		typ  *apikey.Type
	}{
		{"personal", &personal},
		{"service account", &serviceAccount},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := keys.CreateAPIKey(contexts.WithProjectID(f.callerCtx(t, f.owner), f.projA.ID),
				ent.CreateAPIKeyInput{Name: "k-" + c.name, ProjectID: f.projA.ID, Type: c.typ})
			requireCode(t, err, xerrors.ErrCodeForbidden)

			_, err = keys.CreateAPIKey(contexts.WithProjectID(f.callerCtx(t, f.ownerB), f.projA2.ID),
				ent.CreateAPIKeyInput{Name: "k-" + c.name, ProjectID: f.projA2.ID, Type: c.typ})
			require.NoError(t, err)
		})
	}

	_, err := keys.CreatePersonalAPIKeyForUser(f.callerCtx(t, f.owner), f.projA.ID, f.member.ID, "laptop")
	requireCode(t, err, xerrors.ErrCodeForbidden)

	_, err = keys.CreatePersonalAPIKeyForUser(f.callerCtx(t, f.ownerB), f.projA2.ID, f.member.ID, "laptop")
	require.NoError(t, err)

	saA := f.serviceAccountKey(t, f.owner, f.projA)
	ctxA := contexts.WithAPIKey(ent.NewContext(context.Background(), f.client), saA)
	_, err = keys.CreateLLMAPIKey(ctxA, saA, "llm")
	requireCode(t, err, xerrors.ErrCodeForbidden)

	saA2 := f.serviceAccountKey(t, f.ownerB, f.projA2)
	ctxA2 := contexts.WithAPIKey(ent.NewContext(context.Background(), f.client), saA2)
	_, err = keys.CreateLLMAPIKey(ctxA2, saA2, "llm")
	require.NoError(t, err)
}

func TestSuspendKeepsKeyStatus(t *testing.T) {
	f := setupProjectBudgetFixture(t)
	admin := f.callerCtx(t, f.admin)

	enabled := f.serviceAccountKey(t, f.owner, f.projA)
	disabled := f.serviceAccountKey(t, f.owner, f.projA)
	f.client.APIKey.UpdateOneID(disabled.ID).SetStatus(apikey.StatusDisabled).ExecX(f.seed)

	require.NoError(t, f.svc.SetProjectSpendSuspended(admin, f.projA.ID, true))
	require.NoError(t, f.svc.SetProjectSpendSuspended(admin, f.projA.ID, false))

	require.Equal(t, apikey.StatusEnabled, f.client.APIKey.GetX(f.seed, enabled.ID).Status)
	require.Equal(t, apikey.StatusDisabled, f.client.APIKey.GetX(f.seed, disabled.ID).Status)
}

func TestAuthorizePlayground_RejectedWhenProjectSuspended(t *testing.T) {
	f := setupPlaygroundFixture(t)
	f.client.Project.UpdateOneID(f.projectA.ID).SetSpendSuspendedAt(time.Now()).ExecX(f.ctx)

	_, err := f.svc.AuthorizePlayground(f.callerCtx(t, f.memberA, f.projectA.ID), f.allowed.ID)
	requireCode(t, err, xerrors.ErrCodeForbidden)

	// System channel readers are also blocked once a suspended project is selected.
	_, err = f.svc.AuthorizePlayground(f.callerCtx(t, f.sysAdmin, f.projectA.ID), 0)
	requireCode(t, err, xerrors.ErrCodeForbidden)

	f.client.Project.UpdateOneID(f.projectA.ID).ClearSpendSuspendedAt().ExecX(f.ctx)

	_, err = f.svc.AuthorizePlayground(f.callerCtx(t, f.memberA, f.projectA.ID), f.allowed.ID)
	require.NoError(t, err)
}

func TestProjectBudget_DelegatedPluginRejected(t *testing.T) {
	f := setupProjectBudgetFixture(t)
	admin := f.callerCtx(t, f.admin)

	require.NoError(t, f.svc.UpdateProjectBudget(admin, f.projA.ID, lo.ToPtr(100.0), lo.ToPtr(70)))

	plugin, err := authz.DelegatePlugin(admin, 1, []string{"read_projects", "write_projects"})
	require.NoError(t, err)
	require.Error(t, authz.RequireDirectUser(plugin))

	_, err = f.svc.ListProjectBudgets(plugin, time.UTC)
	require.Error(t, err)

	_, err = f.svc.GetProjectBudget(plugin, f.projA.ID, time.UTC)
	require.Error(t, err)

	require.Error(t, f.svc.UpdateProjectBudget(plugin, f.projA.ID, lo.ToPtr(1.0), lo.ToPtr(10)))
	require.Error(t, f.svc.SetProjectSpendSuspended(plugin, f.projA.ID, true))

	got, err := f.svc.GetProjectBudget(admin, f.projA.ID, time.UTC)
	require.NoError(t, err)
	require.Equal(t, 100.0, *got.MonthlyBudget)
	require.Equal(t, 70, got.WarnPercent)
	require.False(t, got.Suspended)
}
