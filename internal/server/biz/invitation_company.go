// 职责: 邀请注册时确定目标公司、部门和角色，并拒绝已属于别家公司的邮箱。
// 关联文件:
//   internal/server/biz/invitation.go
//   internal/server/biz/company.go
//   internal/ent/schema/invitation.go
// 遵循的 Rules:
//   .agents/rules/biz-services.md
// 注意事项:
//   这里在 RegisterInvitation 的 System bypass 事务里执行，没有当前公司，查询不按公司过滤，归属必须显式比较。
//   company_id 为 0 的旧邀请（启动回填前）退回使用部门的公司，两者都为 0 时不设置公司，不能当作"公司 0"。
//   停用公司的邀请一律按"不再有效"处理，不暴露公司状态。

package biz

import (
	"context"
	"fmt"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/company"
	"github.com/looplj/axonhub/internal/ent/role"
	"github.com/looplj/axonhub/internal/ent/user"
)

type invitationTarget struct {
	companyID int
	projectID int
	roleID    int
}

func resolveInvitationTarget(ctx context.Context, client *ent.Client, row *ent.Invitation) (invitationTarget, error) {
	target := invitationTarget{companyID: row.CompanyID}

	if row.GrantsCompanyOwner {
		if row.CompanyID == 0 {
			return target, fmt.Errorf("invitation is no longer valid")
		}
	} else {
		if row.RoleID == nil {
			return target, fmt.Errorf("invitation role is required")
		}
		if row.ProjectID == nil {
			return target, fmt.Errorf("invitation project is required")
		}

		target.projectID = *row.ProjectID
		target.roleID = *row.RoleID

		if _, err := client.Role.Query().Where(
			role.IDEQ(target.roleID),
			role.ProjectIDEQ(target.projectID),
		).Only(ctx); err != nil {
			return target, fmt.Errorf("invitation role is no longer available")
		}

		proj, err := client.Project.Get(ctx, target.projectID)
		if err != nil {
			return target, fmt.Errorf("invitation is no longer valid")
		}

		switch {
		case target.companyID == 0:
			target.companyID = proj.CompanyID
		case proj.CompanyID != 0 && proj.CompanyID != target.companyID:
			return target, fmt.Errorf("invitation is no longer valid")
		}
	}

	if target.companyID != 0 {
		co, err := client.Company.Get(ctx, target.companyID)
		if err != nil || co.Status != company.StatusActive {
			return target, fmt.Errorf("invitation is no longer valid")
		}
	}

	return target, nil
}

// checkInvitationEmail rejects an email already in use, with a dedicated error when the
// existing account belongs to another company.
func checkInvitationEmail(ctx context.Context, client *ent.Client, email string, companyID int) error {
	existing, err := client.User.Query().Where(user.EmailEQ(email)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to check existing user: %w", err)
	}

	if companyID != 0 && existing.CompanyID != companyID {
		return ErrEmailBelongsToOtherCompany
	}

	return fmt.Errorf("a user with this email already exists")
}
