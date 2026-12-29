// 职责: 验证带"不保存正文"标记的请求在全局开启正文存储时，仍不落库请求、响应、分块和上游错误原文。
// 关联文件:
//   internal/contexts/body_storage.go
//   internal/server/biz/request.go
// 遵循的 Rules:
//   .agents/rules/biz-services.md

package biz

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/requestexecution"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
)

const bodyStorageSentinel = "SENTINEL"

// recordExchange stores one full request and execution whose every body, header and chunk holds the sentinel.
func recordExchange(t *testing.T, svc *RequestService, client *ent.Client, ctx context.Context) (string, *ent.Request, *ent.RequestExecution) {
	t.Helper()

	body := []byte(`{"prompt":"` + bodyStorageSentinel + `"}`)
	headers := http.Header{"X-Echo": {bodyStorageSentinel}}
	chunk := &httpclient.StreamEvent{Data: body}
	metrics := &LatencyMetrics{LatencyMs: lo.ToPtr(int64(42))}
	ch := &Channel{Channel: client.Channel.Create().SetType("openai").SetName("c").SetBaseURL("https://x.test").
		SetCredentials(objects.ChannelCredentials{APIKey: "k"}).
		SetSupportedModels([]string{"m"}).SetDefaultTestModel("m").SaveX(ctx)}

	req, err := svc.CreateRequest(ctx, &llm.Request{Model: "m"}, &httpclient.Request{Body: body, Headers: headers}, llm.APIFormatOpenAIChatCompletion)
	require.NoError(t, err)
	exec, err := svc.CreateRequestExecution(ctx, ch, "m", req, httpclient.Request{Body: body, Headers: headers}, llm.APIFormatOpenAIChatCompletion, false)
	require.NoError(t, err)

	require.NoError(t, svc.UpdateRequestExecutionFinalized(ctx, exec, requestexecution.StatusCompleted, "", "ext", json.RawMessage(body), metrics, "", headers, chunk))
	require.NoError(t, svc.UpdateRequestFinalized(ctx, req, request.StatusCompleted, "ext", json.RawMessage(body), metrics, headers, chunk))

	req = client.Request.GetX(ctx, req.ID)
	exec = client.RequestExecution.GetX(ctx, exec.ID)
	stored, err := json.Marshal([]any{
		req.RequestBody, req.ResponseBody, req.ResponseChunks, req.RequestHeaders, req.ResponseHeaders,
		exec.RequestBody, exec.ResponseBody, exec.ResponseChunks, exec.RequestHeaders, exec.ResponseHeaders,
	})
	require.NoError(t, err)

	return string(stored), req, exec
}

func setupBodyStorage(t *testing.T) (*RequestService, *ent.Client, context.Context) {
	t.Helper()

	svc, client, ctx := setupTestRequestService(t)
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, svc.SystemService.SetStoragePolicy(ctx, &StoragePolicy{StoreChunks: true, StoreRequestBody: true, StoreResponseBody: true}))

	return svc, client, ctx
}

func TestBodyStorageDisabled_StoresNoBodies(t *testing.T) {
	svc, client, ctx := setupBodyStorage(t)

	stored, req, exec := recordExchange(t, svc, client, contexts.WithoutBodyStorage(ctx))
	require.NotContains(t, stored, bodyStorageSentinel)
	require.Equal(t, request.StatusCompleted, req.Status)
	require.Equal(t, requestexecution.StatusCompleted, exec.Status)
	require.Equal(t, "m", req.ModelID)
	require.EqualValues(t, 42, *req.MetricsLatencyMs)
	require.EqualValues(t, 42, *exec.MetricsLatencyMs)

	policy, err := svc.SystemService.StoragePolicy(ctx)
	require.NoError(t, err)
	require.True(t, policy.StoreRequestBody && policy.StoreResponseBody && policy.StoreChunks, "the shared policy must stay untouched")
}

func TestBodyStorageDisabled_DropsUpstreamErrorText(t *testing.T) {
	svc, client, ctx := setupBodyStorage(t)
	_, _, exec := recordExchange(t, svc, client, ctx)
	off := contexts.WithoutBodyStorage(ctx)
	text := "bad prompt: " + bodyStorageSentinel

	require.NoError(t, svc.UpdateRequestExecutionFailed(off, exec.ID, text, &ExecutionErrorInfo{StatusCode: lo.ToPtr(400)}))
	got := client.RequestExecution.GetX(ctx, exec.ID)
	require.Equal(t, "upstream error", got.ErrorMessage)
	require.EqualValues(t, 400, *got.ResponseStatusCode)

	require.NoError(t, svc.UpdateRequestExecutionFinalized(off, exec, requestexecution.StatusFailed, text, "", nil, nil, "", nil))
	require.Equal(t, "upstream error", client.RequestExecution.GetX(ctx, exec.ID).ErrorMessage)
}

func TestBodyStorage_DefaultUnchanged(t *testing.T) {
	svc, client, ctx := setupBodyStorage(t)

	stored, _, exec := recordExchange(t, svc, client, ctx)
	require.Contains(t, stored, bodyStorageSentinel)

	require.NoError(t, svc.UpdateRequestExecutionFailed(ctx, exec.ID, "plain reason", nil))
	require.Equal(t, "plain reason", client.RequestExecution.GetX(ctx, exec.ID).ErrorMessage)
}
