// 职责: 为 middleware 包测试提供独立 PostgreSQL schema 上的 ent 客户端和 TraceService。
// 关联文件:
//   internal/server/biz/pg_test_helper_test.go
//   internal/server/middleware/trace_test.go
// 注意事项:
//   连接由 internal/pkg/pgtest 提供：未设置 AXONHUB_TEST_PG_DSN 时连本机 iqlater_chat_test，连不上直接失败。
//   新测试一律用这里的 PG 客户端，不得再用 setupTestTraceMiddleware 的 SQLite。

package middleware

import (
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/pkg/pgtest"
	"github.com/looplj/axonhub/internal/pkg/xcache"
	"github.com/looplj/axonhub/internal/server/biz"
)

// newPGClient returns a client on a fresh PostgreSQL schema and skips the test when no DSN is configured.
func newPGClient(t *testing.T) *ent.Client {
	t.Helper()

	return pgtest.NewClient(t)
}

// setupPGTraceMiddleware wires the same services as setupTestTraceMiddleware on a PostgreSQL client.
func setupPGTraceMiddleware(t *testing.T) (*gin.Engine, *ent.Client, *biz.TraceService) {
	t.Helper()

	gin.SetMode(gin.TestMode)

	client := newPGClient(t)

	systemService := biz.NewSystemService(biz.SystemServiceParams{
		CacheConfig: xcache.Config{},
		Ent:         client,
	})
	dataStorageService := biz.NewDataStorageService(biz.DataStorageServiceParams{
		Client:        client,
		SystemService: systemService,
		CacheConfig:   xcache.Config{},
	})
	channelService := biz.NewChannelServiceForTest(client)
	usageLogService := biz.NewUsageLogService(client, systemService, channelService)
	traceService := biz.NewTraceService(biz.TraceServiceParams{
		RequestService: biz.NewRequestService(client, systemService.CacheConfig, systemService, usageLogService, dataStorageService, biz.NewLiveStreamRegistry()),
		Ent:            client,
	})

	return gin.New(), client, traceService
}
