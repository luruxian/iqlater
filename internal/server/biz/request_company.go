// 职责: 让没有部门的请求日志（project_id = 0）在带当前公司的上下文中仍可见、可更新：路由选定渠道后立即写入 channel_id。
// 关联文件:
//   internal/server/biz/request.go
//   internal/contexts/specified_channel.go
//   internal/ent/schema/schematype/company_scope.go
// 遵循的 Rules:
//   .agents/rules/biz-services.md
//   .agents/rules/logging.md
// 注意事项:
//   project_id = 0 的行按 channel_id 归属公司；channel_id 为空时任何公司都看不到它，
//   所以这次写入必须走 RunAsHost，之后的终态更新才能在当前公司下命中这一行。
//   host 写入绕过了公司钩子，所以写入前必须显式校验渠道属于当前公司，否则拒绝并保持 channel_id 为空，
//   避免把本公司的日志挂到别家公司的渠道上（路由候选不保证已按公司过滤）。

package biz

import (
	"context"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/schema/schematype"
	"github.com/looplj/axonhub/internal/log"
)

// persistProjectlessRequestChannel stores the routed channel on a project-less request
// right away when the context carries a current company.
func (s *RequestService) persistProjectlessRequestChannel(ctx context.Context, req *ent.Request) {
	if req.ID == 0 || req.ProjectID != 0 || req.ChannelID == 0 {
		return
	}

	companyID, ok := contexts.GetCompanyID(ctx)
	if !ok {
		return
	}

	// CreateRequest already stored a pinned channel.
	if pinned, ok := contexts.GetSpecifiedChannelID(ctx); ok && pinned == req.ChannelID {
		return
	}

	client := s.entFromContext(ctx)

	_, err := authz.RunAsHost(ctx, client, "request-projectless-channel", func(hostCtx context.Context) (struct{}, error) {
		owned, err := client.Channel.Query().
			Where(channel.ID(req.ChannelID), channel.CompanyID(companyID)).
			Exist(hostCtx)
		if err != nil {
			return struct{}{}, err
		}

		if !owned {
			return struct{}{}, schematype.ErrCrossCompanyWrite
		}

		return struct{}{}, client.Request.Update().
			Where(request.ID(req.ID), request.ProjectID(0)).
			SetChannelID(req.ChannelID).
			Exec(hostCtx)
	})
	if err != nil {
		log.Warn(ctx, "failed to record channel on project-less request", log.Int("channel_id", req.ChannelID), log.Cause(err))
	}
}
