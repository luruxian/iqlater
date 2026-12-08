// 职责: 验证“Thread 来自开场哈希”的请求上下文标记能被设置、读取，并随 ForkRequest 继承。
// 关联文件:
//   internal/contexts/thread.go
//   internal/contexts/fork_request.go

package contexts

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestThreadFromOpening_SurvivesFork(t *testing.T) {
	ctx := WithThreadFromOpening(context.Background())
	require.True(t, IsThreadFromOpening(ctx))
	require.True(t, IsThreadFromOpening(ForkRequest(ctx)))
	require.False(t, IsThreadFromOpening(context.Background()))
}
