// 职责: 解析成员预算类 mutation 的目标项目与成员用户 ID。
// 关联文件:
//   internal/server/gql/project_member_budget.resolvers.go
// 注意事项:
//   gqlgen 会把 *.resolvers.go 中的非 resolver 代码注释掉，因此辅助函数必须放在该文件之外。

package gql

import (
	"context"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
)

// projectMemberTarget resolves the current project and the member's user ID for a mutation.
func projectMemberTarget(ctx context.Context, userID objects.GUID) (int, int, error) {
	projectID, ok := contexts.GetProjectID(ctx)
	if !ok {
		return 0, 0, xerrors.ValidationError("project is required")
	}

	if userID.Type != ent.TypeUser {
		return 0, 0, xerrors.ValidationError("userID must be a user ID")
	}

	return projectID, userID.ID, nil
}
