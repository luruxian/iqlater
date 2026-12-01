// 职责: 为每个已认证请求确定当前公司（用户 JWT 按本人公司或平台管理员的 X-Company-ID，API Key 按所属部门的公司），并校验 X-Project-ID 属于当前公司、把公司停用映射为 403。
// 关联文件:
//   internal/contexts/company.go
//   internal/server/middleware/auth.go
//   internal/server/middleware/project.go
//   internal/server/biz/company.go
// 遵循的 Rules:
//   .agents/rules/logging.md
// 注意事项:
//   必须挂在鉴权之后、WithProjectID 之前：WithProjectID 用当前公司校验 X-Project-ID。
//   普通用户带别家公司的 X-Company-ID 一律 403 permission denied，不暴露目标公司是否存在。
//   平台管理员进入非本人公司时 Foreign = true，只读由 WithForeignCompanyReadOnly、gql 拦截器和数据库钩子共同保证。
//   部门 company_id 为 0（启动引导回填前的旧行）时不设置当前公司，不能当作公司 0。

package middleware

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/log"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/server/biz"
)

const companyIDHeader = "X-Company-ID"

var errPermissionDenied = errors.New("permission denied")

// CompanyLookup loads a company by ID regardless of the caller's company scope.
type CompanyLookup interface {
	GetCompany(ctx context.Context, id int) (*ent.Company, error)
}

// WithCompany resolves the current company of an authenticated request.
func WithCompany(companies CompanyLookup) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()

		requested, hasHeader, err := parseCompanyHeader(c)
		if err != nil {
			AbortWithError(c, http.StatusBadRequest, errors.New("Invalid company ID"))
			return
		}

		u, ok := contexts.GetUser(ctx)
		if !ok || u == nil {
			// API key principals already carry their project's company.
			if current, ok := contexts.GetCompanyID(ctx); ok && hasHeader && requested != current {
				AbortWithError(c, http.StatusForbidden, errPermissionDenied)
				return
			}

			c.Next()

			return
		}

		if u.CompanyID == 0 {
			AbortWithError(c, http.StatusForbidden, errPermissionDenied)
			return
		}

		scope := contexts.CompanyScope{CompanyID: u.CompanyID}

		if hasHeader && requested != u.CompanyID {
			if !u.IsPlatformAdmin {
				AbortWithError(c, http.StatusForbidden, errPermissionDenied)
				return
			}

			if _, err := companies.GetCompany(ctx, requested); err != nil {
				if ent.IsNotFound(err) {
					AbortWithError(c, http.StatusNotFound, errors.New("Company not found"))
				} else {
					log.Error(ctx, "failed to get company", log.Int("company_id", requested), log.Cause(err))
					AbortWithError(c, http.StatusInternalServerError, errors.New("Failed to resolve company"))
				}

				return
			}

			scope = contexts.CompanyScope{CompanyID: requested, Foreign: true}

			log.Info(ctx, "platform admin entered company",
				log.Int("user_id", u.ID),
				log.Int("company_id", requested),
				log.String("path", c.Request.URL.Path),
			)
		}

		c.Request = c.Request.WithContext(contexts.WithCompany(ctx, scope))
		c.Next()
	}
}

func parseCompanyHeader(c *gin.Context) (int, bool, error) {
	raw := c.GetHeader(companyIDHeader)
	if raw == "" {
		return 0, false, nil
	}

	guid, err := objects.ParseGUID(raw)
	if err != nil {
		return 0, true, err
	}

	if guid.Type != ent.TypeCompany {
		return 0, true, errors.New("not a company id")
	}

	return guid.ID, true, nil
}

// withCompanyForAPIKey sets the current company to the company of the key's project.
// key.Edges.Project must be loaded.
func withCompanyForAPIKey(ctx context.Context, key *ent.APIKey) context.Context {
	if key == nil || key.Edges.Project == nil || key.Edges.Project.CompanyID == 0 {
		return ctx
	}

	return contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: key.Edges.Project.CompanyID})
}

// abortIfCompanySuspended aborts with 403 when err says the caller's company is suspended,
// and reports whether it did.
func abortIfCompanySuspended(c *gin.Context, err error) bool {
	if !errors.Is(err, biz.ErrCompanySuspended) {
		return false
	}

	AbortWithErrorCode(c, http.StatusForbidden, errors.New("Company is suspended"), biz.ErrorCodeCompanySuspended)

	return true
}

// projectInCurrentCompany aborts with 403 unless projectID belongs to the current company.
// Requests without a current company are not checked. A missing project is reported as 403 too,
// so the response does not reveal whether another company's project exists.
func projectInCurrentCompany(c *gin.Context, projectID int) bool {
	ctx := c.Request.Context()

	companyID, ok := contexts.GetCompanyID(ctx)
	if !ok {
		return true
	}

	client := ent.FromContext(ctx)
	if client == nil {
		log.Error(ctx, "failed to check project company", log.Int("project_id", projectID), log.Cause(errors.New("ent client not found in context")))
		AbortWithError(c, http.StatusInternalServerError, errors.New("Failed to resolve project"))

		return false
	}

	proj, err := authz.RunAsHost(ctx, client, "project-company-check", func(hostCtx context.Context) (*ent.Project, error) {
		return client.Project.Get(hostCtx, projectID)
	})
	if err != nil && !ent.IsNotFound(err) {
		log.Error(ctx, "failed to check project company", log.Int("project_id", projectID), log.Cause(err))
		AbortWithError(c, http.StatusInternalServerError, errors.New("Failed to resolve project"))

		return false
	}

	if proj == nil || proj.CompanyID != companyID {
		AbortWithError(c, http.StatusForbidden, errPermissionDenied)
		return false
	}

	return true
}
