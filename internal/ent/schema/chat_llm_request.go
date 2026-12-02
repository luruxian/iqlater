// 职责: 定义聊天履历的 LLM 调用表 chat_llm_requests：一次调用的输入设置、路由、用量、成本、性能、结果和训练状态。
// 关联文件:
//   internal/ent/schema/chat_conversation.go
//   internal/ent/schema/chat_message.go
//   internal/ent/schema/chat_llm_attempt.go
//   internal/ent/schema/chat_classification.go
// 遵循的 Rules:
//   .agents/rules/database-schema.md
//   .agents/rules/database-indexes.md
// 注意事项:
//   主键用 UUIDv7 是规范的例外，原因见 chat_conversation.go。
//   成本列在 PostgreSQL 上是 numeric（field.Float + SchemaType），不沿用其他表的 float8。
//   与 chat_messages、chat_classifications 之间各有两条方向相反的关系，edge 名字必须区分：
//   input_message / output_message、classifications（按 llm_request_id）/ classification（按 classification_id）。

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

// ChatLLMRequest is one LLM call recorded in chat history; UUIDv7 primary key, see ChatConversation.
type ChatLLMRequest struct {
	ent.Schema
}

func (ChatLLMRequest) Mixin() []ent.Mixin {
	return []ent.Mixin{
		TimeMixin{},
		schematype.SoftDeleteMixin{},
		schematype.ProjectOwnedCompanyMixin{AlsoOwnedBy: []schematype.OwnerRef{schematype.OwnedByUser}},
	}
}

func chatCostField(name, comment string) ent.Field {
	return field.Float(name).Optional().Nillable().SchemaType(chatNumeric).Comment(comment)
}

func (ChatLLMRequest) Fields() []ent.Field {
	return []ent.Field{
		chatIDField("LLM call ID, UUIDv7, returned in the AH-Chat-Request-Id header"),
		chatSchemaVersionField(),
		field.Int("project_id").
			Immutable().
			Comment("Owning department; references projects.id"),
		field.Int("user_id").
			Immutable().
			Comment("Requesting user, required; references users.id; same rule as chat_conversations.user_id"),
		field.Int("api_key_id").
			Optional().
			Nillable().
			Immutable().
			Comment("API key used; logical reference to api_keys.id; null for Playground"),
		field.UUID("conversation_id", uuid.UUID{}).
			Immutable().
			Comment("Owning conversation; references chat_conversations.id"),
		field.Int("request_id").
			Optional().
			Nillable().
			Comment("Original gateway request; logical reference to requests.id; kept even after the original row is cleaned up; null when the call failed before persist-request"),
		field.String("trace_id").
			MaxLen(255).
			Optional().
			Nillable().
			Comment("Trace ID resolved by the gateway for this request (traces.trace_id: explicit AH-Trace-Id header or recognized client session); null when there is no trace. Only user traces appear here, because auxiliary requests are not recorded"),
		field.UUID("input_message_id", uuid.UUID{}).
			Optional().
			Nillable().
			Comment("Last input message of this call, usually the user question; null when the request carried no input message"),
		field.UUID("output_message_id", uuid.UUID{}).
			Optional().
			Nillable().
			Comment("Model answer produced by this call; null when the call failed"),
		field.JSON("context_message_ids", []uuid.UUID{}).
			Optional().
			SchemaType(chatJSONB).
			Comment("IDs of every message actually sent to the model, in order"),
		field.String("source").
			MaxLen(32).
			Comment("Traffic source: api (customer application) / playground (our UI)"),
		field.String("api_format").
			MaxLen(64).
			Optional().
			Nillable().
			Comment("Inbound request format, such as openai/chat_completions, anthropic/messages, openai/responses"),
		field.String("requested_model").
			MaxLen(255).
			Optional().
			Nillable().
			Comment("Model name requested by the client; auto means automatic routing"),
		field.String("routing_mode").
			MaxLen(32).
			Optional().
			Nillable().
			Comment("Routing mode of this call: automatic / manual"),
		field.Bool("stream").
			Default(false).
			Comment("Whether the request is streaming"),
		field.JSON("parameters", json.RawMessage{}).
			Optional().
			SchemaType(chatJSONB).
			Comment("Generation parameters: temperature, max_tokens, top_p, tool names, and so on"),
		field.String("system_prompt_version").
			MaxLen(64).
			Optional().
			Nillable().
			Comment("System prompt version used; reserved"),
		field.UUID("classification_id", uuid.UUID{}).
			Optional().
			Nillable().
			Comment("Classification actually used for online routing; references chat_classifications.id; null when not classified"),
		field.String("security_policy_version").
			MaxLen(64).
			Optional().
			Nillable().
			Comment("Security check policy version; reserved"),
		field.String("security_decision").
			MaxLen(32).
			Optional().
			Nillable().
			Comment("Security check result: allow / block / modify; reserved"),
		field.JSON("security_flags", json.RawMessage{}).
			Optional().
			SchemaType(chatJSONB).
			Comment("Security check details: prompt_injection_detected, pii_detected, sensitive_data_detected, input_modified; reserved"),
		field.Int32("security_check_ms").
			Optional().
			Nillable().
			Comment("Security check duration in milliseconds; reserved"),
		field.String("routing_strategy").
			MaxLen(64).
			Optional().
			Nillable().
			Comment("Routing strategy, such as cost_optimized; reserved"),
		field.String("routing_strategy_version").
			MaxLen(64).
			Optional().
			Nillable().
			Comment("Routing strategy version; reserved"),
		field.String("routing_reason_code").
			MaxLen(64).
			Optional().
			Nillable().
			Comment("Routing reason code, such as LOW_COMPLEXITY; reserved"),
		field.Text("routing_reason").
			Optional().
			Nillable().
			Comment("Routing reason in words; reserved"),
		field.JSON("candidate_models", json.RawMessage{}).
			Optional().
			SchemaType(chatJSONB).
			Comment("Candidate models, each with provider, model, and score; reserved"),
		field.Int32("routing_ms").
			Optional().
			Nillable().
			Comment("Routing decision duration in milliseconds; reserved"),
		field.String("selected_provider").
			MaxLen(255).
			Optional().
			Nillable().
			Comment("Provider actually used: the model name prefix (such as sub2api-openai), or the channel type when there is no prefix"),
		field.String("selected_model").
			MaxLen(255).
			Optional().
			Nillable().
			Comment("Model name actually sent upstream"),
		field.Int("channel_id").
			Optional().
			Nillable().
			Comment("Channel that finally served the request (such as magpie); logical reference to channels.id"),
		field.String("channel_type").
			MaxLen(64).
			Optional().
			Nillable().
			Comment("Channel type, such as openai, anthropic, openai_responses"),
		field.Bool("fallback_used").
			Default(false).
			Comment("Whether a channel switch or retry happened"),
		field.Int32("attempt_count").
			Default(0).
			Comment("Number of upstream attempts made by axonhub; account switching inside magpie is not counted; 0 means the request never reached an upstream"),
		field.Bool("cache_hit").
			Default(false).
			Comment("Whether the response came from a cache; reserved, currently always false"),
		field.Int64("input_tokens").
			Optional().
			Nillable().
			Comment("Input tokens, as reported by the upstream"),
		field.Int64("output_tokens").
			Optional().
			Nillable().
			Comment("Output tokens"),
		field.Int64("total_tokens").
			Optional().
			Nillable().
			Comment("Total tokens"),
		field.Int64("cached_input_tokens").
			Optional().
			Nillable().
			Comment("Input tokens served from the prompt cache"),
		field.Int64("cache_write_tokens").
			Optional().
			Nillable().
			Comment("Input tokens written to the prompt cache"),
		field.Int64("reasoning_tokens").
			Optional().
			Nillable().
			Comment("Reasoning tokens; null when the upstream does not report them"),
		field.String("token_count_source").
			MaxLen(32).
			Optional().
			Nillable().
			Comment("Where token counts came from: provider (reported by the upstream) / estimated (counted locally)"),
		field.String("currency").
			MaxLen(3).
			Optional().
			Nillable().
			Comment("Currency as an ISO 4217 code, taken from the system currency setting"),
		chatCostField("provider_cost", "Upstream cost, from usage_logs.total_cost"),
		chatCostField("classifier_cost", "Classifier call cost; reserved"),
		chatCostField("infrastructure_cost", "Allocated infrastructure cost; reserved"),
		chatCostField("total_cost", "Total cost, the sum of the three costs above"),
		chatCostField("customer_charge", "Amount charged to the customer; reserved"),
		chatCostField("baseline_estimated_cost", "Estimated cost had the baseline model been used, for computing savings; reserved"),
		chatCostField("estimated_savings", "Estimated savings, baseline cost minus total cost; reserved"),
		field.String("pricing_version").
			MaxLen(255).
			Optional().
			Nillable().
			Comment("Price version used for costing, from usage_logs.cost_price_reference_id"),
		field.Bool("cost_is_estimated").
			Default(false).
			Comment("Whether the cost is an estimate"),
		field.Int32("queue_ms").
			Optional().
			Nillable().
			Comment("Time spent queued before going upstream, in milliseconds; reserved"),
		field.Int64("time_to_first_token_ms").
			Optional().
			Nillable().
			Comment("Time to the first token in milliseconds; null for non-streaming calls"),
		field.Int64("total_latency_ms").
			Optional().
			Nillable().
			Comment("Total time from request arrival to the end of the response, in milliseconds"),
		field.Float("output_tokens_per_second").
			Optional().
			Nillable().
			Comment("Output speed: output tokens divided by generation time"),
		field.String("status").
			MaxLen(32).
			Comment("Call result: completed / failed / canceled"),
		field.Int32("http_status").
			Optional().
			Nillable().
			Comment("HTTP status code returned to the client"),
		field.String("finish_reason").
			MaxLen(64).
			Optional().
			Nillable().
			Comment("Why the answer ended; same as the output message finish_reason"),
		field.JSON("error", json.RawMessage{}).
			Optional().
			SchemaType(chatJSONB).
			Comment("Error details: stage (pre_upstream / upstream), code, type, message; null on success"),
		field.Bool("training_eligible").
			Default(false).
			Comment("Whether this call can be used as a training sample; defaults to false"),
		field.String("training_review_status").
			MaxLen(32).
			Default("pending").
			Comment("Training sample review status: pending / approved / rejected"),
		field.JSON("metadata", json.RawMessage{}).
			Optional().
			SchemaType(chatJSONB).
			Comment("Extension data"),
		field.Time("started_at").
			Default(xtime.UTCNow).
			Comment("Time the request arrived"),
		field.Time("finished_at").
			Optional().
			Nillable().
			Comment("Time the response ended"),
	}
}

func (ChatLLMRequest) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("project", Project.Type).
			Ref("chat_llm_requests").
			Field("project_id").
			Immutable().
			Required().
			Unique(),
		edge.From("user", User.Type).
			Ref("chat_llm_requests").
			Field("user_id").
			Immutable().
			Required().
			Unique(),
		edge.From("conversation", ChatConversation.Type).
			Ref("llm_requests").
			Field("conversation_id").
			Immutable().
			Required().
			Unique(),
		edge.From("input_message", ChatMessage.Type).
			Ref("input_llm_requests").
			Field("input_message_id").
			Unique(),
		edge.From("output_message", ChatMessage.Type).
			Ref("output_llm_requests").
			Field("output_message_id").
			Unique(),
		edge.From("classification", ChatClassification.Type).
			Ref("selected_by_llm_requests").
			Field("classification_id").
			Unique(),
		edge.To("attempts", ChatLLMAttempt.Type),
		edge.To("classifications", ChatClassification.Type),
	}
}

func (ChatLLMRequest) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("project_id", "started_at").
			StorageKey("chat_llm_requests_by_project_started_at"),
		index.Fields("conversation_id").
			StorageKey("chat_llm_requests_by_conversation_id"),
		index.Fields("request_id").
			StorageKey("chat_llm_requests_by_request_id"),
	}
}

func (ChatLLMRequest) Annotations() []schema.Annotation {
	return []schema.Annotation{entgql.Skip(entgql.SkipAll)}
}

// Policy applies the shared chat history read scopes; writes are reserved for the system.
func (ChatLLMRequest) Policy() ent.Policy {
	return chatHistoryPolicy()
}
