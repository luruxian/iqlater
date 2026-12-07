// 职责: 验证个人预算拦截按谁计（个人 Key 与项目级 Key 按创建者，服务账号与 noauth Key 不拦，在线调试按登录用户与当前部门），
//   以及超预算的调用在到达上游之前返回 403、调高预算后立即恢复。
// 关联文件:
//   internal/server/orchestrator/member_budget.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package orchestrator

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
	"github.com/looplj/axonhub/llm/pipeline"
	"github.com/looplj/axonhub/llm/pipeline/stream"
	"github.com/looplj/axonhub/llm/transformer/openai"
)

func TestMemberBudgetSubject(t *testing.T) {
	playgroundCtx := contexts.WithProjectID(contexts.WithUser(context.Background(), &ent.User{ID: 9}), 3)

	cases := []struct {
		name        string
		ctx         context.Context
		apiKey      *ent.APIKey
		wantProject int
		wantUser    int
		wantOK      bool
	}{
		{"personal key uses its creator", playgroundCtx, &ent.APIKey{Type: apikey.TypePersonal, ProjectID: 1, UserID: 2}, 1, 2, true},
		{"service account key is not capped", playgroundCtx, &ent.APIKey{Type: apikey.TypeServiceAccount, ProjectID: 1, UserID: 2}, 0, 0, false},
		{"project-level key uses its creator", playgroundCtx, &ent.APIKey{Type: apikey.TypeUser, ProjectID: 1, UserID: 2}, 1, 2, true},
		{"noauth key is not capped", playgroundCtx, &ent.APIKey{Type: apikey.TypeNoauth, ProjectID: 1, UserID: 2}, 0, 0, false},
		{"playground uses the signed-in user and project", playgroundCtx, nil, 3, 9, true},
		{"no project means no member budget", contexts.WithUser(context.Background(), &ent.User{ID: 9}), nil, 0, 0, false},
		{"no principal", context.Background(), nil, 0, 0, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			projectID, userID, ok := memberBudgetSubject(tc.ctx, &PersistenceState{APIKey: tc.apiKey})
			require.Equal(t, tc.wantOK, ok)
			if ok {
				require.Equal(t, tc.wantProject, projectID)
				require.Equal(t, tc.wantUser, userID)
			}
		})
	}
}

func TestChatCompletionOrchestrator_Process_MemberOverBudget(t *testing.T) {
	ctx := authz.WithTestBypass(context.Background())

	client := enttest.NewEntClient(t, "sqlite3", "file:member_budget?mode=memory&_fk=0")
	defer client.Close()

	ctx = ent.NewContext(ctx, client)

	project := createTestProject(t, ctx, client)
	ch := createTestChannel(t, ctx, client)
	channelService, requestService, systemService, usageLogService := setupTestServices(t, client)

	member := client.User.Create().SetEmail("member@example.com").SetPassword("password").SaveX(ctx)
	membership := client.UserProject.Create().SetUserID(member.ID).SetProjectID(project.ID).SetMonthlyBudget(1).SaveX(ctx)

	personalKey := client.APIKey.Create().SetName("personal").SetKey("ah-member-personal").
		SetType(apikey.TypePersonal).SetProjectID(project.ID).SetUserID(member.ID).SaveX(ctx)

	// Spend already recorded this month exceeds the budget.
	seed := client.Request.Create().SetProjectID(project.ID).SetAPIKeyID(personalKey.ID).SetModelID("gpt-4").
		SetFormat("openai/chat_completions").SetStatus("completed").SetRequestBody([]byte(`{}`)).SaveX(ctx)
	client.UsageLog.Create().SetRequestID(seed.ID).SetProjectID(project.ID).SetAPIKeyID(personalKey.ID).
		SetUserID(member.ID).SetChannelID(ch.ID).SetModelID("gpt-4").SetTotalCost(1.5).SaveX(ctx)

	executor := &mockExecutor{
		response: &httpclient.Response{
			StatusCode: 200,
			Body:       buildMockOpenAIResponse("chatcmpl-budget-1", "gpt-4", "ok", 10, 20),
			Headers:    http.Header{"Content-Type": []string{"application/json"}},
		},
	}

	outbound, err := openai.NewOutboundTransformer(ch.BaseURL, ch.Credentials.APIKey)
	require.NoError(t, err)

	orch := &ChatCompletionOrchestrator{
		channelSelector:       &staticChannelSelector{candidates: channelsToTestCandidates([]*biz.Channel{{Channel: ch, Outbound: outbound}}, "gpt-4")},
		Inbound:               openai.NewInboundTransformer(),
		RequestService:        requestService,
		ChannelService:        channelService,
		PromptProvider:        &stubPromptProvider{},
		SystemService:         systemService,
		UsageLogService:       usageLogService,
		QuotaService:          biz.NewQuotaService(client, systemService),
		PipelineFactory:       pipeline.NewFactory(executor),
		ModelMapper:           NewModelMapper(),
		channelLimiterManager: NewChannelLimiterManager(),
		Middlewares:           []pipeline.Middleware{stream.EnsureUsage()},
	}

	requireBlocked := func(t *testing.T, ctx context.Context) {
		t.Helper()

		_, err := orch.Process(ctx, buildTestRequest("gpt-4", "Hello!", false))

		var respErr *llm.ResponseError
		require.ErrorAs(t, err, &respErr)
		require.Equal(t, http.StatusForbidden, respErr.StatusCode)
		require.Equal(t, "member_budget_exceeded", respErr.Detail.Code)
		require.ErrorIs(t, err, biz.ErrMemberOverBudget)
		require.Zero(t, executor.requestCalls.Load(), "an over-budget call must not reach the upstream")
	}

	keyCtx := contexts.WithAPIKey(contexts.WithProjectID(ctx, project.ID), personalKey)
	playgroundCtx := contexts.WithUser(contexts.WithProjectID(ctx, project.ID), member)

	t.Run("personal key", func(t *testing.T) { requireBlocked(t, keyCtx) })
	t.Run("playground", func(t *testing.T) { requireBlocked(t, playgroundCtx) })

	// The department admin raises the budget: the next call goes through.
	client.UserProject.UpdateOne(membership).SetMonthlyBudget(2).ExecX(ctx)

	_, err = orch.Process(keyCtx, buildTestRequest("gpt-4", "Hello!", false))
	require.NoError(t, err)
	require.EqualValues(t, 1, executor.requestCalls.Load())
}
