// 职责: 部门（项目）月预算与手动暂停花费的错误、常量与判定函数。
// 关联文件:
//   internal/ent/schema/project.go
//   internal/server/biz/project_member_budget.go
//   internal/server/biz/company_guard.go
//   internal/server/biz/project.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   SpendSuspendedAt 为空表示未暂停；预算只做提示，暂停才会拦截调用。
//   写操作与全公司列表仅公司管理员（users.is_owner）；单部门读取允许部门负责人。
//   平台管理员只读进入别家公司时允许读全公司列表；写入在 biz 层显式拒绝，
//   因为 RunAsHost 的写入不会被数据库只读钩子拦截。
//   所有读写走 RunAsHost，会剥离公司上下文，所以公司过滤必须显式写在查询里。
//   已用金额只汇总已定价记录（total_cost 非空），未定价记录单独计数。

package biz

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"entgo.io/ent/dialect/sql"
	"github.com/samber/lo"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/usagelog"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
	"github.com/looplj/axonhub/internal/pkg/xtime"
)

// ErrProjectSpendSuspended is returned when a project suspended from spending is used.
var ErrProjectSpendSuspended = errors.New("project is suspended from making calls; contact your company admin")

// DefaultBudgetWarnPercent is the warning threshold used when a project does not set one.
const DefaultBudgetWarnPercent = 80

// ProjectSpendSuspended reports whether the project is manually suspended from spending.
func ProjectSpendSuspended(p *ent.Project) bool {
	return p != nil && p.SpendSuspendedAt != nil
}

// effectiveWarnPercent returns the project warning threshold, or the default when unset.
func effectiveWarnPercent(p *ent.Project) int {
	if p == nil || p.BudgetWarnPercent == nil {
		return DefaultBudgetWarnPercent
	}

	return *p.BudgetWarnPercent
}

// ProjectBudgetLevel is the budget usage state of a project this month.
type ProjectBudgetLevel string

const (
	ProjectBudgetLevelNone     ProjectBudgetLevel = "none"
	ProjectBudgetLevelNormal   ProjectBudgetLevel = "normal"
	ProjectBudgetLevelWarning  ProjectBudgetLevel = "warning"
	ProjectBudgetLevelExceeded ProjectBudgetLevel = "exceeded"
)

// ProjectBudget is one row of the department budget table.
type ProjectBudget struct {
	ProjectID          int
	ProjectName        string
	MonthlyBudget      *float64
	WarnPercent        int
	MonthSpent         float64
	MonthUnpricedCount int
	Suspended          bool
	SuspendedAt        *time.Time
	Level              ProjectBudgetLevel
}

// projectBudgetLevel classifies spend against the budget; a nil budget means none is set.
func projectBudgetLevel(budget *float64, warnPercent int, spent float64) ProjectBudgetLevel {
	switch {
	case budget == nil:
		return ProjectBudgetLevelNone
	case spent > *budget:
		return ProjectBudgetLevelExceeded
	case *budget > 0 && spent >= *budget*float64(warnPercent)/100:
		return ProjectBudgetLevelWarning
	default:
		return ProjectBudgetLevelNormal
	}
}

// requireCompanyAdminCaller allows only the company admin (users.is_owner) to proceed.
func (s *ProjectService) requireCompanyAdminCaller(ctx context.Context) (*ent.User, error) {
	// Plugins act through a delegated view of the user; reloading memberships below would
	// otherwise restore the real owner rights for them.
	if err := authz.RequireDirectUser(ctx); err != nil {
		return nil, xerrors.ForbiddenError("permission denied: a signed-in user is required")
	}

	// A platform admin viewing another company is read-only; their own is_owner flag does not apply there.
	if contexts.IsForeignCompanyView(ctx) {
		return nil, xerrors.ForbiddenError("permission denied: foreign company view is read-only")
	}

	caller, err := loadCallerWithMemberships(ctx, s.entFromContext(ctx))
	if err != nil {
		return nil, err
	}

	if !caller.IsOwner {
		return nil, xerrors.ForbiddenError("permission denied: only company admins can manage department budgets")
	}

	return caller, nil
}

// ListProjectBudgets returns every active department of the current company with this month's spend.
func (s *ProjectService) ListProjectBudgets(ctx context.Context, loc *time.Location) ([]ProjectBudget, error) {
	return s.listProjectBudgetsAt(ctx, xtime.UTCNow(), loc)
}

// requireCompanyCostViewer returns the current company if the caller may read its spending:
// the company admin, or a platform admin viewing the company read-only.
func (s *ProjectService) requireCompanyCostViewer(ctx context.Context) (int, error) {
	if err := authz.RequireDirectUser(ctx); err != nil {
		return 0, xerrors.ForbiddenError("permission denied: a signed-in user is required")
	}

	// A platform admin viewing another company is read-only, never that company's owner.
	if !contexts.IsForeignCompanyView(ctx) {
		if _, err := s.requireCompanyAdminCaller(ctx); err != nil {
			return 0, err
		}
	}

	companyID, ok := contexts.GetCompanyID(ctx)
	if !ok {
		return 0, xerrors.ForbiddenError("permission denied")
	}

	return companyID, nil
}

func (s *ProjectService) listProjectBudgetsAt(ctx context.Context, now time.Time, loc *time.Location) ([]ProjectBudget, error) {
	// RunAsHost strips the company scope, so capture it here.
	companyID, err := s.requireCompanyCostViewer(ctx)
	if err != nil {
		return nil, err
	}

	client := s.entFromContext(ctx)

	projects, err := authz.RunAsHost(ctx, client, "project-budget-list", func(hostCtx context.Context) ([]*ent.Project, error) {
		q := client.Project.Query().Where(project.StatusEQ(project.StatusActive), project.CompanyID(companyID))

		return q.Order(ent.Asc(project.FieldID)).All(hostCtx)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list projects: %w", err)
	}

	return s.buildProjectBudgets(ctx, projects, now, loc)
}

// GetProjectBudget returns the budget row of one department, readable by its owner or a company admin.
func (s *ProjectService) GetProjectBudget(ctx context.Context, projectID int, loc *time.Location) (*ProjectBudget, error) {
	if err := authz.RequireDirectUser(ctx); err != nil {
		return nil, xerrors.ForbiddenError("permission denied: a signed-in user is required")
	}

	client := s.entFromContext(ctx)

	if err := requireProjectInCurrentCompany(ctx, client, projectID); err != nil {
		return nil, err
	}

	caller, err := loadCallerWithMemberships(ctx, client)
	if err != nil {
		return nil, err
	}

	if !ownsProject(caller, projectID) {
		return nil, xerrors.ForbiddenError("permission denied: only project owners can view the department budget")
	}

	p, err := authz.RunAsHost(ctx, client, "project-budget-get", func(hostCtx context.Context) (*ent.Project, error) {
		return client.Project.Get(hostCtx, projectID)
	})
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, xerrors.NotFoundError("project")
		}

		return nil, fmt.Errorf("failed to load project: %w", err)
	}

	rows, err := s.buildProjectBudgets(ctx, []*ent.Project{p}, xtime.UTCNow(), loc)
	if err != nil {
		return nil, err
	}

	return &rows[0], nil
}

// budgetMonthWindow returns the calendar month of now in loc; end is exclusive.
func budgetMonthWindow(now time.Time, loc *time.Location) (start, end time.Time, err error) {
	window, err := quotaWindow(now, objects.APIKeyQuotaPeriod{
		Type: objects.APIKeyQuotaPeriodTypeCalendarDuration,
		CalendarDuration: &objects.APIKeyQuotaCalendarDuration{
			Unit: objects.APIKeyQuotaCalendarDurationUnitMonth,
		},
	}, loc)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("failed to compute month window: %w", err)
	}

	if window.Start == nil || window.End == nil {
		return time.Time{}, time.Time{}, errors.New("month window has no bounds")
	}

	return window.Start.UTC(), window.End.UTC(), nil
}

// buildProjectBudgets joins the projects with this month's spend, aggregated in one query.
func (s *ProjectService) buildProjectBudgets(ctx context.Context, projects []*ent.Project, now time.Time, loc *time.Location) ([]ProjectBudget, error) {
	start, end, err := budgetMonthWindow(now, loc)
	if err != nil {
		return nil, err
	}

	type spendRow struct {
		ProjectID     int     `json:"project_id"`
		MonthSpent    float64 `json:"month_spent"`
		UnpricedCount int     `json:"unpriced_count"`
	}

	var spend []spendRow

	if len(projects) > 0 {
		client := s.entFromContext(ctx)
		ids := lo.Map(projects, func(p *ent.Project, _ int) int { return p.ID })

		_, err = authz.RunAsHost(ctx, client, "project-budget-spend", func(hostCtx context.Context) (struct{}, error) {
			q := client.UsageLog.Query().Where(usagelog.ProjectIDIn(ids...), usagelog.CreatedAtGTE(start), usagelog.CreatedAtLT(end))

			return struct{}{}, q.Modify(func(sel *sql.Selector) {
				sel.Select(
					sql.As(sel.C(usagelog.FieldProjectID), "project_id"),
					sql.As(fmt.Sprintf("COALESCE(SUM(%s), 0)", sel.C(usagelog.FieldTotalCost)), "month_spent"),
					sql.As(fmt.Sprintf("SUM(CASE WHEN %s IS NULL THEN 1 ELSE 0 END)", sel.C(usagelog.FieldTotalCost)), "unpriced_count"),
				).GroupBy(sel.C(usagelog.FieldProjectID))
			}).Scan(hostCtx, &spend)
		})
		if err != nil {
			return nil, fmt.Errorf("failed to aggregate project spend: %w", err)
		}
	}

	spendByProject := lo.KeyBy(spend, func(r spendRow) int { return r.ProjectID })

	rows := lo.Map(projects, func(p *ent.Project, _ int) ProjectBudget {
		row := ProjectBudget{
			ProjectID:     p.ID,
			ProjectName:   p.Name,
			MonthlyBudget: p.MonthlyBudget,
			WarnPercent:   effectiveWarnPercent(p),
			Suspended:     ProjectSpendSuspended(p),
			SuspendedAt:   p.SpendSuspendedAt,
		}

		if sp, ok := spendByProject[p.ID]; ok {
			row.MonthSpent = sp.MonthSpent
			row.MonthUnpricedCount = sp.UnpricedCount
		}

		row.Level = projectBudgetLevel(row.MonthlyBudget, row.WarnPercent, row.MonthSpent)

		return row
	})

	sort.Slice(rows, func(i, j int) bool { return rows[i].ProjectID < rows[j].ProjectID })

	return rows, nil
}

// UpdateProjectBudget sets the department monthly budget and warning percent; nil clears each.
func (s *ProjectService) UpdateProjectBudget(ctx context.Context, projectID int, monthlyBudget *float64, warnPercent *int) error {
	if err := s.requireCompanyAdminForProject(ctx, projectID); err != nil {
		return err
	}

	if monthlyBudget != nil && *monthlyBudget < 0 {
		return xerrors.ValidationError("monthly budget must not be negative")
	}

	if warnPercent != nil && (*warnPercent < 1 || *warnPercent > 100) {
		return xerrors.ValidationError("warn percent must be between 1 and 100")
	}

	return s.updateProjectBudgetFields(ctx, projectID, "project-budget-update", func(upd *ent.ProjectUpdateOne) {
		if monthlyBudget == nil {
			upd.ClearMonthlyBudget()
		} else {
			upd.SetMonthlyBudget(*monthlyBudget)
		}

		if warnPercent == nil {
			upd.ClearBudgetWarnPercent()
		} else {
			upd.SetBudgetWarnPercent(*warnPercent)
		}
	})
}

// SetProjectSpendSuspended suspends or restores model calls for the whole department.
func (s *ProjectService) SetProjectSpendSuspended(ctx context.Context, projectID int, suspended bool) error {
	if err := s.requireCompanyAdminForProject(ctx, projectID); err != nil {
		return err
	}

	return s.updateProjectBudgetFields(ctx, projectID, "project-spend-suspend", func(upd *ent.ProjectUpdateOne) {
		if suspended {
			upd.SetSpendSuspendedAt(xtime.UTCNow())
		} else {
			upd.ClearSpendSuspendedAt()
		}
	})
}

func (s *ProjectService) requireCompanyAdminForProject(ctx context.Context, projectID int) error {
	if err := authz.RequireDirectUser(ctx); err != nil {
		return xerrors.ForbiddenError("permission denied: a signed-in user is required")
	}

	if err := requireProjectInCurrentCompany(ctx, s.entFromContext(ctx), projectID); err != nil {
		return err
	}

	_, err := s.requireCompanyAdminCaller(ctx)

	return err
}

func (s *ProjectService) updateProjectBudgetFields(ctx context.Context, projectID int, op string, apply func(*ent.ProjectUpdateOne)) error {
	client := s.entFromContext(ctx)

	_, err := authz.RunAsHost(ctx, client, op, func(hostCtx context.Context) (struct{}, error) {
		upd := client.Project.UpdateOneID(projectID)
		apply(upd)

		return struct{}{}, upd.Exec(hostCtx)
	})
	if err != nil {
		if ent.IsNotFound(err) {
			return xerrors.NotFoundError("project")
		}

		return fmt.Errorf("failed to update project budget: %w", err)
	}

	// Mutations run inside a GraphQL transaction; invalidate only after it commits.
	runAfterCommit(ctx, func(ctx context.Context) {
		s.invalidateProjectCache(ctx, projectID)
	})

	return nil
}
