// 职责: 验证 WithThread / WithTrace 按优先级消费客户端会话识别结果。
// 关联文件:
//   internal/server/middleware/client_session.go
//   internal/server/middleware/thread.go
//   internal/server/middleware/trace.go

package middleware

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/internal/tracing"
	"github.com/looplj/axonhub/llm/transformer/shared"
)

const (
	csThread  = "01a2272e-32fe-7bb1-bfc8-7b17cc7535fc"
	csTurn1   = "01a2272e-33c3-7502-9999-03d57775e870"
	csTurn2   = "01a22737-3df8-7942-8298-20314c1d0254"
	csSession = "11111111-2222-4333-8444-555555555555"
)

type clientSessionHarness struct {
	router    *gin.Engine
	client    *ent.Client
	ctx       *gin.Context
	sessionID string
	traceKind trace.Kind
	apiKeyID  int
	projectID int
}

func setupClientSessionHarness(t *testing.T, config tracing.Config) *clientSessionHarness {
	t.Helper()

	router, client, traceService := setupTestTraceMiddleware(t)
	t.Cleanup(func() { _ = client.Close() })

	return newClientSessionHarness(t, config, router, client, traceService)
}

// setupPGClientSessionHarness is setupClientSessionHarness on PostgreSQL; new tests use only this one.
func setupPGClientSessionHarness(t *testing.T, config tracing.Config) *clientSessionHarness {
	t.Helper()

	router, client, traceService := setupPGTraceMiddleware(t)

	return newClientSessionHarness(t, config, router, client, traceService)
}

func newClientSessionHarness(t *testing.T, config tracing.Config, router *gin.Engine, client *ent.Client, traceService *biz.TraceService) *clientSessionHarness {
	t.Helper()

	threadService := biz.NewThreadService(client, traceService)

	ctx := authz.WithTestBypass(httptest.NewRequest(http.MethodGet, "/", nil).Context())
	ctx = ent.NewContext(ctx, client)

	testProject, err := client.Project.Create().
		SetName("test-project").
		SetStatus(project.StatusActive).
		Save(ctx)
	require.NoError(t, err)

	h := &clientSessionHarness{router: router, client: client, projectID: testProject.ID}

	router.Use(func(c *gin.Context) {
		ctx := authz.WithTestBypass(c.Request.Context())
		ctx = ent.NewContext(ctx, client)
		ctx = contexts.WithProjectID(ctx, h.projectID)
		if h.apiKeyID != 0 {
			ctx = contexts.WithAPIKey(ctx, &ent.APIKey{ID: h.apiKeyID})
		}
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	router.Use(WithClientSession(config), WithThread(config, threadService), WithTrace(config, traceService))

	handler := func(c *gin.Context) {
		h.sessionID, _ = shared.GetSessionID(c.Request.Context())
		h.traceKind = ""
		if tr, ok := contexts.GetTrace(c.Request.Context()); ok {
			h.traceKind = tr.Kind
		}
		c.Status(http.StatusOK)
	}
	router.POST("/v1/responses", handler)
	router.POST("/anthropic/v1/messages", handler)
	router.POST("/v1/chat/completions", handler)

	return h
}

func (h *clientSessionHarness) do(t *testing.T, req *http.Request) {
	t.Helper()

	w := httptest.NewRecorder()
	h.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
}

func codexMetaHeader(t *testing.T, kv map[string]string) string {
	t.Helper()

	b, err := json.Marshal(kv)
	require.NoError(t, err)

	return string(b)
}

func newCodexRequest(t *testing.T, metadata map[string]string, body string) *http.Request {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Codex-Window-Id", csThread+":0")
	req.Header.Set("X-Codex-Turn-Metadata", codexMetaHeader(t, metadata))

	return req
}

func newClaudeCodeRequest(t *testing.T, messages string) *http.Request {
	t.Helper()

	uid, err := json.Marshal(map[string]string{"device_id": "d", "account_uuid": "a", "session_id": csSession})
	require.NoError(t, err)
	uidJSON, err := json.Marshal(string(uid))
	require.NoError(t, err)

	body := `{"metadata":{"user_id":` + string(uidJSON) + `},"messages":` + messages + `}`
	req := httptest.NewRequest(http.MethodPost, "/anthropic/v1/messages", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")

	return req
}

func (h *clientSessionHarness) traces(t *testing.T) []*ent.Trace {
	t.Helper()

	ctx := authz.WithTestBypass(t.Context())
	rows, err := h.client.Trace.Query().WithThread().Order(ent.Asc(trace.FieldID)).All(ctx)
	require.NoError(t, err)

	return rows
}

func (h *clientSessionHarness) threads(t *testing.T) []*ent.Thread {
	t.Helper()

	ctx := authz.WithTestBypass(t.Context())
	rows, err := h.client.Thread.Query().All(ctx)
	require.NoError(t, err)

	return rows
}

func onOff(on bool) tracing.Config {
	return tracing.Config{
		TraceHeader:            "AH-Trace-Id",
		ThreadHeader:           "AH-Thread-Id",
		ClientSessionThreads:   on,
		ClaudeCodeTraceEnabled: true,
		CodexTraceEnabled:      true,
		OpenCodeTraceEnabled:   true,
	}
}

func TestClientSession_CodexTurnsGroupUnderOneThread(t *testing.T) {
	h := setupClientSessionHarness(t, onOff(true))

	h.do(t, newCodexRequest(t, map[string]string{"thread_id": csThread, "turn_id": csTurn1, "thread_source": "user"}, `{}`))
	h.do(t, newCodexRequest(t, map[string]string{"thread_id": csThread, "turn_id": csTurn2, "thread_source": "user"}, `{}`))

	threads := h.threads(t)
	require.Len(t, threads, 1)
	require.Equal(t, csThread, threads[0].ThreadID)

	traces := h.traces(t)
	require.Len(t, traces, 2)
	require.Equal(t, csTurn1, traces[0].TraceID)
	require.Equal(t, csTurn2, traces[1].TraceID)

	for _, tr := range traces {
		require.NotNil(t, tr.Edges.Thread)
		require.Equal(t, threads[0].ID, tr.Edges.Thread.ID)
		require.Equal(t, trace.KindUser, tr.Kind)
	}
}

func TestClientSession_AuxiliaryTraceMarked(t *testing.T) {
	h := setupClientSessionHarness(t, onOff(true))

	h.do(t, newCodexRequest(t, map[string]string{
		"thread_id":        "aux-thread",
		"parent_thread_id": csThread,
		"thread_source":    "thread_title",
		"turn_id":          csTurn1,
	}, `{}`))

	traces := h.traces(t)
	require.Len(t, traces, 1)
	require.Equal(t, csTurn1, traces[0].TraceID)
	require.Equal(t, trace.KindAuxiliary, traces[0].Kind)
	require.NotNil(t, traces[0].Edges.Thread)
	require.Equal(t, csThread, traces[0].Edges.Thread.ThreadID)
}

func TestClientSession_ContextTraceCarriesKind(t *testing.T) {
	h := setupClientSessionHarness(t, onOff(true))

	aux := map[string]string{
		"thread_id":        "aux-thread",
		"parent_thread_id": csThread,
		"thread_source":    "thread_title",
		"turn_id":          csTurn1,
	}
	h.do(t, newCodexRequest(t, aux, `{}`))
	require.Equal(t, trace.KindAuxiliary, h.traceKind)

	// The cached identity keeps the persisted kind on repeated turns.
	h.do(t, newCodexRequest(t, aux, `{}`))
	require.Equal(t, trace.KindAuxiliary, h.traceKind)

	h.do(t, newCodexRequest(t, map[string]string{"thread_id": csThread, "turn_id": csTurn2, "thread_source": "user"}, `{}`))
	require.Equal(t, trace.KindUser, h.traceKind)
}

func TestClientSession_VendorSessionIDIsClientSession(t *testing.T) {
	h := setupClientSessionHarness(t, onOff(true))

	h.do(t, newClaudeCodeRequest(t, `[{"role":"user","content":"hello"}]`))

	require.Equal(t, csSession, h.sessionID)

	traces := h.traces(t)
	require.Len(t, traces, 1)
	require.True(t, strings.HasPrefix(traces[0].TraceID, "cc-"), traces[0].TraceID)
	require.NotNil(t, traces[0].Edges.Thread)
	require.Equal(t, csSession, traces[0].Edges.Thread.ThreadID)
}

func TestClientSession_ExplicitHeadersWin(t *testing.T) {
	h := setupClientSessionHarness(t, onOff(true))

	req := newCodexRequest(t, map[string]string{"thread_id": csThread, "turn_id": csTurn1, "thread_source": "user"}, `{}`)
	req.Header.Set("AH-Thread-Id", "X")
	req.Header.Set("AH-Trace-Id", "Y")
	h.do(t, req)

	require.Equal(t, "Y", h.sessionID)

	threads := h.threads(t)
	require.Len(t, threads, 1)
	require.Equal(t, "X", threads[0].ThreadID)

	traces := h.traces(t)
	require.Len(t, traces, 1)
	require.Equal(t, "Y", traces[0].TraceID)
	require.NotNil(t, traces[0].Edges.Thread)
	require.Equal(t, "X", traces[0].Edges.Thread.ThreadID)
}

func TestClientSession_ExplicitThreadKeepsRecognizedTrace(t *testing.T) {
	h := setupClientSessionHarness(t, onOff(true))

	req := newCodexRequest(t, map[string]string{"thread_id": csThread, "turn_id": csTurn1, "thread_source": "user"}, `{}`)
	req.Header.Set("AH-Thread-Id", "X")
	h.do(t, req)

	traces := h.traces(t)
	require.Len(t, traces, 1)
	require.Equal(t, csTurn1, traces[0].TraceID)
	require.NotNil(t, traces[0].Edges.Thread)
	require.Equal(t, "X", traces[0].Edges.Thread.ThreadID)
}

func TestClientSession_SwitchOffKeepsLegacyBehaviour(t *testing.T) {
	h := setupClientSessionHarness(t, onOff(false))

	h.do(t, newCodexRequest(t, map[string]string{"session_id": csThread, "thread_id": csThread, "turn_id": csTurn1, "thread_source": "user"}, `{}`))

	require.Empty(t, h.threads(t))

	traces := h.traces(t)
	require.Len(t, traces, 1)
	require.Equal(t, csThread, traces[0].TraceID)
	require.Nil(t, traces[0].Edges.Thread)
	require.Equal(t, csThread, h.sessionID)
}

func TestClientSession_CodexWithoutTurnFallsBackToLegacyTrace(t *testing.T) {
	h := setupClientSessionHarness(t, onOff(true))

	h.do(t, newCodexRequest(t, map[string]string{"session_id": "S1", "thread_id": csThread, "thread_source": "user"}, `{}`))

	threads := h.threads(t)
	require.Len(t, threads, 1)
	require.Equal(t, csThread, threads[0].ThreadID)

	traces := h.traces(t)
	require.Len(t, traces, 1)
	require.Equal(t, "S1", traces[0].TraceID)
	require.NotNil(t, traces[0].Edges.Thread)
	require.Equal(t, threads[0].ID, traces[0].Edges.Thread.ID)
	require.Equal(t, "S1", h.sessionID)
}

func TestClientSession_PluginTraceAndThreadBeatRecognition(t *testing.T) {
	h := setupClientSessionHarness(t, onOff(true))

	req := newCodexRequest(t, map[string]string{"thread_id": "T1", "turn_id": "U1", "session_id": "T1", "thread_source": "user"}, `{}`)
	req = req.WithContext(contexts.WithPluginRequestContext(req.Context(), contexts.PluginRequestContext{ThreadID: "P-thread", TraceID: "P-trace"}))
	h.do(t, req)

	threads := h.threads(t)
	require.Len(t, threads, 1)
	require.Equal(t, "P-thread", threads[0].ThreadID)

	traces := h.traces(t)
	require.Len(t, traces, 1)
	require.Equal(t, "P-trace", traces[0].TraceID)
	require.Equal(t, "P-trace", h.sessionID)
}

func TestClientSession_ResponseTraceHeaderIsTurnID(t *testing.T) {
	config := onOff(true)
	config.ResponseTraceHeaders = []string{"AH-Trace-Id"}
	h := setupClientSessionHarness(t, config)

	req := newCodexRequest(t, map[string]string{"thread_id": csThread, "turn_id": csTurn1, "thread_source": "user"}, `{}`)
	w := httptest.NewRecorder()
	h.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, csTurn1, w.Header().Get("AH-Trace-Id"))
}

func TestClientSession_SwitchOffClaudeCodeKeepsLegacyBehaviour(t *testing.T) {
	h := setupClientSessionHarness(t, onOff(false))

	h.do(t, newClaudeCodeRequest(t, `[{"role":"user","content":"hi"}]`))

	require.Empty(t, h.threads(t))

	traces := h.traces(t)
	require.Len(t, traces, 1)
	require.Equal(t, csSession, traces[0].TraceID)
	require.Nil(t, traces[0].Edges.Thread)
}

func newPlainRequest(t *testing.T, path, body string, headers map[string]string) *http.Request {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	for k, v := range headers {
		req.Header.Set(k, v)
	}

	return req
}

func TestClientSession_OpeningGroupsUnnamedClient(t *testing.T) {
	h := setupPGClientSessionHarness(t, onOff(true))
	h.apiKeyID = 7

	h.do(t, newPlainRequest(t, "/anthropic/v1/messages", `{"messages":[{"role":"user","content":"写个排序"}]}`, nil))
	h.do(t, newPlainRequest(t, "/anthropic/v1/messages", `{"messages":[{"role":"user","content":"写个排序"},{"role":"assistant","content":"好"},{"role":"user","content":"改成降序"}]}`, nil))

	threads := h.threads(t)
	require.Len(t, threads, 1)
	require.True(t, strings.HasPrefix(threads[0].ThreadID, "gn-"))

	traces := h.traces(t)
	require.Len(t, traces, 2)

	for _, tr := range traces {
		require.NotNil(t, tr.Edges.Thread)
		require.Equal(t, threads[0].ID, tr.Edges.Thread.ID)
		require.Equal(t, trace.KindUser, tr.Kind)
	}

	require.Equal(t, threads[0].ThreadID, h.sessionID)
}

func TestClientSession_OpeningSkippedWithoutAPIKey(t *testing.T) {
	h := setupPGClientSessionHarness(t, onOff(true))
	h.do(t, newPlainRequest(t, "/v1/chat/completions", `{"messages":[{"role":"user","content":"hi"}]}`, nil))
	require.Empty(t, h.threads(t))
}

func TestClientSession_OpeningSwitchOffNoThread(t *testing.T) {
	h := setupPGClientSessionHarness(t, onOff(false))
	h.apiKeyID = 7
	h.do(t, newPlainRequest(t, "/v1/chat/completions", `{"messages":[{"role":"user","content":"hi"}]}`, nil))
	require.Empty(t, h.threads(t))
}

func TestClientSession_ExplicitThreadBeatsOpening(t *testing.T) {
	h := setupPGClientSessionHarness(t, onOff(true))
	h.apiKeyID = 7
	h.do(t, newPlainRequest(t, "/v1/chat/completions", `{"messages":[{"role":"user","content":"hi"}]}`, map[string]string{"AH-Thread-Id": "mine"}))

	threads := h.threads(t)
	require.Len(t, threads, 1)
	require.Equal(t, "mine", threads[0].ThreadID)
}

func TestClientSession_CodexSessionHeaderKeepsLegacyTrace(t *testing.T) {
	h := setupPGClientSessionHarness(t, onOff(true))
	h.apiKeyID = 7
	h.do(t, newPlainRequest(t, "/v1/responses", `{"input":[{"type":"message","role":"user","content":"hi"}]}`, map[string]string{"Session_id": "codex-sess-1"}))

	require.Empty(t, h.threads(t))
	traces := h.traces(t)
	require.Len(t, traces, 1)
	require.Equal(t, "codex-sess-1", traces[0].TraceID)
	require.Equal(t, "codex-sess-1", h.sessionID)
}

func TestClientSession_ExtraTraceBodyFieldKeepsLegacyTrace(t *testing.T) {
	config := onOff(true)
	config.ExtraTraceBodyFields = []string{"metadata.conv"}
	h := setupPGClientSessionHarness(t, config)
	h.apiKeyID = 7
	h.do(t, newPlainRequest(t, "/v1/chat/completions", `{"metadata":{"conv":"C1"},"messages":[{"role":"user","content":"hi"}]}`, nil))

	require.Empty(t, h.threads(t))
	traces := h.traces(t)
	require.Len(t, traces, 1)
	require.Equal(t, "C1", traces[0].TraceID)
}

func TestClientSession_DshTitleJoinsConversationThread(t *testing.T) {
	h := setupPGClientSessionHarness(t, onOff(true))
	h.apiKeyID = 7

	title := `{"messages":[{"role":"user","content":[{"text":"Generate the session title from this JSON array of human messages:\n[{\"seq\":8,\"text\":\"你是谁？\"}]","type":"text"}]}]}`
	first := `{"messages":[{"role":"user","content":"你是谁？"},{"role":"user","content":"<system-reminder>session</system-reminder>"}]}`

	// 起标题请求与第一轮几乎同时发出，先到后到都要落进同一个 Thread。
	h.do(t, newPlainRequest(t, "/anthropic/v1/messages", title, nil))
	require.Equal(t, trace.KindAuxiliary, h.traceKind)
	h.do(t, newPlainRequest(t, "/anthropic/v1/messages", first, nil))
	require.Equal(t, trace.KindUser, h.traceKind)

	threads := h.threads(t)
	require.Len(t, threads, 1)

	traces := h.traces(t)
	require.Len(t, traces, 2)
	require.Equal(t, trace.KindAuxiliary, traces[0].Kind)
	require.Equal(t, trace.KindUser, traces[1].Kind)

	for _, tr := range traces {
		require.Equal(t, threads[0].ID, tr.Edges.Thread.ID)
	}
}

// The same client session continued with another department's key belongs to that department as well.
func TestClientSession_SameSessionInTwoDepartments(t *testing.T) {
	requests := map[string]func(*testing.T) *http.Request{
		"claude code": func(t *testing.T) *http.Request {
			return newClaudeCodeRequest(t, `[{"role":"user","content":"hello"}]`)
		},
		"codex": func(t *testing.T) *http.Request {
			return newCodexRequest(t, map[string]string{"thread_id": csThread, "turn_id": csTurn1}, `{"input":"hello"}`)
		},
	}
	for name, newRequest := range requests {
		t.Run(name, func(t *testing.T) {
			h := setupPGClientSessionHarness(t, onOff(true))
			first := h.projectID
			second := h.client.Project.Create().SetName("second").SaveX(authz.WithTestBypass(t.Context())).ID

			h.do(t, newRequest(t))
			h.projectID = second
			h.do(t, newRequest(t))

			threadProjects := map[int]int{}
			for _, th := range h.threads(t) {
				threadProjects[th.ID] = th.ProjectID
			}
			require.Len(t, threadProjects, 2)

			var traceProjects []int
			for _, tr := range h.traces(t) {
				require.Equal(t, tr.ProjectID, threadProjects[tr.ThreadID])
				traceProjects = append(traceProjects, tr.ProjectID)
			}
			require.ElementsMatch(t, []int{first, second}, traceProjects)
		})
	}
}
