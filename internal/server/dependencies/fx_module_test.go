// 职责: 验证数据库关闭和指标导出器关闭排在后注册的钩子（如聊天履历 Stop）之后执行。
// 关联文件:
//   internal/server/dependencies/fx_module.go
//   internal/server/chathistory/fx_module.go

package dependencies

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent/enttest"
)

func TestFinalStopRunsAfterLaterHooks(t *testing.T) {
	client := enttest.NewEntClient(t, "sqlite3", "file:deps?mode=memory&_fk=0")
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewManualReader()))

	var (
		dbOpenAtLaterStop     bool
		metricsUpAtLaterStop  bool
		providerShutdownAtEnd bool
		dbClosedAtEnd         bool
	)

	app := fxtest.New(t,
		fx.Supply(client, provider),
		fx.Invoke(registerFinalStop),
		// Registered after, like chathistory.Module, so it stops first.
		fx.Invoke(func(lc fx.Lifecycle) {
			lc.Append(fx.Hook{OnStop: func(ctx context.Context) error {
				dbOpenAtLaterStop = client.Project.Query().CountX(authz.WithTestBypass(ctx)) >= 0
				metricsUpAtLaterStop = provider.ForceFlush(ctx) == nil
				return nil
			}})
		}),
	)
	app.RequireStart()
	app.RequireStop()

	providerShutdownAtEnd = provider.Shutdown(context.Background()) != nil // second Shutdown fails
	_, err := client.Project.Query().Count(authz.WithTestBypass(context.Background()))
	dbClosedAtEnd = err != nil

	require.True(t, dbOpenAtLaterStop)
	require.True(t, metricsUpAtLaterStop)
	require.True(t, providerShutdownAtEnd, "the meter provider is shut down")
	require.True(t, dbClosedAtEnd, "the ent client is closed")
}

func TestFinalStopWithoutMeterProvider(t *testing.T) {
	client := enttest.NewEntClient(t, "sqlite3", "file:deps2?mode=memory&_fk=0")

	app := fxtest.New(t,
		fx.Supply(client),
		fx.Invoke(registerFinalStop),
	)
	app.RequireStart()
	app.RequireStop()

	_, err := client.Project.Query().Count(authz.WithTestBypass(context.Background()))
	require.Error(t, err)
}
