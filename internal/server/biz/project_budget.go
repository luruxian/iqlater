// 职责: 部门（项目）月预算与手动暂停花费的错误、常量与判定函数。
// 关联文件:
//   internal/ent/schema/project.go
//   internal/server/biz/project_member_budget.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   SpendSuspendedAt 为空表示未暂停；预算只做提示，暂停才会拦截调用。

package biz

import (
	"errors"

	"github.com/looplj/axonhub/internal/ent"
)

// ErrProjectSpendSuspended is returned when a project suspended from spending is used.
var ErrProjectSpendSuspended = errors.New("project is suspended from making calls")

// DefaultBudgetWarnPercent is the warning threshold used when a project does not set one.
const DefaultBudgetWarnPercent = 80

// ProjectSpendSuspended reports whether the project is manually suspended from spending.
func ProjectSpendSuspended(p *ent.Project) bool {
	return p != nil && p.SpendSuspendedAt != nil
}

func effectiveWarnPercent(p *ent.Project) int {
	if p == nil || p.BudgetWarnPercent == nil {
		return DefaultBudgetWarnPercent
	}

	return *p.BudgetWarnPercent
}
