// 职责: 对标记为不保存正文的请求，把日志里的上游错误原文替换成状态码。
// 关联文件:
//   internal/contexts/body_storage.go
//   internal/server/orchestrator/request_execution.go
//   internal/server/server.go
// 遵循的 Rules:
//   .agents/rules/logging.md
// 注意事项:
//   上游可能在错误里回显提示词。错误对象本身不能改写，渠道的重试和自动停用规则要按原文匹配。
//   llm 模块经 slog 写入同一个全局日志，所以在日志钩子处理才能覆盖它的重试日志。

package orchestrator

import (
	"context"
	"fmt"

	"go.uber.org/zap/zapcore"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/log"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/pipeline"
)

// SetupLogger keeps upstream error text of requests without body storage out of the logs.
func SetupLogger(logger *log.Logger) {
	logger.AddHook(log.HookFunc(redactUpstreamErrors))
}

func redactUpstreamErrors(ctx context.Context, _ string, fields ...log.Field) []log.Field {
	if ctx == nil || !contexts.BodyStorageDisabled(ctx) {
		return fields
	}

	out := make([]log.Field, len(fields))
	copy(out, fields)

	for i, field := range out {
		if field.Type != zapcore.ErrorType {
			continue
		}

		err, ok := field.Interface.(error)
		if !ok {
			continue
		}

		if _, structured := xerrors.As[*llm.ResponseError](err); structured || pipeline.IsUpstreamError(err) {
			out[i] = log.String(field.Key, fmt.Sprintf("upstream error (http %d)", ExtractStatusCodeFromError(err)))
		}
	}

	return out
}
