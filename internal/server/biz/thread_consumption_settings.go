// 职责: 定义高消耗会话设置的存取、校验，以及受用量记录保留天数限制的生效窗口。
// 关联文件:
//   internal/server/biz/system.go
//   internal/server/biz/thread_consumption_settings_test.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/cache-compat.md
// 注意事项:
//   读取时先放入默认值再 Unmarshal，旧 JSON 缺字段会用默认值补齐，新增字段保持向后兼容。
//   retentionDays == 0 表示用量记录不清理，此时窗口不受保留天数限制。

package biz

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/looplj/axonhub/internal/ent"
)

// SystemKeyHighConsumptionSettings stores the JSON-encoded HighConsumptionSettings.
const SystemKeyHighConsumptionSettings = "high_consumption_settings"

const (
	highConsumptionMaxTopPercent    = 50
	highConsumptionMaxWindowDays    = 365
	highConsumptionMaxMinTurns      = 1000
	highConsumptionMaxMinSampleSize = 10000
)

// HighConsumptionSettings configures how high-consumption threads are marked.
type HighConsumptionSettings struct {
	Enabled          bool    `json:"enabled"`
	TopPercent       float64 `json:"top_percent"`
	WindowDays       int     `json:"window_days"`
	MinTurns         int     `json:"min_turns"`
	MinSampleSize    int     `json:"min_sample_size"`
	MinCostPerTurn   float64 `json:"min_cost_per_turn"`
	MinTokensPerTurn float64 `json:"min_tokens_per_turn"`
}

// DefaultHighConsumptionSettings is used when nothing is stored or fields are missing.
var DefaultHighConsumptionSettings = HighConsumptionSettings{
	Enabled:          true,
	TopPercent:       5,
	WindowDays:       30,
	MinTurns:         3,
	MinSampleSize:    20,
	MinCostPerTurn:   1.0,
	MinTokensPerTurn: 250000,
}

// Validate checks the settings. retentionDays == 0 means usage logs are never cleaned up.
func (h HighConsumptionSettings) Validate(retentionDays int) error {
	if h.TopPercent <= 0 || h.TopPercent > highConsumptionMaxTopPercent {
		return fmt.Errorf("top_percent must be greater than 0 and at most %d", highConsumptionMaxTopPercent)
	}

	if h.WindowDays < 1 || h.WindowDays > highConsumptionMaxWindowDays {
		return fmt.Errorf("window_days must be between 1 and %d", highConsumptionMaxWindowDays)
	}

	if h.MinTurns < 1 || h.MinTurns > highConsumptionMaxMinTurns {
		return fmt.Errorf("min_turns must be between 1 and %d", highConsumptionMaxMinTurns)
	}

	if h.MinSampleSize < 1 || h.MinSampleSize > highConsumptionMaxMinSampleSize {
		return fmt.Errorf("min_sample_size must be between 1 and %d", highConsumptionMaxMinSampleSize)
	}

	if h.MinCostPerTurn < 0 {
		return fmt.Errorf("min_cost_per_turn must not be negative")
	}

	if h.MinTokensPerTurn < 0 {
		return fmt.Errorf("min_tokens_per_turn must not be negative")
	}

	if retentionDays > 0 && h.WindowDays > retentionDays {
		return fmt.Errorf("window_days (%d) must not exceed the usage log retention of %d days", h.WindowDays, retentionDays)
	}

	return nil
}

// EffectiveWindowDays clips the window to the usage log retention; clipped reports whether it was shortened.
func EffectiveWindowDays(h HighConsumptionSettings, retentionDays int) (days int, clipped bool) {
	if retentionDays > 0 && h.WindowDays > retentionDays {
		return retentionDays, true
	}

	return h.WindowDays, false
}

// UsageLogRetentionDays returns the enabled usage log cleanup days, or 0 when usage logs are kept forever.
func (s *SystemService) UsageLogRetentionDays(ctx context.Context) int {
	policy := s.StoragePolicyOrDefault(ctx)
	if policy == nil {
		return 0
	}

	for _, opt := range policy.CleanupOptions {
		if opt.ResourceType == CleanupResourceUsageLogs && opt.Enabled {
			return opt.CleanupDays
		}
	}

	return 0
}

// HighConsumptionSettings returns the stored settings, with defaults for a missing key or missing fields.
func (s *SystemService) HighConsumptionSettings(ctx context.Context) (HighConsumptionSettings, error) {
	value, err := s.getSystemValue(ctx, SystemKeyHighConsumptionSettings)
	if err != nil {
		if ent.IsNotFound(err) {
			return DefaultHighConsumptionSettings, nil
		}

		return HighConsumptionSettings{}, fmt.Errorf("failed to get high consumption settings: %w", err)
	}

	settings := DefaultHighConsumptionSettings
	if err := json.Unmarshal([]byte(value), &settings); err != nil {
		return HighConsumptionSettings{}, fmt.Errorf("failed to unmarshal high consumption settings: %w", err)
	}

	return settings, nil
}

// SetHighConsumptionSettings validates against the current retention days and stores the settings.
func (s *SystemService) SetHighConsumptionSettings(ctx context.Context, h HighConsumptionSettings) error {
	if err := h.Validate(s.UsageLogRetentionDays(ctx)); err != nil {
		return err
	}

	jsonBytes, err := json.Marshal(h)
	if err != nil {
		return fmt.Errorf("failed to marshal high consumption settings: %w", err)
	}

	return s.setSystemValue(ctx, SystemKeyHighConsumptionSettings, string(jsonBytes))
}
