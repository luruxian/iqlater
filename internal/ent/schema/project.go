package schema

import (
	"entgo.io/contrib/entgql"
	"entgo.io/ent"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"

	"github.com/looplj/axonhub/internal/ent/schema/schematype"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/scopes"
)

// Project holds the schema definition for the Project entity.
type Project struct {
	ent.Schema
}

func (Project) Mixin() []ent.Mixin {
	return []ent.Mixin{
		TimeMixin{},
		schematype.SoftDeleteMixin{},
		schematype.CompanyOwnedMixin{},
	}
}

func (Project) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("company_id", "name", "deleted_at").
			StorageKey("projects_by_company_name").
			Unique(),
	}
}

// Fields of the Project.
func (Project) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").
			Comment("project name"),
		field.Int("company_id").
			Optional().
			Comment("owning company; nullable in the database, filled by the company write hook").
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
			),
		field.String("description").
			Default("").
			Comment("project description"),
		field.Enum("status").
			Values("active", "archived").
			Default("active").
			Comment("project status"),
		field.JSON("profiles", &objects.ProjectProfiles{}).
			Default(&objects.ProjectProfiles{}).
			Optional().
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
			),
		field.Float("monthly_budget").Optional().Nillable().
			Comment("Monthly spend budget for this department, in the system currency; null means not set. Soft limit, only displayed.").
			Annotations(entgql.Skip(entgql.SkipAll)),
		field.Int("budget_warn_percent").Optional().Nillable().
			Comment("Percentage of monthly_budget at which a warning is shown; null means the default.").
			Annotations(entgql.Skip(entgql.SkipAll)),
		field.Time("spend_suspended_at").Optional().Nillable().
			Comment("When the department was manually suspended from making calls; null means not suspended.").
			Annotations(entgql.Skip(entgql.SkipAll)),
	}
}

// Edges of the Project.
func (Project) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("company", Company.Type).
			Ref("projects").
			Field("company_id").
			Unique().
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
			),
		edge.To("users", User.Type).
			Through("project_users", UserProject.Type).
			StorageKey(edge.Symbol("user_projects_by_user_id_project_id")).
			Annotations(
				entgql.RelayConnection(),
			),
		edge.To("invitations", Invitation.Type).
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
			),
		edge.To("roles", Role.Type).
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
				entgql.RelayConnection(),
			),
		edge.To("api_keys", APIKey.Type).
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
				entgql.RelayConnection(),
			),
		edge.To("requests", Request.Type).
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
				entgql.RelayConnection(),
			),
		edge.To("usage_logs", UsageLog.Type).
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
				entgql.RelayConnection(),
			),
		edge.To("threads", Thread.Type).
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
				entgql.RelayConnection(),
			),
		edge.To("traces", Trace.Type).
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
				entgql.RelayConnection(),
			),
		edge.To("prompts", Prompt.Type).
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
				entgql.RelayConnection(),
			),
		edge.To("api_key_profile_templates", APIKeyProfileTemplate.Type).
			Annotations(
				entgql.Skip(entgql.SkipMutationCreateInput, entgql.SkipMutationUpdateInput),
				entgql.RelayConnection(),
			),
		edge.To("chat_conversations", ChatConversation.Type).
			Annotations(entgql.Skip(entgql.SkipAll)),
		edge.To("chat_llm_requests", ChatLLMRequest.Type).
			Annotations(entgql.Skip(entgql.SkipAll)),
	}
}

func (Project) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entgql.QueryField(),
		entgql.RelayConnection(),
		entgql.Mutations(entgql.MutationCreate(), entgql.MutationUpdate()),
	}
}

// Policy 定义 Project 的权限策略.
func (Project) Policy() ent.Policy {
	return scopes.Policy{
		Query: scopes.QueryPolicy{
			scopes.UserProjectScopeReadRule(scopes.ScopeReadProjects),
			scopes.ProjectOwnerReadProjectRule(), // read_projects is system-only; owners still need their own project
			scopes.OwnerRule(),
			scopes.UserReadScopeRule(scopes.ScopeReadProjects),
		},
		Mutation: scopes.MutationPolicy{
			scopes.OwnerRule(),
			scopes.UserWriteScopeRule(scopes.ScopeWriteProjects),
		},
	}
}
