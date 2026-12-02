// 职责: 验证分片队列的分片、条数与字节上限、溢出路由、丢弃和非阻塞入队。
// 关联文件:
//
//	internal/server/chathistory/queue.go
//	internal/server/chathistory/spill.go
package chathistory

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/llm"
)

// sizedEvent 构造 ApproxBytes 恰好等于 size 的事件（size >= 1024+len("user")）。
func sizedEvent(t *testing.T, projectID, userID int, size int64) *Event {
	t.Helper()

	role := "user"
	n := size - 1024 - int64(len(role))
	require.GreaterOrEqual(t, n, int64(0))

	content := strings.Repeat("x", int(n))
	ev := &Event{
		Version:      EventVersion,
		LLMRequestID: uuid.New(),
		ProjectID:    projectID,
		UserID:       userID,
		Messages:     []llm.Message{{Role: role, Content: llm.MessageContent{Content: &content}}},
	}
	require.Equal(t, size, ev.ApproxBytes())

	return ev
}

func smallEvent(projectID, userID int) *Event {
	return &Event{Version: EventVersion, LLMRequestID: uuid.New(), ProjectID: projectID, UserID: userID}
}

func newTestQueue(t *testing.T, cfg Config, spillMax int64) (*Queue, *Spill, *Metrics) {
	t.Helper()

	m, err := NewMetrics(nil)
	require.NoError(t, err)

	if cfg.Workers <= 0 {
		cfg.Workers = 1
	}

	sp, err := OpenSpill(t.TempDir(), cfg.Workers, spillMax, m)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sp.Close() })

	return NewQueue(cfg, sp, m), sp, m
}

func replayAll(t *testing.T, sp *Spill, shard int) []*Event {
	t.Helper()

	var got []*Event

	require.NoError(t, sp.Replay(context.Background(), shard, 100, func(evs []*Event) error {
		got = append(got, evs...)
		return nil
	}))

	return got
}

func ids(evs []*Event) []uuid.UUID {
	out := make([]uuid.UUID, len(evs))
	for i, ev := range evs {
		out[i] = ev.LLMRequestID
	}

	return out
}

func TestQueueSameUserSameShard(t *testing.T) {
	q, _, _ := newTestQueue(t, Config{QueueSize: 100, QueueMaxBytes: 1 << 30, Workers: 4}, 1<<30)
	require.Equal(t, 4, q.Shards())

	ev1 := smallEvent(7, 42)
	ev2 := smallEvent(7, 42)
	q.Enqueue(ev1)
	q.Enqueue(ev2)

	shard := int(ev1.ShardKey() % 4)

	got := q.Batch(context.Background(), shard, 10, 10*time.Millisecond)
	require.Equal(t, []uuid.UUID{ev1.LLMRequestID, ev2.LLMRequestID}, ids(got))

	for s := 0; s < 4; s++ {
		if s == shard {
			continue
		}

		require.Empty(t, q.Batch(context.Background(), s, 10, 0))
	}
}

func TestQueueSpillsWhenCountExceeded(t *testing.T) {
	q, sp, _ := newTestQueue(t, Config{QueueSize: 2, QueueMaxBytes: 1 << 30, Workers: 1}, 1<<30)

	evs := []*Event{smallEvent(1, 1), smallEvent(1, 1), smallEvent(1, 1)}
	for _, ev := range evs {
		q.Enqueue(ev)
	}

	require.True(t, sp.Pending(0))

	mem := q.Batch(context.Background(), 0, 10, 0)
	require.Equal(t, ids(evs[:2]), ids(mem))
	require.Equal(t, ids(evs[2:]), ids(replayAll(t, sp, 0)))
	require.False(t, sp.Pending(0))
}

func TestQueueSpillsWhenByteBudgetExceeded(t *testing.T) {
	q, sp, _ := newTestQueue(t, Config{QueueSize: 100, QueueMaxBytes: 2 << 20, Workers: 1}, 1<<30)

	evs := []*Event{
		sizedEvent(t, 1, 1, 1<<20),
		sizedEvent(t, 1, 1, 1<<20),
		sizedEvent(t, 1, 1, 1<<20),
	}
	for _, ev := range evs {
		q.Enqueue(ev)
	}

	require.LessOrEqual(t, q.memBytes(0), int64(2<<20))
	require.True(t, sp.Pending(0))

	mem := q.Batch(context.Background(), 0, 10, 0)
	require.Equal(t, ids(evs[:2]), ids(mem))
	require.Equal(t, int64(0), q.memBytes(0))
	require.Equal(t, ids(evs[2:]), ids(replayAll(t, sp, 0)))
}

func TestQueueRoutesToSpillWhilePending(t *testing.T) {
	q, sp, _ := newTestQueue(t, Config{QueueSize: 1, QueueMaxBytes: 1 << 30, Workers: 1}, 1<<30)

	e1, e2, e3, e4 := smallEvent(1, 1), smallEvent(1, 1), smallEvent(1, 1), smallEvent(1, 1)
	q.Enqueue(e1) // 内存
	q.Enqueue(e2) // 条数超限 → 溢出

	require.Equal(t, []uuid.UUID{e1.LLMRequestID}, ids(q.Batch(context.Background(), 0, 10, 0)))

	// 内存已空，但分片还有待补写数据，新事件必须进溢出文件。
	q.Enqueue(e3)
	q.Enqueue(e4)
	require.Empty(t, q.Batch(context.Background(), 0, 10, 0))

	require.Equal(t, ids([]*Event{e2, e3, e4}), ids(replayAll(t, sp, 0)))
	require.False(t, sp.Pending(0))

	// 补写追平后回到内存。
	e5 := smallEvent(1, 1)
	q.Enqueue(e5)
	require.Equal(t, []uuid.UUID{e5.LLMRequestID}, ids(q.Batch(context.Background(), 0, 10, 0)))
}

func TestQueueDropsWhenSpillFull(t *testing.T) {
	q, sp, _ := newTestQueue(t, Config{QueueSize: 1, QueueMaxBytes: 1 << 30, Workers: 1}, 100)

	q.Enqueue(smallEvent(1, 1))
	q.Enqueue(smallEvent(1, 1)) // 溢出上限 100 字节，必然放不下

	require.Equal(t, int64(1), q.droppedCount())
	require.False(t, sp.Pending(0))
}

func TestQueueEnqueueNeverBlocks(t *testing.T) {
	cfg := DefaultConfig()
	q, _, _ := newTestQueue(t, cfg, cfg.SpillMaxBytes)

	start := time.Now()

	for i := 0; i < 100_000; i++ {
		q.Enqueue(smallEvent(i%50, i%13))
	}

	require.Less(t, time.Since(start), time.Second)
}

func TestQueueBatchWaitsForMaxOrTimeout(t *testing.T) {
	q, _, _ := newTestQueue(t, Config{QueueSize: 100, QueueMaxBytes: 1 << 30, Workers: 1}, 1<<30)

	for i := 0; i < 5; i++ {
		q.Enqueue(smallEvent(1, 1))
	}

	require.Len(t, q.Batch(context.Background(), 0, 3, time.Hour), 3)

	start := time.Now()
	got := q.Batch(context.Background(), 0, 10, 50*time.Millisecond)
	require.Len(t, got, 2)
	require.GreaterOrEqual(t, time.Since(start), 40*time.Millisecond)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.Empty(t, q.Batch(ctx, 0, 10, time.Hour))
}

func TestQueueSpillBacklogKeepsOrderWithConcurrentEnqueue(t *testing.T) {
	q, sp, _ := newTestQueue(t, Config{QueueSize: 10000, QueueMaxBytes: 1 << 30, Workers: 1}, 1<<30)

	var all []*Event

	for i := 0; i < 3; i++ {
		ev := smallEvent(1, 1)
		all = append(all, ev)
		q.Enqueue(ev)
	}

	b := q.Batch(context.Background(), 0, 3, 0)
	require.Len(t, b, 3)

	for i := 0; i < 5; i++ {
		ev := smallEvent(1, 1)
		all = append(all, ev)
		q.Enqueue(ev)
	}

	ns := make([]*Event, 500)
	for i := range ns {
		ns[i] = smallEvent(1, 1)
	}

	all = append(all, ns...)

	started := make(chan struct{})
	done := make(chan struct{})

	go func() {
		defer close(done)

		for i, ev := range ns {
			q.Enqueue(ev)

			if i == 0 {
				close(started)
			}
		}
	}()

	<-started
	require.True(t, q.SpillBacklog(0, b)) // 写库失败的批次 B
	<-done

	require.Empty(t, q.Batch(context.Background(), 0, 1000, 0))
	require.Equal(t, ids(all), ids(replayAll(t, sp, 0)))
}

func TestQueueSpillBacklogGoesBeforeExistingSpill(t *testing.T) {
	q, sp, _ := newTestQueue(t, Config{QueueSize: 2, QueueMaxBytes: 1 << 30, Workers: 1}, 1<<30)

	m1, m2, m3, s1 := smallEvent(1, 1), smallEvent(1, 1), smallEvent(1, 1), smallEvent(1, 1)
	q.Enqueue(m1)
	q.Enqueue(m2)
	q.Enqueue(s1) // 条数超限 → 溢出，分片进入待补写

	b := q.Batch(context.Background(), 0, 1, 0)
	require.Equal(t, []uuid.UUID{m1.LLMRequestID}, ids(b))

	q.Enqueue(m3) // 待补写期间 → 溢出队尾

	require.True(t, q.SpillBacklog(0, b))
	require.Equal(t, ids([]*Event{m1, m2, s1, m3}), ids(replayAll(t, sp, 0)))
}

func TestQueueDrainToSpillOnStopReplaysMemoryFirst(t *testing.T) {
	dir := t.TempDir()

	m, err := NewMetrics(nil)
	require.NoError(t, err)

	sp, err := OpenSpill(dir, 1, 1<<30, m)
	require.NoError(t, err)

	q := NewQueue(Config{QueueSize: 2, QueueMaxBytes: 1 << 30, Workers: 1}, sp, m)

	evs := []*Event{smallEvent(1, 1), smallEvent(1, 1), smallEvent(1, 1), smallEvent(1, 1)}
	for _, ev := range evs {
		q.Enqueue(ev) // 前两个进内存，后两个溢出
	}

	require.True(t, sp.Pending(0))
	require.True(t, q.DrainToSpill(0))
	require.Empty(t, q.Batch(context.Background(), 0, 10, 0))
	require.NoError(t, sp.Close())

	sp2 := openTestSpill(t, dir, 1, 1<<30)
	require.Equal(t, ids(evs), ids(replayAll(t, sp2, 0)))
}

func TestQueueEnqueueAcceptedWhileLargeBacklogBuffered(t *testing.T) {
	q, sp, _ := newTestQueue(t, Config{QueueSize: 2000, QueueMaxBytes: 1 << 30, Workers: 1}, 1<<30)

	backlog := make([]*Event, 1500)
	for i := range backlog {
		backlog[i] = smallEvent(1, 1)
		q.Enqueue(backlog[i])
	}

	// 写入器还没写完队头段时，新事件也要被溢出接收，而不是因为缓冲区计数被积压占满而丢弃。
	resume := pauseWriterT(t, sp, 0)
	require.True(t, q.SpillBacklog(0, nil))

	news := []*Event{smallEvent(1, 1), smallEvent(1, 1)}
	for _, ev := range news {
		q.Enqueue(ev)
	}

	require.Equal(t, int64(0), q.droppedCount())

	resume()
	require.Equal(t, ids(append(backlog, news...)), ids(replayAll(t, sp, 0)))
}

func TestQueueStopAcceptingRoutesToSpillAfterMemory(t *testing.T) {
	q, sp, _ := newTestQueue(t, Config{QueueSize: 10, QueueMaxBytes: 1 << 30, Workers: 1}, 1<<30)

	first := smallEvent(1, 1)
	q.Enqueue(first)
	require.False(t, sp.Pending(0))

	q.StopAccepting()

	late := smallEvent(1, 1)
	q.Enqueue(late)
	require.Equal(t, 1, q.memLen(0), "events after StopAccepting skip memory")
	require.True(t, sp.Pending(0))

	require.True(t, q.DrainToSpill(0))
	require.Equal(t, []uuid.UUID{first.LLMRequestID, late.LLMRequestID}, ids(replayAll(t, sp, 0)))
}
