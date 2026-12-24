// 职责: 校验上下文查看权限，记录不含正文的审计事件。
// 关联文件:
//   internal/server/biz/project.go
//   internal/authz/scope.go
//   internal/server/biz/ri_context_privacy_test.go
// 注意事项: 不替代 Ent 数据行可见性检查；审计事件只记录视图与索引，不记录正文。

package biz

import (
	"context"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/log"
	"github.com/looplj/axonhub/internal/scopes"
)

func riCanInspect(ctx context.Context) bool {
	p, ok := authz.GetPrincipal(ctx)
	if !ok {
		return false
	}
	if p.Type == authz.PrincipalTypeTest {
		return authz.IsBypassActive(ctx)
	}
	project, selected := contexts.GetProjectID(ctx)
	user, present := contexts.GetUser(ctx)
	_, key := contexts.GetAPIKey(ctx)
	if p.Type != authz.PrincipalTypeUser || p.UserID == nil || !present || user == nil || user.ID <= 0 || *p.UserID != user.ID || key || !selected || project <= 0 {
		return false
	}
	// The Developer preset also has write_requests; managing users and roles is admin-only.
	return authz.HasScope(ctx, scopes.ScopeReadRequests) && authz.HasScope(ctx, scopes.ScopeWriteRoles) && authz.HasScope(ctx, scopes.ScopeWriteUsers)
}

func riAuditContent(ctx context.Context, requestID, index int, view string, allowed bool) {
	p, _ := authz.GetPrincipal(ctx)
	uid := 0
	if p.UserID != nil {
		uid = *p.UserID
	}
	projectID, _ := contexts.GetProjectID(ctx)
	switch view {
	case "block", "request", "response", "tool_diagnostic":
	default:
		view = "unknown"
	}
	log.Info(ctx, "round_insights.content_access", log.Int("user_id", uid), log.Int("project_id", projectID), log.Int("request_id", requestID), log.Int("block_index", index), log.String("view", view), log.Bool("allowed", allowed))
}
