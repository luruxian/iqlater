// 职责: 定义聊天履历的消息表 chat_messages：会话中的一条系统、用户、模型或工具消息，通过 parent_message_id 构成树。
// 关联文件:
//   internal/ent/schema/chat_conversation.go
//   internal/ent/schema/chat_attachment.go
//   internal/ent/schema/chat_llm_request.go
// 遵循的 Rules:
//   .agents/rules/database-schema.md
//   .agents/rules/database-indexes.md
// 注意事项:
//   主键用 UUIDv7 是规范的例外，原因见 chat_conversation.go。
//   (conversation_id, prefix_hash, deleted_at) 唯一索引只对 role <> 'assistant' 的行生效，
//   重新生成的多条回答共享 prefix_hash，必须能共存。

package schema

import (
	"encoding/json"

	"entgo.io/contrib/entgql"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"

	"github.com/looplj/axonhub/internal/ent/schema/schematype"
)

// ChatMessage is one message of a conversation; UUIDv7 primary key, see ChatConversation.
type ChatMessage struct {
	ent.Schema
}

func (ChatMessage) Mixin() []ent.Mixin {
	return []ent.Mixin{
		TimeMixin{},
		schematype.SoftDeleteMixin{},
		schematype.ProjectOwnedCompanyMixin{},
	}
}

func (ChatMessage) Fields() []ent.Field {
	return []ent.Field{
		chatIDField("Message ID, UUIDv7; the ID of the model answer is returned in the AH-Chat-Message-Id header"),
		chatSchemaVersionField(),
		field.UUID("conversation_id", uuid.UUID{}).
			Immutable().
			Comment("Owning conversation; references chat_conversations.id"),
		field.Int("project_id").
			Immutable().
			Comment("Owning department, denormalized for department queries; company filtering relies on it"),
		field.Int32("sequence").
			Comment("Order within the conversation, starting at 1; branch messages continue the count in write order"),
		field.UUID("parent_message_id", uuid.UUID{}).
			Optional().
			Nillable().
			Comment("Previous message; regenerated answers share the same parent; null for the first message"),
		field.String("role").
			MaxLen(32).
			Immutable().
			Comment("Role: system / user / assistant / tool"),
		field.JSON("content", json.RawMessage{}).
			SchemaType(chatJSONB).
			Comment("Array of content parts: text / image / file / audio / tool_call / tool_result / reasoning; attachment parts hold only an attachment_id"),
		field.Text("content_text").
			Default("").
			Comment("Plain text of all text parts joined together, for analysis and full-text search"),
		field.String("content_hash").
			MaxLen(64).
			Comment("sha256 of the normalized message content, 64 hex characters; normalization rules are in section 7 of the design and exclude reasoning, signatures, and ids"),
		field.String("prefix_hash").
			MaxLen(64).
			Comment("sha256 accumulated over non-answer messages (system, user, tool) from the first message of the conversation up to this one; answer messages do not accumulate and take the value of the nearest preceding non-answer message. Used for history matching"),
		field.Int32("token_count").
			Optional().
			Nillable().
			Comment("Token count of this message; reserved, upstreams report tokens per call only"),
		field.String("language").
			MaxLen(35).
			Optional().
			Nillable().
			Comment("Message language as a BCP 47 tag; reserved"),
		field.String("status").
			MaxLen(32).
			Default("completed").
			Comment("Message status: completed / incomplete (stream interrupted) / failed (generation failed) / canceled"),
		field.String("finish_reason").
			MaxLen(64).
			Optional().
			Nillable().
			Comment("Why the model answer ended: stop / length / tool_calls / content_filter; null for non-model messages"),
		field.String("model_provider").
			MaxLen(255).
			Optional().
			Nillable().
			Comment("Provider that generated this answer, such as sub2api-openai; null for non-model messages"),
		field.String("model_name").
			MaxLen(255).
			Optional().
			Nillable().
			Comment("Model that generated this answer, such as gpt-6.1-sol; null for non-model messages"),
		field.UUID("llm_request_id", uuid.UUID{}).
			Optional().
			Nillable().
			Comment("LLM call that generated this answer; logical reference to chat_llm_requests.id; null for non-model messages"),
		field.JSON("metadata", json.RawMessage{}).
			Optional().
			SchemaType(chatJSONB).
			Comment("Extension data"),
	}
}

func (ChatMessage) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("conversation", ChatConversation.Type).
			Ref("messages").
			Field("conversation_id").
			Immutable().
			Required().
			Unique(),
		edge.To("children", ChatMessage.Type).
			From("parent").
			Field("parent_message_id").
			Unique(),
		edge.To("attachments", ChatAttachment.Type),
		edge.To("input_llm_requests", ChatLLMRequest.Type),
		// One-to-many in ent so that output_message_id gets no implicit unique constraint beyond spec 10.1.
		edge.To("output_llm_requests", ChatLLMRequest.Type),
	}
}

func (ChatMessage) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("conversation_id", "prefix_hash", "deleted_at").
			Unique().
			StorageKey("chat_messages_by_conversation_prefix_hash").
			Annotations(entsql.IndexWhere("role <> 'assistant'")),
		index.Fields("project_id", "prefix_hash").
			StorageKey("chat_messages_by_project_prefix_hash").
			Annotations(entsql.IndexWhere("role <> 'assistant'")),
		// Per-message anchoring (spec section 7 step 2a) looks up non-answer messages by content_hash.
		index.Fields("project_id", "content_hash").
			StorageKey("chat_messages_by_project_id_content_hash").
			Annotations(entsql.IndexWhere("role <> 'assistant'")),
		index.Fields("parent_message_id").
			StorageKey("chat_messages_by_parent_message_id"),
		index.Fields("conversation_id", "sequence").
			StorageKey("chat_messages_by_conversation_sequence"),
	}
}

func (ChatMessage) Annotations() []schema.Annotation {
	return []schema.Annotation{entgql.Skip(entgql.SkipAll)}
}

// Policy applies the shared chat history read scopes; writes are reserved for the system.
func (ChatMessage) Policy() ent.Policy {
	return chatHistoryPolicy()
}
