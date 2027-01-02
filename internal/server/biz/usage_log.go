package biz

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/samber/lo"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/usagelog"
	"github.com/looplj/axonhub/internal/log"
	"github.com/looplj/axonhub/internal/metrics"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/xtime"
	"github.com/looplj/axonhub/llm"
)

// UsageLogService handles usage log operations.
type UsageLogService struct {
	*AbstractService

	SystemService  *SystemService
	ChannelService *ChannelService

	// OnUsageLogCreated is called after a usage log is successfully created.
	// Used to invalidate caches that depend on usage log data.
	OnUsageLogCreated func()
}

func (s *UsageLogService) computeUsageCost(ctx context.Context, channelID int, modelID string, usage *llm.Usage) ([]objects.CostItem, *float64, string) {
	if usage == nil {
		return nil, nil, ""
	}

	ch := s.ChannelService.GetEnabledChannel(channelID)
	if ch == nil {
		// The channel may have been disabled after this request was routed to it; the call still costs money.
		ch = s.ChannelService.loadChannelForBilling(ctx, channelID)
	}

	if ch == nil {
		log.Warn(ctx, "channel not found for cost calculation",
			log.Int("channel_id", channelID),
			log.String("model_id", modelID),
		)

		return nil, nil, ""
	}

	if log.DebugEnabled(ctx) {
		log.Debug(ctx, "checking cached model price",
			log.Int("channel_id", channelID),
			log.String("model_id", modelID),
			log.Int("cached_price_count", len(ch.cachedModelPrices)),
		)
	}

	if modelPrice, ok := ch.cachedModelPrices[modelID]; ok {
		items, total := ComputeUsageCost(usage, modelPrice.Price, time.Now())

		totalCost := total.InexactFloat64()
		if log.DebugEnabled(ctx) {
			log.Debug(ctx, "computed usage cost from cache",
				log.Int("channel_id", channelID),
				log.String("model_id", modelID),
				log.Float64("total_cost", totalCost),
				log.Int64("total_tokens", usage.TotalTokens),
				log.String("price_reference_id", modelPrice.ReferenceID),
			)
		}

		return items, lo.ToPtr(totalCost), modelPrice.ReferenceID
	}

	// Fallback: the channel has no explicit price for this model, so bill with
	// the model library price configured under the Models menu. This keeps cost
	// working when auto-configuration could not snapshot the price, for example
	// when the model library price was added after the channel was created.
	// Bill against the routed channel's company library, not whatever company ctx carries.
	if ch.CompanyID == nil {
		return nil, nil, ""
	}

	if price, ok := s.ChannelService.resolveModelLibraryPriceForCompany(ctx, *ch.CompanyID, modelID); ok {
		items, total := ComputeUsageCost(usage, *price, time.Now())
		totalCost := total.InexactFloat64()

		if log.DebugEnabled(ctx) {
			log.Debug(ctx, "computed usage cost from model library fallback",
				log.Int("channel_id", channelID),
				log.String("model_id", modelID),
				log.Float64("total_cost", totalCost),
				log.Int64("total_tokens", usage.TotalTokens),
			)
		}

		return items, lo.ToPtr(totalCost), modelLibraryPriceReferenceID(modelID)
	}

	return nil, nil, ""
}

// InjectUsageCost writes AxonHub-calculated cost onto usage when a matching
// channel model price is cached, falling back to the model library price when
// the channel has no explicit price. usage is left unchanged when it is nil.
// When no matching price is available, usage.Cost is set to nil.
func (s *UsageLogService) InjectUsageCost(ctx context.Context, channelID int, modelID string, usage *llm.Usage) {
	if usage == nil {
		return
	}

	_, totalCost, _ := s.computeUsageCost(ctx, channelID, modelID, usage)
	usage.Cost = totalCost
}

// NewUsageLogService creates a new UsageLogService.
func NewUsageLogService(ent *ent.Client, systemService *SystemService, channelService *ChannelService) *UsageLogService {
	return &UsageLogService{
		AbstractService: &AbstractService{
			db: ent,
		},
		SystemService:  systemService,
		ChannelService: channelService,
	}
}

// CreateUsageLogParams represents the parameters for creating a usage log.
type CreateUsageLogParams struct {
	RequestID     int
	ProjectID     int
	ChannelID     int
	ActualModelID string // The channel actual model ID, not the request model ID.
	Usage         *llm.Usage
	Source        usagelog.Source
	Format        string
	APIKeyID      *int
	// UserID is the member the usage is attributed to; it defaults to the context API key's creator.
	UserID *int
}

// CreateUsageLog creates a new usage log record from LLM response usage data.
func (s *UsageLogService) CreateUsageLog(ctx context.Context, params CreateUsageLogParams) (*ent.UsageLog, error) {
	if params.Usage == nil {
		return nil, nil // No usage data to log
	}

	client := s.entFromContext(ctx)

	// saveUsageLog recognizes an already stored row by this exact time; PostgreSQL keeps microseconds.
	mut := client.UsageLog.Create().
		SetCreatedAt(xtime.UTCNow().Truncate(time.Microsecond)).
		SetRequestID(params.RequestID).
		SetProjectID(params.ProjectID).
		SetModelID(params.ActualModelID).
		SetChannelID(params.ChannelID).
		SetPromptTokens(params.Usage.PromptTokens).
		SetCompletionTokens(params.Usage.CompletionTokens).
		SetTotalTokens(params.Usage.TotalTokens).
		SetSource(params.Source).
		SetFormat(params.Format)

	if params.APIKeyID != nil {
		mut = mut.SetAPIKeyID(*params.APIKeyID)
	} else if ctxAPIKey, ok := contexts.GetAPIKey(ctx); ok && ctxAPIKey != nil {
		mut = mut.SetAPIKeyID(ctxAPIKey.ID)
	}

	if params.UserID != nil {
		mut = mut.SetUserID(*params.UserID)
	} else if ctxAPIKey, ok := contexts.GetAPIKey(ctx); ok && ctxAPIKey != nil && ctxAPIKey.UserID != 0 {
		mut = mut.SetUserID(ctxAPIKey.UserID)
	}

	// Set prompt tokens details if available
	if params.Usage.PromptTokensDetails != nil {
		mut = mut.
			SetPromptAudioTokens(params.Usage.PromptTokensDetails.AudioTokens).
			SetPromptCachedTokens(params.Usage.PromptTokensDetails.CachedTokens).
			SetPromptWriteCachedTokens(params.Usage.PromptTokensDetails.WriteCachedTokens).
			SetPromptWriteCachedTokens5m(params.Usage.PromptTokensDetails.WriteCached5MinTokens).
			SetPromptWriteCachedTokens1h(params.Usage.PromptTokensDetails.WriteCached1HourTokens)
	}

	// Set completion tokens details if available
	if params.Usage.CompletionTokensDetails != nil {
		mut = mut.
			SetCompletionAudioTokens(params.Usage.CompletionTokensDetails.AudioTokens).
			SetCompletionReasoningTokens(params.Usage.CompletionTokensDetails.ReasoningTokens).
			SetCompletionAcceptedPredictionTokens(params.Usage.CompletionTokensDetails.AcceptedPredictionTokens).
			SetCompletionRejectedPredictionTokens(params.Usage.CompletionTokensDetails.RejectedPredictionTokens)
	}

	// Calculate cost if price is configured
	var (
		totalCost        *float64
		costItems        []objects.CostItem
		priceReferenceID string
	)

	costItems, totalCost, priceReferenceID = s.computeUsageCost(ctx, params.ChannelID, params.ActualModelID, params.Usage)

	mut = mut.
		SetNillableTotalCost(totalCost).
		SetCostItems(costItems)

	if priceReferenceID != "" {
		mut = mut.SetCostPriceReferenceID(priceReferenceID)
	}

	usageLog, err := s.saveUsageLog(ctx, client, mut, params)
	if err != nil {
		return nil, fmt.Errorf("failed to create usage log: %w", err)
	}

	if log.DebugEnabled(ctx) {
		log.Debug(ctx, "Created usage log",
			log.Int("usage_log_id", usageLog.ID),
			log.Int("request_id", params.RequestID),
			log.String("model_id", params.ActualModelID),
			log.Int64("total_tokens", params.Usage.TotalTokens),
		)
	}

	if s.OnUsageLogCreated != nil {
		s.OnUsageLogCreated()
	}

	return usageLog, nil
}

// usageLogRetryDelays are the waits before the second and third attempt to store a usage log.
var usageLogRetryDelays = []time.Duration{100 * time.Millisecond, 300 * time.Millisecond}

// saveUsageLog stores the row and retries transient failures, because a lost row understates spend and budgets.
// A write can be stored although its reply was lost, so each retry first looks for the row.
func (s *UsageLogService) saveUsageLog(ctx context.Context, client *ent.Client, mut *ent.UsageLogCreate, params CreateUsageLogParams) (*ent.UsageLog, error) {
	createdAt, _ := mut.Mutation().CreatedAt()

	usageLog, err := mut.Save(ctx)
	for _, delay := range usageLogRetryDelays {
		// A failed statement aborts the surrounding transaction, so retrying inside one cannot succeed.
		if err == nil || ent.IsConstraintError(err) || ent.IsValidationError(err) || ent.TxFromContext(ctx) != nil {
			return usageLog, err
		}

		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(delay):
		}

		stored, lookupErr := authz.RunAsHost(ctx, client, "usage-log-retry", func(hostCtx context.Context) (*ent.UsageLog, error) {
			return client.UsageLog.Query().
				Where(
					usagelog.RequestIDEQ(params.RequestID),
					usagelog.ModelIDEQ(params.ActualModelID),
					usagelog.CreatedAtEQ(createdAt),
				).
				First(hostCtx)
		})
		if lookupErr == nil {
			return stored, nil
		}

		if !ent.IsNotFound(lookupErr) {
			// Inserting without knowing could count the call twice.
			continue
		}

		usageLog, err = mut.Save(ctx)
	}

	return usageLog, err
}

// UsageLogFailureFields returns what is needed to restore a usage log that could not be stored.
func UsageLogFailureFields(request *ent.Request, requestExec *ent.RequestExecution, usage *llm.Usage) []log.Field {
	fields := []log.Field{log.Any("usage", usage)}
	if request != nil {
		fields = append(fields,
			log.Int("request_row_id", request.ID),
			log.Int("project_id", request.ProjectID),
			log.Int("api_key_id", request.APIKeyID),
			log.Int("user_id", lo.FromPtr(request.UserID)),
			log.String("source", string(request.Source)),
			log.String("api_format", request.Format),
		)
	}

	if requestExec != nil {
		fields = append(fields,
			log.Int("execution_id", requestExec.ID),
			log.Int("channel_id", requestExec.ChannelID),
			log.String("model", requestExec.ModelID),
		)
	}

	return fields
}

// CreateUsageLogFromRequest creates a usage log from request and response data.
func (s *UsageLogService) CreateUsageLogFromRequest(
	ctx context.Context,
	request *ent.Request,
	requestExec *ent.RequestExecution,
	usage *llm.Usage,
) (*ent.UsageLog, error) {
	if request == nil || usage == nil {
		return nil, nil
	}

	s.recordChatTokens(ctx, requestExec, usage)

	return s.CreateUsageLog(ctx, CreateUsageLogParams{
		RequestID:     request.ID,
		ProjectID:     request.ProjectID,
		ChannelID:     requestExec.ChannelID,
		ActualModelID: requestExec.ModelID,
		Usage:         usage,
		Source:        usagelog.Source(request.Source),
		Format:        request.Format,
		APIKeyID:      lo.ToPtr(request.APIKeyID),
		UserID:        request.UserID,
	})
}

// recordChatTokens reports the token usage of a chat request to the metrics
// registry. Channel name resolution is best-effort: it must never block usage
// log creation.
func (s *UsageLogService) recordChatTokens(ctx context.Context, requestExec *ent.RequestExecution, usage *llm.Usage) {
	if !metrics.Enabled() || requestExec == nil || usage == nil || usage.TotalTokens <= 0 {
		return
	}

	channelID := ""
	channelName := ""

	if requestExec.ChannelID != 0 {
		channelID = strconv.Itoa(requestExec.ChannelID)

		// The enabled-channel cache covers the common case without a database
		// round trip; a missing entry (e.g. disabled or deleted channel) only
		// degrades the label.
		if channel := s.ChannelService.GetEnabledChannel(requestExec.ChannelID); channel != nil {
			channelName = channel.Name
		}
	}

	metrics.Metrics.RecordChatTokens(ctx, channelID, channelName, usage.TotalTokens)
}
