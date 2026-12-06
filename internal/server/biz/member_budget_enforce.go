// 职责: 调用前判断成员在部门内本月花费是否已超过个人月预算，超过则拦截个人 Key 与在线调试的调用。
// 关联文件:
//   internal/server/biz/project_member_budget.go
//   internal/server/biz/quota.go
//   internal/server/orchestrator/member_budget.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md
// 注意事项:
//   花费归属必须与 listProjectMemberBudgetsAt 一致：COALESCE(usage_logs.user_id, api_keys.user_id)，
//   否则用量统计页显示未超额而调用被拒（或反过来）。
//   恰好等于预算不算超额；预算为 0 时任何已定价花费都算超额。
//   部门负责人和系统所有者永不拦截，与成员停用规则一致。
//   不改 Key 状态：下月或负责人调高预算后自动恢复。
//   api_keys 子查询必须包含软删除的 Key，否则删 Key 就能清掉历史花费。

package biz

import (
	"context"
	"errors"
	"fmt"
	"time"

	"entgo.io/ent/dialect/sql"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/usagelog"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/ent/userproject"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/xtime"
)

// ErrMemberOverBudget is returned when a member's month spend in a project exceeds their personal budget.
var ErrMemberOverBudget = errors.New("monthly personal budget exceeded in this project")

// MemberBudgetCheckResult is the outcome of CheckMemberBudget.
type MemberBudgetCheckResult struct {
	Allowed bool
	// Capped is true when a personal budget applies to the member; Budget and Spent are set only then.
	Capped bool
	Budget float64
	Spent  float64
	Window QuotaWindow
}

var memberBudgetMonthPeriod = objects.APIKeyQuotaPeriod{
	Type: objects.APIKeyQuotaPeriodTypeCalendarDuration,
	CalendarDuration: &objects.APIKeyQuotaCalendarDuration{
		Unit: objects.APIKeyQuotaCalendarDurationUnitMonth,
	},
}

// CheckMemberBudget reports whether userID may still spend in projectID this month.
// Members without a budget, project owners and system owners are always allowed.
func (s *QuotaService) CheckMemberBudget(ctx context.Context, projectID, userID int) (MemberBudgetCheckResult, error) {
	return s.checkMemberBudgetAt(ctx, projectID, userID, xtime.UTCNow())
}

func (s *QuotaService) checkMemberBudgetAt(ctx context.Context, projectID, userID int, now time.Time) (MemberBudgetCheckResult, error) {
	if projectID == 0 || userID == 0 {
		return MemberBudgetCheckResult{Allowed: true}, nil
	}

	membership, err := authz.RunWithSystemBypass(ctx, "member-budget-membership", func(bypassCtx context.Context) (*ent.UserProject, error) {
		return s.ent.UserProject.Query().
			Where(userproject.ProjectIDEQ(projectID), userproject.UserIDEQ(userID)).
			WithUser(func(q *ent.UserQuery) { q.Select(user.FieldID, user.FieldIsOwner) }).
			Only(bypassCtx)
	})
	if ent.IsNotFound(err) {
		// Membership itself is enforced by API key auth and playground access.
		return MemberBudgetCheckResult{Allowed: true}, nil
	}

	if err != nil {
		return MemberBudgetCheckResult{}, fmt.Errorf("failed to load project membership: %w", err)
	}

	if membership.MonthlyBudget == nil || membership.IsOwner {
		return MemberBudgetCheckResult{Allowed: true}, nil
	}

	if u := membership.Edges.User; u != nil && u.IsOwner {
		return MemberBudgetCheckResult{Allowed: true}, nil
	}

	window, err := quotaWindow(now, memberBudgetMonthPeriod, s.system.TimeLocation(ctx))
	if err != nil {
		return MemberBudgetCheckResult{}, fmt.Errorf("failed to compute month window: %w", err)
	}

	spent, err := authz.RunWithSystemBypass(ctx, "member-budget-spend", func(bypassCtx context.Context) (float64, error) {
		return s.memberMonthSpend(bypassCtx, projectID, userID, window)
	})
	if err != nil {
		return MemberBudgetCheckResult{}, err
	}

	budget := *membership.MonthlyBudget

	return MemberBudgetCheckResult{
		Allowed: spent <= budget,
		Capped:  true,
		Budget:  budget,
		Spent:   spent,
		Window:  window,
	}, nil
}

// memberMonthSpend sums priced cost attributed to userID in projectID within window.
func (s *QuotaService) memberMonthSpend(ctx context.Context, projectID, userID int, window QuotaWindow) (float64, error) {
	q := s.ent.UsageLog.Query().Where(usagelog.ProjectIDEQ(projectID))
	if window.Start != nil {
		q = q.Where(usagelog.CreatedAtGTE(window.Start.UTC()))
	}

	if window.End != nil {
		q = q.Where(usagelog.CreatedAtLT(window.End.UTC()))
	}

	var rows []struct {
		Spent float64 `json:"spent"`
	}

	err := q.Modify(func(sel *sql.Selector) {
		// A raw table select skips the soft-delete interceptor, so deleted keys still count.
		creatorKeys := sql.Select(apikey.FieldID).From(sql.Table(apikey.Table)).Where(sql.EQ(apikey.FieldUserID, userID))
		sel.Where(sql.Or(
			sql.EQ(sel.C(usagelog.FieldUserID), userID),
			sql.And(
				sql.IsNull(sel.C(usagelog.FieldUserID)),
				sql.In(sel.C(usagelog.FieldAPIKeyID), creatorKeys),
			),
		))
		sel.Select(sql.As(fmt.Sprintf("COALESCE(SUM(%s), 0)", sel.C(usagelog.FieldTotalCost)), "spent"))
	}).Scan(ctx, &rows)
	if err != nil {
		return 0, fmt.Errorf("failed to aggregate member month spend: %w", err)
	}

	if len(rows) == 0 {
		return 0, nil
	}

	return rows[0].Spent, nil
}
