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
//	同一分片的入队判断和放置在 shardQueue.mu 下完成，锁内只有非阻塞操作。
//	分片有待补写的溢出数据时，新事件一律进溢出文件，所以任一时刻内存里的事件都早于溢出文件里的事件；
//	消费方必须先取完内存队列再 Replay，才能保持同一用户的入队顺序。
package chathistory

import (
	"context"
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
	sq := q.shards[shard]
	size := ev.ApproxBytes()

	sq.mu.Lock()
	defer sq.mu.Unlock()

	if !q.spill.Pending(shard) && len(sq.ch) < cap(sq.ch) && sq.bytes.Load()+size <= q.maxBytes {
		sq.bytes.Add(size)

		select {
		case sq.ch <- queueItem{ev: ev, size: size}:
			q.m.Enqueued.Add(context.Background(), 1)

			return
		default:
			sq.bytes.Add(-size)
		}
	}

	if q.spill.Append(shard, []*Event{ev}) {
		return
	}

	q.dropped.Add(1)
	q.m.Dropped.Add(context.Background(), 1)
	log.Error(context.Background(), "dropped chat history event because queue and spill are full",
		log.String("llm_request_id", ev.LLMRequestID.String()),
		log.Int("company_id", ev.CompanyID),
		log.Int("project_id", ev.ProjectID),
		log.Int("shard", shard))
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

func (q *Queue) memBytes(shard int) int64 { return q.shards[shard].bytes.Load() }

func (q *Queue) droppedCount() int64 { return q.dropped.Load() }
