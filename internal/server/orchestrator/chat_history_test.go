// 职责: 验证 orchestrator 在各个出口把一次对话请求组装成履历事件，并跳过非对话和辅助调用。
// 关联文件:
//
//	internal/server/orchestrator/chat_history.go
//	internal/server/chathistory/collector.go
//	internal/server/orchestrator/orchestrator.go
package orchestrator

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/internal/server/chathistory"
	"github.com/looplj/axonhub/llm/httpclient"
	"github.com/looplj/axonhub/llm/pipeline"
	"github.com/looplj/axonhub/llm/pipeline/stream"
	"github.com/looplj/axonhub/llm/streams"
	"github.com/looplj/axonhub/llm/transformer"
	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/transformer/openai"
	openairesponses "github.com/looplj/axonhub/llm/transformer/openai/responses"
	"github.com/looplj/axonhub/llm/transformer/shared"
)

type recordingChatSink struct {
	mu     sync.Mutex
	events []*chathistory.Event
}

func (s *recordingChatSink) Enqueue(ev *chathistory.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
}

func (s *recordingChatSink) all() []*chathistory.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*chathistory.Event(nil), s.events...)
}

type chatHistoryEnv struct {
	ctx      context.Context
	client   *ent.Client
	project  *ent.Project
	user     *ent.User
	apiKey   *ent.APIKey
	channels []*ent.Channel

	channelService  *biz.ChannelService
	requestService  *biz.RequestService
	systemService   *biz.SystemService
	usageLogService *biz.UsageLogService
}

func newChatHistoryEnv(t *testing.T, channelCount int, quota *objects.APIKeyQuota) *chatHistoryEnv {
	t.Helper()

	ctx, client := setupTest(t)

	return newChatHistoryEnvOn(t, ctx, client, channelCount, quota)
}

// newPGChatHistoryEnv is newChatHistoryEnv on PostgreSQL; new tests use only this one.
func newPGChatHistoryEnv(t *testing.T, channelCount int, quota *objects.APIKeyQuota) *chatHistoryEnv {
	t.Helper()

	ctx, client := setupPGTest(t)

	return newChatHistoryEnvOn(t, ctx, client, channelCount, quota)
}

func newChatHistoryEnvOn(t *testing.T, ctx context.Context, client *ent.Client, channelCount int, quota *objects.APIKeyQuota) *chatHistoryEnv {
	t.Helper()

	env := &chatHistoryEnv{client: client}
	env.project = createTestProject(t, ctx, client)

	for i := 0; i < channelCount; i++ {
		env.channels = append(env.channels, client.Channel.Create().
			SetType(channel.TypeOpenai).
			SetName("chat-history-"+string(rune('a'+i))).
			SetBaseURL("https://api.openai.com/v1").
			SetCredentials(objects.ChannelCredentials{APIKey: "test-key"}).
			SetSupportedModels([]string{"gpt-4"}).
			SetDefaultTestModel("gpt-4").
			SaveX(ctx))
	}

	env.user = client.User.Create().SetEmail("chat-history@example.com").SetPassword("password").SaveX(ctx)

	profile := objects.APIKeyProfile{Name: "default", ModelMappings: []objects.ModelMapping{}, Quota: quota}
	env.apiKey = client.APIKey.Create().
		SetName("chat history key").
		SetKey("ah-chat-history-key").
		SetProjectID(env.project.ID).
		SetUserID(env.user.ID).
		SetProfiles(&objects.APIKeyProfiles{ActiveProfile: "default", Profiles: []objects.APIKeyProfile{profile}}).
		SaveX(ctx)

	env.channelService, env.requestService, env.systemService, env.usageLogService = setupTestServices(t, client)

	ctx = contexts.WithProjectID(ctx, env.project.ID)
	ctx = contexts.WithAPIKey(ctx, env.apiKey)
	env.ctx = ctx

	return env
}

func (env *chatHistoryEnv) orchestrator(t *testing.T, executor pipeline.Executor, inbound transformer.Inbound, sink chathistory.Sink) *ChatCompletionOrchestrator {
	t.Helper()

	bizChannels := make([]*biz.Channel, 0, len(env.channels))
	for _, ch := range env.channels {
		outbound, err := openai.NewOutboundTransformer(ch.BaseURL, ch.Credentials.APIKey)
		require.NoError(t, err)
		bizChannels = append(bizChannels, &biz.Channel{Channel: ch, Outbound: outbound})
	}

	if inbound == nil {
		inbound = openai.NewInboundTransformer()
	}

	o := &ChatCompletionOrchestrator{
		channelSelector:       &staticChannelSelector{candidates: channelsToTestCandidates(bizChannels, "gpt-4")},
		Inbound:               inbound,
		RequestService:        env.requestService,
		ChannelService:        env.channelService,
		PromptProvider:        &stubPromptProvider{},
		SystemService:         env.systemService,
		UsageLogService:       env.usageLogService,
		QuotaService:          biz.NewQuotaService(env.client, env.systemService),
		PipelineFactory:       pipeline.NewFactory(executor),
		ModelMapper:           NewModelMapper(),
		channelLimiterManager: NewChannelLimiterManager(),
		Middlewares:           []pipeline.Middleware{stream.EnsureUsage()},
	}

	return o.WithChatHistory(sink)
}

func okChatResponse() *httpclient.Response {
	return &httpclient.Response{
		StatusCode: http.StatusOK,
		Body:       buildMockOpenAIResponse("chatcmpl-history", "gpt-4", "Hello there", 10, 3),
		Headers:    http.Header{"Content-Type": []string{"application/json"}},
	}
}

func TestChatHistoryNonStreamSuccess(t *testing.T) {
	env := newChatHistoryEnv(t, 1, nil)
	sink := &recordingChatSink{}
	o := env.orchestrator(t, &mockExecutor{response: okChatResponse()}, nil, sink)

	req := buildTestRequest("gpt-4", "Hi!", false)
	req.Headers.Set("AH-Client-App", "my-app")
	req.Headers.Set("AH-Client-Version", "1.2.3")
	req.Headers.Set("AH-End-User-Id", "end-user-7")

	result, err := o.Process(env.ctx, req)
	require.NoError(t, err)
	require.NotNil(t, result.ChatCompletion)

	events := sink.all()
	require.Len(t, events, 1)
	ev := events[0]

	require.Equal(t, "completed", ev.Status)
	require.Equal(t, http.StatusOK, ev.HTTPStatus)
	require.NotNil(t, ev.Output)
	require.Equal(t, "Hello there", lo.FromPtr(ev.Output.Content.Content))
	require.Equal(t, chathistory.OutputCompleted, ev.OutputStatus)
	require.Len(t, ev.Attempts, 1)
	require.Equal(t, "completed", ev.Attempts[0].Status)
	require.Nil(t, ev.Attempts[0].Error)
	require.Equal(t, env.channels[0].ID, lo.FromPtr(ev.Attempts[0].ChannelID))
	require.NotNil(t, ev.Attempts[0].ExecutionID)
	require.EqualValues(t, 10, lo.FromPtr(ev.Attempts[0].InputTokens))
	require.NotNil(t, ev.RequestID)
	require.Equal(t, env.channels[0].ID, lo.FromPtr(ev.ChannelID))
	require.Equal(t, "openai", ev.ChannelType)
	require.Equal(t, "gpt-4", ev.SelectedModel)

	require.Equal(t, env.user.ID, ev.UserID)
	require.Equal(t, env.project.ID, ev.ProjectID)
	require.Equal(t, env.project.CompanyID, ev.CompanyID)
	require.NotZero(t, ev.CompanyID)
	require.Equal(t, env.apiKey.ID, lo.FromPtr(ev.APIKeyID))
	require.Equal(t, "api", ev.Source)
	require.Equal(t, "api", ev.Platform)
	require.Equal(t, "my-app", ev.Application)
	require.Equal(t, "1.2.3", ev.ApplicationVersion)
	require.Equal(t, "end-user-7", ev.EndUserID)
	require.Equal(t, "gpt-4", ev.RequestedModel)
	require.False(t, ev.Stream)
	require.Len(t, ev.Messages, 1)
	require.NotNil(t, ev.Usage)
	require.EqualValues(t, 10, ev.Usage.PromptTokens)

	require.NotEqual(t, uuid.Nil, result.ChatHistoryRequestID)
	require.NotEqual(t, uuid.Nil, result.ChatHistoryMessageID)
	require.Equal(t, ev.LLMRequestID, result.ChatHistoryRequestID)
	require.Equal(t, ev.OutputMessageID, result.ChatHistoryMessageID)
}

func TestChatHistoryStreamSuccess(t *testing.T) {
	env := newChatHistoryEnv(t, 1, nil)
	sink := &recordingChatSink{}
	executor := &mockExecutor{streamEvents: []*httpclient.StreamEvent{
		{Data: []byte(`{"id":"chatcmpl-s","object":"chat.completion.chunk","model":"gpt-4","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`)},
		{Data: []byte(`{"id":"chatcmpl-s","object":"chat.completion.chunk","model":"gpt-4","choices":[{"index":0,"delta":{"content":"Hello"},"finish_reason":null}]}`)},
		{Data: []byte(`{"id":"chatcmpl-s","object":"chat.completion.chunk","model":"gpt-4","choices":[{"index":0,"delta":{"content":" world"},"finish_reason":null}]}`)},
		{Data: []byte(`{"id":"chatcmpl-s","object":"chat.completion.chunk","model":"gpt-4","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`)},
	}}
	o := env.orchestrator(t, executor, nil, sink)

	result, err := o.Process(env.ctx, buildTestRequest("gpt-4", "Hi!", true))
	require.NoError(t, err)
	require.NotNil(t, result.ChatCompletionStream)
	require.NotEqual(t, uuid.Nil, result.ChatHistoryRequestID)
	require.NotEqual(t, uuid.Nil, result.ChatHistoryMessageID)

	// The event is only emitted when the stream is closed.
	require.Empty(t, sink.all())

	for result.ChatCompletionStream.Next() {
		_ = result.ChatCompletionStream.Current()
	}
	require.NoError(t, result.ChatCompletionStream.Err())
	if ack, ok := result.ChatCompletionStream.(streams.DeliveryAcknowledger); ok {
		ack.AcknowledgeDelivery()
	}
	require.NoError(t, result.ChatCompletionStream.Close())

	events := sink.all()
	require.Len(t, events, 1)
	ev := events[0]

	require.Equal(t, "completed", ev.Status)
	require.True(t, ev.Stream)
	require.NotNil(t, ev.Output)
	require.Equal(t, "Hello world", lo.FromPtr(ev.Output.Content.Content))
	require.Equal(t, "stop", ev.FinishReason)
	require.NotNil(t, ev.FirstTokenMs)
	require.Len(t, ev.Attempts, 1)
	require.Equal(t, "completed", ev.Attempts[0].Status)
	require.NotNil(t, ev.Usage)
	require.EqualValues(t, 5, ev.Usage.PromptTokens)
	require.Equal(t, ev.LLMRequestID, result.ChatHistoryRequestID)
	require.Equal(t, ev.OutputMessageID, result.ChatHistoryMessageID)
}

func TestChatHistoryQuotaRejected(t *testing.T) {
	quota := &objects.APIKeyQuota{
		Requests: lo.ToPtr(int64(1)),
		Period: objects.APIKeyQuotaPeriod{
			Type:         objects.APIKeyQuotaPeriodTypePastDuration,
			PastDuration: &objects.APIKeyQuotaPastDuration{Value: 1, Unit: objects.APIKeyQuotaPastDurationUnitMinute},
		},
	}
	env := newChatHistoryEnv(t, 1, quota)
	sink := &recordingChatSink{}
	o := env.orchestrator(t, &mockExecutor{response: okChatResponse()}, nil, sink)

	_, err := o.Process(env.ctx, buildTestRequest("gpt-4", "Hi!", false))
	require.NoError(t, err)

	result, err := o.Process(env.ctx, buildTestRequest("gpt-4", "Hi again", false))
	require.Error(t, err)
	require.Equal(t, uuid.Nil, result.ChatHistoryRequestID)

	events := sink.all()
	require.Len(t, events, 2)
	ev := events[1]

	require.Equal(t, "failed", ev.Status)
	require.Equal(t, http.StatusForbidden, ev.HTTPStatus)
	require.Empty(t, ev.Attempts)
	require.NotNil(t, ev.Error)
	require.Equal(t, chathistory.StagePreUpstream, ev.Error.Stage)
	require.Equal(t, "quota_exceeded", ev.Error.Code)
	require.Nil(t, ev.RequestID)
	require.Nil(t, ev.ChannelID)
	require.Nil(t, ev.Output)
	require.Equal(t, uuid.Nil, ev.OutputMessageID)
	require.NotEqual(t, uuid.Nil, ev.LLMRequestID)
	require.Len(t, ev.Messages, 1)
}

func TestChatHistoryNoCandidates(t *testing.T) {
	env := newChatHistoryEnv(t, 0, nil)
	sink := &recordingChatSink{}
	o := env.orchestrator(t, &mockExecutor{response: okChatResponse()}, nil, sink)

	_, err := o.Process(env.ctx, buildTestRequest("gpt-4", "Hi!", false))
	require.Error(t, err)

	events := sink.all()
	require.Len(t, events, 1)
	ev := events[0]

	require.Equal(t, "failed", ev.Status)
	require.Empty(t, ev.Attempts)
	require.NotNil(t, ev.Error)
	require.Equal(t, chathistory.StagePreUpstream, ev.Error.Stage)
	require.Nil(t, ev.ChannelID)
	require.Empty(t, ev.ChannelType)
	require.Nil(t, ev.Output)
}

func TestChatHistoryAuxiliaryTraceSkipped(t *testing.T) {
	env := newChatHistoryEnv(t, 1, nil)
	sink := &recordingChatSink{}
	o := env.orchestrator(t, &mockExecutor{response: okChatResponse()}, nil, sink)

	tr := env.client.Trace.Create().
		SetTraceID("aux-turn").
		SetProjectID(env.project.ID).
		SetKind(trace.KindAuxiliary).
		SaveX(env.ctx)
	ctx := contexts.WithTrace(env.ctx, &ent.Trace{ID: tr.ID, ProjectID: env.project.ID, TraceID: tr.TraceID, Kind: trace.KindAuxiliary})

	result, err := o.Process(ctx, buildTestRequest("gpt-4", "title please", false))
	require.NoError(t, err)
	require.NotNil(t, result.ChatCompletion)

	require.Empty(t, sink.all())
	require.Equal(t, uuid.Nil, result.ChatHistoryRequestID)
	require.Equal(t, uuid.Nil, result.ChatHistoryMessageID)
}

func TestChatHistoryUserTraceRecorded(t *testing.T) {
	env := newChatHistoryEnv(t, 1, nil)
	sink := &recordingChatSink{}
	o := env.orchestrator(t, &mockExecutor{response: okChatResponse()}, nil, sink)

	tr := env.client.Trace.Create().SetTraceID("user-turn").SetProjectID(env.project.ID).SaveX(env.ctx)
	th := env.client.Thread.Create().SetThreadID("client-thread").SetProjectID(env.project.ID).SaveX(env.ctx)
	ctx := contexts.WithTrace(env.ctx, &ent.Trace{ID: tr.ID, ProjectID: env.project.ID, TraceID: tr.TraceID, Kind: trace.KindUser})
	ctx = contexts.WithThread(ctx, &ent.Thread{ID: th.ID, ProjectID: env.project.ID, ThreadID: th.ThreadID})

	_, err := o.Process(ctx, buildTestRequest("gpt-4", "Hi!", false))
	require.NoError(t, err)

	events := sink.all()
	require.Len(t, events, 1)
	require.Equal(t, "user-turn", events[0].TraceID)
	require.Equal(t, "client-thread", events[0].ExternalID)
}

func TestChatHistoryOpeningThreadNotExternalID(t *testing.T) {
	env := newPGChatHistoryEnv(t, 1, nil)
	sink := &recordingChatSink{}
	o := env.orchestrator(t, &mockExecutor{response: okChatResponse()}, nil, sink)

	tr := env.client.Trace.Create().SetTraceID("gn-turn").SetProjectID(env.project.ID).SaveX(env.ctx)
	th := env.client.Thread.Create().SetThreadID("gn-thread").SetProjectID(env.project.ID).SaveX(env.ctx)
	ctx := contexts.WithTrace(env.ctx, &ent.Trace{ID: tr.ID, ProjectID: env.project.ID, TraceID: tr.TraceID, Kind: trace.KindUser})
	ctx = contexts.WithThread(ctx, &ent.Thread{ID: th.ID, ProjectID: env.project.ID, ThreadID: th.ThreadID})
	ctx = contexts.WithThreadFromOpening(ctx)

	_, err := o.Process(ctx, buildTestRequest("gpt-4", "Hi!", false))
	require.NoError(t, err)

	events := sink.all()
	require.Len(t, events, 1)
	require.Equal(t, "gn-turn", events[0].TraceID)
	require.Empty(t, events[0].ExternalID)
}

// requestEchoExecutor returns the response with Request set, as the real HTTP
// executor does, so format-specific response transforms (embeddings) run.
type requestEchoExecutor struct {
	response *httpclient.Response
}

func (e *requestEchoExecutor) Do(_ context.Context, request *httpclient.Request) (*httpclient.Response, error) {
	resp := *e.response
	resp.Request = request

	return &resp, nil
}

func (e *requestEchoExecutor) DoStream(context.Context, *httpclient.Request) (streams.Stream[*httpclient.StreamEvent], error) {
	return nil, errors.New("streaming not supported")
}

// requestTypeRecorder records the unified request type seen by the middleware chain.
type requestTypeRecorder struct {
	pipeline.DummyMiddleware

	seen []llm.RequestType
}

func (r *requestTypeRecorder) Name() string { return "test-request-type-recorder" }

func (r *requestTypeRecorder) OnInboundLlmRequest(_ context.Context, req *llm.Request) (*llm.Request, error) {
	r.seen = append(r.seen, req.RequestType)

	return req, nil
}

func TestChatHistoryEmbeddingSkipped(t *testing.T) {
	env := newChatHistoryEnv(t, 1, nil)
	sink := &recordingChatSink{}
	executor := &requestEchoExecutor{response: &httpclient.Response{
		StatusCode: http.StatusOK,
		Body:       []byte(`{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1,0.2]}],"model":"gpt-4","usage":{"prompt_tokens":2,"total_tokens":2}}`),
		Headers:    http.Header{"Content-Type": []string{"application/json"}},
	}}
	o := env.orchestrator(t, executor, openai.NewEmbeddingInboundTransformer(), sink)
	recorder := &requestTypeRecorder{}
	o.Middlewares = append(o.Middlewares, recorder)

	req := &httpclient.Request{
		Method:  http.MethodPost,
		URL:     "/v1/embeddings",
		Headers: http.Header{"Content-Type": []string{"application/json"}},
		Body:    []byte(`{"model":"gpt-4","input":"hello"}`),
	}

	result, err := o.Process(env.ctx, req)
	require.NoError(t, err)
	require.NotNil(t, result.ChatCompletion)
	// The request went through the chain right behind start-chat-history.
	require.Equal(t, []llm.RequestType{llm.RequestTypeEmbedding}, recorder.seen)

	require.Empty(t, sink.all())
	require.Equal(t, uuid.Nil, result.ChatHistoryRequestID)
	require.Equal(t, uuid.Nil, result.ChatHistoryMessageID)
}

func TestChatHistoryPlaygroundUser(t *testing.T) {
	env := newChatHistoryEnv(t, 1, nil)
	sink := &recordingChatSink{}
	o := env.orchestrator(t, &mockExecutor{response: okChatResponse()}, nil, sink)

	ctx := contexts.WithAPIKey(env.ctx, nil)
	ctx = contexts.WithUser(ctx, env.user)

	_, err := o.Process(ctx, buildTestRequest("gpt-4", "Hi!", false))
	require.NoError(t, err)

	events := sink.all()
	require.Len(t, events, 1)
	require.Equal(t, env.user.ID, events[0].UserID)
	require.Equal(t, "playground", events[0].Source)
	require.Equal(t, "web", events[0].Platform)
	require.Nil(t, events[0].APIKeyID)
}

func TestChatHistoryNoSinkNoIDs(t *testing.T) {
	env := newChatHistoryEnv(t, 1, nil)
	o := env.orchestrator(t, &mockExecutor{response: okChatResponse()}, nil, nil)

	result, err := o.Process(env.ctx, buildTestRequest("gpt-4", "Hi!", false))
	require.NoError(t, err)
	require.Equal(t, uuid.Nil, result.ChatHistoryRequestID)
	require.Equal(t, uuid.Nil, result.ChatHistoryMessageID)
}

func TestChatHistoryUpstreamFailureThenFallback(t *testing.T) {
	env := newChatHistoryEnv(t, 2, nil)
	require.NoError(t, env.systemService.SetRetryPolicy(env.ctx, &biz.RetryPolicy{
		Enabled:                 true,
		MaxChannelRetries:       1,
		MaxSingleChannelRetries: 0,
		RetryDelayMs:            0,
		LoadBalancerStrategy:    "adaptive",
	}))

	sink := &recordingChatSink{}
	executor := &sequenceExecutor{steps: []executorStep{
		{err: &httpclient.Error{
			StatusCode: http.StatusInternalServerError,
			Body:       []byte(`{"error":{"message":"upstream error","type":"api_error","code":"server_error"}}`),
		}},
		{resp: okChatResponse()},
	}}
	o := env.orchestrator(t, executor, nil, sink)

	_, err := o.Process(env.ctx, buildTestRequest("gpt-4", "Hi!", false))
	require.NoError(t, err)

	events := sink.all()
	require.Len(t, events, 1)
	ev := events[0]

	require.Equal(t, "completed", ev.Status)
	require.Len(t, ev.Attempts, 2)
	require.Equal(t, 1, ev.Attempts[0].Number)
	require.Equal(t, 2, ev.Attempts[1].Number)
	require.Equal(t, "failed", ev.Attempts[0].Status)
	require.NotNil(t, ev.Attempts[0].Error)
	require.Equal(t, chathistory.StageUpstream, ev.Attempts[0].Error.Stage)
	require.Equal(t, http.StatusInternalServerError, lo.FromPtr(ev.Attempts[0].HTTPStatus))
	require.Equal(t, "upstream error", ev.Attempts[0].Error.Message)
	require.Equal(t, env.channels[0].ID, lo.FromPtr(ev.Attempts[0].ChannelID))
	require.Equal(t, "completed", ev.Attempts[1].Status)
	require.Nil(t, ev.Attempts[1].Error)
	require.Equal(t, env.channels[1].ID, lo.FromPtr(ev.Attempts[1].ChannelID))
	require.Equal(t, env.channels[1].ID, lo.FromPtr(ev.ChannelID))
	require.Nil(t, ev.Error)
}

func TestChatHistoryAllUpstreamFailed(t *testing.T) {
	env := newChatHistoryEnv(t, 1, nil)
	sink := &recordingChatSink{}
	executor := &mockExecutor{err: &httpclient.Error{
		StatusCode: http.StatusBadGateway,
		Body:       []byte(`{"error":{"message":"bad gateway","type":"api_error","code":"bad_gateway"}}`),
	}}
	o := env.orchestrator(t, executor, nil, sink)

	_, err := o.Process(env.ctx, buildTestRequest("gpt-4", "Hi!", false))
	require.Error(t, err)

	events := sink.all()
	require.Len(t, events, 1)
	ev := events[0]

	require.Equal(t, "failed", ev.Status)
	// The default retry policy retries the same channel; every execution is one attempt.
	require.Len(t, ev.Attempts, int(executor.requestCalls.Load()))
	for i, a := range ev.Attempts {
		require.Equal(t, i+1, a.Number)
		require.Equal(t, "failed", a.Status)
		require.NotNil(t, a.Error)
		require.Equal(t, "bad_gateway", a.Error.Code)
		require.Equal(t, http.StatusBadGateway, lo.FromPtr(a.HTTPStatus))
	}
	require.NotNil(t, ev.Error)
	require.Equal(t, "bad_gateway", ev.Error.Code)
	require.Equal(t, http.StatusBadGateway, ev.HTTPStatus)
	require.Equal(t, chathistory.StageUpstream, ev.Error.Stage)
	require.NotNil(t, ev.RequestID)
	require.Nil(t, ev.Output)
}

func TestChatHistoryStreamWithoutTerminalFails(t *testing.T) {
	env := newChatHistoryEnv(t, 1, nil)
	sink := &recordingChatSink{}
	executor := &mockExecutor{streamEvents: []*httpclient.StreamEvent{
		{Data: []byte(`{"id":"chatcmpl-p","object":"chat.completion.chunk","model":"gpt-4","choices":[{"index":0,"delta":{"role":"assistant","content":"Half"},"finish_reason":null}]}`)},
		{Data: []byte(`{"id":"chatcmpl-p","object":"chat.completion.chunk","model":"gpt-4","choices":[{"index":0,"delta":{"content":" answer"},"finish_reason":null}]}`)},
	}}
	o := env.orchestrator(t, executor, nil, sink)

	result, err := o.Process(env.ctx, buildTestRequest("gpt-4", "Hi!", true))
	require.NoError(t, err)
	require.NotNil(t, result.ChatCompletionStream)

	for result.ChatCompletionStream.Next() {
		_ = result.ChatCompletionStream.Current()
	}
	if ack, ok := result.ChatCompletionStream.(streams.DeliveryAcknowledger); ok {
		ack.AcknowledgeDelivery()
	}
	_ = result.ChatCompletionStream.Close()

	events := sink.all()
	require.Len(t, events, 1)
	ev := events[0]

	// The event status matches the persisted request status.
	require.Equal(t, string(env.client.Request.Query().OnlyX(env.ctx).Status), ev.Status)
	require.Equal(t, "failed", ev.Status)
	require.NotNil(t, ev.Error)
	require.Equal(t, chathistory.StageUpstream, ev.Error.Stage)
	require.NotNil(t, ev.Output)
	require.Equal(t, "Half answer", lo.FromPtr(ev.Output.Content.Content))
	require.Equal(t, chathistory.OutputIncomplete, ev.OutputStatus)
	require.Len(t, ev.Attempts, 1)
	require.Equal(t, "failed", ev.Attempts[0].Status)
}

func TestChatHistoryStreamCanceledBeforeDelivery(t *testing.T) {
	env := newChatHistoryEnv(t, 1, nil)
	sink := &recordingChatSink{}
	executor := &mockExecutor{streamEvents: []*httpclient.StreamEvent{
		{Data: []byte(`{"id":"chatcmpl-c","object":"chat.completion.chunk","model":"gpt-4","choices":[{"index":0,"delta":{"role":"assistant","content":"Partial"},"finish_reason":null}]}`)},
		{Data: []byte(`{"id":"chatcmpl-c","object":"chat.completion.chunk","model":"gpt-4","choices":[{"index":0,"delta":{"content":" text"},"finish_reason":null}]}`)},
	}}
	o := env.orchestrator(t, executor, nil, sink)

	result, err := o.Process(env.ctx, buildTestRequest("gpt-4", "Hi!", true))
	require.NoError(t, err)

	// The client goes away: nothing is acknowledged before Close.
	require.True(t, result.ChatCompletionStream.Next())
	_ = result.ChatCompletionStream.Close()

	events := sink.all()
	require.Len(t, events, 1)
	ev := events[0]

	require.Equal(t, string(env.client.Request.Query().OnlyX(env.ctx).Status), ev.Status)
	require.Equal(t, "canceled", ev.Status)
	require.NotNil(t, ev.Error)
}

type rejectingRequestHooks struct{}

func (rejectingRequestHooks) Middleware(context.Context) (RequestHooks, error) {
	return RequestHooks{Request: pipeline.OnLlmRequest("reject-plugin", func(context.Context, *llm.Request) (*llm.Request, error) {
		return nil, &llm.ResponseError{
			StatusCode: http.StatusForbidden,
			Detail:     llm.ErrorDetail{Code: "plugin_rejected", Type: "plugin_error", Message: "rejected by plugin"},
		}
	})}, nil
}

func (rejectingRequestHooks) PassThroughApplied(context.Context, int) {}

func TestChatHistoryPluginRequestStageRejected(t *testing.T) {
	env := newChatHistoryEnv(t, 1, nil)
	sink := &recordingChatSink{}
	executor := &mockExecutor{response: okChatResponse()}
	o := env.orchestrator(t, executor, nil, sink)
	o.Plugins = PluginIntegration{Hooks: rejectingRequestHooks{}}

	_, err := o.Process(env.ctx, buildTestRequest("gpt-4", "Hi!", false))
	require.Error(t, err)
	require.False(t, executor.requestCalled)

	events := sink.all()
	require.Len(t, events, 1)
	ev := events[0]

	require.Equal(t, "failed", ev.Status)
	require.Empty(t, ev.Attempts)
	require.NotNil(t, ev.Error)
	require.Equal(t, chathistory.StagePreUpstream, ev.Error.Stage)
	require.Equal(t, "plugin_rejected", ev.Error.Code)
	require.Equal(t, http.StatusForbidden, ev.HTTPStatus)
	require.Len(t, ev.Messages, 1)
}

func responsesRequest(body string) *httpclient.Request {
	return &httpclient.Request{
		Method:  http.MethodPost,
		URL:     "/v1/responses",
		Path:    "/v1/responses",
		Headers: http.Header{"Content-Type": []string{"application/json"}},
		Body:    []byte(body),
	}
}

func messageText(m llm.Message) string {
	if m.Content.Content != nil {
		return *m.Content.Content
	}
	var out string
	for _, p := range m.Content.MultipleContent {
		if p.Text != nil {
			out += *p.Text
		}
	}
	return out
}

func newResponsesChatHistoryOrchestrator(t *testing.T, env *chatHistoryEnv, sink chathistory.Sink, store *responsesSessionStore) *ChatCompletionOrchestrator {
	t.Helper()

	o := env.orchestrator(t, &mockExecutor{response: okChatResponse()}, openairesponses.NewInboundTransformer(), sink)
	o.responsesSessions = store

	return o
}

func TestChatHistoryResponsesContinuationRestoresHistory(t *testing.T) {
	env := newChatHistoryEnv(t, 1, nil)
	sink := &recordingChatSink{}
	store := newResponsesSessionStore()
	ctx := shared.WithSessionScope(shared.WithResponsesAPI(env.ctx), "api_key:1:project:1")

	store.record(ctx,
		[]byte(`{"model":"gpt-4","input":[{"type":"message","role":"user","content":"first question"}]}`),
		[]byte(`{"id":"resp_prev","status":"completed","output":[{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"first answer"}]}]}`),
	)

	o := newResponsesChatHistoryOrchestrator(t, env, sink, store)
	result, err := o.Process(ctx, responsesRequest(`{"model":"gpt-4","previous_response_id":"resp_prev","input":[{"type":"message","role":"user","content":"second question"}]}`))
	require.NoError(t, err)
	require.NotNil(t, result.ChatCompletion)

	events := sink.all()
	require.Len(t, events, 1)
	ev := events[0]

	require.False(t, ev.HistoryIncomplete)
	require.Len(t, ev.Messages, 3)
	require.Equal(t, "user", ev.Messages[0].Role)
	require.Equal(t, "first question", messageText(ev.Messages[0]))
	require.Equal(t, "assistant", ev.Messages[1].Role)
	require.Equal(t, "first answer", messageText(ev.Messages[1]))
	require.Equal(t, "user", ev.Messages[2].Role)
	require.Equal(t, "second question", messageText(ev.Messages[2]))
}

func TestChatHistoryResponsesContinuationUnknownPrevious(t *testing.T) {
	env := newChatHistoryEnv(t, 1, nil)
	sink := &recordingChatSink{}
	ctx := shared.WithSessionScope(shared.WithResponsesAPI(env.ctx), "api_key:1:project:1")

	o := newResponsesChatHistoryOrchestrator(t, env, sink, newResponsesSessionStore())
	body := `{"model":"gpt-4","previous_response_id":"resp_unknown","input":[{"type":"message","role":"user","content":"second question"}]}`
	_, err := o.Process(ctx, responsesRequest(body))
	// An unknown previous response fails exactly as it does without chat history.
	require.ErrorIs(t, err, shared.ErrResponsesContinuationUnavailable)
	withoutHistory := newResponsesChatHistoryOrchestrator(t, env, nil, newResponsesSessionStore())
	_, errWithout := withoutHistory.Process(ctx, responsesRequest(body))
	require.ErrorIs(t, errWithout, shared.ErrResponsesContinuationUnavailable)

	events := sink.all()
	require.Len(t, events, 1)
	ev := events[0]

	require.True(t, ev.HistoryIncomplete)
	require.Len(t, ev.Messages, 1)
	require.Equal(t, "second question", messageText(ev.Messages[0]))
}

func TestChatHistoryResponsesWithoutPreviousIsComplete(t *testing.T) {
	env := newChatHistoryEnv(t, 1, nil)
	sink := &recordingChatSink{}
	ctx := shared.WithSessionScope(shared.WithResponsesAPI(env.ctx), "api_key:1:project:1")

	o := newResponsesChatHistoryOrchestrator(t, env, sink, newResponsesSessionStore())
	result, err := o.Process(ctx, responsesRequest(`{"model":"gpt-4","input":[{"type":"message","role":"user","content":"only question"}]}`))
	require.NoError(t, err)
	require.NotNil(t, result.ChatCompletion)

	events := sink.all()
	require.Len(t, events, 1)
	require.False(t, events[0].HistoryIncomplete)
	require.Len(t, events[0].Messages, 1)
}

// storeSnapshot captures the session store contents for comparison.
func storeSnapshot(store *responsesSessionStore) (map[responsesSessionKey]responsesSessionRecord, int) {
	store.mu.Lock()
	defer store.mu.Unlock()

	out := make(map[responsesSessionKey]responsesSessionRecord, len(store.byResponse))
	for k, v := range store.byResponse {
		out[k] = *v
	}

	return out, store.totalBytes
}

// TestChatHistoryResponsesRebuildLeavesContinuationUntouched runs the start
// middleware directly and checks the rebuild changes neither the continuation
// (owner, effective body, retention, capture) nor the session store.
func TestChatHistoryResponsesRebuildLeavesContinuationUntouched(t *testing.T) {
	env := newChatHistoryEnv(t, 1, nil)
	ctx := shared.WithSessionScope(shared.WithResponsesAPI(env.ctx), "api_key:1:project:1")

	for _, tc := range []struct {
		name       string
		previous   string
		incomplete bool
	}{
		{name: "stored previous", previous: "resp_prev"},
		{name: "unknown previous", previous: "resp_unknown", incomplete: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loads := 0
			store := newResponsesSessionStore(func(context.Context, string) ([]byte, []byte, bool, error) {
				loads++
				return nil, nil, false, nil
			})
			store.record(ctx,
				[]byte(`{"model":"gpt-4","input":[{"type":"message","role":"user","content":"first question"}]}`),
				[]byte(`{"id":"resp_prev","status":"completed","output":[{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"first answer"}]}]}`),
			)

			body := []byte(`{"model":"gpt-4","previous_response_id":"` + tc.previous + `","input":[{"type":"message","role":"user","content":"second question"}]}`)
			c := newResponsesContinuation(store, body)
			state := &PersistenceState{ResponsesContinuation: c, APIKey: env.apiKey}

			inbound := openairesponses.NewInboundTransformer()
			raw := responsesRequest(string(body))
			llmRequest, err := inbound.TransformRequest(ctx, raw)
			require.NoError(t, err)
			llmRequest.RawRequest = raw

			beforeC := *c
			beforeStore, beforeBytes := storeSnapshot(store)

			sink := &recordingChatSink{}
			out, err := startChatHistory(state, inbound, sink).OnInboundLlmRequest(ctx, llmRequest)
			require.NoError(t, err)
			require.Same(t, llmRequest, out)
			require.NotNil(t, state.ChatHistory)

			require.Equal(t, beforeC, *c)
			require.Nil(t, c.owner)
			require.Nil(t, c.effective)
			require.False(t, c.retain)
			require.Zero(t, c.retentionBytes)
			afterStore, afterBytes := storeSnapshot(store)
			require.Equal(t, beforeStore, afterStore)
			require.Equal(t, beforeBytes, afterBytes)

			state.ChatHistory.Finish("completed", http.StatusOK, nil)
			events := sink.all()
			require.Len(t, events, 1)
			require.Equal(t, tc.incomplete, events[0].HistoryIncomplete)
			if tc.incomplete {
				require.Equal(t, 1, loads)
				require.Len(t, events[0].Messages, 1)
			} else {
				require.Zero(t, loads)
				require.Len(t, events[0].Messages, 3)
			}
		})
	}
}

// panickingRebuildInbound delegates the client request transform and panics on
// any later call, which is the chat history Responses rebuild.
type panickingRebuildInbound struct {
	transformer.Inbound

	calls int
}

func (p *panickingRebuildInbound) TransformRequest(ctx context.Context, req *httpclient.Request) (*llm.Request, error) {
	p.calls++
	if p.calls > 1 {
		panic("chat history rebuild exploded")
	}

	return p.Inbound.TransformRequest(ctx, req)
}

func TestChatHistoryStartPanicKeepsRequest(t *testing.T) {
	env := newChatHistoryEnv(t, 1, nil)
	sink := &recordingChatSink{}
	store := newResponsesSessionStore()
	ctx := shared.WithSessionScope(shared.WithResponsesAPI(env.ctx), "api_key:1:project:1")
	store.record(ctx,
		[]byte(`{"model":"gpt-4","input":[{"type":"message","role":"user","content":"first question"}]}`),
		[]byte(`{"id":"resp_prev","status":"completed","output":[{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"first answer"}]}]}`),
	)

	inbound := &panickingRebuildInbound{Inbound: openairesponses.NewInboundTransformer()}
	o := env.orchestrator(t, &mockExecutor{response: okChatResponse()}, inbound, sink)
	o.responsesSessions = store

	result, err := o.Process(ctx, responsesRequest(`{"model":"gpt-4","previous_response_id":"resp_prev","input":[{"type":"message","role":"user","content":"second question"}]}`))
	require.NoError(t, err)
	require.NotNil(t, result.ChatCompletion)
	require.Equal(t, 2, inbound.calls, "the rebuild path must have run and panicked")

	require.Empty(t, sink.all())
	require.Equal(t, uuid.Nil, result.ChatHistoryRequestID)
	require.Equal(t, uuid.Nil, result.ChatHistoryMessageID)
}
