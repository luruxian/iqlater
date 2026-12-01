// 职责: 为原生吞吐量 / 性能统计 SQL 提供按公司过滤的可选片段。
// 关联文件:
//   internal/server/gql/qb/throughput.go
//   internal/server/gql/qb/throughput_daily.go
//   internal/server/gql/dashboard_company.go
// 注意事项:
//   原生 SQL 不经过 Ent 公司拦截器。执行记录按渠道归属公司：路由从不跨公司，
//   所以 request_executions.channel_id 所属公司就是这条记录的公司（含已软删除的渠道）。
//   公司 ID 是服务端上下文里的整数，直接写成字面量，不占用占位符，三种方言的占位符编号都不受影响。
//   按模型统计时 models 只能连本公司的行，否则两家公司同名模型会让每行重复计数。

package qb

import "fmt"

// ScopeOption narrows a raw statistics query.
type ScopeOption func(*scopeConfig)

type scopeConfig struct {
	companyID  int
	hasCompany bool
}

// WithCompany limits the query to request executions on channels owned by companyID.
func WithCompany(companyID int) ScopeOption {
	return func(c *scopeConfig) {
		c.companyID = companyID
		c.hasCompany = true
	}
}

func resolveScope(opts []ScopeOption) scopeConfig {
	var c scopeConfig
	for _, opt := range opts {
		opt(&c)
	}

	return c
}

// companyChannelJoin restricts the execution alias to channels of the company.
func (c scopeConfig) companyChannelJoin(execAlias string) string {
	if !c.hasCompany {
		return ""
	}

	return fmt.Sprintf("JOIN channels scope_channels ON %s.channel_id = scope_channels.id AND scope_channels.company_id = %d", execAlias, c.companyID)
}

// scopedThroughputConfig returns config with the company restrictions applied.
func (c scopeConfig) scopedThroughputConfig(queryType ThroughputQueryType, config QueryFragmentConfig) QueryFragmentConfig {
	if !c.hasCompany {
		return config
	}

	if queryType == ThroughputQueryByModel {
		config.JoinClause = fmt.Sprintf("JOIN requests r ON se.request_id = r.id\nLEFT JOIN models m ON r.model_id = m.model_id AND m.company_id = %d", c.companyID)
	}

	config.JoinClause += "\n" + c.companyChannelJoin("se")

	return config
}
