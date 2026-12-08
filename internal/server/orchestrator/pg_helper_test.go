// 职责: 为 orchestrator 包测试提供独立 PostgreSQL schema 上的 ent 客户端和带公司的测试上下文。
// 关联文件:
//   internal/server/biz/pg_test_helper_test.go
//   internal/server/orchestrator/channel_help_test.go
// 注意事项:
//   未设置 AXONHUB_TEST_PG_DSN 时 newPGClient 直接 t.Skip；验证时必须看到 --- PASS 而不是 --- SKIP。
//   每个测试建一个随机 schema，结束时 DROP ... CASCADE；迁移选项与生产 versioned 迁移一致（不建外键）。
//   新测试一律用这里的 PG 客户端，不得再用 setupTest 的 SQLite。

package orchestrator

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
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/migrate"
	"github.com/looplj/axonhub/internal/ent/migrate/schemahook"
)

// newPGClient returns a client on a fresh PostgreSQL schema and skips the test when no DSN is configured.
func newPGClient(t *testing.T) *ent.Client {
	t.Helper()

	dsn := os.Getenv("AXONHUB_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("AXONHUB_TEST_PG_DSN is not set")
	}

	config, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)

	admin := stdlib.OpenDB(*config.Copy())
	name := "orc_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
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

// setupPGTest is setupTest on PostgreSQL: a bypassed context carrying the client and a fresh company.
func setupPGTest(t *testing.T) (context.Context, *ent.Client) {
	t.Helper()

	client := newPGClient(t)

	ctx := authz.WithTestBypass(context.Background())
	ctx = ent.NewContext(ctx, client)

	company := client.Company.Create().SetName("Test Company").SaveX(ctx)
	ctx = contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: company.ID})

	return ctx, client
}
