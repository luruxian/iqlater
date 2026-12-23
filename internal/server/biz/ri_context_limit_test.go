// 职责: 验证实际渠道重试、目录别名和未知上限的保守回退。
// 关联文件:
//   internal/server/biz/ri_context_limit.go
//   internal/server/biz/round_insight_pg_test.go

package biz

import (
	"context"
	"testing"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/model"
	"github.com/looplj/axonhub/internal/ent/requestexecution"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/stretchr/testify/require"
)

func TestRIContextLimits(t *testing.T) {
	t.Setenv("IQLATER_CONTEXT_LIMITS", "")
	require.Greater(t, len(riBuiltinLimits()), 100, "the bundled provider catalog should load, not just the extra model file")
	m := &ent.Model{ModelID: "chat-a", Status: model.StatusEnabled, ModelCard: &objects.ModelCard{CatalogAliases: []string{"full/chat-a"}, Limit: objects.ModelCardLimit{Context: 5000, Output: 400}}, Settings: &objects.ModelSettings{Associations: []*objects.ModelAssociation{{Type: "channel_model", ChannelModel: &objects.ChannelModelAssociation{ChannelID: 9, ModelID: "vendor/actual"}}}}}
	ix := riIndexLimits([]*ent.Model{m})
	c := &riCall{req: &ent.Request{ID: 7, ModelID: "chat-a"}}
	require.Equal(t, riLimit{5000, 400, "chat-a", "request_card"}, ix.resolve(c))
	last := &ent.RequestExecution{ChannelID: 9, ModelID: "vendor/actual", Status: requestexecution.StatusCompleted}
	c.execs = []*ent.RequestExecution{{ChannelID: 8, ModelID: "other", Status: requestexecution.StatusFailed}, last}
	require.Equal(t, riLimit{5000, 400, "vendor/actual", "channel_card"}, ix.resolve(c))
	last.ChannelID = 8
	require.Equal(t, riLimit{Model: "vendor/actual", Source: "unknown"}, ix.resolve(c), "do not infer a changed upstream from an unrelated request alias")
	last.ModelID = "full/chat-a"
	require.Equal(t, riLimit{5000, 400, "full/chat-a", "alias_card"}, ix.resolve(c))
	ix.alias.add(riLimitKey{id: last.ModelID}, objects.ModelCardLimit{Context: 7000}, "alias_card")
	require.Equal(t, riLimit{Model: last.ModelID, Source: "ambiguous"}, ix.resolve(c))
	last.ModelID = "chat-a"
	require.Equal(t, "upstream_card", ix.resolve(c).Source)
	c.usage = &ent.UsageLog{PromptTokens: 5001}
	require.Equal(t, riLimit{Model: "chat-a", Source: "inconsistent"}, ix.resolve(c))
	c.usage = nil
	last.ModelID = "gpt-oss-120b"
	got := riContextLimits(context.Background(), nil, []*riCall{nil, c})
	require.Equal(t, "catalog", got[7].Source)
	require.Positive(t, got[7].Context)
	last.ModelID = "unrecognized-prefix/gpt-oss-120b"
	require.Equal(t, 0, ix.resolve(c).Context)
}

func TestRIContextLimitsOperator(t *testing.T) {
	const env = "IQLATER_CONTEXT_LIMITS"
	c := &riCall{req: &ent.Request{ID: 1, ModelID: "vendor/example"}}
	for _, raw := range []string{"", "{", `[]`, `{"vendor/example":0}`, `{"vendor/example":2147483648}`, `{"vendor/example":"4096"}`, `{"vendor/example":1,"vendor/example":2}`, `{"vendor/example":4096} {}`, `{"vendor/example":4096,"bad":-1}`, `{" vendor/example":4096}`} {
		t.Setenv(env, raw)
		require.Equal(t, "unknown", riIndexLimits(nil).resolve(c).Source)
	}
	t.Setenv(env, `{"vendor/example":4096,"example":2048}`)
	ix := riIndexLimits(nil)
	require.Equal(t, riLimit{4096, 0, "vendor/example", "operator"}, ix.resolve(c))
	c.execs = []*ent.RequestExecution{{ModelID: "unrelated/example", Status: requestexecution.StatusCompleted}}
	require.Equal(t, "unknown", ix.resolve(c).Source)
	c.execs[0].ModelID = "example"
	require.Equal(t, 2048, ix.resolve(c).Context)
	c.usage = &ent.UsageLog{PromptTokens: 2049}
	require.Equal(t, "inconsistent", ix.resolve(c).Source)
	ix.exact.add(riLimitKey{id: "example"}, objects.ModelCardLimit{Context: 8192}, "upstream_card")
	require.Equal(t, "upstream_card", ix.resolve(c).Source)
}

func TestRIContextLimitsPG(t *testing.T) {
	t.Setenv("IQLATER_CONTEXT_LIMITS", "")
	f := newRoundFixture(t)
	f.client.Model.Create().SetDeveloper("custom").SetName("custom card").SetGroup("custom").SetIcon("custom").SetModelID("exact-card").SetModelCard(&objects.ModelCard{Limit: objects.ModelCardLimit{Context: 8192, Output: 1000}}).SetSettings(&objects.ModelSettings{}).SaveX(f.ctx)
	calls := []*riCall{{req: &ent.Request{ID: 4, ModelID: "exact-card"}}, {req: &ent.Request{ID: 7, ModelID: "fake/exact-card"}}}
	got := riContextLimits(f.ctx, f.client, calls)
	require.Equal(t, riLimit{8192, 1000, "exact-card", "request_card"}, got[4])
	require.Equal(t, "unknown", got[7].Source)
}
