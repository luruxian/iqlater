// 职责: 鉴权路径上的公司停用检查（密码登录、OIDC 登录、JWT、API Key）。
// 关联文件:
//   internal/server/biz/auth.go
//   internal/server/biz/company.go
//   internal/server/middleware/company.go
// 遵循的 Rules:
//   .agents/rules/biz-services.md
// 注意事项:
//   ErrCompanySuspended 不能包 ErrInvalidJWT / ErrInvalidAPIKey，否则中间件会返回 401 而不是 403。
//   company_id 为 0 的旧行（启动引导回填前）不做检查，不能当作"公司 0"处理。

package biz

import (
	"context"
	"errors"
	"fmt"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/company"
)

// ErrCompanySuspended is returned when the caller's company has been suspended.
var ErrCompanySuspended = errors.New("company is suspended")

// ErrorCodeCompanySuspended is the stable error code of the 403 returned for ErrCompanySuspended;
// the admin UI signs the user out when it sees it.
const ErrorCodeCompanySuspended = "company_suspended"

// CheckUserCompanyActive returns ErrCompanySuspended when the user's company is suspended.
// It uses u.Edges.Company when loaded and reads the company otherwise.
func (s *AuthService) CheckUserCompanyActive(ctx context.Context, u *ent.User) error {
	return s.ensureCompanyActive(ctx, u.CompanyID, u.Edges.Company)
}

// ensureCompanyActive checks the company companyID; loaded is used when it is that company.
func (s *AuthService) ensureCompanyActive(ctx context.Context, companyID int, loaded *ent.Company) error {
	if companyID == 0 {
		return nil
	}

	co := loaded
	if co == nil || co.ID != companyID {
		var err error

		co, err = s.getCompany(ctx, companyID)
		if err != nil {
			return fmt.Errorf("failed to get company: %w", err)
		}
	}

	if co.Status == company.StatusSuspended {
		return ErrCompanySuspended
	}

	return nil
}

func (s *AuthService) getCompany(ctx context.Context, id int) (*ent.Company, error) {
	if s.CompanyService != nil {
		return s.CompanyService.GetCompany(ctx, id)
	}

	client := ent.FromContext(ctx)
	if client == nil && s.AbstractService != nil {
		client = s.db
	}

	return getCompanyAsHost(ctx, client, id)
}
