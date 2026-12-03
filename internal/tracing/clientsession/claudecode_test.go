// 职责: 验证 Claude Code 请求的会话与轮次识别。
// 关联文件:
//   internal/tracing/clientsession/claudecode.go
//   internal/tracing/clientsession/clientsession.go

package clientsession

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

const ccSession = "11111111-2222-4333-8444-555555555555"

func ccUserID() string {
	b, _ := json.Marshal(map[string]string{"device_id": "d", "account_uuid": "a", "session_id": ccSession})
	return string(b)
}

func ccReq(t *testing.T, projectID int, messages string) Request {
	t.Helper()

	uid, err := json.Marshal(ccUserID())
	require.NoError(t, err)

	body := `{"metadata":{"user_id":` + string(uid) + `},"messages":` + messages + `}`

	return Request{Method: http.MethodPost, Path: "/anthropic/v1/messages", Header: http.Header{}, Body: []byte(body), ProjectID: projectID}
}

func ccRecognize(t *testing.T, projectID int, messages string) Result {
	t.Helper()

	res, ok := Recognize(ccReq(t, projectID, messages))
	require.True(t, ok)
	require.Equal(t, "claude_code", res.Client)
	require.Equal(t, ccSession, res.ThreadID)
	require.Equal(t, ccSession, res.VendorSessionID)
	require.Equal(t, KindUser, res.Kind)

	return res
}

func TestClaudeCode_SystemReminderDoesNotSplitTurn(t *testing.T) {
	first := ccRecognize(t, 1, `[{"role":"user","content":[
		{"type":"text","text":"<system-reminder>\nfoo 1\n</system-reminder>"},
		{"type":"text","text":"改登录页"}]}]`)
	second := ccRecognize(t, 1, `[
		{"role":"user","content":[{"type":"text","text":"<system-reminder>\nbar 2\nmore\n</system-reminder>"},{"type":"text","text":"改登录页"}]},
		{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"x","input":{}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}]`)

	require.NotEmpty(t, first.TraceID)
	require.Equal(t, first.TraceID, second.TraceID)
}

func TestClaudeCode_NewPromptNewTurn(t *testing.T) {
	a := ccRecognize(t, 1, `[{"role":"user","content":"改登录页"}]`)
	b := ccRecognize(t, 1, `[{"role":"user","content":"改登录页"},{"role":"assistant","content":"好"},{"role":"user","content":"再加忘记密码"}]`)

	require.NotEqual(t, a.TraceID, b.TraceID)
	require.Equal(t, a.ThreadID, b.ThreadID)
}

func TestClaudeCode_RepeatedSamePromptIsNewTurn(t *testing.T) {
	a := ccRecognize(t, 1, `[{"role":"user","content":"继续"}]`)
	b := ccRecognize(t, 1, `[{"role":"user","content":"继续"},{"role":"assistant","content":"好"},{"role":"user","content":"继续"}]`)

	require.NotEqual(t, a.TraceID, b.TraceID)
}

func TestClaudeCode_TurnIDIncludesProject(t *testing.T) {
	a := ccRecognize(t, 1, `[{"role":"user","content":"x"}]`)
	b := ccRecognize(t, 2, `[{"role":"user","content":"x"}]`)

	require.NotEqual(t, a.TraceID, b.TraceID)
	require.Contains(t, a.TraceID, "cc-")
	require.Equal(t, "cc-", a.TraceID[:3])
	require.Equal(t, "cc-", b.TraceID[:3])
}

func TestClaudeCode_RejectsOtherPath(t *testing.T) {
	req := ccReq(t, 1, `[{"role":"user","content":"x"}]`)
	req.Path = "/v1/chat/completions"
	_, ok := recognizeClaudeCode(req)
	require.False(t, ok)
}

func TestClaudeCode_ReminderOnlyMessageDoesNotChangeTurn(t *testing.T) {
	base := ccRecognize(t, 1, `[{"role":"user","content":"改登录页"},{"role":"assistant","content":"ok"}]`)
	with := ccRecognize(t, 1, `[{"role":"user","content":"改登录页"},{"role":"assistant","content":"ok"},
		{"role":"user","content":[{"type":"text","text":"<system-reminder>x</system-reminder>"}]}]`)

	require.NotEmpty(t, base.TraceID)
	require.Equal(t, base.TraceID, with.TraceID)
}

func TestClaudeCode_SubagentIsAuxiliary(t *testing.T) {
	req := ccReq(t, 1, `[{"role":"user","content":"列出登录相关文件"}]`)
	req.Header.Set("X-Claude-Code-Agent-Id", "a6fcd0d2809a015f2")

	res, ok := Recognize(req)
	require.True(t, ok)
	require.Equal(t, KindAuxiliary, res.Kind)
	require.Equal(t, ccSession, res.ThreadID)
	require.Equal(t, ccSession, res.VendorSessionID)
}

func TestClaudeCode_BlankAgentIDIsUser(t *testing.T) {
	req := ccReq(t, 1, `[{"role":"user","content":"改登录页"}]`)
	req.Header.Set("X-Claude-Code-Agent-Id", "  ")

	res, ok := Recognize(req)
	require.True(t, ok)
	require.Equal(t, KindUser, res.Kind)
}
