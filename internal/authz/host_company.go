// 职责: 提供保留当前公司的 host 操作：跳过隐私策略，但公司拦截器和写入钩子照常按当前公司过滤。
// 关联文件:
//   internal/authz/host.go
//   internal/contexts/company.go
//   internal/ent/schema/schematype/company_scope.go
// 注意事项:
//   ID 来自请求参数的 host 读写必须用它，而不是 RunAsHost：RunAsHost 剥离当前公司，
//   公司拦截器随之失效，别家公司的行会被读到或改到。
//   别家公司的行在这里表现为 NotFound，与不存在的 ID 无法区分。
//   上下文没有当前公司时（后台任务、私有化未绑定公司）行为与 RunAsHost 相同。

package authz

import (
	"context"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
)

// RunAsHostInCompany runs fn like RunAsHost but keeps the caller's current company,
// so Ent company interceptors and write hooks still restrict fn to that company.
func RunAsHostInCompany[T any](ctx context.Context, client *ent.Client, reason string, fn func(context.Context) (T, error)) (T, error) {
	scope, ok := contexts.GetCompanyScope(ctx)

	return RunAsHost(ctx, client, reason, func(hostCtx context.Context) (T, error) {
		if ok {
			hostCtx = contexts.WithCompany(hostCtx, scope)
		}

		return fn(hostCtx)
	})
}
