// 职责: 验证 Codex 目录源渠道按平台配置做 host 读取，客户公司请求也能拿到目录元数据。
// 关联文件:
//   internal/server/biz/codex_catalog.go
//   internal/server/biz/system_codex.go
//   internal/contexts/company.go

package biz

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/objects"
)

func TestCodexCatalogSourceReadForCustomerCompany(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"models":[{"slug":"A"}]}`))
	}))
	defer upstream.Close()

	db := enttest.NewEntClient(t, "sqlite3", "file:codex-catalog-company?mode=memory&_fk=0")
	defer db.Close()

	seed := authz.WithTestBypass(ent.NewContext(t.Context(), db))
	platform := db.Company.Create().SetName("platform").SetIsPlatform(true).SaveX(seed)
	customer := db.Company.Create().SetName("customer").SaveX(seed)
	source := db.Channel.Create().SetName("catalog").SetType(channel.TypeCodex).SetStatus(channel.StatusDisabled).
		SetDefaultTestModel("test").SetSupportedModels([]string{"test"}).SetBaseURL(upstream.URL).
		SetCredentials(objects.ChannelCredentials{APIKey: "source-key"}).SetCompanyID(platform.ID).SaveX(seed)

	customerCtx := contexts.WithCompany(seed, contexts.CompanyScope{CompanyID: customer.ID})

	catalog, err := NewChannelServiceForTest(db).FetchCodexCatalog(customerCtx, source.ID, "")
	require.NoError(t, err)
	raw, err := catalog.Intersect([]string{"A"})
	require.NoError(t, err)
	require.JSONEq(t, `{"models":[{"slug":"A"}]}`, string(raw))
	require.NotContains(t, string(raw), "source-key")
}
