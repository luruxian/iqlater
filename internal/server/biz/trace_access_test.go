// 职责: 验证普通员工不能归档或保留同项目其他员工的 trace / thread，本人和项目所有者可以。
// 关联文件:
//   internal/server/biz/trace_access.go
//   internal/server/biz/api_key_project_owner_test.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package biz

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/thread"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/objects"
)

// seedConversation creates a thread and trace holding one request by u.
func (f *keyOwnerFixture) seedConversation(t *testing.T, u *ent.User, label string) (*ent.Thread, *ent.Trace) {
	t.Helper()

	key := f.seedKey(t, label, u, apikey.TypePersonal)
	th := f.client.Thread.Create().SetProjectID(f.project.ID).SetThreadID("thread-" + label).SaveX(f.setupCtx)
	tr := f.client.Trace.Create().SetProjectID(f.project.ID).SetTraceID("trace-" + label).
		SetThreadID(th.ID).SaveX(f.setupCtx)
	f.client.Request.Create().SetProjectID(f.project.ID).SetAPIKeyID(key.ID).SetUserID(u.ID).
		SetTraceID(tr.ID).SetModelID("m").SetSource(request.SourceAPI).SetStatus(request.StatusCompleted).
		SetRequestBody(objects.JSONRawMessage(`{}`)).SaveX(f.setupCtx)

	return th, tr
}

func TestMemberCannotChangeColleaguesTraceOrThread(t *testing.T) {
	f := setupKeyOwnerFixture(t)
	traces := &TraceService{AbstractService: &AbstractService{db: f.client}}
	threads := NewThreadService(f.client, traces)
	th, tr := f.seedConversation(t, f.employee, "employee")

	colleague := f.as(t, f.colleague)
	require.Error(t, traces.Archive(colleague, tr.ID))
	require.Error(t, traces.Retain(colleague, tr.ID))
	require.Error(t, threads.Archive(colleague, th.ID))
	require.Error(t, threads.Retain(colleague, th.ID))
	require.Equal(t, trace.StatusActive, f.client.Trace.GetX(f.setupCtx, tr.ID).Status)
	require.Equal(t, thread.StatusActive, f.client.Thread.GetX(f.setupCtx, th.ID).Status)

	require.NoError(t, traces.Retain(f.as(t, f.employee), tr.ID))
	require.Equal(t, trace.StatusRetained, f.client.Trace.GetX(f.setupCtx, tr.ID).Status)

	require.NoError(t, threads.Archive(f.as(t, f.owner), th.ID))
	require.Equal(t, thread.StatusArchived, f.client.Thread.GetX(f.setupCtx, th.ID).Status)
}
