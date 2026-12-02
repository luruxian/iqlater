// 职责: 定义聊天履历异步存储的 OpenTelemetry 指标。
// 关联文件:
//
//	internal/server/chathistory/config.go
//	internal/metrics/metrics.go
//
// 注意事项:
//
//	meter 为 nil 时退化为 noop，指标关闭时也能安全使用。
//	QueueDepth 和 SpillBytes 是 observable gauge，读数来自 QueueDepthFn / SpillBytesFn，
//	由后续组件在启动时设置；未设置时上报 0。
package chathistory

import (
	"context"
	"fmt"
	"sync/atomic"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
)

// Metrics 持有履历服务的全部指标。
type Metrics struct {
	Enqueued            metric.Int64Counter
	Written             metric.Int64Counter
	Spilled             metric.Int64Counter
	Dropped             metric.Int64Counter
	DeadLetter          metric.Int64Counter
	AttachmentFailures  metric.Int64Counter
	HistoryRewritten    metric.Int64Counter
	ParentInferred      metric.Int64Counter
	ArchiveFailures     metric.Int64Counter
	WriteDurationSecond metric.Float64Histogram

	QueueDepth metric.Int64ObservableGauge
	SpillBytes metric.Int64ObservableGauge

	queueDepthFn atomic.Pointer[func() int64]
	spillBytesFn atomic.Pointer[func() int64]
}

// SetQueueDepthFn 设置队列深度的读数函数。
func (m *Metrics) SetQueueDepthFn(fn func() int64) { m.queueDepthFn.Store(&fn) }

// SetSpillBytesFn 设置溢出文件总字节的读数函数。
func (m *Metrics) SetSpillBytesFn(fn func() int64) { m.spillBytesFn.Store(&fn) }

// NewMetrics 创建指标；meter 为 nil 时使用 noop。
func NewMetrics(meter metric.Meter) (*Metrics, error) {
	if meter == nil {
		meter = noop.NewMeterProvider().Meter("axonhub")
	}

	m := &Metrics{}

	counters := []struct {
		dst  *metric.Int64Counter
		name string
		desc string
	}{
		{&m.Enqueued, "chat_history_enqueued_total", "Chat history events enqueued"},
		{&m.Written, "chat_history_written_total", "Chat history events written to the database"},
		{&m.Spilled, "chat_history_spilled_total", "Chat history events spilled to disk"},
		{&m.Dropped, "chat_history_dropped_total", "Chat history events dropped"},
		{&m.DeadLetter, "chat_history_dead_letter_total", "Chat history events sent to dead letter"},
		{&m.AttachmentFailures, "chat_history_attachment_failures_total", "Chat history attachment failures"},
		{&m.HistoryRewritten, "chat_history_history_rewritten_total", "Chat history requests whose history was rewritten"},
		{&m.ParentInferred, "chat_history_parent_inferred_total", "Chat history requests whose parent was inferred"},
		{&m.ArchiveFailures, "chat_history_archive_failures_total", "Chat history archive upload failures"},
	}
	for _, c := range counters {
		v, err := meter.Int64Counter(c.name, metric.WithDescription(c.desc))
		if err != nil {
			return nil, fmt.Errorf("failed to create %s counter: %w", c.name, err)
		}

		*c.dst = v
	}

	h, err := meter.Float64Histogram(
		"chat_history_write_duration_seconds",
		metric.WithDescription("Chat history batch write duration in seconds"),
		metric.WithUnit("s"),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create chat_history_write_duration_seconds histogram: %w", err)
	}

	m.WriteDurationSecond = h

	observe := func(p *atomic.Pointer[func() int64]) metric.Int64Callback {
		return func(_ context.Context, o metric.Int64Observer) error {
			var n int64
			if fn := p.Load(); fn != nil {
				n = (*fn)()
			}

			o.Observe(n)

			return nil
		}
	}

	if m.QueueDepth, err = meter.Int64ObservableGauge(
		"chat_history_queue_depth",
		metric.WithDescription("Chat history in-memory queue depth"),
		metric.WithInt64Callback(observe(&m.queueDepthFn)),
	); err != nil {
		return nil, fmt.Errorf("failed to create chat_history_queue_depth gauge: %w", err)
	}

	if m.SpillBytes, err = meter.Int64ObservableGauge(
		"chat_history_spill_bytes",
		metric.WithDescription("Chat history spill files total bytes"),
		metric.WithUnit("By"),
		metric.WithInt64Callback(observe(&m.spillBytesFn)),
	); err != nil {
		return nil, fmt.Errorf("failed to create chat_history_spill_bytes gauge: %w", err)
	}

	return m, nil
}
