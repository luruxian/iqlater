// 职责: 提供按当前公司过滤查询、填充和校验写入的 Ent mixin（公司自有、部门自有、用户自有、渠道自有四类表）。
// 关联文件:
//   internal/contexts/company.go
//   internal/ent/schema/schematype/soft_delete.go
// 遵循的 Rules:
//   .agents/rules/database-schema.md
//   .agents/rules/ent-graphql.md
// 注意事项:
//   上下文没有当前公司时（后台任务、RunAsHost、鉴权前的查询）所有 mixin 都不过滤、不校验。
//   归属校验用原生 SQL 直接查 projects / users / channels，不经过隐私策略和软删除过滤，
//   因此软删除的部门、渠道仍算本公司；也不需要 privacy bypass。
//   子查询不过滤软删除，已删除部门下的日志仍归属原公司。
//   AlsoOwnedBy 列出次级归属外键（成员与 Key 的 user_id、用户角色的 role_id），创建时也要属于当前公司；
//   更新时凡是改了归属外键（含 request.channel_id、oidc_identity.user_id），新值同样要属于当前公司。
//   mixin 的钩子个数不能变：ent 生成的 runtime 按下标挂钩子，新增校验只能放进已有钩子里。

package schematype

import (
	"context"
	"errors"
	"fmt"

	"entgo.io/ent"
	"entgo.io/ent/dialect/sql"
	"entgo.io/ent/schema/mixin"

	"github.com/looplj/axonhub/internal/contexts"
	gen "github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/hook"
	"github.com/looplj/axonhub/internal/ent/intercept"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/role"
	"github.com/looplj/axonhub/internal/ent/user"
)

// ErrCrossCompanyWrite is returned when a mutation would write a row owned by another company.
var ErrCrossCompanyWrite = errors.New("permission denied: cross-company write")

const (
	fieldCompanyID = "company_id"
	fieldProjectID = "project_id"
	fieldChannelID = "channel_id"
	fieldUserID    = "user_id"
	fieldRoleID    = "role_id"
)

// OwnerRef names a foreign key column whose target row must belong to the current company.
type OwnerRef struct {
	Field string
	Table string
}

var (
	// OwnedByUser checks user_id against users.company_id.
	OwnedByUser = OwnerRef{Field: fieldUserID, Table: user.Table}
	// OwnedByRole checks role_id against roles.company_id.
	OwnedByRole = OwnerRef{Field: fieldRoleID, Table: role.Table}
)

// CompanyOwnedMixin scopes tables that carry their own company_id column.
type CompanyOwnedMixin struct {
	mixin.Schema
}

// Interceptors of the CompanyOwnedMixin.
func (CompanyOwnedMixin) Interceptors() []ent.Interceptor {
	return []ent.Interceptor{companyInterceptor(companyOwnedPredicate)}
}

// Hooks of the CompanyOwnedMixin.
func (CompanyOwnedMixin) Hooks() []ent.Hook {
	return []ent.Hook{
		hook.On(func(next ent.Mutator) ent.Mutator {
			return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
				cid, ok := contexts.GetCompanyID(ctx)
				if !ok {
					return next.Mutate(ctx, m)
				}

				v, set := m.Field(fieldCompanyID)
				if !set {
					if err := m.SetField(fieldCompanyID, cid); err != nil {
						return nil, fmt.Errorf("fill company_id: %w", err)
					}

					return next.Mutate(ctx, m)
				}

				if got, ok := intValue(v); !ok || got != cid {
					return nil, ErrCrossCompanyWrite
				}

				return next.Mutate(ctx, m)
			})
		}, ent.OpCreate),
		hook.On(func(next ent.Mutator) ent.Mutator {
			return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
				cid, ok := contexts.GetCompanyID(ctx)
				if !ok {
					return next.Mutate(ctx, m)
				}

				if m.FieldCleared(fieldCompanyID) {
					return nil, ErrCrossCompanyWrite
				}

				if v, set := m.Field(fieldCompanyID); set {
					if got, ok := intValue(v); !ok || got != cid {
						return nil, ErrCrossCompanyWrite
					}
				}

				if err := whereP(m, companyOwnedPredicate(cid)); err != nil {
					return nil, err
				}

				return next.Mutate(ctx, m)
			})
		}, ent.OpUpdate|ent.OpUpdateOne|ent.OpDelete|ent.OpDeleteOne),
	}
}

// ProjectOwnedCompanyMixin scopes tables owned by a project (department).
// AllowChannelFallback attributes project-less rows (project_id = 0) to the company of their channel.
type ProjectOwnedCompanyMixin struct {
	mixin.Schema

	AllowChannelFallback bool
	// AlsoOwnedBy lists secondary owner columns that must belong to the current company too.
	AlsoOwnedBy []OwnerRef
}

// Interceptors of the ProjectOwnedCompanyMixin.
func (p ProjectOwnedCompanyMixin) Interceptors() []ent.Interceptor {
	return []ent.Interceptor{companyInterceptor(p.predicate)}
}

// Hooks of the ProjectOwnedCompanyMixin.
func (p ProjectOwnedCompanyMixin) Hooks() []ent.Hook {
	return []ent.Hook{
		createCheckHook(func(ctx context.Context, m ent.Mutation, cid int) error {
			if err := checkSetOwners(ctx, m, cid, p.AlsoOwnedBy); err != nil {
				return err
			}

			projectID, _ := fieldInt(m, fieldProjectID)
			if projectID == 0 && p.AllowChannelFallback {
				channelID, set := fieldInt(m, fieldChannelID)
				if !set {
					// Nothing to attribute yet; the row stays invisible to companies until a channel is set.
					return nil
				}

				return checkOwner(ctx, m, channel.Table, channelID, cid)
			}

			return checkOwner(ctx, m, project.Table, projectID, cid)
		}),
		scopedWriteHook(p.predicate, func(ctx context.Context, m ent.Mutation, cid int) error {
			refs := append([]OwnerRef{{Field: fieldProjectID, Table: project.Table}}, p.AlsoOwnedBy...)
			if p.AllowChannelFallback {
				refs = append(refs, OwnerRef{Field: fieldChannelID, Table: channel.Table})
			}

			return checkSetOwners(ctx, m, cid, refs)
		}),
	}
}

func (p ProjectOwnedCompanyMixin) predicate(cid int) func(*sql.Selector) {
	return func(s *sql.Selector) {
		byProject := sql.In(s.C(fieldProjectID), ownerIDs(s, project.Table, cid))
		if !p.AllowChannelFallback {
			s.Where(byProject)
			return
		}

		s.Where(sql.Or(
			byProject,
			sql.And(
				sql.EQ(s.C(fieldProjectID), 0),
				sql.In(s.C(fieldChannelID), ownerIDs(s, channel.Table, cid)),
			),
		))
	}
}

// UserOwnedCompanyMixin scopes tables owned by a user.
type UserOwnedCompanyMixin struct {
	mixin.Schema

	// AlsoOwnedBy lists secondary owner columns that must belong to the current company too.
	AlsoOwnedBy []OwnerRef
}

// Interceptors of the UserOwnedCompanyMixin.
func (UserOwnedCompanyMixin) Interceptors() []ent.Interceptor {
	return []ent.Interceptor{companyInterceptor(userOwnedPredicate)}
}

// Hooks of the UserOwnedCompanyMixin.
func (u UserOwnedCompanyMixin) Hooks() []ent.Hook {
	refs := append([]OwnerRef{OwnedByUser}, u.AlsoOwnedBy...)

	return []ent.Hook{
		createCheckHook(func(ctx context.Context, m ent.Mutation, cid int) error {
			if err := checkSetOwners(ctx, m, cid, u.AlsoOwnedBy); err != nil {
				return err
			}

			userID, set := fieldInt(m, fieldUserID)
			if !set {
				return nil
			}

			return checkOwner(ctx, m, user.Table, userID, cid)
		}),
		scopedWriteHook(userOwnedPredicate, func(ctx context.Context, m ent.Mutation, cid int) error {
			return checkSetOwners(ctx, m, cid, refs)
		}),
	}
}

// ChannelOwnedCompanyMixin scopes tables owned by a channel.
type ChannelOwnedCompanyMixin struct {
	mixin.Schema
}

// Interceptors of the ChannelOwnedCompanyMixin.
func (ChannelOwnedCompanyMixin) Interceptors() []ent.Interceptor {
	return []ent.Interceptor{companyInterceptor(channelOwnedPredicate)}
}

// Hooks of the ChannelOwnedCompanyMixin.
func (ChannelOwnedCompanyMixin) Hooks() []ent.Hook {
	return []ent.Hook{
		createCheckHook(func(ctx context.Context, m ent.Mutation, cid int) error {
			channelID, _ := fieldInt(m, fieldChannelID)
			return checkOwner(ctx, m, channel.Table, channelID, cid)
		}),
		scopedWriteHook(channelOwnedPredicate, func(ctx context.Context, m ent.Mutation, cid int) error {
			return checkSetOwners(ctx, m, cid, []OwnerRef{{Field: fieldChannelID, Table: channel.Table}})
		}),
	}
}

func companyOwnedPredicate(cid int) func(*sql.Selector) {
	return func(s *sql.Selector) {
		s.Where(sql.EQ(s.C(fieldCompanyID), cid))
	}
}

func userOwnedPredicate(cid int) func(*sql.Selector) {
	return func(s *sql.Selector) {
		s.Where(sql.In(s.C(fieldUserID), ownerIDs(s, user.Table, cid)))
	}
}

func channelOwnedPredicate(cid int) func(*sql.Selector) {
	return func(s *sql.Selector) {
		s.Where(sql.In(s.C(fieldChannelID), ownerIDs(s, channel.Table, cid)))
	}
}

// ownerIDs builds `SELECT id FROM <table> WHERE company_id = ?` in the outer selector's dialect.
func ownerIDs(s *sql.Selector, table string, cid int) *sql.Selector {
	t := sql.Table(table)
	return sql.Dialect(s.Dialect()).Select(t.C("id")).From(t).Where(sql.EQ(t.C(fieldCompanyID), cid))
}

func companyInterceptor(pred func(cid int) func(*sql.Selector)) ent.Interceptor {
	return intercept.TraverseFunc(func(ctx context.Context, q intercept.Query) error {
		if cid, ok := contexts.GetCompanyID(ctx); ok {
			q.WhereP(pred(cid))
		}

		return nil
	})
}

// createCheckHook runs check on Create mutations when the context carries a current company.
func createCheckHook(check func(ctx context.Context, m ent.Mutation, cid int) error) ent.Hook {
	return hook.On(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			if cid, ok := contexts.GetCompanyID(ctx); ok {
				if err := check(ctx, m, cid); err != nil {
					return nil, err
				}
			}

			return next.Mutate(ctx, m)
		})
	}, ent.OpCreate)
}

// scopedWriteHook restricts Update/Delete mutations to rows of the current company;
// updateCheck validates owner columns an update changes.
func scopedWriteHook(pred func(cid int) func(*sql.Selector), updateCheck func(ctx context.Context, m ent.Mutation, cid int) error) ent.Hook {
	return hook.On(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			if cid, ok := contexts.GetCompanyID(ctx); ok {
				if m.Op().Is(ent.OpUpdate | ent.OpUpdateOne) {
					if err := updateCheck(ctx, m, cid); err != nil {
						return nil, err
					}
				}

				if err := whereP(m, pred(cid)); err != nil {
					return nil, err
				}
			}

			return next.Mutate(ctx, m)
		})
	}, ent.OpUpdate|ent.OpUpdateOne|ent.OpDelete|ent.OpDeleteOne)
}

func whereP(m ent.Mutation, ps ...func(*sql.Selector)) error {
	mx, ok := m.(interface{ WhereP(...func(*sql.Selector)) })
	if !ok {
		return fmt.Errorf("unexpected mutation type %T", m)
	}

	mx.WhereP(ps...)

	return nil
}

// checkSetOwners verifies every owner column set on m (non-zero) against the current company.
func checkSetOwners(ctx context.Context, m ent.Mutation, cid int, refs []OwnerRef) error {
	for _, ref := range refs {
		id, set := fieldInt(m, ref.Field)
		if !set || id == 0 {
			continue
		}

		if err := checkOwner(ctx, m, ref.Table, id, cid); err != nil {
			return err
		}
	}

	return nil
}

// checkOwner verifies that row id of table belongs to company cid, using raw SQL
// so that privacy policies, interceptors and soft delete do not interfere.
func checkOwner(ctx context.Context, m ent.Mutation, table string, id, cid int) error {
	mx, ok := m.(interface{ Client() *gen.Client })
	if !ok {
		return fmt.Errorf("unexpected mutation type %T", m)
	}

	drv := mx.Client().Driver()
	t := sql.Table(table)
	query, args := sql.Dialect(drv.Dialect()).
		Select(t.C("id")).
		From(t).
		Where(sql.And(sql.EQ(t.C("id"), id), sql.EQ(t.C(fieldCompanyID), cid))).
		Limit(1).
		Query()

	var rows sql.Rows
	if err := drv.Query(ctx, query, args, &rows); err != nil {
		return fmt.Errorf("check %s company ownership: %w", table, err)
	}
	defer rows.Close()

	found := rows.Next()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("check %s company ownership: %w", table, err)
	}

	if !found {
		return ErrCrossCompanyWrite
	}

	return nil
}

// fieldInt reads an int field from a generic mutation; it accepts int and *int values
// so Optional+Nillable columns (channels.company_id) work the same as plain ones.
func fieldInt(m ent.Mutation, name string) (int, bool) {
	v, set := m.Field(name)
	if !set {
		return 0, false
	}

	return intValue(v)
}

func intValue(v ent.Value) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case *int:
		if x == nil {
			return 0, false
		}

		return *x, true
	default:
		return 0, false
	}
}
