// 职责: Company 实体的读取规则：平台管理员可读全部公司，其他主体只能读上下文中的当前公司。
// 关联文件:
//   internal/ent/schema/company.go
//   internal/contexts/company.go
// 注意事项:
//   没有当前公司时 CurrentCompanyReadRule 返回 Skip，由默认拒绝兜底；公司写入只经 System bypass / RunAsHost。

package scopes

import (
	"context"

	"entgo.io/ent/entql"

	"github.com/looplj/axonhub/internal/authz/identity"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/privacy"
)

// PlatformAdminQueryRule allows platform admins to read every row.
func PlatformAdminQueryRule() privacy.QueryRule {
	return privacy.ContextQueryMutationRule(func(ctx context.Context) error {
		if identity.IsPlugin(ctx) {
			return privacy.Skip
		}

		user, err := getUserFromContext(ctx)
		if err != nil {
			return privacy.Skipf("User not found in context")
		}

		if user.IsPlatformAdmin {
			return privacy.Allow
		}

		return privacy.Skip
	})
}

// CurrentCompanyReadRule restricts company queries to the current company in context.
func CurrentCompanyReadRule() privacy.QueryRule {
	return privacy.FilterFunc(func(ctx context.Context, q privacy.Filter) error {
		companyID, ok := contexts.GetCompanyID(ctx)
		if !ok {
			return privacy.Skipf("Company ID not found in context")
		}

		companyFilter, ok := q.(*ent.CompanyFilter)
		if !ok {
			return privacy.Skipf("Not a company query")
		}

		companyFilter.WhereID(entql.IntEQ(companyID))

		return privacy.Allowf("Read current company %d", companyID)
	})
}
