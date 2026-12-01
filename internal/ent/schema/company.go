// 职责: 定义公司（租户）实体，以及它与各归属表 company_id 的关联。
// 关联文件:
//   internal/scopes/rule_company.go
//   internal/contexts/company.go
//   internal/ent/schema/user.go
//   internal/ent/schema/project.go
// 遵循的 Rules:
//   .agents/rules/database-schema.md
//   .agents/rules/database-indexes.md
//   .agents/rules/ent-graphql.md
// 注意事项:
//   归属表的 company_id 在数据库中一律可空，必填由写入钩子和启动回填保证；channels 的空值预留给平台级渠道。
//   公司写入只经 System bypass / RunAsHost，Mutation 策略始终拒绝。

package schema

import (
	"entgo.io/contrib/entgql"
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"

	"github.com/looplj/axonhub/internal/ent/schema/schematype"
	"github.com/looplj/axonhub/internal/scopes"
)

// Company holds the schema definition for the Company (tenant) entity.
type Company struct {
	ent.Schema
}

func (Company) Mixin() []ent.Mixin {
	return []ent.Mixin{
		TimeMixin{},
		schematype.SoftDeleteMixin{},
	}
}

func (Company) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("name", "deleted_at").
			StorageKey("companies_by_name").
			Unique(),
	}
}

// Fields of the Company.
func (Company) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").
			MaxLen(255).
			Comment("company name"),
		field.Enum("status").
			Values("active", "suspended").
			Default("active").
			Comment("company status; suspended companies cannot sign in or call APIs"),
		field.Time("suspended_at").
			Optional().
			Nillable().
			Comment("when the company was suspended, null while active"),
		field.Bool("is_platform").
			Default(false).
			Comment("whether this is the operator's own company; exactly one company is the platform company"),
	}
}

// Edges of the Company.
func (Company) Edges() []ent.Edge {
	skip := entgql.Skip(entgql.SkipAll)

	return []ent.Edge{
		edge.To("users", User.Type).Annotations(skip),
		edge.To("projects", Project.Type).Annotations(skip),
		edge.To("channels", Channel.Type).Annotations(skip),
		edge.To("models", Model.Type).Annotations(skip),
		edge.To("roles", Role.Type).Annotations(skip),
		edge.To("prompt_protection_rules", PromptProtectionRule.Type).Annotations(skip),
		edge.To("invitations", Invitation.Type).Annotations(skip),
	}
}

// Policy 定义 Company 的权限策略：平台管理员读全部，其他主体只读当前公司，写入只经 host 操作.
func (Company) Policy() ent.Policy {
	return scopes.Policy{
		Query: scopes.QueryPolicy{
			scopes.PlatformAdminQueryRule(),
			scopes.CurrentCompanyReadRule(),
		},
		Mutation: scopes.MutationPolicy{
			scopes.AlwaysDeny(),
		},
	}
}
