// 职责: 验证平台级 scope、平台公司判定、平台实体拒绝规则和 RequirePlatformAdmin 只在平台公司生效。
// 关联文件:
//   internal/scopes/platform.go
//   internal/scopes/rule.go
//   internal/scopes/delegated_user.go

package scopes

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz/identity"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/privacy"
)

var (
	testPlatformCompany = &ent.Company{ID: 1, Name: "Platform", IsPlatform: true}
	testCustomerCompany = &ent.Company{ID: 2, Name: "Customer", IsPlatform: false}
)

func companyUser(id int, co *ent.Company, owner bool, userScopes ...string) *ent.User {
	u := &ent.User{ID: id, IsOwner: owner, Scopes: userScopes}
	if co != nil {
		u.CompanyID = co.ID
		u.Edges.Company = co
	}

	return u
}

func TestPlatformScopesOnlyInPlatformCompany(t *testing.T) {
	customerOwner := companyUser(1, testCustomerCompany, true)
	require.False(t, HasSystemScope(customerOwner, ScopeWriteSettings))
	require.True(t, HasSystemScope(customerOwner, ScopeWriteChannels))

	for _, s := range PlatformScopes {
		require.False(t, HasSystemScope(customerOwner, s), s)
	}

	customerGranted := companyUser(2, testCustomerCompany, false, string(ScopeWriteSettings), string(ScopeReadDataStorages))
	require.False(t, HasSystemScope(customerGranted, ScopeWriteSettings))
	require.False(t, HasSystemScope(customerGranted, ScopeReadDataStorages))

	customerRole := companyUser(3, testCustomerCompany, false)
	customerRole.Edges.Roles = []*ent.Role{{ID: 1, Scopes: []string{string(ScopeWritePlugins)}}}
	require.False(t, HasSystemScope(customerRole, ScopeWritePlugins))

	platformEmployee := companyUser(4, testPlatformCompany, false, string(ScopeWriteSettings))
	require.True(t, HasSystemScope(platformEmployee, ScopeWriteSettings))
	require.False(t, HasSystemScope(platformEmployee, ScopeReadPlugins))

	platformOwner := companyUser(5, testPlatformCompany, true)
	require.True(t, HasSystemScope(platformOwner, ScopeWriteDataStorages))

	// Without a loaded company the user is not known to be in the platform company.
	noCompany := companyUser(6, nil, true)
	require.False(t, HasSystemScope(noCompany, ScopeWriteSettings))
	require.True(t, HasSystemScope(noCompany, ScopeWriteChannels))
}

func TestIsPlatformScope(t *testing.T) {
	for _, s := range []ScopeSlug{ScopeReadSettings, ScopeWriteSettings, ScopeReadDataStorages, ScopeWriteDataStorages, ScopeReadPlugins, ScopeWritePlugins} {
		require.True(t, IsPlatformScope(s), s)
	}

	for _, s := range []ScopeSlug{ScopeReadChannels, ScopeWriteChannels, ScopeReadUsers, ScopeWriteAPIKeys, ScopeReadDashboard} {
		require.False(t, IsPlatformScope(s), s)
	}
}

func TestIsPlatformCompanyAPIKey(t *testing.T) {
	platformCreator := companyUser(1, testPlatformCompany, false)
	customerCreator := companyUser(2, testCustomerCompany, true)

	require.True(t, IsPlatformCompanyAPIKey(&ent.APIKey{UserID: 1, Edges: ent.APIKeyEdges{User: platformCreator}}))
	require.False(t, IsPlatformCompanyAPIKey(&ent.APIKey{UserID: 2, Edges: ent.APIKeyEdges{User: customerCreator}}))
	require.False(t, IsPlatformCompanyAPIKey(&ent.APIKey{UserID: 1}))
	require.False(t, IsPlatformCompanyAPIKey(&ent.APIKey{UserID: 9, Edges: ent.APIKeyEdges{User: platformCreator}}))
	require.False(t, IsPlatformCompanyAPIKey(nil))
}

func TestAPIKeyPlatformScopeOnlyInPlatformCompany(t *testing.T) {
	scopesWithStorage := []string{string(ScopeReadDataStorages)}
	customerKey := &ent.APIKey{ID: 1, UserID: 2, Scopes: scopesWithStorage, Edges: ent.APIKeyEdges{User: companyUser(2, testCustomerCompany, true)}}
	platformKey := &ent.APIKey{ID: 2, UserID: 1, Scopes: scopesWithStorage, Edges: ent.APIKeyEdges{User: companyUser(1, testPlatformCompany, false)}}

	rule := APIKeyScopeQueryRule(ScopeReadDataStorages)
	require.ErrorIs(t, rule.EvalQuery(contexts.WithAPIKey(context.Background(), customerKey), &mockQuery{}), privacy.Deny)
	require.ErrorIs(t, rule.EvalQuery(contexts.WithAPIKey(context.Background(), platformKey), &mockQuery{}), privacy.Allow)
}

func TestPlatformCompanyRule(t *testing.T) {
	rule := PlatformCompanyRule()

	customerOwner := contexts.WithUser(context.Background(), companyUser(1, testCustomerCompany, true))
	require.ErrorIs(t, rule.EvalQuery(customerOwner, &mockQuery{}), privacy.Deny)
	require.ErrorIs(t, rule.EvalMutation(customerOwner, &mockMutation{}), privacy.Deny)

	// The deny must win over OwnerRule on platform-level entities.
	policy := Policy{
		Query:    QueryPolicy{PlatformCompanyRule(), OwnerRule()},
		Mutation: MutationPolicy{PlatformCompanyRule(), OwnerRule()},
	}
	require.ErrorIs(t, policy.EvalQuery(customerOwner, &mockQuery{}), privacy.Deny)
	require.ErrorIs(t, policy.EvalMutation(customerOwner, &mockMutation{}), privacy.Deny)

	platformOwner := contexts.WithUser(context.Background(), companyUser(2, testPlatformCompany, true))
	require.ErrorIs(t, rule.EvalQuery(platformOwner, &mockQuery{}), privacy.Skip)
	require.ErrorIs(t, policy.EvalQuery(platformOwner, &mockQuery{}), privacy.Allow)

	// No user principal (API key, system, background): this rule does not decide.
	require.ErrorIs(t, rule.EvalQuery(context.Background(), &mockQuery{}), privacy.Skip)

	// Plugin-delegated views keep the real user's company.
	view := DelegatedUserView(companyUser(3, testCustomerCompany, true), []string{string(ScopeReadSettings)})
	delegated := delegatedPluginContext(t, view, []string{string(ScopeReadSettings)})
	require.ErrorIs(t, rule.EvalQuery(delegated, &mockQuery{}), privacy.Deny)
}

func TestDelegatedUserViewKeepsCompanyDropsPlatformAdmin(t *testing.T) {
	admin := companyUser(1, testPlatformCompany, true)
	admin.IsPlatformAdmin = true

	view := DelegatedUserView(admin, []string{string(ScopeReadChannels)})
	require.False(t, view.IsPlatformAdmin)
	require.True(t, IsPlatformCompanyUser(view))
	require.True(t, admin.IsPlatformAdmin)
}

func TestRequirePlatformAdmin(t *testing.T) {
	admin := companyUser(1, testPlatformCompany, true)
	admin.IsPlatformAdmin = true

	ctx := contexts.WithUser(context.Background(), admin)
	require.NoError(t, RequirePlatformAdmin(ctx))

	foreign := contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: testCustomerCompany.ID, Foreign: true})
	requirePermissionDenied(t, RequirePlatformAdmin(foreign))

	requirePermissionDenied(t, RequirePlatformAdmin(contexts.WithUser(context.Background(), companyUser(2, testPlatformCompany, true))))
	requirePermissionDenied(t, RequirePlatformAdmin(contexts.WithUser(context.Background(), companyUser(3, testCustomerCompany, true))))
	requirePermissionDenied(t, RequirePlatformAdmin(context.Background()))

	requirePermissionDenied(t, RequirePlatformAdmin(delegatedPluginContext(t, admin, nil)))
}

// delegatedPluginContext pins view as a plugin delegation of its own user ID.
func delegatedPluginContext(t *testing.T, view *ent.User, grants []string) context.Context {
	t.Helper()
	ctx, err := identity.WithPrincipal(context.Background(), identity.Principal{Type: identity.PrincipalTypeUser, UserID: &view.ID})
	require.NoError(t, err)
	ctx, err = identity.Delegate(ctx, view.ID, 7, grants, view)
	require.NoError(t, err)

	return contexts.WithUser(ctx, view)
}

func requirePermissionDenied(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	require.Contains(t, err.Error(), "permission denied")
	require.False(t, errors.Is(err, privacy.Allow))
}

func TestRequireCompanyAdmin(t *testing.T) {
	scoped := func(u *ent.User, scope contexts.CompanyScope) context.Context {
		return contexts.WithUser(contexts.WithCompany(context.Background(), scope), u)
	}
	customer := contexts.CompanyScope{CompanyID: testCustomerCompany.ID}
	platform := contexts.CompanyScope{CompanyID: testPlatformCompany.ID}

	companyID, err := RequireCompanyAdmin(scoped(companyUser(1, testCustomerCompany, true), customer))
	require.NoError(t, err)
	require.Equal(t, testCustomerCompany.ID, companyID)

	departmentAdmin := companyUser(2, testCustomerCompany, false)
	departmentAdmin.Edges.ProjectUsers = []*ent.UserProject{{ProjectID: 1, IsOwner: true}}

	platformAdmin := companyUser(3, testPlatformCompany, false)
	platformAdmin.IsPlatformAdmin = true

	viewer := companyUser(4, testPlatformCompany, true)
	viewer.IsPlatformAdmin = true

	owner := companyUser(5, testCustomerCompany, true)

	for name, ctx := range map[string]context.Context{
		"employee":                  scoped(companyUser(6, testCustomerCompany, false), customer),
		"department admin":          scoped(departmentAdmin, customer),
		"platform admin, not owner": scoped(platformAdmin, platform),
		"viewing another company":   scoped(viewer, contexts.CompanyScope{CompanyID: testCustomerCompany.ID, Foreign: true}),
		"plugin":                    contexts.WithCompany(delegatedPluginContext(t, owner, nil), customer),
		"service account key":       contexts.WithAPIKey(contexts.WithCompany(context.Background(), customer), &ent.APIKey{ID: 1}),
		"no company":                contexts.WithUser(context.Background(), owner),
		"owner of another company":  scoped(owner, platform),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := RequireCompanyAdmin(ctx)
			requirePermissionDenied(t, err)
		})
	}
}
