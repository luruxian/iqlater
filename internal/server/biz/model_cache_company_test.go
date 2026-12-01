// 职责: 验证模型缓存和模型列表按当前公司隔离：两家公司的同名模型互不串读，修改一家不影响另一家，无公司上下文视为未命中。
// 关联文件:
//   internal/server/biz/model_cache.go
//   internal/server/biz/model.go
//   internal/server/biz/channel_company.go

package biz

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
	"github.com/looplj/axonhub/llm"
)

// withTestCompany puts a fresh company into ctx; rows created with it belong to that company.
func withTestCompany(t *testing.T, ctx context.Context, client *ent.Client) context.Context {
	t.Helper()

	company := client.Company.Create().SetName("Test Company").SaveX(ctx)

	return contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: company.ID})
}

func createCompanyModel(t *testing.T, ctx context.Context, client *ent.Client, companyID int, modelID, developer string) *ent.Model {
	t.Helper()

	return client.Model.Create().
		SetCompanyID(companyID).
		SetDeveloper(developer).
		SetModelID(modelID).
		SetName(modelID).
		SetType(model.TypeChat).
		SetGroup("test").
		SetIcon("icon").
		SetModelCard(&objects.ModelCard{}).
		SetSettings(&objects.ModelSettings{Associations: []*objects.ModelAssociation{{
			Type:  "regex",
			Regex: &objects.RegexAssociation{Pattern: ".*"},
		}}}).
		SetStatus(model.StatusEnabled).
		SaveX(ctx)
}

func TestModelCacheIsolatedByCompany(t *testing.T) {
	client := enttest.NewEntClient(t, "sqlite3", "file:model-cache-company?mode=memory&cache=shared&_fk=0")
	defer client.Close()

	seed := authz.WithTestBypass(ent.NewContext(context.Background(), client))
	coA := client.Company.Create().SetName("A").SaveX(seed)
	coB := client.Company.Create().SetName("B").SaveX(seed)
	mA := createCompanyModel(t, seed, client, coA.ID, "gpt-4o", "dev-a")
	createCompanyModel(t, seed, client, coB.ID, "gpt-4o", "dev-b")

	cache := NewModelCacheService(ModelCacheServiceParams{Ent: client})
	defer cache.Stop()

	models := &ModelService{AbstractService: &AbstractService{db: client}, modelCache: cache}
	ctxA := contexts.WithCompany(seed, contexts.CompanyScope{CompanyID: coA.ID})
	ctxB := contexts.WithCompany(seed, contexts.CompanyScope{CompanyID: coB.ID})

	developer := func(ctx context.Context) string {
		item, err := models.GetModelByModelID(ctx, "gpt-4o", model.StatusEnabled)
		require.NoError(t, err)

		return item.Developer
	}

	require.Equal(t, "dev-a", developer(ctxA))
	require.Equal(t, "dev-b", developer(ctxB))

	_, err := models.GetModelByModelID(seed, "gpt-4o", model.StatusEnabled)
	require.True(t, ent.IsNotFound(err), "no company in context must miss, not pick any company")

	client.Model.UpdateOneID(mA.ID).SetDeveloper("dev-a2").SaveX(ctxA)

	require.Equal(t, "dev-a2", developer(ctxA))
	require.Equal(t, "dev-b", developer(ctxB))

	// The library price fallback must also resolve within the current company.
	client.Model.UpdateOneID(mA.ID).SetModelCard(&objects.ModelCard{Cost: objects.ModelCardCost{Input: 7}}).SaveX(ctxA)
	channels := &ChannelService{AbstractService: &AbstractService{db: client}, modelCache: cache}
	_, found := channels.resolveModelLibraryPrice(ctxA, "gpt-4o")
	require.True(t, found)
	_, found = channels.resolveModelLibraryPrice(ctxB, "gpt-4o")
	require.False(t, found, "B's gpt-4o has no price; A's price must not leak")
}

func TestListModelsScopedToCompany(t *testing.T) {
	ctx, client, modelSvc, channelSvc, systemSvc := setupListEnabledModelsTestWithoutCompany(t)

	coA := client.Company.Create().SetName("A").SaveX(ctx)
	coB := client.Company.Create().SetName("B").SaveX(ctx)
	ctxA := contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: coA.ID})

	newChannel := func(name string, companyID int, models []string) {
		client.Channel.Create().SetName(name).SetType(channel.TypeOpenai).
			SetBaseURL("https://api.openai.com/v1").SetCredentials(objects.ChannelCredentials{APIKey: "k"}).
			SetSupportedModels(models).SetDefaultTestModel(models[0]).SetStatus(channel.StatusEnabled).
			SetCompanyID(companyID).SaveX(ctx)
	}
	newChannel("a", coA.ID, []string{"shared-model", "a-only"})
	newChannel("b", coB.ID, []string{"shared-model", "b-only", "b-channel-only"})
	reloadEnabledChannels(t, ctx, client, channelSvc)

	createCompanyModel(t, ctx, client, coA.ID, "shared-model", "openai")
	createCompanyModel(t, ctx, client, coA.ID, "a-only", "openai")
	createCompanyModel(t, ctx, client, coB.ID, "shared-model", "openai")
	createCompanyModel(t, ctx, client, coB.ID, "b-only", "openai")

	t.Run("ListModels", func(t *testing.T) {
		got, err := modelSvc.ListModels(ctxA, nil)
		require.NoError(t, err)

		ids := lo.Map(got, func(m *ModelIdentityWithStatus, _ int) string { return m.ID })
		require.ElementsMatch(t, []string{"shared-model", "a-only"}, ids)
	})

	t.Run("ListEnabledModels configured", func(t *testing.T) {
		ids := listedModelIDs(t, ctxA, modelSvc)
		require.True(t, ids["shared-model"])
		require.True(t, ids["a-only"])
		require.False(t, ids["b-only"])
		require.False(t, ids["b-channel-only"])
	})

	t.Run("ListEnabledModels with all channel models", func(t *testing.T) {
		require.NoError(t, systemSvc.SetModelSettings(ctx, SystemModelSettings{QueryAllChannelModels: true}))

		ids := listedModelIDs(t, ctxA, modelSvc)
		require.True(t, ids["a-only"])
		require.False(t, ids["b-only"])
		require.False(t, ids["b-channel-only"], "channel models of another company must not be listed")
	})

	t.Run("ListEnabledModels without company lists nothing", func(t *testing.T) {
		got, err := modelSvc.ListEnabledModels(ctx)
		require.NoError(t, err)
		require.Empty(t, got)
	})
}

// The routed channel decides whose model library prices a usage: a context that
// lost its company must not leave the cost empty.
func TestUsageCostLibraryFallbackUsesChannelCompany(t *testing.T) {
	client := enttest.NewEntClient(t, "sqlite3", "file:usage-cost-channel-company?mode=memory&_fk=0")
	defer client.Close()

	seed := authz.WithTestBypass(ent.NewContext(context.Background(), client))
	coA := client.Company.Create().SetName("A").SaveX(seed)
	coB := client.Company.Create().SetName("B").SaveX(seed)
	ctxA := contexts.WithCompany(seed, contexts.CompanyScope{CompanyID: coA.ID})
	createModelLibraryPriceEntry(t, ctxA, client, "m-company", model.StatusEnabled, objects.ModelCardCost{Input: 1, Output: 2})

	newChannel := func(name string, companyID *int) *Channel {
		create := client.Channel.Create().SetType(channel.TypeOpenaiFake).SetName(name).
			SetSupportedModels([]string{"m-company"}).SetDefaultTestModel("m-company").
			SetStatus(channel.StatusEnabled).SetCredentials(objects.ChannelCredentials{})
		if companyID != nil {
			create.SetCompanyID(*companyID)
		}
		return &Channel{Channel: create.SaveX(seed)}
	}
	chA := newChannel("a", &coA.ID)
	chB := newChannel("b", &coB.ID)
	chNone := newChannel("none", nil)

	channelService := NewChannelServiceForTest(client)
	channelService.SetEnabledChannelsForTest([]*Channel{chA, chB, chNone})
	usageLogService := NewUsageLogService(client, NewSystemService(SystemServiceParams{Ent: client}), channelService)
	usage := &llm.Usage{PromptTokens: 100, CompletionTokens: 200, TotalTokens: 300}

	// seed carries no company.
	_, total, ref := usageLogService.computeUsageCost(WithModelLibraryPriceMemo(seed), chA.ID, "m-company", usage)
	require.NotNil(t, total)
	require.InDelta(t, 0.0005, *total, 1e-12)
	require.Equal(t, modelLibraryPriceReferenceID("m-company"), ref)

	// Another company's channel must not bill with A's library, even under A's context.
	_, total, _ = usageLogService.computeUsageCost(WithModelLibraryPriceMemo(ctxA), chB.ID, "m-company", usage)
	require.Nil(t, total)

	_, total, _ = usageLogService.computeUsageCost(WithModelLibraryPriceMemo(ctxA), chNone.ID, "m-company", usage)
	require.Nil(t, total, "a channel without a company has no model library")
}
