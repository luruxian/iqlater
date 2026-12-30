// 职责: 验证测试连接返回的上游原因会去掉密钥和地址并截短，且不进入错误文本。
// 关联文件:
//   internal/server/biz/ai_advisor_caller.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package biz

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAIAdvisorErrorDetail(t *testing.T) {
	cases := map[string]struct {
		detail  string
		secrets []string
		want    string
	}{
		"plain reason":        {detail: "The 'gpt-5.6-sol' model is not supported when using Codex with a ChatGPT account.", want: "The 'gpt-5.6-sol' model is not supported when using Codex with a ChatGPT account."},
		"long model name":     {detail: "no access to claude-3-5-haiku-20241022", want: "no access to claude-3-5-haiku-20241022"},
		"known credential":    {detail: "bad key short-key-1 here", secrets: []string{"short-key", "short-key-1"}, want: "bad key [redacted] here"},
		"tiny secret ignored": {detail: "bad request", secrets: []string{"", "a"}, want: "bad request"},
		"key formats":         {detail: "sk-abc123 Bearer abc.def eyJhbGciOi.eyJzdWIi.sig", want: "[redacted] [redacted] [redacted]"},
		"partly masked key":   {detail: "Incorrect API key provided: sk-ab***wxyz.", want: "Incorrect API key provided: [redacted]"},
		"long token":          {detail: "token 0123456789abcdef0123456789abcdef", want: "token [redacted]"},
		"address with key":    {detail: `Post "https://host/v1?key=abc": EOF`, want: `Post "[url]": EOF`},
		"markup and newlines": {detail: "<b>bad</b>\n\trequest", want: "bad request"},
		"empty":               {detail: "  ", want: ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := WithAIAdvisorErrorDetail(NewAIAdvisorCallError(400, nil), tc.detail, tc.secrets)
			require.Equal(t, tc.want, AIAdvisorErrorDetail(err))
			require.Equal(t, "ai advisor: upstream_error (http 400)", err.Error())
		})
	}

	long := WithAIAdvisorErrorDetail(NewAIAdvisorCallError(400, nil), strings.Repeat("很长", 1000), nil)
	require.Len(t, []rune(AIAdvisorErrorDetail(long)), 300)

	other := errors.New("other")
	require.Equal(t, other, WithAIAdvisorErrorDetail(other, "reason", nil))
	require.Empty(t, AIAdvisorErrorDetail(other))
}
