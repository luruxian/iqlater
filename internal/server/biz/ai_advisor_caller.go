// 职责: 定义 Token 诊断调用大模型的接口、入参、结果和脱敏错误，由 orchestrator 经公司渠道实现。
// 关联文件:
//   internal/server/orchestrator/ai_advisor.go
//   internal/server/biz/ri_ai_client.go
//   internal/server/biz/round_insight.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md
// 注意事项:
//   biz 不能引用 orchestrator，所以接口放在这里，由 fx 注入实现。
//   错误文本只含短码和 HTTP 状态码，不能包装上游错误，其文本可能带有上游正文或地址。
//   上游原因只在测试连接时单独附带，去掉密钥和地址后显示给公司管理员，不能写入日志、数据库或失败记录。

package biz

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/looplj/axonhub/llm"
)

const (
	aiAdvisorDetailMaxRunes = 300
	// Shorter credential values would blank out ordinary words.
	aiAdvisorSecretMinLen = 8
	aiAdvisorRedacted     = "[redacted]"
)

var (
	aiAdvisorHTMLPage = regexp.MustCompile(`(?i)<!doctype|<html`)
	aiAdvisorURL      = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>]+`)
	// Bearer values, common key prefixes, JWTs, partly masked keys and long random strings.
	// "-" and "/" are left out of the last one so that long model names stay readable.
	aiAdvisorSecret = regexp.MustCompile(`(?i:\bbearer\s+\S+)|\bsk-[\w*.-]+|\bAIza[\w*-]+|\beyJ[\w.-]+|[\w-]*\*{3,}[\w*-]*|[\w+=]{32,}`)
)

// AIAdvisorCall is one diagnosis request sent through a channel of the company that pays for it.
type AIAdvisorCall struct {
	CompanyID, ChannelID int
	Model, System, User  string
	MaxOutputTokens      int
	Timeout              time.Duration
	// UpstreamDetail asks for the upstream's reason on failure. Only the connection test sets it: its input is
	// synthetic, while a diagnosis carries request data that an upstream may echo.
	UpstreamDetail bool
	// ResponseFormat is the structured output to ask for; nil means AIAdvisorResponseFormat.
	ResponseFormat *llm.ResponseFormat
}

// AIAdvisorReply is the complete text of a successful call.
type AIAdvisorReply struct {
	Content                        string
	PromptTokens, CompletionTokens int
}

// AIAdvisorCaller sends a diagnosis request through the gateway.
type AIAdvisorCaller interface {
	CallAIAdvisor(ctx context.Context, call AIAdvisorCall) (*AIAdvisorReply, error)
}

// NewAIAdvisorCallError reduces a failed call to a short code and an HTTP status. cause is only classified, never kept.
func NewAIAdvisorCallError(status int, cause error) error {
	reason := riAITransportReason(cause)
	if reason != riAIReasonTimeout && status != 0 {
		return &riAICallError{Reason: riAIReasonUpstream, Status: status}
	}

	return &riAICallError{Reason: reason}
}

// WithAIAdvisorErrorDetail attaches the upstream's reason to a call error.
// Secrets, addresses and markup are removed and the rest is truncated. err's own text stays unchanged.
func WithAIAdvisorErrorDetail(err error, detail string, secrets []string) error {
	var callErr *riAICallError
	if !errors.As(err, &callErr) {
		return err
	}

	withDetail := *callErr
	withDetail.detail = cleanAIAdvisorDetail(detail, secrets)

	return &withDetail
}

func cleanAIAdvisorDetail(detail string, secrets []string) string {
	if aiAdvisorHTMLPage.MatchString(detail) {
		return ""
	}

	detail = riAIClean(detail, 0)

	// Longest first, so that a secret containing another one is removed whole.
	secrets = slices.Clone(secrets)
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })

	for _, secret := range secrets {
		if len(secret) >= aiAdvisorSecretMinLen {
			detail = strings.ReplaceAll(detail, secret, aiAdvisorRedacted)
		}
	}

	detail = aiAdvisorURL.ReplaceAllString(detail, "[url]")
	detail = aiAdvisorSecret.ReplaceAllString(detail, aiAdvisorRedacted)

	return riAISanitizeText(detail, aiAdvisorDetailMaxRunes)
}

// AIAdvisorErrorDetail returns the attached reason, or "".
func AIAdvisorErrorDetail(err error) string {
	var callErr *riAICallError
	if errors.As(err, &callErr) {
		return callErr.detail
	}

	return ""
}

// NewAIAdvisorInvalidOutputError reports an empty or truncated reply.
func NewAIAdvisorInvalidOutputError() error {
	return &riAICallError{Reason: riAIReasonInvalidOutput}
}

// AIAdvisorResponseFormat is the structured output of a diagnosis.
func AIAdvisorResponseFormat() *llm.ResponseFormat {
	return &llm.ResponseFormat{
		Type:       "json_schema",
		JSONSchema: json.RawMessage(`{"name":"advice","strict":true,"schema":` + riAISchemaJSON + `}`),
	}
}

// SetAIAdvisorCaller wires the gateway caller at startup, before any request is served.
func (s *RoundInsightService) SetAIAdvisorCaller(c AIAdvisorCaller) {
	s.aiCaller = c
}
