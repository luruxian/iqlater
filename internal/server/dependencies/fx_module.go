package dependencies

import (
	"context"

	"github.com/zhenzou/executors"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.uber.org/fx"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/log"
	"github.com/looplj/axonhub/internal/server/db"
	"github.com/looplj/axonhub/llm/httpclient"
)

type NewHttpClientParams struct {
	fx.In

	DisableSSLVerify bool `name:"disable_ssl_verify"`
}

type finalStopParams struct {
	fx.In

	Lifecycle     fx.Lifecycle
	Client        *ent.Client
	MeterProvider *sdkmetric.MeterProvider `optional:"true"`
}

// registerFinalStop shuts down the meter provider and closes the ent client on stop. Module registers it before
// every other module, so on stop it runs after them: chat history Stop still has the database, and the spill and
// drop counts it records during Stop are still exported.
func registerFinalStop(p finalStopParams) {
	p.Lifecycle.Append(fx.Hook{
		OnStop: func(ctx context.Context) error {
			if p.MeterProvider != nil {
				if err := p.MeterProvider.Shutdown(ctx); err != nil {
					log.Error(context.Background(), "metrics shutdown error", log.Cause(err))
				}
			}

			if err := p.Client.Close(); err != nil {
				log.Error(context.Background(), "ent close error", log.Cause(err))
			}

			return nil
		},
	})
}

func NewHttpClient(params NewHttpClientParams) *httpclient.HttpClient {
	return httpclient.NewHttpClient(httpclient.WithInsecureSkipVerify(params.DisableSSLVerify))
}

var Module = fx.Module("dependencies",
	fx.Provide(log.New),
	fx.Provide(db.NewEntClient),
	fx.Provide(NewHttpClient),
	fx.Provide(NewExecutors),
	// Appended first so it runs last on stop, after chat history Stop.
	fx.Invoke(registerFinalStop),
	fx.Invoke(func(lc fx.Lifecycle, executor executors.ScheduledExecutor) {
		lc.Append(fx.Hook{
			OnStop: func(ctx context.Context) error {
				return executor.Shutdown(ctx)
			},
		})
	}),
)
