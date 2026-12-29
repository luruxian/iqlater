// 职责: 列出公司可用于 Token 诊断的渠道和模型，并检查已选的渠道是否仍然可用。
// 关联文件:
//   internal/server/biz/ri_ai_settings.go
//   internal/server/biz/channel_llm.go
//   internal/server/biz/channel_price.go
//   internal/server/orchestrator/candidates.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md
// 注意事项:
//   直接读数据库，不用启用渠道的缓存，停用渠道后立即生效。
//   模型查找必须与 SpecifiedChannelSelector 一致，否则保存时通过、调用时却找不到模型。
//   以 host 身份读取，由上下文里的公司限定范围；调用方必须已确认公司。

package biz

import (
	"context"
	"fmt"
	"slices"

	"github.com/samber/lo"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/channelmodelprice"
	"github.com/looplj/axonhub/internal/objects"
)

// aiAdvisorChannels abstracts the channel tables so most advisor tests need no database.
type aiAdvisorChannels interface {
	AdvisorChannelOptions(ctx context.Context, companyID int) ([]AIAdvisorChannelOption, error)
	// AdvisorChannelProblem returns "" or one of the AIAdvisorProblem codes. An empty model checks only the channel.
	AdvisorChannelProblem(ctx context.Context, companyID, channelID int, model string) (string, error)
}

type advisorChannelStore struct{ channels *ChannelService }

// runInCompany runs a fixed host read limited to one company.
func runInCompany[T any](ctx context.Context, client *ent.Client, companyID int, reason string, fn func(context.Context) (T, error)) (T, error) {
	return authz.RunAsHost(ctx, client, reason, func(hostCtx context.Context) (T, error) {
		return fn(contexts.WithCompany(hostCtx, contexts.CompanyScope{CompanyID: companyID}))
	})
}

func (a advisorChannelStore) AdvisorChannelProblem(ctx context.Context, companyID, channelID int, model string) (string, error) {
	db := a.channels.entFromContext(ctx)

	return runInCompany(ctx, db, companyID, "ai-advisor-channel-check", func(ctx context.Context) (string, error) {
		row, err := db.Channel.Get(ctx, channelID)
		if ent.IsNotFound(err) {
			return AIAdvisorProblemChannelMissing, nil
		}

		if err != nil {
			return "", fmt.Errorf("failed to load the advisor channel: %w", err)
		}

		if row.Status != channel.StatusEnabled {
			return AIAdvisorProblemChannelDisabled, nil
		}

		if model == "" {
			return "", nil
		}

		ch := &Channel{Channel: row}
		if _, ok := ch.GetModelEntries()[model]; ok {
			return "", nil
		}

		if _, ok := ch.GetDirectModelEntries()[model]; ok {
			return "", nil
		}

		return AIAdvisorProblemModelMissing, nil
	})
}

func (a advisorChannelStore) AdvisorChannelOptions(ctx context.Context, companyID int) ([]AIAdvisorChannelOption, error) {
	db := a.channels.entFromContext(ctx)

	return runInCompany(ctx, db, companyID, "ai-advisor-channel-options", func(ctx context.Context) ([]AIAdvisorChannelOption, error) {
		rows, err := db.Channel.Query().Where(channel.StatusEQ(channel.StatusEnabled)).
			Order(ent.Asc(channel.FieldName), ent.Asc(channel.FieldID)).All(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to list channels: %w", err)
		}

		ids := lo.Map(rows, func(c *ent.Channel, _ int) int { return c.ID })

		prices, err := db.ChannelModelPrice.Query().
			Where(channelmodelprice.ChannelIDIn(ids...), channelmodelprice.DeletedAtEQ(0)).
			Select(channelmodelprice.FieldChannelID, channelmodelprice.FieldModelID).All(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to list channel prices: %w", err)
		}

		type key struct {
			channel int
			model   string
		}

		priced := make(map[key]bool, len(prices))
		for _, p := range prices {
			priced[key{p.ChannelID, p.ModelID}] = true
		}

		ctx = WithModelLibraryPriceMemo(ctx)
		lengths := map[string]int{}
		options := make([]AIAdvisorChannelOption, 0, len(rows))

		for _, row := range rows {
			entries := (&Channel{Channel: row}).GetModelEntries()
			names := lo.Keys(entries)
			slices.Sort(names)

			option := AIAdvisorChannelOption{ID: objects.GUID{Type: ent.TypeChannel, ID: row.ID}, Name: row.Name, Models: make([]AIAdvisorModelOption, 0, len(names))}

			for _, name := range names {
				actual := entries[name].ActualModel

				// Billing looks the upstream model up in the channel first, then in the model library.
				hasPrice := priced[key{row.ID, actual}]
				if !hasPrice {
					_, hasPrice = a.channels.resolveModelLibraryPriceForCompany(ctx, companyID, actual)
				}

				length, seen := lengths[actual]
				if !seen {
					length = a.contextLength(ctx, db, companyID, actual)
					lengths[actual] = length
				}

				option.Models = append(option.Models, AIAdvisorModelOption{Model: name, Priced: hasPrice, ContextLength: length})
			}

			options = append(options, option)
		}

		return options, nil
	})
}

// contextLength is the context window recorded in the company's model library, or 0 when unknown.
func (a advisorChannelStore) contextLength(ctx context.Context, db *ent.Client, companyID int, modelID string) int {
	for _, candidate := range modelLibraryPriceModelIDCandidates(modelID) {
		m, err := a.channels.modelCache.getForCompany(ctx, db, companyID, candidate)
		if err == nil && m.ModelCard != nil && m.ModelCard.Limit.Context > 0 {
			return m.ModelCard.Limit.Context
		}
	}

	return 0
}
