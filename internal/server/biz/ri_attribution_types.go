// 职责: 定义按会话或轮次分批统计的输入归因汇总及可定位证据。
// 关联文件:
//   internal/server/biz/ri_attribution.go
//   internal/server/biz/ri_attribution_engine.go
//   internal/server/gql/round_insight.graphql
// 注意事项: 原始估算和按用量校准的贡献分开；费用缺失为 nil，不能当作免费。

package biz

import "github.com/looplj/axonhub/internal/objects"

type RoundAttribution struct {
	Total, Processed, Rounds, Measured, Covered, Priced, Costed int
	// Failed and Canceled count the requests of Total by their final status, processed or not.
	Failed, Canceled                                          int
	Input, Cached, Output, CoveredInput, Raw, First, Repeated int
	InputCost, TotalCost                                        *float64
	Truncated, CanInspect                                       bool
	Rows                                                        []*RoundAttributionRow
	// SessionRounds and SessionTotal always describe the whole visible session,
	// even when a since/until window narrows Rounds and Total.
	SessionRounds, SessionTotal int
	// Facts is the deterministic, cache-aware analysis (see ri_facts.go).
	Facts objects.JSONRawMessage
	// Timeline is the bounded per-step history used by the server-side advisor (see
	// ri_facts_timeline.go). It is deliberately absent from the GraphQL schema.
	Timeline objects.JSONRawMessage
}

type RoundAttributionRow struct {
	Dimension, Kind, Name                                 string
	Raw, First, Repeated, Definitions, Arguments, Results int
	Calls, Occurrences, Tools                             int
	Cost                                                  *float64
	Unused                                                bool
	RoundID                                               objects.GUID
	Step, Position                                        int
}
