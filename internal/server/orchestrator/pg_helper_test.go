// 职责: 为 orchestrator 包测试提供独立 PostgreSQL schema 上的 ent 客户端和带公司的测试上下文。
// 关联文件:
//   internal/server/biz/pg_test_helper_test.go
//   internal/server/orchestrator/channel_help_test.go
// 注意事项:
//   连接由 internal/pkg/pgtest 提供：未设置 AXONHUB_TEST_PG_DSN 时连本机 iqlater_chat_test，连不上直接失败。
//   新测试一律用这里的 PG 客户端，不得再用 setupTest 的 SQLite。

package orchestrator

import (
	"context"
	"testing"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/pkg/pgtest"
)

// newPGClient returns a client on a fresh PostgreSQL schema and skips the test when no DSN is configured.
func newPGClient(t *testing.T) *ent.Client {
	t.Helper()

	return pgtest.NewClient(t)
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
