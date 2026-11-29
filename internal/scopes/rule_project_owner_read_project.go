// 职责: 允许项目负责人读取当前选中的、自己负责的项目本身。
// 关联文件:
//   internal/ent/schema/project.go
//   internal/scopes/rule_user_project_scope.go
//   frontend/src/features/proejct-users/data/users.ts
// 注意事项:
//   read_projects 只能在系统级授予，项目负责人靠项目级权限永远读不到 Project，
//   成员页经 node(Project).projectUsers 加载，会整页 permission denied。
//   只放行上下文里的那一个项目，不放开 read_projects，也不能借此列出其他项目。

package scopes

import (
	"context"

	"entgo.io/ent/entql"

	"github.com/looplj/axonhub/internal/authz/identity"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/privacy"
)

// ProjectOwnerReadProjectRule lets a project owner read the project selected in context.
func ProjectOwnerReadProjectRule() privacy.QueryRule {
	return privacy.FilterFunc(func(ctx context.Context, q privacy.Filter) error {
		projectID, hasProjectID := contexts.GetProjectID(ctx)
		if !hasProjectID {
			return privacy.Skipf("Project ID not found in context")
		}

		currentUser, err := getUserFromContext(ctx)
		if err != nil {
			return privacy.Skipf("User not found in context")
		}

		if identity.IsPlugin(ctx) || !userIsProjectOwner(currentUser, projectID) {
			return privacy.Skipf("User %d is not an owner of project %d", currentUser.ID, projectID)
		}

		projectFilter, ok := q.(*ent.ProjectFilter)
		if !ok {
			return privacy.Skipf("Not a project query")
		}

		projectFilter.WhereID(entql.IntEQ(projectID))

		return privacy.Allowf("Project owner %d can read project %d", currentUser.ID, projectID)
	})
}
