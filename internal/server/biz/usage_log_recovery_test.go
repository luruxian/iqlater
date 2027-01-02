// 职责: 验证用量写入遇到瞬时失败时会重试且不重复计数，渠道中途停用后仍按原价格计费。
// 关联文件:
//   internal/server/biz/usage_log.go
//   internal/server/biz/channel_price.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md

package biz

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/pgtest"
	"github.com/looplj/axonhub/internal/pkg/xcache"
	"github.com/looplj/axonhub/llm"
)

func setupUsageRecovery(t *testing.T) (*UsageLogService, context.Context, *ent.Client, *ent.Request) {
	t.Helper()
	client := pgtest.NewClient(t)
	t.Cleanup(func() { client.Close() })
	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), client))
	p := client.Project.Create().SetName("p").SetStatus(project.StatusActive).SaveX(ctx)
	req := client.Request.Create().SetProjectID(p.ID).SetModelID("gpt-4").SetStatus(request.StatusCompleted).
		SetRequestBody(objects.JSONRawMessage(`{}`)).SaveX(ctx)
	system := NewSystemService(SystemServiceParams{CacheConfig: xcache.Config{}, Ent: client})

	return NewUsageLogService(client, system, NewChannelServiceForTest(client)), ctx, client, req
}

// failUsageWrites fails the first n usage log writes; with afterCommit the row is stored before the error is reported.
func failUsageWrites(n int, afterCommit bool, calls *int) ent.Hook {
	return func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			*calls++
			if *calls > n {
				return next.Mutate(ctx, m)
			}
			if afterCommit {
				if _, err := next.Mutate(ctx, m); err != nil {
					return nil, err
				}
			}

			return nil, errors.New("connection reset")
		})
	}
}

var recoveryUsage = &llm.Usage{PromptTokens: 1000, CompletionTokens: 500, TotalTokens: 1500}

func TestCreateUsageLogFromRequest_RetriesTransientFailure(t *testing.T) {
	svc, ctx, client, req := setupUsageRecovery(t)
	calls := 0
	client.UsageLog.Use(failUsageWrites(2, false, &calls))

	created, err := svc.CreateUsageLogFromRequest(ctx, req, &ent.RequestExecution{ModelID: "gpt-4"}, recoveryUsage)
	require.NoError(t, err)
	require.EqualValues(t, 1500, created.TotalTokens)
	require.Equal(t, 1, client.UsageLog.Query().CountX(ctx))
}

func TestCreateUsageLogFromRequest_DoesNotDuplicateStoredRow(t *testing.T) {
	svc, ctx, client, req := setupUsageRecovery(t)
	calls := 0
	client.UsageLog.Use(failUsageWrites(1, true, &calls))

	created, err := svc.CreateUsageLogFromRequest(ctx, req, &ent.RequestExecution{ModelID: "gpt-4"}, recoveryUsage)
	require.NoError(t, err)
	require.NotNil(t, created)
	require.Equal(t, 1, client.UsageLog.Query().CountX(ctx))
}

func TestCreateUsageLogFromRequest_GivesUpAfterThreeAttempts(t *testing.T) {
	svc, ctx, client, req := setupUsageRecovery(t)
	calls := 0
	client.UsageLog.Use(failUsageWrites(100, false, &calls))

	_, err := svc.CreateUsageLogFromRequest(ctx, req, &ent.RequestExecution{ModelID: "gpt-4"}, recoveryUsage)
	require.ErrorContains(t, err, "connection reset")
	require.Equal(t, 3, calls)
}

func TestCreateUsageLogFromRequest_PricesChannelDisabledMidRequest(t *testing.T) {
	svc, ctx, client, req := setupUsageRecovery(t)
	ch := client.Channel.Create().SetName("c").SetType("openai").SetBaseURL("https://api.openai.com/v1").
		SetSupportedModels([]string{"gpt-4"}).SetDefaultTestModel("gpt-4").SetStatus(channel.StatusDisabled).
		SetCredentials(objects.ChannelCredentials{APIKey: "k"}).SaveX(ctx)
	client.ChannelModelPrice.Create().SetChannelID(ch.ID).SetModelID("gpt-4").SetReferenceID("ref-1").
		SetPrice(objects.ModelPrice{Items: []objects.ModelPriceItem{{
			ItemCode: objects.PriceItemCodeUsage,
			Pricing:  objects.Pricing{Mode: objects.PricingModeUsagePerUnit, UsagePerUnit: toDecimalPtr("3")},
		}}}).SaveX(ctx)

	// The enabled-channel cache is empty, as it is once the channel was disabled.
	created, err := svc.CreateUsageLogFromRequest(ctx, req, &ent.RequestExecution{ModelID: "gpt-4", ChannelID: ch.ID}, recoveryUsage)
	require.NoError(t, err)
	require.NotNil(t, created.TotalCost)
	require.InDelta(t, 0.003, *created.TotalCost, 1e-9)
	require.Equal(t, "ref-1", created.CostPriceReferenceID)
}

// Streams compute the cost for every chunk that carries usage, so a disabled channel must be read only once.
func TestInjectUsageCost_ReadsDisabledChannelOncePerRequest(t *testing.T) {
	svc, ctx, client, _ := setupUsageRecovery(t)
	ch := client.Channel.Create().SetName("c").SetType("openai").SetBaseURL("https://api.openai.com/v1").
		SetSupportedModels([]string{"gpt-4"}).SetDefaultTestModel("gpt-4").SetStatus(channel.StatusDisabled).
		SetCredentials(objects.ChannelCredentials{APIKey: "k"}).SaveX(ctx)
	reads := 0
	client.Channel.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, q ent.Query) (ent.Value, error) {
			reads++
			return next.Query(ctx, q)
		})
	}))

	ctx = WithModelLibraryPriceMemo(ctx)
	for range 3 {
		usage := *recoveryUsage
		svc.InjectUsageCost(ctx, ch.ID, "gpt-4", &usage)
	}
	require.Equal(t, 1, reads)
}
