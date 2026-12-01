// 职责: 端到端验证公司隔离：别家公司的实体经 GraphQL / OpenAPI / 模型调用入口既看不到也改不了，仪表盘合计只含本公司。
// 关联文件:
//   internal/server/middleware/company.go
//   internal/ent/schema/schematype/company_scope.go
//   internal/authz/host_company.go
//   internal/server/gql/dashboard_company.go
//   internal/server/gql/qb/company_scope.go
// 注意事项:
//   B 公司所有可识别文本都带 bsecret 前缀，响应里出现它即视为泄漏。
//   仪表盘测试先让 B 公司管理员查询一遍，再让 A 查询，用来抓按全局键缓存的结果。

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/model"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/promptprotectionrule"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/requestexecution"
	"github.com/looplj/axonhub/internal/ent/role"
	"github.com/looplj/axonhub/internal/ent/usagelog"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/ent/userproject"
	"github.com/looplj/axonhub/internal/ent/userrole"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/xcache"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/internal/server/gql"
	"github.com/looplj/axonhub/internal/server/gql/openapi"
	"github.com/looplj/axonhub/internal/server/middleware"
)

const foreignMarker = "bsecret"

// isoCompany is one company's complete fixture set.
type isoCompany struct {
	company     *ent.Company
	admin       *ent.User // company admin (is_owner)
	deptOwner   *ent.User // project owner
	member      *ent.User // plain project member
	project     *ent.Project
	channel     *ent.Channel
	model       *ent.Model
	role        *ent.Role // system-level role of the company
	projectRole *ent.Role
	apiKey      *ent.APIKey // user key of member
	saKey       *ent.APIKey // service account key (OpenAPI)
	prompt      *ent.Prompt
	rule        *ent.PromptProtectionRule
	template    *ent.APIKeyProfileTemplate
	request     *ent.Request
	usageLog    *ent.UsageLog
}

type isoHarness struct {
	t      *testing.T
	db     *ent.Client
	seed   context.Context
	server *httptest.Server
	auth   *biz.AuthService
	chans  *biz.ChannelService
	a, b   isoCompany
}

type isoSubject struct {
	name    string
	token   string // JWT for /admin/graphql
	saKey   string // service account key for /openapi/v1/graphql
	project int
}

func newIsoHarness(t *testing.T) *isoHarness {
	t.Helper()
	gin.SetMode(gin.TestMode)

	db := newPostgresClient(t)
	if db == nil {
		dsn := "file:company_isolation_" + strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()) + "?mode=memory&_fk=0"
		db = enttest.NewEntClient(t, "sqlite3", dsn)
		t.Cleanup(func() { _ = db.Close() })
	}

	seed := authz.WithTestBypass(ent.NewContext(context.Background(), db))

	h := &isoHarness{t: t, db: db, seed: seed}
	h.a = h.seedCompany("A", "a", 1)
	h.b = h.seedCompany(foreignMarker+"-B", foreignMarker, 7)
	foreignRowIDs = []string{guid(ent.TypeRequest, h.b.request.ID), guid(ent.TypeUsageLog, h.b.usageLog.ID)}

	cacheCfg := xcache.Config{Mode: xcache.ModeMemory}
	projectSvc := biz.NewProjectService(biz.ProjectServiceParams{Ent: db, CacheConfig: cacheCfg})
	apiKeySvc := biz.NewAPIKeyService(biz.APIKeyServiceParams{CacheConfig: cacheCfg, Ent: db, ProjectService: projectSvc, KeyPrefix: "ah"})
	t.Cleanup(apiKeySvc.Stop)
	userSvc := biz.NewUserService(biz.UserServiceParams{CacheConfig: cacheCfg, Ent: db, APIKeyService: apiKeySvc})
	systemSvc := biz.NewSystemService(biz.SystemServiceParams{CacheConfig: cacheCfg, Ent: db})
	require.NoError(t, systemSvc.SetSecretKey(seed, "company-isolation-secret"))
	companySvc := biz.NewCompanyService(biz.CompanyServiceParams{Ent: db, UserService: userSvc, APIKeyService: apiKeySvc})
	authSvc := biz.NewAuthService(biz.AuthServiceParams{
		SystemService: systemSvc, APIKeyService: apiKeySvc, UserService: userSvc, CompanyService: companySvc, Ent: db,
	})
	channelSvc := biz.NewChannelServiceForTest(db)
	t.Cleanup(channelSvc.Stop)
	modelSvc := biz.NewModelService(biz.ModelServiceParams{
		ModelCache: biz.NewModelCacheService(biz.ModelCacheServiceParams{Ent: db}), Ent: db, SystemService: systemSvc, ChannelService: channelSvc,
	})
	ruleSvc := biz.NewPromptProtectionRuleService(biz.PromptProtectionRuleServiceParams{Ent: db, CacheConfig: cacheCfg})
	t.Cleanup(ruleSvc.Stop)
	tmplSvc := biz.NewAPIKeyProfileTemplateService(biz.APIKeyProfileTemplateServiceParams{Ent: db})
	quotaSvc := biz.NewQuotaService(db, systemSvc)

	h.auth = authSvc
	h.chans = channelSvc

	handler := gql.NewGraphqlHandlers(gql.Dependencies{
		Ent:                          db,
		AuthService:                  authSvc,
		APIKeyService:                apiKeySvc,
		UserService:                  userSvc,
		SystemService:                systemSvc,
		ChannelService:               channelSvc,
		QuotaService:                 quotaSvc,
		ProjectService:               projectSvc,
		RoleService:                  biz.NewRoleService(biz.RoleServiceParams{UserService: userSvc, Ent: db}),
		APIKeyProfileTemplateService: tmplSvc,
		ModelService:                 modelSvc,
		PromptService:                biz.NewPromptService(biz.PromptServiceParams{Ent: db}),
		PromptProtectionRuleService:  ruleSvc,
		CompanyService:               companySvc,
	})
	openapiHandler := openapi.NewGraphqlHandlers(openapi.Dependencies{
		Ent: db, APIKeyService: apiKeySvc, APIKeyProfileTemplateService: tmplSvc, QuotaService: quotaSvc,
	})

	engine := gin.New()
	engine.Use(middleware.WithEntClient(db))
	adminGroup := engine.Group("/admin",
		middleware.WithJWTAuth(authSvc),
		middleware.WithCompany(companySvc),
		middleware.WithForeignCompanyReadOnly(),
		middleware.WithProjectID(),
	)
	adminGroup.POST("/graphql", func(c *gin.Context) { handler.Graphql.ServeHTTP(c.Writer, c.Request) })
	openapiGroup := engine.Group("/openapi", middleware.WithOpenAPIAuth(authSvc))
	openapiGroup.POST("/v1/graphql", func(c *gin.Context) { openapiHandler.Graphql.ServeHTTP(c.Writer, c.Request) })

	h.server = httptest.NewServer(engine)
	t.Cleanup(h.server.Close)

	return h
}

// seedCompany creates one company with a complete set of tenant data; prefix marks every visible text.
func (h *isoHarness) seedCompany(name, prefix string, usageScale int64) isoCompany {
	t, db, seed := h.t, h.db, h.seed
	t.Helper()

	co := db.Company.Create().SetName(name).SaveX(seed)
	ctx := contexts.WithCompany(seed, contexts.CompanyScope{CompanyID: co.ID})

	newUser := func(local string, owner bool) *ent.User {
		return db.User.Create().SetEmail(fmt.Sprintf("%s-%s@example.invalid", prefix, local)).
			SetFirstName(prefix + "-" + local).SetPassword("x").SetStatus(user.StatusActivated).
			SetIsOwner(owner).SaveX(ctx)
	}

	c := isoCompany{company: co}
	c.admin = newUser("admin", true)
	c.deptOwner = newUser("owner", false)
	c.member = newUser("member", false)
	c.project = db.Project.Create().SetName(prefix + "-dept").SetDescription(prefix + "-dept").SetStatus(project.StatusActive).SaveX(ctx)
	db.UserProject.Create().SetUserID(c.deptOwner.ID).SetProjectID(c.project.ID).SetIsOwner(true).SaveX(ctx)
	db.UserProject.Create().SetUserID(c.member.ID).SetProjectID(c.project.ID).
		SetScopes([]string{"write_requests", "read_requests", "read_api_keys"}).SaveX(ctx)

	c.channel = db.Channel.Create().SetName(prefix + "-channel").SetType(channel.TypeOpenaiFake).
		SetStatus(channel.StatusEnabled).SetBaseURL("https://example.invalid").
		SetCredentials(objects.ChannelCredentials{APIKey: prefix + "-upstream"}).
		SetSupportedModels([]string{"gpt-4o"}).SetDefaultTestModel("gpt-4o").SaveX(ctx)
	c.model = db.Model.Create().SetDeveloper("openai").SetModelID("gpt-4o").SetName(prefix + "-model").
		SetType(model.TypeChat).SetGroup(prefix).SetIcon("icon").SetModelCard(&objects.ModelCard{}).
		SetSettings(&objects.ModelSettings{}).SetStatus(model.StatusEnabled).SaveX(ctx)
	c.role = db.Role.Create().SetName(prefix + "-role").SetLevel(role.LevelSystem).SetProjectID(0).SetScopes([]string{"read_requests"}).SaveX(ctx)
	c.projectRole = db.Role.Create().SetName(prefix + "-project-role").SetLevel(role.LevelProject).SetProjectID(c.project.ID).
		SetScopes([]string{"read_requests"}).SaveX(ctx)
	c.apiKey = db.APIKey.Create().SetName(prefix + "-key").SetKey("ah-" + prefix + "-user-key").SetUserID(c.member.ID).
		SetProjectID(c.project.ID).SetType(apikey.TypeUser).SaveX(ctx)
	c.saKey = db.APIKey.Create().SetName(prefix + "-sa").SetKey("ah-" + prefix + "-sa-key").SetUserID(c.admin.ID).
		SetProjectID(c.project.ID).SetType(apikey.TypeServiceAccount).
		SetScopes([]string{"read_api_keys", "write_api_keys"}).SaveX(ctx)
	c.prompt = db.Prompt.Create().SetProjectID(c.project.ID).SetName(prefix + "-prompt").SetRole("system").
		SetContent(prefix + "-content").SetSettings(objects.PromptSettings{}).SaveX(ctx)
	c.rule = db.PromptProtectionRule.Create().SetName(prefix + "-rule").SetPattern(prefix).
		SetSettings(&objects.PromptProtectionSettings{}).SetStatus(promptprotectionrule.StatusEnabled).SaveX(ctx)
	c.template = db.APIKeyProfileTemplate.Create().SetProjectID(c.project.ID).SetName(prefix + "-template").
		SetProfile(&objects.APIKeyProfile{Name: prefix + "-template"}).SaveX(ctx)

	// One completed request with an execution and a usage log; token counts scale per company.
	now := time.Now().UTC()
	for i := range int(usageScale) {
		req := db.Request.Create().SetProjectID(c.project.ID).SetAPIKeyID(c.apiKey.ID).SetChannelID(c.channel.ID).
			SetModelID("gpt-4o").SetFormat("openai/chat_completions").SetStatus(request.StatusCompleted).
			SetRequestBody(objects.JSONRawMessage(`{"marker":"` + prefix + `"}`)).
			SetCreatedAt(now.Add(-time.Duration(i+1) * time.Second)).SaveX(ctx)
		db.RequestExecution.Create().SetProjectID(c.project.ID).SetRequestID(req.ID).SetChannelID(c.channel.ID).
			SetModelID("gpt-4o").SetRequestBody(objects.JSONRawMessage(`{}`)).
			SetStatus(requestexecution.StatusCompleted).SetMetricsLatencyMs(1000).
			SetCreatedAt(now.Add(-time.Duration(i+1) * time.Second)).SaveX(ctx)
		log := db.UsageLog.Create().SetRequestID(req.ID).SetAPIKeyID(c.apiKey.ID).SetProjectID(c.project.ID).
			SetChannelID(c.channel.ID).SetModelID("gpt-4o").SetSource(usagelog.SourceAPI).
			SetFormat("openai/chat_completions").SetPromptTokens(100).SetCompletionTokens(10).SetTotalTokens(110).
			SetTotalCost(1).SetCreatedAt(now.Add(-time.Duration(i+1) * time.Second)).SaveX(ctx)
		if i == 0 {
			c.request, c.usageLog = req, log
		}
	}

	return c
}

func (h *isoHarness) jwt(u *ent.User) string {
	h.t.Helper()
	token, err := h.auth.GenerateJWTToken(h.seed, u)
	require.NoError(h.t, err)

	return token
}

func (h *isoHarness) subjectsA() []isoSubject {
	return []isoSubject{
		{name: "member", token: h.jwt(h.a.member), project: h.a.project.ID},
		{name: "dept-owner", token: h.jwt(h.a.deptOwner), project: h.a.project.ID},
		{name: "company-admin", token: h.jwt(h.a.admin), project: h.a.project.ID},
	}
}

type gqlResult struct {
	Data   map[string]any `json:"data"`
	Errors []any          `json:"errors"`
	raw    string
}

func (h *isoHarness) post(path, bearer string, headers map[string]string, query string, vars map[string]any) gqlResult {
	h.t.Helper()

	payload, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	require.NoError(h.t, err)

	req, err := http.NewRequest(http.MethodPost, h.server.URL+path, bytes.NewReader(payload))
	require.NoError(h.t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := http.DefaultClient.Do(req)
	require.NoError(h.t, err)
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	require.NoError(h.t, err)

	out := gqlResult{raw: string(raw)}
	if resp.StatusCode != http.StatusOK {
		out.Errors = []any{fmt.Sprintf("http %d", resp.StatusCode)}
		return out
	}

	require.NoError(h.t, json.Unmarshal(raw, &out), string(raw))
	out.raw = string(raw)

	return out
}

func (h *isoHarness) admin(s isoSubject, query string, vars map[string]any) gqlResult {
	h.t.Helper()
	headers := map[string]string{}
	if s.project != 0 {
		headers["X-Project-ID"] = guid(ent.TypeProject, s.project)
	}

	return h.post("/admin/graphql", s.token, headers, query, vars)
}

func (h *isoHarness) openapi(key, query string, vars map[string]any) gqlResult {
	h.t.Helper()
	return h.post("/openapi/v1/graphql", key, nil, query, vars)
}

func guid(typ string, id int) string { return fmt.Sprintf("gid://axonhub/%s/%d", typ, id) }

// fingerprint captures every B value a write could change.
func (h *isoHarness) fingerprintB() string {
	h.t.Helper()
	db, ctx, b := h.db, h.seed, h.b

	u := db.User.GetX(ctx, b.member.ID)
	p := db.Project.GetX(ctx, b.project.ID)
	ch := db.Channel.GetX(ctx, b.channel.ID)
	m := db.Model.GetX(ctx, b.model.ID)
	r := db.Role.GetX(ctx, b.role.ID)
	k := db.APIKey.GetX(ctx, b.apiKey.ID)
	pr := db.Prompt.GetX(ctx, b.prompt.ID)
	rule := db.PromptProtectionRule.GetX(ctx, b.rule.ID)
	tmpl := db.APIKeyProfileTemplate.GetX(ctx, b.template.ID)
	userRoles := db.UserRole.Query().Where(userrole.RoleIDIn(b.role.ID, b.projectRole.ID)).CountX(ctx)
	memberships := db.UserProject.Query().Where(userproject.Or(
		userproject.UserIDIn(b.admin.ID, b.deptOwner.ID, b.member.ID),
		userproject.ProjectID(b.project.ID),
	)).CountX(ctx)
	keysInB := db.APIKey.Query().Where(apikey.ProjectID(b.project.ID)).CountX(ctx)
	keysOfB := db.APIKey.Query().Where(apikey.UserIDIn(b.admin.ID, b.deptOwner.ID, b.member.ID)).CountX(ctx)

	return fmt.Sprintf("%s|%s|%s|%s|%s|%s|%v|%s|%s|%s|%v|%s|%s|%s|%d|%d|%d|%d",
		u.FirstName, u.Status, p.Name, ch.Name, ch.Status, m.Name, m.Status, r.Name, k.Name, k.Status,
		k.Profiles, pr.Name, rule.Name, tmpl.Name, userRoles, memberships, keysInB, keysOfB)
}

func requireDenied(t *testing.T, res gqlResult, what string) {
	t.Helper()
	require.NotEmpty(t, res.Errors, "%s should be rejected: %s", what, res.raw)
}

func requireNoForeignData(t *testing.T, res gqlResult, what string) {
	t.Helper()
	require.NotContains(t, res.raw, foreignMarker, "%s leaked company B data: %s", what, res.raw)
	for _, id := range foreignRowIDs {
		require.NotContains(t, res.raw, `"`+id+`"`, "%s leaked company B row %s: %s", what, id, res.raw)
	}
}

// foreignRowIDs lists GUIDs of B rows that carry no marker text (requests, usage logs).
var foreignRowIDs []string

func TestCompanyIsolationMatrix(t *testing.T) {
	h := newIsoHarness(t)
	b := h.b
	before := h.fingerprintB()

	nodeIDs := map[string]string{
		"user":             guid(ent.TypeUser, b.member.ID),
		"company-admin":    guid(ent.TypeUser, b.admin.ID),
		"project":          guid(ent.TypeProject, b.project.ID),
		"channel":          guid(ent.TypeChannel, b.channel.ID),
		"model":            guid(ent.TypeModel, b.model.ID),
		"role":             guid(ent.TypeRole, b.role.ID),
		"project-role":     guid(ent.TypeRole, b.projectRole.ID),
		"api-key":          guid(ent.TypeAPIKey, b.apiKey.ID),
		"prompt":           guid(ent.TypePrompt, b.prompt.ID),
		"prompt-rule":      guid(ent.TypePromptProtectionRule, b.rule.ID),
		"profile-template": guid(ent.TypeAPIKeyProfileTemplate, b.template.ID),
		"request":          guid(ent.TypeRequest, b.request.ID),
		"usage-log":        guid(ent.TypeUsageLog, b.usageLog.ID),
		"company":          guid(ent.TypeCompany, b.company.ID),
	}

	lists := map[string]string{
		"users":                  `{ users(first: 50) { edges { node { id email firstName } } } }`,
		"projects":               `{ projects(first: 50) { edges { node { id name } } } }`,
		"channels":               `{ channels(first: 50) { edges { node { id name } } } }`,
		"models":                 `{ models(first: 50) { edges { node { id name group } } } }`,
		"roles":                  `{ roles(first: 50) { edges { node { id name } } } }`,
		"apiKeys":                `{ apiKeys(first: 50) { edges { node { id name } } } }`,
		"prompts":                `{ prompts(first: 50) { edges { node { id name content } } } }`,
		"promptProtectionRules":  `{ promptProtectionRules(first: 50) { edges { node { id name pattern } } } }`,
		"apiKeyProfileTemplates": `{ apiKeyProfileTemplates(first: 50) { edges { node { id name } } } }`,
		"requests":               `{ requests(first: 50) { edges { node { id } } } }`,
		"usageLogs":              `{ usageLogs(first: 50) { edges { node { id projectID } } } }`,
		"allChannelSummarys":     `{ allChannelSummarys { id name } }`,
		"queryModels":            `{ queryModels(input: {}) { id } }`,
		"queryModelsAllChannels": `{ queryModels(input: {includeAllChannelModels: true}) { id } }`,
	}

	mutations := map[string]struct {
		query string
		vars  map[string]any
	}{
		"updateUser":            {`mutation($id: ID!) { updateUser(id: $id, input: {firstName: "pwned"}) { id } }`, map[string]any{"id": nodeIDs["user"]}},
		"updateUserStatus":      {`mutation($id: ID!) { updateUserStatus(id: $id, status: deactivated) { id } }`, map[string]any{"id": nodeIDs["user"]}},
		"updateProject":         {`mutation($id: ID!) { updateProject(id: $id, input: {name: "pwned"}) { id } }`, map[string]any{"id": nodeIDs["project"]}},
		"updateChannel":         {`mutation($id: ID!) { updateChannel(id: $id, input: {name: "pwned"}) { id } }`, map[string]any{"id": nodeIDs["channel"]}},
		"updateChannelStatus":   {`mutation($id: ID!) { updateChannelStatus(id: $id, status: disabled) { id } }`, map[string]any{"id": nodeIDs["channel"]}},
		"updateModel":           {`mutation($id: ID!) { updateModel(id: $id, input: {name: "pwned"}) { id } }`, map[string]any{"id": nodeIDs["model"]}},
		"updateModelStatus":     {`mutation($id: ID!) { updateModelStatus(id: $id, status: disabled) { id } }`, map[string]any{"id": nodeIDs["model"]}},
		"updateRole":            {`mutation($id: ID!) { updateRole(id: $id, input: {name: "pwned"}) { id } }`, map[string]any{"id": nodeIDs["role"]}},
		"updateAPIKey":          {`mutation($id: ID!) { updateAPIKey(id: $id, input: {name: "pwned"}) { id } }`, map[string]any{"id": nodeIDs["api-key"]}},
		"updateAPIKeyStatus":    {`mutation($id: ID!) { updateAPIKeyStatus(id: $id, status: disabled) { id } }`, map[string]any{"id": nodeIDs["api-key"]}},
		"updatePrompt":          {`mutation($id: ID!) { updatePrompt(id: $id, input: {name: "pwned"}) { id } }`, map[string]any{"id": nodeIDs["prompt"]}},
		"updatePromptRule":      {`mutation($id: ID!) { updatePromptProtectionRule(id: $id, input: {name: "pwned"}) { id } }`, map[string]any{"id": nodeIDs["prompt-rule"]}},
		"updateProfileTemplate": {`mutation($id: ID!) { updateApiKeyProfileTemplate(id: $id, input: {name: "pwned"}) { id } }`, map[string]any{"id": nodeIDs["profile-template"]}},
		"deleteAPIKey":          {`mutation($id: ID!) { deleteAPIKey(id: $id) }`, map[string]any{"id": nodeIDs["api-key"]}},
		"deleteRole":            {`mutation($id: ID!) { deleteRole(id: $id) }`, map[string]any{"id": nodeIDs["role"]}},
	}

	for _, s := range h.subjectsA() {
		t.Run(s.name, func(t *testing.T) {
			for kind, id := range nodeIDs {
				res := h.admin(s, `query($id: ID!) { node(id: $id) { id } }`, map[string]any{"id": id})
				require.Nil(t, res.Data["node"], "node(%s) visible to %s: %s", kind, s.name, res.raw)
				requireNoForeignData(t, res, "node "+kind)
			}

			for name, q := range lists {
				res := h.admin(s, q, nil)
				requireNoForeignData(t, res, "list "+name)
			}

			for name, m := range mutations {
				res := h.admin(s, m.query, m.vars)
				requireDenied(t, res, s.name+" "+name)
				requireNoForeignData(t, res, "mutation "+name)
			}
		})
	}

	t.Run("openapi service account key", func(t *testing.T) {
		key := h.a.saKey.Key
		bKey := guid(ent.TypeAPIKey, b.apiKey.ID)

		res := h.openapi(key, `query($id: ID) { apiKey(id: $id) { name } }`, map[string]any{"id": bKey})
		requireDenied(t, res, "openapi apiKey(B)")
		requireNoForeignData(t, res, "openapi apiKey")

		res = h.openapi(key, `query($k: String) { apiKey(key: $k) { name } }`, map[string]any{"k": b.apiKey.Key})
		requireDenied(t, res, "openapi apiKey(key B)")

		res = h.openapi(key, `query($id: ID) { apiKeyQuotaUsages(apiKeyId: $id) { profileName } }`, map[string]any{"id": bKey})
		requireDenied(t, res, "openapi apiKeyQuotaUsages(B)")

		res = h.openapi(key, `mutation($id: ID) { updateAPIKeyProfiles(id: $id, input: {activeProfile: "p", profiles: [{name: "p"}]}) { name } }`,
			map[string]any{"id": bKey})
		requireDenied(t, res, "openapi updateAPIKeyProfiles(B)")

		res = h.openapi(key, `mutation($id: ID, $ch: Int!) { updateAPIKeyProfiles(id: $id, input: {activeProfile: "p", profiles: [{name: "p", channelIDs: [$ch]}]}) { name } }`,
			map[string]any{"id": guid(ent.TypeAPIKey, h.a.apiKey.ID), "ch": b.channel.ID})
		requireDenied(t, res, "openapi updateAPIKeyProfiles(own key, B channel)")

		res = h.openapi(key, `mutation($t: ID, $k: ID) { loadApiKeyProfileTemplate(input: {templateID: $t, apiKeyID: $k}) { name } }`,
			map[string]any{"t": guid(ent.TypeAPIKeyProfileTemplate, b.template.ID), "k": guid(ent.TypeAPIKey, h.a.apiKey.ID)})
		requireDenied(t, res, "openapi loadApiKeyProfileTemplate(B template)")

		res = h.openapi(b.saKey.Key, `query($id: ID) { apiKey(id: $id) { name } }`, map[string]any{"id": guid(ent.TypeAPIKey, h.a.apiKey.ID)})
		requireDenied(t, res, "openapi apiKey(A) with B key")
	})

	require.Equal(t, before, h.fingerprintB(), "company B data changed")
}

func TestHostOpsRejectForeignIDs(t *testing.T) {
	h := newIsoHarness(t)
	a, b := h.a, h.b
	admin := isoSubject{name: "company-admin", token: h.jwt(a.admin), project: a.project.ID}
	before := h.fingerprintB()

	cases := []struct {
		name  string
		query string
		vars  map[string]any
	}{
		{
			// editableUser / CanEditRole: a B system role must not be assignable to an A user.
			name:  "updateUser adds B role",
			query: `mutation($id: ID!, $r: ID!) { updateUser(id: $id, input: {addRoleIDs: [$r]}) { id } }`,
			vars:  map[string]any{"id": guid(ent.TypeUser, a.member.ID), "r": guid(ent.TypeRole, b.role.ID)},
		},
		{
			name:  "createUser with B role",
			query: `mutation($r: ID!) { createUser(input: {email: "new@a.example", password: "pw-123456", roleIDs: [$r]}) { id } }`,
			vars:  map[string]any{"r": guid(ent.TypeRole, b.role.ID)},
		},
		{
			name:  "updateRole on B role",
			query: `mutation($id: ID!) { updateRole(id: $id, input: {scopes: ["read_requests"]}) { id } }`,
			vars:  map[string]any{"id": guid(ent.TypeRole, b.role.ID)},
		},
		{
			// user_project.user_id is not checked by the company hook.
			name:  "addUserToProject adds B user to A project",
			query: `mutation($p: ID!, $u: ID!) { addUserToProject(input: {projectId: $p, userId: $u}) { id } }`,
			vars:  map[string]any{"p": guid(ent.TypeProject, a.project.ID), "u": guid(ent.TypeUser, b.member.ID)},
		},
		{
			name:  "addUserToProject with B project role",
			query: `mutation($p: ID!, $u: ID!, $r: ID!) { addUserToProject(input: {projectId: $p, userId: $u, roleIDs: [$r]}) { id } }`,
			vars:  map[string]any{"p": guid(ent.TypeProject, b.project.ID), "u": guid(ent.TypeUser, a.admin.ID), "r": guid(ent.TypeRole, b.projectRole.ID)},
		},
		{
			name:  "updateProjectUser with B project role",
			query: `mutation($p: ID!, $u: ID!, $r: ID!) { updateProjectUser(input: {projectId: $p, userId: $u, addRoleIDs: [$r]}) { id } }`,
			vars:  map[string]any{"p": guid(ent.TypeProject, a.project.ID), "u": guid(ent.TypeUser, a.member.ID), "r": guid(ent.TypeRole, b.projectRole.ID)},
		},
		{
			name:  "updateProjectUser on B membership",
			query: `mutation($p: ID!, $u: ID!) { updateProjectUser(input: {projectId: $p, userId: $u, scopes: ["write_requests"]}) { id } }`,
			vars:  map[string]any{"p": guid(ent.TypeProject, b.project.ID), "u": guid(ent.TypeUser, b.member.ID)},
		},
		{
			name:  "removeUserFromProject on B membership",
			query: `mutation($p: ID!, $u: ID!) { removeUserFromProject(input: {projectId: $p, userId: $u}) }`,
			vars:  map[string]any{"p": guid(ent.TypeProject, b.project.ID), "u": guid(ent.TypeUser, b.member.ID)},
		},
		{
			// ownsProject treats a company admin as owner of any project ID.
			name:  "createPersonalAPIKeyForUser in B project",
			query: `mutation($p: ID!, $u: ID!) { createPersonalAPIKeyForUser(input: {projectID: $p, userID: $u, name: "pwned"}) { key } }`,
			vars:  map[string]any{"p": guid(ent.TypeProject, b.project.ID), "u": guid(ent.TypeUser, b.member.ID)},
		},
		{
			name:  "updateModel with expectedVersion on B model",
			query: `mutation($id: ID!) { updateModel(id: $id, input: {name: "pwned"}, expectedVersion: "x") { id } }`,
			vars:  map[string]any{"id": guid(ent.TypeModel, b.model.ID)},
		},
		{
			name:  "createAPIKey in B project",
			query: `mutation($p: ID!) { createAPIKey(input: {name: "pwned", projectID: $p}) { id } }`,
			vars:  map[string]any{"p": guid(ent.TypeProject, b.project.ID)},
		},
		{
			name:  "createApiKeyProfileTemplate in B project",
			query: `mutation($p: ID!) { createApiKeyProfileTemplate(input: {name: "pwned", projectID: $p}, profile: {name: "pwned"}) { id } }`,
			vars:  map[string]any{"p": guid(ent.TypeProject, b.project.ID)},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := h.admin(admin, tc.query, tc.vars)
			requireDenied(t, res, tc.name)
			requireNoForeignData(t, res, tc.name)
		})
	}

	// Errors must not reveal whether B's object exists: the same call with a missing ID fails the same way.
	t.Run("foreign role is indistinguishable from a missing one", func(t *testing.T) {
		q := `mutation($id: ID!, $r: ID!) { updateUser(id: $id, input: {addRoleIDs: [$r]}) { id } }`
		foreign := h.admin(admin, q, map[string]any{"id": guid(ent.TypeUser, a.member.ID), "r": guid(ent.TypeRole, b.role.ID)})
		missing := h.admin(admin, q, map[string]any{"id": guid(ent.TypeUser, a.member.ID), "r": guid(ent.TypeRole, 999999)})
		require.NotEmpty(t, foreign.Errors)
		require.NotEmpty(t, missing.Errors)
		require.Equal(t, strings.ReplaceAll(missing.raw, "999999", fmt.Sprint(b.role.ID)), foreign.raw)
	})

	t.Run("project members without read_channels only see own company channels", func(t *testing.T) {
		member := isoSubject{name: "member", token: h.jwt(a.member), project: a.project.ID}
		res := h.admin(member, `{ allChannelSummarys { id name } }`, nil)
		require.Empty(t, res.Errors, res.raw)
		requireNoForeignData(t, res, "allChannelSummarys")
		require.Contains(t, res.raw, a.channel.Name)

		res = h.admin(member, `{ queryModels(input: {includeAllChannelModels: true}) { id } }`, nil)
		require.Empty(t, res.Errors, res.raw)

		res = h.admin(member, `{ queryModels(input: {}) { id } }`, nil)
		require.Empty(t, res.Errors, res.raw)
	})

	t.Run("playground rejects B channel", func(t *testing.T) {
		ctx := memberRequestContext(h, a.member, a)
		_, err := h.chans.AuthorizePlayground(ctx, b.channel.ID)
		require.Error(t, err)
		require.Contains(t, err.Error(), "permission denied")

		_, err = h.chans.AuthorizePlayground(ctx, a.channel.ID)
		require.NoError(t, err)
	})

	t.Run("checkProviderQuotas requires a direct platform admin", func(t *testing.T) {
		res := h.admin(admin, `mutation { checkProviderQuotas }`, nil)
		requireDenied(t, res, "checkProviderQuotas")
	})

	t.Run("prompt protection rules of B never apply to A requests", func(t *testing.T) {
		svc := biz.NewPromptProtectionRuleService(biz.PromptProtectionRuleServiceParams{Ent: h.db, CacheConfig: xcache.Config{Mode: xcache.ModeMemory}})
		t.Cleanup(svc.Stop)

		ctx := contexts.WithCompany(h.seed, contexts.CompanyScope{CompanyID: a.company.ID})
		rules, err := svc.ListEnabledRules(ctx)
		require.NoError(t, err)
		for _, r := range rules {
			require.Equal(t, a.company.ID, r.CompanyID, "rule %s of another company applies to A", r.Name)
		}
		require.NotEmpty(t, rules)
	})

	require.Equal(t, before, h.fingerprintB(), "company B data changed")
	require.Zero(t, h.db.UserRole.Query().Where(userrole.RoleIDIn(b.role.ID, b.projectRole.ID)).CountX(h.seed))
	require.Zero(t, h.db.UserProject.Query().Where(userproject.UserID(b.member.ID), userproject.ProjectID(a.project.ID)).CountX(h.seed))
	require.Zero(t, h.db.User.Query().Where(user.Email("new@a.example")).CountX(h.seed))
}

// memberRequestContext reproduces the context the admin middleware builds for u in project c.
func memberRequestContext(h *isoHarness, u *ent.User, c isoCompany) context.Context {
	h.t.Helper()

	loaded := h.db.User.Query().Where(user.ID(u.ID)).WithProjectUsers().WithRoles().OnlyX(h.seed)
	loaded.Edges.Company = c.company

	ctx := ent.NewContext(context.Background(), h.db)
	ctx = contexts.WithUser(ctx, loaded)
	ctx, err := authz.WithPrincipal(ctx, authz.Principal{Type: authz.PrincipalTypeUser, UserID: &loaded.ID})
	require.NoError(h.t, err)
	ctx = contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: c.company.ID})

	return contexts.WithProjectID(ctx, c.project.ID)
}

func TestDashboardAggregatesScopedToCompany(t *testing.T) {
	h := newIsoHarness(t)
	gql.InvalidateAllTimeTokenStatsCache()
	t.Cleanup(gql.InvalidateAllTimeTokenStatsCache)

	adminA := isoSubject{name: "admin-a", token: h.jwt(h.a.admin)}
	adminB := isoSubject{name: "admin-b", token: h.jwt(h.b.admin)}

	const query = `{
	  dashboardOverview { totalRequests requestStats { requestsToday } }
	  requestStats { requestsToday requestsThisMonth }
	  tokenStats { totalInputTokensToday totalInputTokensAllTime }
	  dailyRequestStats { count tokens }
	  requestStatsByChannel { channelName count }
	  requestStatsByModel { modelId count }
	  tokenStatsByChannel { channelName inputTokens }
	  costStatsByChannel { channelName cost }
	  requestStatsByAPIKey { apiKeyName count }
	  fastestChannels(input: {timeWindow: "day"}) { channelName requestCount }
	  fastestModels(input: {timeWindow: "day"}) { modelId modelName requestCount }
	  modelPerformanceStats { modelId requestCount }
	  channelPerformanceStats { channelName requestCount }
	  channelSuccessRates { channelName totalCount }
	}`

	// B first, so any result cached under a company-less key would be served to A.
	resB := h.admin(adminB, query, nil)
	require.Empty(t, resB.Errors, resB.raw)

	res := h.admin(adminA, query, nil)
	require.Empty(t, res.Errors, res.raw)
	requireNoForeignData(t, res, "dashboard")

	num := func(path ...string) float64 {
		t.Helper()
		var cur any = res.Data
		for _, p := range path {
			m, ok := cur.(map[string]any)
			require.True(t, ok, "path %v in %s", path, res.raw)
			cur = m[p]
		}
		v, ok := cur.(float64)
		require.True(t, ok, "path %v is %T in %s", path, cur, res.raw)

		return v
	}
	sumList := func(field, key string) float64 {
		t.Helper()
		items, ok := res.Data[field].([]any)
		require.True(t, ok, "%s in %s", field, res.raw)
		total := 0.0
		for _, it := range items {
			total += it.(map[string]any)[key].(float64)
		}

		return total
	}

	// A has exactly one request (100 input tokens, cost 1); B has seven.
	require.EqualValues(t, 1, num("dashboardOverview", "totalRequests"))
	require.EqualValues(t, 1, num("requestStats", "requestsToday"))
	require.EqualValues(t, 100, num("tokenStats", "totalInputTokensToday"))
	require.EqualValues(t, 100, num("tokenStats", "totalInputTokensAllTime"))
	require.EqualValues(t, 1, sumList("dailyRequestStats", "count"))
	require.EqualValues(t, 1, sumList("requestStatsByChannel", "count"))
	require.EqualValues(t, 1, sumList("requestStatsByModel", "count"))
	require.EqualValues(t, 100, sumList("tokenStatsByChannel", "inputTokens"))
	require.EqualValues(t, 1, sumList("costStatsByChannel", "cost"))
	require.EqualValues(t, 1, sumList("requestStatsByAPIKey", "count"))
	require.EqualValues(t, 1, sumList("fastestChannels", "requestCount"))
	require.EqualValues(t, 1, sumList("fastestModels", "requestCount"))
	require.EqualValues(t, 1, sumList("modelPerformanceStats", "requestCount"))
	require.EqualValues(t, 1, sumList("channelPerformanceStats", "requestCount"))
	require.EqualValues(t, 1, sumList("channelSuccessRates", "totalCount"))

	// And B, queried again after A, still sees only its own seven.
	resB = h.admin(adminB, `{ tokenStats { totalInputTokensAllTime } fastestModels(input: {timeWindow: "day"}) { requestCount } }`, nil)
	require.Empty(t, resB.Errors, resB.raw)
	require.Contains(t, resB.raw, `"totalInputTokensAllTime":700`)
	require.Contains(t, resB.raw, `"requestCount":7`)
}

func TestRoutingNeverCrossesCompany(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newPostgresClient(t)
	if db == nil {
		db = enttest.NewEntClient(t, "sqlite3", "file:company_isolation_routing?mode=memory&_fk=0")
		t.Cleanup(func() { _ = db.Close() })
	}
	seed := authz.WithTestBypass(ent.NewContext(t.Context(), db))

	calls := new(atomic.Int32)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, codexFixtureEvents)
	}))
	t.Cleanup(upstream.Close)

	newChannel := func(ctx context.Context, name string, status channel.Status) *ent.Channel {
		return db.Channel.Create().SetName(name).SetType(channel.TypeCodex).SetStatus(status).SetBaseURL(upstream.URL).
			SetEndpoints([]objects.ChannelEndpoint{{APIFormat: "openai/responses", Transport: objects.ChannelEndpointTransportHTTP}}).
			SetCredentials(objects.ChannelCredentials{APIKey: "upstream"}).SetDefaultTestModel("gpt-4o").
			SetSupportedModels([]string{"gpt-4o"}).SaveX(ctx)
	}

	coA := db.Company.Create().SetName("A").SaveX(seed)
	coB := db.Company.Create().SetName("B").SaveX(seed)
	ctxA := contexts.WithCompany(seed, contexts.CompanyScope{CompanyID: coA.ID})
	ctxB := contexts.WithCompany(seed, contexts.CompanyScope{CompanyID: coB.ID})

	ownerA := db.User.Create().SetEmail("owner@a.invalid").SetPassword("x").SetIsOwner(true).SaveX(ctxA)
	projA := db.Project.Create().SetName("dept-a").SaveX(ctxA)
	keyA := db.APIKey.Create().SetName("key-a").SetKey("ah-routing-a").SetUserID(ownerA.ID).SetProjectID(projA.ID).
		SetType(apikey.TypeUser).SaveX(ctxA)
	chA := newChannel(ctxA, "a-disabled", channel.StatusDisabled)
	chB := newChannel(ctxB, "b-enabled", channel.StatusEnabled)

	h := &codexRouteHarness{db: db, ctx: seed}
	cache := xcache.Config{Mode: xcache.ModeMemory}
	h.system = biz.NewSystemService(biz.SystemServiceParams{Ent: db, CacheConfig: cache})
	h.channels = biz.NewChannelServiceForTest(db)
	t.Cleanup(h.channels.Stop)
	builtB, err := h.channels.GetChannel(seed, chB.ID)
	require.NoError(t, err)
	// The process-wide cache holds every company's enabled channels; only B's gpt-4o is enabled.
	h.channels.SetEnabledChannelsForTest([]*biz.Channel{builtB})

	projects := biz.NewProjectService(biz.ProjectServiceParams{Ent: db, CacheConfig: cache})
	keys := biz.NewAPIKeyService(biz.APIKeyServiceParams{Ent: db, CacheConfig: cache, ProjectService: projects, KeyPrefix: "ah"})
	t.Cleanup(keys.Stop)
	auth := biz.NewAuthService(biz.AuthServiceParams{Ent: db, SystemService: h.system, APIKeyService: keys})
	models := biz.NewModelService(biz.ModelServiceParams{ModelCache: biz.NewModelCacheService(biz.ModelCacheServiceParams{Ent: db}), Ent: db, SystemService: h.system, ChannelService: h.channels})
	openAI, _ := setupCodexResponseHandlers(t, h, models)

	router := gin.New()
	router.Use(middleware.WithEntClient(db))
	v1 := router.Group("/v1", middleware.WithAPIKeyConfig(auth, nil), middleware.WithTimeout(5*time.Second))
	v1.POST("/responses", openAI.CreateResponse)

	send := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-4o","input":"hi"}`))
		req.Header.Set("Authorization", "Bearer "+keyA.Key)
		req.Header.Set("Content-Type", "application/json")
		result := httptest.NewRecorder()
		router.ServeHTTP(result, req)

		return result
	}

	// A has no enabled channel: the request fails instead of falling back to B's same-name channel.
	result := send()
	require.NotEqual(t, http.StatusOK, result.Code, result.Body.String())
	require.Contains(t, result.Body.String(), "error")
	require.Zero(t, calls.Load(), "A's request reached B's upstream")
	require.Zero(t, db.RequestExecution.Query().Where(requestexecution.ChannelID(chB.ID)).CountX(seed))
	require.Zero(t, db.Request.Query().Where(request.ChannelID(chB.ID)).CountX(seed))

	// Control: once A's own channel is enabled, the same request routes to it.
	db.Channel.UpdateOneID(chA.ID).SetStatus(channel.StatusEnabled).ExecX(seed)
	builtA, err := h.channels.GetChannel(seed, chA.ID)
	require.NoError(t, err)
	h.channels.SetEnabledChannelsForTest([]*biz.Channel{builtA, builtB})

	result = send()
	require.Equal(t, http.StatusOK, result.Code, result.Body.String())
	require.EqualValues(t, 1, calls.Load())
	require.Zero(t, db.RequestExecution.Query().Where(requestexecution.ChannelID(chB.ID)).CountX(seed))
	require.Positive(t, db.RequestExecution.Query().Where(requestexecution.ChannelID(chA.ID)).CountX(seed))
}
