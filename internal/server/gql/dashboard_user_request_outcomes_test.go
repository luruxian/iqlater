// 职责: 验证用量统计按成员统计失败请求数与网关重试次数。
// 关联文件:
//   internal/server/gql/dashboard_user_request_outcomes.go
//   internal/server/gql/dashboard.resolvers.go

package gql

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/requestexecution"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/objects"
)

func TestUsageStatsByUserCountsFailuresAndRetries(t *testing.T) {
	resolver, setupCtx := newDashboardUsageTestResolver(t)
	client := resolver.client

	project := client.Project.Create().SetName("dept").SaveX(setupCtx)
	otherProject := client.Project.Create().SetName("other dept").SaveX(setupCtx)
	owner := client.User.Create().SetEmail("owner@dept.test").SetPassword("password").SaveX(setupCtx)
	alice := client.User.Create().SetEmail("alice@dept.test").SetPassword("password").SaveX(setupCtx)
	bob := client.User.Create().SetEmail("bob@dept.test").SetPassword("password").SaveX(setupCtx)
	client.UserProject.Create().SetUserID(owner.ID).SetProjectID(project.ID).SetIsOwner(true).SaveX(setupCtx)
	client.UserProject.Create().SetUserID(alice.ID).SetProjectID(project.ID).SaveX(setupCtx)
	client.UserProject.Create().SetUserID(bob.ID).SetProjectID(project.ID).SaveX(setupCtx)

	aliceKey := client.APIKey.Create().SetName("alice key").SetKey("alice-key").
		SetUserID(alice.ID).SetProjectID(project.ID).SaveX(setupCtx)

	body := objects.JSONRawMessage(`{}`)
	newRequest := func(projectID int, userID *int, apiKeyID *int, status request.Status, attempts ...requestexecution.Status) *ent.Request {
		create := client.Request.Create().SetProjectID(projectID).SetModelID("model-a").
			SetRequestBody(body).SetStatus(status).SetNillableUserID(userID)
		if apiKeyID != nil {
			create.SetAPIKeyID(*apiKeyID)
		}
		req := create.SaveX(setupCtx)
		for _, s := range attempts {
			client.RequestExecution.Create().SetProjectID(projectID).SetRequestID(req.ID).
				SetModelID("model-a").SetRequestBody(body).SetStatus(s).SaveX(setupCtx)
		}
		return req
	}

	// Alice: succeeded after two gateway retries (3 attempts), failed after one retry,
	// one clean success, and one request rejected before reaching any upstream.
	ok := newRequest(project.ID, &alice.ID, &aliceKey.ID, request.StatusCompleted,
		requestexecution.StatusFailed, requestexecution.StatusFailed, requestexecution.StatusCompleted)
	newRequest(project.ID, &alice.ID, &aliceKey.ID, request.StatusFailed,
		requestexecution.StatusFailed, requestexecution.StatusFailed)
	newRequest(project.ID, &alice.ID, &aliceKey.ID, request.StatusCompleted, requestexecution.StatusCompleted)
	newRequest(project.ID, &alice.ID, &aliceKey.ID, request.StatusFailed)
	// Older row without user_id: attributed to the key's creator.
	newRequest(project.ID, nil, &aliceKey.ID, request.StatusFailed, requestexecution.StatusFailed)

	// Bob only has a failed request and therefore no usage log.
	newRequest(project.ID, &bob.ID, nil, request.StatusFailed, requestexecution.StatusFailed)

	// Another project's failures must not leak in.
	newRequest(otherProject.ID, &alice.ID, nil, request.StatusFailed,
		requestexecution.StatusFailed, requestexecution.StatusFailed)

	client.UsageLog.Create().SetRequestID(ok.ID).SetProjectID(project.ID).SetUserID(alice.ID).
		SetAPIKeyID(aliceKey.ID).SetModelID("model-a").SetTotalTokens(30).SaveX(setupCtx)

	currentUser := client.User.Query().Where(user.IDEQ(owner.ID)).WithProjectUsers().OnlyX(setupCtx)
	ctx := authz.NewUserContext(ent.NewContext(t.Context(), client), owner.ID)
	ctx = contexts.WithProjectID(contexts.WithUser(ctx, currentUser), project.ID)

	stats, err := resolver.UsageStatsByUser(ctx, nil)
	require.NoError(t, err)

	byUser := map[int]*UsageStatsByUser{}
	for _, s := range stats {
		byUser[s.UserID.ID] = s
	}
	require.Len(t, byUser, 2)

	require.Equal(t, 1, byUser[alice.ID].RequestCount)
	require.Equal(t, 30, byUser[alice.ID].TotalTokens)
	require.Equal(t, 3, byUser[alice.ID].FailedCount)
	require.Equal(t, 3, byUser[alice.ID].RetryCount)

	require.Equal(t, 0, byUser[bob.ID].RequestCount)
	require.Equal(t, 1, byUser[bob.ID].FailedCount)
	require.Equal(t, 0, byUser[bob.ID].RetryCount)
}

func TestUsageStatsByUserOutcomesHonorTimeWindow(t *testing.T) {
	resolver, setupCtx := newDashboardUsageTestResolver(t)
	client := resolver.client

	project := client.Project.Create().SetName("dept").SaveX(setupCtx)
	owner := client.User.Create().SetEmail("owner@dept.test").SetPassword("password").SetIsOwner(true).SaveX(setupCtx)
	alice := client.User.Create().SetEmail("alice@dept.test").SetPassword("password").SaveX(setupCtx)

	body := objects.JSONRawMessage(`{}`)
	req := client.Request.Create().SetProjectID(project.ID).SetModelID("model-a").SetRequestBody(body).
		SetStatus(request.StatusFailed).SetUserID(alice.ID).SaveX(setupCtx)
	client.RequestExecution.Create().SetProjectID(project.ID).SetRequestID(req.ID).
		SetModelID("model-a").SetRequestBody(body).SetStatus(requestexecution.StatusFailed).SaveX(setupCtx)

	currentUser := client.User.Query().Where(user.IDEQ(owner.ID)).WithProjectUsers().OnlyX(setupCtx)
	ctx := contexts.WithProjectID(contexts.WithUser(
		authz.NewUserContext(ent.NewContext(context.Background(), client), owner.ID), currentUser), project.ID)

	future := "custom:2099-01-01T00:00:00Z,2099-12-31T00:00:00Z"
	stats, err := resolver.UsageStatsByUser(ctx, &future)
	require.NoError(t, err)
	require.Empty(t, stats)
}
