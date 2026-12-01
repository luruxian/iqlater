// 职责: 从进程级的已启用防护规则缓存里只取当前公司的规则。
// 关联文件:
//   internal/server/biz/prompt_protection_rule.go
//   internal/server/biz/prompt_protection_request.go
//   internal/contexts/company.go
// 遵循的 Rules:
//   .agents/rules/biz-services.md
// 注意事项:
//   缓存按 host 读取加载，包含所有公司的规则；不过滤会让别家公司的规则拦截或改写本公司请求。
//   上下文没有当前公司时（后台任务）返回全部规则，与公司拦截器的行为一致。

package biz

import (
	"context"

	"github.com/samber/lo"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
)

func rulesOfCurrentCompany(ctx context.Context, rules []*ent.PromptProtectionRule) []*ent.PromptProtectionRule {
	companyID, ok := contexts.GetCompanyID(ctx)
	if !ok {
		return rules
	}

	return lo.Filter(rules, func(r *ent.PromptProtectionRule, _ int) bool { return r.CompanyID == companyID })
}
