// 职责: 在请求上下文中保存和读取"当前公司"及是否为平台管理员只读进入的别家公司。
// 关联文件:
//   internal/ent/schema/company.go
//   internal/scopes/rule_company.go
// 注意事项:
//   使用独立的 context key，不放进 container：RunAsHost 剥离上下文后必须读不到当前公司。
//   没有当前公司（System、后台任务）时 GetCompanyID 返回 false，调用方不得把它当作公司 0。

package contexts

import "context"

type companyScopeContextKey struct{}

// CompanyScope is the company that the current request operates in.
type CompanyScope struct {
	CompanyID int
	// Foreign is true when a platform admin views a company other than their own.
	Foreign bool
}

// WithCompany stores the current company scope in the context.
func WithCompany(ctx context.Context, scope CompanyScope) context.Context {
	return context.WithValue(ctx, companyScopeContextKey{}, scope)
}

// GetCompanyID returns the current company ID, and false when the context carries none.
func GetCompanyID(ctx context.Context) (int, bool) {
	scope, ok := ctx.Value(companyScopeContextKey{}).(CompanyScope)
	if !ok {
		return 0, false
	}

	return scope.CompanyID, true
}

// GetCompanyScope returns the full current company scope, and false when the context carries none.
func GetCompanyScope(ctx context.Context) (CompanyScope, bool) {
	scope, ok := ctx.Value(companyScopeContextKey{}).(CompanyScope)
	return scope, ok
}

// IsForeignCompanyView reports whether a platform admin is viewing another company.
func IsForeignCompanyView(ctx context.Context) bool {
	scope, ok := ctx.Value(companyScopeContextKey{}).(CompanyScope)
	return ok && scope.Foreign
}
