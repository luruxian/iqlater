// 职责: 返回当前部门的高消耗判定规则（生效窗口、最低线、本部门阈值），供前端展示"为什么被标记"。
// 关联文件:
//   internal/server/biz/thread_consumption_judge.go
//   internal/server/biz/thread_consumption_settings.go
//   internal/server/biz/api_key_limits.go
//   internal/server/biz/company_guard.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md
// 注意事项:
//   阈值缓存在功能关闭时也会被 JudgeAll 置为 ready（内容为空），所以必须先看 settings.Enabled。
//   部门不在缓存里（有 ready 但没有记录）按样本不足处理。
//   读取权限：部门成员、部门负责人、公司管理员或持有全局 read_requests 的用户。

package biz

import (
	"context"
	"fmt"

	"github.com/samber/lo"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
	"github.com/looplj/axonhub/internal/scopes"
)

// ThreadConsumptionRule is the high-consumption rule that applies to one department.
type ThreadConsumptionRule struct {
	Enabled                bool
	WindowDays             int
	WindowClipped          bool
	TopPercent             float64
	MinTurns               int
	MinCostPerTurn         float64
	MinTokensPerTurn       float64
	ThresholdsReady        bool
	InsufficientSample     bool
	SampleSize             int
	CostPerTurnThreshold   *float64
	TokensPerTurnThreshold *float64
}

// CurrentRule returns the rule and the department's cached thresholds for a project the caller may see.
func (s *ThreadConsumptionService) CurrentRule(ctx context.Context, projectID int) (*ThreadConsumptionRule, error) {
	if err := authz.RequireDirectUser(ctx); err != nil {
		return nil, xerrors.ForbiddenError("permission denied: a signed-in user is required")
	}

	if err := requireProjectInCurrentCompany(ctx, s.client, projectID); err != nil {
		return nil, err
	}

	caller, err := loadCallerWithMemberships(ctx, s.client)
	if err != nil {
		return nil, err
	}

	isMember := lo.ContainsBy(caller.Edges.ProjectUsers, func(m *ent.UserProject) bool {
		return m.ProjectID == projectID
	})
	if !isMember && !ownsProject(caller, projectID) && !scopes.UserHasScope(ctx, scopes.ScopeReadRequests) {
		return nil, xerrors.ForbiddenError("permission denied: not a member of this department")
	}

	h, err := s.system.HighConsumptionSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to load high consumption settings: %w", err)
	}

	days, clipped := EffectiveWindowDays(h, s.system.UsageLogRetentionDays(ctx))

	rule := &ThreadConsumptionRule{
		Enabled:          h.Enabled,
		WindowDays:       days,
		WindowClipped:    clipped,
		TopPercent:       h.TopPercent,
		MinTurns:         h.MinTurns,
		MinCostPerTurn:   h.MinCostPerTurn,
		MinTokensPerTurn: h.MinTokensPerTurn,
	}

	if !h.Enabled || !s.ThresholdsReady() {
		return rule, nil
	}

	rule.ThresholdsReady = true

	th, ok := s.Threshold(projectID)
	if !ok {
		rule.InsufficientSample = true
		return rule, nil
	}

	rule.SampleSize = th.SampleSize
	rule.InsufficientSample = th.InsufficientSample
	rule.CostPerTurnThreshold = th.CostPerTurn
	rule.TokensPerTurnThreshold = th.TokensPerTurn

	return rule, nil
}
