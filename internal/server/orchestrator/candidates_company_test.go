// 职责: 验证候选渠道只来自请求的当前公司，关联缓存不会跨公司复用，无公司上下文时没有候选。
// 关联文件:
//   internal/server/orchestrator/candidates.go
//   internal/server/biz/channel_company.go
//   internal/contexts/company.go

package orchestrator

import (
	"context"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/model"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/llm"
)

func TestCandidatesOnlyFromRequestCompany(t *testing.T) {
	// No company in the seed context: setupTest's company would claim every row.
	client := enttest.NewEntClient(t, "sqlite3", "file:candidates-company?mode=memory&_fk=0")
	t.Cleanup(func() { client.Close() })
	seed := authz.WithTestBypass(ent.NewContext(context.Background(), client))

	coA := client.Company.Create().SetName("A").SaveX(seed)
	coB := client.Company.Create().SetName("B").SaveX(seed)

	newChannel := func(name string, companyID *int) *ent.Channel {
		create := client.Channel.Create().
			SetType(channel.TypeOpenai).
			SetName(name).
			SetBaseURL("https://api.openai.com/v1").
			SetCredentials(objects.ChannelCredentials{APIKey: "k-" + name}).
			SetSupportedModels([]string{"gpt-4o", "legacy-only"}).
			SetDefaultTestModel("gpt-4o").
			SetStatus(channel.StatusEnabled)
		if companyID != nil {
			create.SetCompanyID(*companyID)
		}

		return create.SaveX(seed)
	}
	chA := newChannel("a", &coA.ID)
	chB := newChannel("b", &coB.ID)
	newChannel("platform-reserved", nil)

	for _, co := range []*ent.Company{coA, coB} {
		client.Model.Create().
			SetCompanyID(co.ID).
			SetDeveloper("openai").
			SetModelID("gpt-4o").
			SetType(model.TypeChat).
			SetName("GPT-4o").
			SetIcon("openai").
			SetGroup("gpt").
			SetModelCard(&objects.ModelCard{}).
			SetStatus(model.StatusEnabled).
			SetSettings(&objects.ModelSettings{Associations: []*objects.ModelAssociation{{
				Type:  "regex",
				Regex: &objects.RegexAssociation{Pattern: "gpt-4o"},
			}}}).
			SaveX(seed)
	}

	channelService := newTestChannelServiceForChannels(client)
	selector := NewDefaultSelector(channelService, newTestModelService(client), newTestSystemService(client))

	ctxA := contexts.WithCompany(seed, contexts.CompanyScope{CompanyID: coA.ID})
	ctxB := contexts.WithCompany(seed, contexts.CompanyScope{CompanyID: coB.ID})

	channelIDs := func(ctx context.Context, modelID string) []int {
		candidates, err := selector.Select(ctx, &llm.Request{Model: modelID})
		if err != nil {
			return nil
		}

		return lo.Map(candidates, func(c *ChannelModelsCandidate, _ int) int { return c.Channel.ID })
	}

	t.Run("configured model routes only to own company", func(t *testing.T) {
		// A first so a company-blind association cache would serve A's candidates to B.
		require.Equal(t, []int{chA.ID}, channelIDs(ctxA, "gpt-4o"))
		require.Equal(t, []int{chB.ID}, channelIDs(ctxB, "gpt-4o"))
		require.Equal(t, []int{chA.ID}, channelIDs(ctxA, "gpt-4o"))
	})

	t.Run("legacy channel fallback routes only to own company", func(t *testing.T) {
		require.Equal(t, []int{chA.ID}, channelIDs(ctxA, "legacy-only"))
		require.Equal(t, []int{chB.ID}, channelIDs(ctxB, "legacy-only"))
	})

	t.Run("no company yields no candidates", func(t *testing.T) {
		require.Empty(t, channelIDs(seed, "gpt-4o"))
		require.Empty(t, channelIDs(seed, "legacy-only"))
		require.Empty(t, channelService.GetEnabledChannelsForContext(seed))
	})

	t.Run("enabled channels for context exclude other and null companies", func(t *testing.T) {
		got := lo.Map(channelService.GetEnabledChannelsForContext(ctxA), func(ch *biz.Channel, _ int) int { return ch.ID })
		require.Equal(t, []int{chA.ID}, got)
	})
}
