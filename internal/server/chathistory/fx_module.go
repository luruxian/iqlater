// 职责: 把履历服务注册到 FX：按配置构造 Service，随应用启动 worker、停止时写完或转溢出。
// 关联文件:
//   internal/server/chathistory/service.go
//   internal/server/server.go
//   conf/conf.go
//   internal/server/db/config.go
// 注意事项:
//   必须在 server.Run 里排在 api.Module 和 SetupRoutes 之前注册：FX 按注册的逆序执行 OnStop，
//   这样 HTTP 服务先停、不再有新请求，履历服务后停。

package chathistory

import (
	"context"

	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.uber.org/fx"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/internal/server/db"
)

type serviceParams struct {
	fx.In

	Config        Config
	DB            db.Config
	Client        *ent.Client
	System        *biz.SystemService
	MeterProvider *sdkmetric.MeterProvider `optional:"true"`
}

func newServiceFromFX(p serviceParams) (*Service, error) {
	var meter metric.Meter
	if p.MeterProvider != nil {
		meter = p.MeterProvider.Meter("axonhub")
	}

	return NewService(p.Config, p.Client, p.DB.Dialect, p.System, WithMeter(meter))
}

// Module provides *Service and ties it to the application lifecycle.
var Module = fx.Module("chat_history",
	fx.Provide(newServiceFromFX),
	fx.Invoke(func(lc fx.Lifecycle, svc *Service) {
		lc.Append(fx.Hook{
			OnStart: func(ctx context.Context) error { return svc.Start(ctx) },
			OnStop:  func(ctx context.Context) error { return svc.Stop(ctx) },
		})
	}),
)
