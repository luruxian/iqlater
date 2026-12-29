// 职责: 汇总一个公司今日和近 30 天的 Token 诊断费用。
// 关联文件:
//   internal/server/biz/ri_ai_settings.go
//   internal/server/biz/ri_ai_types.go
//   internal/ent/schema/usage_log.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md
// 注意事项:
//   诊断用量的 project_id 为 0，归属由渠道所在公司决定，因此只能靠上下文里的公司过滤，不能按部门查。
//   没有价格的用量 total_cost 为 NULL，单独计数，不能当作 0 元。

package biz

import (
	"context"
	"fmt"
	"time"

	"entgo.io/ent/dialect/sql"

	"github.com/looplj/axonhub/internal/ent/usagelog"
)

// advisorCosts returns the diagnosis cost since midnight in loc, and since midnight 29 days earlier.
func (s *RoundInsightService) advisorCosts(ctx context.Context, companyID int, now time.Time, loc *time.Location) (today, last30 AIAdvisorCost, err error) {
	local := now.In(loc)
	midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)

	if today, err = s.advisorCostSince(ctx, companyID, midnight); err != nil {
		return AIAdvisorCost{}, AIAdvisorCost{}, err
	}

	last30, err = s.advisorCostSince(ctx, companyID, midnight.AddDate(0, 0, -29))
	if err != nil {
		return AIAdvisorCost{}, AIAdvisorCost{}, err
	}

	return today, last30, nil
}

func (s *RoundInsightService) advisorCostSince(ctx context.Context, companyID int, since time.Time) (AIAdvisorCost, error) {
	db := s.entFromContext(ctx)

	return runInCompany(ctx, db, companyID, "ai-advisor-costs", func(ctx context.Context) (AIAdvisorCost, error) {
		var rows []struct {
			Cost   float64 `json:"cost"`
			Calls  int     `json:"calls"`
			Priced int     `json:"priced"`
		}

		err := db.UsageLog.Query().
			Where(usagelog.SourceEQ(usagelog.SourceAiAdvisor), usagelog.CreatedAtGTE(since)).
			Aggregate(
				func(sel *sql.Selector) string {
					return sql.As(fmt.Sprintf("COALESCE(SUM(%s), 0)", sel.C(usagelog.FieldTotalCost)), "cost")
				},
				func(*sql.Selector) string { return sql.As("COUNT(*)", "calls") },
				func(sel *sql.Selector) string {
					return sql.As(fmt.Sprintf("COUNT(%s)", sel.C(usagelog.FieldTotalCost)), "priced")
				},
			).Scan(ctx, &rows)
		if err != nil {
			return AIAdvisorCost{}, fmt.Errorf("failed to sum AI advisor costs: %w", err)
		}

		if len(rows) == 0 {
			return AIAdvisorCost{}, nil
		}

		return AIAdvisorCost{Cost: rows[0].Cost, Calls: rows[0].Calls, UnpricedCalls: rows[0].Calls - rows[0].Priced}, nil
	})
}
