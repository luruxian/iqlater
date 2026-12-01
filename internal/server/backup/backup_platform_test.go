// 职责: 验证备份和恢复只允许不在别家公司只读视图中的平台管理员执行。
// 关联文件:
//   internal/server/backup/backup_ops.go
//   internal/server/backup/restore.go
//   internal/scopes/platform.go

package backup

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
)

func TestBackupRequiresPlatformAdmin(t *testing.T) {
	client, service, ctx := setupBackupTest(t)
	defer client.Close()

	customer := client.Company.Create().SetName("Customer").SaveX(ctx)
	platform := client.Company.Create().SetName("Platform").SetIsPlatform(true).SaveX(ctx)

	customerOwner := &ent.User{ID: 100, IsOwner: true, CompanyID: customer.ID, Edges: ent.UserEdges{Company: customer}}
	customerCtx := contexts.WithUser(ctx, customerOwner)

	_, err := service.Backup(customerCtx, BackupOptions{IncludeChannels: true})
	require.ErrorContains(t, err, "permission denied")
	require.ErrorContains(t, service.Restore(customerCtx, strings.NewReader(`{}`), RestoreOptions{}), "permission denied")

	// A platform-company owner who is not a platform admin is still rejected.
	platformOwner := &ent.User{ID: 101, IsOwner: true, CompanyID: platform.ID, Edges: ent.UserEdges{Company: platform}}
	_, err = service.Backup(contexts.WithUser(ctx, platformOwner), BackupOptions{IncludeChannels: true})
	require.ErrorContains(t, err, "permission denied")

	admin := &ent.User{ID: 102, IsOwner: true, IsPlatformAdmin: true, CompanyID: platform.ID, Edges: ent.UserEdges{Company: platform}}
	adminCtx := contexts.WithUser(ctx, admin)
	_, err = service.Backup(adminCtx, BackupOptions{IncludeChannels: true})
	require.NoError(t, err)

	// Even a platform admin cannot back up or restore while viewing another company.
	foreignCtx := contexts.WithCompany(adminCtx, contexts.CompanyScope{CompanyID: customer.ID, Foreign: true})
	_, err = service.Backup(foreignCtx, BackupOptions{IncludeChannels: true})
	require.ErrorContains(t, err, "permission denied")
	require.ErrorContains(t, service.Restore(foreignCtx, strings.NewReader(`{}`), RestoreOptions{}), "permission denied")
}
