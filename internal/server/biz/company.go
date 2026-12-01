// 职责: 公司实体的业务服务：按 ID 读取公司（鉴权和当前公司中间件用），以及平台管理员的公司管理（列表、新建、停用/恢复、公司管理员邀请）。
// 关联文件:
//   internal/server/middleware/company.go
//   internal/server/biz/auth_company.go
//   internal/server/biz/invitation.go
//   internal/scopes/platform.go
//   internal/authz/host.go
// 遵循的 Rules:
//   .agents/rules/biz-services.md
//   .agents/rules/cache-compat.md
// 注意事项:
//   Company 的隐私策略只允许平台管理员或当前公司读取，鉴权阶段两者都还不存在，所以读公司一律走 RunAsHost。
//   这里不缓存公司：停用必须在下一次请求立即生效。用户缓存里的 Edges.Company 和 API Key 缓存由 SetCompanyStatus 在提交后失效。
//   管理方法用 RequireCompanyManagementAdmin，在别家公司只读视图里也放行；对应 mutation 在 GraphQL 只读拦截器里有白名单。
//   写入在 RunAsHost 中执行，companyID 来自 GraphQL 参数，所以 host 闭包里只按 ID 读写公司本身，不触碰其他公司的业务数据。

package biz

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.uber.org/fx"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/company"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/log"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
	"github.com/looplj/axonhub/internal/scopes"
)

type CompanyServiceParams struct {
	fx.In

	Ent *ent.Client

	// UserService and APIKeyService are optional; without them status changes cannot invalidate caches.
	UserService   *UserService   `optional:"true"`
	APIKeyService *APIKeyService `optional:"true"`
}

type CompanyService struct {
	*AbstractService

	userService   *UserService
	apiKeyService *APIKeyService
}

func NewCompanyService(params CompanyServiceParams) *CompanyService {
	return &CompanyService{
		AbstractService: &AbstractService{db: params.Ent},
		userService:     params.UserService,
		apiKeyService:   params.APIKeyService,
	}
}

// CompanySummary is a company with its user count, for the company management page.
type CompanySummary struct {
	Company   *ent.Company
	UserCount int
}

// GetCompany loads a company by ID as a host read, independent of the caller's company scope.
func (s *CompanyService) GetCompany(ctx context.Context, id int) (*ent.Company, error) {
	return getCompanyAsHost(ctx, s.entFromContext(ctx), id)
}

// ListCompanies returns every company with its user count. Platform admins only.
func (s *CompanyService) ListCompanies(ctx context.Context) ([]CompanySummary, error) {
	if err := scopes.RequireCompanyManagementAdmin(ctx); err != nil {
		return nil, err
	}

	client := s.entFromContext(ctx)

	return authz.RunAsHost(ctx, client, "list-companies", func(hostCtx context.Context) ([]CompanySummary, error) {
		companies, err := client.Company.Query().Order(ent.Asc(company.FieldID)).All(hostCtx)
		if err != nil {
			return nil, fmt.Errorf("failed to list companies: %w", err)
		}

		var counts []struct {
			CompanyID int `json:"company_id"`
			Count     int `json:"count"`
		}

		if err := client.User.Query().
			Where(user.CompanyIDNotNil()).
			GroupBy(user.FieldCompanyID).
			Aggregate(ent.Count()).
			Scan(hostCtx, &counts); err != nil {
			return nil, fmt.Errorf("failed to count company users: %w", err)
		}

		byCompany := make(map[int]int, len(counts))
		for _, c := range counts {
			byCompany[c.CompanyID] = c.Count
		}

		result := make([]CompanySummary, 0, len(companies))
		for _, co := range companies {
			result = append(result, CompanySummary{Company: co, UserCount: byCompany[co.ID]})
		}

		return result, nil
	})
}

// CreateCompany creates an active, non-platform company. Platform admins only.
func (s *CompanyService) CreateCompany(ctx context.Context, name string) (*ent.Company, error) {
	if err := scopes.RequireCompanyManagementAdmin(ctx); err != nil {
		return nil, err
	}

	name = strings.TrimSpace(name)
	if name == "" {
		return nil, xerrors.ValidationError("company name is required")
	}

	client := s.entFromContext(ctx)

	created, err := authz.RunAsHost(ctx, client, "create-company", func(hostCtx context.Context) (*ent.Company, error) {
		return client.Company.Create().
			SetName(name).
			SetIsPlatform(false).
			SetStatus(company.StatusActive).
			Save(hostCtx)
	})
	if err != nil {
		if ent.IsConstraintError(err) {
			return nil, xerrors.ValidationError("a company with this name already exists")
		}

		return nil, fmt.Errorf("failed to create company: %w", err)
	}

	log.Info(ctx, "company created", log.Int("company_id", created.ID))

	return created, nil
}

// SetCompanyStatus suspends or restores a company. The platform company cannot be suspended.
// Cached users and API keys are invalidated so the change applies to the next request.
func (s *CompanyService) SetCompanyStatus(ctx context.Context, id int, status company.Status) error {
	if err := scopes.RequireCompanyManagementAdmin(ctx); err != nil {
		return err
	}

	if err := company.StatusValidator(status); err != nil {
		return xerrors.ValidationError("invalid company status")
	}

	client := s.entFromContext(ctx)

	keys, err := authz.RunAsHost(ctx, client, "set-company-status", func(hostCtx context.Context) ([]string, error) {
		co, err := client.Company.Get(hostCtx, id)
		if err != nil {
			return nil, err
		}

		if co.IsPlatform && status == company.StatusSuspended {
			return nil, xerrors.ValidationError("cannot suspend the platform company")
		}

		update := client.Company.UpdateOneID(id).SetStatus(status)
		if status == company.StatusSuspended {
			update.SetSuspendedAt(time.Now())
		} else {
			update.ClearSuspendedAt()
		}

		if err := update.Exec(hostCtx); err != nil {
			return nil, fmt.Errorf("failed to update company status: %w", err)
		}

		return client.APIKey.Query().
			Where(apikey.HasProjectWith(project.CompanyIDEQ(id))).
			Select(apikey.FieldKey).
			Strings(hostCtx)
	})
	if err != nil {
		return err
	}

	// Keep transaction hooks on the original context; RunAsHost does not carry them.
	runAfterCommit(ctx, func(ctx context.Context) {
		s.invalidateCompanyCaches(ctx, keys)
	})

	log.Info(ctx, "company status changed", log.Int("company_id", id), log.String("status", status.String()))

	return nil
}

func (s *CompanyService) invalidateCompanyCaches(ctx context.Context, apiKeys []string) {
	if s.userService != nil {
		s.userService.clearUserCache(ctx)
	}

	if s.apiKeyService != nil && len(apiKeys) > 0 {
		for _, key := range apiKeys {
			s.apiKeyService.APIKeyCache.Invalidate(buildAPIKeyCacheKey(key))
		}

		s.apiKeyService.invalidateAPIKeyCaches(ctx, apiKeys...)
	}
}

// CreateCompanyAdminInvitation creates a single-use invitation that makes the registrant
// the company admin (is_owner) of companyID. Platform admins only.
func (s *CompanyService) CreateCompanyAdminInvitation(ctx context.Context, companyID int, expiresInHours *int) (*CreatedInvitation, error) {
	if err := scopes.RequireCompanyManagementAdmin(ctx); err != nil {
		return nil, err
	}

	expiresAt, err := invitationExpiry(expiresInHours)
	if err != nil {
		return nil, err
	}

	token, err := generateInvitationToken()
	if err != nil {
		return nil, err
	}

	client := s.entFromContext(ctx)

	return authz.RunAsHost(ctx, client, "create-company-admin-invitation", func(hostCtx context.Context) (*CreatedInvitation, error) {
		co, err := client.Company.Get(hostCtx, companyID)
		if err != nil {
			if ent.IsNotFound(err) {
				return nil, xerrors.ValidationError("company not found")
			}

			return nil, fmt.Errorf("failed to get company: %w", err)
		}

		// Platform company admins come only from Initialize and the legacy bootstrap.
		if co.IsPlatform {
			return nil, xerrors.ValidationError("cannot invite admins into the platform company")
		}

		created, err := client.Invitation.Create().
			SetTokenHash(hashInvitationToken(token)).
			SetCompanyID(co.ID).
			SetGrantsCompanyOwner(true).
			SetNillableExpiresAt(expiresAt).
			SetMaxUses(1).
			Save(hostCtx)
		if err != nil {
			return nil, fmt.Errorf("failed to create invitation: %w", err)
		}

		info := invitationInfo(created, "")
		info.CompanyName = co.Name

		return &CreatedInvitation{Token: token, Info: info}, nil
	})
}

func getCompanyAsHost(ctx context.Context, client *ent.Client, id int) (*ent.Company, error) {
	if client == nil {
		return nil, errors.New("ent client not found in context")
	}

	return authz.RunAsHost(ctx, client, "load-company", func(hostCtx context.Context) (*ent.Company, error) {
		return client.Company.Get(hostCtx, id)
	})
}

// getPlatformCompanyAsHost loads the platform company as a host read.
func getPlatformCompanyAsHost(ctx context.Context, client *ent.Client) (*ent.Company, error) {
	if client == nil {
		return nil, errors.New("ent client not found in context")
	}

	return authz.RunAsHost(ctx, client, "load-platform-company", func(hostCtx context.Context) (*ent.Company, error) {
		return client.Company.Query().Where(company.IsPlatform(true)).Only(hostCtx)
	})
}

// FillUserInfoCompany fills the company fields of info from u and its loaded company edge.
func FillUserInfoCompany(info *objects.UserInfo, u *ent.User) {
	info.CompanyID = objects.GUID{Type: ent.TypeCompany, ID: u.CompanyID}
	info.IsPlatformAdmin = u.IsPlatformAdmin

	if co := u.Edges.Company; co != nil && co.ID == u.CompanyID {
		info.CompanyName = co.Name
		info.CompanyIsPlatform = co.IsPlatform
	}
}
