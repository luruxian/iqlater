// 职责: 提供有大小限制的 Codex 历史导入及只读分页接口。
// 关联文件:
//
//	internal/server/biz/codex_session_import.go
//	internal/server/routes.go
package api

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/server/biz"
)

type CodexSessionImportHandlers struct {
	service *biz.CodexSessionImportService
}

func NewCodexSessionImportHandlers(s *biz.CodexSessionImportService) *CodexSessionImportHandlers {
	return &CodexSessionImportHandlers{service: s}
}
func archiveError(c *gin.Context, err error, fallback int) {
	status := fallback
	if errors.Is(err, biz.ErrCodexArchiveInvalid) {
		status = http.StatusBadRequest
	}
	if errors.Is(err, biz.ErrCodexArchiveDenied) {
		status = http.StatusForbidden
	}
	if errors.Is(err, biz.ErrCodexArchiveConflict) {
		status = http.StatusConflict
	}
	if ent.IsNotFound(err) {
		status = http.StatusNotFound
	}
	if status == http.StatusInternalServerError {
		c.JSON(status, gin.H{"error": "Unable to read conversation archive"})
		return
	}
	c.JSON(status, gin.H{"error": err.Error()})
}
func (h *CodexSessionImportHandlers) Preview(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, biz.MaxCodexImportBytes)
	data, err := io.ReadAll(c.Request.Body)
	if err != nil {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "Preview exceeds 16 MiB or could not be read"})
		return
	}
	result, err := h.service.Preview(c.Request.Context(), data)
	if err != nil {
		archiveError(c, err, http.StatusInternalServerError)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h *CodexSessionImportHandlers) Import(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, biz.MaxCodexImportBytes)
	data, err := io.ReadAll(c.Request.Body)
	if err != nil {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "Import exceeds 16 MiB or could not be read"})
		return
	}
	result, err := h.service.Import(c.Request.Context(), data)
	if err != nil {
		archiveError(c, err, http.StatusInternalServerError)
		return
	}
	c.JSON(http.StatusOK, result)
}
func archiveOffset(c *gin.Context) (int, bool) {
	text := c.DefaultQuery("offset", "0")
	offset, err := strconv.Atoi(text)
	if err != nil || offset < 0 || offset > 1000000 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid offset"})
		return 0, false
	}
	return offset, true
}
func (h *CodexSessionImportHandlers) List(c *gin.Context) {
	offset, ok := archiveOffset(c)
	if !ok {
		return
	}
	rows, err := h.service.ListFiltered(c.Request.Context(), offset, c.DefaultQuery("category", "all"), c.Query("include_tests") == "true")
	if err != nil {
		archiveError(c, err, http.StatusInternalServerError)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}
func (h *CodexSessionImportHandlers) Messages(c *gin.Context) {
	id, err := uuid.Parse(c.Param("conversation_id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid conversation ID"})
		return
	}
	offset, ok := archiveOffset(c)
	if !ok {
		return
	}
	rows, err := h.service.Messages(c.Request.Context(), id, offset)
	if err != nil {
		archiveError(c, err, http.StatusInternalServerError)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}
