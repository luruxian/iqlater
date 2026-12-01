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

// Invitation holds a registration invitation for a project.
type Invitation struct {
	ent.Schema
}

func (Invitation) Mixin() []ent.Mixin {
	return []ent.Mixin{TimeMixin{}, schematype.SoftDeleteMixin{}, schematype.CompanyOwnedMixin{}}
}

func (Invitation) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("token_hash").Unique(),
		index.Fields("project_id"),
	}
}

func (Invitation) Fields() []ent.Field {
	return []ent.Field{
		field.String("token_hash").Sensitive(),
		field.Int("company_id").
			Optional().
			Comment("owning company; nullable in the database, filled by the company write hook"),
		field.Int("project_id").
			Optional().
			Nillable().
			Comment("target project; null for company admin invitations"),
		field.Int("role_id").Optional().Nillable(),
		field.Time("expires_at").Optional().Nillable(),
		field.Int("max_uses").Default(1),
		field.Int("used_count").Default(0),
		field.Bool("grants_company_owner").
			Default(false).
			Comment("registering through this invitation makes the user a company admin (is_owner)"),
	}
}

func (Invitation) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("company", Company.Type).
			Ref("invitations").
			Field("company_id").
			Unique(),
		edge.From("project", Project.Type).
			Ref("invitations").
			Field("project_id").
			Unique(),
	}
}

func (Invitation) Annotations() []schema.Annotation {
	return []schema.Annotation{entgql.Skip(entgql.SkipAll)}
}

func (Invitation) Policy() ent.Policy {
	return scopes.Policy{}
}
