// 职责: 验证公司隔离 mixin 的查询过滤、写入填充与跨公司拒绝，以及无公司上下文时不过滤。
// 关联文件:
//   internal/ent/schema/schematype/company_scope.go
//   internal/contexts/company.go
// 遵循的 Rules:
//   .agents/rules/database-schema.md
// 注意事项:
//   使用外部测试包 schematype_test，避免 enttest → ent → runtime → schema → schematype 的导入环。
//   request_body_chunk_ref 不挂公司 mixin：它只通过 request_id / execution_id 关联，
//   且只在 RunAsHost 的存储读写与 GC 路径上使用，因此不在本表驱动测试中。

package schematype_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/schema/schematype"
	"github.com/looplj/axonhub/internal/objects"
)

type companyFixture struct {
	company     *ent.Company
	project     *ent.Project
	channel     *ent.Channel
	model       *ent.Model
	user        *ent.User
	role        *ent.Role
	userRole    *ent.UserRole
	apiKey      *ent.APIKey
	request     *ent.Request
	noProject   *ent.Request
	usageLog    *ent.UsageLog
	channelProb *ent.ChannelProbe
}

func newCompanyClient(t *testing.T) *ent.Client {
	t.Helper()
	if client := newPostgresClient(t); client != nil {
		return client
	}

	client := enttest.NewEntClient(t, "sqlite3", fmt.Sprintf("file:%s?mode=memory&_fk=0", t.Name()))
	t.Cleanup(func() { _ = client.Close() })

	return client
}

func seedCompany(t *testing.T, ctx context.Context, client *ent.Client, name string) *companyFixture {
	t.Helper()

	f := &companyFixture{}
	f.company = client.Company.Create().SetName(name).SaveX(ctx)
	cid := f.company.ID
	f.project = client.Project.Create().SetName("Default").SetCompanyID(cid).SaveX(ctx)
	f.channel = client.Channel.Create().
		SetCompanyID(cid).
		SetName("openai").
		SetType(channel.TypeOpenai).
		SetCredentials(objects.ChannelCredentials{}).
		SetSupportedModels([]string{"gpt-4o"}).
		SetDefaultTestModel("gpt-4o").
		SaveX(ctx)
	f.model = client.Model.Create().
		SetCompanyID(cid).
		SetDeveloper("openai").
		SetModelID("gpt-4o").
		SetName("GPT-4o").
		SetIcon("OpenAI").
		SetGroup("openai").
		SetModelCard(&objects.ModelCard{}).
		SetSettings(&objects.ModelSettings{}).
		SaveX(ctx)
	f.user = client.User.Create().
		SetCompanyID(cid).
		SetEmail(name + "@example.com").
		SetPassword("secret").
		SaveX(ctx)
	f.role = client.Role.Create().SetCompanyID(cid).SetName("admin").SetProjectID(0).SetScopes([]string{}).SaveX(ctx)
	f.userRole = client.UserRole.Create().SetUserID(f.user.ID).SetRoleID(f.role.ID).SaveX(ctx)
	f.apiKey = client.APIKey.Create().
		SetProjectID(f.project.ID).
		SetUserID(f.user.ID).
		SetKey("key-" + name).
		SetName("key").
		SaveX(ctx)
	f.request = newRequest(client, f.project.ID).SetChannelID(f.channel.ID).SaveX(ctx)
	f.noProject = newRequest(client, 0).SetChannelID(f.channel.ID).SaveX(ctx)
	f.usageLog = client.UsageLog.Create().
		SetRequestID(f.request.ID).
		SetProjectID(f.project.ID).
		SetChannelID(f.channel.ID).
		SetModelID("gpt-4o").
		SetFormat("openai/chat_completions").
		SaveX(ctx)
	f.channelProb = client.ChannelProbe.Create().
		SetChannelID(f.channel.ID).
		SetTotalRequestCount(1).
		SetSuccessRequestCount(1).
		SetTimestamp(1).
		SaveX(ctx)

	return f
}

func newRequest(client *ent.Client, projectID int) *ent.RequestCreate {
	return client.Request.Create().
		SetProjectID(projectID).
		SetModelID("gpt-4o").
		SetFormat("openai/chat_completions").
		SetStatus(request.StatusCompleted).
		SetRequestBody([]byte("{}"))
}

func withCompany(ctx context.Context, cid int) context.Context {
	return contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: cid})
}

type scopedTable struct {
	name string
	ids  func(ctx context.Context, client *ent.Client) ([]int, error)
	own  func(f *companyFixture) []int
}

var scopedTables = []scopedTable{
	{"project", func(ctx context.Context, c *ent.Client) ([]int, error) { return c.Project.Query().IDs(ctx) },
		func(f *companyFixture) []int { return []int{f.project.ID} }},
	{"channel", func(ctx context.Context, c *ent.Client) ([]int, error) { return c.Channel.Query().IDs(ctx) },
		func(f *companyFixture) []int { return []int{f.channel.ID} }},
	{"model", func(ctx context.Context, c *ent.Client) ([]int, error) { return c.Model.Query().IDs(ctx) },
		func(f *companyFixture) []int { return []int{f.model.ID} }},
	{"user", func(ctx context.Context, c *ent.Client) ([]int, error) { return c.User.Query().IDs(ctx) },
		func(f *companyFixture) []int { return []int{f.user.ID} }},
	{"role", func(ctx context.Context, c *ent.Client) ([]int, error) { return c.Role.Query().IDs(ctx) },
		func(f *companyFixture) []int { return []int{f.role.ID} }},
	{"user_role", func(ctx context.Context, c *ent.Client) ([]int, error) { return c.UserRole.Query().IDs(ctx) },
		func(f *companyFixture) []int { return []int{f.userRole.ID} }},
	{"api_key", func(ctx context.Context, c *ent.Client) ([]int, error) { return c.APIKey.Query().IDs(ctx) },
		func(f *companyFixture) []int { return []int{f.apiKey.ID} }},
	{"request", func(ctx context.Context, c *ent.Client) ([]int, error) { return c.Request.Query().IDs(ctx) },
		func(f *companyFixture) []int { return []int{f.request.ID, f.noProject.ID} }},
	{"usage_log", func(ctx context.Context, c *ent.Client) ([]int, error) { return c.UsageLog.Query().IDs(ctx) },
		func(f *companyFixture) []int { return []int{f.usageLog.ID} }},
	{"channel_probe", func(ctx context.Context, c *ent.Client) ([]int, error) { return c.ChannelProbe.Query().IDs(ctx) },
		func(f *companyFixture) []int { return []int{f.channelProb.ID} }},
}

func TestCompanyScopeIsolation(t *testing.T) {
	client := newCompanyClient(t)
	ctx := authz.WithTestBypass(context.Background())
	a := seedCompany(t, ctx, client, "a")
	b := seedCompany(t, ctx, client, "b")

	for _, tc := range scopedTables {
		t.Run(tc.name, func(t *testing.T) {
			gotA, err := tc.ids(withCompany(ctx, a.company.ID), client)
			require.NoError(t, err)
			require.ElementsMatch(t, tc.own(a), gotA)

			gotB, err := tc.ids(withCompany(ctx, b.company.ID), client)
			require.NoError(t, err)
			require.ElementsMatch(t, tc.own(b), gotB)
		})
	}

	// The project-less request is attributed to A through its channel only.
	_, err := client.Request.Get(withCompany(ctx, b.company.ID), a.noProject.ID)
	require.True(t, ent.IsNotFound(err), "expected not found, got %v", err)
}

func TestCompanyScopeCreateFillsAndRejects(t *testing.T) {
	client := newCompanyClient(t)
	ctx := authz.WithTestBypass(context.Background())
	a := seedCompany(t, ctx, client, "a")
	b := seedCompany(t, ctx, client, "b")
	ctxA := withCompany(ctx, a.company.ID)

	p, err := client.Project.Create().SetName("filled").Save(ctxA)
	require.NoError(t, err)
	require.Equal(t, a.company.ID, p.CompanyID)

	ch, err := client.Channel.Create().
		SetName("filled").
		SetType(channel.TypeOpenai).
		SetCredentials(objects.ChannelCredentials{}).
		SetSupportedModels([]string{"gpt-4o"}).
		SetDefaultTestModel("gpt-4o").
		Save(ctxA)
	require.NoError(t, err)
	require.NotNil(t, ch.CompanyID)
	require.Equal(t, a.company.ID, *ch.CompanyID)

	_, err = client.Project.Create().SetName("foreign").SetCompanyID(b.company.ID).Save(ctxA)
	require.True(t, errors.Is(err, schematype.ErrCrossCompanyWrite), "got %v", err)

	_, err = client.APIKey.Create().SetProjectID(b.project.ID).SetKey("k-x").SetName("x").Save(ctxA)
	require.True(t, errors.Is(err, schematype.ErrCrossCompanyWrite), "got %v", err)

	_, err = newRequest(client, 0).SetChannelID(b.channel.ID).Save(ctxA)
	require.True(t, errors.Is(err, schematype.ErrCrossCompanyWrite), "got %v", err)

	_, err = newRequest(client, 0).SetChannelID(a.channel.ID).Save(ctxA)
	require.NoError(t, err)

	_, err = client.UserRole.Create().SetUserID(b.user.ID).SetRoleID(a.role.ID).Save(ctxA)
	require.True(t, errors.Is(err, schematype.ErrCrossCompanyWrite), "got %v", err)

	_, err = client.ChannelProbe.Create().SetChannelID(b.channel.ID).SetTotalRequestCount(1).
		SetSuccessRequestCount(1).SetTimestamp(2).Save(ctxA)
	require.True(t, errors.Is(err, schematype.ErrCrossCompanyWrite), "got %v", err)

	err = client.Project.UpdateOneID(a.project.ID).SetCompanyID(b.company.ID).Exec(ctxA)
	require.True(t, errors.Is(err, schematype.ErrCrossCompanyWrite), "got %v", err)
}

func TestCompanyScopeUpdateDeleteScoped(t *testing.T) {
	client := newCompanyClient(t)
	ctx := authz.WithTestBypass(context.Background())
	a := seedCompany(t, ctx, client, "a")
	b := seedCompany(t, ctx, client, "b")
	ctxA := withCompany(ctx, a.company.ID)

	n, err := client.Channel.Update().SetName("x").Save(ctxA)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, "x", client.Channel.GetX(ctx, a.channel.ID).Name)
	require.Equal(t, "openai", client.Channel.GetX(ctx, b.channel.ID).Name)

	err = client.Channel.UpdateOneID(b.channel.ID).SetName("y").Exec(ctxA)
	require.True(t, ent.IsNotFound(err), "got %v", err)

	n, err = client.ChannelProbe.Delete().Exec(ctxA)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, 1, client.ChannelProbe.Query().CountX(ctx))

	n, err = client.Channel.Delete().Exec(ctxA)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	_, err = client.Channel.Get(ctx, a.channel.ID)
	require.True(t, ent.IsNotFound(err), "A channel should be soft deleted, got %v", err)
	require.Equal(t, "openai", client.Channel.GetX(ctx, b.channel.ID).Name)

	err = client.APIKey.DeleteOneID(b.apiKey.ID).Exec(ctxA)
	require.True(t, ent.IsNotFound(err), "got %v", err)
	require.NotNil(t, client.APIKey.GetX(ctx, b.apiKey.ID))
}

func TestCompanyScopeNoCompanyNoFilter(t *testing.T) {
	client := newCompanyClient(t)
	ctx := authz.WithTestBypass(context.Background())
	a := seedCompany(t, ctx, client, "a")
	b := seedCompany(t, ctx, client, "b")

	for _, tc := range scopedTables {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.ids(ctx, client)
			require.NoError(t, err)
			require.ElementsMatch(t, append(tc.own(a), tc.own(b)...), got)
		})
	}
}
