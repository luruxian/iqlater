// 职责: 为客户公司界面需要的非敏感系统设置提供读取授权（写入仍只限平台公司）。
// 关联文件:
//   internal/server/gql/system.resolvers.go
//   internal/scopes/platform.go
//   internal/authz/scope.go
// 注意事项:
//   read_settings 是平台级 scope，客户公司用户（含 owner）没有它。这里只开放不含密钥、
//   不含别家公司数据的设置项；proxyPresets 含代理凭证，不能经这里开放。

package gql

import (
	"context"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/scopes"
)

// requireDisplaySettingsReader allows read_settings holders and any authenticated user:
// currency and timezone only drive how every page formats values.
func requireDisplaySettingsReader(ctx context.Context) error {
	if authz.HasScope(ctx, scopes.ScopeReadSettings) {
		return nil
	}

	if user, ok := contexts.GetUser(ctx); ok && user != nil {
		return nil
	}

	return authz.RequireScope(ctx, scopes.ScopeReadSettings)
}

// requireSettingsReadOr allows read_settings holders and callers holding the scope of the
// company-level page that shows the setting.
func requireSettingsReadOr(ctx context.Context, pageScope scopes.ScopeSlug) error {
	if authz.HasScope(ctx, scopes.ScopeReadSettings) || authz.HasScope(ctx, pageScope) {
		return nil
	}

	return authz.RequireScope(ctx, scopes.ScopeReadSettings)
}
