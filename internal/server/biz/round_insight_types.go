// 职责: 定义轮次诊断的输入输出类型，字段名与 internal/server/gql/round_insight.graphql 一一对应（gqlgen 通过 autobind 绑定）。
// 关联文件:
//   internal/server/gql/round_insight.graphql
//   internal/server/biz/round_insight.go
//   internal/server/biz/round_insight_classify.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   所有 Token、耗时字段里“未知”必须用 nil 或单独计数表示，不能写成 0。
//   这里只放派生指标，不能放任何消息正文；FirstUserQuery 由 GraphQL 解析器按需单独取。

package biz

import (
	"time"

	"github.com/looplj/axonhub/internal/objects"
)

// Failure layers and confidence levels shared by the backend and the UI.
const (
	RoundLayerUpstream = "upstream"
	RoundLayerOutput   = "output"
	RoundLayerTool     = "tool"

	RoundConfidenceCertain  = "certain"
	RoundConfidenceInferred = "inferred"
	RoundConfidenceNone     = "none"

	RoundOutcomeSuccess = "success"
	RoundOutcomeFailure = "failure"
	RoundOutcomeRunning = "running"
	RoundOutcomeUnknown = "unknown"
)

// Upstream failure classes.
const (
	RoundClassAuth           = "auth"
	RoundClassRateLimit      = "rate_limit"
	RoundClassUnavailable    = "unavailable"
	RoundClassTimeout        = "timeout"
	RoundClassCanceled       = "canceled"
	RoundClassContextLength  = "context_length"
	RoundClassInvalidRequest = "invalid_request"
	RoundClassOther          = "other"
	// RoundClassIncomplete is the output-layer class: the stream ended without a normal finish.
	RoundClassIncomplete = "incomplete"
	// Tool failure classes.
	RoundClassExitCode  = "exit_code"
	RoundClassErrorFlag = "error_flag"
	RoundClassErrorText = "error_text"
)

// RoundInsightsInput selects the rounds to analyze.
type RoundInsightsInput struct {
	StartTime time.Time
	EndTime   time.Time
	UserID    *objects.GUID
	ModelID   *string
	Sort      *string
	Limit     *int
}

// RoundInsightFailureCount counts failures of one layer, class and confidence.
type RoundInsightFailureCount struct {
	Layer      string
	Class      string
	Confidence string
	Count      int
}

// RoundInsightCoverage tells how much of the analyzed data was complete.
type RoundInsightCoverage struct {
	CallCount        int
	CallsWithUsage   int
	CallsWithLatency int
	Truncated        bool
}

// RoundInsightSummary aggregates all rounds of the window, not only the returned ones.
type RoundInsightSummary struct {
	RoundCount           int
	CallCount            int
	DurationP50Ms        int
	DurationP95Ms        int
	ModelMs              int
	GapMs                int
	LongGapMs            int
	InputTokens          int
	CachedTokens         int
	OutputTokens         int
	TokensPerRoundMedian int
	AnomalyRoundCount    int
	Failures             []*RoundInsightFailureCount
	Coverage             *RoundInsightCoverage
}

// RoundInsight is one round (one human turn, one Trace).
type RoundInsight struct {
	ID                objects.GUID
	TraceID           string
	ThreadID          *objects.GUID
	UserID            *objects.GUID
	StartedAt         time.Time
	EndedAt           time.Time
	DurationMs        int
	CallCount         int
	ModelMs           int
	FirstTokenMs      int
	GapMs             int
	LongGapMs         int
	FailedCalls       int
	RetryCount        int
	InputTokens       int
	CachedTokens      int
	OutputTokens      int
	UnknownUsageCalls int
	TotalCost         *float64
	Models            []string
	Failures          []*RoundInsightFailureCount
	FailedMs          int

	traceDBID int
	// usageCalls counts calls that have a usage record; rounds without any are left out of token statistics.
	usageCalls int
}

// RoundInsightsResult is the answer of the roundInsights query.
type RoundInsightsResult struct {
	Summary *RoundInsightSummary
	Rounds  []*RoundInsight
}

// RoundFailure describes why one call or attempt failed.
type RoundFailure struct {
	Layer      string
	Class      string
	StatusCode *int
	Message    *string
}

// RoundAttempt is one upstream attempt of a call.
type RoundAttempt struct {
	Number       int
	Status       string
	ChannelID    *objects.GUID
	StatusCode   *int
	DurationMs   *int
	FirstTokenMs *int
	Failure      *RoundFailure
}

// RoundToolCall is one tool call asked of the client and what came back.
type RoundToolCall struct {
	Name         string
	Outcome      string
	Confidence   string
	ExitCode     *int
	WallTimeMs   *int
	ResultChars  int
	FailureClass *string
}

// RoundCall is one model call inside a round.
type RoundCall struct {
	RequestID       objects.GUID
	Seq             int
	StartedAt       time.Time
	EndedAt         time.Time
	DurationMs      *int
	FirstTokenMs    *int
	GapBeforeMs     *int
	Status          string
	ModelID         string
	Stream          bool
	InputTokens     *int
	CachedTokens    *int
	OutputTokens    *int
	ReasoningTokens *int
	Cost            *float64
	Attempts        []*RoundAttempt
	Failure         *RoundFailure
	Tools           []*RoundToolCall
}

// RoundToolStat aggregates one tool across the round.
type RoundToolStat struct {
	Name             string
	Calls            int
	CertainFailures  int
	InferredFailures int
	Unknown          int
	Running          int
	WallTimeMs       *int
}

// RoundInsightDetail is the answer of the roundInsight query.
type RoundInsightDetail struct {
	Round           *RoundInsight
	Calls           []*RoundCall
	ToolStats       []*RoundToolStat
	ToolAttribution bool
	ToolsAvailable  bool
}
