// 职责: 定义平台级 scope、平台公司用户 / API Key 判定、平台级实体的拒绝规则和 RequirePlatformAdmin。
// 关联文件:
//   internal/scopes/rule.go
//   internal/scopes/rule_owner.go
//   internal/scopes/delegated_user.go
//   internal/contexts/company.go
//   internal/ent/schema/company.go
// 注意事项:
//   平台公司判定只看已加载的 Edges.Company；未加载公司时按非平台处理（fail closed）。
//   systems / data_storages / plugins 不按公司过滤，PlatformCompanyRule 必须排在 OwnerRule 之前，
//   否则其他公司的 is_owner 会被 OwnerRule 直接放行。
//   插件委托视图保留 Edges.Company 但清除 IsPlatformAdmin，RequirePlatformAdmin 还会显式拒绝插件委托。
//   RequireCompanyManagementAdmin 只给公司管理操作用：它在别家公司只读视图里也放行（spec 第 11 节例外），
//   其他平台操作必须继续用 RequirePlatformAdmin。

package scopes

import (
	"context"
	"slices"

	"github.com/looplj/axonhub/internal/authz/identity"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/privacy"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
)

// PlatformScopes take effect only for users of the platform company.
var PlatformScopes = []ScopeSlug{
	ScopeReadSettings,
	ScopeWriteSettings,
	ScopeReadDataStorages,
	ScopeWriteDataStorages,
	ScopeReadPlugins,
	ScopeWritePlugins,
}

// IsPlatformScope reports whether s is a platform-level scope.
func IsPlatformScope(s ScopeSlug) bool {
	return slices.Contains(PlatformScopes, s)
}

// IsPlatformCompanyUser reports whether u belongs to the platform company.
func IsPlatformCompanyUser(u *ent.User) bool {
	return u != nil && u.Edges.Company != nil && u.Edges.Company.IsPlatform
}

// IsPlatformCompanyAPIKey reports whether the key's creator, as attached by
// authentication, belongs to the platform company. Keys without a verified
// creator are treated as outside the platform company.
func IsPlatformCompanyAPIKey(key *ent.APIKey) bool {
	if key == nil {
		return false
	}

	creator := key.Edges.User

	return creator != nil && creator.ID == key.UserID && IsPlatformCompanyUser(creator)
}

// PlatformCompanyRule denies user principals, including plugin-delegated ones,
// that are not in the platform company. It skips when the context has no user,
// leaving API key and other principals to the remaining rules.
func PlatformCompanyRule() privacy.QueryMutationRule {
	return privacy.ContextQueryMutationRule(func(ctx context.Context) error {
		user, ok := contexts.GetUser(ctx)
		if !ok || user == nil {
			return privacy.Skip
		}

		if IsPlatformCompanyUser(user) {
			return privacy.Skip
		}

		return privacy.Denyf("permission denied: platform-level resource")
	})
}

// RequirePlatformAdmin allows only a direct (non-plugin) platform admin who is not
// viewing another company.
func RequirePlatformAdmin(ctx context.Context) error {
	if IsDirectPlatformAdmin(ctx) {
		return nil
	}

	return xerrors.ForbiddenError("permission denied")
}

// IsDirectPlatformAdmin reports whether RequirePlatformAdmin would pass.
func IsDirectPlatformAdmin(ctx context.Context) bool {
	if identity.IsPlugin(ctx) || contexts.IsForeignCompanyView(ctx) {
		return false
	}

	user, ok := contexts.GetUser(ctx)

	return ok && user != nil && user.IsPlatformAdmin
}

// RequireCompanyManagementAdmin allows a direct (non-plugin) platform admin, including
// while viewing another company read-only. Only company management (list, create,
// suspend/restore companies, invite a company's first admin) may use it.
func RequireCompanyManagementAdmin(ctx context.Context) error {
	if identity.IsPlugin(ctx) {
		return xerrors.ForbiddenError("permission denied")
	}

	user, ok := contexts.GetUser(ctx)
	if !ok || user == nil || !user.IsPlatformAdmin {
		return xerrors.ForbiddenError("permission denied")
	}

	return nil
}

// RequireCompanyAdmin allows only a direct (non-plugin) administrator of the current company and returns that
// company. A platform admin viewing another company is read-only there and is refused.
func RequireCompanyAdmin(ctx context.Context) (int, error) {
	companyID, ok := contexts.GetCompanyID(ctx)
	if !ok || companyID <= 0 || contexts.IsForeignCompanyView(ctx) || !IsDirectOwner(ctx) {
		return 0, xerrors.ForbiddenError("permission denied")
	}

	if user, _ := contexts.GetUser(ctx); user.CompanyID != companyID {
		return 0, xerrors.ForbiddenError("permission denied")
	}

	return companyID, nil
}
