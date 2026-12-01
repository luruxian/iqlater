// 职责: 限制只有项目所有者、系统 owner 和系统级 write_api_keys 管理员能创建服务账号 API Key。
// 关联文件:
//   internal/server/biz/api_key.go
//   internal/server/biz/api_key_limits.go
//   frontend/src/features/apikeys/components/apikeys-create-dialog.tsx
// 遵循的 Rules:
//   .agents/rules/biz-services.md
//   .agents/rules/go-general.md
// 注意事项:
//   服务账号是唯一能调用管理 GraphQL / OpenAPI 的 key 类型，普通成员不能创建。
//   API Key 的 type 创建后不可修改，所以只需在创建时拦截。

package biz

import (
	"context"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
	"github.com/looplj/axonhub/internal/scopes"
)

func requireServiceAccountCreator(ctx context.Context, client *ent.Client, projectID int) error {
	if err := requireProjectInCurrentCompany(ctx, client, projectID); err != nil {
		return err
	}

	caller, err := loadCallerWithMemberships(ctx, client)
	if err != nil {
		return err
	}

	if ownsProject(caller, projectID) || scopes.EffectiveSystemScope(ctx, caller, scopes.ScopeWriteAPIKeys) {
		return nil
	}

	return xerrors.ForbiddenError("permission denied: only project owners can create service account API keys")
}
