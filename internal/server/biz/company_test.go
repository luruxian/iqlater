// 职责: 验证公司管理服务只对平台管理员开放（含只读进入别家公司时）、不能停用平台公司、停用/恢复立即让缓存失效。
// 关联文件:
//   internal/server/biz/company.go
//   internal/server/biz/auth_company.go
//   internal/scopes/platform.go

package biz

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/company"
	"github.com/looplj/axonhub/internal/ent/invitation"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/pkg/xcache"
)

type companyFixture struct {
	client   *ent.Client
	seed     context.Context
	platform *ent.Company
	other    *ent.Company
	admin    *ent.User
	member   *ent.User
}

func newCompanyFixture(t *testing.T, client *ent.Client) *companyFixture {
	t.Helper()

	seed := authz.WithTestBypass(ent.NewContext(context.Background(), client))
	platform := client.Company.Query().Where(company.IsPlatform(true)).FirstX(seed)
	if platform == nil {
		platform = client.Company.Create().SetName("Platform").SetIsPlatform(true).SaveX(seed)
	}
	other := client.Company.Create().SetName("Other").SaveX(seed)

	admin := client.User.Create().SetEmail("admin@platform.example").SetPassword("x").
		SetStatus(user.StatusActivated).SetIsOwner(true).SetIsPlatformAdmin(true).
		SetCompanyID(platform.ID).SaveX(seed)
	admin.Edges.Company = platform

	member := client.User.Create().SetEmail("owner@other.example").SetPassword("x").
		SetStatus(user.StatusActivated).SetIsOwner(true).SetCompanyID(other.ID).SaveX(seed)
	member.Edges.Company = other

	return &companyFixture{client: client, seed: seed, platform: platform, other: other, admin: admin, member: member}
}

// userCtx is a request context of u in its own company.
func (f *companyFixture) userCtx(u *ent.User) context.Context {
	ctx := ent.NewContext(context.Background(), f.client)
	ctx = contexts.WithUser(ctx, u)

	return contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: u.CompanyID})
}

// foreignCtx is the platform admin viewing companyID read-only.
func (f *companyFixture) foreignCtx(companyID int) context.Context {
	ctx := ent.NewContext(context.Background(), f.client)
	ctx = contexts.WithUser(ctx, f.admin)

	return contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: companyID, Foreign: true})
}

func TestCompanyServicePlatformAdminOnly(t *testing.T) {
	client := setupTestDB(t)
	defer client.Close()

	f := newCompanyFixture(t, client)
	svc := NewCompanyService(CompanyServiceParams{Ent: client})

	t.Run("non platform admin is denied", func(t *testing.T) {
		ctx := f.userCtx(f.member)

		_, err := svc.CreateCompany(ctx, "Nope")
		require.ErrorContains(t, err, "permission denied")

		require.ErrorContains(t, svc.SetCompanyStatus(ctx, f.other.ID, company.StatusSuspended), "permission denied")

		_, err = svc.CreateCompanyAdminInvitation(ctx, f.other.ID, nil)
		require.ErrorContains(t, err, "permission denied")

		_, err = svc.ListCompanies(ctx)
		require.ErrorContains(t, err, "permission denied")

		require.False(t, client.Company.Query().Where(company.NameEQ("Nope")).ExistX(f.seed))
		require.Equal(t, company.StatusActive, client.Company.GetX(f.seed, f.other.ID).Status)
		require.Zero(t, client.Invitation.Query().CountX(f.seed))
	})

	t.Run("platform admin succeeds", func(t *testing.T) {
		ctx := f.userCtx(f.admin)

		created, err := svc.CreateCompany(ctx, "  New Co  ")
		require.NoError(t, err)
		require.Equal(t, "New Co", created.Name)
		require.False(t, created.IsPlatform)
		require.Equal(t, company.StatusActive, created.Status)

		require.NoError(t, svc.SetCompanyStatus(ctx, created.ID, company.StatusSuspended))
		got := client.Company.GetX(f.seed, created.ID)
		require.Equal(t, company.StatusSuspended, got.Status)
		require.NotNil(t, got.SuspendedAt)

		require.NoError(t, svc.SetCompanyStatus(ctx, created.ID, company.StatusActive))
		got = client.Company.GetX(f.seed, created.ID)
		require.Equal(t, company.StatusActive, got.Status)
		require.Nil(t, got.SuspendedAt)

		inv, err := svc.CreateCompanyAdminInvitation(ctx, created.ID, nil)
		require.NoError(t, err)
		require.NotEmpty(t, inv.Token)
		require.Equal(t, "New Co", inv.Info.CompanyName)
		require.Equal(t, 1, inv.Info.MaxUses)

		row := client.Invitation.Query().Where(invitation.TokenHashEQ(hashInvitationToken(inv.Token))).OnlyX(f.seed)
		require.Equal(t, created.ID, row.CompanyID)
		require.Nil(t, row.ProjectID)
		require.Nil(t, row.RoleID)
		require.True(t, row.GrantsCompanyOwner)
		require.Equal(t, 1, row.MaxUses)

		list, err := svc.ListCompanies(ctx)
		require.NoError(t, err)
		require.Len(t, list, 3)
		counts := map[int]int{}
		for _, s := range list {
			counts[s.Company.ID] = s.UserCount
		}
		require.Equal(t, 1, counts[f.platform.ID])
		require.Equal(t, 1, counts[f.other.ID])
		require.Equal(t, 0, counts[created.ID])
	})

	t.Run("platform admin in a foreign company view succeeds", func(t *testing.T) {
		ctx := f.foreignCtx(f.other.ID)

		created, err := svc.CreateCompany(ctx, "Created From Foreign View")
		require.NoError(t, err)
		require.False(t, created.IsPlatform)

		require.NoError(t, svc.SetCompanyStatus(ctx, f.other.ID, company.StatusSuspended))
		require.Equal(t, company.StatusSuspended, client.Company.GetX(f.seed, f.other.ID).Status)
		require.NoError(t, svc.SetCompanyStatus(ctx, f.other.ID, company.StatusActive))

		inv, err := svc.CreateCompanyAdminInvitation(ctx, created.ID, nil)
		require.NoError(t, err)
		require.NotEmpty(t, inv.Token)

		list, err := svc.ListCompanies(ctx)
		require.NoError(t, err)
		require.Len(t, list, 4)
	})

	t.Run("unknown company is rejected", func(t *testing.T) {
		ctx := f.userCtx(f.admin)

		require.Error(t, svc.SetCompanyStatus(ctx, 9999, company.StatusSuspended))
		_, err := svc.CreateCompanyAdminInvitation(ctx, 9999, nil)
		require.Error(t, err)
	})
}

func TestCannotSuspendPlatformCompany(t *testing.T) {
	client := setupTestDB(t)
	defer client.Close()

	f := newCompanyFixture(t, client)
	svc := NewCompanyService(CompanyServiceParams{Ent: client})

	err := svc.SetCompanyStatus(f.userCtx(f.admin), f.platform.ID, company.StatusSuspended)
	require.ErrorContains(t, err, "cannot suspend the platform company")
	require.Equal(t, company.StatusActive, client.Company.GetX(f.seed, f.platform.ID).Status)
}

func TestCannotInviteAdminIntoPlatformCompany(t *testing.T) {
	client := setupTestDB(t)
	defer client.Close()

	f := newCompanyFixture(t, client)
	svc := NewCompanyService(CompanyServiceParams{Ent: client})

	_, err := svc.CreateCompanyAdminInvitation(f.userCtx(f.admin), f.platform.ID, nil)
	require.ErrorContains(t, err, "cannot invite admins into the platform company")
	require.Equal(t, 0, client.Invitation.Query().Where(invitation.CompanyID(f.platform.ID)).CountX(f.seed))

	_, err = svc.CreateCompanyAdminInvitation(f.userCtx(f.admin), f.other.ID, nil)
	require.NoError(t, err)
}

func TestSetCompanyStatusInvalidatesCachedUsersAndKeys(t *testing.T) {
	authService, client, cleanup := setupTestAuthService(t, xcache.Config{Mode: xcache.ModeMemory})
	defer cleanup()
	defer client.Close()

	f := newCompanyFixture(t, client)
	svc := NewCompanyService(CompanyServiceParams{
		Ent:           client,
		UserService:   authService.UserService,
		APIKeyService: authService.APIKeyService,
	})
	authService.CompanyService = svc

	hashed, err := HashPassword("pw-123456")
	require.NoError(t, err)

	u := client.User.Create().SetEmail("member@other.example").SetPassword(hashed).
		SetFirstName("M").SetLastName("U").SetStatus(user.StatusActivated).SetCompanyID(f.other.ID).SaveX(f.seed)
	proj := client.Project.Create().SetName("dept").SetStatus(project.StatusActive).SetCompanyID(f.other.ID).SaveX(f.seed)
	client.UserProject.Create().SetUserID(u.ID).SetProjectID(proj.ID).SaveX(f.seed)

	keyValue, err := GenerateAPIKey("ah")
	require.NoError(t, err)
	client.APIKey.Create().SetName("k").SetKey(keyValue).SetUserID(u.ID).SetProjectID(proj.ID).
		SetType(apikey.TypeUser).SetStatus(apikey.StatusEnabled).SaveX(f.seed)

	token, err := authService.GenerateJWTToken(f.seed, u)
	require.NoError(t, err)

	ctx := ent.NewContext(context.Background(), client)

	// Warm the user and API key caches with the active company.
	_, err = authService.AuthenticateJWTToken(ctx, token)
	require.NoError(t, err)
	_, err = authService.AuthenticateAPIKey(ctx, keyValue)
	require.NoError(t, err)

	require.NoError(t, svc.SetCompanyStatus(f.userCtx(f.admin), f.other.ID, company.StatusSuspended))

	_, err = authService.AuthenticateJWTToken(ctx, token)
	require.ErrorIs(t, err, ErrCompanySuspended)
	_, err = authService.AuthenticateAPIKey(ctx, keyValue)
	require.ErrorIs(t, err, ErrCompanySuspended)

	require.NoError(t, svc.SetCompanyStatus(f.userCtx(f.admin), f.other.ID, company.StatusActive))

	_, err = authService.AuthenticateJWTToken(ctx, token)
	require.NoError(t, err)
	_, err = authService.AuthenticateAPIKey(ctx, keyValue)
	require.NoError(t, err)
}
