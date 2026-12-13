// 职责: 验证 Codex JSONL 的消息、工具、双事件去重及非法输入处理。
// 关联文件:
//
//	internal/server/biz/codex_session_parser.go
package biz

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const codexArchiveFixture = `{"type":"session_meta","payload":{"id":"synthetic-session","cli_version":"0.174"}}
{"timestamp":"2026-12-08T01:00:00Z","type":"event_msg","payload":{"type":"user_message","message":"hello"}}
{"timestamp":"2026-12-08T01:00:00Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}}
{"timestamp":"2026-12-08T01:00:01Z","type":"response_item","payload":{"type":"function_call","name":"read_file","call_id":"call-1","arguments":"{\"path\":\"test.txt\"}"}}
{"timestamp":"2026-12-08T01:00:02Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call-1","output":"synthetic file content"}}
{"timestamp":"2026-12-08T01:00:03Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}}
{"timestamp":"2026-12-08T01:00:03Z","type":"event_msg","payload":{"type":"agent_message","message":"done"}}
{"timestamp":"2026-12-08T01:00:04Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":500}}}}
`

func TestCodexArchiveMessagesAndTools(t *testing.T) {
	a, err := ParseCodexArchive([]byte(codexArchiveFixture))
	require.NoError(t, err)
	require.Equal(t, "synthetic-session", a.SessionID)
	require.Len(t, a.Messages, 4)
	require.Equal(t, "user", a.Messages[0].Role)
	require.Contains(t, string(a.Messages[1].Content), "tool_call")
	require.Equal(t, "tool", a.Messages[2].Role)
	require.Equal(t, "synthetic file content", a.Messages[2].Text)
	require.Equal(t, "done", a.Messages[3].Text)
	require.Equal(t, 3, a.Ignored)
	again, err := ParseCodexArchive([]byte(codexArchiveFixture))
	require.NoError(t, err)
	require.Equal(t, a.Messages[0].Hash, again.Messages[0].Hash)
}
func TestCodexArchiveOrigins(t *testing.T) {
	for _, tc := range []struct{ metadata, category string }{
		{`"source":"exec","originator":"codex_exec"`, "exec"},
		{`"source":"vscode","originator":"Codex Desktop"`, "desktop"},
		{`"source":"cli"`, "interactive"},
		{`"source":{"subagent":{"parent_thread_id":"parent"}}`, "other"},
		{`"originator":"unrecognized"`, "unknown"},
	} {
		a, err := ParseCodexArchive([]byte(strings.Replace(codexArchiveFixture, `"cli_version":"0.174"`, `"cli_version":"0.174",`+tc.metadata, 1)))
		require.NoError(t, err)
		require.Equal(t, tc.category, codexSessionCategory(a))
		require.Contains(t, string(codexImportMetadata(a)), `"session_category":"`+tc.category+`"`)
	}
}

func TestCodexArchiveFallback(t *testing.T) {
	a, err := ParseCodexArchive([]byte(`{"type":"session_meta","payload":{"session_id":"fallback"}}
{"timestamp":"2026-12-08T01:00:00Z","type":"event_msg","payload":{"type":"user_message","message":"hello"}}`))
	require.NoError(t, err)
	require.Len(t, a.Messages, 1)
}
func TestCodexArchiveInvalid(t *testing.T) {
	for name, data := range map[string]string{
		"empty": "", "bad_json": "{", "missing_session": `{"type":"event_msg","payload":{"type":"token_count"}}`,
		"conflicting_session": `{"type":"session_meta","payload":{"id":"a"}}
{"type":"session_meta","payload":{"id":"b"}}`,
		"conflicting_aliases": strings.Replace(codexArchiveFixture, `"id":"synthetic-session"`, `"id":"synthetic-session","session_id":"different"`, 1),
		"invalid_timestamp":   strings.Replace(codexArchiveFixture, "2026-12-08T01:00:00Z", "bad", -1),
		"nul":                 codexArchiveFixture + "\x00", "too_large": strings.Repeat(" ", MaxCodexImportBytes+1),
		"truncated": codexArchiveFixture + `{"type":`,
	} {
		t.Run(name, func(t *testing.T) { _, err := ParseCodexArchive([]byte(data)); require.Error(t, err) })
	}
}
