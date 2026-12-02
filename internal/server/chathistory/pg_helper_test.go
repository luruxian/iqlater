// 职责: 为聊天履历测试提供独立 PostgreSQL schema 上的 ent 客户端，以及两家公司的租户种子数据。
// 关联文件:
//   internal/ent/schema/schematype/company_scope_pg_test.go
//   internal/server/company_isolation_test.go
//   internal/ent/enttest/enttest.go
// 注意事项:
//   未设置 AXONHUB_TEST_PG_DSN 时 newPGClient 直接 t.Skip。
//   每个测试建一个随机 schema，结束时 DROP ... CASCADE；迁移选项与生产 versioned 迁移一致（不建外键）。

package chathistory

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/schema"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/migrate"
	"github.com/looplj/axonhub/internal/ent/migrate/schemahook"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/user"
)

// newPGClient returns a client on a fresh PostgreSQL schema and skips the test when no DSN is configured.
func newPGClient(t *testing.T) *ent.Client {
	t.Helper()

	dsn := os.Getenv("AXONHUB_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("AXONHUB_TEST_PG_DSN is not set")
	}

	config, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)

	admin := stdlib.OpenDB(*config.Copy())
	name := "ch_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	_, err = admin.ExecContext(context.Background(), `CREATE SCHEMA `+name)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), `DROP SCHEMA `+name+` CASCADE`)
		_ = admin.Close()
	})

	config.RuntimeParams["search_path"] = name
	db := stdlib.OpenDB(*config)

	client := enttest.NewClient(t,
		enttest.WithOptions(ent.Driver(entsql.OpenDB(dialect.Postgres, db))),
		enttest.WithMigrateOptions(
			migrate.WithGlobalUniqueID(false),
			migrate.WithForeignKeys(false),
			migrate.WithDropIndex(true),
			migrate.WithDropColumn(true),
			schema.WithHooks(schemahook.V0_3_0),
		),
	)
	t.Cleanup(func() { _ = client.Close() })

	return client
}

// tenant is one company with a department and one principal of every kind.
type tenant struct {
	Company   *ent.Company
	Project   *ent.Project
	Member    *ent.User // ordinary department member
	DeptOwner *ent.User // department admin (project owner)
	Admin     *ent.User // company admin (users.is_owner)
	APIKey    *ent.APIKey
	// Ctx bypasses privacy and carries this company, like the history worker processing an event.
	Ctx context.Context
}

type tenants struct {
	A tenant
	B tenant
}

// seedTenants creates companies A and B, each with a department, a member, a department owner,
// a company admin and an API key owned by the member.
func seedTenants(t *testing.T, client *ent.Client) tenants {
	t.Helper()

	seed := authz.WithTestBypass(ent.NewContext(context.Background(), client))

	return tenants{
		A: seedTenant(t, client, seed, "a"),
		B: seedTenant(t, client, seed, "b"),
	}
}

func seedTenant(t *testing.T, client *ent.Client, seed context.Context, prefix string) tenant {
	t.Helper()

	co := client.Company.Create().SetName(strings.ToUpper(prefix)).SaveX(seed)
	ctx := contexts.WithCompany(seed, contexts.CompanyScope{CompanyID: co.ID})

	newUser := func(local string, owner bool) *ent.User {
		return client.User.Create().SetEmail(fmt.Sprintf("%s-%s@example.invalid", prefix, local)).
			SetFirstName(prefix + "-" + local).SetPassword("x").SetStatus(user.StatusActivated).
			SetIsOwner(owner).SaveX(ctx)
	}

	tn := tenant{Company: co, Ctx: ctx}
	tn.Admin = newUser("admin", true)
	tn.DeptOwner = newUser("owner", false)
	tn.Member = newUser("member", false)
	tn.Project = client.Project.Create().SetName(prefix + "-dept").SetStatus(project.StatusActive).SaveX(ctx)
	client.UserProject.Create().SetUserID(tn.DeptOwner.ID).SetProjectID(tn.Project.ID).SetIsOwner(true).SaveX(ctx)
	client.UserProject.Create().SetUserID(tn.Member.ID).SetProjectID(tn.Project.ID).
		SetScopes([]string{"write_requests", "read_requests"}).SaveX(ctx)
	tn.APIKey = client.APIKey.Create().SetName(prefix + "-key").SetKey("ah-" + prefix + "-chat-key").
		SetUserID(tn.Member.ID).SetProjectID(tn.Project.ID).SetType(apikey.TypeUser).SaveX(ctx)

	return tn
}
