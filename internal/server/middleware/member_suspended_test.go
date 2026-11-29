// 职责: 验证 abortIfMemberSuspended 把停用成员映射为 403 并放过其他错误，以及 WithAPIKeyConfig 在 noauth 回退下仍拒绝停用成员。
// 关联文件:
//   internal/server/middleware/member_suspended.go
//   internal/server/biz/project_member_budget.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package middleware

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/userproject"
	"github.com/looplj/axonhub/internal/server/biz"
)

func TestAbortIfMemberSuspended(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	require.True(t, abortIfMemberSuspended(c, fmt.Errorf("x: %w", biz.ErrMemberSuspended)))
	require.Equal(t, http.StatusForbidden, w.Code)

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	require.False(t, abortIfMemberSuspended(c, biz.ErrInvalidAPIKey))
	require.False(t, c.IsAborted())
	require.False(t, w.Flushed || w.Body.Len() > 0)
}

func TestWithAPIKeyConfig_SuspendedMemberIsForbiddenEvenWithNoAuthFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)

	fixture := setupAdminGraphqlAuth(t)
	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), fixture.client))
	require.NoError(t, fixture.client.UserProject.Update().
		SetMemberStatus(userproject.MemberStatusSuspended).Exec(ctx))

	for _, allowNoAuth := range []bool{false, true} {
		fixture.auth.AllowNoAuth = allowNoAuth

		called := false
		engine := gin.New()
		engine.Use(WithEntClient(fixture.client))
		engine.POST("/v1/chat", WithAPIKeyConfig(fixture.auth, nil), func(c *gin.Context) {
			called = true
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodPost, "/v1/chat", nil)
		req.Header.Set("Authorization", "Bearer "+fixture.userKey)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)

		require.Equal(t, http.StatusForbidden, w.Code, "allowNoAuth=%v", allowNoAuth)
		require.False(t, called, "allowNoAuth=%v", allowNoAuth)
	}
}
