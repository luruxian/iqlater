// 职责: 使用明确的合成 Claude JSONL 验证解析、分支、去重和损坏输入保护。
// 关联文件:
//
//	internal/server/biz/claude_session_parser.go
//	internal/server/biz/codex_session_import_test.go
package biz

import (
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

const claudeArchiveFixture = `{"type":"file-history-snapshot","snapshot":{}}
{"type":"user","sessionId":"synthetic-session","uuid":"u1","parentUuid":null,"timestamp":"2026-12-08T01:00:00Z","version":"2.1","message":{"role":"user","content":"hello"}}
{"type":"assistant","sessionId":"synthetic-session","uuid":"a1","parentUuid":"u1","timestamp":"2026-12-08T01:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":"answer"},{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"example.txt"}}]}}
{"type":"user","sessionId":"synthetic-session","uuid":"t1","parentUuid":"a1","timestamp":"2026-12-08T01:00:02Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"synthetic output"}]}}
`

func TestClaudeArchiveParser(t *testing.T) {
	a, e := ParseSessionArchive([]byte(claudeArchiveFixture))
	require.NoError(t, e)
	require.Equal(t, "claude_code", a.Provider)
	require.Len(t, a.Messages, 3)
	require.Equal(t, "a1", a.Messages[2].ParentSourceID)
	again, e := ParseSessionArchive([]byte(strings.ReplaceAll(claudeArchiveFixture, "\":\"", "\": \"")))
	require.NoError(t, e)
	require.Equal(t, a.Messages[0].Hash, again.Messages[0].Hash)
	branch := `{"type":"assistant","sessionId":"synthetic-session","uuid":"a2","parentUuid":"u1","timestamp":"2026-12-08T01:00:03Z","message":{"role":"assistant","content":"alternate"}}` + "\n"
	a, e = ParseSessionArchive([]byte(claudeArchiveFixture + branch))
	require.NoError(t, e)
	require.Len(t, a.Messages, 4)
	require.Equal(t, "u1", a.Messages[3].ParentSourceID)
	_, e = ParseSessionArchive([]byte(claudeArchiveFixture + strings.ReplaceAll(branch, "synthetic-session", "different")))
	require.Error(t, e)
	_, e = ParseSessionArchive([]byte(strings.Replace(claudeArchiveFixture, `"parentUuid":null`, `"parentUuid":"a1"`, 1)))
	require.Error(t, e)
	metadataParent := strings.Replace(claudeArchiveFixture, `"parentUuid":"u1"`, `"parentUuid":"meta1"`, 1)
	metadataParent += `{"type":"progress","uuid":"meta1","parentUuid":"u1"}` + "\n"
	linked, e := ParseSessionArchive([]byte(metadataParent))
	require.NoError(t, e)
	require.Equal(t, "u1", linked.Messages[1].ParentSourceID)
	subagent := strings.ReplaceAll(claudeArchiveFixture, `"sessionId":"synthetic-session"`, `"isSidechain":true,"agentId":"agent-one","sessionId":"synthetic-session"`)
	agentArchive, e := ParseSessionArchive([]byte(subagent))
	require.NoError(t, e)
	require.Equal(t, "synthetic-session/agent/agent-one", agentArchive.SessionID)
	duplicate, e := ParseSessionArchive([]byte(claudeArchiveFixture + strings.Split(claudeArchiveFixture, "\n")[1] + "\n"))
	require.NoError(t, e)
	require.Len(t, duplicate.Messages, 3)
	_, e = ParseSessionArchive([]byte(claudeArchiveFixture + "{"))
	require.Error(t, e)
	_, e = ParseSessionArchive([]byte(strings.ReplaceAll(claudeArchiveFixture, `"type":"user","sessionId"`, `"isSidechain":true,"type":"user","sessionId"`)))
	require.Error(t, e)
}
