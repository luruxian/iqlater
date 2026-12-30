// 职责: 验证客户端标题请求的识别和标题响应的解析。
// 关联文件:
//   internal/tracing/clientsession/title.go
//   internal/tracing/clientsession/opening_test.go

package clientsession

import (
	"testing"

	"github.com/stretchr/testify/require"
)

const ccTitleBody = `{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"<tools-used-before-summary>x</tools-used-before-summary>\n<session>\nhi\n</session>"}]}],
 "output_config":{"format":{"type":"json_schema","schema":{"type":"object","required":["title"],"properties":{"title":{"type":"string"}}}}}}`

func TestIsTitleRequest(t *testing.T) {
	require.True(t, IsTitleRequest([]byte(ccTitleBody)))
	require.True(t, IsTitleRequest([]byte(dshTitleBody)))
	require.True(t, IsTitleRequest([]byte(`{"input":[{"role":"developer","content":"title"},{"role":"user","content":[{"type":"input_text","text":"Generate the session title from this JSON array of human messages:\n[{\"seq\":8,\"text\":\"检查网络\"}]"}]}]}`)))
	require.False(t, IsTitleRequest([]byte(`{"messages":[{"role":"user","content":"Write a title"}]}`)))
	// A person's own structured request is not a title request.
	require.False(t, IsTitleRequest([]byte(`{"messages":[{"role":"user","content":"<session>hi</session>"}],"output_config":{"format":{"schema":{"properties":{"title":{},"body":{}}}}}}`)))
	require.False(t, IsTitleRequest([]byte(`{"messages":[{"role":"user","content":"hi"}],"output_config":{"format":{"schema":{"properties":{"title":{}}}}}}`)))
	require.False(t, IsTitleRequest(nil))
}

func TestIsSecurityCheck(t *testing.T) {
	require.True(t, IsSecurityCheck([]byte(`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2"},{"type":"text","text":"You are a security monitor for autonomous AI coding agents.\n\n## Context"}],"messages":[{"role":"user","content":"<transcript>\n"}]}`)))
	require.False(t, IsSecurityCheck([]byte(`{"system":"You are Claude Code.","messages":[{"role":"user","content":"You are a security monitor for autonomous AI coding agents."}]}`)))
	require.False(t, IsSecurityCheck(nil))
}

func TestTitleFromResponse(t *testing.T) {
	for body, want := range map[string]string{
		`{"content":[{"type":"thinking","thinking":"no"},{"type":"text","text":"代码审查"}]}`:                       "代码审查",
		`{"content":[{"type":"text","text":"{\"title\": \"排查页面编号\"}"}]}`:                                        "排查页面编号",
		"{\"content\":[{\"type\":\"text\",\"text\":\"```json\\n{\\\"title\\\":\\\"围栏\\\"}\\n```\"}]}":           "围栏",
		`{"output":[{"type":"reasoning"},{"type":"message","content":[{"type":"output_text","text":"检查网络"}]}]}`: "检查网络",
		`{"choices":[{"message":{"content":"检查网络"}}]}`:                                                          "检查网络",
	} {
		got, ok := TitleFromResponse([]byte(body))
		require.True(t, ok, body)
		require.Equal(t, want, got)
	}

	for _, body := range []string{``, `{}`, `{"content":[]}`, `{"content":[{"type":"text","text":"{\"title\":\"\"}"}]}`, `{"content":[{"type":"text","text":"{\"title\":"}]}`} {
		_, ok := TitleFromResponse([]byte(body))
		require.False(t, ok, body)
	}
}
