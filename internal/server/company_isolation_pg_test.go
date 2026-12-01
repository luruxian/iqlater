// 职责: 设置 AXONHUB_TEST_PG_DSN 时，让端到端公司隔离测试改在 PostgreSQL 的独立 schema 上运行。
// 关联文件:
//   internal/server/company_isolation_test.go
//   internal/ent/enttest/ent.go
// 注意事项:
//   仪表盘原生 SQL 在 PostgreSQL 上走 DISTINCT ON 分支，公司过滤片段只有真实 PostgreSQL 才能验证。
//   每个测试建一个随机 schema，结束时 DROP ... CASCADE。

package server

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

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/migrate"
	"github.com/looplj/axonhub/internal/ent/migrate/schemahook"
)

// newPostgresClient returns a client on a fresh PostgreSQL schema, or nil when no DSN is configured.
func newPostgresClient(t *testing.T) *ent.Client {
	t.Helper()

	dsn := os.Getenv("AXONHUB_TEST_PG_DSN")
	if dsn == "" {
		return nil
	}

	config, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)

	admin := stdlib.OpenDB(*config.Copy())
	name := "co_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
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
