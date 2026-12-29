// 职责: 验证 Token 诊断费用只统计本公司的诊断用量，并按系统时区划分日期。
// 关联文件:
//   internal/server/biz/ai_advisor_cost.go
//   internal/server/biz/ai_advisor_channels_test.go

package biz

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/usagelog"
	"github.com/looplj/axonhub/internal/objects"
)

func TestAdvisorCosts(t *testing.T) {
	f := newAdvisorPG(t)
	loc := time.FixedZone("UTC+8", 8*3600)
	now := time.Date(2026, 12, 29, 3, 0, 0, 0, loc) // still the 28th in UTC
	midnight := time.Date(2026, 12, 29, 0, 0, 0, 0, loc)

	add := func(company int, source usagelog.Source, at time.Time, cost *float64) {
		ctx := f.seed[company]

		ch := f.client.Channel.Query().FirstX(ctx)
		req := f.client.Request.Create().SetProjectID(0).SetChannelID(ch.ID).SetModelID("m").SetSource(request.Source(source)).
			SetRequestBody(objects.JSONRawMessage(`{}`)).SetStatus(request.StatusCompleted).SaveX(ctx)
		f.client.UsageLog.Create().SetRequestID(req.ID).SetProjectID(0).SetChannelID(ch.ID).SetModelID("m").
			SetSource(source).SetCreatedAt(at).SetNillableTotalCost(cost).SaveX(ctx)
	}

	f.addChannel(1, "one", channel.StatusEnabled, nil, "m")
	f.addChannel(2, "two", channel.StatusEnabled, nil, "m")

	add(1, usagelog.SourceAiAdvisor, midnight, ptr(1.0))
	add(1, usagelog.SourceAiAdvisor, now, nil)
	add(1, usagelog.SourceAiAdvisor, midnight.Add(-time.Second), ptr(2.0))
	add(1, usagelog.SourceAiAdvisor, midnight.AddDate(0, 0, -29), ptr(4.0))
	add(1, usagelog.SourceAiAdvisor, midnight.AddDate(0, 0, -29).Add(-time.Second), ptr(8.0))
	add(1, usagelog.SourceTest, now, ptr(16.0))
	add(2, usagelog.SourceAiAdvisor, now, ptr(32.0))

	today, last30, err := f.svc.advisorCosts(f.admin[1], 1, now, loc)
	require.NoError(t, err)
	require.Equal(t, AIAdvisorCost{Cost: 1, Calls: 2, UnpricedCalls: 1}, today)
	require.Equal(t, AIAdvisorCost{Cost: 7, Calls: 4, UnpricedCalls: 1}, last30)

	today, last30, err = f.svc.advisorCosts(f.admin[1], 1, now.AddDate(1, 0, 0), loc)
	require.NoError(t, err)
	require.Zero(t, today)
	require.Zero(t, last30)
}
