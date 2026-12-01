// 职责: 拒绝在平台公司之外（或平台管理员只读进入别家公司时）授予平台级 scope。
// 关联文件:
//   internal/server/biz/permission_validator.go
//   internal/scopes/platform.go
//   internal/contexts/company.go
// 注意事项:
//   授予者 is_owner 也受此限制：非平台公司的 owner 不能把 settings / data_storages / plugins scope 写进角色、用户或 API Key。

package biz

import (
	"context"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/privacy"
	"github.com/looplj/axonhub/internal/scopes"
)

// checkPlatformScopeGrant rejects platform scopes unless the grantor is a platform-company
// user acting in their own company.
func checkPlatformScopeGrant(ctx context.Context, grantor *ent.User, scopesToGrant []string) error {
	inPlatform := scopes.IsPlatformCompanyUser(grantor) && !contexts.IsForeignCompanyView(ctx)
	for _, s := range scopesToGrant {
		if scopes.IsPlatformScope(scopes.ScopeSlug(s)) && !inPlatform {
			return privacy.Denyf("permission denied: platform scope '%s' can only be granted in the platform company", s)
		}
	}

	return nil
}
