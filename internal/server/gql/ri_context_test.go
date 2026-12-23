// 职责: 通过实际 GraphQL 处理器验证按需目录和快照接口。
// 关联文件:
//   internal/server/gql/round_insight.graphql
//   internal/server/biz/ri_context.go

package gql

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/99designs/gqlgen/graphql/handler"
	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/pgtest"
	"github.com/looplj/axonhub/internal/pkg/xcache"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"net/http/httptest"
	"testing"
)

func TestRoundContextGraphQL(t *testing.T) {
	client := pgtest.NewClient(t)
	defer client.Close()
	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), client))
	p := client.Project.Create().SetName("analysis").SaveX(ctx)
	ctx = contexts.WithProjectID(ctx, p.ID)
	client.DataStorage.Create().SetName("primary").SetDescription("test").SetPrimary(true).SetType("database").SetSettings(&objects.DataStorageSettings{}).SaveX(ctx)
	sys := biz.NewSystemService(biz.SystemServiceParams{Ent: client})
	usage := biz.NewUsageLogService(client, sys, biz.NewChannelServiceForTest(client))
	storage := biz.NewDataStorageService(biz.DataStorageServiceParams{SystemService: sys, Client: client})
	reqs := biz.NewRequestService(client, xcache.Config{}, sys, usage, storage, biz.NewLiveStreamRegistry())
	tr := client.Trace.Create().SetProjectID(p.ID).SetTraceID("ctx").SetKind(trace.KindUser).SaveX(ctx)
	body := `{"input":[{"role":"user","content":"test"},{"type":"function_call","name":"mcp__demo__fetch","call_id":"test","arguments":"{\"limit\":10}"},{"type":"function_call_output","call_id":"test","output":"demo-output"}]}`
	req := client.Request.Create().SetProjectID(p.ID).SetTraceID(tr.ID).SetFormat("openai/responses").SetModelID("not-listed").SetStatus(request.StatusCompleted).SetRequestBody(objects.JSONRawMessage(body)).SaveX(ctx)
	server := handler.NewDefaultServer(NewExecutableSchema(Config{Resolvers: &Resolver{client: client, requestService: reqs, roundInsightService: biz.NewRoundInsightService(client, reqs)}}))
	rid := fmt.Sprintf("gid://axonhub/%s/%d", ent.TypeTrace, tr.ID)
	qid := fmt.Sprintf("gid://axonhub/%s/%d", ent.TypeRequest, req.ID)
	run := func(q string) gjson.Result {
		payload, err := json.Marshal(map[string]string{"query": q})
		require.NoError(t, err)
		r := httptest.NewRequest("POST", "/graphql", bytes.NewReader(payload)).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		require.Equal(t, 200, w.Code)
		res := gjson.Parse(w.Body.String())
		require.False(t, res.Get("errors").Exists(), res.Get("errors").String())
		return res.Get("data")
	}
	data := run(fmt.Sprintf(`{roundContext(roundID:%q,start:0){canInspect truncated steps{requestID model source contextLimit outputLimit blockIDs available event state} blocks{id kind name file action evidence format bytes textBytes textEstimate mediaType decodedBytes width height wallMs steps}}}`, rid))
	require.Equal(t, "ready", data.Get("roundContext.steps.0.state").String())
	require.Positive(t, data.Get("roundContext.blocks.2.textEstimate").Int())
	require.NotContains(t, data.Raw, "demo-output")
	require.Equal(t, "mcp_result", data.Get("roundContext.blocks.2.kind").String())
	require.Equal(t, qid, data.Get("roundContext.steps.0.requestID").String())
	index := run(fmt.Sprintf(`{roundSessionSnapshots(roundID:%q){rounds{roundID requestID startedAt stepCount} truncated}}`, rid))
	require.Equal(t, qid, index.Get("roundSessionSnapshots.rounds.0.requestID").String())
	require.Equal(t, rid, index.Get("roundSessionSnapshots.rounds.0.roundID").String())
	require.EqualValues(t, 1, index.Get("roundSessionSnapshots.rounds.0.stepCount").Int())
	require.NotContains(t, index.Raw, "demo-output")
	client.UsageLog.Create().SetProjectID(p.ID).SetRequestID(req.ID).SetModelID("not-listed").SetPromptTokens(270).SetCompletionTokens(5).SetTotalTokens(275).SaveX(ctx)
	for _, session := range []bool{true, false} {
		v := run(fmt.Sprintf(`{roundTokenAttribution(roundID:%q,session:%t,refresh:false){total processed rounds measured covered priced costed input cached output coveredInput raw first repeated inputCost totalCost truncated canInspect rows{dimension kind name raw first repeated definitions arguments results calls occurrences tools cost unused roundID step position}}}`, rid, session)).Get("roundTokenAttribution")
		require.EqualValues(t, 270, v.Get("first").Int())
		require.EqualValues(t, 1, v.Get("covered").Int())
		require.EqualValues(t, 0, v.Get("repeated").Int())
		require.Equal(t, rid, v.Get("rows.0.roundID").String())
		require.EqualValues(t, 1, v.Get("rows.0.step").Int())
		require.EqualValues(t, 3, v.Get(`rows.#(kind=="mcp_result").position`).Int())
		require.Equal(t, "demo", v.Get(`rows.#(dimension=="mcp").name`).String())
		require.NotContains(t, v.Raw, "demo-output")
		require.NotContains(t, v.Raw, "limit")
	}
	key := data.Get("roundContext.blocks.2.id").String()
	require.NotEmpty(t, key)
	result := run(fmt.Sprintf(`{roundContextContent(roundID:%q,requestID:%q,view:"block",blockID:%q){text arguments redacted truncated}}`, rid, qid, key))
	require.Equal(t, "demo-output", result.Get("roundContextContent.text").String())
	require.Contains(t, result.Get("roundContextContent.arguments").String(), "limit")
	const window = `startTime:"2000-01-01T00:00:00Z",endTime:"2100-01-01T00:00:00Z"`
	list := run(`{roundInsights(input:{` + window + `}){sessions{key startedAt endedAt durationMs userID firstUserQuery summary{roundCount}}}}`)
	require.Equal(t, "test", list.Get("roundInsights.sessions.0.firstUserQuery").String())
	require.False(t, list.Get("roundInsights.sessions.0.rounds").Exists())
	selected := list.Get("roundInsights.sessions.0.key").String()
	selection := run(fmt.Sprintf(`{roundInsights(input:{%s,sessionKey:%q}){sessions{rounds{id}}}}`, window, selected))
	require.Equal(t, rid, selection.Get("roundInsights.sessions.0.rounds.0.id").String())
	other := run(`{roundInsights(input:{` + window + `,sessionKey:"unrelated"}){sessions{rounds{id}}}}`)
	require.Equal(t, "[]", other.Get("roundInsights.sessions.0.rounds").Raw)
}
