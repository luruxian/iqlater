// 职责: 验证平台管理员只读进入别家公司时，公司管理（列表、新建、停用/恢复、公司管理员邀请）仍可用，其他 mutation 仍被拒绝。
// 关联文件:
//   internal/server/gql/foreign_company_readonly.go
//   internal/server/gql/company.resolvers.go
//   internal/server/biz/company.go
//   internal/server/middleware/company.go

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
	"github.com/looplj/axonhub/internal/ent/company"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/pkg/xcache"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/internal/server/gql"
	"github.com/looplj/axonhub/internal/server/middleware"
)

func TestCompanyManagementAllowedInForeignCompanyView(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db := enttest.NewEntClient(t, "sqlite3", "file:company_management_foreign_view?mode=memory&_fk=1")
	t.Cleanup(func() { _ = db.Close() })

	seed := authz.WithTestBypass(ent.NewContext(context.Background(), db))

	coA := db.Company.Create().SetName("A").SetIsPlatform(true).SaveX(seed)
	coB := db.Company.Create().SetName("B").SaveX(seed)
	coC := db.Company.Create().SetName("C").SaveX(seed)

	admin := db.User.Create().SetEmail("admin@a.example").SetPassword("x").SetStatus(user.StatusActivated).
		SetIsOwner(true).SetIsPlatformAdmin(true).SetCompanyID(coA.ID).SaveX(seed)
	ownerB := db.User.Create().SetEmail("owner@b.example").SetPassword("x").SetStatus(user.StatusActivated).
		SetIsOwner(true).SetCompanyID(coB.ID).SaveX(seed)
	memberB := db.User.Create().SetEmail("m@b.example").SetPassword("x").SetStatus(user.StatusActivated).
		SetCompanyID(coB.ID).SaveX(seed)
	projB := db.Project.Create().SetName("dept-b").SetStatus(project.StatusActive).SetCompanyID(coB.ID).SaveX(seed)
	upB := db.UserProject.Create().SetUserID(memberB.ID).SetProjectID(projB.ID).SaveX(seed)

	cacheCfg := xcache.Config{Mode: xcache.ModeMemory}
	projectSvc := biz.NewProjectService(biz.ProjectServiceParams{Ent: db, CacheConfig: cacheCfg})
	apiKeySvc := biz.NewAPIKeyService(biz.APIKeyServiceParams{CacheConfig: cacheCfg, Ent: db, ProjectService: projectSvc, KeyPrefix: "ah"})
	t.Cleanup(apiKeySvc.Stop)
	userSvc := biz.NewUserService(biz.UserServiceParams{CacheConfig: cacheCfg, Ent: db, APIKeyService: apiKeySvc})
	systemSvc := biz.NewSystemService(biz.SystemServiceParams{CacheConfig: cacheCfg, Ent: db})
	require.NoError(t, systemSvc.SetSecretKey(seed, "company-management-foreign-view-secret"))
	companySvc := biz.NewCompanyService(biz.CompanyServiceParams{Ent: db, UserService: userSvc, APIKeyService: apiKeySvc})
	authSvc := biz.NewAuthService(biz.AuthServiceParams{
		SystemService: systemSvc, APIKeyService: apiKeySvc, UserService: userSvc, CompanyService: companySvc, Ent: db,
	})

	adminToken, err := authSvc.GenerateJWTToken(seed, admin)
	require.NoError(t, err)
	ownerToken, err := authSvc.GenerateJWTToken(seed, ownerB)
	require.NoError(t, err)

	handler := gql.NewGraphqlHandlers(gql.Dependencies{
		Ent: db, UserService: userSvc, ProjectService: projectSvc, CompanyService: companySvc,
	})

	engine := gin.New()
	engine.Use(middleware.WithEntClient(db))
	adminGroup := engine.Group("/admin",
		middleware.WithJWTAuth(authSvc),
		middleware.WithCompany(companySvc),
		middleware.WithForeignCompanyReadOnly(),
		middleware.WithProjectID(),
	)
	adminGroup.POST("/graphql", func(c *gin.Context) { handler.Graphql.ServeHTTP(c.Writer, c.Request) })

	server := httptest.NewServer(engine)
	t.Cleanup(server.Close)

	do := func(token string, headers map[string]string, query string) map[string]any {
		t.Helper()

		payload, err := json.Marshal(map[string]any{"query": query})
		require.NoError(t, err)

		req, err := http.NewRequest(http.MethodPost, server.URL+"/admin/graphql", bytes.NewReader(payload))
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
		require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))

		var out map[string]any
		require.NoError(t, json.Unmarshal(raw, &out), string(raw))

		return out
	}

	requireOK := func(out map[string]any) map[string]any {
		t.Helper()
		require.Nil(t, out["errors"], "%v", out["errors"])

		return out["data"].(map[string]any)
	}
	requireDenied := func(out map[string]any) {
		t.Helper()
		require.NotNil(t, out["errors"])
		require.Contains(t, fmt.Sprint(out["errors"]), "permission denied")
	}

	foreign := map[string]string{"X-Company-ID": fmt.Sprintf("gid://axonhub/Company/%d", coB.ID)}
	companyGID := func(id int) string { return fmt.Sprintf("gid://axonhub/Company/%d", id) }

	t.Run("platform admin in foreign view manages companies", func(t *testing.T) {
		data := requireOK(do(adminToken, foreign, `query { companies { company { name status isPlatform } userCount } }`))
		require.Len(t, data["companies"], 3)

		data = requireOK(do(adminToken, foreign, `mutation { createCompany(name: "D") { id name isPlatform status } }`))
		created := data["createCompany"].(map[string]any)
		require.Equal(t, "D", created["name"])
		require.Equal(t, false, created["isPlatform"])

		requireOK(do(adminToken, foreign, fmt.Sprintf(
			`mutation { setCompanyStatus(id: %q, status: suspended) }`, companyGID(coC.ID))))
		require.Equal(t, company.StatusSuspended, db.Company.GetX(seed, coC.ID).Status)

		requireOK(do(adminToken, foreign, fmt.Sprintf(
			`mutation { setCompanyStatus(id: %q, status: active) }`, companyGID(coC.ID))))
		require.Equal(t, company.StatusActive, db.Company.GetX(seed, coC.ID).Status)

		data = requireOK(do(adminToken, foreign, fmt.Sprintf(
			`mutation { createCompanyAdminInvitation(companyID: %q) { token info { companyName maxUses } } }`, companyGID(coC.ID))))
		inv := data["createCompanyAdminInvitation"].(map[string]any)
		require.NotEmpty(t, inv["token"])
		require.Equal(t, "C", inv["info"].(map[string]any)["companyName"])
	})

	t.Run("platform company cannot be suspended", func(t *testing.T) {
		out := do(adminToken, foreign, fmt.Sprintf(`mutation { setCompanyStatus(id: %q, status: suspended) }`, companyGID(coA.ID)))
		require.Contains(t, fmt.Sprint(out["errors"]), "cannot suspend the platform company")
	})

	t.Run("every other mutation is still refused in foreign view", func(t *testing.T) {
		requireDenied(do(adminToken,
			map[string]string{"X-Company-ID": companyGID(coB.ID), "X-Project-ID": fmt.Sprintf("gid://axonhub/Project/%d", projB.ID)},
			fmt.Sprintf(`mutation { updateProjectMemberBudget(userID: "gid://axonhub/User/%d", monthlyBudget: 42) }`, memberB.ID)))
		require.Nil(t, db.UserProject.GetX(seed, upB.ID).MonthlyBudget)

		requireDenied(do(adminToken, foreign, `mutation { createCompany(name: "E") { id } updateMe(input: {firstName: "x"}) { id } }`))
		require.False(t, db.Company.Query().Where(company.NameEQ("E")).ExistX(seed))
	})

	t.Run("company admin of another company is refused", func(t *testing.T) {
		requireDenied(do(ownerToken, nil, `query { companies { userCount } }`))
		requireDenied(do(ownerToken, nil, `mutation { createCompany(name: "F") { id } }`))
		requireDenied(do(ownerToken, nil, fmt.Sprintf(`mutation { setCompanyStatus(id: %q, status: suspended) }`, companyGID(coC.ID))))
		requireDenied(do(ownerToken, nil, fmt.Sprintf(`mutation { createCompanyAdminInvitation(companyID: %q) { token } }`, companyGID(coB.ID))))
		require.False(t, db.Company.Query().Where(company.NameEQ("F")).ExistX(seed))
		require.Equal(t, company.StatusActive, db.Company.GetX(seed, coC.ID).Status)
	})

	t.Run("me exposes company fields", func(t *testing.T) {
		data := requireOK(do(adminToken, nil, `query { me { companyID companyName isPlatformAdmin companyIsPlatform } }`))
		me := data["me"].(map[string]any)
		require.Equal(t, companyGID(coA.ID), me["companyID"])
		require.Equal(t, "A", me["companyName"])
		require.Equal(t, true, me["isPlatformAdmin"])
		require.Equal(t, true, me["companyIsPlatform"])

		data = requireOK(do(ownerToken, nil, `query { me { companyID companyName isPlatformAdmin companyIsPlatform } }`))
		me = data["me"].(map[string]any)
		require.Equal(t, companyGID(coB.ID), me["companyID"])
		require.Equal(t, "B", me["companyName"])
		require.Equal(t, false, me["isPlatformAdmin"])
		require.Equal(t, false, me["companyIsPlatform"])
	})
}
