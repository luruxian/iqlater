// 职责: 验证 HumanText 能从客户端包装过的用户消息里取出人真正写的话，并且不影响会话和轮次的哈希。
// 关联文件:
//   internal/tracing/clientsession/humanturn.go
// 注意事项:
//   样例结构取自 WorkBuddy 的真实请求：<system-reminder data-role="..."> 加 <user_query>。

package clientsession

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHumanText(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
		ok   bool
	}{
		{"plain text", "帮我看一下这个报错", "帮我看一下这个报错", true},
		{"reminder with attributes then user_query", "<system-reminder data-role=\"additional-data\">\n<current_time>\nThursday\n</current_time>\n</system-reminder>\n<user_query>我的管理员账号密码是多少</user_query>", "我的管理员账号密码是多少", true},
		{"multi line user_query", "<system-reminder data-role=\"x\">ctx</system-reminder>\n<user_query>http://192.168.4.10:8090\n这个</user_query>", "http://192.168.4.10:8090\n这个", true},
		{"reminder only", "<system-reminder data-role=\"user-context\">\n<user_info>OS Version: win32</user_info>\n</system-reminder>", "", false},
		{"compact summary only", "<system-reminder data-role=\"compact-summary\">\nThis session continues a previous conversation...\n</system-reminder>", "", false},
		{"reminder without attributes", "<system-reminder>ctx</system-reminder>\n再试一下呢", "再试一下呢", true},
		{"empty", "   ", "", false},
		{"environment context injected by a client", "<environment_context>\n<cwd>/repo</cwd>\n</environment_context>", "", false},
		{"task notification", "<task-notification>done</task-notification>", "", false},
		{"empty user_query", "<system-reminder>ctx</system-reminder><user_query>  </user_query>", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := HumanText(tc.raw)
			require.Equal(t, tc.ok, ok)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestHumanTextDoesNotChangeTurnDerivation(t *testing.T) {
	// cleanText feeds the thread and turn hashes; it must keep ignoring reminders that carry attributes,
	// otherwise every existing conversation would get new ids after an upgrade.
	raw := "<system-reminder data-role=\"x\">ctx</system-reminder>\n<user_query>hello</user_query>"
	require.Equal(t, raw, cleanText(raw))

	text, ok := HumanText(raw)
	require.True(t, ok)
	require.Equal(t, "hello", text)
}

func TestHumanTextDropsIDEContext(t *testing.T) {
	got, ok := HumanText("<ide_opened_file>The user opened a.md</ide_opened_file> hi")
	require.True(t, ok)
	require.Equal(t, "hi", got)

	_, ok = HumanText("<ide_selection>x</ide_selection>")
	require.False(t, ok)
}
