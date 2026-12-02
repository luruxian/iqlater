// 职责: 验证履历 FX 模块能从应用依赖构造 Service，并随生命周期启动和停止。
// 关联文件:
//   internal/server/chathistory/fx_module.go
//   internal/server/chathistory/service.go

package chathistory

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/internal/server/db"
)

func TestModuleProvidesServiceAndRunsLifecycle(t *testing.T) {
	var svc *Service

	app := fxtest.New(t,
		fx.Supply(DefaultConfig(), db.Config{Dialect: "sqlite3"}),
		fx.Provide(func() *ent.Client { return nil }, func() *biz.SystemService { return nil }),
		Module,
		fx.Populate(&svc),
	)

	require.NoError(t, app.Start(context.Background()))
	require.NotNil(t, svc)
	require.False(t, svc.Enabled(), "SQLite disables chat history")
	require.NoError(t, app.Stop(context.Background()))
}
