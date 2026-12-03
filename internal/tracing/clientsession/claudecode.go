// 职责: 识别 Claude Code 请求，会话取自 metadata.user_id，轮次由最后一条员工发言派生。
// 关联文件:
//   internal/tracing/clientsession/humanturn.go
//   internal/tracing/clientsession/clientsession.go
//   llm/transformer/anthropic/claudecode/userid.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   子代理请求和主会话共用 session_id，只靠 X-Claude-Code-Agent-Id 区分；标成辅助调用，不进聊天履历。
//   否则履历会把子代理调用并进主会话，逐条锚定会丢掉子代理的输入。

package clientsession

import (
	"strings"

	"github.com/tidwall/gjson"

	"github.com/looplj/axonhub/llm/transformer/anthropic/claudecode"
)

const (
	claudeCodeClient        = "claude_code"
	claudeCodeAgentIDHeader = "X-Claude-Code-Agent-Id"
)

func recognizeClaudeCode(req Request) (Result, bool) {
	if req.Path != "/anthropic/v1/messages" && req.Path != "/v1/messages" {
		return Result{}, false
	}

	uid := claudecode.ParseUserID(gjson.GetBytes(req.Body, "metadata.user_id").String())
	if uid == nil || uid.SessionID == "" {
		return Result{}, false
	}

	traceID := ""
	if ordinal, text, ok := lastHumanTurn(req.Body); ok {
		traceID = deriveTurnID("cc-", req.ProjectID, uid.SessionID, ordinal, text)
	}

	kind := KindUser
	if strings.TrimSpace(req.Header.Get(claudeCodeAgentIDHeader)) != "" {
		kind = KindAuxiliary
	}

	return Result{
		Client:          claudeCodeClient,
		ThreadID:        uid.SessionID,
		TraceID:         traceID,
		Kind:            kind,
		VendorSessionID: uid.SessionID,
	}, true
}
