// 职责: 为 gql 测试提供把内存用户放进平台公司的辅助函数。
// 关联文件:
//   internal/scopes/platform.go

package gql

import "github.com/looplj/axonhub/internal/ent"

var testPlatformCompany = &ent.Company{ID: 1, Name: "Platform", IsPlatform: true}

// asPlatformUser places u in the platform company; owners also become platform admins,
// matching what the company bootstrap does for existing owners.
func asPlatformUser(u *ent.User) *ent.User {
	u.CompanyID = testPlatformCompany.ID
	u.Edges.Company = testPlatformCompany
	if u.IsOwner {
		u.IsPlatformAdmin = true
	}

	return u
}
