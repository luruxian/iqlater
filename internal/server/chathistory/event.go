// 职责: 定义聊天履历事件（溢出文件和归档的持久化格式）及其大小估算、分片键。
// 关联文件:
//
//	llm/model.go
//	internal/server/chathistory/collector.go
//
// 遵循的 Rules:
//
//	.agents/rules/cache-compat.md
//
// 注意事项:
//
//	Event 会被序列化到磁盘，JSON tag 发布后只能新增、不能改名或删除；可选字段一律 omitempty。
package chathistory

import (
	"encoding/json"
	"hash/fnv"
	"time"

	"github.com/google/uuid"

	"github.com/looplj/axonhub/llm"
)

const (
	// EventVersion 是当前事件格式版本。
	EventVersion = 1

	StagePreUpstream = "pre_upstream"
	StageUpstream    = "upstream"

	OutputCompleted  = "completed"
	OutputIncomplete = "incomplete"
	OutputFailed     = "failed"
	OutputCanceled   = "canceled"
)

// EventError 描述一次失败。Stage 为 pre_upstream 或 upstream。
type EventError struct {
	Stage   string `json:"stage,omitempty"`
	Code    string `json:"code,omitempty"`
	Type    string `json:"type,omitempty"`
	Message string `json:"message,omitempty"`
}

// Attempt 是一次上游执行。
type Attempt struct {
	Number       int         `json:"number"`
	ExecutionID  *int        `json:"execution_id,omitempty"`
	Provider     string      `json:"provider,omitempty"`
	Model        string      `json:"model,omitempty"`
	ChannelID    *int        `json:"channel_id,omitempty"`
	Status       string      `json:"status,omitempty"`
	HTTPStatus   *int        `json:"http_status,omitempty"`
	InputTokens  *int64      `json:"input_tokens,omitempty"`
	OutputTokens *int64      `json:"output_tokens,omitempty"`
	ExecutionMs  int64       `json:"execution_ms,omitempty"`
	FirstTokenMs *int64      `json:"first_token_ms,omitempty"`
	Error        *EventError `json:"error,omitempty"`
	StartedAt    time.Time   `json:"started_at"`
	FinishedAt   time.Time   `json:"finished_at"`
}

// Event 是一次请求产生的完整履历事件。
type Event struct {
	Version         int       `json:"v"`
	LLMRequestID    uuid.UUID `json:"llm_request_id"`
	OutputMessageID uuid.UUID `json:"output_message_id"`

	CompanyID  int    `json:"company_id"`
	ProjectID  int    `json:"project_id"`
	UserID     int    `json:"user_id"`
	APIKeyID   *int   `json:"api_key_id,omitempty"`
	EndUserID  string `json:"end_user_id,omitempty"`
	ExternalID string `json:"external_id,omitempty"`
	TraceID    string `json:"trace_id,omitempty"`

	Source         string          `json:"source,omitempty"`
	APIFormat      string          `json:"api_format,omitempty"`
	RequestedModel string          `json:"requested_model,omitempty"`
	Stream         bool            `json:"stream,omitempty"`
	Parameters     json.RawMessage `json:"parameters,omitempty"`

	Messages []llm.Message `json:"messages,omitempty"`
	// HistoryIncomplete marks a continuation (e.g. Responses previous_response_id)
	// whose earlier turns could not be restored: Messages hold only the new input.
	HistoryIncomplete bool `json:"history_incomplete,omitempty"`

	Output       *llm.Message `json:"output,omitempty"`
	OutputStatus string       `json:"output_status,omitempty"`
	FinishReason string       `json:"finish_reason,omitempty"`

	Status     string      `json:"status,omitempty"`
	HTTPStatus int         `json:"http_status,omitempty"`
	Error      *EventError `json:"error,omitempty"`

	RequestID        *int   `json:"request_id,omitempty"`
	ChannelID        *int   `json:"channel_id,omitempty"`
	ChannelType      string `json:"channel_type,omitempty"`
	SelectedProvider string `json:"selected_provider,omitempty"`
	SelectedModel    string `json:"selected_model,omitempty"`

	Attempts []Attempt `json:"attempts,omitempty"`

	Usage          *llm.Usage `json:"usage,omitempty"`
	ProviderCost   *float64   `json:"provider_cost,omitempty"`
	PricingVersion string     `json:"pricing_version,omitempty"`

	Platform           string `json:"platform,omitempty"`
	Application        string `json:"application,omitempty"`
	ApplicationVersion string `json:"application_version,omitempty"`
	UserAgent          string `json:"user_agent,omitempty"`

	StartedAt    time.Time `json:"started_at"`
	FinishedAt   time.Time `json:"finished_at"`
	FirstTokenMs *int64    `json:"first_token_ms,omitempty"`
}

// ApproxBytes 估算事件内存占用：消息和回答里所有字符串长度之和加 1024，不做序列化。
func (e *Event) ApproxBytes() int64 {
	if e == nil {
		return 0
	}

	n := int64(1024)
	for i := range e.Messages {
		n += messageBytes(&e.Messages[i])
	}

	if e.Output != nil {
		n += messageBytes(e.Output)
	}

	n += int64(len(e.Parameters))

	return n
}

func messageBytes(m *llm.Message) int64 {
	if m == nil {
		return 0
	}

	n := int64(len(m.Role) + len(m.Refusal))
	if m.Content.Content != nil {
		n += int64(len(*m.Content.Content))
	}

	for i := range m.Content.MultipleContent {
		p := &m.Content.MultipleContent[i]
		if p.Text != nil {
			n += int64(len(*p.Text))
		}

		if p.ImageURL != nil {
			n += int64(len(p.ImageURL.URL))
		}

		if p.VideoURL != nil {
			n += int64(len(p.VideoURL.URL))
		}

		if p.Document != nil {
			n += int64(len(p.Document.URL))
		}

		if p.InputAudio != nil {
			n += int64(len(p.InputAudio.Data))
		}
	}

	for i := range m.ToolCalls {
		n += int64(len(m.ToolCalls[i].Function.Name) + len(m.ToolCalls[i].Function.Arguments))
	}

	if m.ReasoningContent != nil {
		n += int64(len(*m.ReasoningContent))
	}

	if m.Reasoning != nil {
		n += int64(len(*m.Reasoning))
	}

	for i := range m.ReasoningItems {
		n += int64(len(m.ReasoningItems[i].Content))
	}

	return n
}

// ShardKey 返回 FNV-1a(project_id, user_id)，同一用户的事件落到同一个 worker。
func (e *Event) ShardKey() uint64 {
	h := fnv.New64a()

	var buf [16]byte
	putUint64(buf[:8], uint64(e.ProjectID))
	putUint64(buf[8:], uint64(e.UserID))
	_, _ = h.Write(buf[:])

	return h.Sum64()
}

func putUint64(b []byte, v uint64) {
	for i := 0; i < 8; i++ {
		b[i] = byte(v >> (8 * i))
	}
}
