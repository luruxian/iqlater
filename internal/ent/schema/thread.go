package schema

import (
	"entgo.io/contrib/entgql"
	"entgo.io/ent"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"

	"github.com/looplj/axonhub/internal/ent/schema/schematype"
	"github.com/looplj/axonhub/internal/scopes"
)

// Thread holds the schema definition for the Thread entity.
type Thread struct {
	ent.Schema
}

func (Thread) Mixin() []ent.Mixin {
	return []ent.Mixin{
		TimeMixin{},
		schematype.ProjectOwnedCompanyMixin{},
	}
}

func (Thread) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("project_id").
			StorageKey("threads_by_project_id"),
		// Clients choose the ID, and one client session may continue with another project's key.
		index.Fields("project_id", "thread_id").
			StorageKey("threads_by_project_id_thread_id").
			Unique(),
		index.Fields("project_id", "status").
			StorageKey("threads_by_project_id_status"),
		index.Fields("project_id", "last_usage_at").
			StorageKey("threads_by_project_id_last_usage_at"),
		index.Fields("project_id", "high_consumption").
			StorageKey("threads_by_project_id_high_consumption"),
	}
}

// Fields of the Thread.
func (Thread) Fields() []ent.Field {
	return []ent.Field{
		field.Int("project_id").
			Immutable().
			Comment("Project ID that this thread belongs to"),
		field.String("thread_id").
			Comment("Thread identifier, unique within the project"),
		field.Enum("status").
			Values("active", "archived", "retained").
			Default("active").
			Comment("Record status: active (default), archived (hidden), retained (protected from GC)"),
		field.Int64("user_turn_count").Default(0).
			Comment("窗口内用户轮次（一个 kind=user 且至少有一条已完成请求用量的 trace）；窗口为最近 window_days 天，按该轮最早一条用量判断").
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
			),
		field.Int64("total_tokens").Default(0).
			Comment("窗口内所有调用（含辅助调用）的 total_tokens 之和").
			Annotations(
				entgql.OrderField("TOTAL_TOKENS"),
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
			),
		field.Float("total_cost").Default(0).
			Comment("窗口内已定价调用的 total_cost 之和；未定价调用不计入").
			Annotations(
				entgql.OrderField("TOTAL_COST"),
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
			),
		field.Int64("unpriced_call_count").Default(0).
			Comment("窗口内 total_cost 为空（未定价）的调用次数").
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
			),
		field.Float("cost_per_turn").Default(0).
			Comment("窗口内每轮费用 = total_cost / user_turn_count，轮次为 0 时为 0").
			Annotations(
				entgql.OrderField("COST_PER_TURN"),
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
			),
		field.Float("tokens_per_turn").Default(0).
			Comment("窗口内每轮 token = total_tokens / user_turn_count，轮次为 0 时为 0").
			Annotations(
				entgql.OrderField("TOKENS_PER_TURN"),
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
			),
		field.Time("last_usage_at").Optional().Nillable().
			Comment("最后一次用量的时间，用于判断是否在统计窗口内").
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
			),
		field.Enum("high_consumption").Values("none", "cost", "tokens", "both").Default("none").
			Comment("窗口内高消耗判定结果：none / cost / tokens / both").
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
			),
		field.Time("usage_refreshed_at").Optional().Nillable().
			Comment("窗口内消耗汇总列最后刷新时间").
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
			),
		// Titles are served only through round insights, which hides them on threads shared by several members.
		field.String("title").MaxRuneLen(120).Default("").
			Comment("会话标题，空表示没有").
			Annotations(entgql.Skip(entgql.SkipAll)),
		field.Enum("title_source").Values("none", "client", "model").Default("none").
			Comment("标题来源：none / client（客户端生成）/ model（诊断模型生成）").
			Annotations(entgql.Skip(entgql.SkipAll)),
		field.Time("title_checked_at").Optional().Nillable().
			Comment("最后一次成功检查标题的时间，之后有新请求时需要重新检查").
			Annotations(entgql.Skip(entgql.SkipAll)),
	}
}

// Edges of the Thread.
func (Thread) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("project", Project.Type).
			Ref("threads").
			Field("project_id").
			Immutable().
			Required().
			Unique(),
		edge.To("traces", Trace.Type).
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
				entgql.RelayConnection(),
			),
	}
}

func (Thread) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entgql.QueryField(),
		entgql.RelayConnection(),
		entgql.Mutations(entgql.MutationCreate(), entgql.MutationUpdate()),
	}
}

// Policy 定义 Thread 的权限策略.
func (Thread) Policy() ent.Policy {
	return scopes.Policy{
		Query: scopes.QueryPolicy{
			scopes.APIKeyProjectScopeReadRule(scopes.ScopeWriteRequests),
			scopes.UserProjectScopeReadRequestsRule(scopes.ScopeReadRequests), // members see only threads holding their own requests
			scopes.OwnerRule(),
			scopes.UserReadScopeRule(scopes.ScopeReadRequests),
		},
		Mutation: scopes.MutationPolicy{
			scopes.APIKeyProjectScopeWriteRule(scopes.ScopeWriteRequests),
			scopes.UserProjectScopeWriteRule(scopes.ScopeWriteRequests),
			scopes.OwnerRule(),
			scopes.UserWriteScopeRule(scopes.ScopeWriteRequests),
		},
	}
}
