// 职责: 校验履历配置默认值和指标构造。
// 关联文件:
//
//	internal/server/chathistory/config.go
//	internal/server/chathistory/metrics.go
package chathistory

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDefaultConfig(t *testing.T) {
	c := DefaultConfig()
	require.True(t, c.Enabled)
	require.Equal(t, 10000, c.QueueSize)
	require.EqualValues(t, 512<<20, c.QueueMaxBytes)
	require.Equal(t, 2, c.Workers)
	require.Equal(t, 200, c.BatchSize)
	require.Equal(t, time.Second, c.FlushInterval)
	require.Equal(t, "data/chat_history_spill", c.SpillDir)
	require.EqualValues(t, 10<<30, c.SpillMaxBytes)
	require.EqualValues(t, 20<<20, c.AttachmentMaxBytes)
	require.Equal(t, 10*time.Second, c.AttachmentFetchTimeout)
	require.Equal(t, 10*time.Second, c.AttachmentUploadTimeout)
	require.Equal(t, "us-east-1", c.ObjectStore.Region)
}

func TestNewMetricsNilMeter(t *testing.T) {
	m, err := NewMetrics(nil)
	require.NoError(t, err)
	require.NotNil(t, m)
}
