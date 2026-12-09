// 职责: 为 biz 包测试提供独立 PostgreSQL schema 上的 ent 客户端与 SystemService。
// 关联文件:
//   internal/server/chathistory/pg_helper_test.go
//   internal/server/biz/system.go
// 注意事项:
//   连接由 internal/pkg/pgtest 提供：未设置 AXONHUB_TEST_PG_DSN 时连本机 iqlater_chat_test，连不上直接失败。

package biz

import (
	"context"
	"testing"

	"entgo.io/ent/dialect"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/pkg/pgtest"
	"github.com/looplj/axonhub/internal/pkg/xcache"
)

// newPGTestClient returns a client on a fresh PostgreSQL schema and skips the test when no DSN is configured.
func newPGTestClient(t *testing.T) *ent.Client {
	t.Helper()

	return pgtest.NewClient(t)
}

// newPGTestSystemService builds a SystemService on the given client.
func newPGTestSystemService(t *testing.T, client *ent.Client) *SystemService {
	t.Helper()

	return NewSystemService(SystemServiceParams{
		CacheConfig: xcache.Config{},
		Ent:         client,
	})
}

func TestPGTestClient_Isolated(t *testing.T) {
	first := newPGTestClient(t)
	second := newPGTestClient(t)

	require.Equal(t, dialect.Postgres, first.Driver().Dialect())

	ctx1 := authz.WithTestBypass(ent.NewContext(context.Background(), first))
	ctx2 := authz.WithTestBypass(ent.NewContext(context.Background(), second))

	first.Project.Create().SetName("isolated").SetStatus(project.StatusActive).SaveX(ctx1)

	n1, err := first.Project.Query().Count(ctx1)
	require.NoError(t, err)
	require.Equal(t, 1, n1)

	n2, err := second.Project.Query().Count(ctx2)
	require.NoError(t, err)
	require.Zero(t, n2)

	require.NotNil(t, newPGTestSystemService(t, first))
}

// newPGTestConsumptionService builds a ThreadConsumptionService on a fresh PostgreSQL schema.
func newPGTestConsumptionService(t *testing.T) (*ThreadConsumptionService, *ent.Client) {
	t.Helper()

	client := newPGTestClient(t)

	return NewThreadConsumptionService(client, newPGTestSystemService(t, client)), client
}
