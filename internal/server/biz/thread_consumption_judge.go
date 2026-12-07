// 职责: 按部门计算单轮费用 / token 的分位阈值，判定并写回会话的 high_consumption 标记。
// 关联文件:
//   internal/server/biz/thread_consumption.go
//   internal/server/biz/thread_consumption_settings.go
//   internal/ent/schema/thread.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md
//   .agents/rules/logging.md
// 注意事项:
//   仅支持 PostgreSQL（percentile_cont ... WITHIN GROUP）。
//   等于阈值、等于最低线都算超标（>=）；Turns==0 的会话永远是 none。
//   样本不足的部门阈值为 nil，此时只看最低线；有会话但无合格样本的部门也保留在缓存里。
//   阈值缓存由 JudgeAll 整体替换；成功完成过一次 JudgeAll 后 ThresholdsReady 为 true。
//   标记一律用原生 SQL 写入，不经 ent Update：ent 的 UpdateDefault 会刷新 updated_at，而列表可按 updated_at 排序。

package biz

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent/thread"
)

// ProjectConsumptionThreshold is a department's per-turn threshold over the consumption window.
type ProjectConsumptionThreshold struct {
	CostPerTurn        *float64
	TokensPerTurn      *float64
	SampleSize         int
	InsufficientSample bool
}

type threadPerTurn struct {
	ID            int
	Turns         int64
	CostPerTurn   float64
	TokensPerTurn float64
}

// projectThresholds computes the per-department percentile thresholds over in-window threads.
func (s *ThreadConsumptionService) projectThresholds(
	ctx context.Context,
	h HighConsumptionSettings,
	windowStart time.Time,
) (map[int]ProjectConsumptionThreshold, error) {
	ctx = authz.WithSystemBypass(ctx, "thread-consumption")
	p := (100 - h.TopPercent) / 100
	minTurns := max(h.MinTurns, 1)

	rows := &entsql.Rows{}

	query := `
SELECT project_id,
	COUNT(*) FILTER (WHERE user_turn_count >= $2),
	percentile_cont($3::float8) WITHIN GROUP (ORDER BY cost_per_turn) FILTER (WHERE user_turn_count >= $2),
	percentile_cont($3::float8) WITHIN GROUP (ORDER BY tokens_per_turn) FILTER (WHERE user_turn_count >= $2)
FROM threads
WHERE last_usage_at >= $1
GROUP BY project_id`

	if err := s.client.Driver().Query(ctx, query, []any{windowStart, minTurns, p}, rows); err != nil {
		return nil, fmt.Errorf("query project thresholds: %w", err)
	}
	defer rows.Close()

	result := make(map[int]ProjectConsumptionThreshold)

	for rows.Next() {
		var (
			projectID    int
			count        int
			cost, tokens sql.NullFloat64
		)

		if err := rows.Scan(&projectID, &count, &cost, &tokens); err != nil {
			return nil, fmt.Errorf("scan project threshold: %w", err)
		}

		th := ProjectConsumptionThreshold{SampleSize: count}
		if count < h.MinSampleSize || !cost.Valid || !tokens.Valid {
			th.InsufficientSample = true
		} else {
			th.CostPerTurn = &cost.Float64
			th.TokensPerTurn = &tokens.Float64
		}

		result[projectID] = th
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate project thresholds: %w", err)
	}

	return result, nil
}

// classify decides a thread's mark from its per-turn averages, its department threshold and the minimum lines.
func classify(t threadPerTurn, th ProjectConsumptionThreshold, h HighConsumptionSettings) thread.HighConsumption {
	if t.Turns == 0 {
		return thread.HighConsumptionNone
	}

	costHigh := t.CostPerTurn >= h.MinCostPerTurn && exceeds(t.CostPerTurn, th.CostPerTurn, th.InsufficientSample)
	tokensHigh := t.TokensPerTurn >= h.MinTokensPerTurn && exceeds(t.TokensPerTurn, th.TokensPerTurn, th.InsufficientSample)

	switch {
	case costHigh && tokensHigh:
		return thread.HighConsumptionBoth
	case costHigh:
		return thread.HighConsumptionCost
	case tokensHigh:
		return thread.HighConsumptionTokens
	default:
		return thread.HighConsumptionNone
	}
}

// exceeds reports whether v reaches the threshold; a nil threshold only passes when the sample is insufficient.
func exceeds(v float64, threshold *float64, insufficient bool) bool {
	if threshold == nil {
		return insufficient
	}

	return v >= *threshold
}

// JudgeAll recomputes department thresholds and rewrites the high_consumption mark of every thread whose mark changes.
func (s *ThreadConsumptionService) JudgeAll(ctx context.Context, h HighConsumptionSettings, windowStart time.Time) error {
	ctx = authz.WithSystemBypass(ctx, "thread-consumption")

	if !h.Enabled {
		if err := s.setMarks(ctx, thread.HighConsumptionNone, `high_consumption <> 'none'`); err != nil {
			return err
		}

		s.replaceThresholds(map[int]ProjectConsumptionThreshold{})

		return nil
	}

	thresholds, err := s.projectThresholds(ctx, h, windowStart)
	if err != nil {
		return err
	}

	changed, err := s.changedMarks(ctx, h, windowStart, thresholds)
	if err != nil {
		return err
	}

	for mark, ids := range changed {
		for start := 0; start < len(ids); start += threadConsumptionRefreshBatchSize {
			end := min(start+threadConsumptionRefreshBatchSize, len(ids))

			if err := s.setMarks(ctx, mark, `id IN (`+intList(ids[start:end])+`)`); err != nil {
				return err
			}
		}
	}

	if err := s.client.Driver().Exec(ctx,
		`UPDATE threads SET high_consumption = $1 WHERE high_consumption <> $1 AND (last_usage_at < $2 OR last_usage_at IS NULL)`,
		[]any{string(thread.HighConsumptionNone), windowStart}, new(sql.Result)); err != nil {
		return fmt.Errorf("clear out-of-window high consumption: %w", err)
	}

	s.replaceThresholds(thresholds)

	return nil
}

// changedMarks returns the in-window thread IDs whose mark differs from the freshly judged one, grouped by new mark.
func (s *ThreadConsumptionService) changedMarks(
	ctx context.Context,
	h HighConsumptionSettings,
	windowStart time.Time,
	thresholds map[int]ProjectConsumptionThreshold,
) (map[thread.HighConsumption][]int, error) {
	rows := &entsql.Rows{}

	query := `
SELECT id, project_id, user_turn_count, cost_per_turn, tokens_per_turn, high_consumption
FROM threads
WHERE last_usage_at >= $1`

	if err := s.client.Driver().Query(ctx, query, []any{windowStart}, rows); err != nil {
		return nil, fmt.Errorf("query in-window threads: %w", err)
	}
	defer rows.Close()

	changed := make(map[thread.HighConsumption][]int)

	for rows.Next() {
		var (
			t         threadPerTurn
			projectID int
			current   string
		)

		if err := rows.Scan(&t.ID, &projectID, &t.Turns, &t.CostPerTurn, &t.TokensPerTurn, &current); err != nil {
			return nil, fmt.Errorf("scan in-window thread: %w", err)
		}

		next := classify(t, thresholds[projectID], h)
		if string(next) != current {
			changed[next] = append(changed[next], t.ID)
		}
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate in-window threads: %w", err)
	}

	return changed, nil
}

// setMarks sets every thread matching the raw where clause to the given mark, leaving updated_at untouched.
func (s *ThreadConsumptionService) setMarks(ctx context.Context, mark thread.HighConsumption, where string) error {
	err := s.client.Driver().Exec(ctx,
		`UPDATE threads SET high_consumption = $1 WHERE `+where, []any{string(mark)}, new(sql.Result))
	if err != nil {
		return fmt.Errorf("set thread high consumption: %w", err)
	}

	return nil
}

func (s *ThreadConsumptionService) replaceThresholds(m map[int]ProjectConsumptionThreshold) {
	s.thresholdMu.Lock()
	defer s.thresholdMu.Unlock()

	s.thresholds = m
	s.thresholdReady = true
}

// Threshold returns the cached threshold of a department from the last JudgeAll.
func (s *ThreadConsumptionService) Threshold(projectID int) (ProjectConsumptionThreshold, bool) {
	s.thresholdMu.RLock()
	defer s.thresholdMu.RUnlock()

	th, ok := s.thresholds[projectID]

	return th, ok
}

// ThresholdsReady reports whether JudgeAll has completed successfully at least once.
func (s *ThreadConsumptionService) ThresholdsReady() bool {
	s.thresholdMu.RLock()
	defer s.thresholdMu.RUnlock()

	return s.thresholdReady
}
