// 职责: 验证用户问题摘要跳过上下文且不误删普通用户文字。
// 关联文件:
//
//	internal/server/biz/conversation_user_text.go
//	internal/server/biz/trace.go
package biz

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConversationUserText(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{"plain", "  Fix login\nplease  ", "Fix login\nplease"},
		{"environment", "<environment_context>cwd=C:/repo</environment_context>", ""},
		{"mixed", "<environment_context>cwd=C:/repo</environment_context>\nFix login", "Fix login"},
		{"multiple", "<system-reminder data-role=\"context\">setup</system-reminder>\n<environment_context>x</environment_context>\n你好", "你好"},
		{"instructions", "# AGENTS.md instructions for E:/repo\n<INSTRUCTIONS>rules</INSTRUCTIONS>", ""},
		{"truncated", "<environment_context>cwd=C:/repo", ""},
		{"ordinary markup", "Explain <environment_context> please", "Explain <environment_context> please"},
		{"boundary", "<environment_context_example>example</environment_context_example>", "<environment_context_example>example</environment_context_example>"},
	} {
		t.Run(tc.name, func(t *testing.T) { require.Equal(t, tc.want, conversationUserText(tc.input)) })
	}
}

func TestSegmentFirstUserQuerySkipsContext(t *testing.T) {
	user := func(text string) Span {
		return Span{Type: "user_query", Value: &SpanValue{UserQuery: &SpanUserQuery{Text: text}}}
	}
	s := &Segment{RequestSpans: []Span{user("<environment_context>cwd=C:/repo</environment_context>"), user("Fix login")}}
	require.Equal(t, "Fix login", *s.FirstUserQuery())
	s.RequestSpans = s.RequestSpans[:1]
	require.Nil(t, s.FirstUserQuery())
	s.Children = []*Segment{{RequestSpans: []Span{user("Actual question")}}}
	require.Equal(t, "Actual question", *s.FirstUserQuery())
}

func TestCodexConversationTitle(t *testing.T) {
	messages := []CodexArchiveMessage{
		{Role: "user", Text: "<environment_context>cwd=C:/repo</environment_context>"},
		{Role: "user", Text: "# AGENTS.md instructions for C:/repo\nrules"},
		{Role: "assistant", Text: "not a question"},
		{Role: "user", Text: "修复 登录\n问题"},
	}
	require.Equal(t, "修复 登录 问题", codexConversationTitle("session", messages))
	require.Equal(t, "Session session", codexConversationTitle("session", messages[:3]))
	require.Len(t, []rune(codexConversationTitle("session", []CodexArchiveMessage{{Role: "user", Text: strings.Repeat("问", 250)}})), 200)
}
