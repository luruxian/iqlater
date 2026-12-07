package biz

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/objects"
)

func TestThreadService_ContextGrowth(t *testing.T) {
	threadService, client := setupTestThreadService(t)
	defer client.Close()

	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), client))

	proj := client.Project.Create().SetName("dept").SetStatus(project.StatusActive).SaveX(ctx)
	th := client.Thread.Create().SetProjectID(proj.ID).SetThreadID("session-1").SaveX(ctx)
	other := client.Thread.Create().SetProjectID(proj.ID).SetThreadID("session-2").SaveX(ctx)
	turn1 := client.Trace.Create().SetProjectID(proj.ID).SetThreadID(th.ID).SetTraceID("turn-1").SaveX(ctx)
	aux := client.Trace.Create().SetProjectID(proj.ID).SetThreadID(th.ID).SetTraceID("turn-aux").
		SetKind(trace.KindAuxiliary).SaveX(ctx)
	otherTurn := client.Trace.Create().SetProjectID(proj.ID).SetThreadID(other.ID).SetTraceID("turn-x").SaveX(ctx)

	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	body := objects.JSONRawMessage(`{}`)
	newCall := func(traceID int, at time.Duration, status request.Status) *ent.Request {
		return client.Request.Create().SetProjectID(proj.ID).SetTraceID(traceID).SetModelID("model-a").
			SetRequestBody(body).SetStatus(status).SetCreatedAt(base.Add(at)).SaveX(ctx)
	}
	logUsage := func(req *ent.Request, prompt, cached, write, completion int64) {
		client.UsageLog.Create().SetRequestID(req.ID).SetProjectID(proj.ID).SetModelID("model-a").
			SetPromptTokens(prompt).SetPromptCachedTokens(cached).SetPromptWriteCachedTokens(write).
			SetCompletionTokens(completion).SaveX(ctx)
	}

	// Created out of order to prove the result is sorted by time.
	third := newCall(turn1.ID, 3*time.Minute, request.StatusFailed) // no usage: unknown
	first := newCall(turn1.ID, time.Minute, request.StatusCompleted)
	logUsage(first, 1000, 0, 900, 50)
	second := newCall(turn1.ID, 2*time.Minute, request.StatusCompleted)
	logUsage(second, 4000, 500, 0, 10) // superseded by the later usage row
	logUsage(second, 5000, 900, 100, 80)
	auxCall := newCall(aux.ID, 4*time.Minute, request.StatusCompleted)
	logUsage(auxCall, 300, 0, 0, 5)
	logUsage(newCall(otherTurn.ID, time.Minute, request.StatusCompleted), 99999, 0, 0, 1)

	growth, err := threadService.ContextGrowth(ctx, th.ID)
	require.NoError(t, err)
	require.False(t, growth.Truncated)
	require.Len(t, growth.Calls, 4)

	ids := []int{}
	for _, c := range growth.Calls {
		ids = append(ids, c.RequestID.ID)
	}
	require.Equal(t, []int{first.ID, second.ID, third.ID, auxCall.ID}, ids)

	c := growth.Calls[1]
	require.Equal(t, 5000, *c.InputTokens)
	require.Equal(t, 900, *c.CachedTokens)
	require.Equal(t, 100, *c.CacheWriteTokens)
	require.Equal(t, 80, *c.OutputTokens)
	require.Equal(t, turn1.ID, c.TraceID.ID)
	require.Equal(t, trace.KindUser, *c.TraceKind)

	unknown := growth.Calls[2]
	require.Equal(t, request.StatusFailed, unknown.Status)
	require.Nil(t, unknown.InputTokens)
	require.Nil(t, unknown.OutputTokens)

	require.Equal(t, trace.KindAuxiliary, *growth.Calls[3].TraceKind)
}
