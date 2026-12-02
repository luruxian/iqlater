// 职责: 验证 chat_history 配置段从 YAML、环境变量和默认值正确解码（含 time.Duration 和 object_store 嵌套键）。
// 关联文件:
//   conf/conf.go
//   internal/server/chathistory/config.go
//   deploy/iqlater/docker-compose.yml

package conf

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/server/chathistory"
)

func TestChatHistoryConfigDecodesEveryKey(t *testing.T) {
	cfg, _, err := loadConfig(writeTestConfig(t, `
chat_history:
  enabled: false
  queue_size: 500
  queue_max_bytes: 1048576
  workers: 4
  batch_size: 50
  flush_interval: 1s
  spill_dir: /var/lib/axonhub/spill
  spill_max_bytes: 2147483648
  attachment_max_bytes: 1024
  attachment_fetch_timeout: 3s
  attachment_upload_timeout: 1m30s
  object_store:
    endpoint: minio:9000
    bucket: chat-history
    access_key: ak
    secret_key: sk
    region: eu-west-1
    use_tls: true
`))
	require.NoError(t, err)

	require.Equal(t, chathistory.Config{
		Enabled:                 false,
		EnabledExplicit:         true,
		QueueSize:               500,
		QueueMaxBytes:           1 << 20,
		Workers:                 4,
		BatchSize:               50,
		FlushInterval:           time.Second,
		SpillDir:                "/var/lib/axonhub/spill",
		SpillMaxBytes:           2 << 30,
		AttachmentMaxBytes:      1024,
		AttachmentFetchTimeout:  3 * time.Second,
		AttachmentUploadTimeout: 90 * time.Second,
		ObjectStore: chathistory.ObjectStoreConfig{
			Endpoint: "minio:9000", Bucket: "chat-history", AccessKey: "ak", SecretKey: "sk",
			Region: "eu-west-1", UseTLS: true,
		},
	}, cfg.ChatHistory)
}

func TestChatHistoryConfigDefaultsMatchDefaultConfig(t *testing.T) {
	cfg, _, err := loadConfig(writeTestConfig(t, ""))
	require.NoError(t, err)
	require.Equal(t, chathistory.DefaultConfig(), cfg.ChatHistory)
}

// deploy/iqlater/docker-compose.yml configures chat history through these variables.
func TestChatHistoryConfigFromEnvironment(t *testing.T) {
	t.Setenv("AXONHUB_CHAT_HISTORY_FLUSH_INTERVAL", "250ms")
	t.Setenv("AXONHUB_CHAT_HISTORY_SPILL_DIR", "/app/data/chat_history_spill")
	t.Setenv("AXONHUB_CHAT_HISTORY_OBJECT_STORE_ENDPOINT", "minio:9000")
	t.Setenv("AXONHUB_CHAT_HISTORY_OBJECT_STORE_BUCKET", "iqlater-chat-history")
	t.Setenv("AXONHUB_CHAT_HISTORY_OBJECT_STORE_ACCESS_KEY", "axonhub")
	t.Setenv("AXONHUB_CHAT_HISTORY_OBJECT_STORE_SECRET_KEY", "secret")
	t.Setenv("AXONHUB_CHAT_HISTORY_OBJECT_STORE_USE_TLS", "false")

	cfg, _, err := loadConfig(writeTestConfig(t, ""))
	require.NoError(t, err)

	got := cfg.ChatHistory
	require.Equal(t, 250*time.Millisecond, got.FlushInterval)
	require.Equal(t, "/app/data/chat_history_spill", got.SpillDir)
	require.Equal(t, chathistory.ObjectStoreConfig{
		Endpoint: "minio:9000", Bucket: "iqlater-chat-history", AccessKey: "axonhub", SecretKey: "secret",
		Region: "us-east-1",
	}, got.ObjectStore)
}

// config.example.yml documents the defaults.
func TestChatHistoryConfigExampleMatchesDefaults(t *testing.T) {
	cfg, _, err := loadConfig("../config.example.yml")
	require.NoError(t, err)

	want := chathistory.DefaultConfig()
	want.EnabledExplicit = true // the example sets enabled: true

	require.Equal(t, want, cfg.ChatHistory)
}

func TestChatHistoryEnabledExplicit(t *testing.T) {
	cfg, _, err := loadConfig(writeTestConfig(t, ""))
	require.NoError(t, err)
	require.False(t, cfg.ChatHistory.EnabledExplicit, "default enabled is not explicit")

	cfg, _, err = loadConfig(writeTestConfig(t, "chat_history:\n  enabled: true\n"))
	require.NoError(t, err)
	require.True(t, cfg.ChatHistory.EnabledExplicit)

	t.Setenv("AXONHUB_CHAT_HISTORY_ENABLED", "true")
	cfg, _, err = loadConfig(writeTestConfig(t, ""))
	require.NoError(t, err)
	require.True(t, cfg.ChatHistory.EnabledExplicit)
}
