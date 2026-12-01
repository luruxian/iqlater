// 职责: 在上下文中携带调用方事先指定的渠道（渠道测试、指定渠道的 Playground），供请求日志在创建时记录 channel_id。
// 关联文件:
//   internal/server/orchestrator/orchestrator.go
//   internal/server/biz/request.go
// 注意事项:
//   没有部门（project_id = 0）的请求日志靠 channel_id 归属公司；创建时不写 channel_id，带当前公司的后续更新会找不到这一行。

package contexts

import "context"

type specifiedChannelIDKey struct{}

// WithSpecifiedChannelID records the channel the caller pinned this request to.
func WithSpecifiedChannelID(ctx context.Context, channelID int) context.Context {
	return context.WithValue(ctx, specifiedChannelIDKey{}, channelID)
}

// GetSpecifiedChannelID returns the pinned channel, if any.
func GetSpecifiedChannelID(ctx context.Context) (int, bool) {
	id, ok := ctx.Value(specifiedChannelIDKey{}).(int)
	return id, ok && id != 0
}
