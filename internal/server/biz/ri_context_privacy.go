// 职责: 校验上下文查看权限，脱敏单块与报文快照，记录不含正文的审计事件。
// 关联文件:
//   internal/server/biz/project.go
//   internal/authz/scope.go
//   internal/server/biz/ri_context_privacy_test.go
// 注意事项: 不替代 Ent 数据行可见性检查；必须传入未截断的完整值，保留隐藏推理块的类型。

package biz

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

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
	case "block", "request", "response":
	default:
		view = "unknown"
	}
	log.Info(ctx, "round_insights.content_access", log.Int("user_id", uid), log.Int("project_id", projectID), log.Int("request_id", requestID), log.Int("block_index", index), log.String("view", view), log.Bool("allowed", allowed))
}

const riHidden = "[REDACTED]"

var (
	riKeySep       = regexp.MustCompile(`[^\p{L}\p{N}]+`)
	riPrivateKey   = regexp.MustCompile(`(?i)password|passwd|passphrase|pwd$|apikey|accesskey|credential|authorization|authentication|^auth$|^bearer$|cookie|secret|privatekey|signature|sessionid|sessionkey|clientkey|connectionstring|^dsn$|^key$|^token$|token$|keymaterial|^email|^username$|^login$|密钥|秘钥|账号|帐号|用户名|密码|口令|凭据|验证码|令牌|邮箱`)
	riHiddenField  = regexp.MustCompile(`^(?:reasoning(?:content|text|summary|trace)?|thinking|redactedthinking|thoughts?|chainofthought|encryptedcontent|encryptedreasoning|image(?:url|data)?|inputimage|outputimage|filedata|inputaudio|audio|base64|binary|blob|b64json|requestheaders|responseheaders|headers)$`)
	riHiddenKind   = regexp.MustCompile(`reasoning|thinking|thought|chainofthought|image|base64|inputfile|filedata|binary|audio|encrypted|redacted|video|document|attachment|^file$`)
	riPrivateText  = regexp.MustCompile(`(?i)(?:pass(?:word|phrase|wd)|\bpwd\b|api[ _-]?key|access[ _-]?key|client[ _-]?secret|private[ _-]?key|secret|credential|authorization|bearer\s|cookie|\btoken\b|(?:access|refresh|auth|session|id)[ _-]?token|session[ _-]?id|connection[ _-]?string|\bdsn\b|(?:user(?:name)?|login|key|auth|sig|signature|passwd|pass|token)["'\s]*[:=]|ssh-(?:rsa|ed25519)|-----BEGIN|-----END|密钥|秘钥|账号|帐号|账户|用户名|密码|口令|凭据|验证码|令牌|邮箱|授权码|<\s*/?\s*(?:think|thinking|reasoning|analysis|chain_of_thought)\b|data:[^;\s]*;base64|\b(?:sk|rk|ghp|gho|github_pat|glpat|xox[baprs]|ah|mk)[-_][a-z0-9_-]{5,}|\b(?:AKIA|ASIA)[0-9A-Z]{16}|\beyJ[a-zA-Z0-9_-]+\.|[a-z]+://[^\s/]+@|[a-z]+://[^\s]+\?[^\s]+|[a-z0-9._%+\-]+@[a-z0-9.\-]+|[a-z0-9/+_\-]{96,}={0,2})`)
	riEscaped      = regexp.MustCompile(`(?i)\\(?:u[0-9a-f]{4}|x[0-9a-f]{2})|%[a-f0-9]{2}`)
	riInlineHidden = regexp.MustCompile(`(?i)["'](?:type|channel|role)["']\s*:\s*["'](?:[^"']*(?:reasoning|thinking|image|audio|encrypted)|analysis)|["'](?:reasoning_content|thinking|encrypted_content|private_key|password|token)["']\s*:|(?:\s|^)(?:--pass|-p|--user|--auth|--key)\s+`)
)

// Fail closed on malformed payloads with sensitive markers, excessive depth or
// opaque bytes. Redact an entire affected string, not only the first matched line.
func riSanitizeContent(raw string) (string, bool) {
	budget := 100000
	return riCleanText(raw, 0, &budget)
}

func riCleanText(raw string, depth int, budget *int) (string, bool) {
	if depth > 40 || len(raw) > 16<<20 || !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return riHidden, true
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) > 1 && (trimmed[0] == '{' || trimmed[0] == '[' || trimmed[0] == '"') && json.Valid([]byte(trimmed)) {
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		var obj any
		if err := dec.Decode(&obj); err != nil {
			return riHidden, true
		}
		cleaned, changed := riCleanJSON(obj, depth+1, budget)
		// Always encode the validated object: JSON permits repeated keys, and
		// returning the original string could expose an overwritten value.
		encoded, err := json.Marshal(cleaned)
		if err != nil {
			return riHidden, true
		}
		return string(encoded), changed
	}
	if riPrivateText.MatchString(raw) || riEscaped.MatchString(raw) || riInlineHidden.MatchString(raw) {
		return riHidden, true
	}
	return raw, false
}

func riCleanJSON(value any, depth int, budget *int) (any, bool) {
	*budget--
	if depth > 40 || *budget < 0 {
		return riHidden, true
	}
	changed := false
	switch v := value.(type) {
	case string:
		return riCleanText(v, depth, budget)
	case map[string]any:
		for k, field := range v {
			name := riKeySep.ReplaceAllString(strings.ToLower(k), "")
			if name == "name" || name == "key" {
				if s, ok := field.(string); ok && riPrivateKey.MatchString(riKeySep.ReplaceAllString(strings.ToLower(s), "")) {
					return riHidden, true
				}
			}
			if name == "thought" && field == true {
				return riHidden, true
			}
			if name == "type" || name == "role" || name == "kind" || name == "channel" || name == "mimetype" || name == "mediatype" {
				if s, ok := field.(string); ok && (riHiddenKind.MatchString(strings.ToLower(s)) || strings.EqualFold(s, "analysis")) {
					return riHidden, true
				}
			}
		}
		for k, field := range v {
			name := riKeySep.ReplaceAllString(strings.ToLower(k), "")
			if strings.Contains(k, "@") || len(k) > 256 || strings.ContainsAny(k, "\n\r\x00") || (!riPrivateKey.MatchString(name) && riPrivateText.MatchString(k)) {
				delete(v, k)
				changed = true
				continue
			}
			if riPrivateKey.MatchString(name) || riHiddenField.MatchString(name) || name == "fileurl" || name == "videourl" || name == "inlinedata" || name == "fileid" {
				v[k] = riHidden
				changed = true
				continue
			}
			clean, hide := riCleanJSON(field, depth+1, budget)
			v[k] = clean
			changed = changed || hide
		}
	case []any:
		for i, field := range v {
			if s, ok := field.(string); ok && riPrivateText.MatchString(s) && i+1 < len(v) {
				// A flag such as --password can carry its value in the next argv entry.
				if _, str := v[i+1].(string); str {
					return riHidden, true
				}
			}
			clean, hide := riCleanJSON(field, depth+1, budget)
			v[i] = clean
			changed = changed || hide
		}
	}
	return value, changed
}
