// 职责: 验证履历服务在 SQLite、关闭开关或未配置对象存储时退化为空操作。
// 关联文件:
//   internal/server/chathistory/service.go
//   internal/server/chathistory/config.go

package chathistory

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/llm"
)

func TestServiceDisabledOnSQLite(t *testing.T) {
	cases := map[string]func(*Config) string{
		"sqlite": func(*Config) string { return "sqlite3" },
		"switched off": func(c *Config) string {
			c.Enabled = false
			return "postgres"
		},
		"no object store": func(c *Config) string {
			c.ObjectStore.Endpoint = ""
			return "postgres"
		},
	}

	for name, apply := range cases {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "spill")
			cfg := DefaultConfig()
			cfg.SpillDir = dir
			cfg.ObjectStore = ObjectStoreConfig{Endpoint: "minio:9000", Bucket: "b"}
			dialect := apply(&cfg)

			svc, err := NewService(cfg, nil, dialect, nil)
			require.NoError(t, err)
			require.False(t, svc.Enabled())
			require.Nil(t, svc.Sink(), "orchestrators must not start collectors")

			require.NoError(t, svc.Start(context.Background()))
			require.NotPanics(t, func() {
				svc.Enqueue(&Event{Version: EventVersion, LLMRequestID: uuid.Must(uuid.NewV7()), Messages: []llm.Message{userMsg("hi")}})
				svc.Enqueue(nil)
			})
			require.NoError(t, svc.Stop(context.Background()))

			_, err = os.Stat(dir)
			require.True(t, os.IsNotExist(err), "a disabled service creates no spill directory")
		})
	}
}

func TestServiceNilIsSafe(t *testing.T) {
	var svc *Service

	require.False(t, svc.Enabled())
	require.Nil(t, svc.Sink())
	require.NotPanics(t, func() { svc.Enqueue(nil) })
	require.NoError(t, svc.Start(context.Background()))
	require.NoError(t, svc.Stop(context.Background()))
}

func TestIsPostgresDialect(t *testing.T) {
	for _, d := range []string{"postgres", "pgx", "postgresdb", "pg", "postgresql"} {
		require.True(t, isPostgresDialect(d), d)
	}

	for _, d := range []string{"", "sqlite3", "sqlite", "mysql", "tidb"} {
		require.False(t, isPostgresDialect(d), d)
	}
}

func TestDisableReasonLogLevel(t *testing.T) {
	store := ObjectStoreConfig{Endpoint: "minio:9000", Bucket: "b"}

	cases := []struct {
		name      string
		cfg       Config
		dialect   string
		disabled  bool
		errLevel  bool
		msgSubstr string
	}{
		{"enabled postgres", Config{Enabled: true, ObjectStore: store}, "postgres", false, false, ""},
		{"switched off", Config{Enabled: false, ObjectStore: store}, "postgres", true, false, "disabled by configuration"},
		{"sqlite with default enabled", Config{Enabled: true, ObjectStore: store}, "sqlite3", true, false, "requires PostgreSQL"},
		{"sqlite with explicit enabled", Config{Enabled: true, EnabledExplicit: true, ObjectStore: store}, "sqlite3", true, true, "requires PostgreSQL"},
		{"default install without object store", Config{Enabled: true}, "postgres", true, false, "chat history disabled: chat_history.object_store not configured"},
		{"explicit enabled without object store", Config{Enabled: true, EnabledExplicit: true}, "postgres", true, true, "chat_history.object_store not configured"},
		{"endpoint without bucket", Config{Enabled: true, ObjectStore: ObjectStoreConfig{Endpoint: "minio:9000"}}, "postgres", true, true, "chat_history.object_store not configured"},
		{"bucket without endpoint", Config{Enabled: true, ObjectStore: ObjectStoreConfig{Bucket: "b"}}, "postgres", true, true, "chat_history.object_store not configured"},
		{"sqlite with partial object store", Config{Enabled: true, ObjectStore: ObjectStoreConfig{Bucket: "b"}}, "sqlite3", true, true, "requires PostgreSQL"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			msg, isErr, disabled := disableReason(c.cfg, c.dialect)
			require.Equal(t, c.disabled, disabled)
			require.Equal(t, c.errLevel, isErr)
			require.Contains(t, msg, c.msgSubstr)
		})
	}
}
