// 职责: 验证插件界面、委托调用和插件 KV 只对平台公司用户开放，其他公司用户一律 permission denied。
// 关联文件:
//   internal/server/gql/plugin_call.go
//   internal/server/gql/plugin_fetch.go
//   internal/server/gql/plugin_ui.go
//   internal/server/gql/plugin_view.go
//   internal/scopes/platform.go

package gql

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/server/plugin"
)

func TestPluginCallRejectedOutsidePlatformCompany(t *testing.T) {
	fx := newPluginEndpointFixture(t, "plugin_call_company")
	ctx := fx.setupCtx
	require.NoError(t, fx.manager.Enable(ctx, fx.pages.ID, []string{"read_channels"}, nil))

	customer := fx.db.Company.Create().SetName("Customer").SaveX(ctx)
	customerOwner := fx.db.User.Create().
		SetEmail(fmt.Sprintf("customer-owner-%d@example.com", time.Now().UnixNano())).
		SetPassword("x").
		SetStatus(user.StatusActivated).
		SetIsOwner(true).
		SetCompanyID(customer.ID).
		SaveX(ctx)
	customerToken, err := fx.auth.GenerateJWTToken(ctx, customerOwner)
	require.NoError(t, err)

	// Platform-company users keep the existing scope checks.
	code, payload, raw := fx.postPlugin(fx.ownerToken, pluginPagesID, `mutation { setPluginKV(key:"k",value:"v") { value } }`)
	require.Equal(t, http.StatusOK, code, raw)
	require.NotContains(t, payload, "errors", raw)
	_, payload, raw = fx.postPlugin(fx.readerToken, pluginPagesID, `{ pluginKV(key:"k") { value } }`)
	require.NotContains(t, payload, "errors", raw)
	_, payload, raw = fx.postPlugin(fx.readerToken, pluginPagesID, `mutation { setPluginKV(key:"k",value:"bad") { value } }`)
	require.Equal(t, "FORBIDDEN", graphqlErrorCode(t, payload), raw)

	// Customer-company owner: plugin delegation, KV reads and writes are all rejected.
	for _, query := range []string{
		`{ __typename }`,
		`{ pluginKV(key:"k") { value } }`,
		`mutation { setPluginKV(key:"k",value:"x") { value } }`,
		`mutation { deletePluginKV(key:"k") }`,
	} {
		code, _, raw = fx.postPlugin(customerToken, pluginPagesID, query)
		require.Equal(t, http.StatusForbidden, code, raw)
		require.Contains(t, raw, "permission denied")
	}

	code, _, raw = fx.postFetch(customerToken, pluginPagesID, map[string]any{"url": "https://example.com"}, "")
	require.Equal(t, http.StatusForbidden, code, raw)
	require.Contains(t, raw, "permission denied")

	// Plugin entries, UI sessions and plugin management are platform-only.
	for _, query := range []string{
		`{ pluginUIEntries { pages { key } } }`,
		`{ plugins { id } }`,
		`mutation { createPluginUISession(pluginID: "` + pluginPagesID + `", entry: "ui/page.html") { token } }`,
	} {
		_, payload, raw = fx.postAdmin(customerToken, query)
		require.Contains(t, graphqlErrorMessage(t, payload), "permission denied", raw)
	}

	kv, err := fx.manager.KVGet(ctx, pluginPagesID, fx.pages.ID, "", "k")
	require.NoError(t, err)
	require.Equal(t, "v", kv.Value)

	// The resolver-side guard also refuses a bound plugin call for a customer-company user.
	call := plugin.Call{ManifestID: pluginPagesID, InstallationID: fx.pages.ID, KVWritable: true}
	customerCtx := contexts.WithUser(plugin.WithCall(context.Background(), call), &ent.User{
		ID: customerOwner.ID, IsOwner: true, CompanyID: customer.ID, Edges: ent.UserEdges{Company: customer},
	})
	_, err = pluginCallFromContext(customerCtx)
	require.ErrorContains(t, err, "permission denied")
}
