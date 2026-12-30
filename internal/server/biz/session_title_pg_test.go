// 职责: 在真实 PostgreSQL 上验证会话标题的存储、沿用、可见性和模型生成流程。
// 关联文件:
//   internal/server/biz/session_title.go
//   internal/server/biz/session_title_model.go
//   internal/server/biz/round_insight_pg_test.go
//   internal/ent/schema/thread.go

package biz

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent/thread"
)

func TestThreadTitleColumns(t *testing.T) {
	f := newRoundFixture(t)
	th := f.client.Thread.Create().SetProjectID(f.projA).SetThreadID("columns").SaveX(f.ctx)
	require.Empty(t, th.Title)
	require.Equal(t, thread.TitleSourceNone, th.TitleSource)
	require.Nil(t, th.TitleCheckedAt)

	// The limit counts characters, not bytes.
	require.NoError(t, th.Update().SetTitle(strings.Repeat("长", 120)).Exec(f.ctx))
	require.Error(t, th.Update().SetTitle(strings.Repeat("长", 121)).Exec(f.ctx))
}
