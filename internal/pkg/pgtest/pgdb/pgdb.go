// 职责: 为测试创建独立的 PostgreSQL schema 并返回指向它的连接池，不依赖 ent。
// 关联文件:
//   internal/pkg/pgtest/pgtest.go
//   internal/scopes/rule_user_project_scope_test.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   不能 import internal/ent 及其 runtime：ent schema 依赖 internal/scopes，scopes 的包内测试要用这里。
//   连不上数据库时直接 Fatal，不 Skip；默认连本机 iqlater_chat_test，CI 通过 AXONHUB_TEST_PG_DSN 指定。

// Package pgdb opens a fresh PostgreSQL schema per test.
package pgdb

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// DefaultDSN is the local test database used when AXONHUB_TEST_PG_DSN is unset.
const DefaultDSN = "postgres://localhost:5432/iqlater_chat_test?sslmode=disable"

// DSN returns the test database DSN.
func DSN() string {
	if dsn := os.Getenv("AXONHUB_TEST_PG_DSN"); dsn != "" {
		return dsn
	}

	return DefaultDSN
}

// Open creates a fresh schema and returns a pool whose search_path points at it.
// The schema is dropped and the pool closed when the test ends.
func Open(t testing.TB) (*sql.DB, string) {
	t.Helper()

	config, err := pgx.ParseConfig(DSN())
	if err != nil {
		t.Fatalf("pgdb: parse DSN: %v", err)
	}

	admin := stdlib.OpenDB(*config.Copy())
	name := "t_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]

	if _, err := admin.ExecContext(context.Background(), `CREATE SCHEMA `+name); err != nil {
		_ = admin.Close()
		t.Fatalf("pgdb: create schema (is PostgreSQL reachable at AXONHUB_TEST_PG_DSN or %s?): %v", DefaultDSN, err)
	}

	config.RuntimeParams["search_path"] = name
	db := stdlib.OpenDB(*config)
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(2)

	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS `+name+` CASCADE`)
		_ = admin.Close()
	})

	return db, name
}
