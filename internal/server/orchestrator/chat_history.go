// 职责: 在 orchestrator 请求流程里启动聊天履历收集器，并在各执行和请求出口记录尝试、完成事件。
// 关联文件:
//
//	internal/server/chathistory/collector.go
//	internal/server/orchestrator/orchestrator.go
//	internal/server/orchestrator/inbound.go
//	internal/server/orchestrator/request_execution.go
//	internal/server/biz/request_identity_cache.go
//	internal/contexts/thread.go
//
// 遵循的 Rules:
//
//	.agents/rules/logging.md
//
// 注意事项:
//
//	所有入口都 recover 并只记日志，采集失败不能影响请求；日志里不能出现消息内容。
//	start-chat-history 必须是中间件链的第一个（在全局中间件和请求阶段插件之前），否则插件、额度、模型权限、选渠道拒绝的请求不会产生事件。
//	Responses 续接（previous_response_id）只读取 continuation 和会话存储来重建完整历史，不能改动 continuation 的状态或保留预算；找不到上一轮时标记 HistoryIncomplete。
//	同一次执行可能从多个出口收尾（OnOutboundRawError 后 Process 错误分支再收尾一次），按执行 ID 去重，先到者生效。
//	开场哈希派生的 Thread（contexts.IsThreadFromOpening）不写入 ExternalID：开场相同的对话会撞进同一个 Thread，履历必须继续靠内容比对归组。
package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/tidwall/gjson"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/log"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/internal/server/chathistory"
	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
	"github.com/looplj/axonhub/llm/pipeline"
	"github.com/looplj/axonhub/llm/transformer"
	"github.com/looplj/axonhub/llm/transformer/shared"
)

const (
	chatHistorySourceAPI        = "api"
	chatHistorySourcePlayground = "playground"
	chatHistoryPlatformAPI      = "api"
	chatHistoryPlatformWeb      = "web"

	chatHistoryStatusCompleted = "completed"
	chatHistoryStatusFailed    = "failed"
	chatHistoryStatusCanceled  = "canceled"

	headerEndUserID     = "AH-End-User-Id"
	headerClientApp     = "AH-Client-App"
	headerClientVersion = "AH-Client-Version"
)

// chatHistoryAttempts deduplicates execution finalizations for one request.
type chatHistoryAttempts struct {
	mu   sync.Mutex
	seen map[int]struct{}
}

// claim returns the 1-based attempt number, or 0 when executionID was already recorded.
func (a *chatHistoryAttempts) claim(executionID int) int {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.seen == nil {
		a.seen = make(map[int]struct{})
	}
	if _, ok := a.seen[executionID]; ok {
		return 0
	}
	a.seen[executionID] = struct{}{}

	return len(a.seen)
}

type startChatHistoryMiddleware struct {
	pipeline.DummyMiddleware

	state   *PersistenceState
	inbound transformer.Inbound
	sink    chathistory.Sink
}

// startChatHistory starts the collector after inbound transformation. It is the first
// middleware so request-stage plugin rejections are recorded too. inbound is the
// unwrapped client-format transformer used to rebuild Responses continuation history.
// It never fails the request.
func startChatHistory(state *PersistenceState, inbound transformer.Inbound, sink chathistory.Sink) pipeline.Middleware {
	return &startChatHistoryMiddleware{state: state, inbound: inbound, sink: sink}
}

func (m *startChatHistoryMiddleware) Name() string {
	return "start-chat-history"
}

// OnInboundLlmRequest always passes llmRequest through unchanged; collection
// failures, including panics, are contained in start.
func (m *startChatHistoryMiddleware) OnInboundLlmRequest(ctx context.Context, llmRequest *llm.Request) (*llm.Request, error) {
	m.start(ctx, llmRequest)

	return llmRequest, nil
}

func (m *startChatHistoryMiddleware) start(ctx context.Context, llmRequest *llm.Request) {
	defer func() {
		if r := recover(); r != nil {
			log.Error(ctx, "chat history start panicked", log.Any("panic", r))
		}
	}()

	if m.sink == nil || llmRequest == nil || m.state == nil || m.state.ChatHistory != nil {
		return
	}
	if llmRequest.RequestType != "" && llmRequest.RequestType != llm.RequestTypeChat {
		return
	}
	if tr, ok := contexts.GetTrace(ctx); ok && tr.Kind == trace.KindAuxiliary {
		return
	}

	ev := m.buildEvent(ctx, llmRequest)
	if ev == nil {
		return
	}

	m.state.ChatHistory = chathistory.NewCollector(m.sink, ev)
}

func (m *startChatHistoryMiddleware) buildEvent(ctx context.Context, llmRequest *llm.Request) *chathistory.Event {
	state := m.state
	ev := &chathistory.Event{StartedAt: time.Now()}

	if apiKey := state.APIKey; apiKey != nil {
		ev.UserID = apiKey.UserID
		ev.ProjectID = apiKey.ProjectID
		ev.APIKeyID = &apiKey.ID
		ev.Source = chatHistorySourceAPI
		ev.Platform = chatHistoryPlatformAPI
	} else {
		if user, ok := contexts.GetUser(ctx); ok && user != nil {
			ev.UserID = user.ID
		}
		ev.Source = chatHistorySourcePlayground
		ev.Platform = chatHistoryPlatformWeb
	}

	if projectID, ok := contexts.GetProjectID(ctx); ok && projectID != 0 {
		ev.ProjectID = projectID
	}

	if ev.UserID == 0 {
		log.Warn(ctx, "chat history skipped request without user", log.Int("project_id", ev.ProjectID))
		return nil
	}

	companyID, ok := contexts.GetCompanyID(ctx)
	if !ok || companyID == 0 {
		companyID = projectCompanyID(ctx, ev.ProjectID)
	}
	if companyID == 0 {
		log.Warn(ctx, "chat history skipped request without company", log.Int("project_id", ev.ProjectID), log.Int("user_id", ev.UserID))
		return nil
	}
	ev.CompanyID = companyID

	if thread, ok := contexts.GetThread(ctx); ok && thread != nil && !contexts.IsThreadFromOpening(ctx) {
		ev.ExternalID = thread.ThreadID
	}
	if tr, ok := contexts.GetTrace(ctx); ok && tr != nil {
		ev.TraceID = tr.TraceID
	}

	var headers http.Header
	if llmRequest.RawRequest != nil {
		headers = llmRequest.RawRequest.Headers
	} else if state.RawRequest != nil {
		headers = state.RawRequest.Headers
	}

	if llmRequest.User != nil && *llmRequest.User != "" {
		ev.EndUserID = *llmRequest.User
	} else {
		ev.EndUserID = headers.Get(headerEndUserID)
	}
	ev.Application = headers.Get(headerClientApp)
	ev.ApplicationVersion = headers.Get(headerClientVersion)
	ev.UserAgent = headers.Get("User-Agent")

	ev.APIFormat = string(persistedRequestAPIFormat(ctx, llmRequest.APIFormat))
	ev.RequestedModel = llmRequest.Model
	ev.Stream = llmRequest.Stream != nil && *llmRequest.Stream
	ev.Parameters = chatHistoryParameters(ctx, llmRequest)
	// Later middlewares (prompt injection, protection) build new message slices;
	// keep the client's messages as they arrived.
	ev.Messages = append([]llm.Message(nil), llmRequest.Messages...)

	if messages, applies, ok := m.responsesHistory(ctx, llmRequest); applies {
		if ok {
			ev.Messages = messages
		} else {
			ev.HistoryIncomplete = true
		}
	}

	return ev
}

// responsesHistory rebuilds the full message list of a Responses request that
// continues previous_response_id, from the same stored turn (memory or DB loader)
// the attempt will use. It reads the continuation without changing its state.
// applies is false when the request is not such a continuation; ok is false when
// the previous turn cannot be restored.
func (m *startChatHistoryMiddleware) responsesHistory(ctx context.Context, llmRequest *llm.Request) (messages []llm.Message, applies, ok bool) {
	c := m.state.ResponsesContinuation
	if c == nil || c.previous == "" {
		return nil, false, false
	}
	switch llmRequest.APIFormat {
	case llm.APIFormatOpenAIResponse, llm.APIFormatOpenAIResponseWebSocket:
	default:
		return nil, false, false
	}

	body, found := responsesContinuationHistoryBody(ctx, c)
	if !found || m.inbound == nil {
		return nil, true, false
	}

	raw := httpclient.Request{}
	if llmRequest.RawRequest != nil {
		raw = *llmRequest.RawRequest
	}
	raw.Body = body

	full, err := m.inbound.TransformRequest(ctx, &raw)
	if err != nil || full == nil {
		log.Warn(ctx, "failed to rebuild responses history for chat history", log.Cause(err))
		return nil, true, false
	}

	return full.Messages, true, true
}

// responsesContinuationHistoryBody returns the client body with the stored previous
// turn's input and output prepended to the new input. found is false when the
// previous turn is unknown or was not stored completely.
func responsesContinuationHistoryBody(ctx context.Context, c *responsesContinuation) ([]byte, bool) {
	if _, ok := shared.GetSessionScope(ctx); !ok {
		return nil, false
	}

	owner := loadResponsesContinuationOwner(ctx, c)
	if owner == nil || owner.Snapshot == nil {
		return nil, false
	}

	var payload map[string]json.RawMessage
	if err := json.Unmarshal(c.original, &payload); err != nil || payload == nil {
		return nil, false
	}

	items := make([]json.RawMessage, 0, len(owner.Snapshot.Input)+len(owner.Snapshot.Output)+1)
	items = append(items, owner.Snapshot.Input...)
	items = append(items, owner.Snapshot.Output...)
	items = append(items, responseSessionInputItems(payload["input"])...)

	encoded, err := json.Marshal(items)
	if err != nil {
		return nil, false
	}
	payload["input"] = encoded
	delete(payload, "previous_response_id")

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, false
	}

	return body, true
}

// projectCompanyID reads the project's company as System; 0 when unknown.
func projectCompanyID(ctx context.Context, projectID int) int {
	if projectID == 0 {
		return 0
	}

	client := ent.FromContext(ctx)
	if client == nil {
		return 0
	}

	companyID, err := authz.RunAsHost(ctx, client, "chat-history-project-company", func(hostCtx context.Context) (int, error) {
		p, err := client.Project.Get(hostCtx, projectID)
		if err != nil {
			return 0, err
		}

		return p.CompanyID, nil
	})
	if err != nil {
		log.Warn(ctx, "failed to load project company for chat history", log.Cause(err), log.Int("project_id", projectID))
		return 0
	}

	return companyID
}

type chatHistoryParams struct {
	Temperature         *float64        `json:"temperature,omitempty"`
	TopP                *float64        `json:"top_p,omitempty"`
	MaxTokens           *int64          `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int64          `json:"max_completion_tokens,omitempty"`
	FrequencyPenalty    *float64        `json:"frequency_penalty,omitempty"`
	PresencePenalty     *float64        `json:"presence_penalty,omitempty"`
	Seed                *int64          `json:"seed,omitempty"`
	Stop                *llm.Stop       `json:"stop,omitempty"`
	ReasoningEffort     string          `json:"reasoning_effort,omitempty"`
	ReasoningBudget     *int64          `json:"reasoning_budget,omitempty"`
	ServiceTier         *string         `json:"service_tier,omitempty"`
	Verbosity           *string         `json:"verbosity,omitempty"`
	ParallelToolCalls   *bool           `json:"parallel_tool_calls,omitempty"`
	ToolChoice          *llm.ToolChoice `json:"tool_choice,omitempty"`
	ResponseFormat      string          `json:"response_format,omitempty"`
	Tools               []string        `json:"tools,omitempty"`
}

func chatHistoryParameters(ctx context.Context, r *llm.Request) json.RawMessage {
	p := chatHistoryParams{
		Temperature:         r.Temperature,
		TopP:                r.TopP,
		MaxTokens:           r.MaxTokens,
		MaxCompletionTokens: r.MaxCompletionTokens,
		FrequencyPenalty:    r.FrequencyPenalty,
		PresencePenalty:     r.PresencePenalty,
		Seed:                r.Seed,
		Stop:                r.Stop,
		ReasoningEffort:     r.ReasoningEffort,
		ReasoningBudget:     r.ReasoningBudget,
		ServiceTier:         r.ServiceTier,
		Verbosity:           r.Verbosity,
		ParallelToolCalls:   r.ParallelToolCalls,
		ToolChoice:          r.ToolChoice,
	}
	if r.ResponseFormat != nil {
		p.ResponseFormat = r.ResponseFormat.Type
	}
	for i := range r.Tools {
		name := r.Tools[i].Type
		if r.Tools[i].Function.Name != "" {
			name = r.Tools[i].Function.Name
		}
		if name != "" {
			p.Tools = append(p.Tools, name)
		}
	}

	b, err := json.Marshal(p)
	if err != nil {
		log.Warn(ctx, "failed to encode chat history parameters", log.Cause(err))
		return nil
	}
	if string(b) == "{}" {
		return nil
	}

	return b
}

// chatHistoryAttemptInput describes one finalized execution.
type chatHistoryAttemptInput struct {
	status     string
	httpStatus int
	err        error
	metrics    *biz.LatencyMetrics
	usage      *llm.Usage
}

// recordChatHistoryAttempt appends exec to the collector once.
func recordChatHistoryAttempt(ctx context.Context, state *PersistenceState, exec *ent.RequestExecution, in chatHistoryAttemptInput) {
	if state == nil || state.ChatHistory == nil || exec == nil {
		return
	}

	defer func() {
		if r := recover(); r != nil {
			log.Error(ctx, "chat history attempt panicked", log.Any("panic", r))
		}
	}()

	number := state.chatHistoryAttempts.claim(exec.ID)
	if number == 0 {
		return
	}

	executionID, channelID := exec.ID, exec.ChannelID
	a := chathistory.Attempt{
		Number:      number,
		ExecutionID: &executionID,
		Model:       exec.ModelID,
		ChannelID:   &channelID,
		Status:      in.status,
		StartedAt:   exec.CreatedAt,
		FinishedAt:  time.Now(),
		Provider:    chatHistoryProvider(exec.ModelID, state.channelType(exec.ChannelID)),
	}

	httpStatus := in.httpStatus
	if in.err != nil {
		var ee *chathistory.EventError
		ee, httpStatus = chatHistoryEventError(in.err, chathistory.StageUpstream, httpStatus)
		a.Error = ee
	}
	if httpStatus != 0 {
		a.HTTPStatus = &httpStatus
	}

	if in.usage != nil {
		input, output := in.usage.PromptTokens, in.usage.CompletionTokens
		a.InputTokens, a.OutputTokens = &input, &output
	}

	if in.metrics != nil {
		if in.metrics.LatencyMs != nil {
			a.ExecutionMs = *in.metrics.LatencyMs
		}
		a.FirstTokenMs = in.metrics.FirstTokenLatencyMs
	}

	state.ChatHistory.RecordAttempt(a)
}

func chatHistoryProvider(model, channelType string) string {
	for i := 0; i < len(model); i++ {
		if model[i] == '/' && i > 0 {
			return model[:i]
		}
	}

	return channelType
}

// channelType returns the type of a candidate channel, or "" when unknown.
func (s *PersistenceState) channelType(channelID int) string {
	if s.CurrentCandidate != nil && s.CurrentCandidate.Channel != nil && s.CurrentCandidate.Channel.Channel != nil &&
		s.CurrentCandidate.Channel.ID == channelID {
		return string(s.CurrentCandidate.Channel.Type)
	}
	for _, c := range s.ChannelModelsCandidates {
		if c != nil && c.Channel != nil && c.Channel.Channel != nil && c.Channel.ID == channelID {
			return string(c.Channel.Type)
		}
	}

	return ""
}

// chatHistoryEventError converts err into the stored error shape and returns the HTTP
// status it carries (fallback when none).
func chatHistoryEventError(err error, stage string, fallback int) (*chathistory.EventError, int) {
	failure := ClassifyUpstreamTransportError(err)
	ee := &chathistory.EventError{Stage: stage, Message: ExtractErrorMessage(failure)}
	status := fallback

	if httpErr, ok := xerrors.As[*httpclient.Error](failure); ok {
		status = httpErr.StatusCode
		ee.Code = gjson.GetBytes(httpErr.Body, "error.code").String()
		if ee.Code == "" {
			ee.Code = strconv.Itoa(httpErr.StatusCode)
		}
		ee.Type = gjson.GetBytes(httpErr.Body, "error.type").String()
	} else if respErr, ok := xerrors.As[*llm.ResponseError](failure); ok {
		if respErr.StatusCode != 0 {
			status = respErr.StatusCode
		}
		ee.Code = respErr.Detail.Code
		if ee.Code == "" && respErr.StatusCode != 0 {
			ee.Code = strconv.Itoa(respErr.StatusCode)
		}
		ee.Type = respErr.Detail.Type
	} else if errors.Is(err, context.Canceled) {
		ee.Code = chatHistoryStatusCanceled
	}

	return ee, status
}

// chatHistoryFinishError normalizes err into *llm.ResponseError so the collector can
// read code, type and message for HTTP errors too.
func chatHistoryFinishError(err error) error {
	if err == nil {
		return nil
	}

	ee, status := chatHistoryEventError(err, "", 0)

	return &llm.ResponseError{
		StatusCode: status,
		Detail:     llm.ErrorDetail{Code: ee.Code, Type: ee.Type, Message: ee.Message},
		Cause:      err,
	}
}

// finishChatHistoryWithError emits the event for a request that Process returned as failed.
// clientCtx is the caller's context: it tells client cancellation apart from failures.
func finishChatHistoryWithError(ctx, clientCtx context.Context, state *PersistenceState, inbound transformer.Inbound, err error) {
	if state == nil || state.ChatHistory == nil {
		return
	}

	defer func() {
		if r := recover(); r != nil {
			log.Error(ctx, "chat history finish panicked", log.Any("panic", r))
		}
	}()

	status := chatHistoryStatusFailed
	if errors.Is(err, context.Canceled) || (clientCtx != nil && errors.Is(clientCtx.Err(), context.Canceled)) {
		status = chatHistoryStatusCanceled
	}

	httpStatus := 0
	if inbound != nil {
		if httpErr := inbound.TransformError(ctx, err); httpErr != nil {
			httpStatus = httpErr.StatusCode
		}
	}

	state.ChatHistory.Finish(status, httpStatus, chatHistoryFinishError(err))
}

// finishStreamChatHistory emits the event for a closed stream from its final state.
func finishStreamChatHistory(state *PersistenceState, terminal streamTerminalState, cause error) {
	if state == nil || state.ChatHistory == nil {
		return
	}

	switch terminal {
	case streamTerminalCompleted:
		state.ChatHistory.Finish(chatHistoryStatusCompleted, http.StatusOK, nil)
		return
	case streamTerminalCanceled:
		if cause == nil {
			cause = context.Canceled
		}
		state.ChatHistory.Finish(chatHistoryStatusCanceled, http.StatusOK, chatHistoryFinishError(cause))
		return
	case streamTerminalNone:
		if cause == nil {
			cause = ErrStreamIncomplete
		}
	case streamTerminalFailed, streamTerminalIncomplete:
		if cause == nil {
			cause = errors.New("stream ended with " + string(terminal) + " status")
		}
	}

	state.ChatHistory.Finish(chatHistoryStatusFailed, http.StatusOK, chatHistoryFinishError(cause))
}

func terminalErrorOrNil(message string) error {
	if message == "" {
		return nil
	}

	return errors.New(message)
}
