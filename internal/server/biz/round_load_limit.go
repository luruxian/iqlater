// 职责: 加载调用前按 trace 计数，选出不超过上限的 trace，避免轮次洞察一次读入过多历史请求。
// 关联文件:
//   internal/server/biz/round_insight.go
//   internal/server/biz/ri_snapshots.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md
// 注意事项:
//   超大 trace 必须整个跳过：只加载一部分会改变轮次划分和轮次 ID。
//   计数条件必须与 loadCalls 一致，并使用调用方 ctx，否则成员会因看不到的请求而失去自己的轮次。

package biz

import (
	"context"
	"fmt"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
)

const (
	// roundInsightMaxTraceCalls is the most calls one trace may hold and still be analyzed.
	roundInsightMaxTraceCalls = 20000
	// roundInsightMaxLoadCalls is the most calls one query loads over all traces.
	roundInsightMaxLoadCalls = 50000
)

type roundLoadLimits struct{ perTrace, total int }

type roundTraceSelection struct {
	ids       []int // in input order
	oversized int   // traces skipped because they exceed the per-trace limit
	cut       bool  // the budget ran out before the last trace
}

// selectLoadableTraces picks the traces whose calls fit the limits. ids must start with the most recent trace:
// selection stops at the first one over budget, so what is left out is always the oldest part.
func (s *RoundInsightService) selectLoadableTraces(ctx context.Context, client *ent.Client, ids []int, budget int) (roundTraceSelection, error) {
	var out roundTraceSelection

	for _, chunk := range chunkInts(ids, roundInsightChunk) {
		var rows []struct {
			TraceID int `json:"trace_id"`
			Count   int `json:"count"`
		}

		err := client.Request.Query().
			Where(request.TraceIDIn(chunk...), request.ProjectIDNEQ(0)).
			GroupBy(request.FieldTraceID).
			Aggregate(ent.Count()).
			Scan(ctx, &rows)
		if err != nil {
			return roundTraceSelection{}, fmt.Errorf("count round requests: %w", err)
		}

		counts := make(map[int]int, len(rows))
		for _, row := range rows {
			counts[row.TraceID] = row.Count
		}

		for _, id := range chunk {
			n := counts[id]
			if n == 0 {
				continue
			}

			if n > s.loadLimits.perTrace {
				out.oversized++
				continue
			}

			if n > budget {
				out.cut = true
				return out, nil
			}

			budget -= n
			out.ids = append(out.ids, id)
		}
	}

	return out, nil
}
