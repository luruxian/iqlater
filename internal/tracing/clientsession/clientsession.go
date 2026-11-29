// 职责: 从客户端请求中识别外部会话(thread)与轮次(turn)，纯函数、不依赖数据库或 gin。
// 关联文件:
//   internal/tracing/clientsession/codex.go
//   internal/tracing/clientsession/claudecode.go
//   internal/tracing/clientsession/opencode.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
package clientsession

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"

	"github.com/tidwall/gjson"
)

type Kind string

const (
	KindUser      Kind = "user"
	KindAuxiliary Kind = "auxiliary"
)

type Request struct {
	Method    string
	Path      string
	Header    http.Header
	Body      []byte
	ProjectID int
}

type Result struct {
	Client          string // "codex" | "claude_code" | "opencode"
	ThreadID        string // 外部会话编号，必有
	TraceID         string // 外部轮次编号，可为空（Codex 无法得到轮次时）
	Kind            Kind
	VendorSessionID string // 传给厂商的会话编号，必有
}

// Recognize 依次尝试各客户端，返回第一个命中的结果。
// 方法不是 POST、请求体为空或不是 JSON 时返回 false。
func Recognize(req Request) (Result, bool) {
	if req.Method != http.MethodPost || len(req.Body) == 0 || !gjson.ValidBytes(req.Body) {
		return Result{}, false
	}

	for _, recognize := range []func(Request) (Result, bool){recognizeCodex, recognizeClaudeCode, recognizeOpenCode} {
		if res, ok := recognize(req); ok {
			return res, true
		}
	}

	return Result{}, false
}

// deriveTurnID 返回 prefix + hex(sha256(projectID|threadID|ordinal|hex(sha256(text))))[:32]。
func deriveTurnID(prefix string, projectID int, threadID string, ordinal int, text string) string {
	textHash := sha256.Sum256([]byte(text))
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%d|%s", projectID, threadID, ordinal, hex.EncodeToString(textHash[:]))))

	return prefix + hex.EncodeToString(sum[:])[:32]
}
