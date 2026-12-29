// 职责: 定义 Token 诊断调用大模型的接口、入参、结果和脱敏错误，由 orchestrator 经公司渠道实现。
// 关联文件:
//   internal/server/orchestrator/ai_advisor.go
//   internal/server/biz/ri_ai_client.go
//   internal/server/biz/round_insight.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md
// 注意事项:
//   biz 不能引用 orchestrator，所以接口放在这里，由 fx 注入实现。
//   错误只含短码和 HTTP 状态码，不能包装上游错误，其文本可能带有上游正文或地址。

package biz

import (
	"context"
	"encoding/json"
	"time"

	"github.com/looplj/axonhub/llm"
)

// AIAdvisorCall is one diagnosis request sent through a channel of the company that pays for it.
type AIAdvisorCall struct {
	CompanyID, ChannelID int
	Model, System, User  string
	MaxOutputTokens      int
	Timeout              time.Duration
}

// AIAdvisorReply is the complete text of a successful call.
type AIAdvisorReply struct {
	Content                        string
	PromptTokens, CompletionTokens int
}

// AIAdvisorCaller sends a diagnosis request through the gateway.
type AIAdvisorCaller interface {
	CallAIAdvisor(ctx context.Context, call AIAdvisorCall) (*AIAdvisorReply, error)
}

// NewAIAdvisorCallError reduces a failed call to a short code and an HTTP status. cause is only classified, never kept.
func NewAIAdvisorCallError(status int, cause error) error {
	reason := riAITransportReason(cause)
	if reason != riAIReasonTimeout && status != 0 {
		return &riAICallError{Reason: riAIReasonUpstream, Status: status}
	}

	return &riAICallError{Reason: reason}
}

// NewAIAdvisorInvalidOutputError reports an empty or truncated reply.
func NewAIAdvisorInvalidOutputError() error {
	return &riAICallError{Reason: riAIReasonInvalidOutput}
}

// AIAdvisorResponseFormat is the structured output every diagnosis asks for.
func AIAdvisorResponseFormat() *llm.ResponseFormat {
	return &llm.ResponseFormat{
		Type:       "json_schema",
		JSONSchema: json.RawMessage(`{"name":"advice","strict":true,"schema":` + riAISchemaJSON + `}`),
	}
}

// SetAIAdvisorCaller wires the gateway caller at startup, before any request is served.
func (s *RoundInsightService) SetAIAdvisorCaller(c AIAdvisorCaller) {
	s.aiCaller = c
}
