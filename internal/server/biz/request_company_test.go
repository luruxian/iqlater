// 职责: 验证没有部门的请求（渠道测试、未选部门的 Playground）在带当前公司的上下文中能创建、更新，并只归属渠道所在公司。
// 关联文件:
//   internal/server/biz/request.go
//   internal/contexts/specified_channel.go
//   internal/ent/schema/schematype/company_scope.go

package biz

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/xcache"
	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
)

func TestProjectlessRequestUnderCompanyContext(t *testing.T) {
	client := enttest.NewEntClient(t, "sqlite3", "file:projectless_request_company?mode=memory&_fk=0")
	t.Cleanup(func() { client.Close() })

	seed := authz.WithTestBypass(ent.NewContext(context.Background(), client))
	systemService := NewSystemService(SystemServiceParams{Ent: client})
	channelService := NewChannelServiceForTest(client)
	usageLogService := NewUsageLogService(client, systemService, channelService)
	dataStorageService := NewDataStorageService(DataStorageServiceParams{
		SystemService: systemService,
		CacheConfig:   xcache.Config{Mode: xcache.ModeMemory},
		Client:        client,
	})
	requestService := NewRequestService(client, systemService.CacheConfig, systemService, usageLogService, dataStorageService, NewLiveStreamRegistry())

	coA := client.Company.Create().SetName("A").SaveX(seed)
	coB := client.Company.Create().SetName("B").SaveX(seed)
	newChannel := func(name string, companyID int) *ent.Channel {
		return client.Channel.Create().SetName(name).SetType(channel.TypeOpenai).
			SetBaseURL("https://api.openai.com/v1").SetCredentials(objects.ChannelCredentials{APIKey: "k"}).
			SetSupportedModels([]string{"gpt-4"}).SetDefaultTestModel("gpt-4").SetCompanyID(companyID).SaveX(seed)
	}
	chA := newChannel("a", coA.ID)
	chB := newChannel("b", coB.ID)

	ctxA := contexts.WithCompany(seed, contexts.CompanyScope{CompanyID: coA.ID})
	ctxB := contexts.WithCompany(seed, contexts.CompanyScope{CompanyID: coB.ID})

	create := func(ctx context.Context) *ent.Request {
		req, err := requestService.CreateRequest(ctx,
			&llm.Request{Model: "gpt-4"},
			&httpclient.Request{JSONBody: []byte(`{"model":"gpt-4"}`)},
			llm.APIFormatOpenAIChatCompletion,
		)
		require.NoError(t, err)
		require.Zero(t, req.ProjectID)

		return req
	}

	visible := func(ctx context.Context, id int) bool {
		return client.Request.Query().Where(request.ID(id)).ExistX(ctx)
	}

	t.Run("channel test knows its channel at create", func(t *testing.T) {
		req := create(contexts.WithSpecifiedChannelID(ctxA, chA.ID))
		require.Equal(t, chA.ID, req.ChannelID)

		require.NoError(t, requestService.UpdateRequestStatus(ctxA, req.ID, request.StatusCompleted))

		require.True(t, visible(ctxA, req.ID))
		require.False(t, visible(ctxB, req.ID))
		require.Equal(t, request.StatusCompleted, client.Request.GetX(seed, req.ID).Status)
	})

	t.Run("channel picked by routing is persisted on assignment", func(t *testing.T) {
		req := create(ctxA)

		requestService.AssignRequestChannel(ctxA, req, chA.ID)
		require.NoError(t, requestService.MarkRequestFailed(ctxA, req.ID))

		require.True(t, visible(ctxA, req.ID))
		require.False(t, visible(ctxB, req.ID))
		got := client.Request.GetX(seed, req.ID)
		require.Equal(t, chA.ID, got.ChannelID)
		require.Equal(t, request.StatusFailed, got.Status)
	})

	t.Run("routed channel of another company is not recorded", func(t *testing.T) {
		req := create(ctxA)

		requestService.AssignRequestChannel(ctxA, req, chB.ID)

		require.Zero(t, client.Request.GetX(seed, req.ID).ChannelID)
		require.False(t, visible(ctxB, req.ID))
	})
}
