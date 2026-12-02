// 职责: 在 PostgreSQL 上验证批处理写入：整行写入、去重改写、死信、临时错误重试、sequence 和软删除级联。
// 关联文件:
//   internal/server/chathistory/writer.go
//   internal/server/chathistory/writer_apply.go
//   internal/server/chathistory/pg_helper_test.go
//   internal/server/chathistory/resolve_pg_test.go
// 注意事项:
//   冲突改写的测试通过 Writer.afterResolve 在 Resolve 之后、写入之前插入冲突行，模拟另一实例并发写入；
//   直接预先插入会被 Resolve 的历史匹配找到，测不到冲突分支。

package chathistory

import (
	"bufio"
	"context"
	stdsql "database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/chatconversation"
	"github.com/looplj/axonhub/internal/ent/chatllmattempt"
	"github.com/looplj/axonhub/internal/ent/chatllmrequest"
	"github.com/looplj/axonhub/internal/ent/chatmessage"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/schema/schematype"
	"github.com/looplj/axonhub/llm"
)

// writerEnv is a writer on a fresh PostgreSQL schema with a real spill directory and an SDK metric reader.
type writerEnv struct {
	t      *testing.T
	client *ent.Client
	ts     tenants
	ctx    context.Context // company A's worker context, for assertions
	spill  *Spill
	dir    string
	reader *sdkmetric.ManualReader
	m      *Metrics
	w      *Writer
}

func newWriterEnv(t *testing.T) *writerEnv {
	t.Helper()

	client := newPGClient(t)
	ts := seedTenants(t, client)

	reader := sdkmetric.NewManualReader()
	m, err := NewMetrics(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	require.NoError(t, err)

	dir := t.TempDir()
	sp, err := OpenSpill(dir, 1, 1<<30, m)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sp.Close() })

	e := &writerEnv{t: t, client: client, ts: ts, ctx: systemCtx(client, ts.A.Company), spill: sp, dir: dir, reader: reader, m: m}
	e.w = e.newWriter(client)

	return e
}

func (e *writerEnv) newWriter(client *ent.Client) *Writer {
	w := NewWriter(client, nil, e.spill, nil, e.m, func(context.Context) string { return "USD" })
	w.backoff = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}

	return w
}

// event builds a completed event of tn's member; out == "" means no answer.
func (e *writerEnv) event(tn tenant, external string, msgs []llm.Message, out string) *Event {
	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	ev := &Event{
		Version:         EventVersion,
		LLMRequestID:    uuid.Must(uuid.NewV7()),
		OutputMessageID: uuid.Must(uuid.NewV7()),
		CompanyID:       tn.Company.ID,
		ProjectID:       tn.Project.ID,
		UserID:          tn.Member.ID,
		APIKeyID:        &tn.APIKey.ID,
		ExternalID:      external,
		Source:          "api",
		APIFormat:       "openai/chat_completions",
		RequestedModel:  "gpt-x",
		Messages:        msgs,
		Status:          "completed",
		HTTPStatus:      200,
		Platform:        "api",
		Application:     "test-app",
		UserAgent:       "test-agent/1.0",
		StartedAt:       t0,
		FinishedAt:      t0.Add(2 * time.Second),
	}

	if out != "" {
		a := asstMsg(out)
		ev.Output = &a
		ev.OutputStatus = OutputCompleted
		ev.FinishReason = "stop"
	} else {
		ev.OutputMessageID = uuid.Nil
	}

	return ev
}

func (e *writerEnv) write(evs ...*Event) {
	e.t.Helper()
	require.NoError(e.t, e.w.WriteBatch(context.Background(), evs))
}

func (e *writerEnv) counts() (convs, msgs, reqs, attempts int) {
	e.t.Helper()

	return e.client.ChatConversation.Query().CountX(e.ctx),
		e.client.ChatMessage.Query().CountX(e.ctx),
		e.client.ChatLLMRequest.Query().CountX(e.ctx),
		e.client.ChatLLMAttempt.Query().CountX(e.ctx)
}

func (e *writerEnv) deadLines() []deadRecord {
	e.t.Helper()

	files, err := filepath.Glob(filepath.Join(e.dir, "dead", "*.jsonl"))
	require.NoError(e.t, err)

	var out []deadRecord

	for _, f := range files {
		fh, err := os.Open(f)
		require.NoError(e.t, err)

		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 1<<20), 1<<24)

		for sc.Scan() {
			var rec deadRecord
			require.NoError(e.t, json.Unmarshal(sc.Bytes(), &rec))
			out = append(out, rec)
		}

		require.NoError(e.t, sc.Err())
		_ = fh.Close()
	}

	return out
}

// sum returns the sum of the int64 counter name for data points matching app ("" = any).
func (e *writerEnv) sum(name, app string) int64 {
	e.t.Helper()

	var rm metricdata.ResourceMetrics
	require.NoError(e.t, e.reader.Collect(context.Background(), &rm))

	var n int64

	for _, sm := range rm.ScopeMetrics {
		for _, mt := range sm.Metrics {
			if mt.Name != name {
				continue
			}

			for _, dp := range mt.Data.(metricdata.Sum[int64]).DataPoints {
				if v, _ := dp.Attributes.Value("application"); app == "" || v.AsString() == app {
					n += dp.Value
				}
			}
		}
	}

	return n
}

// histogram returns count and sum of the float64 histogram name for application app.
func (e *writerEnv) histogram(name, app string) (uint64, float64) {
	e.t.Helper()

	var rm metricdata.ResourceMetrics
	require.NoError(e.t, e.reader.Collect(context.Background(), &rm))

	for _, sm := range rm.ScopeMetrics {
		for _, mt := range sm.Metrics {
			if mt.Name != name {
				continue
			}

			for _, dp := range mt.Data.(metricdata.Histogram[float64]).DataPoints {
				if v, _ := dp.Attributes.Value("application"); v.AsString() == app {
					return dp.Count, dp.Sum
				}
			}
		}
	}

	return 0, 0
}

func TestWriteBatchWritesAllRows(t *testing.T) {
	e := newWriterEnv(t)

	ev := e.event(e.ts.A, "", []llm.Message{sysMsg("be brief"), userMsg("hello")}, "hi there")
	ev.Stream = true
	ev.Parameters = json.RawMessage(`{"temperature":0.2}`)
	ev.RequestID = ptr(42)
	ev.TraceID = "trace-1"
	ev.ChannelID = ptr(9)
	ev.ChannelType = "openai"
	ev.SelectedModel = "sub2api-openai/gpt-x"
	ev.SelectedProvider = "sub2api-openai"
	ev.FirstTokenMs = ptr(int64(500))
	ev.Usage = &llm.Usage{
		PromptTokens: 100, CompletionTokens: 30, TotalTokens: 130,
		PromptTokensDetails:     &llm.PromptTokensDetails{CachedTokens: 40, WriteCachedTokens: 5},
		CompletionTokensDetails: &llm.CompletionTokensDetails{ReasoningTokens: 7},
	}
	ev.ProviderCost = ptr(0.0123)
	ev.PricingVersion = "price-ref-1"
	ev.Attempts = []Attempt{{
		Number: 1, ExecutionID: ptr(77), Provider: "sub2api-openai", Model: "gpt-x", ChannelID: ptr(9),
		Status: "completed", HTTPStatus: ptr(200), InputTokens: ptr(int64(100)), OutputTokens: ptr(int64(30)),
		ExecutionMs: 1900, FirstTokenMs: ptr(int64(480)), StartedAt: ev.StartedAt, FinishedAt: ev.FinishedAt,
	}}

	e.write(ev)

	convs, msgs, reqs, attempts := e.counts()
	require.Equal(t, []int{1, 3, 1, 1}, []int{convs, msgs, reqs, attempts})

	req := e.client.ChatLLMRequest.GetX(e.ctx, ev.LLMRequestID)
	conv := e.client.ChatConversation.Query().OnlyX(e.ctx)
	rows := e.client.ChatMessage.Query().Order(ent.Asc(chatmessage.FieldSequence)).AllX(e.ctx)

	require.Equal(t, conv.ID, req.ConversationID)
	require.EqualValues(t, 3, conv.MessageCount)
	require.True(t, conv.LastMessageAt.Equal(ev.FinishedAt), "last_message_at %v", conv.LastMessageAt)

	require.Equal(t, []int32{1, 2, 3}, []int32{rows[0].Sequence, rows[1].Sequence, rows[2].Sequence})
	require.Equal(t, []string{"system", "user", "assistant"}, []string{rows[0].Role, rows[1].Role, rows[2].Role})
	require.Equal(t, "hello", rows[1].ContentText)
	require.JSONEq(t, `[{"type":"text","text":"hello"}]`, string(rows[1].Content))

	out := rows[2]
	require.Equal(t, ev.OutputMessageID, out.ID)
	require.Equal(t, rows[1].ID, *out.ParentMessageID)
	require.Equal(t, ev.LLMRequestID, *out.LlmRequestID)
	require.Equal(t, "gpt-x", *out.ModelName)
	require.Equal(t, "sub2api-openai", *out.ModelProvider)
	require.Equal(t, "stop", *out.FinishReason)
	require.Equal(t, OutputCompleted, out.Status)

	require.Equal(t, rows[1].ID, *req.InputMessageID)
	require.Equal(t, ev.OutputMessageID, *req.OutputMessageID)
	require.Equal(t, []uuid.UUID{rows[0].ID, rows[1].ID}, req.ContextMessageIds)
	require.Equal(t, 42, *req.RequestID)
	require.Equal(t, "trace-1", *req.TraceID)
	require.Equal(t, "api", req.Source)
	require.Equal(t, "manual", *req.RoutingMode)
	require.True(t, req.Stream)
	require.JSONEq(t, `{"temperature":0.2}`, string(req.Parameters))
	require.Equal(t, "sub2api-openai", *req.SelectedProvider)
	require.Equal(t, "sub2api-openai/gpt-x", *req.SelectedModel)
	require.Equal(t, 9, *req.ChannelID)
	require.Equal(t, "openai", *req.ChannelType)
	require.False(t, req.FallbackUsed)
	require.EqualValues(t, 1, req.AttemptCount)
	require.EqualValues(t, 100, *req.InputTokens)
	require.EqualValues(t, 30, *req.OutputTokens)
	require.EqualValues(t, 130, *req.TotalTokens)
	require.EqualValues(t, 40, *req.CachedInputTokens)
	require.EqualValues(t, 5, *req.CacheWriteTokens)
	require.EqualValues(t, 7, *req.ReasoningTokens)
	require.Equal(t, "provider", *req.TokenCountSource)
	require.Equal(t, "USD", *req.Currency)
	require.InDelta(t, 0.0123, *req.ProviderCost, 1e-9)
	require.InDelta(t, 0.0123, *req.TotalCost, 1e-9)
	require.Equal(t, "price-ref-1", *req.PricingVersion)
	require.EqualValues(t, 500, *req.TimeToFirstTokenMs)
	require.EqualValues(t, 2000, *req.TotalLatencyMs)
	require.InDelta(t, 20.0, *req.OutputTokensPerSecond, 1e-9) // 30 tokens over 1.5s of generation
	require.Equal(t, "completed", req.Status)
	require.EqualValues(t, 200, *req.HTTPStatus)
	require.Equal(t, "stop", *req.FinishReason)
	require.Empty(t, req.Error)
	require.Empty(t, req.Metadata)
	require.True(t, req.StartedAt.Equal(ev.StartedAt))
	require.True(t, req.FinishedAt.Equal(ev.FinishedAt))

	at := e.client.ChatLLMAttempt.Query().OnlyX(e.ctx)
	require.Equal(t, ev.LLMRequestID, at.LlmRequestID)
	require.Equal(t, e.ts.A.Project.ID, at.ProjectID)
	require.Equal(t, 77, *at.ExecutionID)
	require.EqualValues(t, 1, at.AttemptNumber)
	require.Equal(t, "generation", at.Purpose)
	require.Equal(t, "gpt-x", *at.Model)
	require.Equal(t, "completed", at.Status)
	require.EqualValues(t, 200, *at.HTTPStatus)
	require.EqualValues(t, 1900, *at.ExecutionMs)
	require.EqualValues(t, 480, *at.TimeToFirstTokenMs)

	require.EqualValues(t, 1, e.sum("chat_history_written_total", ""))
}

func TestWriteBatchPreUpstreamFailure(t *testing.T) {
	e := newWriterEnv(t)

	ev := e.event(e.ts.A, "", []llm.Message{userMsg("hello")}, "")
	ev.Status = "failed"
	ev.HTTPStatus = 429
	ev.Error = &EventError{Stage: StagePreUpstream, Code: "quota_exceeded", Message: "quota exceeded"}

	e.write(ev)

	convs, msgs, reqs, attempts := e.counts()
	require.Equal(t, []int{1, 1, 1, 0}, []int{convs, msgs, reqs, attempts})

	req := e.client.ChatLLMRequest.GetX(e.ctx, ev.LLMRequestID)
	require.Nil(t, req.OutputMessageID)
	require.Nil(t, req.RequestID)
	require.EqualValues(t, 0, req.AttemptCount)
	require.False(t, req.FallbackUsed)
	require.Nil(t, req.InputTokens)
	require.Nil(t, req.ProviderCost)
	require.Equal(t, "failed", req.Status)
	require.JSONEq(t, `{"stage":"pre_upstream","code":"quota_exceeded","message":"quota exceeded"}`, string(req.Error))
}

func TestWriteBatchIdempotentReplay(t *testing.T) {
	e := newWriterEnv(t)

	ev1 := e.event(e.ts.A, "thread-1", []llm.Message{userMsg("u1")}, "a1")
	ev1.Attempts = []Attempt{{Number: 1, Status: "completed", StartedAt: ev1.StartedAt}}
	ev2 := e.event(e.ts.A, "thread-1", []llm.Message{userMsg("u1"), asstMsg("a1"), userMsg("u2")}, "a2")
	ev2.Attempts = []Attempt{{Number: 1, Status: "failed"}, {Number: 2, Status: "completed"}}

	e.write(ev1, ev2)

	c1, m1, r1, a1 := e.counts()
	require.Equal(t, []int{1, 4, 2, 3}, []int{c1, m1, r1, a1})

	e.write(ev1, ev2)

	c2, m2, r2, a2 := e.counts()
	require.Equal(t, []int{c1, m1, r1, a1}, []int{c2, m2, r2, a2})
	require.EqualValues(t, 4, e.client.ChatConversation.Query().OnlyX(e.ctx).MessageCount)
	require.True(t, e.client.ChatLLMRequest.GetX(e.ctx, ev2.LLMRequestID).FallbackUsed)
}

// Replaying an event that appends after the latest message (history incomplete, or no non-answer message) must
// not append its input again: after the first write the latest message is its own answer.
func TestWriteBatchIdempotentReplayAppendBranch(t *testing.T) {
	e := newWriterEnv(t)

	ev1 := e.event(e.ts.A, "thread-i", []llm.Message{userMsg("u1")}, "a1")
	ev2 := e.event(e.ts.A, "thread-i", []llm.Message{userMsg("other")}, "a2")
	ev2.HistoryIncomplete = true
	ev3 := e.event(e.ts.A, "thread-i", []llm.Message{asstMsg("a2")}, "a3")

	e.write(ev1)
	e.write(ev2)
	e.write(ev3)

	c1, m1, r1, a1 := e.counts()
	require.Equal(t, []int{1, 6, 3}, []int{c1, m1, r1}) // ev3 appends its request answer and a3

	e.write(ev2)
	e.write(ev3)

	c2, m2, r2, a2 := e.counts()
	require.Equal(t, []int{c1, m1, r1, a1}, []int{c2, m2, r2, a2})
	require.EqualValues(t, m1, e.client.ChatConversation.Query().OnlyX(e.ctx).MessageCount)
}

func TestWriteBatchConversationConflictRemaps(t *testing.T) {
	e := newWriterEnv(t)

	var existing uuid.UUID

	e.w.afterResolve = func(ctx context.Context, tx *ent.Tx, ev *Event, res *Resolution) {
		require.NotNil(t, res.NewConversation, "resolve must not see the other instance's conversation yet")

		existing = tx.ChatConversation.Create().SetID(uuid.Must(uuid.NewV7())).
			SetProjectID(ev.ProjectID).SetUserID(ev.UserID).SetExternalID(ev.ExternalID).SaveX(ctx).ID
	}

	ev := e.event(e.ts.A, "thread-x", []llm.Message{userMsg("u1")}, "a1")
	e.write(ev)

	convs, msgs, reqs, _ := e.counts()
	require.Equal(t, []int{1, 2, 1}, []int{convs, msgs, reqs})

	for _, m := range e.client.ChatMessage.Query().AllX(e.ctx) {
		require.Equal(t, existing, m.ConversationID)
	}

	require.Equal(t, existing, e.client.ChatLLMRequest.GetX(e.ctx, ev.LLMRequestID).ConversationID)
	require.EqualValues(t, 2, e.client.ChatConversation.GetX(e.ctx, existing).MessageCount)
}

func TestWriteBatchMessageConflictRemaps(t *testing.T) {
	e := newWriterEnv(t)

	var existing uuid.UUID

	e.w.afterResolve = func(ctx context.Context, tx *ent.Tx, ev *Event, res *Resolution) {
		u1 := res.NewMessages[0]
		require.Equal(t, "user", u1.Msg.Role)

		existing = tx.ChatMessage.Create().SetID(uuid.Must(uuid.NewV7())).
			SetConversationID(res.ConversationID).SetProjectID(ev.ProjectID).SetSequence(1).SetRole("user").
			SetContent(json.RawMessage(`[{"type":"text","text":"u1"}]`)).
			SetContentHash(u1.ContentHash).SetPrefixHash(u1.PrefixHash).SaveX(ctx).ID
	}

	ev := e.event(e.ts.A, "thread-y", []llm.Message{userMsg("u1")}, "a1")
	e.write(ev)

	_, msgs, _, _ := e.counts()
	require.Equal(t, 2, msgs)

	answer := e.client.ChatMessage.GetX(e.ctx, ev.OutputMessageID)
	require.Equal(t, existing, *answer.ParentMessageID)
	require.EqualValues(t, 2, answer.Sequence)

	req := e.client.ChatLLMRequest.GetX(e.ctx, ev.LLMRequestID)
	require.Equal(t, existing, *req.InputMessageID)
	require.Equal(t, []uuid.UUID{existing}, req.ContextMessageIds)
	require.EqualValues(t, 1, e.client.ChatConversation.Query().OnlyX(e.ctx).MessageCount)
}

func TestWriteBatchDeadLettersEventOfDeletedProject(t *testing.T) {
	e := newWriterEnv(t)

	gone := e.client.Project.Create().SetName("gone").SetStatus(project.StatusActive).SaveX(e.ts.A.Ctx)
	e.client.Project.DeleteOneID(gone.ID).ExecX(e.ts.A.Ctx)

	ev1 := e.event(e.ts.A, "t1", []llm.Message{userMsg("one")}, "a")
	ev2 := e.event(e.ts.A, "t2", []llm.Message{userMsg("two")}, "a")
	ev2.ProjectID = gone.ID
	ev3 := e.event(e.ts.A, "t3", []llm.Message{userMsg("three")}, "a")

	e.write(ev1, ev2, ev3)

	ids := e.client.ChatLLMRequest.Query().IDsX(e.ctx)
	require.ElementsMatch(t, []uuid.UUID{ev1.LLMRequestID, ev3.LLMRequestID}, ids)

	dead := e.deadLines()
	require.Len(t, dead, 1)
	require.Equal(t, ev2.LLMRequestID, dead[0].Event.LLMRequestID)
	require.Equal(t, ev2.Messages, dead[0].Event.Messages)
	require.NotEmpty(t, dead[0].Error)
	require.EqualValues(t, 1, e.sum("chat_history_dead_letter_total", ""))
	require.EqualValues(t, 2, e.sum("chat_history_written_total", ""))
}

func TestWriteBatchDeadLettersCrossCompanyEvent(t *testing.T) {
	e := newWriterEnv(t)

	ev := e.event(e.ts.A, "", []llm.Message{userMsg("x")}, "a")
	ev.ProjectID = e.ts.B.Project.ID

	e.write(ev)

	convs, msgs, reqs, _ := e.counts()
	require.Equal(t, []int{0, 0, 0}, []int{convs, msgs, reqs})
	require.Equal(t, 0, e.client.ChatLLMRequest.Query().CountX(systemCtx(e.client, e.ts.B.Company)))

	dead := e.deadLines()
	require.Len(t, dead, 1)
	require.Equal(t, ev.LLMRequestID, dead[0].Event.LLMRequestID)
}

// faultDriver fails transaction statements with the error fail returns (nil lets the statement run).
type faultDriver struct {
	dialect.Driver
	fail func(query string, args any) error
}

func (d *faultDriver) Tx(ctx context.Context) (dialect.Tx, error) {
	tx, err := d.Driver.Tx(ctx)
	if err != nil {
		return nil, err
	}

	return &faultTx{Tx: tx, fail: d.fail}, nil
}

type faultTx struct {
	dialect.Tx
	fail func(query string, args any) error
}

var errConnLost = &pgconn.PgError{Code: "08006", Message: "connection failure"}

func (t *faultTx) Exec(ctx context.Context, q string, args, v any) error {
	if err := t.fail(q, args); err != nil {
		return err
	}

	return t.Tx.Exec(ctx, q, args, v)
}

func (t *faultTx) Query(ctx context.Context, q string, args, v any) error {
	if err := t.fail(q, args); err != nil {
		return err
	}

	return t.Tx.Query(ctx, q, args, v)
}

func (t *faultTx) ExecContext(ctx context.Context, q string, args ...any) (stdsql.Result, error) {
	if err := t.fail(q, args); err != nil {
		return nil, err
	}

	return t.Tx.(interface {
		ExecContext(context.Context, string, ...any) (stdsql.Result, error)
	}).ExecContext(ctx, q, args...)
}

func TestWriteBatchTransientErrorReturnsError(t *testing.T) {
	t.Run("recovers after one failure", func(t *testing.T) {
		e := newWriterEnv(t)

		var calls atomic.Int32

		fd := &faultDriver{Driver: e.client.Driver(), fail: func(string, any) error {
			if calls.Add(1) == 1 {
				return errConnLost
			}

			return nil
		}}
		w := e.newWriter(ent.NewClient(ent.Driver(fd)))

		ev := e.event(e.ts.A, "", []llm.Message{userMsg("u1")}, "a1")
		require.NoError(t, w.WriteBatch(context.Background(), []*Event{ev}))

		_, msgs, reqs, _ := e.counts()
		require.Equal(t, []int{2, 1}, []int{msgs, reqs})
		require.Empty(t, e.deadLines())
	})

	t.Run("returns error when retries run out", func(t *testing.T) {
		e := newWriterEnv(t)

		fd := &faultDriver{Driver: e.client.Driver(), fail: func(string, any) error { return errConnLost }}
		w := e.newWriter(ent.NewClient(ent.Driver(fd)))

		evs := []*Event{
			e.event(e.ts.A, "", []llm.Message{userMsg("u1")}, "a1"),
			e.event(e.ts.A, "", []llm.Message{userMsg("u2")}, "a2"),
		}
		require.Error(t, w.WriteBatch(context.Background(), evs))

		convs, msgs, reqs, _ := e.counts()
		require.Equal(t, []int{0, 0, 0}, []int{convs, msgs, reqs})
		require.Empty(t, e.deadLines())
	})
}

// An unclassifiable error that keeps hitting the same event dead-letters that event; the rest are written.
func TestWriteBatchPoisonEventDeadLettered(t *testing.T) {
	e := newWriterEnv(t)

	evs := []*Event{
		e.event(e.ts.A, "", []llm.Message{userMsg("u1")}, "a1"),
		e.event(e.ts.A, "", []llm.Message{userMsg("u2")}, "a2"),
		e.event(e.ts.A, "", []llm.Message{userMsg("u3")}, "a3"),
	}
	poison := evs[1].LLMRequestID

	var hits atomic.Int32

	fd := &faultDriver{Driver: e.client.Driver(), fail: func(q string, args any) error {
		if !strings.Contains(q, "chat_llm_requests") {
			return nil
		}

		if strings.Contains(fmt.Sprint(args), poison.String()) {
			hits.Add(1)
			return errors.New("unexpected driver state")
		}

		return nil
	}}
	w := e.newWriter(ent.NewClient(ent.Driver(fd)))

	require.NoError(t, w.WriteBatch(context.Background(), evs))
	require.EqualValues(t, 4, hits.Load(), "first try plus 3 retries")

	ids := e.client.ChatLLMRequest.Query().IDsX(e.ctx)
	require.ElementsMatch(t, []uuid.UUID{evs[0].LLMRequestID, evs[2].LLMRequestID}, ids)

	dead := e.deadLines()
	require.Len(t, dead, 1)
	require.Equal(t, poison, dead[0].Event.LLMRequestID)
}

// A panic while writing one event rolls back to its savepoint and dead-letters it.
func TestWriteBatchPanicDeadLettersEvent(t *testing.T) {
	e := newWriterEnv(t)

	e.w.afterResolve = func(_ context.Context, _ *ent.Tx, ev *Event, _ *Resolution) {
		if ev.ExternalID == "boom" {
			panic("boom")
		}
	}

	ev1 := e.event(e.ts.A, "boom", []llm.Message{userMsg("u1")}, "a1")
	ev2 := e.event(e.ts.A, "ok", []llm.Message{userMsg("u2")}, "a2")

	e.write(ev1, ev2)

	require.Equal(t, []uuid.UUID{ev2.LLMRequestID}, e.client.ChatLLMRequest.Query().IDsX(e.ctx))
	require.Equal(t, 1, e.client.ChatConversation.Query().CountX(e.ctx))

	dead := e.deadLines()
	require.Len(t, dead, 1)
	require.Equal(t, ev1.LLMRequestID, dead[0].Event.LLMRequestID)
	require.Contains(t, dead[0].Error, "panic")
}

// A dead letter that cannot be written loses the event, so it is counted as dropped.
func TestWriteBatchDeadLetterFailureCountsDropped(t *testing.T) {
	e := newWriterEnv(t)

	dead := filepath.Join(e.dir, "dead")
	require.NoError(t, os.RemoveAll(dead))
	require.NoError(t, os.WriteFile(dead, []byte("not a directory"), 0o600))

	ev := e.event(e.ts.A, "", []llm.Message{userMsg("x")}, "a")
	ev.ProjectID = e.ts.B.Project.ID

	e.write(ev)

	require.EqualValues(t, 1, e.sum("chat_history_dropped_total", ""))
	require.EqualValues(t, 0, e.sum("chat_history_dead_letter_total", ""))
}

// A request without any input message stores NULL, not the zero UUID, in input_message_id.
func TestWriteBatchAnswerOnlyRequestHasNullInput(t *testing.T) {
	e := newWriterEnv(t)

	ev := e.event(e.ts.A, "", nil, "answer only")
	e.write(ev)

	req := e.client.ChatLLMRequest.GetX(e.ctx, ev.LLMRequestID)
	require.Nil(t, req.InputMessageID)
	require.Empty(t, req.ContextMessageIds)
	require.Equal(t, ev.OutputMessageID, *req.OutputMessageID)

	answer := e.client.ChatMessage.GetX(e.ctx, ev.OutputMessageID)
	require.Nil(t, answer.ParentMessageID)
	require.Equal(t, 0, e.client.ChatLLMRequest.Query().Where(chatllmrequest.InputMessageID(uuid.Nil)).CountX(e.ctx))
}

// NUL bytes and invalid UTF-8 from clients are stripped from stored text and jsonb (PostgreSQL rejects both),
// while hashes stay computed from the original message, so the next turn still matches the stored history.
func TestWriteBatchStripsNULAndInvalidUTF8(t *testing.T) {
	e := newWriterEnv(t)

	bad := "he\x00llo \xff"
	u1 := userMsg(bad)
	call := toolCallMsg("c1", "lookup", `{"q":"a\u0000b"}`)
	res := toolResultMsg("c1", "res\x00ult")

	ev1 := e.event(e.ts.A, "thread\x00nul", []llm.Message{u1, call, res}, "ans\x00wer")
	ev1.Parameters = json.RawMessage(`{"stop":"\u0000"}`)
	ev1.Error = &EventError{Stage: StageUpstream, Message: "bad\x00 thing"}
	ev1.Attempts = []Attempt{{Number: 1, Status: "failed", Error: &EventError{Message: "x\x00y"}}}
	ev1.TraceID = "tr\x00ace"
	ev1.UserAgent = "agent\x00/1"

	ev2 := e.event(e.ts.A, "thread\x00nul", []llm.Message{u1, call, res, asstMsg("ans\x00wer"), userMsg("next")}, "a2")

	e.write(ev1, ev2)
	require.Empty(t, e.deadLines())

	// ev2 matched the stored history: only "next" and its answer are new.
	_, msgs, reqs, _ := e.counts()
	require.Equal(t, []int{6, 2}, []int{msgs, reqs})

	stored := e.client.ChatMessage.Query().Where(chatmessage.Role("user")).Order(ent.Asc(chatmessage.FieldSequence)).FirstX(e.ctx)
	require.Equal(t, ContentHash(u1), stored.ContentHash)
	require.Equal(t, "hello \uFFFD", stored.ContentText)
	require.False(t, jsonHasNUL(t, stored.Content))

	for _, m := range e.client.ChatMessage.Query().AllX(e.ctx) {
		require.False(t, jsonHasNUL(t, m.Content))
		require.NotContains(t, m.ContentText, "\x00")
	}

	// The tool call keeps its arguments text: there the client sent the six characters \u0000, not a NUL.
	callRow := e.client.ChatMessage.Query().Where(chatmessage.Role("assistant")).Order(ent.Asc(chatmessage.FieldSequence)).FirstX(e.ctx)
	require.Contains(t, string(callRow.Content), `a\\u0000b`)

	conv := e.client.ChatConversation.Query().OnlyX(e.ctx)
	require.Equal(t, "threadnul", *conv.ExternalID)

	req := e.client.ChatLLMRequest.GetX(e.ctx, ev1.LLMRequestID)
	require.Equal(t, "trace", *req.TraceID)
	require.False(t, jsonHasNUL(t, req.Parameters))
	require.False(t, jsonHasNUL(t, req.Error))
	require.JSONEq(t, `{"stage":"upstream","message":"bad thing"}`, string(req.Error))
	require.False(t, jsonHasNUL(t, e.client.ChatLLMAttempt.Query().OnlyX(e.ctx).Error))
}

// jsonHasNUL reports whether any decoded string or key in b contains a NUL character.
func jsonHasNUL(t *testing.T, b []byte) bool {
	t.Helper()

	var v any
	require.NoError(t, json.Unmarshal(b, &v))

	var walk func(any) bool
	walk = func(v any) bool {
		switch x := v.(type) {
		case string:
			return strings.ContainsRune(x, 0)
		case []any:
			return slices.ContainsFunc(x, walk)
		case map[string]any:
			for k, val := range x {
				if strings.ContainsRune(k, 0) || walk(val) {
					return true
				}
			}
		}

		return false
	}

	return walk(v)
}

// A real PostgreSQL error inside one event aborts the transaction; ROLLBACK TO SAVEPOINT must recover it so the
// later events of the batch still commit.
func TestWriteBatchRecoversFromPGErrorInEvent(t *testing.T) {
	e := newWriterEnv(t)

	// For the second event, occupy the primary key of its first new message with an unrelated row. The insert's
	// ON CONFLICT target is (conversation_id, prefix_hash), so the key clash raises a genuine 23505.
	e.w.afterResolve = func(ctx context.Context, tx *ent.Tx, ev *Event, res *Resolution) {
		if ev.ExternalID != "clash" {
			return
		}

		tx.ChatMessage.Create().SetID(res.NewMessages[0].ID).SetConversationID(uuid.Must(uuid.NewV7())).
			SetProjectID(ev.ProjectID).SetSequence(1).SetRole("user").SetContent(json.RawMessage(`[]`)).
			SetContentHash(hash64()[:64]).SetPrefixHash(hash64()[:64]).SaveX(ctx)
	}

	ev1 := e.event(e.ts.A, "one", []llm.Message{userMsg("u1")}, "a1")
	ev2 := e.event(e.ts.A, "clash", []llm.Message{userMsg("u2")}, "a2")
	ev3 := e.event(e.ts.A, "three", []llm.Message{userMsg("u3")}, "a3")

	e.write(ev1, ev2, ev3)

	ids := e.client.ChatLLMRequest.Query().IDsX(e.ctx)
	require.ElementsMatch(t, []uuid.UUID{ev1.LLMRequestID, ev3.LLMRequestID}, ids)
	require.Equal(t, 4, e.client.ChatMessage.Query().CountX(e.ctx), "the clashing row was rolled back with the event")

	dead := e.deadLines()
	require.Len(t, dead, 1)
	require.Equal(t, ev2.LLMRequestID, dead[0].Event.LLMRequestID)
	require.Contains(t, dead[0].Error, "23505")
}

func TestWriteBatchSequenceAndCounts(t *testing.T) {
	e := newWriterEnv(t)

	ev1 := e.event(e.ts.A, "", []llm.Message{sysMsg("s"), userMsg("u1")}, "a1")
	ev2 := e.event(e.ts.A, "", []llm.Message{sysMsg("s"), userMsg("u1"), asstMsg("a1"), userMsg("u2")}, "a2")

	// Both turns in one batch: the second must see the first's uncommitted rows.
	e.write(ev1, ev2)

	conv := e.client.ChatConversation.Query().OnlyX(e.ctx)
	require.EqualValues(t, 5, conv.MessageCount)

	rows := e.client.ChatMessage.Query().Order(ent.Asc(chatmessage.FieldSequence)).AllX(e.ctx)
	require.Len(t, rows, 5)

	var seqs []int32

	for i, r := range rows {
		seqs = append(seqs, r.Sequence)
		if i > 0 {
			require.True(t, r.CreatedAt.After(rows[i-1].CreatedAt), "created_at must increase with sequence")
		}
	}

	require.Equal(t, []int32{1, 2, 3, 4, 5}, seqs)
	require.Equal(t, ev2.OutputMessageID, rows[4].ID)
	require.Equal(t, rows[3].ID, *rows[4].ParentMessageID)
	require.Equal(t, ev1.OutputMessageID, *rows[3].ParentMessageID)
}

func TestWriteBatchAnchoredMetrics(t *testing.T) {
	e := newWriterEnv(t)

	ev1 := e.event(e.ts.A, "thread-a", []llm.Message{sysMsg("time 1"), userMsg("u1")}, "a1")
	ev1.Application = "x"
	ev2 := e.event(e.ts.A, "thread-a", []llm.Message{sysMsg("time 2"), userMsg("u1"), asstMsg("a1"), userMsg("u2")}, "a2")
	ev2.Application = "x"

	e.write(ev1, ev2)

	require.EqualValues(t, 1, e.sum("chat_history_anchored_total", "x"))

	req := e.client.ChatLLMRequest.GetX(e.ctx, ev2.LLMRequestID)
	require.JSONEq(t, `{"anchored":true,"unmatched_context_count":1}`, string(req.Metadata))

	// ev1 stores 2 of 2 non-answer messages, ev2 stores 1 (u2) of 3.
	count, sum := e.histogram("chat_history_stored_message_ratio", "x")
	require.EqualValues(t, 2, count)
	require.InDelta(t, 1+1.0/3, sum, 1e-9)
}

func TestWriteBatchRequestMetadataFlags(t *testing.T) {
	e := newWriterEnv(t)

	ev1 := e.event(e.ts.A, "thread-r", []llm.Message{userMsg("u1")}, "a1")
	ev2 := e.event(e.ts.A, "thread-r", []llm.Message{userMsg("other")}, "a2")
	ev2.HistoryIncomplete = true

	e.write(ev1, ev2)

	req := e.client.ChatLLMRequest.GetX(e.ctx, ev2.LLMRequestID)
	require.JSONEq(t, `{"history_incomplete":true}`, string(req.Metadata))
}

func TestSoftDeleteConversationCascades(t *testing.T) {
	e := newWriterEnv(t)

	gone := writeHistory(t, e.client, e.ts.A.Company, e.ts.A.Project, e.ts.A.Member)
	kept := writeHistory(t, e.client, e.ts.A.Company, e.ts.A.Project, e.ts.A.Member)

	require.NoError(t, SoftDeleteConversation(e.ctx, e.client, gone.Conversation))

	ctx := e.ctx
	require.False(t, e.client.ChatConversation.Query().Where(chatconversation.ID(gone.Conversation)).ExistX(ctx))
	require.False(t, e.client.ChatMessage.Query().Where(chatmessage.ID(gone.Message)).ExistX(ctx))
	require.False(t, e.client.ChatLLMRequest.Query().Where(chatllmrequest.ID(gone.LLMRequest)).ExistX(ctx))
	require.False(t, e.client.ChatLLMAttempt.Query().Where(chatllmattempt.ID(gone.LLMAttempt)).ExistX(ctx))
	require.Equal(t, 1, e.client.ChatAttachment.Query().CountX(ctx))
	require.Equal(t, 1, e.client.ChatClassification.Query().CountX(ctx))
	require.Equal(t, 1, e.client.ChatFeedback.Query().CountX(ctx))

	all := schematype.SkipSoftDelete(ctx)
	require.Positive(t, e.client.ChatConversation.GetX(all, gone.Conversation).DeletedAt)
	require.Positive(t, e.client.ChatMessage.GetX(all, gone.Message).DeletedAt)
	require.Positive(t, e.client.ChatAttachment.GetX(all, gone.Attachment).DeletedAt)
	require.Positive(t, e.client.ChatLLMRequest.GetX(all, gone.LLMRequest).DeletedAt)
	require.Positive(t, e.client.ChatLLMAttempt.GetX(all, gone.LLMAttempt).DeletedAt)
	require.Positive(t, e.client.ChatClassification.GetX(all, gone.Classification).DeletedAt)
	require.Positive(t, e.client.ChatFeedback.GetX(all, gone.Feedback).DeletedAt)

	// The other conversation is untouched.
	require.Zero(t, e.client.ChatConversation.GetX(ctx, kept.Conversation).DeletedAt)
	require.Zero(t, e.client.ChatAttachment.GetX(ctx, kept.Attachment).DeletedAt)
	require.Zero(t, e.client.ChatFeedback.GetX(ctx, kept.Feedback).DeletedAt)
}
