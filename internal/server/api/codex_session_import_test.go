// 职责: 验证归档接口的错误状态、输入边界及内部错误脱敏。
// 关联文件:
//
//	internal/server/api/codex_session_import.go
package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/stretchr/testify/require"
)

func TestCodexArchiveHTTPGuards(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := NewCodexSessionImportHandlers(biz.NewCodexSessionImportService(nil))
	r := gin.New()
	r.POST("/import", h.Import)
	r.POST("/preview", h.Preview)
	r.GET("/list", h.List)
	r.GET("/messages/:conversation_id", h.Messages)
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/list?offset=-1", "", http.StatusBadRequest},
		{"GET", "/list?offset=no", "", http.StatusBadRequest},
		{"GET", "/list?offset=1000001", "", http.StatusBadRequest},
		{"GET", "/messages/not-a-uuid", "", http.StatusBadRequest},
		{"GET", "/list", "", http.StatusForbidden},
		{"POST", "/import", "{}", http.StatusForbidden},
		{"POST", "/preview", "{}", http.StatusForbidden},
		{"POST", "/preview", strings.Repeat("x", biz.MaxCodexImportBytes+1), http.StatusRequestEntityTooLarge},
		{"POST", "/import", strings.Repeat("x", biz.MaxCodexImportBytes+1), http.StatusRequestEntityTooLarge},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		require.Equal(t, tc.status, w.Code, tc.path)
	}
}

func TestCodexArchiveHTTPErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{biz.ErrCodexArchiveInvalid, http.StatusBadRequest},
		{biz.ErrCodexArchiveDenied, http.StatusForbidden},
		{biz.ErrCodexArchiveConflict, http.StatusConflict},
		{errors.New("private database credentials"), http.StatusInternalServerError},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		archiveError(c, tc.err, http.StatusInternalServerError)
		require.Equal(t, tc.status, w.Code)
		require.NotContains(t, w.Body.String(), "private database credentials")
	}
}
