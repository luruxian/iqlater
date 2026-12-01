// 职责: 让仪表盘缓存和原生 SQL 聚合只覆盖当前公司：缓存键带公司，原生查询带公司过滤条件。
// 关联文件:
//   internal/server/gql/dashboard_cache.go
//   internal/server/gql/dashboard.resolvers.go
//   internal/server/gql/dashboard_helpers.go
//   internal/server/gql/qb/company_scope.go
// 注意事项:
//   缓存是进程级的，键里没有公司时，先查询的公司的合计会被后查询的公司读到。
//   原生 SQL 不经过 Ent 公司拦截器，必须用 dashboardSQLScope 显式加公司条件。
//   上下文没有当前公司时（平台后台任务）不加过滤，与公司拦截器的行为一致。

package gql

import (
	"context"
	"fmt"
	"time"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/server/gql/qb"
)

// dashboardCompanyKey prefixes a dashboard cache key with the current company.
func dashboardCompanyKey(ctx context.Context, key string) string {
	if companyID, ok := contexts.GetCompanyID(ctx); ok {
		return fmt.Sprintf("company:%d:%s", companyID, key)
	}

	return "company:none:" + key
}

// dashboardSQLScope returns the raw-SQL company filter for the current company.
func dashboardSQLScope(ctx context.Context) []qb.ScopeOption {
	if companyID, ok := contexts.GetCompanyID(ctx); ok {
		return []qb.ScopeOption{qb.WithCompany(companyID)}
	}

	return nil
}

type allTimeTokenStatsEntry struct {
	stats *TokenStats
	time  time.Time
}

// allTimeTokenStats holds the all-time totals per company key; guarded by allTimeCacheMu.
var allTimeTokenStats = map[string]allTimeTokenStatsEntry{}

func allTimeTokenStatsKey(ctx context.Context) string {
	return dashboardCompanyKey(ctx, "allTimeTokenStats")
}

func loadAllTimeTokenStats(key string) (*TokenStats, time.Time, bool) {
	allTimeCacheMu.RLock()
	defer allTimeCacheMu.RUnlock()

	entry, ok := allTimeTokenStats[key]
	if !ok || entry.stats == nil {
		return nil, time.Time{}, false
	}

	return entry.stats, entry.time, true
}

func storeAllTimeTokenStats(key string, stats *TokenStats, at time.Time) {
	allTimeCacheMu.Lock()
	defer allTimeCacheMu.Unlock()

	allTimeTokenStats[key] = allTimeTokenStatsEntry{stats: stats, time: at}
}

func clearAllTimeTokenStats() {
	allTimeCacheMu.Lock()
	allTimeTokenStats = map[string]allTimeTokenStatsEntry{}
	allTimeCacheMu.Unlock()
}
