// 职责: 验证公司停用与邀请邮箱属于其他公司的 REST 错误带稳定错误码。
// 关联文件:
//   internal/server/api/auth.go
//   internal/server/api/oidc.go
//   internal/server/api/invitation.go
//   internal/server/api/error.go

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/company"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/xcache"
	"github.com/looplj/axonhub/internal/server/biz"
)

func TestRefreshInSuspendedCompanyReturnsErrorCode(t *testing.T) {
	client := enttest.NewEntClient(t, "sqlite3", "file:auth-refresh-suspended?mode=memory&_fk=1")
	t.Cleanup(func() { _ = client.Close() })

	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), client))
	client.System.Create().SetKey(biz.SystemKeySecretKey).SetValue("test-secret").SaveX(ctx)
	co := client.Company.Create().SetName("Suspended").SetStatus(company.StatusSuspended).SaveX(ctx)
	u := client.User.Create().SetEmail("s@example.com").SetPassword("x").SetStatus(user.StatusActivated).
		SetCompanyID(co.ID).SaveX(ctx)

	service := &biz.AuthService{
		SystemService: &biz.SystemService{Cache: xcache.NewFromConfig[ent.System](xcache.Config{})},
		UserService:   &biz.UserService{UserCache: xcache.NewFromConfig[ent.User](xcache.Config{})},
	}
	authTime := time.Now().Add(-25 * 24 * time.Hour)
	token, err := service.GenerateJWTTokenAt(ctx, u, authTime, authTime)
	require.NoError(t, err)

	router := gin.New()
	router.POST("/admin/auth/refresh", (&AuthHandlers{AuthService: service}).Refresh)
	req := httptest.NewRequest(http.MethodPost, "/admin/auth/refresh", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusForbidden, w.Code)

	var body objects.ErrorResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "Company is suspended", body.Error.Message)
	require.Equal(t, "company_suspended", body.Error.Code)
}

func TestOIDCCompanySuspendedBodyHasErrorCode(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)

	oidcCompanySuspended(c)

	require.Equal(t, http.StatusForbidden, w.Code)

	var body map[string]string
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "Company is suspended", body["error"])
	require.Equal(t, "company_suspended", body["code"])
}

func TestInvitationRegisterErrorCodes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		err  error
		code string
	}{
		{err: fmt.Errorf("register: %w", biz.ErrEmailBelongsToOtherCompany), code: "email_belongs_to_other_company"},
		{err: fmt.Errorf("invitation expired"), code: ""},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/", nil)

		invitationRegisterError(c, tc.err)

		require.Equal(t, http.StatusBadRequest, w.Code)

		var body objects.ErrorResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		require.Equal(t, tc.err.Error(), body.Error.Message)
		require.Equal(t, tc.code, body.Error.Code)
	}
}
