// 职责: 验证 Token 诊断经指定渠道调用时的归属、格式、截断、公司隔离和错误脱敏。
// 关联文件:
//   internal/server/orchestrator/ai_advisor.go
//   internal/server/biz/ai_advisor_caller.go

package orchestrator

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/usagelog"
	"github.com/looplj/axonhub/internal/log"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
	"github.com/looplj/axonhub/llm/pipeline"
)

const (
	advisorOpenAIReply    = `{"id":"test","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"REPLY-MARK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}}`
	advisorAnthropicReply = `{"id":"test","type":"message","role":"assistant","model":"test-model","content":[{"type":"text","text":"REPLY-MARK"}],"stop_reason":"end_turn","usage":{"input_tokens":11,"output_tokens":7}}`
	advisorStreamReply    = "data: {\"id\":\"test\",\"model\":\"test-model\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"REPLY-\"}}]}\n\n" +
		"data: {\"id\":\"test\",\"model\":\"test-model\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"MARK\"}}]}\n\n" +
		"data: {\"id\":\"test\",\"model\":\"test-model\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":7,\"total_tokens\":18}}\n\ndata: [DONE]\n\n"
)

type advisorFixture struct {
	ctx     context.Context
	client  *ent.Client
	caller  *AIAdvisorCaller
	usage   *biz.UsageLogService
	channel *ent.Channel
	call    biz.AIAdvisorCall

	mu     sync.Mutex
	bodies []map[string]any
}

func (f *advisorFixture) received() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]map[string]any(nil), f.bodies...)
}

func newAdvisorFixture(t *testing.T, typ channel.Type, stream bool, reply http.HandlerFunc) *advisorFixture {
	t.Helper()

	ctx, client := setupTest(t)
	f := &advisorFixture{ctx: ctx, client: client}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)

		var body map[string]any

		_ = json.Unmarshal(raw, &body)

		f.mu.Lock()
		f.bodies = append(f.bodies, body)
		f.mu.Unlock()
		reply(w, r)
	}))
	t.Cleanup(server.Close)

	policies := objects.ChannelPolicies{}
	if stream {
		policies.Stream = objects.CapabilityPolicyRequire
	}

	f.channel = client.Channel.Create().SetType(typ).SetName("advisor").SetBaseURL(server.URL + "/v1").
		SetCredentials(objects.ChannelCredentials{APIKeys: []string{"test-key"}}).
		SetSupportedModels([]string{"test-model"}).SetDefaultTestModel("test-model").
		SetStatus(channel.StatusEnabled).SetPolicies(policies).SaveX(ctx)

	channelService, requestService, systemService, usageLogService := setupTestServices(t, client)
	require.NoError(t, systemService.SetRetryPolicy(ctx, &biz.RetryPolicy{}))

	protection := biz.NewPromptProtectionRuleService(biz.PromptProtectionRuleServiceParams{Ent: client})
	t.Cleanup(protection.Stop)

	f.usage = usageLogService
	f.caller = NewAIAdvisorCaller(channelService, requestService, systemService, usageLogService, protection, httpclient.NewHttpClient(), NewChannelLimiterManager())

	companyID, _ := contexts.GetCompanyID(ctx)
	f.call = biz.AIAdvisorCall{
		CompanyID: companyID, ChannelID: f.channel.ID, Model: "test-model",
		System: "SYSTEM-MARK", User: "USER-MARK", MaxOutputTokens: 1234, Timeout: 20 * time.Second,
	}

	return f
}

func advisorReply(contentType string, status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestAIAdvisorCaller_RecordsProjectlessUsage(t *testing.T) {
	f := newAdvisorFixture(t, channel.TypeOpenai, false, advisorReply("application/json", http.StatusOK, advisorOpenAIReply))

	unit := decimal.NewFromFloat(0.01)
	f.client.ChannelModelPrice.Create().SetChannelID(f.channel.ID).SetModelID("test-model").SetReferenceID("ref-1").
		SetPrice(objects.ModelPrice{Items: []objects.ModelPriceItem{
			{ItemCode: objects.PriceItemCodeUsage, Pricing: objects.Pricing{Mode: objects.PricingModeUsagePerUnit, UsagePerUnit: &unit}},
			{ItemCode: objects.PriceItemCodeCompletion, Pricing: objects.Pricing{Mode: objects.PricingModeUsagePerUnit, UsagePerUnit: &unit}},
		}}).SaveX(f.ctx)

	priced, err := f.usage.ChannelService.GetChannel(f.ctx, f.channel.ID)
	require.NoError(t, err)
	f.usage.ChannelService.PreloadModelPricesForTest(f.ctx, priced)
	f.usage.ChannelService.SetEnabledChannelsForTest([]*biz.Channel{priced})

	// The person who triggers the call belongs to another company; nothing of theirs may reach the rows.
	other := f.client.Company.Create().SetName("Other Company").SaveX(f.ctx)
	otherCtx := contexts.WithCompany(f.ctx, contexts.CompanyScope{CompanyID: other.ID})
	project := createTestProject(t, otherCtx, f.client)
	user := f.client.User.Create().SetEmail("trigger@example.com").SetPassword("x").SaveX(otherCtx)
	key := f.client.APIKey.Create().SetName("k").SetKey("ah-trigger").SetUserID(user.ID).SetProjectID(project.ID).SaveX(otherCtx)
	trace := f.client.Trace.Create().SetTraceID("trigger-trace").SetProjectID(project.ID).SaveX(otherCtx)

	trigger := contexts.WithProjectID(otherCtx, project.ID)
	trigger = contexts.WithUser(trigger, user)
	trigger = contexts.WithAPIKey(trigger, key)
	trigger = contexts.WithTrace(trigger, trace)

	reply, err := f.caller.CallAIAdvisor(trigger, f.call)
	require.NoError(t, err)
	require.Equal(t, "REPLY-MARK", reply.Content)

	req := f.client.Request.Query().OnlyX(f.ctx)
	require.Zero(t, req.ProjectID)
	require.Zero(t, req.UserID)
	require.Zero(t, req.APIKeyID)
	require.Zero(t, req.TraceID)
	require.Equal(t, request.SourceAiAdvisor, req.Source)
	require.Equal(t, f.channel.ID, req.ChannelID)
	require.Equal(t, request.StatusCompleted, req.Status)

	usage := f.client.UsageLog.Query().OnlyX(f.ctx)
	require.Zero(t, usage.ProjectID)
	require.Zero(t, usage.UserID)
	require.Zero(t, usage.APIKeyID)
	require.Equal(t, usagelog.SourceAiAdvisor, usage.Source)
	require.Equal(t, f.channel.ID, usage.ChannelID)
	require.NotNil(t, usage.TotalCost)
	// 18 tokens at 0.01 per million.
	require.InDelta(t, 1.8e-7, *usage.TotalCost, 1e-12)

	// Queries are limited to the company on the context, so check both.
	require.Zero(t, f.client.Trace.Query().CountX(f.ctx))
	require.Equal(t, 1, f.client.Trace.Query().CountX(otherCtx))
	require.Zero(t, f.client.Request.Query().CountX(otherCtx))
	require.Zero(t, f.client.UsageLog.Query().CountX(otherCtx))
	for _, ctx := range []context.Context{f.ctx, otherCtx} {
		require.Zero(t, f.client.Thread.Query().CountX(ctx))
	}

	exec := f.client.RequestExecution.Query().OnlyX(f.ctx)
	for _, row := range []any{req, exec} {
		stored, err := json.Marshal(row)
		require.NoError(t, err)

		for _, mark := range []string{"SYSTEM-MARK", "USER-MARK", "REPLY-MARK"} {
			require.NotContains(t, string(stored), mark)
		}
	}
}

func TestAIAdvisorCaller_Formats(t *testing.T) {
	tests := []struct {
		name   string
		typ    channel.Type
		stream bool
		mime   string
		reply  string
		check  func(t *testing.T, body map[string]any)
	}{
		{"openai", channel.TypeOpenai, false, "application/json", advisorOpenAIReply, func(t *testing.T, body map[string]any) {
			format, _ := body["response_format"].(map[string]any)
			require.Equal(t, "json_schema", format["type"])
			schema, _ := format["json_schema"].(map[string]any)
			require.Equal(t, "advice", schema["name"])
			require.Equal(t, true, schema["strict"])
			require.NotEmpty(t, schema["schema"])
		}},
		{"anthropic", channel.TypeAnthropic, false, "application/json", advisorAnthropicReply, func(t *testing.T, body map[string]any) {
			require.EqualValues(t, 1234, body["max_tokens"])
			// This format does not carry the schema, so the structure reaches the model only through the system prompt.
			require.NotContains(t, body, "response_format")
			require.NotContains(t, body, "output_config")
			system, err := json.Marshal(body["system"])
			require.NoError(t, err)
			require.Contains(t, string(system), "SYSTEM-MARK")
		}},
		{"stream_required", channel.TypeOpenai, true, "text/event-stream", advisorStreamReply, func(t *testing.T, body map[string]any) {
			require.Equal(t, true, body["stream"])
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newAdvisorFixture(t, tt.typ, tt.stream, advisorReply(tt.mime, http.StatusOK, tt.reply))

			reply, err := f.caller.CallAIAdvisor(f.ctx, f.call)
			require.NoError(t, err)
			require.Equal(t, "REPLY-MARK", reply.Content)
			require.Positive(t, reply.PromptTokens)
			require.Positive(t, reply.CompletionTokens)

			bodies := f.received()
			require.Len(t, bodies, 1)
			tt.check(t, bodies[0])
			require.Equal(t, 1, f.client.UsageLog.Query().CountX(f.ctx))
			// Without a stored body the gateway must still recognize a complete stream.
			require.Equal(t, request.StatusCompleted, f.client.Request.Query().OnlyX(f.ctx).Status)
		})
	}
}

func TestAIAdvisorCaller_ResponseFormat(t *testing.T) {
	f := newAdvisorFixture(t, channel.TypeOpenai, false, advisorReply("application/json", http.StatusOK, advisorOpenAIReply))
	f.call.ResponseFormat = &llm.ResponseFormat{Type: "json_schema", JSONSchema: json.RawMessage(`{"name":"custom","strict":true,"schema":{"type":"object"}}`)}

	_, err := f.caller.CallAIAdvisor(f.ctx, f.call)
	require.NoError(t, err)

	format, _ := f.received()[0]["response_format"].(map[string]any)
	schema, _ := format["json_schema"].(map[string]any)
	require.Equal(t, "custom", schema["name"])
}

func TestAIAdvisorCaller_TruncatedOutput(t *testing.T) {
	const (
		plain  = `{"id":"test","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"half"},"finish_reason":"length"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
		stream = "data: {\"id\":\"test\",\"model\":\"test-model\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"half\"}}]}\n\n" +
			"data: {\"id\":\"test\",\"model\":\"test-model\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n"
	)

	t.Run("plain", func(t *testing.T) {
		f := newAdvisorFixture(t, channel.TypeOpenai, false, advisorReply("application/json", http.StatusOK, plain))
		_, err := f.caller.CallAIAdvisor(f.ctx, f.call)
		require.ErrorContains(t, err, "invalid_output")
	})
	t.Run("stream", func(t *testing.T) {
		f := newAdvisorFixture(t, channel.TypeOpenai, true, advisorReply("text/event-stream", http.StatusOK, stream))
		_, err := f.caller.CallAIAdvisor(f.ctx, f.call)
		require.ErrorContains(t, err, "invalid_output")
	})
	t.Run("stream without terminal event", func(t *testing.T) {
		cut := "data: {\"id\":\"test\",\"model\":\"test-model\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"half\"}}]}\n\n"
		f := newAdvisorFixture(t, channel.TypeOpenai, true, advisorReply("text/event-stream", http.StatusOK, cut))
		_, err := f.caller.CallAIAdvisor(f.ctx, f.call)
		require.ErrorContains(t, err, "unavailable")
	})
}

func TestAIAdvisorCaller_WrongCompany(t *testing.T) {
	f := newAdvisorFixture(t, channel.TypeOpenai, false, advisorReply("application/json", http.StatusOK, advisorOpenAIReply))
	f.call.CompanyID = f.client.Company.Create().SetName("Other Company").SaveX(f.ctx).ID

	// The trigger's own context still points at the channel's company.
	_, err := f.caller.CallAIAdvisor(f.ctx, f.call)
	require.ErrorContains(t, err, "unavailable")
	require.Empty(t, f.received())
	require.Zero(t, f.client.Request.Query().CountX(f.ctx))
}

func TestAIAdvisorCaller_ErrorsAreSanitized(t *testing.T) {
	t.Run("upstream error", func(t *testing.T) {
		f := newAdvisorFixture(t, channel.TypeOpenai, false, advisorReply("application/json", http.StatusInternalServerError, `{"error":{"message":"SENTINEL"}}`))
		_, err := f.caller.CallAIAdvisor(f.ctx, f.call)
		require.ErrorContains(t, err, "upstream_error (http 500)")
		require.NotContains(t, err.Error(), "SENTINEL")
	})
	t.Run("timeout", func(t *testing.T) {
		release := make(chan struct{})
		f := newAdvisorFixture(t, channel.TypeOpenai, false, func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		})
		// Runs before the server's own cleanup, which waits for open handlers.
		t.Cleanup(func() { close(release) })

		f.call.Timeout = time.Second
		_, err := f.caller.CallAIAdvisor(f.ctx, f.call)
		require.ErrorContains(t, err, "timeout")
	})
}

// Only the connection test asks for the upstream's reason. It reaches the caller, but no log and no table.
func TestAIAdvisorCaller_UpstreamDetail(t *testing.T) {
	const reason = "The 'x' model is not supported"

	body := `{"error":{"message":"` + reason + ` (test-key)","type":"invalid_request_error"}}`
	cases := map[string]struct {
		typ    channel.Type
		stream bool
		reply  http.HandlerFunc
		want   string
	}{
		"json error":            {reply: advisorReply("application/json", http.StatusBadRequest, body), want: reason + " ([redacted])"},
		"stream request":        {stream: true, reply: advisorReply("application/json", http.StatusBadRequest, body), want: reason + " ([redacted])"},
		"error event in stream": {stream: true, reply: advisorReply("text/event-stream", http.StatusOK, "data: "+body+"\n\n"), want: reason + " ([redacted])"},
		"anthropic json error":  {typ: channel.TypeAnthropic, reply: advisorReply("application/json", http.StatusBadRequest, body), want: reason + " ([redacted])"},
		"anthropic plain text":  {typ: channel.TypeAnthropic, reply: advisorReply("text/plain", http.StatusBadGateway, "no accounts"), want: "no accounts"},
		"anthropic html page":   {typ: channel.TypeAnthropic, reply: advisorReply("text/html", http.StatusBadGateway, "<html><body>nginx</body></html>")},
		"openai plain text":     {reply: advisorReply("text/plain", http.StatusBadGateway, "no accounts")},
		"openai html page":      {reply: advisorReply("text/html", http.StatusBadGateway, "<html><body>nginx</body></html>")},
		"no reason":             {reply: advisorReply("application/json", http.StatusBadRequest, `{}`)},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newAdvisorFixture(t, cmp.Or(tc.typ, channel.TypeOpenai), tc.stream, tc.reply)
			logs := captureGlobalLogs(t)

			_, err := f.caller.CallAIAdvisor(f.ctx, f.call)
			require.Error(t, err)
			require.Empty(t, biz.AIAdvisorErrorDetail(err), "a diagnosis never carries the reason")

			f.call.UpstreamDetail = true
			_, err = f.caller.CallAIAdvisor(f.ctx, f.call)
			require.Error(t, err)
			require.Equal(t, tc.want, biz.AIAdvisorErrorDetail(err))

			if tc.want == "" {
				return
			}

			require.NotContains(t, err.Error(), tc.want)
			require.NotContains(t, logs(), "not supported")
			require.NotContains(t, logs(), "no accounts")

			executions := f.client.RequestExecution.Query().AllX(f.ctx)
			require.Len(t, executions, 2)

			for _, execution := range executions {
				require.Equal(t, "upstream error", execution.ErrorMessage)
			}
		})
	}
}

// captureGlobalLogs writes both the main module's logs and the llm module's slog output to a file, wired as in server.go.
func captureGlobalLogs(t *testing.T) func() string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "gateway.log")
	previous := slog.Default()

	log.SetGlobalConfig(log.Config{Output: "file", File: log.FileConfig{Path: path}})
	SetupLogger(log.GetGlobalLogger())
	slog.SetDefault(log.GetGlobalLogger().AsSlog())
	t.Cleanup(func() {
		slog.SetDefault(previous)
		log.SetGlobalConfig(log.Config{})
	})

	return func() string {
		raw, err := os.ReadFile(path)
		require.NoError(t, err)

		return string(raw)
	}
}

// The gateway's retry loop logs the error of every failed attempt; an upstream may echo the prompt in it.
func TestAIAdvisorCaller_RetriesWithoutLoggingUpstreamText(t *testing.T) {
	errorBody := `{"error":{"message":"echo SENTINEL busy-marker","type":"SENTINEL","code":"SENTINEL"}}`
	cases := map[string]struct {
		stream   bool
		reply    http.HandlerFunc
		patterns []objects.RetryableErrorPattern
		calls    int
	}{
		"server error":           {reply: advisorReply("application/json", http.StatusInternalServerError, errorBody), calls: 3},
		"plain text error":       {reply: advisorReply("text/plain", http.StatusBadGateway, "SENTINEL"), calls: 3},
		"stream server error":    {stream: true, reply: advisorReply("application/json", http.StatusInternalServerError, errorBody), calls: 3},
		"error event in stream":  {stream: true, reply: advisorReply("text/event-stream", http.StatusOK, "data: "+errorBody+"\n\n")},
		"error body with 200":    {reply: advisorReply("application/json", http.StatusOK, errorBody)},
		"undecodable body":       {reply: advisorReply("application/json", http.StatusOK, "SENTINEL")},
		"channel's text pattern": {reply: advisorReply("application/json", http.StatusBadRequest, errorBody), patterns: []objects.RetryableErrorPattern{{Pattern: "busy-marker"}}, calls: 3},
		"no matching pattern":    {reply: advisorReply("application/json", http.StatusBadRequest, errorBody), patterns: []objects.RetryableErrorPattern{{Pattern: "other"}}, calls: 1},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newAdvisorFixture(t, channel.TypeOpenai, tc.stream, tc.reply)
			require.NoError(t, f.caller.systemService.SetRetryPolicy(f.ctx, &biz.RetryPolicy{Enabled: true, MaxSingleChannelRetries: 2}))

			if tc.patterns != nil {
				f.channel.Update().SetSettings(&objects.ChannelSettings{RetryableErrorPatterns: tc.patterns}).ExecX(f.ctx)
			}

			logs := captureGlobalLogs(t)

			_, err := f.caller.CallAIAdvisor(f.ctx, f.call)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "SENTINEL")
			// A 200 answer without choices is a finished request to the gateway, so it logs no failure.
			if name != "error body with 200" {
				require.Contains(t, logs(), "request process failed")
			}

			require.NotContains(t, logs(), "SENTINEL")

			if tc.calls > 0 {
				require.Len(t, f.received(), tc.calls)
			}

			for _, execution := range f.client.RequestExecution.Query().AllX(f.ctx) {
				require.NotContains(t, execution.ErrorMessage, "SENTINEL")
			}
		})
	}
}

func TestUpstreamErrorLogBody(t *testing.T) {
	err := &httpclient.Error{StatusCode: http.StatusBadRequest, Body: []byte(`{"error":{"message":"SENTINEL"}}`)}

	require.Contains(t, string(upstreamErrorLogBody(context.Background(), err)), "SENTINEL")
	require.Empty(t, upstreamErrorLogBody(contexts.WithoutBodyStorage(context.Background()), err))
}

func TestLogRedaction_KeepsOtherErrorsAndRequests(t *testing.T) {
	logs := captureGlobalLogs(t)
	upstream := fmt.Errorf("attempt: %w", pipeline.WrapUpstreamError(&llm.ResponseError{StatusCode: http.StatusBadGateway, Detail: llm.ErrorDetail{Message: "UPSTREAM-TEXT"}}))
	private := contexts.WithoutBodyStorage(context.Background())

	log.Warn(private, "private upstream", log.Cause(upstream))
	require.NotContains(t, logs(), "UPSTREAM-TEXT")
	require.Contains(t, logs(), "upstream error (http 502)")

	log.Warn(private, "private internal", log.Cause(errors.New("DATABASE-TEXT")))
	require.Contains(t, logs(), "DATABASE-TEXT")

	log.Warn(context.Background(), "ordinary upstream", log.Cause(upstream))
	require.Contains(t, logs(), "UPSTREAM-TEXT")
}
