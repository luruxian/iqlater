// 职责: 按窗口从 usage_logs 重算会话的消耗汇总列（总量、轮次、单轮均值），并提供需要刷新的会话查找。
// 关联文件:
//   internal/server/biz/thread_consumption_settings.go
//   internal/server/biz/thread_consumption_refresh_test.go
//   internal/ent/schema/thread.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md
//   .agents/rules/logging.md
// 注意事项:
//   仅支持 PostgreSQL（使用 UPDATE ... FROM 与 FILTER 聚合）。
//   只统计 status=completed 的请求；辅助 trace 的用量计入总量，但不计轮次。
//   一轮属于窗口按该 trace 的全部历史里最早一条用量判断；最早用量早于窗口起点的 trace 不计轮次，其窗口内用量仍计入总量。
//   窗口内无用量的会话数值列清零，last_usage_at 保持原值；本服务不修改 high_consumption。

package biz

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/thread"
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
}

// NewThreadConsumptionService creates a ThreadConsumptionService.
func NewThreadConsumptionService(client *ent.Client, system *SystemService) *ThreadConsumptionService {
	return &ThreadConsumptionService{client: client, system: system, now: time.Now}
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
