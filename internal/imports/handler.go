package imports

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"

	"wmp/internal/auth"
	"wmp/internal/helpers"
)

type Handler struct {
	svc    *Service
	logger *slog.Logger
}

func NewHandler(svc *Service, logger *slog.Logger) *Handler {
	return &Handler{svc: svc, logger: logger}
}

// Upload godoc
// @Summary      Upload Cohort 1 Excel workbook (.xlsx) for validation and dry-run report (admin only)
// @Tags         Imports
// @Security     BearerAuth
// @Accept       multipart/form-data
// @Produce      json
// @Param        file     formData  file    true   "Excel workbook (.xlsx, max 10 MiB)"
// @Param        mapping  formData  string  false  "Optional JSON map of logical sheet names to workbook sheet names"
// @Success      201      {object}  ImportBatch
// @Router       /imports [post]
func (h *Handler) Upload(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, MaxImportFileBytes+(1<<20))
	if err := r.ParseMultipartForm(MaxImportFileBytes); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_MULTIPART", "Invalid multipart upload or file too large (max 10 MiB).")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		helpers.WriteProblem(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "Multipart field 'file' is required.")
		return
	}
	defer func() { _ = file.Close() }()

	raw, err := io.ReadAll(io.LimitReader(file, MaxImportFileBytes+1))
	if err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "READ_ERROR", "Failed to read uploaded file.")
		return
	}

	var mapping map[string]string
	if mStr := r.FormValue("mapping"); mStr != "" {
		if err := json.Unmarshal([]byte(mStr), &mapping); err != nil {
			helpers.WriteProblem(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "mapping must be valid JSON.")
			return
		}
	}

	batch, err := h.svc.UploadAndDryRun(r.Context(), p.OrgID, p.UserID, header.Filename, raw, mapping, RequestMeta{
		IP: helpers.ClientIP(r), RequestID: helpers.RequestIDFromContext(r.Context()),
	})
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, batch)
}

// GetBatch godoc
// @Summary      Get import dry-run or reconciliation report (admin only)
// @Tags         Imports
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Import Batch UUID"
// @Success      200  {object}  ImportBatch
// @Router       /imports/{id} [get]
func (h *Handler) GetBatch(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Import batch not found.")
		return
	}
	batch, err := h.svc.GetBatch(r.Context(), p.OrgID, id)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, batch)
}

// Commit godoc
// @Summary      Commit a validated dry-run import batch in a single transaction (admin only)
// @Tags         Imports
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Import Batch UUID"
// @Success      200  {object}  ImportBatch
// @Router       /imports/{id}/commit [post]
func (h *Handler) Commit(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Import batch not found.")
		return
	}
	batch, err := h.svc.Commit(r.Context(), p.OrgID, p.UserID, id, RequestMeta{
		IP: helpers.ClientIP(r), RequestID: helpers.RequestIDFromContext(r.Context()),
	})
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, batch)
}

// Rollback godoc
// @Summary      Roll back untouched records created by an import batch (admin only)
// @Tags         Imports
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Import Batch UUID"
// @Success      200  {object}  ImportBatch
// @Router       /imports/{id}/rollback [post]
func (h *Handler) Rollback(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Import batch not found.")
		return
	}
	batch, err := h.svc.Rollback(r.Context(), p.OrgID, p.UserID, id, RequestMeta{
		IP: helpers.ClientIP(r), RequestID: helpers.RequestIDFromContext(r.Context()),
	})
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, batch)
}

func (h *Handler) handleErr(w http.ResponseWriter, r *http.Request, err error) {
	if ae, ok := AsAppError(err); ok {
		helpers.WriteProblem(w, ae.HTTPStatus, ae.Code, ae.Title)
		return
	}
	if h.logger != nil {
		h.logger.Error("imports_internal_error", "request_id", helpers.RequestIDFromContext(r.Context()), "error", err)
	}
	helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
}
