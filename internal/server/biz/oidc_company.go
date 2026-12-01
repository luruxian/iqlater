// 职责: 确定 OIDC provider 绑定的公司（未配置时为平台公司），并在非平台公司里剔除 role_mappings 给出的平台级 scope。
// 关联文件:
//   internal/server/biz/oidc.go
//   internal/server/biz/company.go
//   internal/scopes/platform.go
// 遵循的 Rules:
//   .agents/rules/biz-services.md
//   .agents/rules/logging.md
// 注意事项:
//   OIDC 回调是未认证流程，没有当前公司，公司只能经 RunAsHost 读取；provider 指向不存在的公司时拒绝登录，不回退平台公司。
//   role_mappings 最多授予 is_owner（公司管理员），永远不设置 is_platform_admin。

package biz

import (
	"context"
	"fmt"

	"github.com/samber/lo"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/log"
	"github.com/looplj/axonhub/internal/scopes"
)

// providerCompany returns the company configured on the provider, or the platform company when unset.
func (s *OIDCService) providerCompany(ctx context.Context, cfg OIDCProvider) (*ent.Company, error) {
	client := s.entFromContext(ctx)

	if cfg.Company == 0 {
		co, err := getPlatformCompanyAsHost(ctx, client)
		if err != nil {
			return nil, fmt.Errorf("failed to load platform company for OIDC provider: %w", err)
		}

		return co, nil
	}

	co, err := getCompanyAsHost(ctx, client, cfg.Company)
	if err != nil {
		return nil, fmt.Errorf("failed to load company %d for OIDC provider: %w", cfg.Company, err)
	}

	return co, nil
}

// filterOIDCPlatformScopes drops platform-level scopes unless co is the platform company.
func filterOIDCPlatformScopes(ctx context.Context, co *ent.Company, granted []string) []string {
	if co != nil && co.IsPlatform {
		return granted
	}

	kept, dropped := lo.FilterReject(granted, func(s string, _ int) bool {
		return !scopes.IsPlatformScope(scopes.ScopeSlug(s))
	})
	if len(dropped) > 0 {
		companyID := 0
		if co != nil {
			companyID = co.ID
		}

		log.Warn(ctx, "OIDC role mapping dropped platform scopes outside the platform company",
			log.Int("company_id", companyID), log.Any("scopes", dropped))
	}

	return kept
}
