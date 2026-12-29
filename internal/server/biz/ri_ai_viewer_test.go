// 职责: 验证平台管理员查看其他公司、以及插件代理时，只能看已有诊断，不会触发新的调用；预热不处理无部门的请求。
// 关联文件:
//   internal/server/biz/ri_ai_advisor.go
//   internal/server/biz/ri_preheat.go
//   internal/server/biz/ri_ai_test.go

package biz

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz/identity"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
)

func TestRIAIReadOnlyViewers(t *testing.T) {
	viewers := map[string]func(t *testing.T) context.Context{
		"foreign_admin": func(*testing.T) context.Context {
			ctx := contexts.WithCompany(context.Background(), contexts.CompanyScope{CompanyID: 1, Foreign: true})

			return contexts.WithUser(ctx, &ent.User{ID: 7, CompanyID: 3, IsOwner: true, IsPlatformAdmin: true})
		},
		"plugin": func(t *testing.T) context.Context {
			view := &ent.User{ID: 1, CompanyID: 1}
			ctx, err := identity.WithPrincipal(context.Background(), identity.Principal{Type: identity.PrincipalTypeUser, UserID: &view.ID})
			require.NoError(t, err)
			ctx, err = identity.Delegate(ctx, view.ID, 5, nil, view)
			require.NoError(t, err)

			return contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: 1})
		},
	}

	for name, viewer := range viewers {
		t.Run(name, func(t *testing.T) {
			up := newRIAIUpstream(t)
			svc, admin := newRIAIService(t, up)
			ctx := viewer(t)

			var c riAICounters

			// Nothing stored: no analysis, no call.
			none, err := riAIAdviseCounted(svc, ctx, riAITestScope, riAISmallAtt(100000), nil, &c)
			require.NoError(t, err)
			require.Equal(t, RoundAIAdviceDisabled, none.Status)
			require.Zero(t, c.att.Load())
			require.Zero(t, up.calls.Load())

			stored := riAIWait(t, svc, admin, riAITestScope, riAISmallAtt(100000))
			require.Equal(t, RoundAIAdviceReady, stored.Status)
			require.EqualValues(t, 1, up.calls.Load())

			same, err := riAIAdviseCounted(svc, ctx, riAITestScope, riAISmallAtt(100000), nil, &c)
			require.NoError(t, err)
			require.Equal(t, RoundAIAdviceReady, same.Status)
			require.False(t, same.Stale)
			require.Equal(t, stored.Items, same.Items)

			// The round grew far past the debounce threshold; the company's own staff would trigger a new call.
			older, err := riAIAdviseCounted(svc, ctx, riAITestScope, riAISmallAtt(900000), nil, &c)
			require.NoError(t, err)
			require.Equal(t, RoundAIAdviceReady, older.Status)
			require.True(t, older.Stale)
			require.Equal(t, stored.Items, older.Items)

			require.Zero(t, c.att.Load())
			require.Zero(t, svc.aiInflight.Load())
			require.EqualValues(t, 1, up.calls.Load())
		})
	}
}

func TestRIAIPreheatSkipsProjectless(t *testing.T) {
	f := newRoundFixture(t)
	f.t0 = time.Now().UTC().Add(-time.Hour)
	tr := f.trace(f.projA, "t", trace.KindUser)
	own := f.call(f.projA, tr, callSpec{agent: "deepseek-harness", status: request.StatusCompleted, latency: 1})
	f.call(0, tr, callSpec{agent: "deepseek-harness", status: request.StatusCompleted, latency: 1})

	rows, err := riPreheatRows(context.Background(), f.client, time.Time{}, time.Now(), 0)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, own.ID, rows[0].ID)
}
