// 职责: 修改 trace / thread 状态前，确认调用方按读权限能看到该记录。
// 关联文件:
//   internal/server/biz/trace.go
//   internal/server/biz/thread.go
//   internal/scopes/rule_user_project_scope_requests.go
// 遵循的 Rules:
//   .agents/rules/biz-services.md
// 注意事项:
//   写规则只按 project_id 约束，UpdateOneID 不会应用读规则里的成员过滤；
//   不先做这一步，普通员工能归档或保留同项目其他员工的 trace / thread。

package biz

import (
	"context"
	"fmt"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/thread"
	"github.com/looplj/axonhub/internal/ent/trace"
)

func ensureTraceVisible(ctx context.Context, client *ent.Client, id int) error {
	visible, err := client.Trace.Query().Where(trace.IDEQ(id)).Exist(ctx)
	if err != nil {
		return fmt.Errorf("failed to check trace access: %w", err)
	}

	if !visible {
		return fmt.Errorf("trace not found")
	}

	return nil
}

func ensureThreadVisible(ctx context.Context, client *ent.Client, id int) error {
	visible, err := client.Thread.Query().Where(thread.IDEQ(id)).Exist(ctx)
	if err != nil {
		return fmt.Errorf("failed to check thread access: %w", err)
	}

	if !visible {
		return fmt.Errorf("thread not found")
	}

	return nil
}
