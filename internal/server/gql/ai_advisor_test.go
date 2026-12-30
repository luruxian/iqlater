// 职责: 验证测试诊断连接的 mutation 不占用数据库事务，保存设置仍在事务内。
// 关联文件:
//   internal/server/gql/graphql.go
//   internal/server/gql/ai_advisor.graphql

package gql

import (
	"testing"

	"github.com/99designs/gqlgen/graphql"
	"github.com/stretchr/testify/require"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

func TestAIAdvisorTestSkipsTransaction(t *testing.T) {
	for fields, skip := range map[string]bool{
		"testAIAdvisor { success }":                     true,
		"probe: testAIAdvisor { success }":              true,
		"...Probe":                                      true,
		"refreshSessionTitles(threadIDs: []) { title }": true,
		"updateAIAdvisorSettings":                       false,
		"purgeAIAdvice":                                 false,
	} {
		doc, err := parser.ParseQuery(&ast.Source{Input: "mutation Any { " + fields + " } fragment Probe on Mutation { testAIAdvisor { success } }"})
		require.NoError(t, err)
		require.Equal(t, skip, skipGraphqlTransaction(&graphql.OperationContext{Doc: doc, Operation: doc.Operations[0]}), fields)
	}
}
