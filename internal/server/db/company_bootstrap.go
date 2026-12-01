// 职责: 启动时为已初始化的旧库建立平台公司，并把存量数据回填到该公司。
// 关联文件:
//   internal/server/db/ent.go
//   internal/server/biz/system.go
//   internal/ent/schema/company.go
// 遵循的 Rules:
//   .agents/rules/database-schema.md
// 注意事项:
//   幂等：已有平台公司时只补齐 company_id 仍为空的行，重复启动不会新建公司。
//   is_platform_admin 只在本次运行刚建平台公司（旧库升级）时提升平台公司的 owner；
//   之后 is_owner 也表示客户公司管理员，重启时提升会把他们变成平台管理员。
//   未初始化的库不建公司，由 SystemService.Initialize 在首装时创建。
//   所有写入在 System bypass 下执行；上下文没有当前公司，Task 2 的公司过滤不生效。

package db

import (
	"context"
	"fmt"
	"strings"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/company"
	"github.com/looplj/axonhub/internal/ent/invitation"
	"github.com/looplj/axonhub/internal/ent/model"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/promptprotectionrule"
	"github.com/looplj/axonhub/internal/ent/role"
	"github.com/looplj/axonhub/internal/ent/schema/schematype"
	"github.com/looplj/axonhub/internal/ent/system"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/server/biz"
)

// DefaultCompanyFallbackName is the platform company name when no brand name is configured.
const DefaultCompanyFallbackName = biz.DefaultCompanyFallbackName

// EnsureCompanyBootstrap creates the platform company for an initialized legacy database
// and backfills every ownership table, the platform admin flag and noauth keys.
func EnsureCompanyBootstrap(ctx context.Context, client *ent.Client) error {
	ctx = authz.WithSystemBypass(ctx, "company-bootstrap")
	// Soft-deleted legacy rows must be backfilled too, or they would be orphaned on restore.
	ctx = schematype.SkipSoftDelete(ctx)

	initialized, err := client.System.Query().
		Where(system.KeyEQ(biz.SystemKeyInitialized)).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil
		}

		return fmt.Errorf("check system initialized: %w", err)
	}

	if !strings.EqualFold(initialized.Value, "true") {
		return nil
	}

	tx, err := client.Tx(ctx)
	if err != nil {
		return fmt.Errorf("begin company bootstrap tx: %w", err)
	}

	if err := bootstrapCompanyTx(ctx, tx); err != nil {
		_ = tx.Rollback()
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit company bootstrap tx: %w", err)
	}

	return nil
}

func bootstrapCompanyTx(ctx context.Context, tx *ent.Tx) error {
	created := false

	c, err := tx.Company.Query().Where(company.IsPlatform(true)).First(ctx)
	if err != nil {
		if !ent.IsNotFound(err) {
			return fmt.Errorf("query platform company: %w", err)
		}

		name := DefaultCompanyFallbackName

		if row, err := tx.System.Query().Where(system.KeyEQ(biz.SystemKeyBrandName)).Only(ctx); err == nil {
			if v := strings.TrimSpace(row.Value); v != "" {
				name = v
			}
		} else if !ent.IsNotFound(err) {
			return fmt.Errorf("query brand name: %w", err)
		}

		c, err = tx.Company.Create().SetName(name).SetIsPlatform(true).SetStatus(company.StatusActive).Save(ctx)
		if err != nil {
			return fmt.Errorf("create platform company: %w", err)
		}

		created = true
	}

	backfills := []struct {
		table string
		run   func() (int, error)
	}{
		{"users", func() (int, error) {
			return tx.User.Update().Where(user.CompanyIDIsNil()).SetCompanyID(c.ID).Save(ctx)
		}},
		{"projects", func() (int, error) {
			return tx.Project.Update().Where(project.CompanyIDIsNil()).SetCompanyID(c.ID).Save(ctx)
		}},
		{"channels", func() (int, error) {
			return tx.Channel.Update().Where(channel.CompanyIDIsNil()).SetCompanyID(c.ID).Save(ctx)
		}},
		{"models", func() (int, error) {
			return tx.Model.Update().Where(model.CompanyIDIsNil()).SetCompanyID(c.ID).Save(ctx)
		}},
		{"roles", func() (int, error) {
			return tx.Role.Update().Where(role.CompanyIDIsNil()).SetCompanyID(c.ID).Save(ctx)
		}},
		{"prompt_protection_rules", func() (int, error) {
			return tx.PromptProtectionRule.Update().Where(promptprotectionrule.CompanyIDIsNil()).SetCompanyID(c.ID).Save(ctx)
		}},
		{"invitations", func() (int, error) {
			return tx.Invitation.Update().Where(invitation.CompanyIDIsNil()).SetCompanyID(c.ID).Save(ctx)
		}},
		{"users.is_platform_admin", func() (int, error) {
			// Only the legacy upgrade promotes owners; on later starts is_owner also marks
			// customer-company admins, who must never become platform admins.
			if !created {
				return 0, nil
			}

			return tx.User.Update().
				Where(user.CompanyIDEQ(c.ID), user.IsOwner(true), user.IsPlatformAdmin(false)).
				SetIsPlatformAdmin(true).
				Save(ctx)
		}},
		{"noauth api keys", func() (int, error) {
			return tx.APIKey.Update().
				Where(apikey.TypeEQ(apikey.TypeNoauth), apikey.StatusEQ(apikey.StatusEnabled)).
				SetStatus(apikey.StatusDisabled).
				Save(ctx)
		}},
	}

	for _, b := range backfills {
		if _, err := b.run(); err != nil {
			return fmt.Errorf("backfill %s: %w", b.table, err)
		}
	}

	return nil
}
