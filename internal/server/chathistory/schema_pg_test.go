// 职责: 验证 chat_* 表的部分唯一索引语义，以及这些表在 SQLite auto 模式下可以建出来。
// 关联文件:
//   internal/ent/schema/chat_conversation.go
//   internal/ent/schema/chat_message.go
//   internal/server/chathistory/pg_helper_test.go

package chathistory

import (
	"context"
	"encoding/json"
	"testing"

	"entgo.io/ent/dialect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/enttest"
)

func newConversation(t *testing.T, client *ent.Client, tn tenant, externalID *string) (*ent.ChatConversation, error) {
	t.Helper()

	return client.ChatConversation.Create().
		SetID(uuid.Must(uuid.NewV7())).
		SetProjectID(tn.Project.ID).
		SetUserID(tn.Member.ID).
		SetNillableExternalID(externalID).
		Save(tn.Ctx)
}

func newMessage(client *ent.Client, tn tenant, conv *ent.ChatConversation, seq int32, role, prefixHash string) (*ent.ChatMessage, error) {
	return client.ChatMessage.Create().
		SetID(uuid.Must(uuid.NewV7())).
		SetConversationID(conv.ID).
		SetProjectID(tn.Project.ID).
		SetSequence(seq).
		SetRole(role).
		SetContent(json.RawMessage(`[{"type":"text","text":"hi"}]`)).
		SetContentText("hi").
		SetContentHash(prefixHash).
		SetPrefixHash(prefixHash).
		Save(tn.Ctx)
}

func TestChatMessagePrefixUniqueIgnoresAssistant(t *testing.T) {
	client := newPGClient(t)
	tn := seedTenants(t, client).A

	conv, err := newConversation(t, client, tn, nil)
	require.NoError(t, err)

	const hash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	_, err = newMessage(client, tn, conv, 1, "assistant", hash)
	require.NoError(t, err)
	_, err = newMessage(client, tn, conv, 2, "assistant", hash)
	require.NoError(t, err, "regenerated answers share a prefix hash and must coexist")

	_, err = newMessage(client, tn, conv, 3, "user", hash)
	require.NoError(t, err)
	_, err = newMessage(client, tn, conv, 4, "user", hash)
	require.Error(t, err)
	require.True(t, ent.IsConstraintError(err), "want constraint error, got %v", err)
}

func TestChatConversationExternalIDUniquePerUser(t *testing.T) {
	client := newPGClient(t)
	tn := seedTenants(t, client).A

	ext := "t1"
	first, err := newConversation(t, client, tn, &ext)
	require.NoError(t, err)
	_, err = newConversation(t, client, tn, &ext)
	require.Error(t, err)
	require.True(t, ent.IsConstraintError(err), "want constraint error, got %v", err)

	_, err = newConversation(t, client, tn, nil)
	require.NoError(t, err)
	_, err = newConversation(t, client, tn, nil)
	require.NoError(t, err, "conversations without external_id are not constrained")

	require.NoError(t, client.ChatConversation.DeleteOneID(first.ID).Exec(tn.Ctx))
	_, err = newConversation(t, client, tn, &ext)
	require.NoError(t, err, "external_id is reusable after soft delete")
}

func TestChatTablesCreateOnSQLite(t *testing.T) {
	client := enttest.Open(t, dialect.SQLite, "file:ent?mode=memory&_fk=0")
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, client.Schema.Create(context.Background()))
}
