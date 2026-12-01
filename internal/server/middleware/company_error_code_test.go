// 职责: 验证公司停用的 403 响应带稳定错误码 company_suspended，前端据此退出登录。
// 关联文件:
//   internal/server/middleware/company.go
//   internal/server/biz/auth_company.go

package middleware

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/server/biz"
)

func TestAbortIfCompanySuspendedReturnsErrorCode(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	require.True(t, abortIfCompanySuspended(c, fmt.Errorf("x: %w", biz.ErrCompanySuspended)))
	require.Equal(t, http.StatusForbidden, w.Code)

	var body objects.ErrorResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "Company is suspended", body.Error.Message)
	require.Equal(t, biz.ErrorCodeCompanySuspended, body.Error.Code)
	require.Equal(t, "company_suspended", body.Error.Code)
}
