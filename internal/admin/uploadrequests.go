package admin

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jdelic/artifactsd/internal/audit"
	"github.com/jdelic/artifactsd/internal/auth"
	"github.com/jdelic/artifactsd/internal/durations"
	"github.com/jdelic/artifactsd/internal/session"
	"github.com/jdelic/artifactsd/internal/store"
	"github.com/jdelic/artifactsd/internal/units"
	"github.com/jdelic/artifactsd/internal/uploadrequest"
)

// uploadRequestRow is one row of the upload requests table.
type uploadRequestRow struct {
	RequestID     string
	URL           string
	Collection    string
	TargetFolder  string
	Label         string
	Status        string
	SingleUse     bool
	FilesUploaded int64
	CreatedAt     string
	ExpiresAt     string
	NotifyEmails  string
}

// uploadRequestsPanelData backs the "uploadrequests_panel" partial.
type uploadRequestsPanelData struct {
	AdminPath   string
	Collections []string
	Requests    []uploadRequestRow
	NewURL      string
	Error       string
	// Form holds the create form's initial settings (all empty, files private).
	Form uploadRequestEditData
}

var uploadRequestsFKeys = []fkey{{"Alt-C", "Create"}, {"Alt-U", "Upload Requests"}, {"Alt-L", "Logout"}}

// allUploadRequests renders the cross-collection upload requests screen (design/15 §6).
func (h *Handler) allUploadRequests(w http.ResponseWriter, r *http.Request) {
	data, err := h.loadUploadRequestsPanel(r, "", "")
	if err != nil {
		http.Error(w, "loading upload requests: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.render(w, r, "uploadrequests", uploadRequestsFKeys, "READY", "Upload Request Links", data)
}

// createUploadRequest mints a new upload request link (design/15 §5).
func (h *Handler) createUploadRequest(w http.ResponseWriter, r *http.Request) {
	collection := r.FormValue("collection")
	if collection == "" {
		h.renderUploadRequestsPanel(w, r, "", "collection is required")
		return
	}
	c, ok := h.lookupCollectionByName(w, r, collection)
	if !ok {
		return
	}

	ctx := r.Context()
	requestID, err := auth.GenerateUploadRequestID()
	if err != nil {
		http.Error(w, "generating upload request id: "+err.Error(), http.StatusInternalServerError)
		return
	}

	ur := &store.UploadRequest{
		RequestID:    requestID,
		CollectionID: c.ID,
		FileMetadata: []byte(`{}`),
	}
	if msg, err := h.applyUploadRequestForm(r, ur); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	} else if msg != "" {
		h.renderUploadRequestsPanel(w, r, "", msg)
		return
	}

	if err := h.store.CreateUploadRequest(ctx, ur); err != nil {
		h.renderUploadRequestsPanel(w, r, "", "creating upload request: "+err.Error())
		return
	}
	if h.audit != nil {
		id := session.FromContext(ctx)
		_ = h.audit.Record(ctx, &audit.Entry{
			Action: audit.ActionUploadRequestCreate,
			Actor:  actorOf(id),
			Target: c.Name + " " + requestID,
		})
	}
	h.renderUploadRequestsPanel(w, r, h.uploadRequestURL(requestID), "")
}

// applyUploadRequestForm copies the create/edit form's settings onto ur. The
// form always carries every setting, so an empty field clears it and an
// unchecked box turns it off. The file visibility is set inside ur's existing
// file_metadata, so other metadata (e.g. crawl settings from the API or CLI)
// is kept. It returns a message for the user when the input is invalid, or an
// error for an internal failure.
func (h *Handler) applyUploadRequestForm(r *http.Request, ur *store.UploadRequest) (string, error) {
	targetFolder, err := uploadrequest.CleanTargetFolder(r.FormValue("target_folder"))
	if err != nil {
		return err.Error(), nil
	}
	ur.TargetFolder = targetFolder
	ur.Label = optionalText(r.FormValue("label"))
	ur.Description = optionalText(r.FormValue("description"))
	switch style := r.FormValue("style"); {
	case style == "":
		ur.Style = store.UploadPageModern
	case store.ValidUploadPageStyle(style):
		ur.Style = style
	default:
		return "invalid page style: " + style, nil
	}

	// The absolute/relative expiry pair mirrors the CLI's --expires /
	// --expires-in convention (design/10 §2). Both empty: no expiry.
	expiresAt := strings.TrimSpace(r.FormValue("expires_at"))
	expiresIn := strings.TrimSpace(r.FormValue("expires_in"))
	switch {
	case expiresAt != "" && expiresIn != "":
		return "set either an absolute expiry or a duration, not both", nil
	case expiresAt != "":
		t, err := time.Parse(time.RFC3339, expiresAt)
		if err != nil {
			return "invalid expires_at (want RFC3339): " + expiresAt, nil
		}
		ur.ExpiresAt = &t
	case expiresIn != "":
		d, err := durations.Parse(expiresIn)
		if err != nil {
			return "invalid expires_in (want a duration like 7d): " + expiresIn, nil
		}
		t := time.Now().UTC().Add(d)
		ur.ExpiresAt = &t
	default:
		ur.ExpiresAt = nil
	}

	ur.SingleUse = r.FormValue("single_use") == "on"
	ur.UseSubmissionFolders = r.FormValue("use_submission_folders") == "on"
	ur.AllowUploaderAccess = r.FormValue("allow_uploader_access") == "on"
	ur.AllowOverwrite = r.FormValue("allow_overwrite") == "on"

	notifyEmails, err := uploadrequest.ParseNotifyEmails(r.FormValue("notify_emails"))
	if err != nil {
		return err.Error(), nil
	}
	switch {
	case h.cfg.SMTP.Enabled():
		ur.NotifyEmails = notifyEmails
	case len(notifyEmails) > 0:
		return uploadrequest.ErrNotifyNeedsSMTP.Error(), nil
	default:
		// The field is disabled, so browsers leave it out: keep the stored list.
	}

	ur.MaxFiles = nil
	if v := strings.TrimSpace(r.FormValue("max_files")); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 {
			return "invalid max files: " + v, nil
		}
		ur.MaxFiles = &n
	}
	ur.MaxFileSize = nil
	if v := strings.TrimSpace(r.FormValue("max_file_size")); v != "" {
		sz, err := units.ParseByteSize(v)
		if err != nil {
			return "invalid max file size: " + err.Error(), nil
		}
		if sz > h.cfg.Limits.MaxUploadSize {
			return "max file size exceeds the server upload limit", nil
		}
		ur.MaxFileSize = &sz
	}

	fileMeta := ur.FileMetadata
	if vis := r.FormValue("file_visibility"); vis != "" {
		switch vis {
		case "public", "unlisted", "protected", "private":
			var err error
			if fileMeta, err = withVisibility(fileMeta, vis); err != nil {
				return "", fmt.Errorf("encoding file metadata: %w", err)
			}
		default:
			return "invalid file visibility: " + vis, nil
		}
	}
	// Uploaded files default to private (artifactsd-m9e.24).
	fileMeta, err = uploadrequest.PrepareFileMetadata(fileMeta, ur.AllowUploaderAccess)
	if errors.Is(err, uploadrequest.ErrUploaderAccessNeedsVisibility) {
		return "showing file URLs to uploaders requires public or unlisted visibility", nil
	}
	if err != nil {
		return "", fmt.Errorf("preparing file metadata: %w", err)
	}
	ur.FileMetadata = fileMeta
	return "", nil
}

// withVisibility returns the metadata document raw with access.visibility set
// to vis, keeping every other key.
func withVisibility(raw json.RawMessage, vis string) (json.RawMessage, error) {
	doc := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, err
		}
	}
	access, _ := doc["access"].(map[string]any)
	if access == nil {
		access = map[string]any{}
	}
	access["visibility"] = vis
	doc["access"] = access
	return json.Marshal(doc)
}

// optionalText maps a form value to the stored form of optional text: nil
// when blank.
func optionalText(v string) *string {
	if v = strings.TrimSpace(v); v == "" {
		return nil
	}
	return &v
}

// uploadRequestEditData backs the "uploadrequest_edit" page and its panel.
type uploadRequestEditData struct {
	AdminPath            string
	RequestID            string
	URL                  string
	Collection           string
	Collections          []string // choices for the edit form's collection select
	Status               string
	FilesUploaded        int64
	TargetFolder         string
	Label                string
	Description          string
	Style                string
	ExpiresAt            string
	MaxFiles             string
	MaxFileSize          string
	FileVisibility       string
	SingleUse            bool
	UseSubmissionFolders bool
	AllowUploaderAccess  bool
	AllowOverwrite       bool
	NotifyEmails         string
	// SMTPEnabled gates the notification field: without an SMTP server it is
	// shown disabled with a note saying why (design/15 §12).
	SMTPEnabled bool
	Saved       bool
	Error       string
}

var uploadRequestEditFKeys = []fkey{{"Alt-S", "Save"}, {"Alt-U", "Upload Requests"}, {"Alt-L", "Logout"}}

// editUploadRequest renders the edit page of one upload request link.
func (h *Handler) editUploadRequest(w http.ResponseWriter, r *http.Request) {
	ur, ok := h.lookupUploadRequest(w, r)
	if !ok {
		return
	}
	data, err := h.uploadRequestEditData(r, ur)
	if err != nil {
		http.Error(w, "loading upload request: "+err.Error(), http.StatusInternalServerError)
		return
	}
	title := "Upload request " + ur.RequestID
	if ur.Label != nil {
		title = "Upload request: " + *ur.Label
	}
	h.render(w, r, "uploadrequest_edit", uploadRequestEditFKeys, "READY", title, data)
}

// saveUploadRequest saves the edit form. The new settings apply to uploads
// from now on; files already uploaded keep the metadata they were stored with.
func (h *Handler) saveUploadRequest(w http.ResponseWriter, r *http.Request) {
	ur, ok := h.lookupUploadRequest(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	edited := *ur
	msg, err := h.applyUploadRequestForm(r, &edited)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if name := r.FormValue("collection"); msg == "" && name != "" {
		c, err := h.store.GetCollectionByName(ctx, name)
		switch {
		case errors.Is(err, store.ErrNotFound):
			msg = "unknown collection: " + name
		case err != nil:
			http.Error(w, "looking up collection: "+err.Error(), http.StatusInternalServerError)
			return
		default:
			edited.CollectionID = c.ID
		}
	}
	if msg == "" {
		if err := h.store.UpdateUploadRequest(ctx, &edited); err != nil {
			msg = "saving upload request: " + err.Error()
		}
	}
	// On error, show the stored settings again; on success, the saved ones.
	shown := ur
	if msg == "" {
		if shown, err = h.store.GetUploadRequest(ctx, ur.RequestID); err != nil {
			http.Error(w, "reloading upload request: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if h.audit != nil {
			_ = h.audit.Record(ctx, &audit.Entry{
				Action: audit.ActionUploadRequestUpdate,
				Actor:  actorOf(session.FromContext(ctx)),
				Target: ur.RequestID,
			})
		}
	}
	data, err := h.uploadRequestEditData(r, shown)
	if err != nil {
		http.Error(w, "loading upload request: "+err.Error(), http.StatusInternalServerError)
		return
	}
	data.Saved = msg == ""
	data.Error = msg
	h.renderPartial(w, "uploadrequest_edit_panel", data)
}

// lookupUploadRequest loads {request_id}, answering 404 when it does not exist.
func (h *Handler) lookupUploadRequest(w http.ResponseWriter, r *http.Request) (*store.UploadRequest, bool) {
	ur, err := h.store.GetUploadRequest(r.Context(), r.PathValue("request_id"))
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "upload request does not exist", http.StatusNotFound)
		return nil, false
	}
	if err != nil {
		http.Error(w, "looking up upload request: "+err.Error(), http.StatusInternalServerError)
		return nil, false
	}
	return ur, true
}

func (h *Handler) uploadRequestEditData(r *http.Request, ur *store.UploadRequest) (uploadRequestEditData, error) {
	c, err := h.store.GetCollection(r.Context(), ur.CollectionID)
	if err != nil {
		return uploadRequestEditData{}, err
	}
	cols, err := h.store.ListCollections(r.Context())
	if err != nil {
		return uploadRequestEditData{}, err
	}
	names := make([]string, 0, len(cols))
	for _, col := range cols {
		names = append(names, col.Name)
	}
	d := uploadRequestEditData{
		Collections:          names,
		AdminPath:            h.cfg.Admin.Path,
		RequestID:            ur.RequestID,
		URL:                  h.uploadRequestURL(ur.RequestID),
		Collection:           c.Name,
		Status:               ur.Status,
		FilesUploaded:        ur.FilesUploaded,
		TargetFolder:         ur.TargetFolder,
		SingleUse:            ur.SingleUse,
		UseSubmissionFolders: ur.UseSubmissionFolders,
		AllowUploaderAccess:  ur.AllowUploaderAccess,
		AllowOverwrite:       ur.AllowOverwrite,
		FileVisibility:       "private",
		NotifyEmails:         strings.Join(ur.NotifyEmails, ", "),
		SMTPEnabled:          h.cfg.SMTP.Enabled(),
		Style:                ur.Style,
	}
	if ur.Label != nil {
		d.Label = *ur.Label
	}
	if ur.Description != nil {
		d.Description = *ur.Description
	}
	if ur.ExpiresAt != nil {
		d.ExpiresAt = ur.ExpiresAt.UTC().Format(time.RFC3339)
	}
	if ur.MaxFiles != nil {
		d.MaxFiles = strconv.FormatInt(*ur.MaxFiles, 10)
	}
	if ur.MaxFileSize != nil {
		d.MaxFileSize = exactByteSize(*ur.MaxFileSize)
	}
	var fm struct {
		Access struct {
			Visibility string `json:"visibility"`
		} `json:"access"`
	}
	if json.Unmarshal(ur.FileMetadata, &fm) == nil && fm.Access.Visibility != "" {
		d.FileVisibility = fm.Access.Visibility
	}
	return d, nil
}

// exactByteSize formats n with the largest 1024-based unit that divides it
// exactly, so units.ParseByteSize reads back the same number ("10MB", "1500").
func exactByteSize(n int64) string {
	for _, u := range []struct {
		suffix string
		size   int64
	}{{"TB", 1 << 40}, {"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}} {
		if n >= u.size && n%u.size == 0 {
			return strconv.FormatInt(n/u.size, 10) + u.suffix
		}
	}
	return strconv.FormatInt(n, 10)
}

// revokeUploadRequest revokes an upload request link (design/15 §5).
func (h *Handler) revokeUploadRequest(w http.ResponseWriter, r *http.Request) {
	requestID := r.PathValue("request_id")
	ctx := r.Context()

	ur, err := h.store.GetUploadRequest(ctx, requestID)
	if errors.Is(err, store.ErrNotFound) {
		h.renderUploadRequestsPanel(w, r, "", "upload request does not exist")
		return
	}
	if err != nil {
		http.Error(w, "looking up upload request: "+err.Error(), http.StatusInternalServerError)
		return
	}

	if err := h.store.CloseUploadRequest(ctx, ur.RequestID, store.UploadRequestRevoked, time.Now().UTC()); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			h.renderUploadRequestsPanel(w, r, "", "revoking upload request: "+err.Error())
			return
		}
	}
	if h.audit != nil {
		id := session.FromContext(ctx)
		_ = h.audit.Record(ctx, &audit.Entry{
			Action: audit.ActionUploadRequestRevoke,
			Actor:  actorOf(id),
			Target: ur.RequestID,
		})
	}
	h.renderUploadRequestsPanel(w, r, "", "")
}

func (h *Handler) renderUploadRequestsPanel(w http.ResponseWriter, r *http.Request, newURL, errMsg string) {
	data, err := h.loadUploadRequestsPanel(r, newURL, errMsg)
	if err != nil {
		http.Error(w, "loading upload requests: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.renderPartial(w, "uploadrequests_panel", data)
}

func (h *Handler) loadUploadRequestsPanel(r *http.Request, newURL, errMsg string) (uploadRequestsPanelData, error) {
	ctx := r.Context()

	urs, err := h.store.ListUploadRequests(ctx, nil)
	if err != nil {
		return uploadRequestsPanelData{}, err
	}

	cols, err := h.store.ListCollections(ctx)
	if err != nil {
		return uploadRequestsPanelData{}, err
	}
	colNames := make(map[int64]string, len(cols))
	colList := make([]string, 0, len(cols))
	for _, c := range cols {
		colNames[c.ID] = c.Name
		colList = append(colList, c.Name)
	}

	rows := make([]uploadRequestRow, 0, len(urs))
	for _, ur := range urs {
		row := uploadRequestRow{
			RequestID:     ur.RequestID,
			URL:           h.uploadRequestURL(ur.RequestID),
			Collection:    colNames[ur.CollectionID],
			TargetFolder:  ur.TargetFolder,
			Status:        ur.Status,
			SingleUse:     ur.SingleUse,
			FilesUploaded: ur.FilesUploaded,
			CreatedAt:     ur.CreatedAt.UTC().Format("2006-01-02 15:04"),
			NotifyEmails:  strings.Join(ur.NotifyEmails, ", "),
		}
		if ur.Label != nil {
			row.Label = *ur.Label
		}
		if ur.ExpiresAt != nil {
			row.ExpiresAt = ur.ExpiresAt.UTC().Format("2006-01-02 15:04")
		}
		rows = append(rows, row)
	}

	return uploadRequestsPanelData{
		AdminPath:   h.cfg.Admin.Path,
		Collections: colList,
		Requests:    rows,
		NewURL:      newURL,
		Error:       errMsg,
		Form:        uploadRequestEditData{FileVisibility: "private", Style: store.UploadPageModern, SMTPEnabled: h.cfg.SMTP.Enabled()},
	}, nil
}

func (h *Handler) uploadRequestURL(requestID string) string {
	return strings.TrimRight(h.cfg.Server.BaseURL, "/") + "/r/" + requestID
}
