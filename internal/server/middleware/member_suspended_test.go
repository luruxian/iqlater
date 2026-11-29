// 职责: 验证 abortIfMemberSuspended 把停用成员映射为 403，并放过其他错误。
// 关联文件:
//   internal/server/middleware/member_suspended.go
//   internal/server/biz/project_member_budget.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package middleware

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/server/biz"
)

func TestAbortIfMemberSuspended(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	require.True(t, abortIfMemberSuspended(c, fmt.Errorf("x: %w", biz.ErrMemberSuspended)))
	require.Equal(t, http.StatusForbidden, w.Code)

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	require.False(t, abortIfMemberSuspended(c, biz.ErrInvalidAPIKey))
	require.False(t, c.IsAborted())
	require.False(t, w.Flushed || w.Body.Len() > 0)
}
