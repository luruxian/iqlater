// 职责: 按 (project_id, user_id) 分片的内存队列，条数和字节双上限，超限转溢出文件，入队永不阻塞。
// 关联文件:
//
//	internal/server/chathistory/spill.go
//	internal/server/chathistory/event.go
//	internal/server/chathistory/config.go
//	internal/server/chathistory/metrics.go
//
// 注意事项:
//
//	同一分片的入队判断和放置在 shardQueue.mu 下完成，锁内只有非阻塞操作，日志在锁外记。
//	不变式：分片有待补写的溢出数据时新事件一律进溢出文件，所以内存里的事件总是早于溢出数据。
//	worker 循环（每个分片一个，SpillBacklog 和 Replay 不能并发）：
//	  1. 用 Batch 从内存取批次写库；写库最终失败（临时错误重试后）时调用 SpillBacklog(shard, batch)，
//	     批次和剩余内存按序放到溢出数据队头，之后的新事件排在后面。
//	  2. 内存取空且 Spill.Pending 为真时 Replay；Replay 中失败的事件留在文件里，不调 SpillBacklog。
//	停止：先 StopAccepting（新事件只进溢出文件），worker 退出（它自己的在途批次按第 1 步处理）后，
//	对每个分片调 DrainToSpill，再 Spill.Close。
package chathistory

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/looplj/axonhub/internal/log"
)

type queueItem struct {
	ev   *Event
	size int64
}

type shardQueue struct {
	mu    sync.Mutex
	ch    chan queueItem
	bytes atomic.Int64
}

// Queue 是履历事件的分片内存队列，实现 Sink。
type Queue struct {
	shards   []*shardQueue
	maxBytes int64
	spill    *Spill
	m        *Metrics

	// closed 为真后新事件不再进内存，一律交给溢出写入器（停止时用，见 StopAccepting）。
	closed  atomic.Bool
	dropped atomic.Int64
}

var _ Sink = (*Queue)(nil)

// NewQueue 按 cfg.Workers 建分片，QueueSize 和 QueueMaxBytes 平均分给各分片。
func NewQueue(cfg Config, spill *Spill, m *Metrics) *Queue {
	if m == nil {
		m, _ = NewMetrics(nil)
	}

	workers := max(cfg.Workers, 1)
	perCount := max(cfg.QueueSize/workers, 1)

	q := &Queue{maxBytes: cfg.QueueMaxBytes / int64(workers), spill: spill, m: m}
	for range workers {
		q.shards = append(q.shards, &shardQueue{ch: make(chan queueItem, perCount)})
	}

	m.SetQueueDepthFn(q.depth)

	return q
}

// Shards 返回分片数，即 worker 数。
func (q *Queue) Shards() int { return len(q.shards) }

func (q *Queue) depth() int64 {
	var n int64
	for _, sq := range q.shards {
		n += int64(len(sq.ch))
	}

	return n
}

// Enqueue 把事件放进所属分片；内存超限或分片有待补写数据时交给溢出写入器，都放不下就丢弃。
func (q *Queue) Enqueue(ev *Event) {
	if q == nil || ev == nil {
		return
	}

	defer func() {
		if r := recover(); r != nil {
			log.Error(context.Background(), "chat history enqueue panicked",
				log.Any("panic", r), log.Stack("stack"))
		}
	}()

	shard := int(ev.ShardKey() % uint64(len(q.shards)))
	if !q.place(shard, ev) {
		q.dropAll(shard, []*Event{ev})
	}
}

// place 在分片锁内决定事件进内存还是进溢出文件；两处都放不下时返回 false，由调用方在锁外记丢弃。
func (q *Queue) place(shard int, ev *Event) bool {
	sq := q.shards[shard]
	size := ev.ApproxBytes()

	sq.mu.Lock()
	defer sq.mu.Unlock()

	if !q.closed.Load() && !q.spill.Pending(shard) && len(sq.ch) < cap(sq.ch) && sq.bytes.Load()+size <= q.maxBytes {
		sq.bytes.Add(size)

		select {
		case sq.ch <- queueItem{ev: ev, size: size}:
			q.m.Enqueued.Add(context.Background(), 1)

			return true
		default:
			sq.bytes.Add(-size)
		}
	}

	return q.spill.Append(shard, []*Event{ev})
}

// SpillBacklog 把 head（worker 从本分片 Batch 取出、写库失败的批次）和内存队列里剩下的事件，
// 按 head、内存的顺序放到本分片溢出数据的队头。整个操作在分片锁内完成，期间新到的事件只能排在后面。
// 溢出写入器拒收时把这些事件计入丢弃并返回 false。
func (q *Queue) SpillBacklog(shard int, head []*Event) bool {
	if q == nil || shard < 0 || shard >= len(q.shards) {
		return false
	}

	sq := q.shards[shard]

	sq.mu.Lock()

	evs := slices.Clone(head)

	for drained := false; !drained; {
		select {
		case it := <-sq.ch:
			sq.bytes.Add(-it.size)
			evs = append(evs, it.ev)
		default:
			drained = true
		}
	}

	ok := len(evs) == 0 || q.spill.Prepend(shard, evs)

	sq.mu.Unlock()

	if !ok {
		q.dropAll(shard, evs)
	}

	return ok
}

// StopAccepting 让之后的事件不再进内存、直接交给溢出写入器（溢出写入器关闭后计入丢弃）。
// 在分片锁外设置；正在锁内放置的事件仍会进内存，由随后取锁的 DrainToSpill 收走。
func (q *Queue) StopAccepting() {
	if q != nil {
		q.closed.Store(true)
	}
}

// DrainToSpill 在停止时把分片内存队列里剩下的事件放到溢出数据的队头，重启后先补写它们。
func (q *Queue) DrainToSpill(shard int) bool { return q.SpillBacklog(shard, nil) }

func (q *Queue) dropAll(shard int, evs []*Event) {
	q.dropped.Add(int64(len(evs)))
	q.m.Dropped.Add(context.Background(), int64(len(evs)))

	for _, ev := range evs {
		log.Error(context.Background(), "dropped chat history event because queue and spill are full",
			log.String("llm_request_id", ev.LLMRequestID.String()),
			log.Int("company_id", ev.CompanyID),
			log.Int("project_id", ev.ProjectID),
			log.Int("shard", shard))
	}
}

// Batch 从分片取事件，攒满 max 个、等满 wait 或 ctx 结束时返回。wait <= 0 时只取已有的事件。
func (q *Queue) Batch(ctx context.Context, shard, max int, wait time.Duration) []*Event {
	if shard < 0 || shard >= len(q.shards) {
		return nil
	}

	if max <= 0 {
		max = 1
	}

	sq := q.shards[shard]

	var out []*Event

	take := func(it queueItem) {
		sq.bytes.Add(-it.size)
		out = append(out, it.ev)
	}

	if wait <= 0 {
		for len(out) < max {
			select {
			case it := <-sq.ch:
				take(it)
			default:
				return out
			}
		}

		return out
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()

	for len(out) < max {
		select {
		case it := <-sq.ch:
			take(it)
		case <-timer.C:
			return out
		case <-ctx.Done():
			return out
		}
	}

	return out
}

func (q *Queue) memLen(shard int) int { return len(q.shards[shard].ch) }

func (q *Queue) memBytes(shard int) int64 { return q.shards[shard].bytes.Load() }

func (q *Queue) droppedCount() int64 { return q.dropped.Load() }
