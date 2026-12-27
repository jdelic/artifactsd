package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jdelic/artifactsd/internal/audit"
	"github.com/jdelic/artifactsd/internal/auth"
	"github.com/jdelic/artifactsd/internal/store"
	"github.com/jdelic/artifactsd/internal/uploadrequest"
)

// uploadRequestView is the API representation of an upload request.
type uploadRequestView struct {
	RequestID            string          `json:"request_id"`
	URL                  string          `json:"url"`
	Collection           string          `json:"collection"`
	TargetFolder         string          `json:"target_folder"`
	Label                *string         `json:"label,omitempty"`
	Description          *string         `json:"description,omitempty"`
	Style                string          `json:"style"`
	FileMetadata         json.RawMessage `json:"file_metadata,omitempty"`
	AllowUploaderAccess  bool            `json:"allow_uploader_access"`
	SingleUse            bool            `json:"single_use"`
	UseSubmissionFolders bool            `json:"use_submission_folders"`
	AllowOverwrite       bool            `json:"allow_overwrite"`
	NotifyEmails         []string        `json:"notify_emails,omitempty"`
	MaxFiles             *int64          `json:"max_files,omitempty"`
	MaxFileSize          *int64          `json:"max_file_size,omitempty"`
	FilesUploaded        int64           `json:"files_uploaded"`
	Status               string          `json:"status"`
	CreatedAt            string          `json:"created_at"`
	ExpiresAt            *string         `json:"expires_at,omitempty"`
	RevokedAt            *string         `json:"revoked_at,omitempty"`
}

// uploadRequestSubmissionView is the API representation of one submission.
type uploadRequestSubmissionView struct {
	SubmissionID string  `json:"submission_id"`
	FileCount    int64   `json:"file_count"`
	TotalBytes   int64   `json:"total_bytes"`
	ClientIP     *string `json:"client_ip,omitempty"`
	CreatedAt    string  `json:"created_at"`
}

// uploadRequestURL builds the public /r/{request_id} URL.
func (h *Handler) uploadRequestURL(requestID string) string {
	return strings.TrimRight(h.baseURL, "/") + "/r/" + requestID
}

func (h *Handler) toUploadRequestView(collection string, ur *store.UploadRequest) uploadRequestView {
	v := uploadRequestView{
		RequestID:            ur.RequestID,
		URL:                  h.uploadRequestURL(ur.RequestID),
		Collection:           collection,
		TargetFolder:         ur.TargetFolder,
		Label:                ur.Label,
		Description:          ur.Description,
		Style:                ur.Style,
		FileMetadata:         ur.FileMetadata,
		AllowUploaderAccess:  ur.AllowUploaderAccess,
		SingleUse:            ur.SingleUse,
		UseSubmissionFolders: ur.UseSubmissionFolders,
		AllowOverwrite:       ur.AllowOverwrite,
		NotifyEmails:         ur.NotifyEmails,
		MaxFiles:             ur.MaxFiles,
		MaxFileSize:          ur.MaxFileSize,
		FilesUploaded:        ur.FilesUploaded,
		Status:               ur.Status,
		CreatedAt:            ur.CreatedAt.UTC().Format(time.RFC3339),
	}
	if ur.ExpiresAt != nil {
		s := ur.ExpiresAt.UTC().Format(time.RFC3339)
		v.ExpiresAt = &s
	}
	if ur.RevokedAt != nil {
		s := ur.RevokedAt.UTC().Format(time.RFC3339)
		v.RevokedAt = &s
	}
	return v
}

// createUploadRequest request body (design/15 §5).
type createUploadRequestBody struct {
	Collection           string          `json:"collection"`
	TargetFolder         string          `json:"target_folder"`
	Label                *string         `json:"label,omitempty"`
	Description          *string         `json:"description,omitempty"`
	Style                string          `json:"style,omitempty"` // "modern" (default) or "retro"
	FileMetadata         json.RawMessage `json:"file_metadata,omitempty"`
	AllowUploaderAccess  bool            `json:"allow_uploader_access"`
	SingleUse            bool            `json:"single_use"`
	UseSubmissionFolders bool            `json:"use_submission_folders"`
	// AllowOverwrite lets the link replace files it uploaded itself; it can
	// never replace files from any other writer (artifactsd-m9e.1).
	AllowOverwrite bool `json:"allow_overwrite"`
	// NotifyEmails receive an email per committed submission (design/15 §12);
	// requires a configured SMTP server.
	NotifyEmails []string `json:"notify_emails,omitempty"`
	MaxFiles     *int64   `json:"max_files,omitempty"`
	MaxFileSize  *int64   `json:"max_file_size,omitempty"`
	ExpiresAt    *string  `json:"expires_at,omitempty"`
}

// patchUploadRequestBody holds the settings PATCH may change; an omitted field
// keeps its value. "" clears label, description and expires_at; 0 lifts
// max_files and max_file_size; file_metadata replaces the stored document.
// Files already uploaded stay where they are and keep their metadata.
type patchUploadRequestBody struct {
	Collection           *string         `json:"collection,omitempty"`
	TargetFolder         *string         `json:"target_folder,omitempty"`
	Label                *string         `json:"label,omitempty"`
	Description          *string         `json:"description,omitempty"`
	Style                *string         `json:"style,omitempty"`
	FileMetadata         json.RawMessage `json:"file_metadata,omitempty"`
	AllowUploaderAccess  *bool           `json:"allow_uploader_access,omitempty"`
	SingleUse            *bool           `json:"single_use,omitempty"`
	UseSubmissionFolders *bool           `json:"use_submission_folders,omitempty"`
	AllowOverwrite       *bool           `json:"allow_overwrite,omitempty"`
	MaxFiles             *int64          `json:"max_files,omitempty"`
	MaxFileSize          *int64          `json:"max_file_size,omitempty"`
	Status               *string         `json:"status,omitempty"`
	ExpiresAt            *string         `json:"expires_at,omitempty"`
	// NotifyEmails replaces the recipient list; an empty list turns
	// notifications off.
	NotifyEmails *[]string `json:"notify_emails,omitempty"`
}

// createUploadRequest mints a new upload request link (design/15 §5).
func (h *Handler) createUploadRequest(w http.ResponseWriter, r *http.Request) {
	var req createUploadRequestBody
	if !decodeJSON(w, r, &req) {
		return
	}

	c, err := h.store.GetCollectionByName(r.Context(), req.Collection)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, CodeNotFound, "collection does not exist")
		return
	}
	if err != nil {
		h.internalServerError(w, "lookup collection", err)
		return
	}

	// Validate target_folder path if non-empty.
	targetFolder := ""
	if strings.TrimSpace(req.TargetFolder) != "" {
		var ok bool
		targetFolder, ok = h.cleanPathStr(w, req.TargetFolder)
		if !ok {
			return
		}
	}

	// Validate and prepare file_metadata; uploaded files default to private
	// (artifactsd-m9e.24).
	fileMetaJSON, ok := h.prepareMetadata(w, r, req.FileMetadata)
	if !ok {
		return
	}
	fileMetaJSON, err = uploadrequest.PrepareFileMetadata(fileMetaJSON, req.AllowUploaderAccess)
	if errors.Is(err, uploadrequest.ErrUploaderAccessNeedsVisibility) {
		writeError(w, http.StatusBadRequest, CodeBadRequest, err.Error())
		return
	}
	if err != nil {
		h.internalServerError(w, "prepare file metadata", err)
		return
	}

	notifyEmails, ok := h.validateNotifyEmails(w, req.NotifyEmails)
	if !ok {
		return
	}
	style := store.UploadPageModern
	if req.Style != "" {
		if !store.ValidUploadPageStyle(req.Style) {
			writeError(w, http.StatusBadRequest, CodeBadRequest, errInvalidStyle)
			return
		}
		style = req.Style
	}

	// Validate max_file_size ≤ server limit.
	if req.MaxFileSize != nil && *req.MaxFileSize > h.cfg.Limits.MaxUploadSize {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "max_file_size exceeds server limit")
		return
	}

	var expiresAt *time.Time
	if req.ExpiresAt != nil {
		t, err := time.Parse(time.RFC3339, *req.ExpiresAt)
		if err != nil {
			writeError(w, http.StatusBadRequest, CodeBadRequest, "expires_at must be RFC3339")
			return
		}
		if !t.After(time.Now()) {
			writeError(w, http.StatusBadRequest, CodeBadRequest, "expires_at must be in the future")
			return
		}
		expiresAt = &t
	}

	requestID, err := auth.GenerateUploadRequestID()
	if err != nil {
		h.internalServerError(w, "generate request id", err)
		return
	}

	ur := &store.UploadRequest{
		RequestID:            requestID,
		CollectionID:         c.ID,
		TargetFolder:         targetFolder,
		Label:                req.Label,
		Description:          req.Description,
		Style:                style,
		FileMetadata:         fileMetaJSON,
		AllowUploaderAccess:  req.AllowUploaderAccess,
		SingleUse:            req.SingleUse,
		UseSubmissionFolders: req.UseSubmissionFolders,
		AllowOverwrite:       req.AllowOverwrite,
		NotifyEmails:         notifyEmails,
		MaxFiles:             req.MaxFiles,
		MaxFileSize:          req.MaxFileSize,
		ExpiresAt:            expiresAt,
	}
	if err := h.store.CreateUploadRequest(r.Context(), ur); err != nil {
		h.internalServerError(w, "create upload request", err)
		return
	}
	_ = h.audit.Record(r.Context(), &audit.Entry{
		Action: audit.ActionUploadRequestCreate,
		Actor:  actor(r),
		Target: c.Name + " " + requestID,
	})
	writeJSON(w, http.StatusCreated, h.toUploadRequestView(c.Name, ur))
}

// listUploadRequests lists all upload requests (design/15 §5).
func (h *Handler) listUploadRequests(w http.ResponseWriter, r *http.Request) {
	reqs, err := h.store.ListUploadRequests(r.Context(), nil)
	if err != nil {
		h.internalServerError(w, "list upload requests", err)
		return
	}

	// Batch-load collection names.
	colNames := make(map[int64]string)
	items := make([]uploadRequestView, 0, len(reqs))
	for _, ur := range reqs {
		name, ok := colNames[ur.CollectionID]
		if !ok {
			c, err := h.store.GetCollection(r.Context(), ur.CollectionID)
			if err == nil {
				name = c.Name
			}
			colNames[ur.CollectionID] = name
		}
		items = append(items, h.toUploadRequestView(name, ur))
	}
	writeJSON(w, http.StatusOK, listResponse[uploadRequestView]{Items: items})
}

// getUploadRequest returns one upload request by request_id (design/15 §5).
func (h *Handler) getUploadRequest(w http.ResponseWriter, r *http.Request) {
	ur, c, ok := h.lookupUploadRequest(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, h.toUploadRequestView(c.Name, ur))
}

// patchUploadRequest changes the settings of an upload request (design/15 §5).
// The new settings apply to uploads from now on; files already uploaded keep
// the metadata they were stored with.
func (h *Handler) patchUploadRequest(w http.ResponseWriter, r *http.Request) {
	ur, c, ok := h.lookupUploadRequest(w, r)
	if !ok {
		return
	}
	var req patchUploadRequestBody
	if !decodeJSON(w, r, &req) {
		return
	}

	if req.Collection != nil && *req.Collection != c.Name {
		nc, err := h.store.GetCollectionByName(r.Context(), *req.Collection)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, CodeNotFound, "collection does not exist")
			return
		}
		if err != nil {
			h.internalServerError(w, "lookup collection", err)
			return
		}
		c = nc
		ur.CollectionID = nc.ID
	}
	if req.TargetFolder != nil {
		ur.TargetFolder = ""
		if strings.TrimSpace(*req.TargetFolder) != "" {
			if ur.TargetFolder, ok = h.cleanPathStr(w, *req.TargetFolder); !ok {
				return
			}
		}
	}
	if req.Label != nil {
		ur.Label = emptyToNil(*req.Label)
	}
	if req.Description != nil {
		ur.Description = emptyToNil(*req.Description)
	}
	if req.Style != nil {
		if !store.ValidUploadPageStyle(*req.Style) {
			writeError(w, http.StatusBadRequest, CodeBadRequest, errInvalidStyle)
			return
		}
		ur.Style = *req.Style
	}
	if req.AllowUploaderAccess != nil {
		ur.AllowUploaderAccess = *req.AllowUploaderAccess
	}
	if req.SingleUse != nil {
		ur.SingleUse = *req.SingleUse
	}
	if req.UseSubmissionFolders != nil {
		ur.UseSubmissionFolders = *req.UseSubmissionFolders
	}
	if req.AllowOverwrite != nil {
		ur.AllowOverwrite = *req.AllowOverwrite
	}
	if req.MaxFiles != nil {
		switch {
		case *req.MaxFiles < 0:
			writeError(w, http.StatusBadRequest, CodeBadRequest, "max_files must not be negative (0 = unlimited)")
			return
		case *req.MaxFiles == 0:
			ur.MaxFiles = nil
		default:
			ur.MaxFiles = req.MaxFiles
		}
	}
	if req.MaxFileSize != nil {
		switch {
		case *req.MaxFileSize < 0:
			writeError(w, http.StatusBadRequest, CodeBadRequest, "max_file_size must not be negative (0 = server limit)")
			return
		case *req.MaxFileSize > h.cfg.Limits.MaxUploadSize:
			writeError(w, http.StatusBadRequest, CodeBadRequest, "max_file_size exceeds server limit")
			return
		case *req.MaxFileSize == 0:
			ur.MaxFileSize = nil
		default:
			ur.MaxFileSize = req.MaxFileSize
		}
	}
	if req.ExpiresAt != nil {
		if *req.ExpiresAt == "" {
			ur.ExpiresAt = nil
		} else {
			t, err := time.Parse(time.RFC3339, *req.ExpiresAt)
			if err != nil {
				writeError(w, http.StatusBadRequest, CodeBadRequest, "expires_at must be RFC3339")
				return
			}
			if !t.After(time.Now()) {
				writeError(w, http.StatusBadRequest, CodeBadRequest, "expires_at must be in the future; set status to closed to stop uploads now")
				return
			}
			ur.ExpiresAt = &t
		}
	}
	closeLink := false
	if req.Status != nil {
		if *req.Status != store.UploadRequestClosed {
			writeError(w, http.StatusBadRequest, CodeBadRequest, "status may only be set to 'closed' via PATCH; use DELETE to revoke")
			return
		}
		closeLink = true
	}
	if req.NotifyEmails != nil {
		emails, ok := h.validateNotifyEmails(w, *req.NotifyEmails)
		if !ok {
			return
		}
		ur.NotifyEmails = emails
	}

	fileMeta := ur.FileMetadata
	if len(req.FileMetadata) > 0 {
		if fileMeta, ok = h.prepareMetadata(w, r, req.FileMetadata); !ok {
			return
		}
	}
	// Uploaded files default to private, and uploader access needs public or
	// unlisted files (artifactsd-m9e.24), whichever of the two changed.
	fileMeta, err := uploadrequest.PrepareFileMetadata(fileMeta, ur.AllowUploaderAccess)
	if errors.Is(err, uploadrequest.ErrUploaderAccessNeedsVisibility) {
		writeError(w, http.StatusBadRequest, CodeBadRequest, err.Error())
		return
	}
	if err != nil {
		h.internalServerError(w, "prepare file metadata", err)
		return
	}
	ur.FileMetadata = fileMeta

	if err := h.store.UpdateUploadRequest(r.Context(), ur); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, CodeNotFound, "upload request does not exist")
			return
		}
		h.internalServerError(w, "update upload request", err)
		return
	}
	// Closing only moves an active link; a link that is already closed,
	// revoked or expired stays as it is.
	if closeLink {
		err := h.store.CloseUploadRequest(r.Context(), ur.RequestID, store.UploadRequestClosed, time.Now().UTC())
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			h.internalServerError(w, "close upload request", err)
			return
		}
	}
	_ = h.audit.Record(r.Context(), &audit.Entry{
		Action: audit.ActionUploadRequestUpdate,
		Actor:  actor(r),
		Target: c.Name + " " + ur.RequestID,
	})
	reloaded, err := h.store.GetUploadRequest(r.Context(), ur.RequestID)
	if err != nil {
		h.internalServerError(w, "reload upload request", err)
		return
	}
	writeJSON(w, http.StatusOK, h.toUploadRequestView(c.Name, reloaded))
}

const errInvalidStyle = `style must be "modern" or "retro"`

// emptyToNil maps "" to nil, the stored form of an unset optional text.
func emptyToNil(s string) *string {
	if s = strings.TrimSpace(s); s == "" {
		return nil
	}
	return &s
}

// deleteUploadRequest revokes an upload request (design/15 §5).
func (h *Handler) deleteUploadRequest(w http.ResponseWriter, r *http.Request) {
	ur, c, ok := h.lookupUploadRequest(w, r)
	if !ok {
		return
	}
	now := time.Now().UTC()
	if err := h.store.CloseUploadRequest(r.Context(), ur.RequestID, store.UploadRequestRevoked, now); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			// Already revoked — idempotent.
		} else {
			h.internalServerError(w, "revoke upload request", err)
			return
		}
	}
	_ = h.audit.Record(r.Context(), &audit.Entry{
		Action: audit.ActionUploadRequestRevoke,
		Actor:  actor(r),
		Target: c.Name + " " + ur.RequestID,
	})
	w.WriteHeader(http.StatusNoContent)
}

// listUploadRequestSubmissions returns submissions for one request (design/15 §5).
func (h *Handler) listUploadRequestSubmissions(w http.ResponseWriter, r *http.Request) {
	ur, _, ok := h.lookupUploadRequest(w, r)
	if !ok {
		return
	}
	subs, err := h.store.ListUploadRequestSubmissions(r.Context(), ur.ID)
	if err != nil {
		h.internalServerError(w, "list submissions", err)
		return
	}
	items := make([]uploadRequestSubmissionView, 0, len(subs))
	for _, sub := range subs {
		items = append(items, uploadRequestSubmissionView{
			SubmissionID: sub.SubmissionID,
			FileCount:    sub.FileCount,
			TotalBytes:   sub.TotalBytes,
			ClientIP:     sub.ClientIP,
			CreatedAt:    sub.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, listResponse[uploadRequestSubmissionView]{Items: items})
}

// validateNotifyEmails checks notification recipients and that mail can be
// sent at all, answering 400 otherwise.
func (h *Handler) validateNotifyEmails(w http.ResponseWriter, in []string) ([]string, bool) {
	emails, err := uploadrequest.ValidateNotifyEmails(in)
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, err.Error())
		return nil, false
	}
	if len(emails) > 0 && !h.cfg.SMTP.Enabled() {
		writeError(w, http.StatusBadRequest, CodeBadRequest, uploadrequest.ErrNotifyNeedsSMTP.Error())
		return nil, false
	}
	return emails, true
}

// lookupUploadRequest resolves {request_id} and its collection.
func (h *Handler) lookupUploadRequest(w http.ResponseWriter, r *http.Request) (*store.UploadRequest, *store.Collection, bool) {
	ur, err := h.store.GetUploadRequest(r.Context(), r.PathValue("request_id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, CodeNotFound, "upload request does not exist")
		return nil, nil, false
	}
	if err != nil {
		h.internalServerError(w, "lookup upload request", err)
		return nil, nil, false
	}
	c, err := h.store.GetCollection(r.Context(), ur.CollectionID)
	if err != nil {
		h.internalServerError(w, "lookup upload request collection", err)
		return nil, nil, false
	}
	return ur, c, true
}
