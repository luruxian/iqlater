package orchestrator

import (
	"github.com/looplj/axonhub/internal/server/biz"
	"go.uber.org/fx"
)

var Module = fx.Module("orchestrator",
	fx.Provide(NewDefaultSelector),
	fx.Provide(NewCandidateSelectorDiagnostics),
	fx.Provide(NewChannelLimiterManager),
	fx.Provide(func(svc *biz.ProviderQuotaService) ProviderQuotaStatusProvider { return svc }),
	fx.Provide(NewAIAdvisorCaller),
	fx.Invoke(func(svc *biz.RoundInsightService, caller *AIAdvisorCaller) { svc.SetAIAdvisorCaller(caller) }),
)
