// 职责: 验证 OIDC JIT 建号归属 provider 配置的公司，role_mappings 只在该公司内解析、不能授予平台级权限。
// 关联文件:
//   internal/server/biz/oidc.go
//   internal/server/biz/oidc_company.go
//   internal/scopes/platform.go

package biz

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/role"
	"github.com/looplj/axonhub/internal/ent/user"
)

func TestOIDCJITUsesProviderCompany(t *testing.T) {
	svc, client := setupTestOIDCService(t)
	defer client.Close()

	f := newCompanyFixture(t, client)

	// Same role name in both companies; the provider's company must win.
	client.Role.Create().SetName("dev").SetLevel(role.LevelSystem).SetCompanyID(f.platform.ID).SaveX(f.seed)
	devB := client.Role.Create().SetName("dev").SetLevel(role.LevelSystem).SetCompanyID(f.other.ID).SaveX(f.seed)

	mappings := []RoleMappingRule{
		{MatchGroup: "owners", DBRole: "system:owner"},
		{MatchGroup: "owners", DBRole: "scope:write_settings"},
		{MatchGroup: "owners", DBRole: "scope:read_users"},
		{MatchGroup: "devs", DBRole: "dev"},
	}

	// Mirrors Callback, which runs the flow under an elevated placeholder user.
	ctx := contexts.WithUser(ent.NewContext(context.Background(), client), &ent.User{IsOwner: true})

	provider := func(id string, companyID int) *oidcProvider {
		return &oidcProvider{config: OIDCProvider{
			ID: id, Name: id, IssuerURL: "https://" + id + ".example", JITEnabled: true,
			Company: companyID, RoleMappingRules: mappings,
		}}
	}

	t.Run("provider company B", func(t *testing.T) {
		u, err := svc.resolveUser(ctx, provider("idp-b", f.other.ID), "sub-owner", "owner2@other.example", true,
			"Owner Two", "", "", "", []string{"owners"})
		require.NoError(t, err)

		got := client.User.GetX(f.seed, u.ID)
		require.Equal(t, f.other.ID, got.CompanyID)
		require.True(t, got.IsOwner)
		require.False(t, got.IsPlatformAdmin)
		// Platform scopes never reach users outside the platform company.
		require.NotContains(t, got.Scopes, "write_settings")
		require.Contains(t, got.Scopes, "read_users")

		dev, err := svc.resolveUser(ctx, provider("idp-b", f.other.ID), "sub-dev", "dev@other.example", true,
			"Dev", "", "", "", []string{"devs"})
		require.NoError(t, err)

		roles := client.User.GetX(f.seed, dev.ID).QueryRoles().AllX(f.seed)
		require.Len(t, roles, 1)
		require.Equal(t, devB.ID, roles[0].ID)
	})

	t.Run("company 0 means the platform company", func(t *testing.T) {
		u, err := svc.resolveUser(ctx, provider("idp-platform", 0), "sub-p", "owner@platform2.example", true,
			"P Owner", "", "", "", []string{"owners"})
		require.NoError(t, err)

		got := client.User.GetX(f.seed, u.ID)
		require.Equal(t, f.platform.ID, got.CompanyID)
		require.True(t, got.IsOwner)
		require.False(t, got.IsPlatformAdmin)
		require.Contains(t, got.Scopes, "write_settings")
	})

	t.Run("sync never touches is_platform_admin or grants platform scopes", func(t *testing.T) {
		p := provider("idp-b-sync", f.other.ID)
		p.config.SyncUserInfo = true

		_, err := svc.resolveUser(ctx, p, "sub-sync", "sync@other.example", true, "Sync", "", "", "", nil)
		require.NoError(t, err)

		u, err := svc.resolveUser(ctx, p, "sub-sync", "sync@other.example", true, "Sync", "", "", "", []string{"owners"})
		require.NoError(t, err)

		got := client.User.GetX(f.seed, u.ID)
		require.True(t, got.IsOwner)
		require.False(t, got.IsPlatformAdmin)
		require.NotContains(t, got.Scopes, "write_settings")
	})

	t.Run("auto-link refuses an email of another company", func(t *testing.T) {
		p := provider("idp-b-link", f.other.ID)
		p.config.AutoLinkByEmail = true

		_, err := svc.resolveUser(ctx, p, "sub-link", f.admin.Email, true, "", "", "", "", nil)
		require.ErrorIs(t, err, ErrEmailBelongsToOtherCompany)
	})

	t.Run("unknown provider company is rejected", func(t *testing.T) {
		_, err := svc.resolveUser(ctx, provider("idp-missing", 9999), "sub-missing", "x@missing.example", true,
			"", "", "", "", nil)
		require.Error(t, err)
		require.False(t, client.User.Query().Where(user.EmailEQ("x@missing.example")).ExistX(f.seed))
	})
}
