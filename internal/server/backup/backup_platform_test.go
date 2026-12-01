// 职责: 验证备份和恢复只允许平台管理员执行，手动与自动备份范围一致，恢复只在单公司部署下进行。
// 关联文件:
//   internal/server/backup/backup_ops.go
//   internal/server/backup/restore.go
//   internal/scopes/platform.go

package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/objects"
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

func createCompanyChannel(t *testing.T, client *ent.Client, ctx context.Context, name string, companyID int) *ent.Channel {
	t.Helper()

	return client.Channel.Create().SetType(channel.TypeOpenai).SetName(name).
		SetCredentials(objects.ChannelCredentials{APIKey: "k-" + name}).
		SetSupportedModels([]string{"m"}).SetDefaultTestModel("m").
		SetCompanyID(companyID).SaveX(ctx)
}

// backupChannelScope lists "name@company_id" of the channels and projects in a backup.
func backupChannelScope(t *testing.T, data []byte) []string {
	t.Helper()

	var parsed BackupData
	require.NoError(t, json.Unmarshal(data, &parsed))

	var out []string
	for _, ch := range parsed.Channels {
		require.NotNil(t, ch.CompanyID)
		out = append(out, "channel:"+ch.Name+"@"+strconv.Itoa(*ch.CompanyID))
	}
	for _, p := range parsed.Projects {
		out = append(out, "project:"+p.Name+"@"+strconv.Itoa(p.CompanyID))
	}
	sort.Strings(out)

	return out
}

func TestManualAndAutoBackupExportAllCompanies(t *testing.T) {
	client, service, ctx := setupBackupTest(t)
	defer client.Close()

	platform := client.Company.Create().SetName("Platform").SetIsPlatform(true).SaveX(ctx)
	customer := client.Company.Create().SetName("Customer").SaveX(ctx)
	createCompanyChannel(t, client, ctx, "platform-ch", platform.ID)
	createCompanyChannel(t, client, ctx, "customer-ch", customer.ID)
	client.Project.Create().SetName("platform-p").SetCompanyID(platform.ID).SaveX(ctx)
	client.Project.Create().SetName("customer-p").SetCompanyID(customer.ID).SaveX(ctx)

	admin := &ent.User{ID: 102, IsOwner: true, IsPlatformAdmin: true, CompanyID: platform.ID, Edges: ent.UserEdges{Company: platform}}
	adminCtx := contexts.WithCompany(contexts.WithUser(ctx, admin), contexts.CompanyScope{CompanyID: platform.ID})

	opts := BackupOptions{IncludeChannels: true, IncludeProjects: true}
	manual, err := service.Backup(adminCtx, opts)
	require.NoError(t, err)

	autoCtx := authz.WithSystemBypass(ent.NewContext(context.Background(), client), "run-auto-backup")
	auto, err := service.BackupWithoutAuth(autoCtx, opts)
	require.NoError(t, err)

	want := []string{
		"channel:customer-ch@" + strconv.Itoa(customer.ID),
		"channel:platform-ch@" + strconv.Itoa(platform.ID),
		"project:customer-p@" + strconv.Itoa(customer.ID),
		"project:platform-p@" + strconv.Itoa(platform.ID),
	}
	require.Equal(t, want, backupChannelScope(t, manual))
	require.Equal(t, want, backupChannelScope(t, auto))
}

func TestRestoreRefusedWithMultipleCompanies(t *testing.T) {
	client, service, ctx := setupBackupTest(t)
	defer client.Close()

	platform := client.Company.Create().SetName("Platform").SetIsPlatform(true).SaveX(ctx)
	client.Company.Create().SetName("Customer").SaveX(ctx)

	data, err := json.Marshal(BackupData{
		Version:       BackupVersion,
		SystemConfigs: []*BackupSystemConfig{{Key: "system_brand_name", Value: "Restored"}},
		Channels: []*BackupChannel{{
			Channel:     ent.Channel{Name: "restored-ch", Type: channel.TypeOpenai, Status: channel.StatusEnabled},
			Credentials: objects.ChannelCredentials{APIKey: "k"},
		}},
	})
	require.NoError(t, err)

	admin := &ent.User{ID: 102, IsOwner: true, IsPlatformAdmin: true, CompanyID: platform.ID, Edges: ent.UserEdges{Company: platform}}
	adminCtx := contexts.WithCompany(contexts.WithUser(ctx, admin), contexts.CompanyScope{CompanyID: platform.ID})

	err = service.Restore(adminCtx, bytes.NewReader(data), RestoreOptions{IncludeChannels: true, IncludeSystemConfigs: true})
	require.ErrorContains(t, err, "restore is only supported when the system has a single company")
	require.Equal(t, 0, client.Channel.Query().CountX(ctx))
	require.Equal(t, 0, client.System.Query().CountX(ctx))
}

func TestRestoreMapsAllRowsIntoTheOnlyCompany(t *testing.T) {
	client, service, ctx := setupBackupTest(t)
	defer client.Close()

	only := client.Company.Create().SetName("Private").SetIsPlatform(true).SaveX(ctx)
	sourceCompany := 999

	data, err := json.Marshal(BackupData{
		Version: BackupVersion,
		Projects: []*BackupProject{
			{Project: ent.Project{Name: "from-other", Status: project.StatusActive, CompanyID: sourceCompany}},
			{Project: ent.Project{Name: "legacy-p", Status: project.StatusActive}},
		},
		Channels: []*BackupChannel{
			{
				Channel:     ent.Channel{Name: "from-other-ch", Type: channel.TypeOpenai, Status: channel.StatusEnabled, CompanyID: &sourceCompany},
				Credentials: objects.ChannelCredentials{APIKey: "k1"},
			},
			{
				Channel:     ent.Channel{Name: "legacy-ch", Type: channel.TypeOpenai, Status: channel.StatusEnabled},
				Credentials: objects.ChannelCredentials{APIKey: "k2"},
			},
		},
	})
	require.NoError(t, err)

	// The caller context carries no company scope; Restore must still map rows into the only company.
	admin := &ent.User{ID: 102, IsOwner: true, IsPlatformAdmin: true, CompanyID: only.ID, Edges: ent.UserEdges{Company: only}}
	err = service.Restore(contexts.WithUser(ctx, admin), bytes.NewReader(data), RestoreOptions{
		IncludeProjects:         true,
		IncludeChannels:         true,
		ProjectConflictStrategy: ConflictStrategySkip,
		ChannelConflictStrategy: ConflictStrategySkip,
	})
	require.NoError(t, err)

	channels := client.Channel.Query().AllX(ctx)
	require.Len(t, channels, 2)
	for _, ch := range channels {
		require.NotNil(t, ch.CompanyID, ch.Name)
		require.Equal(t, only.ID, *ch.CompanyID, ch.Name)
	}

	projects := client.Project.Query().AllX(ctx)
	require.Len(t, projects, 2)
	for _, p := range projects {
		require.Equal(t, only.ID, p.CompanyID, p.Name)
	}
}
