// 职责: 定义聊天履历的反馈表 chat_feedbacks：对一条模型回答的人工反馈或模型评估，全部保留、以最新一条为准。
// 关联文件:
//   internal/ent/schema/chat_message.go
//   internal/ent/schema/chat_llm_request.go
// 遵循的 Rules:
//   .agents/rules/database-schema.md
//   .agents/rules/database-indexes.md
// 注意事项:
//   主键用 UUIDv7 是规范的例外，原因见 chat_conversation.go。
//   message_id、llm_request_id、user_id 都是逻辑关联、没有 edge：反馈可能先于消息写入。

package schema

import (
	"encoding/json"

	"entgo.io/contrib/entgql"
	"entgo.io/ent"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"

	"github.com/looplj/axonhub/internal/ent/schema/schematype"
)

// ChatFeedback is one piece of feedback on a model answer; UUIDv7 primary key, see ChatConversation.
type ChatFeedback struct {
	ent.Schema
}

func (ChatFeedback) Mixin() []ent.Mixin {
	return []ent.Mixin{
		TimeMixin{},
		schematype.SoftDeleteMixin{},
		schematype.ProjectOwnedCompanyMixin{AlsoOwnedBy: []schematype.OwnerRef{schematype.OwnedByUser}},
	}
}

func (ChatFeedback) Fields() []ent.Field {
	return []ent.Field{
		chatIDField("Feedback ID, UUIDv7"),
		field.Int("project_id").
			Immutable().
			Comment("Department of the rated message: the key's department for API submissions, the selected department for the UI; counts only if it matches the conversation department"),
		field.UUID("message_id", uuid.UUID{}).
			Immutable().
			Comment("Model answer being rated; logical reference to chat_messages.id; no foreign key because feedback can arrive before the message is written"),
		field.UUID("llm_request_id", uuid.UUID{}).
			Optional().
			Nillable().
			Comment("Matching LLM call; logical reference to chat_llm_requests.id; nullable"),
		field.String("source").
			MaxLen(32).
			Immutable().
			Comment("Feedback source: ui (our UI) / api (customer application) / evaluator (model-based evaluation)"),
		field.Int("user_id").
			Optional().
			Nillable().
			Immutable().
			Comment("Submitter; logical reference to users.id: the signed-in user for the UI, the API key owner for the API; counts only if it matches the conversation user; null for model evaluation"),
		field.Int("api_key_id").
			Optional().
			Nillable().
			Immutable().
			Comment("API key used to submit through the API; null otherwise"),
		field.String("end_user_id").
			MaxLen(255).
			Optional().
			Nillable().
			Immutable().
			Comment("End-user identifier in the customer application; nullable"),
		field.String("rating").
			MaxLen(32).
			Optional().
			Nillable().
			Comment("Rating: positive / negative; null for behavior-only feedback"),
		field.Int16("score").
			Optional().
			Nillable().
			Comment("Score from 1 to 5; nullable"),
		field.Text("comment").
			Optional().
			Nillable().
			Comment("Free-text comment"),
		field.Bool("regenerated").
			Default(false).
			Comment("Whether the user regenerated this answer"),
		field.Bool("user_changed_model").
			Default(false).
			Comment("Whether the user asked again with a different model"),
		field.Bool("user_corrected_answer").
			Default(false).
			Comment("Whether the user corrected this answer"),
		field.Text("corrected_text").
			Optional().
			Nillable().
			Comment("The user's corrected answer; null when there is no correction"),
		field.String("evaluation_model").
			MaxLen(255).
			Optional().
			Nillable().
			Comment("Model that performed the evaluation; set only when source is evaluator"),
		field.Float("quality_score").
			Optional().
			Nillable().
			Comment("Overall quality score from 0 to 1; model evaluation only"),
		field.Float("accuracy_score").
			Optional().
			Nillable().
			Comment("Accuracy score from 0 to 1; model evaluation only"),
		field.Float("relevance_score").
			Optional().
			Nillable().
			Comment("Relevance score from 0 to 1; model evaluation only"),
		field.JSON("metadata", json.RawMessage{}).
			Optional().
			SchemaType(chatJSONB).
			Comment("Extension data"),
	}
}

func (ChatFeedback) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("message_id", "created_at").
			StorageKey("chat_feedbacks_by_message_created_at"),
		index.Fields("project_id", "created_at").
			StorageKey("chat_feedbacks_by_project_created_at"),
	}
}

func (ChatFeedback) Annotations() []schema.Annotation {
	return []schema.Annotation{entgql.Skip(entgql.SkipAll)}
}

// Policy applies the shared chat history read scopes; writes are reserved for the system.
func (ChatFeedback) Policy() ent.Policy {
	return chatHistoryPolicy()
}
