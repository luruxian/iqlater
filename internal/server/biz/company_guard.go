// 职责: 在 host 操作之前校验请求参数里的部门、用户 ID 属于当前公司。
// 关联文件:
//   internal/authz/host_company.go
//   internal/contexts/company.go
//   internal/server/biz/api_key_limits.go
// 遵循的 Rules:
//   .agents/rules/biz-services.md
// 注意事项:
//   ownsProject 把公司管理员视为任意部门 ID 的负责人，部门 ID 来自参数时必须先过这里。
//   别家公司的 ID 与不存在的 ID 返回同一个 permission denied，不暴露对方是否存在。
//   上下文没有当前公司时不校验（后台任务、未绑定公司的旧上下文）。

package biz

import (
	"context"
	"fmt"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/schema/schematype"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
)

// requireProjectInCurrentCompany rejects a project ID that does not belong to the current company.
func requireProjectInCurrentCompany(ctx context.Context, client *ent.Client, projectID int) error {
	companyID, ok := contexts.GetCompanyID(ctx)
	if !ok {
		return nil
	}

	// Soft-deleted departments still belong to their company.
	exists, err := authz.RunAsHost(ctx, client, "project-company-guard", func(hostCtx context.Context) (bool, error) {
		return client.Project.Query().
			Where(project.ID(projectID), project.CompanyID(companyID)).
			Exist(schematype.SkipSoftDelete(hostCtx))
	})
	if err != nil {
		return fmt.Errorf("failed to check project company: %w", err)
	}

	if !exists {
		return xerrors.ForbiddenError("permission denied")
	}

	return nil
}

// requireUserInCurrentCompany rejects a user ID that does not belong to the current company.
func requireUserInCurrentCompany(ctx context.Context, client *ent.Client, userID int) error {
	companyID, ok := contexts.GetCompanyID(ctx)
	if !ok {
		return nil
	}

	exists, err := authz.RunAsHost(ctx, client, "user-company-guard", func(hostCtx context.Context) (bool, error) {
		return client.User.Query().
			Where(user.ID(userID), user.CompanyID(companyID)).
			Exist(hostCtx)
	})
	if err != nil {
		return fmt.Errorf("failed to check user company: %w", err)
	}

	if !exists {
		return xerrors.ForbiddenError("permission denied")
	}

	return nil
}
