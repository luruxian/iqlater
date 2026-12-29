// 职责: 定义公司 AI 分析的设置视图、渠道选项、用量、费用、测试结果、建议结果及更新输入。
// 关联文件:
//   internal/server/gql/ai_advisor.graphql
//   internal/server/gql/gqlgen.yml
// 注意事项: 建议结果面向员工，不含模型、渠道和提示词；建议条目是经过校验的 JSON，只含统计与位置，不含会话正文。

package biz

import (
	"time"

	"github.com/looplj/axonhub/internal/objects"
)

// Status values of RoundAIAdvice. Only "ready" carries items.
const (
	RoundAIAdviceDisabled   = "disabled"   // the company has not enabled or configured the advisor
	RoundAIAdviceIneligible = "ineligible" // nothing worth analyzing; Reason says why
	RoundAIAdvicePending    = "pending"    // generation queued or running, poll again
	RoundAIAdviceReady      = "ready"
	RoundAIAdviceFailed     = "failed" // Reason is a short machine code, never an upstream message
)

// RoundAIAdvice is what an employee sees. It never reveals the model, the channel or the prompt.
type RoundAIAdvice struct {
	Status      string
	Reason      string
	Summary     string
	Items       objects.JSONRawMessage
	GeneratedAt *time.Time
	// Stale means the underlying data changed after generation but a newer result is not ready yet.
	Stale bool
	// Trimmed means the digest sent to the model was reduced to fit the budget.
	Trimmed  bool
	Language string
}

// AIAdvisorUsage is today's activity of one company's advisor, connection tests included. Costs come from usage logs.
type AIAdvisorUsage struct {
	CallsToday       int
	CacheHitsToday   int
	FailuresToday    int
	PromptTokens     int
	CompletionTokens int
	AvgLatencyMs     int
	LastError        string
}

// Values of AIAdvisorSettings.Problem. Empty means the configured channel can be used.
const (
	AIAdvisorProblemChannelMissing  = "channel_missing"
	AIAdvisorProblemChannelDisabled = "channel_disabled"
	AIAdvisorProblemModelMissing    = "model_missing"
)

// AIAdvisorModelOption is one model of a channel. ContextLength 0 means unknown.
type AIAdvisorModelOption struct {
	Model         string
	Priced        bool
	ContextLength int
}

// AIAdvisorChannelOption is one enabled channel of the company.
type AIAdvisorChannelOption struct {
	ID     objects.GUID
	Name   string
	Models []AIAdvisorModelOption
}

// AIAdvisorCost sums the recorded cost of a period. Calls without a price count in UnpricedCalls and add nothing to Cost.
type AIAdvisorCost struct {
	Cost          float64
	Calls         int
	UnpricedCalls int
}

// AIAdvisorSettings is the company-admin view of the configuration.
type AIAdvisorSettings struct {
	Enabled            bool
	ChannelID          *objects.GUID
	Model              string
	Problem            string
	ContextWindow      int
	MaxOutputTokens    int
	InputBudgetPercent int
	TimeoutSeconds     int
	Concurrency        int
	MinRequests        int
	MinInputTokens     int
	RegenerateMinutes  int
	SendNames          bool
	PromptSuffix       string
	Usage              AIAdvisorUsage
	CostToday          AIAdvisorCost
	CostLast30Days     AIAdvisorCost
}

// UpdateAIAdvisorSettingsInput changes only the fields that are set.
type UpdateAIAdvisorSettingsInput struct {
	Enabled            *bool
	ChannelID          *objects.GUID
	Model              *string
	ContextWindow      *int
	MaxOutputTokens    *int
	InputBudgetPercent *int
	TimeoutSeconds     *int
	Concurrency        *int
	MinRequests        *int
	MinInputTokens     *int
	RegenerateMinutes  *int
	SendNames          *bool
	PromptSuffix       *string
}

// AIAdvisorTestResult is the outcome of the admin "test connection" action.
type AIAdvisorTestResult struct {
	Success          bool
	LatencyMs        int
	PromptTokens     int
	CompletionTokens int
	OutputValid      bool
	Message          string
}
