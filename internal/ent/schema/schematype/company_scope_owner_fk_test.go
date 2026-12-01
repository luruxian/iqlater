// 职责: 验证公司写入钩子同时校验次级归属外键（成员的用户、Key 的用户、用户角色的角色），以及可变归属外键被改到别家公司时被拒。
// 关联文件:
//   internal/ent/schema/schematype/company_scope.go
//   internal/ent/schema/schematype/company_scope_test.go
// 注意事项:
//   使用外部测试包 schematype_test，复用 company_scope_test.go 的 seedCompany。

package schematype_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent/schema/schematype"
)

func TestCompanyScopeChecksSecondaryOwnerKeys(t *testing.T) {
	client := newCompanyClient(t)
	ctx := authz.WithTestBypass(t.Context())
	a := seedCompany(t, ctx, client, "a")
	b := seedCompany(t, ctx, client, "b")
	ctxA := withCompany(ctx, a.company.ID)

	requireCross := func(t *testing.T, err error) {
		t.Helper()
		require.True(t, errors.Is(err, schematype.ErrCrossCompanyWrite), "got %v", err)
	}

	t.Run("create rejects a foreign secondary owner", func(t *testing.T) {
		_, err := client.UserProject.Create().SetProjectID(a.project.ID).SetUserID(b.user.ID).Save(ctxA)
		requireCross(t, err)

		_, err = client.APIKey.Create().SetProjectID(a.project.ID).SetUserID(b.user.ID).SetKey("k-fk").SetName("fk").Save(ctxA)
		requireCross(t, err)

		_, err = client.UserRole.Create().SetUserID(a.user.ID).SetRoleID(b.role.ID).Save(ctxA)
		requireCross(t, err)
	})

	t.Run("create accepts own secondary owners", func(t *testing.T) {
		u := client.User.Create().SetEmail("second@a.example").SetPassword("x").SaveX(ctxA)
		_, err := client.UserProject.Create().SetProjectID(a.project.ID).SetUserID(u.ID).Save(ctxA)
		require.NoError(t, err)

		_, err = client.UserRole.Create().SetUserID(u.ID).SetRoleID(a.role.ID).Save(ctxA)
		require.NoError(t, err)
	})

	t.Run("update rejects moving a row to a foreign owner", func(t *testing.T) {
		err := client.Request.UpdateOneID(a.request.ID).SetChannelID(b.channel.ID).Exec(ctxA)
		requireCross(t, err)

		identity := client.OIDCIdentity.Create().SetUserID(a.user.ID).SetIssuer("https://issuer.invalid").SetSubject("sub-a").SaveX(ctxA)
		err = client.OIDCIdentity.UpdateOneID(identity.ID).SetUserID(b.user.ID).Exec(ctxA)
		requireCross(t, err)

		require.Equal(t, a.channel.ID, client.Request.GetX(ctx, a.request.ID).ChannelID)
		require.Equal(t, a.user.ID, client.OIDCIdentity.GetX(ctx, identity.ID).UserID)
	})

	t.Run("update keeps own owners", func(t *testing.T) {
		err := client.Request.UpdateOneID(a.request.ID).SetChannelID(a.channel.ID).Exec(ctxA)
		require.NoError(t, err)
	})
}
