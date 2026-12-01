// 职责: 验证邀请注册把用户放进邀请所属公司：公司管理员邀请建出公司管理员，部门邀请沿用部门的公司，别家公司的邮箱被拒绝。
// 关联文件:
//   internal/server/biz/invitation.go
//   internal/server/biz/company.go

package biz

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent/company"
	"github.com/looplj/axonhub/internal/ent/invitation"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/userproject"
)

func TestCompanyAdminInvitationCreatesOwner(t *testing.T) {
	invitations, client, ctx := setupInvitationService(t)
	defer client.Close()

	f := newCompanyFixture(t, client)
	companies := NewCompanyService(CompanyServiceParams{Ent: client})

	created, err := companies.CreateCompanyAdminInvitation(f.userCtx(f.admin), f.other.ID, nil)
	require.NoError(t, err)

	info, err := invitations.GetInvitation(ctx, created.Token)
	require.NoError(t, err)
	require.Equal(t, "Other", info.CompanyName)
	require.Empty(t, info.ProjectName)

	registered, err := invitations.RegisterInvitation(ctx, created.Token, "boss@other.example", "password", "Boss", "Other")
	require.NoError(t, err)
	require.Equal(t, f.other.ID, registered.CompanyID)
	require.True(t, registered.IsOwner)
	require.False(t, registered.IsPlatformAdmin)
	require.Zero(t, client.UserProject.Query().Where(userproject.UserIDEQ(registered.ID)).CountX(ctx))

	// Single use.
	_, err = invitations.RegisterInvitation(ctx, created.Token, "second@other.example", "password", "S", "O")
	require.Error(t, err)
}

func TestCompanyAdminInvitationRejectedForSuspendedCompany(t *testing.T) {
	invitations, client, ctx := setupInvitationService(t)
	defer client.Close()

	f := newCompanyFixture(t, client)
	companies := NewCompanyService(CompanyServiceParams{Ent: client})

	created, err := companies.CreateCompanyAdminInvitation(f.userCtx(f.admin), f.other.ID, nil)
	require.NoError(t, err)
	require.NoError(t, companies.SetCompanyStatus(f.userCtx(f.admin), f.other.ID, company.StatusSuspended))

	_, err = invitations.RegisterInvitation(ctx, created.Token, "boss@other.example", "password", "Boss", "Other")
	require.ErrorContains(t, err, "invitation is no longer valid")
}

func TestEmployeeInvitationCarriesCompany(t *testing.T) {
	invitations, client, ctx := setupInvitationService(t)
	defer client.Close()

	f := newCompanyFixture(t, client)

	dept := client.Project.Create().SetName("dept-other").SetStatus(project.StatusActive).
		SetCompanyID(f.other.ID).SaveX(ctx)
	deptRole := client.Role.Create().SetName("Developer").SetLevel("project").SetProjectID(dept.ID).
		SetCompanyID(f.other.ID).SetScopes([]string{"write_requests"}).SaveX(ctx)

	// The company admin of "Other" invites into its own department.
	created, err := invitations.CreateInvitation(f.userCtx(f.member), dept.ID, deptRole.ID, nil, 1)
	require.NoError(t, err)

	row := client.Invitation.Query().Where(invitation.TokenHashEQ(hashInvitationToken(created.Token))).OnlyX(ctx)
	require.Equal(t, f.other.ID, row.CompanyID)
	require.False(t, row.GrantsCompanyOwner)

	registered, err := invitations.RegisterInvitation(ctx, created.Token, "dev@other.example", "password", "Dev", "Other")
	require.NoError(t, err)
	require.Equal(t, f.other.ID, registered.CompanyID)
	require.False(t, registered.IsOwner)
	require.False(t, registered.IsPlatformAdmin)
	require.True(t, client.UserProject.Query().Where(
		userproject.UserIDEQ(registered.ID), userproject.ProjectIDEQ(dept.ID),
	).ExistX(ctx))
}

func TestInvitationRejectsEmailFromOtherCompany(t *testing.T) {
	invitations, client, ctx := setupInvitationService(t)
	defer client.Close()

	f := newCompanyFixture(t, client)
	companies := NewCompanyService(CompanyServiceParams{Ent: client})

	created, err := companies.CreateCompanyAdminInvitation(f.userCtx(f.admin), f.other.ID, nil)
	require.NoError(t, err)

	// f.admin's email belongs to the platform company.
	_, err = invitations.RegisterInvitation(ctx, created.Token, f.admin.Email, "password", "X", "Y")
	require.ErrorIs(t, err, ErrEmailBelongsToOtherCompany)
	require.EqualError(t, ErrEmailBelongsToOtherCompany, "this email already belongs to another company")

	// An email already in the same company keeps the existing error.
	_, err = invitations.RegisterInvitation(ctx, created.Token, f.member.Email, "password", "X", "Y")
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrEmailBelongsToOtherCompany)
	require.ErrorContains(t, err, "a user with this email already exists")

	// Failed attempts do not consume the invitation.
	row := client.Invitation.Query().Where(invitation.TokenHashEQ(hashInvitationToken(created.Token))).OnlyX(ctx)
	require.Zero(t, row.UsedCount)

}
