// 职责: 部门负责人管理成员月预算与项目级停用，并汇总成员本月已定价花费；普通成员只能读到自己那一行。
// 关联文件:
//   internal/server/biz/api_key_limits.go
//   internal/server/biz/quota.go
//   internal/server/biz/user.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md
// 注意事项:
//   MemberStatus 为空按正常处理，兼容缓存里升级前序列化的 User。
//   插件以委托视图代用户调用，各入口都要求直接登录用户，否则重载成员关系会还原真实所有者权限。
//   部门负责人永不算停用，即使记录里写了 suspended。
//   花费按 COALESCE(usage_logs.user_id, api_keys.user_id) 归属，兼容没有 user_id 的历史记录。

package biz

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"entgo.io/ent/dialect/sql"
	"github.com/samber/lo"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/usagelog"
	"github.com/looplj/axonhub/internal/ent/userproject"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
	"github.com/looplj/axonhub/internal/pkg/xtime"
)

// ErrMemberSuspended is returned when a member suspended in a project tries to use it.
var ErrMemberSuspended = errors.New("member is suspended in this project")

// ProjectMemberBudget is one row of the department member budget table.
type ProjectMemberBudget struct {
	UserID             int
	UserName           string
	IsOwner            bool
	MonthlyBudget      *float64
	MonthSpent         float64
	MonthUnpricedCount int
	Suspended          bool
}

// memberSuspendedInProject reports whether u is a suspended, non-owner member of projectID.
// System owners are never suspended, consistent with API key auth.
func memberSuspendedInProject(u *ent.User, projectID int) bool {
	if u.IsOwner {
		return false
	}

	return lo.ContainsBy(u.Edges.ProjectUsers, func(m *ent.UserProject) bool {
		return m.ProjectID == projectID && !m.IsOwner && m.MemberStatus == userproject.MemberStatusSuspended
	})
}

// loadProjectCaller loads the signed-in caller with memberships after checking projectID
// belongs to the current company.
func (s *UserService) loadProjectCaller(ctx context.Context, projectID int) (*ent.User, error) {
	// Plugins act through a delegated view of the user; reloading memberships below would
	// otherwise restore the real owner rights for them.
	if err := authz.RequireDirectUser(ctx); err != nil {
		return nil, xerrors.ForbiddenError("permission denied: a signed-in user is required")
	}

	if err := requireProjectInCurrentCompany(ctx, s.entFromContext(ctx), projectID); err != nil {
		return nil, err
	}

	return loadCallerWithMemberships(ctx, s.entFromContext(ctx))
}

// requireProjectOwnerCaller loads the caller and requires ownership of projectID.
func (s *UserService) requireProjectOwnerCaller(ctx context.Context, projectID int) (*ent.User, error) {
	caller, err := s.loadProjectCaller(ctx, projectID)
	if err != nil {
		return nil, err
	}

	if !ownsProject(caller, projectID) {
		return nil, xerrors.ForbiddenError("permission denied: only project owners can manage member budgets")
	}

	return caller, nil
}

func (s *UserService) findProjectMember(ctx context.Context, projectID, userID int) (*ent.UserProject, error) {
	client := s.entFromContext(ctx)

	member, err := authz.RunAsHost(ctx, client, "project-member-budget-lookup", func(hostCtx context.Context) (*ent.UserProject, error) {
		return client.UserProject.Query().
			Where(userproject.ProjectIDEQ(projectID), userproject.UserIDEQ(userID)).
			Only(hostCtx)
	})
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, xerrors.NotFoundError("project member")
		}

		return nil, fmt.Errorf("failed to load project member: %w", err)
	}

	return member, nil
}

// SetProjectMemberBudget sets the monthly budget of a member; nil clears it.
func (s *UserService) SetProjectMemberBudget(ctx context.Context, projectID, userID int, monthlyBudget *float64) error {
	if _, err := s.requireProjectOwnerCaller(ctx, projectID); err != nil {
		return err
	}

	if monthlyBudget != nil && *monthlyBudget < 0 {
		return xerrors.ValidationError("monthly budget must not be negative")
	}

	member, err := s.findProjectMember(ctx, projectID, userID)
	if err != nil {
		return err
	}

	client := s.entFromContext(ctx)

	_, err = authz.RunAsHost(ctx, client, "project-member-budget-update", func(hostCtx context.Context) (struct{}, error) {
		upd := client.UserProject.UpdateOneID(member.ID)
		if monthlyBudget == nil {
			upd.ClearMonthlyBudget()
		} else {
			upd.SetMonthlyBudget(*monthlyBudget)
		}

		return struct{}{}, upd.Exec(hostCtx)
	})
	if err != nil {
		return fmt.Errorf("failed to update member budget: %w", err)
	}

	// Mutations run inside a GraphQL transaction; invalidate only after it commits.
	runAfterCommit(ctx, func(ctx context.Context) {
		s.invalidateUserCache(ctx, userID)
	})

	return nil
}

// SetProjectMemberSuspended suspends or restores a member within one project.
func (s *UserService) SetProjectMemberSuspended(ctx context.Context, projectID, userID int, suspended bool) error {
	caller, err := s.requireProjectOwnerCaller(ctx, projectID)
	if err != nil {
		return err
	}

	member, err := s.findProjectMember(ctx, projectID, userID)
	if err != nil {
		return err
	}

	if suspended {
		if caller.ID == userID {
			return xerrors.ValidationError("cannot suspend yourself")
		}

		if member.IsOwner {
			return xerrors.ValidationError("cannot suspend a project owner")
		}

		hostClient := s.entFromContext(ctx)

		target, err := authz.RunAsHost(ctx, hostClient, "project-member-user-lookup", func(hostCtx context.Context) (*ent.User, error) {
			return hostClient.User.Get(hostCtx, userID)
		})
		if err != nil {
			return fmt.Errorf("failed to load member user: %w", err)
		}

		if target.IsOwner {
			return xerrors.ValidationError("cannot suspend a system owner")
		}
	}

	client := s.entFromContext(ctx)

	_, err = authz.RunAsHost(ctx, client, "project-member-suspend", func(hostCtx context.Context) (struct{}, error) {
		upd := client.UserProject.UpdateOneID(member.ID)
		if suspended {
			upd.SetMemberStatus(userproject.MemberStatusSuspended).SetSuspendedAt(xtime.UTCNow())
		} else {
			upd.SetMemberStatus(userproject.MemberStatusActive).ClearSuspendedAt()
		}

		return struct{}{}, upd.Exec(hostCtx)
	})
	if err != nil {
		return fmt.Errorf("failed to update member status: %w", err)
	}

	// Mutations run inside a GraphQL transaction; invalidate only after it commits.
	runAfterCommit(ctx, func(ctx context.Context) {
		s.invalidateUserCache(ctx, userID)
	})

	return nil
}

// ListProjectMemberBudgets returns every current member of the project with this month's spend.
func (s *UserService) ListProjectMemberBudgets(ctx context.Context, projectID int, loc *time.Location) ([]ProjectMemberBudget, error) {
	return s.listProjectMemberBudgetsAt(ctx, projectID, xtime.UTCNow(), loc)
}

func (s *UserService) listProjectMemberBudgetsAt(ctx context.Context, projectID int, now time.Time, loc *time.Location) ([]ProjectMemberBudget, error) {
	caller, err := s.loadProjectCaller(ctx, projectID)
	if err != nil {
		return nil, err
	}

	// Owners see every member; other members see only their own row.
	onlyUserID := 0
	if !ownsProject(caller, projectID) {
		if !lo.ContainsBy(caller.Edges.ProjectUsers, func(m *ent.UserProject) bool { return m.ProjectID == projectID }) {
			return nil, xerrors.ForbiddenError("permission denied: not a member of this project")
		}

		onlyUserID = caller.ID
	}

	window, err := quotaWindow(now, objects.APIKeyQuotaPeriod{
		Type: objects.APIKeyQuotaPeriodTypeCalendarDuration,
		CalendarDuration: &objects.APIKeyQuotaCalendarDuration{
			Unit: objects.APIKeyQuotaCalendarDurationUnitMonth,
		},
	}, loc)
	if err != nil {
		return nil, fmt.Errorf("failed to compute month window: %w", err)
	}

	client := s.entFromContext(ctx)

	members, err := authz.RunAsHost(ctx, client, "project-member-budget-list", func(hostCtx context.Context) ([]*ent.UserProject, error) {
		q := client.UserProject.Query().Where(userproject.ProjectIDEQ(projectID))
		if onlyUserID != 0 {
			q = q.Where(userproject.UserIDEQ(onlyUserID))
		}

		return q.
			WithUser().
			Order(ent.Asc(userproject.FieldUserID)).
			All(hostCtx)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list project members: %w", err)
	}

	type spendRow struct {
		UserID        int     `json:"user_id"`
		MonthSpent    float64 `json:"month_spent"`
		UnpricedCount int     `json:"unpriced_count"`
	}

	var spend []spendRow

	_, err = authz.RunAsHost(ctx, client, "project-member-spend", func(hostCtx context.Context) (struct{}, error) {
		q := client.UsageLog.Query().Where(usagelog.ProjectIDEQ(projectID))
		if window.Start != nil {
			q = q.Where(usagelog.CreatedAtGTE(window.Start.UTC()))
		}

		if window.End != nil {
			q = q.Where(usagelog.CreatedAtLT(window.End.UTC()))
		}

		return struct{}{}, q.Modify(func(sel *sql.Selector) {
			keys := sql.Table(apikey.Table)
			sel.LeftJoin(keys).On(sel.C(usagelog.FieldAPIKeyID), keys.C(apikey.FieldID))

			// keys.C must be called after the join, which assigns the table alias.
			owner := fmt.Sprintf("COALESCE(%s, %s)", sel.C(usagelog.FieldUserID), keys.C(apikey.FieldUserID))
			if onlyUserID != 0 {
				// sql.P lets the builder number the placeholder; a literal "?" in ExprP stays raw on PostgreSQL.
				sel.Where(sql.P(func(b *sql.Builder) {
					b.WriteString(owner).WriteOp(sql.OpEQ).Arg(onlyUserID)
				}))
			}

			sel.Select(
				sql.As(owner, "user_id"),
				sql.As(fmt.Sprintf("COALESCE(SUM(%s), 0)", sel.C(usagelog.FieldTotalCost)), "month_spent"),
				sql.As(fmt.Sprintf("SUM(CASE WHEN %s IS NULL THEN 1 ELSE 0 END)", sel.C(usagelog.FieldTotalCost)), "unpriced_count"),
			).GroupBy(owner)
		}).Scan(hostCtx, &spend)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to aggregate member spend: %w", err)
	}

	spendByUser := lo.KeyBy(spend, func(r spendRow) int { return r.UserID })

	rows := lo.Map(members, func(m *ent.UserProject, _ int) ProjectMemberBudget {
		row := ProjectMemberBudget{
			UserID:        m.UserID,
			IsOwner:       m.IsOwner,
			MonthlyBudget: m.MonthlyBudget,
			Suspended:     !m.IsOwner && m.MemberStatus == userproject.MemberStatusSuspended,
		}

		// System owners cannot be suspended; report them as owners so the UI hides the action.
		if u := m.Edges.User; u != nil && u.IsOwner {
			row.IsOwner = true
			row.Suspended = false
		}

		if u := m.Edges.User; u != nil {
			row.UserName = strings.TrimSpace(u.FirstName + " " + u.LastName)
			if row.UserName == "" {
				row.UserName = u.Email
			}
		}

		if sp, ok := spendByUser[m.UserID]; ok {
			row.MonthSpent = sp.MonthSpent
			row.MonthUnpricedCount = sp.UnpricedCount
		}

		return row
	})

	sort.Slice(rows, func(i, j int) bool { return rows[i].UserID < rows[j].UserID })

	return rows, nil
}
