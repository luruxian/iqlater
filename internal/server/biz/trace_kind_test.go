// 职责: 验证按类型创建轮次时 kind 只在新建时生效，且默认是 user。
// 关联文件:
//   internal/server/biz/trace.go
//   internal/server/biz/request_identity_cache.go
// 遵循的 Rules:
//   .agents/rules/biz-services.md

package biz

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/trace"
)

func setupTraceKindTest(t *testing.T) (context.Context, *TraceService, int) {
	t.Helper()

	svc, client := setupTestTraceService(t, nil)
	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), client))
	p, err := client.Project.Create().SetName("kind-project").SetStatus(project.StatusActive).Save(ctx)
	require.NoError(t, err)

	return ctx, svc, p.ID
}

func TestGetOrCreateTraceWithKind_CreatesAuxiliary(t *testing.T) {
	ctx, svc, projectID := setupTraceKindTest(t)

	got, err := svc.GetOrCreateTraceWithKind(ctx, projectID, "aux-trace", nil, trace.KindAuxiliary)
	require.NoError(t, err)
	require.Equal(t, trace.KindAuxiliary, got.Kind)
}

func TestGetOrCreateTraceWithKind_ExistingKeepsFirstKind(t *testing.T) {
	ctx, svc, projectID := setupTraceKindTest(t)

	first, err := svc.GetOrCreateTraceWithKind(ctx, projectID, "same-trace", nil, trace.KindUser)
	require.NoError(t, err)

	second, err := svc.GetOrCreateTraceWithKind(ctx, projectID, "same-trace", nil, trace.KindAuxiliary)
	require.NoError(t, err)
	require.Equal(t, first.ID, second.ID)
	require.Equal(t, trace.KindUser, second.Kind)
}

func TestGetOrCreateTrace_DefaultsToUser(t *testing.T) {
	ctx, svc, projectID := setupTraceKindTest(t)

	got, err := svc.GetOrCreateTrace(ctx, projectID, "default-trace", nil)
	require.NoError(t, err)
	require.Equal(t, trace.KindUser, got.Kind)
}
