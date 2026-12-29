// 职责: 定义平台自有 AI 分析的设置视图、用量、测试结果、建议结果及更新输入。
// 关联文件:
//   internal/server/gql/platform_ai.graphql
//   internal/server/gql/gqlgen.yml
// 注意事项: 设置视图永远不含 API 密钥明文，也不含模型地址以外的凭据；建议条目是经过校验的 JSON，只含统计与位置，不含会话正文。

package biz

import (
	"time"

	"github.com/looplj/axonhub/internal/objects"
)

// Status values of RoundAIAdvice. Only "ready" carries items.
const (
	RoundAIAdviceDisabled   = "disabled"   // platform AI is off or not configured
	RoundAIAdviceIneligible = "ineligible" // too small to analyze, or quota exhausted; Reason says which
	RoundAIAdvicePending    = "pending"    // generation queued or running, poll again
	RoundAIAdviceReady      = "ready"
	RoundAIAdviceFailed     = "failed" // Reason is a short machine code, never an upstream message
)

// RoundAIAdvice is what a customer sees. It never reveals the model, the endpoint or the prompt.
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

// PlatformAIAdvisorUsage is today's platform-side accounting. It is never written to customer usage logs.
type PlatformAIAdvisorUsage struct {
	CallsToday       int
	CacheHitsToday   int
	FailuresToday    int
	PromptTokens     int
	CompletionTokens int
	AvgLatencyMs     int
	LastError        string
}

// PlatformAIAdvisorSettings is the platform-admin view of the configuration.
type PlatformAIAdvisorSettings struct {
	Enabled            bool
	BaseURL            string
	Model              string
	HasAPIKey          bool
	KeyStorageReady    bool
	ContextWindow      int
	MaxOutputTokens    int
	InputBudgetPercent int
	TimeoutSeconds     int
	Concurrency        int
	DailyCallLimit     int
	DailyTokenLimit    int
	MinRequests        int
	MinInputTokens     int
	RegenerateMinutes  int
	SendNames          bool
	PromptSuffix       string
	Usage              PlatformAIAdvisorUsage
}

// UpdatePlatformAIAdvisorSettingsInput changes only the fields that are set.
// APIKey is write-only: nil keeps the stored key, ClearAPIKey removes it.
type UpdatePlatformAIAdvisorSettingsInput struct {
	Enabled            *bool
	BaseURL            *string
	Model              *string
	APIKey             *string
	ClearAPIKey        *bool
	ContextWindow      *int
	MaxOutputTokens    *int
	InputBudgetPercent *int
	TimeoutSeconds     *int
	Concurrency        *int
	DailyCallLimit     *int
	DailyTokenLimit    *int
	MinRequests        *int
	MinInputTokens     *int
	RegenerateMinutes  *int
	SendNames          *bool
	PromptSuffix       *string
}

// PlatformAIAdvisorTestResult is the outcome of the admin "test connection" action.
type PlatformAIAdvisorTestResult struct {
	Success          bool
	LatencyMs        int
	PromptTokens     int
	CompletionTokens int
	OutputValid      bool
	Message          string
}
