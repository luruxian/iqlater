// 职责: 定义轮次诊断的输入输出类型，字段名与 internal/server/gql/round_insight.graphql 一一对应（gqlgen 通过 autobind 绑定）。
// 关联文件:
//   internal/server/gql/round_insight.graphql
//   internal/server/biz/round_insight.go
//   internal/server/biz/round_insight_classify.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   所有 Token、耗时字段里“未知”必须用 nil 或单独计数表示，不能写成 0。
//   只保留提取后的短首问，禁止保存完整请求体；FirstUserQuery 由 GraphQL 解析器按需单独取。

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
	SessionKey *string
	StartTime  time.Time
	EndTime    time.Time
	UserID     *objects.GUID
	ModelID    *string
	ModelIDs   []string
	Client     *string
	Sort       *string
	Limit      *int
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
	CompletedRounds      int
	RunningRounds        int
	RecoveredRounds      int
	PartialRounds        int
	FailedRounds         int
	CanceledRounds       int
	CanceledCalls        int
	AnomalyEventCount    int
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

// RoundInsight represents one turn within a trace.
type RoundInsight struct {
	Status            string
	CanceledCalls     int
	TraceGUID         objects.GUID
	Estimated         bool
	OpeningPreview    *string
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

// RoundModelOption counts calls before applying the model selection.
type RoundModelOption struct {
	ModelID   string
	CallCount int
}

type RoundSession struct {
	StartedAt      time.Time
	EndedAt        time.Time
	DurationMs     int
	UserID         *objects.GUID
	FirstUserQuery *string
	// openingIDs are the earliest rounds, tried in order for the opening question.
	openingIDs    []objects.GUID
	ParentKey     *string
	ParentRoundID *objects.GUID
	TaskName      *string
	TestKind      *string // Legacy nullable field for cached clients; never inferred from message content.
	Key           string
	Client        string
	Auxiliary     bool
	// ThreadID is set for user sessions that belong to a thread; only these have titles.
	ThreadID *objects.GUID
	Title    *string
	// TitlePending asks the page to call RefreshSessionTitles for this thread.
	TitlePending bool
	Summary      *RoundInsightSummary
	Rounds       []*RoundInsight
}

// RoundInsightsResult is the answer of the roundInsights query.
type RoundInsightsResult struct {
	Sessions          []*RoundSession
	SessionsTruncated bool
	// OversizedTraces counts traces left out because one trace alone exceeds the load limit.
	OversizedTraces int
	Summary         *RoundInsightSummary
	Rounds          []*RoundInsight
	ModelOptions    []*RoundModelOption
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
	Category     *string
	Name         string
	Outcome      string
	Confidence   string
	ExitCode     *int
	WallTimeMs   *int
	ResultChars  int
	FailureClass *string
}

// RoundToolDiagnostic is produced only for the selected tool, never embedded in a round.
type RoundToolDiagnostic struct {
	Description  *string
	Command      *string
	ErrorExcerpt *string
	Output       *string
	Truncated    bool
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
