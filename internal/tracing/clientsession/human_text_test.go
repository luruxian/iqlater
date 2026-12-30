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

func TestHumanTextSkipsHarnessTimeNote(t *testing.T) {
	note := "Time sampled while preparing turn 1, step 1: 2026-12-08T17:27:54+08:00[Asia/Shanghai]\nBrowser time zone for this request: Asia/Shanghai."
	_, ok := HumanText(note)
	require.False(t, ok)

	got, ok := HumanText("Time sampled at noon looks wrong, why?")
	require.True(t, ok)
	require.Equal(t, "Time sampled at noon looks wrong, why?", got)

	// The note must keep counting for session recognition, or existing conversations would get new ids.
	require.Equal(t, note, cleanText(note))
}

func TestHumanTextDropsLocalCommands(t *testing.T) {
	local := "<local-command-caveat>The command below was run directly in Claude Code.</local-command-caveat>\n\n" +
		"<command-name>/model</command-name>\n            <command-message>model</command-message>\n            <command-args>default</command-args>\n\n" +
		"<local-command-stdout>Set model to `claude-opus-5-6`</local-command-stdout>\n"

	got, ok := HumanText(local + "\n修复登录超时")
	require.True(t, ok)
	require.Equal(t, "修复登录超时", got)

	_, ok = HumanText(local)
	require.False(t, ok)

	// A command sent to the model carries the person's words.
	skill := "<command-name>/plan</command-name>\n<command-args>修复登录超时</command-args>"
	got, ok = HumanText(skill)
	require.True(t, ok)
	require.Equal(t, skill, got)
}
