// 职责: 经公司选定的渠道发出 Token 诊断请求，并返回完整文本和用量。
// 关联文件:
//   internal/server/biz/ai_advisor_caller.go
//   internal/server/orchestrator/tester.go
//   internal/server/orchestrator/terminal_tracker.go
//   internal/contexts/body_storage.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/logging.md
// 注意事项:
//   authz.RunAsHost 会丢掉触发者的用户、部门、API Key 和 trace，公司、来源和不保存正文的标记必须在回调内设置。
//   流必须在回调返回前读完并关闭，否则回调的上下文已取消，用量无法落库。
//   不设 QuotaService 和 LiveStreamRegistry：诊断不受个人预算限制，内容也不能进入实时预览。

package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/samber/lo"
	"github.com/tidwall/gjson"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
	"github.com/looplj/axonhub/llm/pipeline"
	"github.com/looplj/axonhub/llm/pipeline/stream"
	"github.com/looplj/axonhub/llm/streams"
	"github.com/looplj/axonhub/llm/transformer/openai"
)

var errAdvisorStreamIncomplete = errors.New("stream ended without terminal event")

// AIAdvisorCaller implements biz.AIAdvisorCaller on top of the gateway pipeline.
type AIAdvisorCaller struct {
	channelService              *biz.ChannelService
	requestService              *biz.RequestService
	systemService               *biz.SystemService
	usageLogService             *biz.UsageLogService
	promptProtectionRuleService *biz.PromptProtectionRuleService
	httpClient                  *httpclient.HttpClient
	channelLimiterManager       *ChannelLimiterManager
	modelCircuitBreaker         *biz.ModelCircuitBreaker
	modelMapper                 *ModelMapper
	loadBalancer                *LoadBalancer
}

// NewAIAdvisorCaller creates an AIAdvisorCaller. It shares the gateway's channel limiter.
func NewAIAdvisorCaller(
	channelService *biz.ChannelService,
	requestService *biz.RequestService,
	systemService *biz.SystemService,
	usageLogService *biz.UsageLogService,
	promptProtectionRuleService *biz.PromptProtectionRuleService,
	httpClient *httpclient.HttpClient,
	channelLimiterManager *ChannelLimiterManager,
) *AIAdvisorCaller {
	return &AIAdvisorCaller{
		channelService:              channelService,
		requestService:              requestService,
		systemService:               systemService,
		usageLogService:             usageLogService,
		promptProtectionRuleService: promptProtectionRuleService,
		httpClient:                  httpClient,
		channelLimiterManager:       channelLimiterManager,
		modelCircuitBreaker:         biz.NewModelCircuitBreaker(),
		modelMapper:                 NewModelMapper(),
		loadBalancer:                NewLoadBalancer(nil, channelService, NewWeightStrategy()),
	}
}

// CallAIAdvisor sends one diagnosis request. Error texts carry only a short code and an HTTP status; the upstream's
// reason is attached separately when the call asks for it.
func (c *AIAdvisorCaller) CallAIAdvisor(ctx context.Context, call biz.AIAdvisorCall) (*biz.AIAdvisorReply, error) {
	ctx, cancel := context.WithTimeout(ctx, call.Timeout)
	defer cancel()

	var (
		detail  string
		secrets []string
	)

	result, err := authz.RunAsHost(ctx, ent.FromContext(ctx), "ai-advisor-call", func(hostCtx context.Context) (*advisorOutput, error) {
		hostCtx = contexts.WithCompany(hostCtx, contexts.CompanyScope{CompanyID: call.CompanyID})
		hostCtx = contexts.WithSource(hostCtx, request.SourceAiAdvisor)
		hostCtx = contexts.WithoutBodyStorage(hostCtx)

		output, err := c.process(hostCtx, call)
		if err != nil && call.UpstreamDetail {
			detail, secrets = c.upstreamDetail(hostCtx, call.ChannelID, err)
		}

		return output, err
	})
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = context.DeadlineExceeded
		}

		callErr := biz.NewAIAdvisorCallError(ExtractStatusCodeFromError(err), err)
		if detail != "" {
			callErr = biz.WithAIAdvisorErrorDetail(callErr, detail, secrets)
		}

		return nil, callErr
	}

	if result.finishReason == "length" || strings.TrimSpace(result.content) == "" {
		return nil, biz.NewAIAdvisorInvalidOutputError()
	}

	reply := &biz.AIAdvisorReply{Content: result.content}
	if result.usage != nil {
		reply.PromptTokens = int(max(result.usage.PromptTokens, 0))
		reply.CompletionTokens = int(max(result.usage.CompletionTokens, 0))
	}

	return reply, nil
}

// upstreamDetail returns the upstream's own message and the credentials to remove from it. Errors of the gateway itself
// give no message, and neither does a channel whose credentials cannot be read.
func (c *AIAdvisorCaller) upstreamDetail(ctx context.Context, channelID int, err error) (string, []string) {
	var message string

	if httpErr, ok := xerrors.As[*httpclient.Error](err); ok {
		// ExtractErrorMessage falls back to the request line, which only repeats the address and status.
		if message = ExtractErrorMessage(err); message == httpErr.Error() {
			message = ""
		}
	} else if respErr, ok := xerrors.As[*llm.ResponseError](err); ok {
		message = respErr.Detail.Message
	}

	// Transformers put the standard status text in place of a body they cannot parse; the status code already says that.
	if message == "" || message == http.StatusText(ExtractStatusCodeFromError(err)) {
		return "", nil
	}

	channel, err := c.channelService.GetChannel(ctx, channelID)
	if err != nil {
		return "", nil
	}

	raw, err := json.Marshal(channel.Credentials)
	if err != nil {
		return "", nil
	}

	return message, jsonStrings(gjson.ParseBytes(raw), nil)
}

// jsonStrings appends every string value inside value to out.
func jsonStrings(value gjson.Result, out []string) []string {
	if value.Type == gjson.String {
		return append(out, value.String())
	}

	if value.IsObject() || value.IsArray() {
		value.ForEach(func(_, item gjson.Result) bool {
			out = jsonStrings(item, out)
			return true
		})
	}

	return out
}

type advisorOutput struct {
	content      string
	finishReason string
	usage        *llm.Usage
}

func (c *AIAdvisorCaller) process(ctx context.Context, call biz.AIAdvisorCall) (*advisorOutput, error) {
	// The company scope on ctx makes a channel of another company look missing.
	channel, err := c.channelService.GetChannel(ctx, call.ChannelID)
	if err != nil {
		return nil, err
	}

	useStream := channel.Policies.Stream == objects.CapabilityPolicyRequire || usesResponsesWebSocket(channel)

	format := call.ResponseFormat
	if format == nil {
		format = biz.AIAdvisorResponseFormat()
	}

	body, err := json.Marshal(&llm.Request{
		Model: call.Model,
		Messages: []llm.Message{
			{Role: "system", Content: llm.MessageContent{Content: &call.System}},
			{Role: "user", Content: llm.MessageContent{Content: &call.User}},
		},
		MaxCompletionTokens: lo.ToPtr(int64(call.MaxOutputTokens)),
		ResponseFormat:      format,
		Stream:              &useStream,
	})
	if err != nil {
		return nil, err
	}

	processor := &ChatCompletionOrchestrator{
		channelSelector:            NewSpecifiedChannelSelector(c.channelService, objects.GUID{Type: ent.TypeChannel, ID: call.ChannelID}),
		RequestService:             c.requestService,
		ChannelService:             c.channelService,
		PromptProvider:             &stubPromptProvider{},
		PromptProtecter:            c.promptProtectionRuleService,
		PipelineFactory:            pipeline.NewFactory(c.httpClient),
		Middlewares:                []pipeline.Middleware{stream.EnsureUsage()},
		Inbound:                    openai.NewInboundTransformer(),
		SystemService:              c.systemService,
		UsageLogService:            c.usageLogService,
		ModelMapper:                c.modelMapper,
		adaptiveLoadBalancer:       c.loadBalancer,
		failoverLoadBalancer:       c.loadBalancer,
		circuitBreakerLoadBalancer: c.loadBalancer,
		channelLimiterManager:      c.channelLimiterManager,
		modelCircuitBreaker:        c.modelCircuitBreaker,
	}

	raw, err := processor.Process(ctx, &httpclient.Request{
		Headers: http.Header{"Content-Type": []string{"application/json"}},
		Body:    body,
	})
	if err != nil {
		return nil, err
	}

	if raw.ChatCompletionStream != nil {
		return readAdvisorStream(ctx, raw.ChatCompletionStream)
	}

	var response llm.Response
	if err := json.Unmarshal(raw.ChatCompletion.Body, &response); err != nil {
		return nil, err
	}

	output := &advisorOutput{usage: response.Usage}
	if len(response.Choices) > 0 {
		choice := response.Choices[0]
		output.finishReason = lo.FromPtr(choice.FinishReason)

		if choice.Message != nil {
			output.content = lo.FromPtr(choice.Message.Content.Content)
		}
	}

	return output, nil
}

// readAdvisorStream drains and closes the stream so that its usage is recorded before the caller returns.
func readAdvisorStream(ctx context.Context, events streams.Stream[*httpclient.StreamEvent]) (*advisorOutput, error) {
	defer func() { _ = events.Close() }()

	var (
		content strings.Builder
		output  advisorOutput
		// The request asks for one choice. The stored body is empty, so the count cannot come from it.
		tracker  = NewStreamTerminalTracker(1)
		terminal bool
	)

	for events.Next() {
		event := events.Current()
		if event == nil {
			continue
		}

		if tracker.Observe(event) {
			terminal = true
		}

		var chunk llm.Response
		if json.Unmarshal(event.Data, &chunk) != nil {
			continue // "[DONE]" is not JSON.
		}

		if chunk.Usage != nil {
			output.usage = chunk.Usage
		}

		if len(chunk.Choices) == 0 {
			continue
		}

		choice := chunk.Choices[0]
		if choice.Delta != nil {
			content.WriteString(lo.FromPtr(choice.Delta.Content.Content))
		}

		if reason := lo.FromPtr(choice.FinishReason); reason != "" {
			output.finishReason = reason
		}
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if err := events.Err(); err != nil {
		return nil, err
	}

	if !terminal {
		return nil, errAdvisorStreamIncomplete
	}

	if observer, ok := events.(streams.DeliveryAcknowledger); ok {
		observer.AcknowledgeDelivery()
	}

	output.content = content.String()

	return &output, nil
}
