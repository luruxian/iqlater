// 职责: 验证动态渠道模型规格、变更、冲突与来源隔离。
// 关联文件:
//
//	internal/server/biz/ri_magpie.go
package biz

import (
	"github.com/looplj/axonhub/internal/ent"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestRIMagpieContext(t *testing.T) {
	t.Setenv("IQLATER_CONTEXT_LIMITS", "")
	ix := riIndexLimits(nil)
	ix.magpie, _ = riMagpieList([]byte(`{"data":[{"id":"vendor/model","context_window":123456,"max_output_tokens":5000},{"id":"vendor/second","context_length":567890}]}`), 2)
	c := &riCall{req: &ent.Request{ModelID: "vendor/model", ChannelID: 2}, usage: &ent.UsageLog{PromptTokens: 3000}}
	require.Equal(t, riLimit{123456, 5000, "vendor/model", "magpie_catalog"}, ix.resolve(c))
	c.req.ChannelID = 3
	require.Equal(t, "unknown", ix.resolve(c).Source)
	c.req.ChannelID = 2
	ix.magpie, _ = riMagpieList([]byte(`{"data":[{"id":"vendor/model","limit":{"context":678910}}]}`), 2)
	require.Equal(t, 678910, ix.resolve(c).Context)
	c.usage.PromptTokens = 700000
	require.Equal(t, "inconsistent", ix.resolve(c).Source)
	c.usage.PromptTokens = 1
	ix.magpie, _ = riMagpieList([]byte(`{"data":[{"id":"vendor/model","context_window":10},{"id":"vendor/model","context_window":20}]}`), 2)
	require.Equal(t, "ambiguous", ix.resolve(c).Source)
	require.Empty(t, riMagpieURL("http://magpie:3425.example/v1"))
	require.NotEmpty(t, riMagpieURL("http://magpie:3425/v1/"))
}
