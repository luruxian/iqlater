// 职责: 定义聊天履历异步存储的配置结构和默认值。
// 关联文件:
//
//	conf/conf.go
//	internal/server/chathistory/metrics.go
//
// 注意事项:
//
//	conf/conf.go 中的 viper 默认值要与 DefaultConfig 保持一致。
package chathistory

import "time"

// ObjectStoreConfig 是平台级 MinIO 配置，所有公司共用同一个 bucket。
type ObjectStoreConfig struct {
	Endpoint  string `conf:"endpoint" yaml:"endpoint" json:"endpoint"`
	Bucket    string `conf:"bucket" yaml:"bucket" json:"bucket"`
	AccessKey string `conf:"access_key" yaml:"access_key" json:"access_key"`
	SecretKey string `conf:"secret_key" yaml:"secret_key" json:"secret_key"`
	Region    string `conf:"region" yaml:"region" json:"region"`
	UseTLS    bool   `conf:"use_tls" yaml:"use_tls" json:"use_tls"`
}

// Config 是 chat_history 配置段。
type Config struct {
	Enabled bool `conf:"enabled" yaml:"enabled" json:"enabled"`
	// EnabledExplicit is set by conf when chat_history.enabled comes from the config file or the environment
	// rather than the default; disabling an explicitly enabled service is logged as an error.
	EnabledExplicit bool          `conf:"-" yaml:"-" json:"-"`
	QueueSize       int           `conf:"queue_size" yaml:"queue_size" json:"queue_size"`
	QueueMaxBytes   int64         `conf:"queue_max_bytes" yaml:"queue_max_bytes" json:"queue_max_bytes"`
	Workers         int           `conf:"workers" yaml:"workers" json:"workers"`
	BatchSize       int           `conf:"batch_size" yaml:"batch_size" json:"batch_size"`
	FlushInterval   time.Duration `conf:"flush_interval" yaml:"flush_interval" json:"flush_interval"`

	SpillDir      string `conf:"spill_dir" yaml:"spill_dir" json:"spill_dir"`
	SpillMaxBytes int64  `conf:"spill_max_bytes" yaml:"spill_max_bytes" json:"spill_max_bytes"`

	AttachmentMaxBytes      int64         `conf:"attachment_max_bytes" yaml:"attachment_max_bytes" json:"attachment_max_bytes"`
	AttachmentFetchTimeout  time.Duration `conf:"attachment_fetch_timeout" yaml:"attachment_fetch_timeout" json:"attachment_fetch_timeout"`
	AttachmentUploadTimeout time.Duration `conf:"attachment_upload_timeout" yaml:"attachment_upload_timeout" json:"attachment_upload_timeout"`

	ObjectStore ObjectStoreConfig `conf:"object_store" yaml:"object_store" json:"object_store"`
}

// DefaultConfig 返回 spec 第 12 节的默认配置。
func DefaultConfig() Config {
	return Config{
		Enabled:       true,
		QueueSize:     10000,
		QueueMaxBytes: 512 << 20,
		Workers:       2,
		// Each event runs in its own savepoint; a batch with more than 64 writing events overflows PostgreSQL's
		// per-transaction subtransaction cache. Lower batch_size if pg_subtrans (SubtransSLRU) contention shows up.
		BatchSize:               200,
		FlushInterval:           time.Second,
		SpillDir:                "data/chat_history_spill",
		SpillMaxBytes:           10 << 30,
		AttachmentMaxBytes:      20 << 20,
		AttachmentFetchTimeout:  10 * time.Second,
		AttachmentUploadTimeout: 10 * time.Second,
		ObjectStore:             ObjectStoreConfig{Region: "us-east-1"},
	}
}
