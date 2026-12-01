// 职责: 全局 Ent 写入钩子，平台管理员只读进入别家公司时拒绝任何写入，作为入口拦截之后的第二道防线。
// 关联文件:
//   internal/server/db/ent.go
//   internal/contexts/company.go
//   internal/ent/schema/schematype/company_scope.go
// 注意事项:
//   RunAsHost 剥离了上下文，经它执行的写入不会被这里拦到，入口拦截（middleware、gql）才是主防线。
//   authz.RunAsHostInCompany 保留当前公司（含只读标记），经它执行的写入仍会被这里拒绝。

package db

import (
	"context"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/schema/schematype"
)

// ForeignCompanyReadOnlyHook rejects every mutation made in a foreign company view.
func ForeignCompanyReadOnlyHook() ent.Hook {
	return func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			if contexts.IsForeignCompanyView(ctx) {
				return nil, schematype.ErrCrossCompanyWrite
			}

			return next.Mutate(ctx, m)
		})
	}
}
