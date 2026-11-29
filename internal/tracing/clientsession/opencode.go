// 职责: 识别 OpenCode 请求，会话取自请求头，轮次由最后一条员工发言派生。
// 关联文件:
//   internal/tracing/clientsession/humanturn.go
//   internal/tracing/clientsession/clientsession.go
//   llm/transformer/opencode/headers.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package clientsession

import "github.com/looplj/axonhub/llm/transformer/opencode"

const openCodeClient = "opencode"

func recognizeOpenCode(req Request) (Result, bool) {
	sessionID := opencode.GetSessionIDFromHeaders(req.Header)
	if sessionID == "" {
		return Result{}, false
	}

	traceID := ""
	if ordinal, text, ok := lastHumanTurn(req.Body); ok {
		traceID = deriveTurnID("oc-", req.ProjectID, sessionID, ordinal, text)
	}

	return Result{
		Client:          openCodeClient,
		ThreadID:        sessionID,
		TraceID:         traceID,
		Kind:            KindUser,
		VendorSessionID: sessionID,
	}, true
}
