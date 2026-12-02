// 职责: 在 PostgreSQL 上验证履历服务的 worker 生命周期：端到端写入、停止时转溢出、重启补写、临时故障恢复、
//       停止期间的并发入队，以及数据库卡住时在停止截止前完成溢出。
// 关联文件:
//   internal/server/chathistory/service.go
//   internal/server/chathistory/queue.go
//   internal/server/chathistory/spill.go
//   internal/server/chathistory/writer_pg_test.go
// 注意事项:
//   数据库不可用用 faultDriver 让事务语句返回连接错误来模拟，非事务查询（附件补偿扫描）不受影响。

package chathistory

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/chatmessage"
	"github.com/looplj/axonhub/llm"
)

type serviceEnv struct {
	*writerEnv
	meterProvider *sdkmetric.MeterProvider
	store         *memStore
}

func newServiceEnv(t *testing.T) *serviceEnv {
	t.Helper()

	client := newPGClient(t)
	ts := seedTenants(t, client)
	reader := sdkmetric.NewManualReader()

	return &serviceEnv{
		writerEnv: &writerEnv{
			t: t, client: client, ts: ts, ctx: systemCtx(client, ts.A.Company),
			dir: t.TempDir(), reader: reader,
		},
		meterProvider: sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)),
		store:         &memStore{},
	}
}

func (e *serviceEnv) config() Config {
	cfg := DefaultConfig()
	cfg.Workers = 2
	cfg.BatchSize = 50
	cfg.FlushInterval = 20 * time.Millisecond
	cfg.SpillDir = e.dir
	cfg.ObjectStore = ObjectStoreConfig{Endpoint: "minio.invalid:9000", Bucket: "chat-history", Region: "us-east-1"}

	return cfg
}

func (e *serviceEnv) newService(client *ent.Client) *Service {
	e.t.Helper()

	svc, err := NewService(e.config(), client, "postgres", nil,
		WithMeter(e.meterProvider.Meter("test")),
		withObjectStore(e.store),
		withWriterBackoff(time.Millisecond, time.Millisecond, time.Millisecond),
		withRetryDelay(10*time.Millisecond, 50*time.Millisecond),
	)
	require.NoError(e.t, err)
	require.True(e.t, svc.Enabled())

	return svc
}

func (e *serviceEnv) start(svc *Service) {
	e.t.Helper()
	require.NoError(e.t, svc.Start(context.Background()))
	e.t.Cleanup(func() { _ = svc.Stop(context.Background()) })
}

func stopWithin(t *testing.T, svc *Service, d time.Duration) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()

	require.NoError(t, svc.Stop(ctx))
}

// spillIDs returns the LLM request IDs in the shard spill files (not dead letters), in file and line order.
func spillIDs(t *testing.T, dir string) []uuid.UUID {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(dir, "w*", "*.jsonl"))
	require.NoError(t, err)

	var out []uuid.UUID

	for _, f := range files {
		fh, err := os.Open(f)
		require.NoError(t, err)

		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 1<<20), 1<<26)

		for sc.Scan() {
			var ev Event
			if json.Unmarshal(sc.Bytes(), &ev) == nil {
				out = append(out, ev.LLMRequestID)
			}
		}

		_ = fh.Close()
	}

	return out
}

func (e *serviceEnv) requestIDs(tns ...tenant) map[uuid.UUID]bool {
	e.t.Helper()

	out := map[uuid.UUID]bool{}

	for _, tn := range tns {
		for _, id := range e.client.ChatLLMRequest.Query().IDsX(systemCtx(e.client, tn.Company)) {
			out[id] = true
		}
	}

	return out
}

// rounds returns n consecutive turns of one conversation of tn's member: turn k sends u1, a1, ..., uk and answers ak.
func rounds(tn tenant, n int, sys bool) []*Event {
	var (
		msgs []llm.Message
		out  []*Event
	)

	if sys {
		msgs = append(msgs, sysMsg("be brief"))
	}

	for k := 1; k <= n; k++ {
		msgs = append(msgs, userMsg("u"+string(rune('0'+k))))
		ev := (&writerEnv{}).event(tn, "", append([]llm.Message(nil), msgs...), "a"+string(rune('0'+k)))
		out = append(out, ev)
		msgs = append(msgs, asstMsg("a"+string(rune('0'+k))))
	}

	return out
}

func TestServiceEndToEnd(t *testing.T) {
	e := newServiceEnv(t)
	svc := e.newService(e.client)
	e.start(svc)

	for _, ev := range rounds(e.ts.A, 2, true) {
		svc.Enqueue(ev)
	}

	require.Eventually(t, func() bool {
		convs, msgs, reqs, _ := e.counts()
		return convs == 1 && msgs == 5 && reqs == 2
	}, time.Second, 10*time.Millisecond)

	stopWithin(t, svc, 10*time.Second)
	require.Empty(t, spillIDs(t, e.dir))
	require.NotEmpty(t, e.store.objs, "the raw batch is archived to the object store")
}

func TestServiceStopSpillsRemaining(t *testing.T) {
	e := newServiceEnv(t)

	down := &faultDriver{Driver: e.client.Driver(), fail: func(string, any) error { return errConnLost }}
	svc := e.newService(ent.NewClient(ent.Driver(down)))
	e.start(svc)

	evs := append(rounds(e.ts.A, 3, false), rounds(e.ts.B, 3, false)...)

	want := map[uuid.UUID]bool{}
	for _, ev := range evs {
		want[ev.LLMRequestID] = true
		svc.Enqueue(ev)
	}

	time.Sleep(100 * time.Millisecond) // let the workers fail a batch at least once
	stopWithin(t, svc, 10*time.Second)

	got := map[uuid.UUID]bool{}
	for _, id := range spillIDs(t, e.dir) {
		got[id] = true
	}

	require.Equal(t, want, got)
	require.Empty(t, e.requestIDs(e.ts.A, e.ts.B))

	// A service on a reachable database replays the spill before consuming and removes the files.
	again := e.newService(e.client)
	e.start(again)

	require.Eventually(t, func() bool {
		return len(e.requestIDs(e.ts.A, e.ts.B)) == len(want)
	}, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, want, e.requestIDs(e.ts.A, e.ts.B))

	require.Eventually(t, func() bool { return len(spillIDs(t, e.dir)) == 0 }, 2*time.Second, 20*time.Millisecond)

	// Replayed in order: each tenant has one conversation with u1, a1, u2, a2, u3, a3.
	for _, tn := range []tenant{e.ts.A, e.ts.B} {
		ctx := systemCtx(e.client, tn.Company)
		require.Equal(t, 1, e.client.ChatConversation.Query().CountX(ctx))

		var texts []string
		for _, m := range e.client.ChatMessage.Query().Order(ent.Asc(chatmessage.FieldSequence)).AllX(ctx) {
			texts = append(texts, m.ContentText)
		}

		require.Equal(t, []string{"u1", "a1", "u2", "a2", "u3", "a3"}, texts)
	}

	stopWithin(t, again, 10*time.Second)
	require.Zero(t, e.sum("chat_history_dropped_total", ""))
}

// A transient database failure moves the failed batch and the memory backlog to the spill in order; they are
// written once the database is back.
func TestServiceTransientFailureSpillsAndRecovers(t *testing.T) {
	e := newServiceEnv(t)

	var failing atomic.Bool
	failing.Store(true)

	fd := &faultDriver{Driver: e.client.Driver(), fail: func(string, any) error {
		if failing.Load() {
			return errConnLost
		}

		return nil
	}}
	svc := e.newService(ent.NewClient(ent.Driver(fd)))
	e.start(svc)

	evs := rounds(e.ts.A, 4, false)
	for _, ev := range evs {
		svc.Enqueue(ev)
	}

	want := []uuid.UUID{evs[0].LLMRequestID, evs[1].LLMRequestID, evs[2].LLMRequestID, evs[3].LLMRequestID}

	require.Eventually(t, func() bool {
		return len(spillIDs(t, e.dir)) == len(want)
	}, 5*time.Second, 10*time.Millisecond)
	require.Equal(t, want, spillIDs(t, e.dir), "batch and backlog spilled in enqueue order")
	require.Empty(t, e.requestIDs(e.ts.A))

	failing.Store(false)

	require.Eventually(t, func() bool {
		_, msgs, reqs, _ := e.counts()
		return reqs == 4 && msgs == 8
	}, 5*time.Second, 20*time.Millisecond)
	require.Eventually(t, func() bool { return len(spillIDs(t, e.dir)) == 0 }, 2*time.Second, 20*time.Millisecond)

	var texts []string
	for _, m := range e.client.ChatMessage.Query().Order(ent.Asc(chatmessage.FieldSequence)).AllX(e.ctx) {
		texts = append(texts, m.ContentText)
	}

	require.Equal(t, []string{"u1", "a1", "u2", "a2", "u3", "a3", "u4", "a4"}, texts)
	require.Equal(t, 1, e.client.ChatConversation.Query().CountX(e.ctx))

	stopWithin(t, svc, 10*time.Second)
}

// Producers that keep enqueueing from before Stop until after it returns lose nothing uncounted: every event is
// written, spilled or counted in chat_history_dropped_total.
func TestServiceStopWithConcurrentProducers(t *testing.T) {
	e := newServiceEnv(t)
	svc := e.newService(e.client)
	e.start(svc)

	const producers = 4

	var (
		mu           sync.Mutex
		sent         []uuid.UUID
		duringStop   atomic.Int64
		afterStop    atomic.Int64
		wg           sync.WaitGroup
		stopStarted  = make(chan struct{})
		stopReturned = make(chan struct{})
	)

	closed := func(ch chan struct{}) bool {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}

	for p := range producers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			tn := e.ts.A
			if p%2 == 1 {
				tn = e.ts.B
			}

			for {
				// Checked before the event is built: the last iteration runs entirely after Stop returned.
				last := closed(stopReturned)
				during := !last && closed(stopStarted)

				ev := (&writerEnv{}).event(tn, "", []llm.Message{userMsg(uuid.NewString())}, "ok")
				mu.Lock()
				sent = append(sent, ev.LLMRequestID)
				mu.Unlock()
				svc.Enqueue(ev)

				switch {
				case last:
					afterStop.Add(1)
					return
				case during:
					duringStop.Add(1)
				}

				time.Sleep(time.Millisecond)
			}
		}()
	}

	time.Sleep(50 * time.Millisecond) // producers are running and the workers are writing

	close(stopStarted)
	stopWithin(t, svc, 10*time.Second)
	close(stopReturned)

	wg.Wait()

	t.Logf("sent %d, %d during Stop", len(sent), duringStop.Load())
	require.Positive(t, duringStop.Load(), "producers overlapped Stop")
	require.EqualValues(t, producers, afterStop.Load())

	kept := e.requestIDs(e.ts.A, e.ts.B)
	for _, id := range spillIDs(t, e.dir) {
		kept[id] = true
	}

	var missing int64

	for _, id := range sent {
		if !kept[id] {
			missing++
		}
	}

	// written ∪ spilled ∪ dropped == sent: what is neither written nor spilled is exactly what was counted dropped.
	require.GreaterOrEqual(t, missing, int64(producers), "events after Stop returned are not kept")
	require.Equal(t, missing, e.sum("chat_history_dropped_total", ""))
}

// hungDriver makes every transaction hang until its ctx ends, like a database that stopped answering.
type hungDriver struct {
	dialect.Driver
	entered chan struct{}
	once    sync.Once
}

func (d *hungDriver) Tx(ctx context.Context) (dialect.Tx, error) {
	d.once.Do(func() { close(d.entered) })
	<-ctx.Done()

	return nil, ctx.Err()
}

// When the database hangs at shutdown, Stop must spill the in-flight batch and the memory queue and close the
// spill before its ctx expires: fx returns at that deadline and the process exits.
func TestServiceStopSpillsBeforeDeadline(t *testing.T) {
	e := newServiceEnv(t)

	cfg := e.config()
	cfg.Workers = 1
	cfg.BatchSize = 2

	hung := &hungDriver{Driver: e.client.Driver(), entered: make(chan struct{})}
	svc, err := NewService(cfg, ent.NewClient(ent.Driver(hung)), "postgres", nil,
		WithMeter(e.meterProvider.Meter("test")),
		withObjectStore(e.store),
		withWriterBackoff(time.Millisecond, time.Millisecond, time.Millisecond),
		withRetryDelay(10*time.Millisecond, 50*time.Millisecond),
	)
	require.NoError(t, err)
	e.start(svc)

	evs := rounds(e.ts.A, 6, false)

	want := map[uuid.UUID]bool{}
	for _, ev := range evs {
		want[ev.LLMRequestID] = true
		svc.Enqueue(ev)
	}

	select {
	case <-hung.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the worker never started writing a batch")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	require.NoError(t, svc.Stop(ctx))
	require.NoError(t, ctx.Err(), "Stop must finish before its deadline")
	require.False(t, svc.spill.Append(0, evs[:1]), "the spill is closed when Stop returns")

	// Reopen the spill like the next start does: every in-flight and queued event is there.
	spill, err := OpenSpill(e.dir, cfg.Workers, cfg.SpillMaxBytes, nil)
	require.NoError(t, err)

	got := map[uuid.UUID]bool{}
	require.NoError(t, spill.Replay(context.Background(), 0, 100, func(batch []*Event) error {
		for _, ev := range batch {
			got[ev.LLMRequestID] = true
		}

		return nil
	}))
	require.NoError(t, spill.Close())

	require.Equal(t, want, got)
	require.Zero(t, e.sum("chat_history_dropped_total", ""))
}
