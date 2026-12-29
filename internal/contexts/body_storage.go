// 职责: 在上下文中标记"本次请求不保存正文"，供系统内部调用（Token 诊断）覆盖全局存储策略。
// 关联文件:
//   internal/server/biz/request.go
//   internal/server/orchestrator/ai_advisor.go
// 注意事项:
//   标记只能关闭存储，不能打开；authz.RunAsHost 会丢掉上下文的值，必须在它的回调里再设置。

package contexts

import "context"

type bodyStorageDisabledKey struct{}

// WithoutBodyStorage marks the request so that no body, header, chunk or upstream error text is stored.
func WithoutBodyStorage(ctx context.Context) context.Context {
	return context.WithValue(ctx, bodyStorageDisabledKey{}, true)
}

// BodyStorageDisabled reports whether WithoutBodyStorage was applied.
func BodyStorageDisabled(ctx context.Context) bool {
	off, _ := ctx.Value(bodyStorageDisabledKey{}).(bool)
	return off
}
