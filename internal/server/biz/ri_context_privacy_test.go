// 职责: 覆盖上下文查看的身份、项目边界与原文返回的截断与名字规则。
// 关联文件:
//   internal/server/biz/ri_context_privacy.go
//   internal/server/biz/project.go

package biz

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/role"
)

func TestRIPrivacyInspect(t *testing.T) {
	bg := context.Background()
	require.False(t, riCanInspect(bg))
	require.False(t, riCanInspect(authz.NewSystemContext(bg)))
	require.False(t, riCanInspect(authz.NewTestContext(bg)))
	require.True(t, riCanInspect(authz.WithTestBypass(bg)))
	project := 11
	base := contexts.WithProjectID(authz.NewUserContext(bg, 7), project)
	user := &ent.User{ID: 7, IsOwner: true}
	ctx := contexts.WithUser(base, user)
	require.True(t, riCanInspect(ctx))
	require.False(t, riCanInspect(contexts.WithUser(authz.NewUserContext(bg, 7), user)))
	require.False(t, riCanInspect(contexts.WithUser(contexts.WithProjectID(authz.NewUserContext(bg, 6), project), user)))
	user.IsOwner = false
	user.Scopes = []string{"read_requests", "write_requests"}
	require.False(t, riCanInspect(ctx))
	user.Scopes = nil
	user.Edges.ProjectUsers = []*ent.UserProject{{ProjectID: project, IsOwner: true}}
	require.True(t, riCanInspect(ctx))
	user.Edges.ProjectUsers[0].IsOwner = false
	user.Edges.Roles = []*ent.Role{{Level: role.LevelProject, ProjectID: &project, Scopes: []string{"write_roles", "write_users", "read_requests"}}}
	require.True(t, riCanInspect(ctx))
	require.False(t, riCanInspect(contexts.WithProjectID(ctx, project+1)))
	user.Edges.Roles[0].Scopes = []string{"write_roles", "write_users"}
	require.False(t, riCanInspect(ctx))
	riAuditContent(ctx, 1, 0, "request", false)
}

func TestRITruncate(t *testing.T) {
	s, cut := riTruncate("abc", 10)
	require.Equal(t, "abc", s)
	require.False(t, cut)
	s, cut = riTruncate(strings.Repeat("库", 4), 7) // 每个字 3 字节
	require.Equal(t, "库库", s)
	require.True(t, cut)
	require.True(t, utf8.ValidString(s))
	s, cut = riTruncate("a\xffb"+strings.Repeat("x", 100), 50)
	require.True(t, cut)
	require.GreaterOrEqual(t, len(s), 47)
	require.LessOrEqual(t, len(s), 50)
}

func TestRISafeNameKeepsSensitiveWords(t *testing.T) {
	for _, n := range []string{"get_token", "read_secret", "load.env", "api_key_tool"} {
		require.Equal(t, n, riSafeName(n))
	}
	require.Equal(t, "", riSafeName("bad\nname"))
	require.Equal(t, "", riSafeName(strings.Repeat("a", 64)))
}

func TestRITruncateFourByteRune(t *testing.T) {
	s := "ab" + "😀" + "cd" // 😀 占 4 字节，位于 [2,6)
	for limit := 3; limit <= 5; limit++ {
		got, cut := riTruncate(s, limit)
		require.True(t, cut)
		require.Equal(t, "ab", got, limit)
		require.True(t, utf8.ValidString(got))
	}
	got, cut := riTruncate(s, 6)
	require.True(t, cut)
	require.Equal(t, "ab😀", got)
}
