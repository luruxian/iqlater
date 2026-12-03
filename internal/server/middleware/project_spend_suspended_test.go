// 职责: 验证部门暂停花费后模型调用入口返回 403，而 OpenAPI 与管理端 GraphQL 的读访问不受影响。
// 关联文件:
//   internal/server/middleware/project_spend_suspended.go
//   internal/server/middleware/auth.go
//   internal/server/biz/project_budget.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package middleware

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/server/biz"
)

// setProjectSpendSuspended flips the fixture project's suspension and drops its cache entry,
// mirroring what ProjectService.SetProjectSpendSuspended does after commit.
func setProjectSpendSuspended(t *testing.T, fixture adminGraphqlAuthFixture, suspended bool) {
	t.Helper()

	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), fixture.client))
	upd := fixture.client.Project.UpdateOneID(fixture.projectID)
	if suspended {
		upd.SetSpendSuspendedAt(time.Now())
	} else {
		upd.ClearSpendSuspendedAt()
	}

	require.NoError(t, upd.Exec(ctx))
	require.NoError(t, fixture.projectSvc.ProjectCache.Delete(ctx, fmt.Sprintf("project:%d", fixture.projectID)))
}

func serveChat(t *testing.T, fixture adminGraphqlAuthFixture, handler gin.HandlerFunc, path string, bearer string) (int, bool) {
	t.Helper()

	called := false
	engine := gin.New()
	engine.Use(WithEntClient(fixture.client))
	engine.POST("/v1/chat", handler, func(c *gin.Context) {
		called = true
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodPost, path, nil)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	return w.Code, called
}

func TestAbortIfProjectSpendSuspended(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	now := time.Now()
	suspended := &ent.APIKey{Edges: ent.APIKeyEdges{Project: &ent.Project{SpendSuspendedAt: &now}}}
	require.True(t, abortIfProjectSpendSuspended(c, suspended))
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), biz.ErrProjectSpendSuspended.Error())

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	require.False(t, abortIfProjectSpendSuspended(c, &ent.APIKey{Edges: ent.APIKeyEdges{Project: &ent.Project{}}}))
	require.False(t, abortIfProjectSpendSuspended(c, &ent.APIKey{}))
	require.False(t, c.IsAborted())
}

func TestWithAPIKeyConfig_SuspendedProjectIsForbidden(t *testing.T) {
	gin.SetMode(gin.TestMode)

	fixture := setupAdminGraphqlAuth(t)

	for _, allowNoAuth := range []bool{false, true} {
		fixture.auth.AllowNoAuth = allowNoAuth

		setProjectSpendSuspended(t, fixture, true)

		code, called := serveChat(t, fixture, WithAPIKeyConfig(fixture.auth, nil), "/v1/chat", fixture.userKey)
		require.Equal(t, http.StatusForbidden, code, "allowNoAuth=%v", allowNoAuth)
		require.False(t, called, "allowNoAuth=%v", allowNoAuth)

		setProjectSpendSuspended(t, fixture, false)

		code, called = serveChat(t, fixture, WithAPIKeyConfig(fixture.auth, nil), "/v1/chat", fixture.userKey)
		require.Equal(t, http.StatusOK, code, "allowNoAuth=%v", allowNoAuth)
		require.True(t, called, "allowNoAuth=%v", allowNoAuth)
	}
}

func TestWithGeminiKeyAuth_SuspendedProjectIsForbidden(t *testing.T) {
	gin.SetMode(gin.TestMode)

	fixture := setupAdminGraphqlAuth(t)
	setProjectSpendSuspended(t, fixture, true)

	code, called := serveChat(t, fixture, WithGeminiKeyAuth(fixture.auth), "/v1/chat?key="+fixture.userKey, "")
	require.Equal(t, http.StatusForbidden, code)
	require.False(t, called)
}

func TestWithAdminGraphqlAuth_SuspendedProjectStillReadable(t *testing.T) {
	gin.SetMode(gin.TestMode)

	fixture := setupAdminGraphqlAuth(t)
	setProjectSpendSuspended(t, fixture, true)

	engine := gin.New()
	engine.Use(WithEntClient(fixture.client))
	engine.POST("/admin/graphql", WithAdminGraphqlAuth(fixture.auth), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodPost, "/admin/graphql", nil)
	req.Header.Set("Authorization", "Bearer "+fixture.saKey)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
}

func TestWithOpenAPIAuth_SuspendedProjectStillAuthenticates(t *testing.T) {
	gin.SetMode(gin.TestMode)

	fixture := setupAdminGraphqlAuth(t)
	setProjectSpendSuspended(t, fixture, true)

	code, called := serveChat(t, fixture, WithOpenAPIAuth(fixture.auth), "/v1/chat", fixture.saKey)
	require.Equal(t, http.StatusOK, code)
	require.True(t, called)
}

func TestArchivedThenUnarchived_StillSuspended(t *testing.T) {
	gin.SetMode(gin.TestMode)

	fixture := setupAdminGraphqlAuth(t)
	setProjectSpendSuspended(t, fixture, true)

	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), fixture.client))
	_, err := fixture.projectSvc.UpdateProjectStatus(ctx, fixture.projectID, project.StatusArchived)
	require.NoError(t, err)
	_, err = fixture.projectSvc.UpdateProjectStatus(ctx, fixture.projectID, project.StatusActive)
	require.NoError(t, err)

	code, called := serveChat(t, fixture, WithAPIKeyConfig(fixture.auth, nil), "/v1/chat", fixture.userKey)
	require.Equal(t, http.StatusForbidden, code)
	require.False(t, called)
}
