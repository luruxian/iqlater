// 职责: 验证平台管理员进入别家公司后，GraphQL 查询可用，mutation 与 REST 写接口在入口被拒绝。
// 关联文件:
//   internal/server/middleware/company.go
//   internal/server/middleware/foreign_company_readonly.go
//   internal/server/gql/foreign_company_readonly.go
//   internal/server/routes.go

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/pkg/xcache"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/internal/server/gql"
	"github.com/looplj/axonhub/internal/server/middleware"
)

func TestForeignCompanyViewRejectsMutationsAtBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db := enttest.NewEntClient(t, "sqlite3", "file:foreign_company_readonly?mode=memory&_fk=1")
	t.Cleanup(func() { _ = db.Close() })

	seed := authz.WithTestBypass(ent.NewContext(context.Background(), db))

	coA := db.Company.Create().SetName("A").SetIsPlatform(true).SaveX(seed)
	coB := db.Company.Create().SetName("B").SaveX(seed)

	admin := db.User.Create().SetEmail("admin@a.example").SetPassword("x").SetStatus(user.StatusActivated).
		SetIsOwner(true).SetIsPlatformAdmin(true).SetCompanyID(coA.ID).SaveX(seed)
	memberA := db.User.Create().SetEmail("m@a.example").SetPassword("x").SetStatus(user.StatusActivated).
		SetCompanyID(coA.ID).SaveX(seed)
	memberB := db.User.Create().SetEmail("m@b.example").SetPassword("x").SetStatus(user.StatusActivated).
		SetCompanyID(coB.ID).SaveX(seed)
	projA := db.Project.Create().SetName("dept-a").SetStatus(project.StatusActive).SetCompanyID(coA.ID).SaveX(seed)
	projB := db.Project.Create().SetName("dept-b").SetStatus(project.StatusActive).SetCompanyID(coB.ID).SaveX(seed)
	upA := db.UserProject.Create().SetUserID(memberA.ID).SetProjectID(projA.ID).SaveX(seed)
	upB := db.UserProject.Create().SetUserID(memberB.ID).SetProjectID(projB.ID).SaveX(seed)

	cacheCfg := xcache.Config{Mode: xcache.ModeMemory}
	projectSvc := biz.NewProjectService(biz.ProjectServiceParams{Ent: db, CacheConfig: cacheCfg})
	apiKeySvc := biz.NewAPIKeyService(biz.APIKeyServiceParams{CacheConfig: cacheCfg, Ent: db, ProjectService: projectSvc, KeyPrefix: "ah"})
	t.Cleanup(apiKeySvc.Stop)
	userSvc := biz.NewUserService(biz.UserServiceParams{CacheConfig: cacheCfg, Ent: db, APIKeyService: apiKeySvc})
	systemSvc := biz.NewSystemService(biz.SystemServiceParams{CacheConfig: cacheCfg, Ent: db})
	require.NoError(t, systemSvc.SetSecretKey(seed, "foreign-company-readonly-secret"))
	companySvc := biz.NewCompanyService(biz.CompanyServiceParams{Ent: db})
	authSvc := biz.NewAuthService(biz.AuthServiceParams{
		SystemService: systemSvc, APIKeyService: apiKeySvc, UserService: userSvc, CompanyService: companySvc, Ent: db,
	})

	token, err := authSvc.GenerateJWTToken(seed, admin)
	require.NoError(t, err)

	handler := gql.NewGraphqlHandlers(gql.Dependencies{Ent: db, UserService: userSvc, ProjectService: projectSvc})

	engine := gin.New()
	engine.Use(middleware.WithEntClient(db))
	adminGroup := engine.Group("/admin",
		middleware.WithJWTAuth(authSvc),
		middleware.WithCompany(companySvc),
		middleware.WithForeignCompanyReadOnly(),
		middleware.WithProjectID(),
	)
	adminGroup.POST("/graphql", func(c *gin.Context) { handler.Graphql.ServeHTTP(c.Writer, c.Request) })
	adminGroup.POST("/invitations", func(c *gin.Context) { c.Status(http.StatusOK) })

	server := httptest.NewServer(engine)
	t.Cleanup(server.Close)

	do := func(path string, headers map[string]string, body any) (int, string) {
		t.Helper()

		payload, err := json.Marshal(body)
		require.NoError(t, err)

		req, err := http.NewRequest(http.MethodPost, server.URL+path, bytes.NewReader(payload))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		for k, v := range headers {
			req.Header.Set(k, v)
		}

		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()

		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		return resp.StatusCode, string(raw)
	}

	companyB := fmt.Sprintf("gid://axonhub/Company/%d", coB.ID)
	projectHeader := func(id int) string { return fmt.Sprintf("gid://axonhub/Project/%d", id) }
	budgetMutation := func(userID int) map[string]any {
		return map[string]any{"query": fmt.Sprintf(
			`mutation { updateProjectMemberBudget(userID: "gid://axonhub/User/%d", monthlyBudget: 42) }`, userID)}
	}

	t.Run("query in foreign company sees only that company", func(t *testing.T) {
		code, body := do("/admin/graphql", map[string]string{"X-Company-ID": companyB},
			map[string]any{"query": `query { projects(first: 10) { edges { node { name } } } }`})
		require.Equal(t, http.StatusOK, code, body)
		require.NotContains(t, body, `"errors"`, body)
		require.Contains(t, body, "dept-b")
		require.NotContains(t, body, "dept-a")
	})

	t.Run("mutation in foreign company is refused", func(t *testing.T) {
		code, body := do("/admin/graphql",
			map[string]string{"X-Company-ID": companyB, "X-Project-ID": projectHeader(projB.ID)},
			budgetMutation(memberB.ID))
		require.Equal(t, http.StatusOK, code, body)
		require.Contains(t, body, "permission denied", body)
		require.Nil(t, db.UserProject.GetX(seed, upB.ID).MonthlyBudget)
	})

	t.Run("REST write in foreign company is refused", func(t *testing.T) {
		code, body := do("/admin/invitations", map[string]string{"X-Company-ID": companyB}, map[string]any{})
		require.Equal(t, http.StatusForbidden, code, body)
	})

	t.Run("same mutation in own company succeeds", func(t *testing.T) {
		code, body := do("/admin/graphql", map[string]string{"X-Project-ID": projectHeader(projA.ID)}, budgetMutation(memberA.ID))
		require.Equal(t, http.StatusOK, code, body)
		require.NotContains(t, body, `"errors"`, body)

		budget := db.UserProject.GetX(seed, upA.ID).MonthlyBudget
		require.NotNil(t, budget)
		require.InDelta(t, 42, *budget, 0.001)
	})

	t.Run("REST write in own company passes the boundary", func(t *testing.T) {
		code, body := do("/admin/invitations", nil, map[string]any{})
		require.Equal(t, http.StatusOK, code, body)
	})
}
