// 职责: 验证工具诊断分类、失败摘要提取和原文透传。
// 关联文件:
//   internal/server/biz/round_tool_diagnostic.go

package biz

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

func TestToolFailureCategory(t *testing.T) {
	for text, want := range map[string]string{
		"--- FAIL: TestRoundOutcomeBoundaries/stream_interrupted": "test_failed",
		"permission denied": "permission", "No such file or directory": "not_found", "command not found": "command_missing", "connection refused": "network", "deadline exceeded": "timeout", "error TS1234": "compile", "Cannot find module foo": "dependency", "invalid argument": "invalid_argument", "[exit code: 1]": "other",
	} {
		require.Equal(t, want, toolFailureCategory(text), text)
	}
}

func TestToolDiagnostic(t *testing.T) {
	args := `{"description":"运行轮次状态边界单测并核对失败分类","command":"go test -v ./..."}`
	out := "--- FAIL: TestRoundOutcomeBoundaries/stream_interrupted (0.00s)\n    Error Trace: E:/private/test.go:49\nError: Not equal:\n expected: \"failed\"\n actual  : \"canceled\"\n[exit code: 1]"
	d := toolDiagnostic(&args, out, true)
	require.Equal(t, "运行轮次状态边界单测并核对失败分类", *d.Description)
	require.Equal(t, "go test -v ./...", *d.Command)
	require.Contains(t, *d.ErrorExcerpt, "TestRoundOutcomeBoundaries/stream_interrupted")
	require.Contains(t, *d.ErrorExcerpt, `expected: "failed"`)
	require.Contains(t, *d.ErrorExcerpt, `actual: "canceled"`)
	require.Equal(t, out, *d.Output)
	require.False(t, d.Truncated)
	withPrivate := toolDiagnostic(&args, "path/to/module@version\n密码\nSENSITIVE\n"+out, true)
	require.Contains(t, *withPrivate.Output, "SENSITIVE")
	require.Contains(t, *withPrivate.ErrorExcerpt, "FAIL: TestRoundOutcomeBoundaries/stream_interrupted")
	require.Contains(t, *withPrivate.ErrorExcerpt, `expected: "failed"`)
	require.Contains(t, *withPrivate.ErrorExcerpt, `actual: "canceled"`)
	require.Contains(t, *withPrivate.ErrorExcerpt, "Error: Not equal")
	require.Contains(t, *withPrivate.ErrorExcerpt, "Exit code: 1")
	cmd := `{"cmd":"git status"}`
	ok := toolDiagnostic(&cmd, "OK", false)
	require.Nil(t, ok.ErrorExcerpt)
	require.Equal(t, "git status", *ok.Command)
	require.False(t, ok.Truncated)
}

func TestToolDiagnosticRaw(t *testing.T) {
	args := `{"description":"export AWS_SECRET_ACCESS_KEY=abc","command":"psql postgres://u:pw@h/db -c 'select 1'"}`
	d := toolDiagnostic(&args, "password: hunter2\npermission denied", true)
	require.Equal(t, "export AWS_SECRET_ACCESS_KEY=abc", *d.Description)
	require.Equal(t, "psql postgres://u:pw@h/db -c 'select 1'", *d.Command)
	require.Equal(t, "password: hunter2\npermission denied", *d.Output)
	require.Contains(t, *d.ErrorExcerpt, "Permission denied")
	bad := `not json {`
	require.Equal(t, bad, *toolDiagnostic(&bad, "", true).Command)
	big := toolDiagnostic(nil, strings.Repeat("x", 2<<20), true)
	require.True(t, big.Truncated)
	require.Len(t, *big.Output, 1<<20)
}

func TestToolDiagnosticLimitsAndFallback(t *testing.T) {
	long := strings.Repeat("y", 2<<20)
	args, _ := json.Marshal(map[string]string{"description": long, "command": long})
	raw := string(args)
	d := toolDiagnostic(&raw, "", false)
	require.Equal(t, 1<<20, len(*d.Description))
	require.Equal(t, 1<<20, len(*d.Command))
	require.True(t, d.Truncated)
	// 合法 JSON 但没有 command/cmd 时，返回原始参数作为命令。
	other := `{"path":"a.go","pattern":"TODO"}`
	got := toolDiagnostic(&other, "", true)
	require.Equal(t, other, *got.Command)
	require.Nil(t, got.Description)
	require.False(t, got.Truncated)
	bigOther := `{"path":"` + long + `"}`
	cut := toolDiagnostic(&bigOther, "", true)
	require.Equal(t, 1<<20, len(*cut.Command))
	require.True(t, cut.Truncated)
}
