// 职责: 公司实体的业务服务；当前只提供按 ID 读取公司，供鉴权和当前公司中间件使用。
// 关联文件:
//   internal/server/middleware/company.go
//   internal/server/biz/auth_company.go
//   internal/ent/schema/company.go
//   internal/authz/host.go
// 遵循的 Rules:
//   .agents/rules/biz-services.md
// 注意事项:
//   Company 的隐私策略只允许平台管理员或当前公司读取，鉴权阶段两者都还不存在，所以读公司一律走 RunAsHost。
//   这里不缓存公司：停用必须在下一次请求立即生效，用户缓存里的 Edges.Company 由修改状态处负责失效。

package biz

import (
	"context"
	"errors"

	"go.uber.org/fx"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
)

type CompanyServiceParams struct {
	fx.In

	Ent *ent.Client
}

type CompanyService struct {
	*AbstractService
}

func NewCompanyService(params CompanyServiceParams) *CompanyService {
	return &CompanyService{
		AbstractService: &AbstractService{db: params.Ent},
	}
}

// GetCompany loads a company by ID as a host read, independent of the caller's company scope.
func (s *CompanyService) GetCompany(ctx context.Context, id int) (*ent.Company, error) {
	return getCompanyAsHost(ctx, s.entFromContext(ctx), id)
}

func getCompanyAsHost(ctx context.Context, client *ent.Client, id int) (*ent.Company, error) {
	if client == nil {
		return nil, errors.New("ent client not found in context")
	}

	return authz.RunAsHost(ctx, client, "load-company", func(hostCtx context.Context) (*ent.Company, error) {
		return client.Company.Get(hostCtx, id)
	})
}
