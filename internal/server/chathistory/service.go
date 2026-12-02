// 职责: 组装履历的队列、溢出、写入、附件和归档，运行每分片一个的 worker、后台补偿任务，并负责优雅停止（spec 6.2）。
// 关联文件:
//   internal/server/chathistory/queue.go
//   internal/server/chathistory/spill.go
//   internal/server/chathistory/writer.go
//   internal/server/chathistory/attachments_pending.go
//   internal/server/chathistory/archive.go
// 遵循的 Rules:
//   .agents/rules/logging.md
// 注意事项:
//   只支持 PostgreSQL；未启用、非 PostgreSQL 或未配置对象存储时返回停用的 Service：Enqueue 空操作、Sink 为 nil。
//   停用只在运维明确想启用时记 error（显式配置了 enabled，或对象存储只配了 endpoint、bucket 之一），否则 warn，
//   避免没打算用履历的默认安装每次启动都报 error。
//   每个分片只有一个 worker goroutine，SpillBacklog、DrainToSpill 和同分片的 Replay 因此不会并发（queue.go 的约定）。
//   worker 有两个 context：soft 在 Stop 开始时取消，只打断等待、Replay 和提交后的附件下载；hard 在 Stop 的
//   ctx 到期前留出余量（min(5s, 剩余时间/4)）时取消，保证在途批次尽量写完，写不完的整批回到溢出文件队头。
//   余量不能省：fx 的 App.Stop 到期即返回、进程随即退出，到期后才做的溢出写入和 Spill.Close 会与退出赛跑而丢事件。
//   提交后的附件下载跑在 soft 上，停止时剩下的 pending 行由下次启动的 SweepPending 补做，不占停止预算。
//   Stop 顺序不能改：StopAccepting → 等 worker 退出 → DrainToSpill → Spill.Close；之后的事件计入丢弃。

package chathistory

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/log"
	"github.com/looplj/axonhub/internal/server/biz"
)

const (
	// maintenanceInterval is how often pending attachments are swept and local archive files re-uploaded.
	maintenanceInterval = time.Minute
	// pendingAttachmentAge is how long an attachment stays pending before the sweep retries it.
	pendingAttachmentAge = 10 * time.Minute
	// breakerFailures and breakerOpen configure the object store circuit breaker (spec section 8).
	breakerFailures = 5
	breakerOpen     = 30 * time.Second
	// stopSpillReserve is the most of Stop's deadline kept for spilling in-flight batches and closing the spill.
	stopSpillReserve = 5 * time.Second
)

// Option customizes NewService.
type Option func(*serviceOptions)

type serviceOptions struct {
	meter         metric.Meter
	store         ObjectStore
	writerBackoff []time.Duration
	retryMin      time.Duration
	retryMax      time.Duration
}

// WithMeter records the service metrics on meter; without it the metrics are no-ops.
func WithMeter(meter metric.Meter) Option {
	return func(o *serviceOptions) { o.meter = meter }
}

// withObjectStore replaces the S3 object store (tests).
func withObjectStore(store ObjectStore) Option {
	return func(o *serviceOptions) { o.store = store }
}

// withWriterBackoff replaces the writer's retry backoff (tests).
func withWriterBackoff(d ...time.Duration) Option {
	return func(o *serviceOptions) { o.writerBackoff = d }
}

// withRetryDelay sets the worker's wait between failed spill replays (tests).
func withRetryDelay(minDelay, maxDelay time.Duration) Option {
	return func(o *serviceOptions) { o.retryMin, o.retryMax = minDelay, maxDelay }
}

// Service runs the chat history workers. It implements Sink.
type Service struct {
	enabled bool
	cfg     Config

	queue     *Queue
	spill     *Spill
	writers   []*Writer
	att       *attachments
	archivers []*archiver
	retryMin  time.Duration
	retryMax  time.Duration

	mu      sync.Mutex
	started bool
	stopped bool

	softCtx    context.Context
	softCancel context.CancelFunc
	hardCtx    context.Context
	hardCancel context.CancelFunc
	workers    sync.WaitGroup
	background sync.WaitGroup
}

var _ Sink = (*Service)(nil)

// NewService builds the chat history service. When chat history is switched off, the database is not
// PostgreSQL or the object store is not configured, it logs a warning and returns a disabled Service.
func NewService(cfg Config, client *ent.Client, dbDialect string, system *biz.SystemService, opts ...Option) (*Service, error) {
	if msg, isErr, disabled := disableReason(cfg, dbDialect); disabled {
		ctx := context.Background()

		switch {
		case isErr:
			log.Error(ctx, msg, log.String("dialect", dbDialect))
		case cfg.Enabled:
			log.Warn(ctx, msg, log.String("dialect", dbDialect))
		default:
			log.Info(ctx, msg)
		}

		return &Service{}, nil
	}

	o := serviceOptions{retryMin: time.Second, retryMax: 30 * time.Second}
	for _, opt := range opts {
		opt(&o)
	}

	m, err := NewMetrics(o.meter)
	if err != nil {
		return nil, fmt.Errorf("chat history metrics: %w", err)
	}

	store := o.store
	if store == nil {
		s3, err := NewS3ObjectStore(cfg.ObjectStore, cfg.AttachmentUploadTimeout)
		if err != nil {
			return nil, err
		}

		store = withBreaker(s3, breakerFailures, breakerOpen, time.Now)
	}

	workers := max(cfg.Workers, 1)
	cfg.Workers = workers

	spill, err := OpenSpill(cfg.SpillDir, workers, cfg.SpillMaxBytes, m)
	if err != nil {
		return nil, fmt.Errorf("open chat history spill dir: %w", err)
	}

	s := &Service{
		enabled:  true,
		cfg:      cfg,
		spill:    spill,
		queue:    NewQueue(cfg, spill, m),
		att:      newAttachments(client, store, NewFetcher(cfg.AttachmentFetchTimeout, cfg.AttachmentMaxBytes, false), cfg, m),
		retryMin: o.retryMin,
		retryMax: max(o.retryMax, o.retryMin),
	}

	currency := systemCurrency(system)

	for i := range workers {
		a, err := newArchiver(store, cfg.SpillDir, i, m, time.Now)
		if err != nil {
			_ = spill.Close()
			return nil, err
		}

		w := NewWriter(client, s.att, spill, a, m, currency)
		if o.writerBackoff != nil {
			w.backoff = o.writerBackoff
		}

		s.archivers = append(s.archivers, a)
		s.writers = append(s.writers, w)
	}

	return s, nil
}

// disableReason reports whether the service must be disabled, the log message and whether it is an error.
// Disabling is an error only when the operator opted in: chat_history.enabled set explicitly, or the object store
// half configured. A default install that never configured chat history only gets a warning.
func disableReason(cfg Config, dbDialect string) (msg string, isErr, disabled bool) {
	optedIn := cfg.EnabledExplicit || (cfg.ObjectStore.Endpoint == "") != (cfg.ObjectStore.Bucket == "")

	switch {
	case !cfg.Enabled:
		return "chat history is disabled by configuration", false, true
	case !isPostgresDialect(dbDialect):
		return "chat history disabled: it requires PostgreSQL", optedIn, true
	case cfg.ObjectStore.Endpoint == "" || cfg.ObjectStore.Bucket == "":
		return "chat history disabled: chat_history.object_store not configured " +
			"(set chat_history.object_store.endpoint and chat_history.object_store.bucket)", optedIn, true
	default:
		return "", false, false
	}
}

// systemCurrency returns the currency code of the event's company (ctx carries it), "" when unknown.
func systemCurrency(system *biz.SystemService) func(context.Context) string {
	if system == nil {
		return nil
	}

	return func(ctx context.Context) string {
		settings, err := system.GeneralSettings(ctx)
		if err != nil {
			log.Warn(ctx, "failed to read currency for chat history", log.Cause(err))
			return ""
		}

		return settings.CurrencyCode
	}
}

// isPostgresDialect reports whether the db.dialect value selects PostgreSQL (same aliases as internal/server/db).
func isPostgresDialect(d string) bool {
	switch d {
	case "postgres", "pgx", "postgresdb", "pg", "postgresql":
		return true
	default:
		return false
	}
}

// Enabled reports whether the service records chat history.
func (s *Service) Enabled() bool { return s != nil && s.enabled }

// Sink returns the sink for orchestrators, nil when the service is disabled so no collector is started and no
// AH-Chat-* headers point at rows that will never exist.
func (s *Service) Sink() Sink {
	if !s.Enabled() {
		return nil
	}

	return s
}

// Enqueue hands ev to its shard without blocking. After Stop begins it goes to the spill, and once the spill is
// closed it is counted as dropped.
func (s *Service) Enqueue(ev *Event) {
	if !s.Enabled() {
		return
	}

	s.queue.Enqueue(ev)
}

// Start launches one worker per shard and the maintenance loop. A worker first replays its shard's spill
// (including spill left by a previous run) and then consumes the memory queue.
func (s *Service) Start(context.Context) error {
	if !s.Enabled() {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.started || s.stopped {
		return errors.New("chat history service already started or stopped")
	}

	s.started = true
	s.softCtx, s.softCancel = context.WithCancel(context.Background())
	s.hardCtx, s.hardCancel = context.WithCancel(context.Background())

	for _, w := range s.writers {
		w.attachCtx = s.softCtx
	}

	for shard := range s.queue.Shards() {
		s.workers.Add(1)

		go func() {
			defer s.workers.Done()
			s.runWorker(shard)
		}()
	}

	s.background.Add(1)

	go func() {
		defer s.background.Done()
		s.runMaintenance()
	}()

	log.Info(context.Background(), "chat history service started",
		log.Int("workers", s.queue.Shards()), log.String("spill_dir", s.cfg.SpillDir))

	return nil
}

// Stop stops accepting events into memory, lets the workers finish what they hold within ctx, moves the rest of
// the memory queues to the spill and closes it. In-flight batches are cut off a margin before ctx's deadline so
// that spilling and closing finish before it.
func (s *Service) Stop(ctx context.Context) error {
	if !s.Enabled() {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.stopped {
		return nil
	}

	s.stopped = true
	s.queue.StopAccepting()

	if s.started {
		s.softCancel()

		done := make(chan struct{})

		go func() {
			s.workers.Wait()
			s.background.Wait()
			close(done)
		}()

		hard, stopTimer := hardStopSignal(ctx, time.Now())
		defer stopTimer()

		select {
		case <-done:
		case <-hard:
			log.Warn(context.Background(), "chat history stop deadline near, spilling in-flight batches")
			s.hardCancel()
			<-done
		}

		s.hardCancel()
	}

	for shard := range s.queue.Shards() {
		s.queue.DrainToSpill(shard)
	}

	if err := s.spill.Close(); err != nil {
		return fmt.Errorf("close chat history spill: %w", err)
	}

	log.Info(ctx, "chat history service stopped", log.Int64("spill_bytes", s.spill.Bytes()))

	return nil
}

// hardStopSignal fires when the in-flight batches must be abandoned: stopSpillReserve (at most a quarter of
// the time left) before ctx's deadline, or when ctx ends without one.
func hardStopSignal(ctx context.Context, now time.Time) (<-chan struct{}, func()) {
	dl, ok := ctx.Deadline()
	if !ok {
		return ctx.Done(), func() {}
	}

	left := dl.Sub(now)
	hctx, cancel := context.WithDeadline(ctx, dl.Add(-min(stopSpillReserve, left/4)))

	return hctx.Done(), cancel
}

// runWorker processes one shard until Stop, then writes what is left in its memory queue.
func (s *Service) runWorker(shard int) {
	w := s.writers[shard]
	failures := 0

	for s.softCtx.Err() == nil {
		if s.step(shard, w, &failures) {
			s.wait(&failures)
		}
	}

	s.drain(shard, w)
}

// step does one unit of work and reports whether the worker should back off before the next.
func (s *Service) step(shard int, w *Writer, failures *int) (backoff bool) {
	var held []*Event

	defer func() {
		if r := recover(); r != nil {
			log.Error(context.Background(), "chat history worker panicked",
				log.Int("shard", shard), log.Any("panic", r), log.Stack("stack"))

			if len(held) > 0 {
				s.queue.SpillBacklog(shard, held)
			}

			backoff = true
		}
	}()

	// Memory events are always older than the spill (queue.go), so the spill is replayed only once memory is empty.
	if s.queue.memLen(shard) == 0 && s.spill.Pending(shard) {
		err := s.spill.Replay(s.softCtx, shard, s.cfg.BatchSize, func(evs []*Event) error {
			return w.WriteBatch(s.hardCtx, evs)
		})
		if err != nil && s.softCtx.Err() == nil {
			log.Warn(context.Background(), "failed to replay chat history spill, will retry",
				log.Int("shard", shard), log.Int("failures", *failures+1), log.Cause(err))

			return true
		}

		*failures = 0

		return false
	}

	held = s.queue.Batch(s.softCtx, shard, s.cfg.BatchSize, s.cfg.FlushInterval)
	if len(held) == 0 {
		return false
	}

	if err := w.WriteBatch(s.hardCtx, held); err != nil {
		log.Warn(context.Background(), "failed to write chat history batch, spilling it",
			log.Int("shard", shard), log.Int("events", len(held)), log.Cause(err))
		s.queue.SpillBacklog(shard, held)
	}

	held = nil

	return false
}

// wait sleeps an exponential backoff (retryMin doubling up to retryMax) unless Stop begins.
func (s *Service) wait(failures *int) {
	d := s.retryMin
	for i := 0; i < *failures && d < s.retryMax; i++ {
		d *= 2
	}

	*failures++

	_ = sleepCtx(s.softCtx, min(d, s.retryMax))
}

// drain writes the memory queue of shard after Stop began; a failed batch and the rest go back to the spill.
func (s *Service) drain(shard int, w *Writer) {
	defer func() {
		if r := recover(); r != nil {
			log.Error(context.Background(), "chat history worker panicked while draining",
				log.Int("shard", shard), log.Any("panic", r), log.Stack("stack"))
		}
	}()

	for s.hardCtx.Err() == nil {
		batch := s.queue.Batch(s.hardCtx, shard, s.cfg.BatchSize, 0)
		if len(batch) == 0 {
			return
		}

		if err := w.WriteBatch(s.hardCtx, batch); err != nil {
			s.queue.SpillBacklog(shard, batch)
			return
		}
	}
}

// runMaintenance retries pending attachments and local archive files at start and then every minute.
func (s *Service) runMaintenance() {
	t := time.NewTicker(maintenanceInterval)
	defer t.Stop()

	for {
		s.maintain()

		select {
		case <-s.softCtx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Service) maintain() {
	ctx := s.softCtx

	defer func() {
		if r := recover(); r != nil {
			log.Error(context.Background(), "chat history maintenance panicked", log.Any("panic", r), log.Stack("stack"))
		}
	}()

	if n, err := s.att.SweepPending(ctx, pendingAttachmentAge); err != nil && ctx.Err() == nil {
		log.Warn(ctx, "failed to sweep pending chat history attachments", log.Int("handled", n), log.Cause(err))
	}

	// Every archiver falls back to the same {spill_dir}/archive tree, so one pass re-uploads all workers' files.
	if n, err := s.archivers[0].RetryLocal(ctx); err != nil && ctx.Err() == nil {
		log.Warn(ctx, "failed to re-upload local chat history archives", log.Int("uploaded", n), log.Cause(err))
	}
}
