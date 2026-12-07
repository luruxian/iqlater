// 职责: 为 biz 包测试提供独立 PostgreSQL schema 上的 ent 客户端与 SystemService。
// 关联文件:
//   internal/server/chathistory/pg_helper_test.go
//   internal/server/biz/system.go
// 注意事项:
//   未设置 AXONHUB_TEST_PG_DSN 时 newPGTestClient 直接 t.Skip。
//   每个测试建一个随机 schema，结束时 DROP ... CASCADE；迁移选项与生产 versioned 迁移一致（不建外键）。

package biz

import (
	"context"
	"os"
	"strings"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/schema"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/migrate"
	"github.com/looplj/axonhub/internal/ent/migrate/schemahook"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/pkg/xcache"
)

// newPGTestClient returns a client on a fresh PostgreSQL schema and skips the test when no DSN is configured.
func newPGTestClient(t *testing.T) *ent.Client {
	t.Helper()

	dsn := os.Getenv("AXONHUB_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("AXONHUB_TEST_PG_DSN is not set")
	}

	config, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)

	admin := stdlib.OpenDB(*config.Copy())
	name := "biz_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	_, err = admin.ExecContext(context.Background(), `CREATE SCHEMA `+name)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), `DROP SCHEMA `+name+` CASCADE`)
		_ = admin.Close()
	})

	config.RuntimeParams["search_path"] = name
	db := stdlib.OpenDB(*config)

	client := enttest.NewClient(t,
		enttest.WithOptions(ent.Driver(entsql.OpenDB(dialect.Postgres, db))),
		enttest.WithMigrateOptions(
			migrate.WithGlobalUniqueID(false),
			migrate.WithForeignKeys(false),
			migrate.WithDropIndex(true),
			migrate.WithDropColumn(true),
			schema.WithHooks(schemahook.V0_3_0),
		),
	)
	t.Cleanup(func() { _ = client.Close() })

	return client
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
