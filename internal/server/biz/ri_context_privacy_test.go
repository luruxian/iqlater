// 职责: 覆盖上下文查看的身份、项目边界与嵌套报文脱敏。
// 关联文件:
//   internal/server/biz/ri_context_privacy.go
//   internal/server/biz/project.go

package biz

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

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

func TestRIPrivacyContent(t *testing.T) {
	safe := `{"messages":[{"role":"user","content":"请汇总库存"}],"usage":{"input_tokens":123,"output_tokens":50},"tools":[{"name":"read"}]}`
	result, hidden := riSanitizeContent(safe)
	require.False(t, hidden)
	require.JSONEq(t, safe, result)
	clean, _ := riSanitizeContent(`{"text":"CANARY@example.org","text":"ordinary"}`)
	require.NotContains(t, clean, "CANARY")
	for _, raw := range []string{
		`{"input":[{"type":"reasoning","summary":"CANARY"},{"type":"input_image","image_url":"CANARY"}],"text":"正常"}`,
		`{"arguments":"{\"api_key\":\"CANARY\",\"limit\":50}","input_tokens":123}`,
		`{"text":"testCANARY@example.org","reasoning_content":"CANARY","password":"CANARY","clientSecret":"CANARY"}`,
		`{"args":["--password","CANARY"],"metadata":{"authorization":"CANARY"}}`,
		`{"file_data":"CANARY","key":"CANARY","nested":[{"access_token":"CANARY"}]}`,
		`{"n":123456789123456789,"text":"账号密码是\nCANARY"}`,
		`{"type":"text","text":"-----BEGIN PRIVATE KEY-----\nCANARY\n-----END PRIVATE KEY-----"}`,
		`{"channel":"analysis","text":"CANARY"}`,
		`{"name":"X-API-Key","value":"CANARY"}`,
		`{"thought":true,"text":"CANARY"}`,
		`{"data":"data: {\"type\":\"reasoning\",\"text\":\"CANARY\"}"}`,
		`{"body":"postgres://user:CANARY@localhost/db"}`,
		`{"text":"<think>CANARY</think>"}`,
		`{"text":"data:image/png;base64,CANARY"}`,
		`{"data":"` + strings.Repeat("CANARY", 50) + `"}`,
	} {
		out, changed := riSanitizeContent(raw)
		require.True(t, changed)
		require.True(t, json.Valid([]byte(out)))
		require.NotContains(t, out, "CANARY")
	}
	for _, raw := range []string{"密码：\nCANARY", "Authorization: Bearer CANARY", "CANARY@example.org", "\x00CANARY", "token=CANARY", "sk-CANARY000001"} {
		out, changed := riSanitizeContent(raw)
		require.True(t, changed)
		require.NotContains(t, out, "CANARY")
	}
}
