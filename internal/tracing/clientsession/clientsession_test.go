// 职责: 固定轮次编号派生公式的输出，防止升级时已有 trace 的编号漂移。
// 关联文件:
//   internal/tracing/clientsession/clientsession.go

package clientsession

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDeriveTurnID_GoldenValue(t *testing.T) {
	got := deriveTurnID("cc-", 1, "S", 2, "hi")
	require.Equal(t, "cc-665092ca2165fb2263d10b414d584e23", got)
	require.Len(t, got, 35)
}
