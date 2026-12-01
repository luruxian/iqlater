// 职责: 经 /admin/graphql 验证员工之间、客户之间 trace、thread 与 request execution 的读隔离。
// 关联文件:
//   internal/server/gql/project_isolation_test.go
//   internal/scopes/rule_user_project_scope_requests.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package gql

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/requestexecution"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/objects"
)

// memberActivity is one employee's request with its thread, trace and execution.
type memberActivity struct {
	jwt       string
	thread    *ent.Thread
	trace     *ent.Trace
	execution *ent.RequestExecution
}

func newMemberActivity(t *testing.T, fx *pluginEndpointFixture, projectID, userID, keyID int, label string) *memberActivity {
	t.Helper()

	ctx := fx.setupCtx
	act := &memberActivity{}
	act.thread = fx.db.Thread.Create().SetProjectID(projectID).SetThreadID("THREAD-" + label).SaveX(ctx)
	act.trace = fx.db.Trace.Create().SetProjectID(projectID).SetTraceID("TRACE-" + label).
		SetThreadID(act.thread.ID).SaveX(ctx)
	req := fx.db.Request.Create().SetProjectID(projectID).SetAPIKeyID(keyID).SetUserID(userID).
		SetTraceID(act.trace.ID).SetModelID("m").SetSource(request.SourceAPI).
		SetStatus(request.StatusCompleted).SetRequestBody(objects.JSONRawMessage(`{}`)).SaveX(ctx)
	act.execution = fx.db.RequestExecution.Create().SetProjectID(projectID).SetRequestID(req.ID).
		SetModelID("MODEL-" + label).SetRequestBody(objects.JSONRawMessage(`{}`)).
		SetStatus(requestexecution.StatusCompleted).SaveX(ctx)

	signed, err := fx.auth.GenerateJWTToken(ctx, fx.db.User.GetX(ctx, userID))
	require.NoError(t, err)
	act.jwt = signed

	return act
}

// addColleague adds a second employee to org with their own key and activity.
func addColleague(t *testing.T, fx *pluginEndpointFixture, org *customerOrg, label string) *memberActivity {
	t.Helper()

	ctx := fx.setupCtx
	u := fx.db.User.Create().SetEmail(label + "@colleague.test").SetPassword("x").SetFirstName(label).
		SetStatus(user.StatusActivated).SetCompanyID(fx.platformID).SaveX(ctx)
	fx.db.UserProject.Create().SetUserID(u.ID).SetProjectID(org.project.ID).
		SetScopes([]string{"read_requests", "write_requests"}).SaveX(ctx)
	key := fx.db.APIKey.Create().SetName(label).SetKey("ah-" + label).SetUserID(u.ID).
		SetProjectID(org.project.ID).SetType(apikey.TypePersonal).SaveX(ctx)

	return newMemberActivity(t, fx, org.project.ID, u.ID, key.ID, label)
}

type activityRead struct {
	query string
	// own is the GUID a caller allowed to see the record finds in the response.
	own string
}

func activityReads(act *memberActivity) map[string]activityRead {
	traceID, threadID, execID := gid("Trace", act.trace.ID), gid("Thread", act.thread.ID), gid("RequestExecution", act.execution.ID)

	return map[string]activityRead{
		"traces":         {`{ traces(first: 50) { edges { node { id traceID } } } }`, traceID},
		"threads":        {`{ threads(first: 50) { edges { node { id threadID } } } }`, threadID},
		"trace node":     {fmt.Sprintf(`{ node(id: %q) { ... on Trace { id traceID } } }`, traceID), traceID},
		"thread node":    {fmt.Sprintf(`{ node(id: %q) { ... on Thread { id threadID } } }`, threadID), threadID},
		"execution node": {fmt.Sprintf(`{ node(id: %q) { ... on RequestExecution { id modelID } } }`, execID), execID},
	}
}

func activityMarkers(act *memberActivity) []string {
	return []string{act.trace.TraceID, act.thread.ThreadID, act.execution.ModelID,
		gid("Trace", act.trace.ID), gid("Thread", act.thread.ID), gid("RequestExecution", act.execution.ID)}
}

func TestEmployeesCannotReadEachOthersTracesThreadsOrExecutions(t *testing.T) {
	fx := newPluginEndpointFixture(t, "member_trace_isolation_read")
	a := newCustomerOrg(t, fx, "alpha")
	b := newCustomerOrg(t, fx, "beta")

	alice := newMemberActivity(t, fx, a.project.ID, a.employee.ID, a.key.ID, "alice")
	bob := addColleague(t, fx, a, "bob")
	beta := newMemberActivity(t, fx, b.project.ID, b.employee.ID, b.key.ID, "beta")

	// Control: each employee and the owner see the records the filter must keep.
	for name, read := range activityReads(alice) {
		for _, token := range []string{alice.jwt, a.ownerJWT} {
			payload, raw := postAs(t, fx, token, a.project.ID, read.query)
			require.NotContains(t, payload, "errors", "%s: %s", name, raw)
			require.Contains(t, raw, read.own, "%s: %s", name, raw)
		}
	}

	// A colleague in the same organization sees none of alice's records.
	for name, read := range activityReads(alice) {
		_, raw := postAs(t, fx, bob.jwt, a.project.ID, read.query)
		for _, leak := range activityMarkers(alice) {
			require.NotContains(t, raw, leak, "bob read alice's %s: %s", name, raw)
		}
	}

	// Neither alice nor alpha's owner sees beta's records, whichever project they ask in.
	for _, token := range []string{alice.jwt, a.ownerJWT} {
		for _, projectID := range []int{a.project.ID, b.project.ID} {
			for name, read := range activityReads(beta) {
				_, raw := postAs(t, fx, token, projectID, read.query)
				for _, leak := range activityMarkers(beta) {
					require.NotContains(t, raw, leak, "alpha read beta's %s in project %d: %s", name, projectID, raw)
				}
			}
		}
	}
}
