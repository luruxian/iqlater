// 职责: 验证请求的当前公司解析、X-Project-ID 的公司校验、API Key 的公司归属和免认证失效。
// 关联文件:
//   internal/server/middleware/company.go
//   internal/server/middleware/project.go
//   internal/server/middleware/auth.go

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
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/company"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/pkg/xcache"
	"github.com/looplj/axonhub/internal/server/biz"
)

type fakeCompanyLookup map[int]*ent.Company

func (f fakeCompanyLookup) GetCompany(_ context.Context, id int) (*ent.Company, error) {
	if co, ok := f[id]; ok {
		return co, nil
	}

	return nil, &ent.NotFoundError{}
}

func TestWithCompanyResolution(t *testing.T) {
	gin.SetMode(gin.TestMode)

	lookup := fakeCompanyLookup{
		1: {ID: 1, Name: "A", Status: company.StatusActive},
		2: {ID: 2, Name: "B", Status: company.StatusActive},
	}
	member := &ent.User{ID: 10, CompanyID: 1}
	admin := &ent.User{ID: 11, CompanyID: 1, IsPlatformAdmin: true}

	tests := []struct {
		name        string
		user        *ent.User
		header      string
		wantStatus  int
		wantCompany int
		wantForeign bool
	}{
		{"member without header uses own company", member, "", http.StatusOK, 1, false},
		{"member with own company header", member, "gid://axonhub/Company/1", http.StatusOK, 1, false},
		{"member with other company header", member, "gid://axonhub/Company/2", http.StatusForbidden, 0, false},
		{"admin enters other company", admin, "gid://axonhub/Company/2", http.StatusOK, 2, true},
		{"admin with unknown company", admin, "gid://axonhub/Company/99", http.StatusNotFound, 0, false},
		{"admin with own company header", admin, "gid://axonhub/Company/1", http.StatusOK, 1, false},
		{"admin without header", admin, "", http.StatusOK, 1, false},
		{"malformed header", admin, "gid://axonhub/Project/2", http.StatusBadRequest, 0, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			engine := gin.New()
			engine.Use(func(c *gin.Context) {
				c.Request = c.Request.WithContext(contexts.WithUser(c.Request.Context(), tc.user))
				c.Next()
			})
			engine.Use(WithCompany(lookup))
			engine.GET("/admin/x", func(c *gin.Context) {
				cid, ok := contexts.GetCompanyID(c.Request.Context())
				require.True(t, ok)
				c.String(http.StatusOK, "%d:%v", cid, contexts.IsForeignCompanyView(c.Request.Context()))
			})

			req := httptest.NewRequest(http.MethodGet, "/admin/x", nil)
			if tc.header != "" {
				req.Header.Set("X-Company-ID", tc.header)
			}

			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)

			require.Equal(t, tc.wantStatus, rec.Code, rec.Body.String())

			if tc.wantStatus == http.StatusOK {
				require.Equal(t, fmt.Sprintf("%d:%v", tc.wantCompany, tc.wantForeign), rec.Body.String())
			}
		})
	}
}

func TestWithCompanyAPIKeyPrincipalKeepsKeyCompany(t *testing.T) {
	gin.SetMode(gin.TestMode)

	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		ctx := contexts.WithAPIKey(c.Request.Context(), &ent.APIKey{ID: 1, ProjectID: 3})
		ctx = contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: 1})
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	engine.Use(WithCompany(fakeCompanyLookup{}))
	engine.GET("/admin/x", func(c *gin.Context) {
		cid, _ := contexts.GetCompanyID(c.Request.Context())
		c.String(http.StatusOK, "%d", cid)
	})

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/x", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "1", rec.Body.String())

	req := httptest.NewRequest(http.MethodGet, "/admin/x", nil)
	req.Header.Set("X-Company-ID", "gid://axonhub/Company/2")
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)
}

func TestWithProjectIDRejectsForeignProject(t *testing.T) {
	gin.SetMode(gin.TestMode)

	client := enttest.NewEntClient(t, "sqlite3", "file:project_company?mode=memory&_fk=1")
	t.Cleanup(func() { _ = client.Close() })

	seed := authz.WithTestBypass(ent.NewContext(context.Background(), client))
	coA := client.Company.Create().SetName("A").SaveX(seed)
	coB := client.Company.Create().SetName("B").SaveX(seed)
	projA := client.Project.Create().SetName("pa").SetCompanyID(coA.ID).SaveX(seed)
	projB := client.Project.Create().SetName("pb").SetCompanyID(coB.ID).SaveX(seed)

	engine := gin.New()
	engine.Use(WithEntClient(client))
	engine.Use(func(c *gin.Context) {
		ctx := contexts.WithCompany(c.Request.Context(), contexts.CompanyScope{CompanyID: coA.ID})
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	engine.Use(WithProjectID())
	engine.GET("/admin/x", func(c *gin.Context) {
		pid, _ := contexts.GetProjectID(c.Request.Context())
		c.String(http.StatusOK, "%d", pid)
	})

	tests := []struct {
		name       string
		header     string
		wantStatus int
	}{
		{"own company project", fmt.Sprintf("gid://axonhub/Project/%d", projA.ID), http.StatusOK},
		{"other company project", fmt.Sprintf("gid://axonhub/Project/%d", projB.ID), http.StatusForbidden},
		{"unknown project", "gid://axonhub/Project/9999", http.StatusForbidden},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/admin/x", nil)
			req.Header.Set("X-Project-ID", tc.header)

			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			require.Equal(t, tc.wantStatus, rec.Code, rec.Body.String())
		})
	}
}

type companyAuthFixture struct {
	client *ent.Client
	auth   *biz.AuthService
	key    string
	coA    *ent.Company
}

func setupCompanyAuthFixture(t *testing.T, allowNoAuth bool) companyAuthFixture {
	t.Helper()

	client := enttest.NewEntClient(t, "sqlite3", "file:"+t.Name()+"?mode=memory&_fk=1")
	t.Cleanup(func() { _ = client.Close() })

	seed := authz.WithTestBypass(ent.NewContext(context.Background(), client))
	coA := client.Company.Create().SetName("A").SaveX(seed)
	owner := client.User.Create().SetEmail("owner@a.example").SetPassword("x").
		SetStatus(user.StatusActivated).SetCompanyID(coA.ID).SaveX(seed)
	proj := client.Project.Create().SetName("pa").SetStatus(project.StatusActive).SetCompanyID(coA.ID).SaveX(seed)
	client.UserProject.Create().SetUserID(owner.ID).SetProjectID(proj.ID).SaveX(seed)

	value, err := biz.GenerateAPIKey("ah")
	require.NoError(t, err)
	client.APIKey.Create().SetName("k").SetKey(value).SetUserID(owner.ID).SetProjectID(proj.ID).
		SetType(apikey.TypeUser).SetStatus(apikey.StatusEnabled).SaveX(seed)

	cacheCfg := xcache.Config{Mode: xcache.ModeMemory}
	projectSvc := &biz.ProjectService{ProjectCache: xcache.NewFromConfig[xcache.Entry[ent.Project]](cacheCfg)}
	apiKeySvc := biz.NewAPIKeyService(biz.APIKeyServiceParams{
		CacheConfig: cacheCfg, Ent: client, ProjectService: projectSvc, KeyPrefix: "ah",
	})
	t.Cleanup(apiKeySvc.Stop)
	userSvc := biz.NewUserService(biz.UserServiceParams{CacheConfig: cacheCfg, Ent: client, APIKeyService: apiKeySvc})
	systemSvc := biz.NewSystemService(biz.SystemServiceParams{CacheConfig: cacheCfg, Ent: client})
	authSvc := biz.NewAuthService(biz.AuthServiceParams{
		SystemService: systemSvc, APIKeyService: apiKeySvc, UserService: userSvc, Ent: client, AllowNoAuth: allowNoAuth,
	})

	return companyAuthFixture{client: client, auth: authSvc, key: value, coA: coA}
}

func TestAPIKeyRequestCarriesProjectCompany(t *testing.T) {
	gin.SetMode(gin.TestMode)

	f := setupCompanyAuthFixture(t, false)

	engine := gin.New()
	engine.Use(WithEntClient(f.client))
	engine.Use(WithAPIKeyAuth(f.auth))
	engine.POST("/v1/chat/completions", func(c *gin.Context) {
		cid, ok := contexts.GetCompanyID(c.Request.Context())
		require.True(t, ok)
		require.False(t, contexts.IsForeignCompanyView(c.Request.Context()))
		c.String(http.StatusOK, "%d", cid)
	})

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer "+f.key)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, fmt.Sprintf("%d", f.coA.ID), rec.Body.String())
}

func TestNoAuthAlwaysRejected(t *testing.T) {
	gin.SetMode(gin.TestMode)

	f := setupCompanyAuthFixture(t, true)
	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), f.client))

	before := f.client.APIKey.Query().CountX(ctx)

	_, err := f.auth.AuthenticateNoAuth(ctx)
	require.ErrorIs(t, err, biz.ErrInvalidAPIKey)
	require.Equal(t, before, f.client.APIKey.Query().CountX(ctx))
	require.Zero(t, f.client.APIKey.Query().Where(apikey.TypeEQ(apikey.TypeNoauth)).CountX(ctx))

	engine := gin.New()
	engine.Use(WithEntClient(f.client))
	engine.Use(WithAPIKeyConfig(f.auth, nil))
	engine.POST("/v1/chat/completions", func(c *gin.Context) { c.Status(http.StatusOK) })

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Equal(t, before, f.client.APIKey.Query().CountX(ctx))
}

func TestForeignCompanyReadOnlyMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)

	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		if c.GetHeader("X-Foreign") != "" {
			ctx := contexts.WithCompany(c.Request.Context(), contexts.CompanyScope{CompanyID: 2, Foreign: true})
			c.Request = c.Request.WithContext(ctx)
		}
		c.Next()
	})
	engine.Use(WithForeignCompanyReadOnly())
	ok := func(c *gin.Context) { c.Status(http.StatusOK) }
	engine.GET("/admin/x", ok)
	engine.POST("/admin/x", ok)
	engine.POST("/admin/graphql", ok)

	tests := []struct {
		method, path string
		foreign      bool
		want         int
	}{
		{http.MethodGet, "/admin/x", true, http.StatusOK},
		{http.MethodPost, "/admin/x", true, http.StatusForbidden},
		{http.MethodPost, "/admin/x", false, http.StatusOK},
		// GraphQL decides per operation in the gql interceptor.
		{http.MethodPost, "/admin/graphql", true, http.StatusOK},
	}

	for _, tc := range tests {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.foreign {
			req.Header.Set("X-Foreign", "1")
		}

		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, tc.want, rec.Code, "%s %s foreign=%v", tc.method, tc.path, tc.foreign)
	}
}
