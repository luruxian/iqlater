// 职责: 按窗口从 usage_logs 重算会话的消耗汇总列，并编排定时 / 保存设置后触发的 刷新+判定 运行。
// 关联文件:
//   internal/server/biz/thread_consumption_settings.go
//   internal/server/biz/thread_consumption_judge.go
//   internal/server/biz/transaction_hook.go
//   internal/ent/schema/thread.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md
//   .agents/rules/logging.md
// 注意事项:
//   仅支持 PostgreSQL（使用 UPDATE ... FROM 与 FILTER 聚合）。
//   只统计 status=completed 的请求；辅助 trace 的用量计入总量，但不计轮次。
//   一轮属于窗口按该 trace 的全部历史里最早一条用量判断；最早用量早于窗口起点的 trace 不计轮次，其窗口内用量仍计入总量。
//   窗口内无用量的会话数值列清零，last_usage_at 保持原值；刷新本身不修改 high_consumption，由 JudgeAll 负责。
//   run 用 mu 保证 刷新+判定 整体单飞；失败的运行不推进 lastRunAt 与全量日期，下次重试同一范围。
//   TriggerFullRun 经 runAfterCommit 在外层事务提交后才启动，否则后台运行会读到保存前的设置。
//   TriggerFullRun 用 context.Background() 而不是 WithoutCancel(请求 ctx)：请求 ctx 带公司 ID，
//   公司作用域的 hook 会把 JudgeAll 的批量更新收窄到保存设置的管理员所在公司。

package biz

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/thread"
	"github.com/looplj/axonhub/internal/log"
	"github.com/looplj/axonhub/internal/server/scheduler"
)

const threadConsumptionRefreshBatchSize = 200

// ThreadConsumptionService maintains the windowed consumption columns on threads.
type ThreadConsumptionService struct {
	client *ent.Client
	system *SystemService
	now    func() time.Time

	thresholdMu    sync.RWMutex
	thresholds     map[int]ProjectConsumptionThreshold
	thresholdReady bool

	// mu makes a whole run (refresh + judge) single-flight.
	mu          sync.Mutex
	pendingFull atomic.Bool

	stateMu      sync.Mutex
	lastRunAt    time.Time
	lastFullDate string

	// spawn starts a background run; tests replace it to run synchronously.
	spawn func(func())
}

// NewThreadConsumptionService creates a ThreadConsumptionService.
func NewThreadConsumptionService(client *ent.Client, system *SystemService) *ThreadConsumptionService {
	return &ThreadConsumptionService{
		client: client,
		system: system,
		now:    time.Now,
		spawn:  func(fn func()) { go fn() },
	}
}

// RefreshThreads recomputes the consumption columns of the given threads over usage since windowStart.
func (s *ThreadConsumptionService) RefreshThreads(ctx context.Context, threadIDs []int, windowStart time.Time) error {
	ctx = authz.WithSystemBypass(ctx, "thread-consumption")

	for start := 0; start < len(threadIDs); start += threadConsumptionRefreshBatchSize {
		end := min(start+threadConsumptionRefreshBatchSize, len(threadIDs))

		if err := s.refreshBatch(ctx, threadIDs[start:end], windowStart); err != nil {
			return err
		}
	}

	return nil
}

func (s *ThreadConsumptionService) refreshBatch(ctx context.Context, ids []int, windowStart time.Time) (err error) {
	tx, err := s.client.Tx(ctx)
	if err != nil {
		return fmt.Errorf("begin thread consumption refresh: %w", err)
	}

	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	idList := intList(ids)
	now := s.now()
	driver := tx.Client().Driver()

	// Per-trace rollup over all of the trace's usage, so the earliest usage decides turn membership.
	update := `
WITH per_trace AS (
	SELECT tr.thread_id,
		tr.kind,
		MIN(u.created_at) AS first_at,
		MAX(u.created_at) FILTER (WHERE u.created_at >= $1) AS last_in,
		COALESCE(SUM(u.total_tokens) FILTER (WHERE u.created_at >= $1), 0) AS tokens,
		COALESCE(SUM(u.total_cost) FILTER (WHERE u.created_at >= $1), 0) AS cost,
		COUNT(*) FILTER (WHERE u.created_at >= $1 AND u.total_cost IS NULL) AS unpriced
	FROM usage_logs u
	JOIN requests r ON r.id = u.request_id AND r.status = 'completed'
	JOIN traces tr ON tr.id = r.trace_id
	WHERE tr.thread_id IN (` + idList + `)
	GROUP BY tr.id, tr.thread_id, tr.kind
	HAVING COUNT(*) FILTER (WHERE u.created_at >= $1) > 0
), agg AS (
	SELECT thread_id,
		SUM(tokens)::bigint AS tokens,
		SUM(cost)::float8 AS cost,
		SUM(unpriced)::bigint AS unpriced,
		COUNT(*) FILTER (WHERE kind = 'user' AND first_at >= $1)::bigint AS turns,
		MAX(last_in) AS last_at
	FROM per_trace
	GROUP BY thread_id
)
UPDATE threads t SET
	user_turn_count = agg.turns,
	total_tokens = agg.tokens,
	total_cost = agg.cost,
	unpriced_call_count = agg.unpriced,
	cost_per_turn = CASE WHEN agg.turns > 0 THEN agg.cost / agg.turns ELSE 0 END,
	tokens_per_turn = CASE WHEN agg.turns > 0 THEN agg.tokens::float8 / agg.turns ELSE 0 END,
	last_usage_at = agg.last_at,
	usage_refreshed_at = $2
FROM agg
WHERE t.id = agg.thread_id`

	if err = driver.Exec(ctx, update, []any{windowStart, now}, new(sql.Result)); err != nil {
		return fmt.Errorf("refresh thread consumption: %w", err)
	}

	clear := `
UPDATE threads t SET
	user_turn_count = 0,
	total_tokens = 0,
	total_cost = 0,
	unpriced_call_count = 0,
	cost_per_turn = 0,
	tokens_per_turn = 0,
	usage_refreshed_at = $2
WHERE t.id IN (` + idList + `)
AND NOT EXISTS (
	SELECT 1
	FROM usage_logs u
	JOIN requests r ON r.id = u.request_id AND r.status = 'completed'
	JOIN traces tr ON tr.id = r.trace_id
	WHERE tr.thread_id = t.id AND u.created_at >= $1
)`

	if err = driver.Exec(ctx, clear, []any{windowStart, now}, new(sql.Result)); err != nil {
		return fmt.Errorf("clear thread consumption: %w", err)
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit thread consumption refresh: %w", err)
	}

	return nil
}

// threadsWithUsageSince returns the IDs of threads that have completed-request usage since the given time.
func (s *ThreadConsumptionService) threadsWithUsageSince(ctx context.Context, since time.Time) ([]int, error) {
	ctx = authz.WithSystemBypass(ctx, "thread-consumption")

	return s.queryIDs(ctx, `
SELECT DISTINCT tr.thread_id
FROM usage_logs u
JOIN requests r ON r.id = u.request_id AND r.status = 'completed'
JOIN traces tr ON tr.id = r.trace_id
WHERE u.created_at >= $1 AND tr.thread_id IS NOT NULL
ORDER BY tr.thread_id`, since)
}

// threadsWithNonzeroConsumption returns the IDs of threads whose summary columns are currently nonzero.
func (s *ThreadConsumptionService) threadsWithNonzeroConsumption(ctx context.Context) ([]int, error) {
	ctx = authz.WithSystemBypass(ctx, "thread-consumption")

	ids, err := s.client.Thread.Query().
		Where(thread.Or(
			thread.UserTurnCountGT(0),
			thread.TotalTokensGT(0),
			thread.UnpricedCallCountGT(0),
		)).
		Order(ent.Asc(thread.FieldID)).
		IDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("query nonzero consumption threads: %w", err)
	}

	return ids, nil
}

func (s *ThreadConsumptionService) queryIDs(ctx context.Context, query string, args ...any) ([]int, error) {
	rows := &entsql.Rows{}
	if err := s.client.Driver().Query(ctx, query, args, rows); err != nil {
		return nil, fmt.Errorf("query threads: %w", err)
	}
	defer rows.Close()

	var ids []int

	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan thread id: %w", err)
		}

		ids = append(ids, id)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate thread ids: %w", err)
	}

	return ids, nil
}

// intList renders integers as a comma-separated SQL list; safe because the values are ints.
func intList(ids []int) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.Itoa(id)
	}

	return strings.Join(parts, ",")
}

// RegisterScheduledTasks registers the periodic thread consumption run.
func (s *ThreadConsumptionService) RegisterScheduledTasks(ctx context.Context, sched *scheduler.Scheduler) error {
	return sched.Register(ctx, scheduler.TaskSpec{
		Name:        "thread-consumption",
		Description: "Refresh thread consumption and mark high-consumption threads every 5 minutes",
		CronExpr:    "*/5 * * * *",
		Timezone:    s.system.TimeLocation(ctx).String(),
	}, s.RunScheduled)
}

// RunScheduled runs one pass; it is full when the process has not run yet or the local date changed.
func (s *ThreadConsumptionService) RunScheduled(ctx context.Context) {
	today := s.now().In(s.system.TimeLocation(ctx)).Format(time.DateOnly)

	s.stateMu.Lock()
	full := s.lastFullDate == "" || s.lastFullDate != today
	s.stateMu.Unlock()

	_ = s.run(ctx, full)
}

// TriggerFullRun starts a full run in the background once the caller's transaction (if any) commits.
func (s *ThreadConsumptionService) TriggerFullRun(ctx context.Context) {
	runAfterCommit(ctx, func(context.Context) {
		s.startFullRun()
	})
}

func (s *ThreadConsumptionService) startFullRun() {
	bg := ent.NewContext(context.Background(), s.client)
	bg = authz.WithSystemBypass(bg, "thread-consumption")

	// Earlier commit hooks (including the settings cache drop) run after this one, so drop the
	// settings cache here to keep a concurrent reader's stale fill from reaching this run.
	s.system.dropSystemValueCache(bg, SystemKeyHighConsumptionSettings)

	s.spawn(func() {
		defer func() {
			if r := recover(); r != nil {
				log.Error(bg, "thread consumption full run panicked", log.Any("panic", r), log.Stack("stack"))
			}
		}()

		_ = s.run(bg, true)
	})
}

func (s *ThreadConsumptionService) run(ctx context.Context, full bool) (err error) {
	if !s.mu.TryLock() {
		if full {
			s.pendingFull.Store(true)
		}

		return nil
	}

	func() {
		defer s.mu.Unlock()

		err = s.runLocked(ctx, full)
	}()

	if s.pendingFull.Swap(false) {
		if rerr := s.run(ctx, true); err == nil {
			err = rerr
		}
	}

	return err
}

func (s *ThreadConsumptionService) runLocked(ctx context.Context, full bool) (err error) {
	started := s.now()
	begin := time.Now()
	refreshed := 0

	defer func() {
		if err != nil {
			log.Error(ctx, "failed to run thread consumption", log.Bool("full", full), log.Cause(err))
			return
		}

		log.Info(ctx, "thread consumption run completed",
			log.Bool("full", full), log.Int("refreshed_threads", refreshed), log.Duration("duration", time.Since(begin)))
	}()

	h, err := s.system.HighConsumptionSettings(ctx)
	if err != nil {
		return err
	}

	days, _ := EffectiveWindowDays(h, s.system.UsageLogRetentionDays(ctx))
	windowStart := started.AddDate(0, 0, -days)

	var ids []int

	if full {
		ids, err = s.threadsWithUsageSince(ctx, windowStart)
		if err != nil {
			return err
		}

		nonzero, nerr := s.threadsWithNonzeroConsumption(ctx)
		if nerr != nil {
			return nerr
		}

		ids = unionSortedInts(ids, nonzero)
	} else {
		s.stateMu.Lock()
		since := s.lastRunAt.Add(-time.Minute)
		s.stateMu.Unlock()

		ids, err = s.threadsWithUsageSince(ctx, since)
		if err != nil {
			return err
		}
	}

	refreshed = len(ids)

	if err = s.RefreshThreads(ctx, ids, windowStart); err != nil {
		return err
	}

	if err = s.JudgeAll(ctx, h, windowStart); err != nil {
		return err
	}

	s.stateMu.Lock()
	s.lastRunAt = started

	if full {
		s.lastFullDate = started.In(s.system.TimeLocation(ctx)).Format(time.DateOnly)
	}
	s.stateMu.Unlock()

	return nil
}

func unionSortedInts(a, b []int) []int {
	seen := make(map[int]struct{}, len(a)+len(b))
	out := make([]int, 0, len(a)+len(b))

	for _, list := range [][]int{a, b} {
		for _, id := range list {
			if _, ok := seen[id]; !ok {
				seen[id] = struct{}{}
				out = append(out, id)
			}
		}
	}

	return out
}
