// 职责: 按请求的当前公司筛选启用渠道缓存，并校验 profile 中引用的渠道属于当前公司。
// 关联文件:
//   internal/server/biz/channel.go
//   internal/server/biz/api_key.go
//   internal/server/biz/api_key_profile_template.go
//   internal/server/biz/project.go
//   internal/contexts/company.go
// 注意事项:
//   启用渠道缓存在后台上下文加载，包含所有公司的渠道，必须在读取时按公司过滤。
//   上下文没有公司时一律返回空、校验失败（fail closed），不能退化成"所有公司"。
//   company_id 为空的渠道预留给平台级渠道，本期不参与任何公司的路由和引用。

package biz

import (
	"context"

	"github.com/samber/lo"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/schema/schematype"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
)

// GetEnabledChannelsForContext returns the enabled channels of the context's
// current company, or none when the context carries no company.
//
// The returned channels are shared cached state and must not be modified.
func (svc *ChannelService) GetEnabledChannelsForContext(ctx context.Context) []*Channel {
	companyID, ok := contexts.GetCompanyID(ctx)
	if !ok {
		return []*Channel{}
	}

	return lo.Filter(svc.GetEnabledChannels(), func(ch *Channel, _ int) bool {
		return ch.CompanyID != nil && *ch.CompanyID == companyID
	})
}

// validateProfileReferences rejects API key profiles that reference channels
// outside the current company.
func validateProfileReferences(ctx context.Context, client *ent.Client, profiles *objects.APIKeyProfiles) error {
	if profiles == nil {
		return nil
	}

	var ids []int
	for _, profile := range profiles.Profiles {
		ids = append(ids, profile.ChannelIDs...)
	}

	return validateChannelIDsInCompany(ctx, client, ids)
}

func validateProjectProfileReferences(ctx context.Context, client *ent.Client, profiles objects.ProjectProfiles) error {
	var ids []int
	for _, profile := range profiles.Profiles {
		ids = append(ids, profile.ChannelIDs...)
	}

	return validateChannelIDsInCompany(ctx, client, ids)
}

func validateChannelIDsInCompany(ctx context.Context, client *ent.Client, ids []int) error {
	ids = lo.Uniq(ids)
	if len(ids) == 0 {
		return nil
	}

	companyID, ok := contexts.GetCompanyID(ctx)
	if !ok {
		return xerrors.ForbiddenError("permission denied")
	}

	// Callers may lack read_channels, so count ownership as a host read. Soft-deleted
	// channels still belong to the company and existing profiles may keep their IDs.
	count, err := authz.RunAsHost(ctx, client, "validate-profile-channel-company", func(hostCtx context.Context) (int, error) {
		return client.Channel.Query().
			Where(channel.IDIn(ids...), channel.CompanyID(companyID)).
			Count(schematype.SkipSoftDelete(hostCtx))
	})
	if err != nil {
		return err
	}

	if count != len(ids) {
		return xerrors.ForbiddenError("permission denied")
	}

	return nil
}

func validateTemplateProfileReferences(ctx context.Context, client *ent.Client, profile *objects.APIKeyProfile) error {
	return validateChannelIDsInCompany(ctx, client, profile.ChannelIDs)
}
