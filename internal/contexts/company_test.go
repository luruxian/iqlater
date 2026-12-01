// 职责: 验证当前公司上下文的写入与读取。
// 关联文件:
//   internal/contexts/company.go

package contexts

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCompanyScopeContext(t *testing.T) {
	ctx := context.Background()

	id, ok := GetCompanyID(ctx)
	require.False(t, ok)
	require.Zero(t, id)
	require.False(t, IsForeignCompanyView(ctx))

	ctx = WithCompany(ctx, CompanyScope{CompanyID: 7, Foreign: true})
	id, ok = GetCompanyID(ctx)
	require.True(t, ok)
	require.Equal(t, 7, id)
	require.True(t, IsForeignCompanyView(ctx))

	own := WithCompany(context.Background(), CompanyScope{CompanyID: 3})
	id, ok = GetCompanyID(own)
	require.True(t, ok)
	require.Equal(t, 3, id)
	require.False(t, IsForeignCompanyView(own))
}
