// 职责: 定义聊天履历的分类结果表 chat_classifications：一次 LLM 调用的一条在线或离线分类结果。
// 关联文件:
//   internal/ent/schema/chat_llm_request.go
// 遵循的 Rules:
//   .agents/rules/database-schema.md
//   .agents/rules/database-indexes.md
// 注意事项:
//   主键用 UUIDv7 是规范的例外，原因见 chat_conversation.go。
//   llm_request_id 指向被分类的调用；chat_llm_requests.classification_id 反向指向线上采用的那条，
//   两条 edge 分别叫 llm_request 和 selected_by_llm_requests。

package schema

import (
	"encoding/json"

	"entgo.io/contrib/entgql"
	"entgo.io/ent"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"

	"github.com/looplj/axonhub/internal/ent/schema/schematype"
)

// ChatClassification is one classification result for an LLM call; UUIDv7 primary key, see ChatConversation.
type ChatClassification struct {
	ent.Schema
}

func (ChatClassification) Mixin() []ent.Mixin {
	return []ent.Mixin{
		TimeMixin{},
		schematype.SoftDeleteMixin{},
		schematype.ProjectOwnedCompanyMixin{},
	}
}

func (ChatClassification) Fields() []ent.Field {
	return []ent.Field{
		chatIDField("Classification ID, UUIDv7"),
		field.UUID("llm_request_id", uuid.UUID{}).
			Immutable().
			Comment("Classified LLM call; references chat_llm_requests.id"),
		field.Int("project_id").
			Immutable().
			Comment("Owning department, denormalized; company filtering relies on it"),
		field.String("stage").
			MaxLen(32).
			Comment("How the result was produced: online (classified in real time for routing) / offline (labeled again later)"),
		field.String("classifier_model").
			MaxLen(255).
			Optional().
			Nillable().
			Comment("Model used by the classifier, such as qwen2.5:1.5b"),
		field.String("classifier_version").
			MaxLen(64).
			Optional().
			Nillable().
			Comment("Classifier version, for comparing versions"),
		field.String("category").
			MaxLen(64).
			Optional().
			Nillable().
			Comment("Top-level category, such as programming"),
		field.String("subcategory").
			MaxLen(64).
			Optional().
			Nillable().
			Comment("Second-level category, such as python"),
		field.String("complexity").
			MaxLen(32).
			Optional().
			Nillable().
			Comment("Complexity level: low / medium / high"),
		field.Float("complexity_score").
			Optional().
			Nillable().
			Comment("Complexity score from 0 to 1"),
		field.Float("confidence").
			Optional().
			Nillable().
			Comment("Classification confidence from 0 to 1"),
		field.String("language").
			MaxLen(35).
			Optional().
			Nillable().
			Comment("Detected language as a BCP 47 tag"),
		field.Bool("requires_reasoning").
			Default(false).
			Comment("Whether the task needs reasoning"),
		field.Bool("requires_tools").
			Default(false).
			Comment("Whether the task needs tool calls"),
		field.Bool("requires_vision").
			Default(false).
			Comment("Whether the task needs vision"),
		field.Bool("requires_web_search").
			Default(false).
			Comment("Whether the task needs web search"),
		field.Int32("estimated_output_tokens").
			Optional().
			Nillable().
			Comment("Estimated number of output tokens"),
		field.Int64("input_tokens").
			Optional().
			Nillable().
			Comment("Input tokens consumed by the classifier"),
		field.Int64("output_tokens").
			Optional().
			Nillable().
			Comment("Output tokens consumed by the classifier"),
		field.Float("cost").
			Optional().
			Nillable().
			SchemaType(chatNumeric).
			Comment("Classifier call cost"),
		field.Int32("latency_ms").
			Optional().
			Nillable().
			Comment("Classification duration in milliseconds"),
		field.JSON("raw_output", json.RawMessage{}).
			Optional().
			SchemaType(chatJSONB).
			Comment("Raw classifier output, for debugging and re-parsing"),
	}
}

func (ChatClassification) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("llm_request", ChatLLMRequest.Type).
			Ref("classifications").
			Field("llm_request_id").
			Immutable().
			Required().
			Unique(),
		edge.To("selected_by_llm_requests", ChatLLMRequest.Type),
	}
}

func (ChatClassification) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("llm_request_id", "stage").
			StorageKey("chat_classifications_by_llm_request_stage"),
		index.Fields("classifier_version", "category").
			StorageKey("chat_classifications_by_version_category"),
	}
}

func (ChatClassification) Annotations() []schema.Annotation {
	return []schema.Annotation{entgql.Skip(entgql.SkipAll)}
}

// Policy applies the shared chat history read scopes; writes are reserved for the system.
func (ChatClassification) Policy() ent.Policy {
	return chatHistoryPolicy()
}
