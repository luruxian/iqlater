// 职责: 验证 Responses WebSocket 每个请求都重新检查部门是否被暂停调用。
// 关联文件:
//   internal/server/api/responses_websocket_project_guard.go
//   internal/server/biz/project_budget.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package api

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/pkg/xcache"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/internal/server/orchestrator"
	"github.com/looplj/axonhub/llm/httpclient"
)

func TestGuardProjectSpend_ChecksEveryRequest(t *testing.T) {
	db := enttest.NewEntClient(t, "sqlite3", "file:ws_project_guard?mode=memory&_fk=1")
	t.Cleanup(func() { _ = db.Close() })

	seed := authz.WithTestBypass(ent.NewContext(context.Background(), db))
	co := db.Company.Create().SetName("A").SaveX(seed)
	active := db.Project.Create().SetName("active").SetStatus(project.StatusActive).SetCompanyID(co.ID).SaveX(seed)
	suspended := db.Project.Create().SetName("suspended").SetStatus(project.StatusActive).SetCompanyID(co.ID).
		SetSpendSuspendedAt(time.Now()).SaveX(seed)

	projects := biz.NewProjectService(biz.ProjectServiceParams{Ent: db, CacheConfig: xcache.Config{Mode: xcache.ModeMemory}})

	calls := 0
	guarded := guardProjectSpend(projects, func(context.Context, *httpclient.Request) (orchestrator.ChatCompletionResult, error) {
		calls++
		return orchestrator.ChatCompletionResult{}, nil
	})

	ctxFor := func(projectID int) context.Context {
		return contexts.WithAPIKey(ent.NewContext(context.Background(), db), &ent.APIKey{ProjectID: projectID})
	}

	_, err := guarded(ctxFor(active.ID), &httpclient.Request{})
	require.NoError(t, err)
	require.Equal(t, 1, calls)

	_, err = guarded(ctxFor(suspended.ID), &httpclient.Request{})
	require.ErrorIs(t, err, biz.ErrProjectSpendSuspended)
	require.Equal(t, 1, calls, "a suspended project must not reach the model")

	_, err = guarded(ent.NewContext(context.Background(), db), &httpclient.Request{})
	require.NoError(t, err, "requests without an API key are not project-scoped")
	require.Equal(t, 2, calls)
}

func TestProjectSpendSuspendedWebSocketError_Is403(t *testing.T) {
	httpErr := projectSpendSuspendedWebSocketError(context.Background(), errors.Join(biz.ErrProjectSpendSuspended))
	require.NotNil(t, httpErr)
	require.Equal(t, http.StatusForbidden, httpErr.StatusCode)
	require.Contains(t, string(httpErr.Body), "contact your company admin")

	require.Nil(t, projectSpendSuspendedWebSocketError(context.Background(), errors.New("other")))
}
