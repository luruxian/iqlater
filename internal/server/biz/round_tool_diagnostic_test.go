// 职责: 验证工具诊断分类、受限展示和凭据泄露防护。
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

func TestSanitizedToolDiagnostic(t *testing.T) {
	args := `{"description":"运行轮次状态边界单测并核对失败分类","command":"go test -v ./..."}`
	out := "--- FAIL: TestRoundOutcomeBoundaries/stream_interrupted (0.00s)\n    Error Trace: E:/private/test.go:49\nError: Not equal:\n expected: \"failed\"\n actual  : \"canceled\"\n[exit code: 1]"
	d := sanitizedToolDiagnostic(&args, out, true)
	require.Equal(t, "运行轮次状态边界单测并核对失败分类", *d.Description)
	require.Equal(t, "go test -v ./...", *d.Command)
	require.Contains(t, *d.ErrorExcerpt, "TestRoundOutcomeBoundaries/stream_interrupted")
	require.Contains(t, *d.ErrorExcerpt, `expected: "failed"`)
	require.Contains(t, *d.ErrorExcerpt, `actual: "canceled"`)
	require.NotContains(t, *d.Output, "private")
	require.True(t, d.Truncated)
	withPrivate := sanitizedToolDiagnostic(&args, "path/to/module@version\n密码\nSENSITIVE\n"+out, true)
	require.NotContains(t, *withPrivate.Output, "SENSITIVE")
	require.NotContains(t, *withPrivate.Output, "TestRoundOutcomeBoundaries")
	require.Contains(t, *withPrivate.ErrorExcerpt, `expected: "failed"`)
	require.Contains(t, *withPrivate.ErrorExcerpt, `actual: "canceled"`)
	require.Contains(t, *withPrivate.ErrorExcerpt, "Error: Not equal")
	require.Contains(t, *withPrivate.ErrorExcerpt, "Exit code: 1")
	cmd := `{"cmd":"git status"}`
	ok := sanitizedToolDiagnostic(&cmd, "OK", false)
	require.Nil(t, ok.ErrorExcerpt)
	require.Equal(t, "git status", *ok.Command)
	require.False(t, ok.Truncated)
}

func TestSanitizedToolDiagnosticSecrets(t *testing.T) {
	for _, text := range []string{"账号密码是\nSENSITIVE", "Bearer SENSITIVE", "postgres://foo:SENSITIVE@host", "-----BEGIN PRIVATE KEY-----\nSENSITIVE", "ssh -i SENSITIVE", "Get-Content .env SENSITIVE", "export AWS_SECRET_ACCESS_KEY=SENSITIVE", "func main() {print(SENSITIVE)}", "cat /home/SENSITIVE", "C:\\Users\\SENSITIVE", "expected: SENSITIVE", "access_token=SENSITIVE", "sk-SENSITIVE"} {
		raw, err := json.Marshal(map[string]string{"description": "查看" + text, "command": text, "content": text})
		require.NoError(t, err)
		args := string(raw)
		d := sanitizedToolDiagnostic(&args, text, true)
		b, err := json.Marshal(d)
		require.NoError(t, err)
		require.NotContains(t, string(b), "SENSITIVE")
		require.True(t, d.Truncated)
	}
	d := sanitizedToolDiagnostic(nil, strings.Repeat("x", 100000)+"\npermission denied\n[exit code: 1]", true)
	require.True(t, d.Truncated)
	require.Contains(t, *d.Output, "Permission denied")
	require.Less(t, len(*d.Output), 1024)
}
