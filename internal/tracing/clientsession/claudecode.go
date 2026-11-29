// 职责: 识别 Claude Code 请求，会话取自 metadata.user_id，轮次由最后一条员工发言派生。
// 关联文件:
//   internal/tracing/clientsession/humanturn.go
//   internal/tracing/clientsession/clientsession.go
//   llm/transformer/anthropic/claudecode/userid.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package clientsession

import (
	"github.com/tidwall/gjson"

	"github.com/looplj/axonhub/llm/transformer/anthropic/claudecode"
)

const claudeCodeClient = "claude_code"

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

	return Result{
		Client:          claudeCodeClient,
		ThreadID:        uid.SessionID,
		TraceID:         traceID,
		Kind:            KindUser,
		VendorSessionID: uid.SessionID,
	}, true
}
