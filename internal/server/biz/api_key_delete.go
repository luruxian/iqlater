// 职责: 软删除 API Key，校验删除权限，并在提交后让鉴权缓存立即失效。
// 关联文件:
//   internal/server/biz/api_key.go
//   internal/server/biz/api_key_limits.go
//   internal/server/biz/transaction_hook.go
//   internal/server/gql/axonhub.graphql
// 遵循的 Rules:
//   .agents/rules/biz-services.md
//   .agents/rules/go-general.md
// 注意事项:
//   只能软删除：requests / usage_logs 通过 api_key_id 关联统计，硬删除会让统计断开。
//   删除后必须通知缓存失效，否则已缓存的 key 在 TTL 内仍能通过鉴权。
//   批量删除要么全删，要么都不删；只要有一个 id 不可见或无权删除，就整体拒绝。
//   删除不可恢复，只允许用户本人直接操作，插件代理请求一律拒绝。

package biz

import (
	"context"
	"fmt"

	"github.com/samber/lo"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/privacy"
)

// requireAPIKeyDeleter allows system owners and owners of the key's project to
// delete any key except noauth; other members may delete only their own personal keys.
func requireAPIKeyDeleter(ctx context.Context, client *ent.Client, key *ent.APIKey) error {
	if key.Type == apikey.TypeNoauth {
		return fmt.Errorf("noauth type API key cannot be deleted")
	}

	caller, err := loadCallerWithMemberships(ctx, client)
	if err != nil {
		return err
	}

	if ownsProject(caller, key.ProjectID) {
		return nil
	}

	if key.Type == apikey.TypePersonal && key.UserID == caller.ID {
		return nil
	}

	return privacy.Denyf("only a project owner can delete this API key")
}

// DeleteAPIKey soft deletes one API key; it stops authenticating immediately.
func (s *APIKeyService) DeleteAPIKey(ctx context.Context, id int) error {
	return s.BulkDeleteAPIKeys(ctx, []int{id})
}

// BulkDeleteAPIKeys soft deletes the given API keys, all or nothing.
func (s *APIKeyService) BulkDeleteAPIKeys(ctx context.Context, ids []int) error {
	// Deletion cannot be undone, so plugins acting for a user may not do it.
	if err := authz.RequireDirectUser(ctx); err != nil {
		return err
	}

	ids = lo.Uniq(ids)
	if len(ids) == 0 {
		return nil
	}

	return s.RunInTransaction(ctx, func(ctx context.Context) error {
		client := s.entFromContext(ctx)

		// The read privacy rule hides keys the caller may not see, so a short
		// result means some id is missing or invisible.
		keys, err := client.APIKey.Query().Where(apikey.IDIn(ids...)).All(ctx)
		if err != nil {
			return fmt.Errorf("failed to query API keys: %w", err)
		}

		if len(keys) != len(ids) {
			found := lo.Map(keys, func(k *ent.APIKey, _ int) int { return k.ID })
			missing, _ := lo.Difference(ids, found)
			_, err := client.APIKey.Get(ctx, missing[0])
			if err == nil {
				err = fmt.Errorf("API key %d not found", missing[0])
			}

			return err
		}

		for _, k := range keys {
			if err := requireAPIKeyDeleter(ctx, client, k); err != nil {
				return fmt.Errorf("API key %q cannot be deleted: %w", k.Name, err)
			}
		}

		if _, err := client.APIKey.Delete().Where(apikey.IDIn(ids...)).Exec(ctx); err != nil {
			return fmt.Errorf("failed to delete API keys: %w", err)
		}

		runAfterCommit(ctx, func(ctx context.Context) {
			s.invalidateAPIKeyCaches(ctx, lo.Map(keys, func(k *ent.APIKey, _ int) string { return k.Key })...)
		})

		return nil
	})
}
