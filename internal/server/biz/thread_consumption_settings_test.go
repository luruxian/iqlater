// 职责: 验证高消耗设置的读取默认值、缺字段补齐、校验规则和生效窗口计算。
// 关联文件:
//   internal/server/biz/thread_consumption_settings.go
//   internal/server/biz/pg_test_helper_test.go
// 注意事项:
//   读写用例依赖 PostgreSQL 测试库，未设置 AXONHUB_TEST_PG_DSN 时会 SKIP。

package biz

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
)

func TestHighConsumptionSettings_DefaultsWhenMissing(t *testing.T) {
	client := newPGTestClient(t)
	svc := newPGTestSystemService(t, client)
	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), client))

	got, err := svc.HighConsumptionSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, DefaultHighConsumptionSettings, got)
}

func TestHighConsumptionSettings_PartialJSONFilledWithDefaults(t *testing.T) {
	client := newPGTestClient(t)
	svc := newPGTestSystemService(t, client)
	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), client))

	require.NoError(t, svc.setSystemValue(ctx, SystemKeyHighConsumptionSettings, `{"top_percent":10}`))

	got, err := svc.HighConsumptionSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, 10.0, got.TopPercent)
	require.Equal(t, 30, got.WindowDays)
	require.True(t, got.Enabled)
}

func TestHighConsumptionSettings_SetAndRetention(t *testing.T) {
	client := newPGTestClient(t)
	svc := newPGTestSystemService(t, client)
	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), client))

	require.Equal(t, 0, svc.UsageLogRetentionDays(ctx))

	require.NoError(t, svc.SetStoragePolicy(ctx, &StoragePolicy{
		CleanupOptions: []CleanupOption{{ResourceType: CleanupResourceUsageLogs, Enabled: true, CleanupDays: 14}},
	}))
	require.Equal(t, 14, svc.UsageLogRetentionDays(ctx))

	h := DefaultHighConsumptionSettings
	err := svc.SetHighConsumptionSettings(ctx, h)
	require.Error(t, err)
	require.Contains(t, err.Error(), "14")

	h.WindowDays = 14
	require.NoError(t, svc.SetHighConsumptionSettings(ctx, h))
	got, err := svc.HighConsumptionSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, h, got)
}

func TestHighConsumptionSettings_Validate(t *testing.T) {
	mod := func(f func(h *HighConsumptionSettings)) HighConsumptionSettings {
		h := DefaultHighConsumptionSettings
		f(&h)

		return h
	}

	tests := []struct {
		name      string
		h         HighConsumptionSettings
		retention int
		wantErr   string
		wantOK    bool
	}{
		{name: "default ok", h: DefaultHighConsumptionSettings, wantOK: true},
		{name: "top 0", h: mod(func(h *HighConsumptionSettings) { h.TopPercent = 0 })},
		{name: "top 50.1", h: mod(func(h *HighConsumptionSettings) { h.TopPercent = 50.1 })},
		{name: "top 50", h: mod(func(h *HighConsumptionSettings) { h.TopPercent = 50 }), wantOK: true},
		{name: "window 0", h: mod(func(h *HighConsumptionSettings) { h.WindowDays = 0 })},
		{name: "window 366", h: mod(func(h *HighConsumptionSettings) { h.WindowDays = 366 })},
		{name: "min turns 0", h: mod(func(h *HighConsumptionSettings) { h.MinTurns = 0 })},
		{name: "min turns 1000", h: mod(func(h *HighConsumptionSettings) { h.MinTurns = 1000 }), wantOK: true},
		{name: "min turns 1001", h: mod(func(h *HighConsumptionSettings) { h.MinTurns = 1001 })},
		{name: "min sample 10000", h: mod(func(h *HighConsumptionSettings) { h.MinSampleSize = 10000 }), wantOK: true},
		{name: "min sample 10001", h: mod(func(h *HighConsumptionSettings) { h.MinSampleSize = 10001 })},
		{name: "min sample 0", h: mod(func(h *HighConsumptionSettings) { h.MinSampleSize = 0 })},
		{name: "cost negative", h: mod(func(h *HighConsumptionSettings) { h.MinCostPerTurn = -1 })},
		{name: "tokens negative", h: mod(func(h *HighConsumptionSettings) { h.MinTokensPerTurn = -1 })},
		{name: "window over retention", h: DefaultHighConsumptionSettings, retention: 14, wantErr: "14"},
		{name: "retention 0 allows 365", h: mod(func(h *HighConsumptionSettings) { h.WindowDays = 365 }), wantOK: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.h.Validate(tt.retention)
			if tt.wantOK {
				require.NoError(t, err)
				return
			}

			require.Error(t, err)

			if tt.wantErr != "" {
				require.Contains(t, err.Error(), tt.wantErr)
			}
		})
	}
}

func TestEffectiveWindow_ClippedByRetention(t *testing.T) {
	h := DefaultHighConsumptionSettings

	days, clipped := EffectiveWindowDays(h, 0)
	require.Equal(t, 30, days)
	require.False(t, clipped)

	days, clipped = EffectiveWindowDays(h, 60)
	require.Equal(t, 30, days)
	require.False(t, clipped)

	days, clipped = EffectiveWindowDays(h, 14)
	require.Equal(t, 14, days)
	require.True(t, clipped)
}
