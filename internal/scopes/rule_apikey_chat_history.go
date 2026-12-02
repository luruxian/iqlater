// 职责: 限定 API Key 读取履历表时只能看到 Key 创建者本人的行，并提供成员规则共用的 chat 类型按 user_id 过滤的辅助函数。
// 关联文件:
//   internal/scopes/rule_apikey_scope.go
//   internal/scopes/rule_user_project_scope_requests.go
//   internal/ent/schema/chat_conversation.go
// 注意事项:
//   比 APIKeyProjectScopeReadRule 更严：对话内容比请求元数据敏感，Key 不能读同事的履历。
//   user_id 为空的反馈（模型评估）按 user_id 过滤后对 Key 不可见。
//   非 chat 类型返回 Skip；新增 chat_* 表要在 restrictChatToUser 里加 case，否则 Key 读不到。

package scopes

import (
	"context"

	"entgo.io/ent/entql"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/chatconversation"
	"github.com/looplj/axonhub/internal/ent/chatllmrequest"
	"github.com/looplj/axonhub/internal/ent/chatmessage"
	"github.com/looplj/axonhub/internal/ent/privacy"
)

// restrictChatToUser narrows a chat history query to rows owned by userID: by user_id on the
// conversation, LLM request and feedback tables, and through the parent conversation or LLM request
// on the child tables. It returns false when q is not a chat history filter.
func restrictChatToUser(q privacy.Filter, userID int) bool {
	switch q := q.(type) {
	case *ent.ChatConversationFilter:
		q.WhereUserID(entql.IntEQ(userID))
	case *ent.ChatLLMRequestFilter:
		q.WhereUserID(entql.IntEQ(userID))
	case *ent.ChatFeedbackFilter:
		q.WhereUserID(entql.IntEQ(userID))
	case *ent.ChatMessageFilter:
		q.WhereHasConversationWith(chatconversation.UserID(userID))
	case *ent.ChatAttachmentFilter:
		q.WhereHasMessageWith(chatmessage.HasConversationWith(chatconversation.UserID(userID)))
	case *ent.ChatLLMAttemptFilter:
		q.WhereHasLlmRequestWith(chatllmrequest.UserID(userID))
	case *ent.ChatClassificationFilter:
		q.WhereHasLlmRequestWith(chatllmrequest.UserID(userID))
	default:
		return false
	}

	return true
}

// APIKeyCreatorChatHistoryReadRule lets an API key read chat history of its own department, limited to
// rows of the key's creator. A key without the required scope or without a creator is denied; other
// resource types are skipped.
func APIKeyCreatorChatHistoryReadRule(requiredScope ScopeSlug) privacy.QueryRule {
	return privacy.FilterFunc(func(ctx context.Context, q privacy.Filter) error {
		apiKey, err := getAPIKeyFromContext(ctx)
		if err != nil {
			return err
		}

		if !hasScope(apiKey.Scopes, string(requiredScope)) {
			return privacy.Denyf("API key %d does not have required scope: %s", apiKey.ID, requiredScope)
		}

		pf, ok := q.(ProjectOwnedFilter)
		if !ok {
			return privacy.Skipf("Not a project-owned query")
		}

		if apiKey.UserID == 0 {
			return privacy.Denyf("API key %d has no creator", apiKey.ID)
		}

		pf.WhereProjectID(entql.IntEQ(apiKey.ProjectID))

		if !restrictChatToUser(q, apiKey.UserID) {
			return privacy.Skipf("Not a chat history query")
		}

		return privacy.Allowf("API key %d can query chat history of user %d in project %d", apiKey.ID, apiKey.UserID, apiKey.ProjectID)
	})
}
