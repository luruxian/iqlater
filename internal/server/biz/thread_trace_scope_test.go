// 职责: 验证会话和轮次标识在部门内唯一，并发创建同一标识只产生一条记录。
// 关联文件:
//   internal/server/biz/thread.go
//   internal/server/biz/trace.go
//   internal/ent/schema/thread.go
//   internal/ent/schema/trace.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/database-indexes.md

package biz

import (
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/pkg/pgtest"
)

func TestThreadAndTraceIDs_UniqueWithinProject(t *testing.T) {
	client := pgtest.NewClient(t)
	ctx := authz.WithTestBypass(ent.NewContext(t.Context(), client))
	p := client.Project.Create().SetName("p").SaveX(ctx)

	client.Thread.Create().SetProjectID(p.ID).SetThreadID("same").SaveX(ctx)
	_, err := client.Thread.Create().SetProjectID(p.ID).SetThreadID("same").Save(ctx)
	require.True(t, ent.IsConstraintError(err), "got %v", err)

	client.Trace.Create().SetProjectID(p.ID).SetTraceID("same").SaveX(ctx)
	_, err = client.Trace.Create().SetProjectID(p.ID).SetTraceID("same").Save(ctx)
	require.True(t, ent.IsConstraintError(err), "got %v", err)
}

func TestGetOrCreateThreadAndTrace_ConcurrentCallsShareOneRow(t *testing.T) {
	client := pgtest.NewClient(t)
	ctx := authz.WithTestBypass(ent.NewContext(t.Context(), client))
	p := client.Project.Create().SetName("p").SaveX(ctx)
	traces := NewTraceService(TraceServiceParams{Ent: client})
	threads := NewThreadService(client, traces)

	var g errgroup.Group
	for range 8 {
		g.Go(func() error {
			_, err := threads.GetOrCreateThread(ctx, p.ID, "same")
			return err
		})
		g.Go(func() error {
			_, err := traces.GetOrCreateTrace(ctx, p.ID, "same", nil)
			return err
		})
	}
	require.NoError(t, g.Wait())
	require.Equal(t, 1, client.Thread.Query().CountX(ctx))
	require.Equal(t, 1, client.Trace.Query().CountX(ctx))
}
