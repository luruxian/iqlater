// 职责: 定义聊天履历的上游尝试表 chat_llm_attempts：一次 LLM 调用中的一次上游尝试（重试、渠道切换、分类器调用）。
// 关联文件:
//   internal/ent/schema/chat_llm_request.go
// 遵循的 Rules:
//   .agents/rules/database-schema.md
//   .agents/rules/database-indexes.md
// 注意事项:
//   主键用 UUIDv7 是规范的例外，原因见 chat_conversation.go。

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
	"github.com/looplj/axonhub/internal/pkg/xtime"
)

// ChatLLMAttempt is one upstream attempt within an LLM call; UUIDv7 primary key, see ChatConversation.
type ChatLLMAttempt struct {
	ent.Schema
}

func (ChatLLMAttempt) Mixin() []ent.Mixin {
	return []ent.Mixin{
		TimeMixin{},
		schematype.SoftDeleteMixin{},
		schematype.ProjectOwnedCompanyMixin{},
	}
}

func (ChatLLMAttempt) Fields() []ent.Field {
	return []ent.Field{
		chatIDField("Attempt ID, UUIDv7"),
		field.UUID("llm_request_id", uuid.UUID{}).
			Immutable().
			Comment("Owning LLM call; references chat_llm_requests.id"),
		field.Int("project_id").
			Immutable().
			Comment("Owning department, denormalized; company filtering relies on it"),
		field.Int("execution_id").
			Optional().
			Nillable().
			Comment("Matching upstream execution; logical reference to request_executions.id; null for classifier calls"),
		field.Int32("attempt_number").
			Comment("Attempt number within the call, starting at 1"),
		field.String("purpose").
			MaxLen(32).
			Default("generation").
			Comment("Purpose of the attempt: generation (answer) / classification / security (security check)"),
		field.String("provider").
			MaxLen(255).
			Optional().
			Nillable().
			Comment("Provider; same rule as chat_llm_requests.selected_provider"),
		field.String("model").
			MaxLen(255).
			Optional().
			Nillable().
			Comment("Model name sent upstream"),
		field.Int("channel_id").
			Optional().
			Nillable().
			Comment("Channel used; logical reference to channels.id"),
		field.String("status").
			MaxLen(32).
			Comment("Attempt result: completed / failed / canceled"),
		field.Int32("http_status").
			Optional().
			Nillable().
			Comment("HTTP status code returned by the upstream; null when the connection failed"),
		field.Int64("input_tokens").
			Optional().
			Nillable().
			Comment("Input tokens for this attempt; null when the upstream reported no usage"),
		field.Int64("output_tokens").
			Optional().
			Nillable().
			Comment("Output tokens for this attempt; null when the upstream reported no usage"),
		field.Int32("queue_ms").
			Optional().
			Nillable().
			Comment("Time spent queued, in milliseconds; reserved"),
		field.Int64("execution_ms").
			Optional().
			Nillable().
			Comment("Execution time of this attempt in milliseconds"),
		field.Int64("time_to_first_token_ms").
			Optional().
			Nillable().
			Comment("Time to the first token of this attempt in milliseconds; null for non-streaming calls"),
		field.JSON("error", json.RawMessage{}).
			Optional().
			SchemaType(chatJSONB).
			Comment("Failure details: code, type, message; null on success"),
		field.JSON("metadata", json.RawMessage{}).
			Optional().
			SchemaType(chatJSONB).
			Comment("Extension data, such as an account or worker identifier returned by the upstream"),
		field.Time("started_at").
			Default(xtime.UTCNow).
			Comment("Start time"),
		field.Time("finished_at").
			Optional().
			Nillable().
			Comment("End time"),
	}
}

func (ChatLLMAttempt) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("llm_request", ChatLLMRequest.Type).
			Ref("attempts").
			Field("llm_request_id").
			Immutable().
			Required().
			Unique(),
	}
}

func (ChatLLMAttempt) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("llm_request_id").
			StorageKey("chat_llm_attempts_by_llm_request_id"),
	}
}

func (ChatLLMAttempt) Annotations() []schema.Annotation {
	return []schema.Annotation{entgql.Skip(entgql.SkipAll)}
}

// Policy applies the shared chat history read scopes; writes are reserved for the system.
func (ChatLLMAttempt) Policy() ent.Policy {
	return chatHistoryPolicy()
}
