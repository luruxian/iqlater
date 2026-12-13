// 职责: 按当前用户和部门导入、去重及分页读取 Codex 历史归档。
// 关联文件:
//
//	internal/server/biz/codex_session_parser.go
//	internal/server/api/codex_session_import.go
//
// 注意事项: 只写 chat_conversations/chat_messages，不写调用、费用或 token 表；增量导入必须保留既有消息前缀。
package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/sqljson"
	"github.com/google/uuid"
	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/chatconversation"
	"github.com/looplj/axonhub/internal/ent/chatmessage"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/userproject"
	"github.com/looplj/axonhub/internal/scopes"
	"github.com/samber/lo"
)

var ErrCodexArchiveInvalid = errors.New("invalid Codex archive")
var ErrCodexArchiveDenied = errors.New("conversation archive access denied")
var ErrCodexArchiveConflict = errors.New("import differs from the existing conversation prefix")

type CodexSessionImportService struct {
	*AbstractService
	mu sync.Mutex
}

func NewCodexSessionImportService(db *ent.Client) *CodexSessionImportService {
	return &CodexSessionImportService{AbstractService: &AbstractService{db: db}}
}

type CodexImportResult struct {
	ConversationID uuid.UUID `json:"conversation_id"`
	Added          int       `json:"added"`
	Existing       int       `json:"existing"`
	Ignored        int       `json:"ignored_records"`
}

func (s *CodexSessionImportService) authorize(ctx context.Context, write bool) (int, int, error) {
	if authz.RequireDirectUser(ctx) != nil {
		return 0, 0, ErrCodexArchiveDenied
	}
	u, _ := contexts.GetUser(ctx)
	pid, ok := contexts.GetProjectID(ctx)
	cid, cok := contexts.GetCompanyID(ctx)
	if !ok || !cok || u.CompanyID != cid {
		return 0, 0, ErrCodexArchiveDenied
	}
	scope := scopes.ScopeReadRequests
	if write {
		scope = scopes.ScopeWriteRequests
	}
	if authz.RequireScope(ctx, scope) != nil {
		return 0, 0, ErrCodexArchiveDenied
	}
	allowed, err := authz.RunAsHost(ctx, s.db, "validate archive tenant and department access", func(hctx context.Context) (bool, error) {
		exists, err := s.db.Project.Query().Where(project.IDEQ(pid), project.CompanyIDEQ(cid)).Exist(hctx)
		if err != nil || !exists {
			return false, err
		}
		if scopes.EffectiveSystemScope(ctx, u, scope) {
			return true, nil
		}
		return s.db.UserProject.Query().Where(userproject.UserIDEQ(u.ID), userproject.ProjectIDEQ(pid)).Exist(hctx)
	})
	if err != nil {
		return 0, 0, err
	}
	if !allowed {
		return 0, 0, ErrCodexArchiveDenied
	}
	return pid, u.ID, nil
}

func (s *CodexSessionImportService) Import(ctx context.Context, data []byte) (*CodexImportResult, error) {
	pid, uid, err := s.authorize(ctx, true)
	if err != nil {
		return nil, err
	}
	archive, err := ParseSessionArchive(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrCodexArchiveInvalid, err)
	}
	// Serializes imports in this single-server installation; database uniqueness is a second guard.
	s.mu.Lock()
	defer s.mu.Unlock()
	result := &CodexImportResult{Ignored: archive.Ignored}
	_, err = authz.RunAsHost(ctx, s.db, "import authenticated user's Codex archive", func(hctx context.Context) (bool, error) {
		err := s.RunInTransaction(hctx, func(txctx context.Context) error {
			db := s.entFromContext(txctx)
			external := archiveExternalID(archive)
			conv, err := db.ChatConversation.Query().Where(chatconversation.ProjectIDEQ(pid), chatconversation.UserIDEQ(uid), chatconversation.ExternalIDEQ(external)).Only(txctx)
			if ent.IsNotFound(err) {
				metadata := codexImportMetadata(archive)
				title := codexConversationTitle(archive.SessionID, archive.Messages)
				conv, err = db.ChatConversation.Create().SetID(uuid.Must(uuid.NewV7())).SetProjectID(pid).SetUserID(uid).SetExternalID(external).SetTitle(title).SetPlatform(archivePlatform(archive)).SetApplication(archive.Provider + " historical import").SetMetadata(metadata).Save(txctx)
			}
			if err != nil {
				return err
			}
			old, err := db.ChatMessage.Query().Where(chatmessage.ConversationIDEQ(conv.ID), chatmessage.ProjectIDEQ(pid)).Order(ent.Asc(chatmessage.FieldSequence)).All(txctx)
			if err != nil {
				return err
			}
			compare := len(old)
			if len(archive.Messages) < compare {
				compare = len(archive.Messages)
			}
			for i := 0; i < compare; i++ {
				if old[i].ContentHash != archive.Messages[i].Hash {
					return ErrCodexArchiveConflict
				}
			}
			// Reimport also enriches legacy metadata, but only after prefix validation.
			metadata := map[string]any{}
			_ = json.Unmarshal(conv.Metadata, &metadata)
			var incoming map[string]any
			_ = json.Unmarshal(codexImportMetadata(archive), &incoming)
			for key, value := range incoming {
				if key == "session_category" && value == "unknown" && metadata[key] != nil {
					continue
				}
				metadata[key] = value
			}
			encoded, _ := json.Marshal(metadata)
			if _, err = db.ChatConversation.UpdateOneID(conv.ID).SetMetadata(encoded).Save(txctx); err != nil {
				return err
			}
			result.ConversationID, result.Existing = conv.ID, compare
			var parent *uuid.UUID
			if len(old) > 0 {
				parent = &old[len(old)-1].ID
			}
			sourceIDs := map[string]uuid.UUID{}
			for i, row := range old {
				if i < len(archive.Messages) && archive.Messages[i].SourceID != "" {
					sourceIDs[archive.Messages[i].SourceID] = row.ID
				}
			}
			for i := len(old); i < len(archive.Messages); i++ {
				m := archive.Messages[i]
				if m.ExplicitParent {
					parent = nil
					if parentID, ok := sourceIDs[m.ParentSourceID]; ok {
						parent = &parentID
					}
				}
				id := uuid.Must(uuid.NewV7())
				// Namespace prefix hashes so imported messages cannot anchor live gateway conversations.
				prefix := archiveHash([]byte(fmt.Sprintf("codex-import:%s:%d:%s", conv.ID, i, m.Hash)))
				_, err := db.ChatMessage.Create().SetID(id).SetConversationID(conv.ID).SetProjectID(pid).SetSequence(int32(i + 1)).SetNillableParentMessageID(parent).SetRole(m.Role).SetContent(m.Content).SetContentText(m.Text).SetContentHash(m.Hash).SetPrefixHash(prefix).SetCreatedAt(m.Timestamp).Save(txctx)
				if err != nil {
					return err
				}
				parent = &id
				if m.SourceID != "" {
					sourceIDs[m.SourceID] = id
				}
				result.Added++
			}
			if result.Added > 0 {
				_, err = db.ChatConversation.UpdateOneID(conv.ID).SetMessageCount(int32(len(archive.Messages))).SetLastMessageAt(archive.Messages[len(archive.Messages)-1].Timestamp).Save(txctx)
			}
			return err
		})
		return err == nil, err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func archivePlatform(a *CodexArchive) string {
	if a.Provider == "claude_code" {
		return "claude_code_import"
	}
	return "codex_import"
}
func archiveExternalID(a *CodexArchive) string {
	if a.Provider == "claude_code" {
		return "claude-code-import:" + archiveHash([]byte(a.SessionID))
	}
	return "codex-import:" + archiveHash([]byte(a.SessionID))
}
func codexSessionCategory(a *CodexArchive) string {
	if a.Provider == "claude_code" {
		return "other"
	}
	var source string
	_ = json.Unmarshal(a.Source, &source)
	if source == "exec" || a.Originator == "codex_exec" {
		return "exec"
	}
	if a.Originator == "Codex Desktop" {
		return "desktop"
	}
	if source == "cli" || source == "vscode" {
		return "interactive"
	}
	if len(a.Source) == 0 || string(a.Source) == "null" {
		return "unknown"
	}
	return "other"
}

func codexImportMetadata(a *CodexArchive) json.RawMessage {
	m := map[string]any{"source": archivePlatform(a), "provider": a.Provider, "session_id": a.SessionID, "cli_version": a.Version, "session_category": codexSessionCategory(a)}
	if len(a.Source) > 0 {
		m["session_source"] = a.Source
	}
	if a.Originator != "" {
		m["originator"] = a.Originator
	}
	if a.ForkedFromID != "" {
		m["forked_from_id"] = a.ForkedFromID
	}
	b, _ := json.Marshal(m)
	return b
}

type CodexPreview struct {
	Provider     string          `json:"provider"`
	SessionID    string          `json:"session_id"`
	Title        string          `json:"title"`
	Category     string          `json:"category"`
	Originator   string          `json:"originator"`
	Source       json.RawMessage `json:"session_source"`
	MessageCount int             `json:"message_count"`
	Existing     int             `json:"existing"`
	Added        int             `json:"added"`
	Status       string          `json:"status"`
}

// Preview validates uploaded history without writing any database records.
func (s *CodexSessionImportService) Preview(ctx context.Context, data []byte) (*CodexPreview, error) {
	pid, uid, err := s.authorize(ctx, true)
	if err != nil {
		return nil, err
	}
	a, err := ParseSessionArchive(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrCodexArchiveInvalid, err)
	}
	p := &CodexPreview{Provider: a.Provider, SessionID: a.SessionID, Title: codexConversationTitle(a.SessionID, a.Messages), Category: codexSessionCategory(a), Originator: a.Originator, Source: a.Source, MessageCount: len(a.Messages), Added: len(a.Messages), Status: "new"}
	conv, err := s.db.ChatConversation.Query().Where(chatconversation.ProjectIDEQ(pid), chatconversation.UserIDEQ(uid), chatconversation.ExternalIDEQ(archiveExternalID(a))).Only(ctx)
	if ent.IsNotFound(err) {
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	old, err := s.db.ChatMessage.Query().Where(chatmessage.ConversationIDEQ(conv.ID), chatmessage.ProjectIDEQ(pid)).Order(ent.Asc(chatmessage.FieldSequence)).All(ctx)
	if err != nil {
		return nil, err
	}
	p.Existing = min(len(old), len(a.Messages))
	p.Added = max(0, len(a.Messages)-len(old))
	p.Status = "existing"
	if p.Added > 0 {
		p.Status = "append"
	}
	for i := 0; i < p.Existing; i++ {
		if old[i].ContentHash != a.Messages[i].Hash {
			p.Status = "conflict"
			p.Added = 0
			break
		}
	}
	return p, nil
}

// List deliberately exposes only the authenticated user's imported archives, not live gateway history.
func (s *CodexSessionImportService) List(ctx context.Context, offset int) ([]*ent.ChatConversation, error) {
	pid, uid, err := s.authorize(ctx, false)
	if err != nil {
		return nil, err
	}
	return s.listAuthorized(ctx, pid, uid, offset, "all", true)
}

func (s *CodexSessionImportService) ListFiltered(ctx context.Context, offset int, category string, includeTests bool) ([]*ent.ChatConversation, error) {
	pid, uid, err := s.authorize(ctx, false)
	if err != nil {
		return nil, err
	}
	switch category {
	case "all", "desktop", "exec", "interactive", "other", "unknown":
	default:
		return nil, ErrCodexArchiveInvalid
	}
	return s.listAuthorized(ctx, pid, uid, offset, category, includeTests)
}

func (s *CodexSessionImportService) listAuthorized(ctx context.Context, pid, uid, offset int, category string, includeTests bool) ([]*ent.ChatConversation, error) {
	query := s.db.ChatConversation.Query().Where(chatconversation.ProjectIDEQ(pid), chatconversation.UserIDEQ(uid), chatconversation.PlatformIn("codex_import", "claude_code_import"))
	if category != "all" {
		query.Where(func(selector *sql.Selector) {
			p := sqljson.ValueEQ(chatconversation.FieldMetadata, category, sqljson.Path("session_category"))
			if category == "unknown" {
				p = sql.Or(p, sql.Not(sqljson.HasKey(chatconversation.FieldMetadata, sqljson.Path("session_category"))))
			}
			selector.Where(p)
		})
	}
	if !includeTests {
		query.Where(func(selector *sql.Selector) {
			selector.Where(sql.Or(sql.Not(sqljson.HasKey(chatconversation.FieldMetadata, sqljson.Path("test_data"))), sqljson.ValueEQ(chatconversation.FieldMetadata, false, sqljson.Path("test_data"))))
		})
	}
	rows, err := query.Order(ent.Desc(chatconversation.FieldLastMessageAt)).Offset(offset).Limit(50).All(ctx)
	if err != nil || len(rows) == 0 {
		return rows, err
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	// Read-time projection also repairs titles of existing imports without rewriting history.
	messages, err := s.db.ChatMessage.Query().Where(chatmessage.ConversationIDIn(ids...), chatmessage.ProjectIDEQ(pid), chatmessage.RoleEQ("user")).Select(chatmessage.FieldConversationID, chatmessage.FieldSequence, chatmessage.FieldContentText).Order(ent.Asc(chatmessage.FieldSequence)).All(ctx)
	if err != nil {
		return nil, err
	}
	byConversation := make(map[uuid.UUID][]CodexArchiveMessage)
	for _, message := range messages {
		byConversation[message.ConversationID] = append(byConversation[message.ConversationID], CodexArchiveMessage{Role: "user", Text: message.ContentText})
	}
	for _, row := range rows {
		var meta struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(row.Metadata, &meta)
		row.Title = lo.ToPtr(codexConversationTitle(meta.SessionID, byConversation[row.ID]))
	}
	return rows, nil
}
func (s *CodexSessionImportService) Messages(ctx context.Context, id uuid.UUID, offset int) ([]*ent.ChatMessage, error) {
	pid, uid, err := s.authorize(ctx, false)
	if err != nil {
		return nil, err
	}
	_, err = s.db.ChatConversation.Query().Where(chatconversation.IDEQ(id), chatconversation.ProjectIDEQ(pid), chatconversation.UserIDEQ(uid), chatconversation.PlatformIn("codex_import", "claude_code_import")).Only(ctx)
	if err != nil {
		return nil, err
	}
	return s.db.ChatMessage.Query().Where(chatmessage.ConversationIDEQ(id), chatmessage.ProjectIDEQ(pid)).Order(ent.Asc(chatmessage.FieldSequence)).Offset(offset).Limit(100).All(ctx)
}
