// 职责: 验证公司停用后密码登录、JWT 和 API Key 鉴权都被拒绝，恢复后重新可用。
// 关联文件:
//   internal/server/biz/auth.go
//   internal/server/biz/auth_company.go
//   internal/server/biz/company.go

package biz

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/company"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/pkg/xcache"
)

func TestSuspendedCompanyRejectsJWTAndAPIKey(t *testing.T) {
	authService, client, cleanup := setupTestAuthService(t, xcache.Config{Mode: xcache.ModeMemory})
	defer cleanup()
	defer client.Close()

	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), client))

	co := client.Company.Create().SetName("Acme").SetStatus(company.StatusActive).SaveX(ctx)

	hashed, err := HashPassword("pw-123456")
	require.NoError(t, err)

	u := client.User.Create().SetEmail("member@acme.example").SetPassword(hashed).
		SetFirstName("M").SetLastName("U").SetStatus(user.StatusActivated).SetCompanyID(co.ID).SaveX(ctx)
	proj := client.Project.Create().SetName("dept").SetStatus(project.StatusActive).SetCompanyID(co.ID).SaveX(ctx)
	client.UserProject.Create().SetUserID(u.ID).SetProjectID(proj.ID).SaveX(ctx)

	keyValue, err := GenerateAPIKey("ah")
	require.NoError(t, err)
	client.APIKey.Create().SetName("k").SetKey(keyValue).SetUserID(u.ID).SetProjectID(proj.ID).
		SetType(apikey.TypeUser).SetStatus(apikey.StatusEnabled).SaveX(ctx)

	token, err := authService.GenerateJWTToken(ctx, u)
	require.NoError(t, err)

	setStatus := func(status company.Status) {
		client.Company.UpdateOneID(co.ID).SetStatus(status).ExecX(ctx)
		// Task 7 invalidates these caches when the company status changes.
		authService.UserService.invalidateUserCache(ctx, u.ID)
	}

	// Active: everything works.
	_, err = authService.AuthenticateUser(ctx, u.Email, "pw-123456")
	require.NoError(t, err)
	_, err = authService.AuthenticateJWTToken(ctx, token)
	require.NoError(t, err)
	_, err = authService.AuthenticateAPIKey(ctx, keyValue)
	require.NoError(t, err)

	setStatus(company.StatusSuspended)

	_, err = authService.AuthenticateUser(ctx, u.Email, "pw-123456")
	require.ErrorIs(t, err, ErrCompanySuspended)
	_, err = authService.AuthenticateJWTToken(ctx, token)
	require.ErrorIs(t, err, ErrCompanySuspended)
	require.NotErrorIs(t, err, ErrInvalidJWT)
	_, err = authService.AuthenticateAPIKey(ctx, keyValue)
	require.ErrorIs(t, err, ErrCompanySuspended)
	require.NotErrorIs(t, err, ErrInvalidAPIKey)

	// A wrong password never reveals the suspension.
	_, err = authService.AuthenticateUser(ctx, u.Email, "wrong-password")
	require.ErrorIs(t, err, ErrInvalidPassword)

	require.ErrorIs(t, authService.CheckUserCompanyActive(ctx, u), ErrCompanySuspended)

	setStatus(company.StatusActive)

	_, err = authService.AuthenticateUser(ctx, u.Email, "pw-123456")
	require.NoError(t, err)
	_, err = authService.AuthenticateJWTToken(ctx, token)
	require.NoError(t, err)
	_, err = authService.AuthenticateAPIKey(ctx, keyValue)
	require.NoError(t, err)
	require.NoError(t, authService.CheckUserCompanyActive(ctx, u))
}

func TestCompanyServiceGetCompanyIsHostRead(t *testing.T) {
	client := setupTestDB(t)
	defer client.Close()

	seed := authz.WithTestBypass(ent.NewContext(context.Background(), client))
	co := client.Company.Create().SetName("Acme").SaveX(seed)

	svc := NewCompanyService(CompanyServiceParams{Ent: client})

	// No principal and no bypass: the company policy alone would deny this read.
	got, err := svc.GetCompany(ent.NewContext(context.Background(), client), co.ID)
	require.NoError(t, err)
	require.Equal(t, co.ID, got.ID)

	_, err = svc.GetCompany(context.Background(), 9999)
	require.True(t, ent.IsNotFound(err), "got %v", err)
}
