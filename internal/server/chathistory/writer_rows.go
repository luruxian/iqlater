// 职责: 把事件和 Resolve 的结果转换成 chat_messages、chat_llm_requests、chat_llm_attempts 的写入构造器。
// 关联文件:
//   internal/server/chathistory/writer_apply.go
//   internal/server/chathistory/truncate.go
//   internal/server/chathistory/event.go
//   internal/ent/schema/chat_llm_request.go
//   internal/ent/schema/chat_message.go
// 注意事项:
//   引用列（parent_message_id、input_message_id、output_message_id）遇到 uuid.Nil 一律写 NULL，不写零值 UUID。
//   写库的字符串经过 fitColumn / cleanText，jsonb 经过 cleanJSON（去掉 NUL、非法 UTF-8），哈希不受影响；
//   每个有长度上限的字符串都先经过 fitColumn，超长的客户端值不能让 ent 校验失败、把整条事件送进死信。
//   content 存片段数组（spec 第 10 节）；AttachmentStage 用 attachmentRefPart 就地替换附件片段，
//   这里把带 attachmentIDKey 的片段序列化成 {"type":kind,"attachment_id":...}，不再存原始数据。
//   reasoning、signature、各类 id 不参与哈希，但照常完整存进 content。

package chathistory

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/chatllmattempt"
	"github.com/looplj/axonhub/internal/ent/chatllmrequest"
	"github.com/looplj/axonhub/internal/ent/chatmessage"
	"github.com/looplj/axonhub/internal/ent/migrate"
	"github.com/looplj/axonhub/llm"
)

const (
	// attachmentIDKey and attachmentKindKey mark, in MessageContentPart.TransformerMetadata, a part whose payload
	// was stored as a chat_attachments row.
	attachmentIDKey   = "chat_history_attachment_id"
	attachmentKindKey = "chat_history_attachment_kind"

	routingModeManual   = "manual"
	purposeGeneration   = "generation"
	tokenSourceUpstream = "provider"
)

// attachmentRefPart returns the content part that replaces an attachment part once it is stored as attachment id.
func attachmentRefPart(kind string, id uuid.UUID) llm.MessageContentPart {
	return llm.MessageContentPart{
		Type:                "attachment",
		TransformerMetadata: map[string]any{attachmentIDKey: id.String(), attachmentKindKey: kind},
	}
}

// contentPart is one element of chat_messages.content.
type contentPart struct {
	Type         string          `json:"type"`
	Text         *string         `json:"text,omitempty"`
	AttachmentID string          `json:"attachment_id,omitempty"`
	URL          string          `json:"url,omitempty"`
	Detail       string          `json:"detail,omitempty"`
	MIMEType     string          `json:"mime_type,omitempty"`
	Filename     string          `json:"filename,omitempty"`
	FileID       string          `json:"file_id,omitempty"`
	Format       string          `json:"format,omitempty"`
	Data         string          `json:"data,omitempty"`
	ID           string          `json:"id,omitempty"`
	ToolCallID   string          `json:"tool_call_id,omitempty"`
	Name         string          `json:"name,omitempty"`
	Arguments    string          `json:"arguments,omitempty"`
	Signature    string          `json:"signature,omitempty"`
	Raw          json.RawMessage `json:"raw,omitempty"`
}

// messageContent returns the content parts JSON and the plain text (text parts joined by newlines) of m.
func messageContent(m llm.Message) (json.RawMessage, string, error) {
	parts := []contentPart{}

	str := func(s string) *string { return &s }

	switch {
	case len(m.ReasoningItems) > 0:
		for _, it := range m.ReasoningItems {
			parts = append(parts, contentPart{Type: "reasoning", ID: it.ID, Text: str(it.Content), Signature: it.Signature})
		}
	case m.ReasoningContent != nil || m.Reasoning != nil:
		text := m.ReasoningContent
		if text == nil {
			text = m.Reasoning
		}

		p := contentPart{Type: "reasoning", Text: text}
		if m.ReasoningSignature != nil {
			p.Signature = *m.ReasoningSignature
		}

		parts = append(parts, p)
	}

	if m.RedactedReasoningContent != nil {
		parts = append(parts, contentPart{Type: "reasoning", Data: *m.RedactedReasoningContent})
	}

	toolCallID := ""
	if m.ToolCallID != nil {
		toolCallID = *m.ToolCallID
	}

	textPart := func(s string) contentPart {
		if m.Role == "tool" {
			return contentPart{Type: "tool_result", ToolCallID: toolCallID, Text: str(s)}
		}

		return contentPart{Type: "text", Text: str(s)}
	}

	var texts []string

	if len(m.Content.MultipleContent) > 0 {
		for _, p := range m.Content.MultipleContent {
			cp, err := partContent(p, textPart)
			if err != nil {
				return nil, "", err
			}

			if p.Type == "text" && p.Text != nil && cp.AttachmentID == "" {
				texts = append(texts, *p.Text)
			}

			parts = append(parts, cp)
		}
	} else if m.Content.Content != nil {
		parts = append(parts, textPart(*m.Content.Content))
		texts = append(texts, *m.Content.Content)
	}

	if m.Refusal != "" {
		parts = append(parts, contentPart{Type: "refusal", Text: str(m.Refusal)})
	}

	for _, tc := range m.ToolCalls {
		p := contentPart{Type: "tool_call", ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments}
		if p.Name == "" && tc.ResponseCustomToolCall != nil {
			p.Name, p.Arguments = tc.ResponseCustomToolCall.Name, tc.ResponseCustomToolCall.Input
		}

		parts = append(parts, p)
	}

	for _, r := range m.InlineToolResults {
		raw, err := json.Marshal(r)
		if err != nil {
			return nil, "", fmt.Errorf("%w: marshal inline tool result: %w", errInvalidEvent, err)
		}

		parts = append(parts, contentPart{Type: "tool_result", Raw: raw})
	}

	b, err := json.Marshal(parts)
	if err != nil {
		return nil, "", fmt.Errorf("%w: marshal message content: %w", errInvalidEvent, err)
	}

	return cleanJSON(b), cleanText(strings.Join(texts, "\n")), nil
}

func partContent(p llm.MessageContentPart, textPart func(string) contentPart) (contentPart, error) {
	if id, ok := p.TransformerMetadata[attachmentIDKey].(string); ok && id != "" {
		kind, _ := p.TransformerMetadata[attachmentKindKey].(string)
		return contentPart{Type: kind, AttachmentID: id}, nil
	}

	switch {
	case p.Type == "text":
		s := ""
		if p.Text != nil {
			s = *p.Text
		}

		return textPart(s), nil
	case p.ImageURL != nil:
		cp := contentPart{Type: "image", URL: p.ImageURL.URL, MIMEType: p.ImageURL.MIMEType}
		if p.ImageURL.Detail != nil {
			cp.Detail = *p.ImageURL.Detail
		}

		return cp, nil
	case p.VideoURL != nil:
		return contentPart{Type: "video", URL: p.VideoURL.URL, MIMEType: p.VideoURL.MIMEType}, nil
	case p.Document != nil:
		d := p.Document
		return contentPart{Type: "file", URL: d.URL, FileID: d.FileID, Filename: d.Filename, MIMEType: d.MIMEType}, nil
	case p.InputAudio != nil:
		a := p.InputAudio
		return contentPart{Type: "audio", Data: a.Data, URL: a.URL, Format: a.Format, MIMEType: a.MIMEType}, nil
	default:
		raw, err := json.Marshal(p)
		if err != nil {
			return contentPart{}, fmt.Errorf("%w: marshal content part: %w", errInvalidEvent, err)
		}

		return contentPart{Type: p.Type, Raw: raw}, nil
	}
}

// messageCreate builds the insert of row with the given sequence and creation time and returns it with the content
// it writes. output marks this call's answer, which carries the call ID, model and finish reason.
func messageCreate(tx *ent.Tx, ev *Event, row *MessageRow, seq int32, at time.Time, output bool) (*ent.ChatMessageCreate, []byte, error) {
	if row.ID == uuid.Nil || row.ConversationID == uuid.Nil {
		return nil, nil, fmt.Errorf("%w: message without id or conversation", errInvalidEvent)
	}

	content, text, err := messageContent(row.Msg)
	if err != nil {
		return nil, nil, err
	}

	t := migrate.ChatMessagesTable
	c := tx.ChatMessage.Create().
		SetID(row.ID).
		SetSchemaVersion(1).
		SetConversationID(row.ConversationID).
		SetProjectID(ev.ProjectID).
		SetSequence(seq).
		SetNillableParentMessageID(nilIfZero(row.ParentID)).
		SetRole(fitColumn(t, chatmessage.FieldRole, row.Msg.Role)).
		SetContent(content).
		SetContentText(text).
		SetContentHash(row.ContentHash).
		SetPrefixHash(row.PrefixHash).
		SetStatus(fitColumn(t, chatmessage.FieldStatus, orDefault(row.Status, MessageStatusCompleted))).
		SetCreatedAt(at).
		SetUpdatedAt(at)

	if row.ClientHistory {
		c.SetMetadata(json.RawMessage(`{"source":"client_history"}`))
	}

	if output {
		c.SetLlmRequestID(ev.LLMRequestID)
		setOpt(c.SetFinishReason, fitColumn(t, chatmessage.FieldFinishReason, ev.FinishReason))
		setOpt(c.SetModelProvider, fitColumn(t, chatmessage.FieldModelProvider, ev.SelectedProvider))
		setOpt(c.SetModelName, fitColumn(t, chatmessage.FieldModelName, modelName(ev)))
	}

	return c, content, nil
}

// modelName is the model sent upstream without the provider prefix ("sub2api-openai/gpt-x" -> "gpt-x").
func modelName(ev *Event) string {
	if p := ev.SelectedProvider; p != "" && strings.HasPrefix(ev.SelectedModel, p+"/") {
		return ev.SelectedModel[len(p)+1:]
	}

	return ev.SelectedModel
}

// requestMetadata holds the match-quality flags written to chat_llm_requests.metadata when true or non-zero.
type requestMetadata struct {
	HistoryRewritten      bool `json:"history_rewritten,omitempty"`
	ParentInferred        bool `json:"parent_inferred,omitempty"`
	Anchored              bool `json:"anchored,omitempty"`
	UnmatchedContextCount int  `json:"unmatched_context_count,omitempty"`
	HistoryIncomplete     bool `json:"history_incomplete,omitempty"`
}

// requestCreate builds the chat_llm_requests insert. res must already carry remapped IDs; outputID is nil when the
// event has no answer.
func requestCreate(tx *ent.Tx, ev *Event, res *Resolution, outputID *uuid.UUID, currency string) (*ent.ChatLLMRequestCreate, error) {
	if res.ConversationID == uuid.Nil {
		return nil, fmt.Errorf("%w: llm request without conversation", errInvalidEvent)
	}

	contextIDs := make([]uuid.UUID, 0, len(res.ContextMessageIDs))
	for _, id := range res.ContextMessageIDs {
		if id != uuid.Nil {
			contextIDs = append(contextIDs, id)
		}
	}

	t := migrate.ChatLlmRequestsTable
	c := tx.ChatLLMRequest.Create().
		SetID(ev.LLMRequestID).
		SetSchemaVersion(1).
		SetProjectID(ev.ProjectID).
		SetUserID(ev.UserID).
		SetNillableAPIKeyID(ev.APIKeyID).
		SetConversationID(res.ConversationID).
		SetNillableRequestID(ev.RequestID).
		SetNillableInputMessageID(nilIfZero(&res.InputMessageID)).
		SetNillableOutputMessageID(nilIfZero(outputID)).
		SetContextMessageIds(contextIDs).
		SetSource(fitColumn(t, chatllmrequest.FieldSource, orDefault(ev.Source, "api"))).
		SetRoutingMode(routingModeManual).
		SetStream(ev.Stream).
		SetNillableChannelID(ev.ChannelID).
		SetFallbackUsed(len(ev.Attempts) > 1).
		SetAttemptCount(int32(len(ev.Attempts))).
		SetCacheHit(false).
		SetCostIsEstimated(false).
		SetStatus(fitColumn(t, chatllmrequest.FieldStatus, orDefault(ev.Status, "completed"))).
		SetStartedAt(orNow(ev.StartedAt))

	c.SetNillableTimeToFirstTokenMs(ev.FirstTokenMs)

	setOpt(c.SetTraceID, fitColumn(t, chatllmrequest.FieldTraceID, ev.TraceID))
	setOpt(c.SetAPIFormat, fitColumn(t, chatllmrequest.FieldAPIFormat, ev.APIFormat))
	setOpt(c.SetRequestedModel, fitColumn(t, chatllmrequest.FieldRequestedModel, ev.RequestedModel))
	setOpt(c.SetSelectedProvider, fitColumn(t, chatllmrequest.FieldSelectedProvider, ev.SelectedProvider))
	setOpt(c.SetSelectedModel, fitColumn(t, chatllmrequest.FieldSelectedModel, ev.SelectedModel))
	setOpt(c.SetChannelType, fitColumn(t, chatllmrequest.FieldChannelType, ev.ChannelType))
	setOpt(c.SetFinishReason, fitColumn(t, chatllmrequest.FieldFinishReason, ev.FinishReason))
	setOpt(c.SetPricingVersion, fitColumn(t, chatllmrequest.FieldPricingVersion, ev.PricingVersion))
	setOpt(c.SetCurrency, fitColumn(t, chatllmrequest.FieldCurrency, currency))

	if len(ev.Parameters) > 0 && json.Valid(ev.Parameters) {
		c.SetParameters(cleanJSON(ev.Parameters))
	}

	if ev.HTTPStatus != 0 {
		c.SetHTTPStatus(int32(ev.HTTPStatus))
	}

	if u := ev.Usage; u != nil {
		c.SetInputTokens(u.PromptTokens).
			SetOutputTokens(u.CompletionTokens).
			SetTotalTokens(u.TotalTokens).
			SetTokenCountSource(tokenSourceUpstream)

		if d := u.PromptTokensDetails; d != nil {
			c.SetCachedInputTokens(d.CachedTokens)

			write := d.WriteCachedTokens
			if write == 0 {
				write = d.WriteCached5MinTokens + d.WriteCached1HourTokens
			}

			c.SetCacheWriteTokens(write)
		}

		if d := u.CompletionTokensDetails; d != nil {
			c.SetReasoningTokens(d.ReasoningTokens)
		}
	}

	if ev.ProviderCost != nil {
		c.SetProviderCost(*ev.ProviderCost).SetTotalCost(*ev.ProviderCost)
	}

	if !ev.FinishedAt.IsZero() {
		c.SetFinishedAt(ev.FinishedAt)

		if !ev.StartedAt.IsZero() && !ev.FinishedAt.Before(ev.StartedAt) {
			total := ev.FinishedAt.Sub(ev.StartedAt).Milliseconds()
			c.SetTotalLatencyMs(total)

			if tps, ok := outputTokensPerSecond(ev, total); ok {
				c.SetOutputTokensPerSecond(tps)
			}
		}
	}

	if ev.Error != nil {
		b, err := json.Marshal(ev.Error)
		if err != nil {
			return nil, fmt.Errorf("%w: marshal request error: %w", errInvalidEvent, err)
		}

		c.SetError(cleanJSON(b))
	}

	md := requestMetadata{
		HistoryRewritten:      res.HistoryRewritten,
		ParentInferred:        res.ParentInferred,
		Anchored:              res.Anchored,
		UnmatchedContextCount: res.UnmatchedContextCount,
		HistoryIncomplete:     res.HistoryIncomplete,
	}
	if md != (requestMetadata{}) {
		b, err := json.Marshal(md)
		if err != nil {
			return nil, fmt.Errorf("%w: marshal request metadata: %w", errInvalidEvent, err)
		}

		c.SetMetadata(b)
	}

	return c, nil
}

// outputTokensPerSecond divides output tokens by the generation time: total latency minus time to first token when
// known.
func outputTokensPerSecond(ev *Event, totalMs int64) (float64, bool) {
	if ev.Usage == nil || ev.Usage.CompletionTokens <= 0 {
		return 0, false
	}

	gen := totalMs
	if ev.FirstTokenMs != nil && *ev.FirstTokenMs < totalMs {
		gen = totalMs - *ev.FirstTokenMs
	}

	if gen <= 0 {
		return 0, false
	}

	return float64(ev.Usage.CompletionTokens) / (float64(gen) / 1000), true
}

// attemptCreate builds the chat_llm_attempts insert of a.
func attemptCreate(tx *ent.Tx, ev *Event, a *Attempt) (*ent.ChatLLMAttemptCreate, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return nil, fmt.Errorf("new attempt id: %w", err)
	}

	t := migrate.ChatLlmAttemptsTable
	started := a.StartedAt
	if started.IsZero() {
		started = orNow(ev.StartedAt)
	}

	c := tx.ChatLLMAttempt.Create().
		SetID(id).
		SetLlmRequestID(ev.LLMRequestID).
		SetProjectID(ev.ProjectID).
		SetNillableExecutionID(a.ExecutionID).
		SetAttemptNumber(int32(a.Number)).
		SetPurpose(purposeGeneration).
		SetNillableChannelID(a.ChannelID).
		SetStatus(fitColumn(t, chatllmattempt.FieldStatus, orDefault(a.Status, "failed"))).
		SetNillableInputTokens(a.InputTokens).
		SetNillableOutputTokens(a.OutputTokens).
		SetNillableTimeToFirstTokenMs(a.FirstTokenMs).
		SetStartedAt(started)

	setOpt(c.SetProvider, fitColumn(t, chatllmattempt.FieldProvider, a.Provider))
	setOpt(c.SetModel, fitColumn(t, chatllmattempt.FieldModel, a.Model))

	if a.HTTPStatus != nil {
		c.SetHTTPStatus(int32(*a.HTTPStatus))
	}

	if a.ExecutionMs != 0 {
		c.SetExecutionMs(a.ExecutionMs)
	}

	if !a.FinishedAt.IsZero() {
		c.SetFinishedAt(a.FinishedAt)
	}

	if a.Error != nil {
		b, err := json.Marshal(a.Error)
		if err != nil {
			return nil, fmt.Errorf("%w: marshal attempt error: %w", errInvalidEvent, err)
		}

		c.SetError(cleanJSON(b))
	}

	return c, nil
}

// nilIfZero returns nil for a nil pointer or uuid.Nil, so reference columns get NULL instead of the zero UUID.
func nilIfZero(id *uuid.UUID) *uuid.UUID {
	if id == nil || *id == uuid.Nil {
		return nil
	}

	return id
}

// setOpt calls set when v is not empty, leaving optional columns NULL otherwise.
func setOpt[T any](set func(string) T, v string) {
	if v != "" {
		set(v)
	}
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}

	return v
}

func orNow(t time.Time) time.Time {
	if t.IsZero() {
		return time.Now().UTC()
	}

	return t
}
