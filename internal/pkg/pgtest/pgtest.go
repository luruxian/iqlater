// 职责: 为后端测试提供独立 PostgreSQL schema 上的连接与已迁移的 ent 客户端。
// 关联文件:
//   internal/pkg/pgtest/pgdb/pgdb.go
//   internal/ent/enttest/enttest.go
//   internal/ent/migrate/schemahook/v0.3.0.go
//   .github/workflows/test.yml
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   连不上数据库时直接 Fatal，不 Skip：Skip 会让整批用例静默变绿。
//   每次调用建一个随机 schema，测试结束 DROP ... CASCADE；迁移选项与生产一致，不建外键。
//   默认连本机 iqlater_chat_test，CI 通过 AXONHUB_TEST_PG_DSN 指定；账号需要 CREATE SCHEMA 权限。

// Package pgtest gives each test its own PostgreSQL schema.
package pgtest

import (
	"database/sql"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/schema"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/migrate"
	"github.com/looplj/axonhub/internal/ent/migrate/schemahook"
	"github.com/looplj/axonhub/internal/pkg/pgtest/pgdb"
)

// DefaultDSN is the local test database used when AXONHUB_TEST_PG_DSN is unset.
const DefaultDSN = pgdb.DefaultDSN

// DSN returns the test database DSN.
func DSN() string { return pgdb.DSN() }

// OpenDB creates a fresh schema and returns a pool whose search_path points at it.
func OpenDB(t testing.TB) (*sql.DB, string) {
	t.Helper()

	return pgdb.Open(t)
}

// NewClient returns an ent client on a fresh, auto-migrated schema.
func NewClient(t testing.TB, opts ...ent.Option) *ent.Client {
	t.Helper()

	client, _ := NewClientDB(t, opts...)

	return client
}

// NewClientDB is NewClient that also returns the underlying pool for raw SQL on the same schema.
func NewClientDB(t testing.TB, opts ...ent.Option) (*ent.Client, *sql.DB) {
	t.Helper()

	db, _ := OpenDB(t)
	opts = append([]ent.Option{ent.Driver(entsql.OpenDB(dialect.Postgres, db))}, opts...)

	client := enttest.NewClient(t,
		enttest.WithOptions(opts...),
		enttest.WithMigrateOptions(
			migrate.WithGlobalUniqueID(false),
			migrate.WithForeignKeys(false),
			migrate.WithDropIndex(true),
			migrate.WithDropColumn(true),
			schema.WithHooks(schemahook.V0_3_0),
		),
	)
	t.Cleanup(func() { _ = client.Close() })

	return client, db
}
