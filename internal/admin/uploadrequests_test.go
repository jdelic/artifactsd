package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jdelic/artifactsd/internal/session"
	"github.com/jdelic/artifactsd/internal/store"
	"github.com/jdelic/artifactsd/internal/webfont"
)

// TestCreateUploadRequest_AllFields covers the admin create form's full
// field set (artifactsd-nml): description, limits, behavior toggles, the
// file-visibility metadata, and the split expires_at/expires_in pair.
func TestCreateUploadRequest_AllFields(t *testing.T) {
	ha := newHarness(t)
	col := &store.Collection{Name: "inbox", Metadata: []byte(`{}`)}
	if err := ha.st.CreateCollection(context.Background(), col); err != nil {
		t.Fatalf("create collection: %v", err)
	}
	id := &session.Identity{Subject: "u1", Email: "admin@example.com", Expiry: time.Now().Add(time.Hour)}

	form := url.Values{
		"collection":             {"inbox"},
		"target_folder":          {"q2"},
		"label":                  {"Q2 deliverables"},
		"description":            {"PDF or DOCX please"},
		"expires_in":             {"7d"},
		"max_files":              {"50"},
		"max_file_size":          {"10MB"},
		"file_visibility":        {"unlisted"},
		"single_use":             {"on"},
		"use_submission_folders": {"on"},
		"allow_uploader_access":  {"on"},
		"allow_overwrite":        {"on"},
		"style":                  {"retro"},
	}
	r := withIdentity(httptest.NewRequest(http.MethodPost, "/upload-requests",
		strings.NewReader(form.Encode())), id)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	ha.h.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("create = %d, body %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "nc-error") {
		t.Fatalf("create rendered an error: %s", rec.Body.String())
	}

	urs, err := ha.st.ListUploadRequests(context.Background(), &col.ID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(urs) != 1 {
		t.Fatalf("requests = %d, want 1", len(urs))
	}
	ur := urs[0]
	if ur.Description == nil || *ur.Description != "PDF or DOCX please" {
		t.Errorf("description = %v", ur.Description)
	}
	if ur.MaxFiles == nil || *ur.MaxFiles != 50 {
		t.Errorf("max_files = %v", ur.MaxFiles)
	}
	if ur.MaxFileSize == nil || *ur.MaxFileSize != 10<<20 {
		t.Errorf("max_file_size = %v, want %d (10MB, 1024-based)", ur.MaxFileSize, 10<<20)
	}
	if !ur.SingleUse || !ur.UseSubmissionFolders || !ur.AllowUploaderAccess || !ur.AllowOverwrite {
		t.Errorf("toggles = single_use:%v submission_folders:%v uploader_access:%v overwrite:%v, want all true",
			ur.SingleUse, ur.UseSubmissionFolders, ur.AllowUploaderAccess, ur.AllowOverwrite)
	}
	if ur.ExpiresAt == nil {
		t.Error("expires_at not set from expires_in duration")
	}
	if ur.Style != store.UploadPageRetro {
		t.Errorf("style = %q, want retro", ur.Style)
	}
	var meta struct {
		Access struct {
			Visibility string `json:"visibility"`
		} `json:"access"`
	}
	if err := json.Unmarshal(ur.FileMetadata, &meta); err != nil {
		t.Fatalf("file_metadata json: %v (%s)", err, ur.FileMetadata)
	}
	if meta.Access.Visibility != "unlisted" {
		t.Errorf("file_metadata = %s, want visibility unlisted", ur.FileMetadata)
	}
}

// TestCreateUploadRequest_DefaultsPrivate: without a visibility the link's
// files are private, and uploader access then cannot be enabled.
func TestCreateUploadRequest_DefaultsPrivate(t *testing.T) {
	ha := newHarness(t)
	col := &store.Collection{Name: "inbox", Metadata: []byte(`{}`)}
	if err := ha.st.CreateCollection(context.Background(), col); err != nil {
		t.Fatalf("create collection: %v", err)
	}
	id := &session.Identity{Subject: "u1", Email: "admin@example.com", Expiry: time.Now().Add(time.Hour)}
	post := func(form url.Values) string {
		r := withIdentity(httptest.NewRequest(http.MethodPost, "/upload-requests",
			strings.NewReader(form.Encode())), id)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		ha.h.ServeHTTP(rec, r)
		return rec.Body.String()
	}
	post(url.Values{"collection": {"inbox"}})
	urs, _ := ha.st.ListUploadRequests(context.Background(), &col.ID)
	if len(urs) != 1 || !strings.Contains(string(urs[0].FileMetadata), `"visibility":"private"`) {
		t.Fatalf("default link: %d links, metadata %s", len(urs), urs[0].FileMetadata)
	}
	body := post(url.Values{"collection": {"inbox"}, "file_visibility": {"private"}, "allow_uploader_access": {"on"}})
	if !strings.Contains(body, "requires public or unlisted") {
		t.Errorf("private + uploader access: want an error, body: %s", body)
	}
}

// TestCreateUploadRequest_ExpiryPairExclusive rejects setting both the
// absolute and the relative expiry, mirroring the CLI flag pair.
func TestCreateUploadRequest_ExpiryPairExclusive(t *testing.T) {
	ha := newHarness(t)
	col := &store.Collection{Name: "inbox", Metadata: []byte(`{}`)}
	if err := ha.st.CreateCollection(context.Background(), col); err != nil {
		t.Fatalf("create collection: %v", err)
	}
	id := &session.Identity{Subject: "u1", Email: "admin@example.com", Expiry: time.Now().Add(time.Hour)}

	form := url.Values{
		"collection": {"inbox"},
		"expires_in": {"7d"},
		"expires_at": {"2039-01-01T00:00:00Z"},
	}
	r := withIdentity(httptest.NewRequest(http.MethodPost, "/upload-requests",
		strings.NewReader(form.Encode())), id)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	ha.h.ServeHTTP(rec, r)
	if !strings.Contains(rec.Body.String(), "not both") {
		t.Errorf("want both-expiry error, body: %s", rec.Body.String())
	}
	if urs, _ := ha.st.ListUploadRequests(context.Background(), &col.ID); len(urs) != 0 {
		t.Errorf("requests = %d, want 0 (rejected)", len(urs))
	}
}

// postUploadRequest submits the create form and returns the rendered panel.
func postUploadRequest(t *testing.T, ha *harness, form url.Values) string {
	t.Helper()
	id := &session.Identity{Subject: "u1", Email: "admin@example.com", Expiry: time.Now().Add(time.Hour)}
	r := withIdentity(httptest.NewRequest(http.MethodPost, "/upload-requests",
		strings.NewReader(form.Encode())), id)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	ha.h.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("create = %d, body %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// TestCreateUploadRequest_NotifyEmails: with SMTP configured the field is
// enabled, its comma-separated list is validated and stored, and the list
// shows the recipients.
func TestCreateUploadRequest_NotifyEmails(t *testing.T) {
	ha := newHarnessEnv(t, map[string]string{
		"ARTIFACTSD_SMTP_HOST": "mail.example.com",
		"ARTIFACTSD_SMTP_FROM": "artifacts@example.com",
	})
	col := &store.Collection{Name: "inbox", Metadata: []byte(`{}`)}
	if err := ha.st.CreateCollection(context.Background(), col); err != nil {
		t.Fatalf("create collection: %v", err)
	}

	body := postUploadRequest(t, ha, url.Values{"collection": {"inbox"}, "notify_emails": {"not an email"}})
	if !strings.Contains(body, "invalid notification email") {
		t.Errorf("invalid address: want an error, body: %s", body)
	}

	body = postUploadRequest(t, ha, url.Values{"collection": {"inbox"}, "notify_emails": {"a@example.com, b@example.com"}})
	if strings.Contains(body, "nc-error") {
		t.Fatalf("create rendered an error: %s", body)
	}
	if strings.Contains(body, "Email notifications are unavailable") ||
		!regexp.MustCompile(`<input type="text" name="notify_emails"[^>]*>`).MatchString(body) ||
		regexp.MustCompile(`name="notify_emails"[^>]*disabled`).MatchString(body) {
		t.Errorf("field must be enabled with SMTP configured: %s", body)
	}
	if !strings.Contains(body, "a@example.com, b@example.com") {
		t.Errorf("list lacks the recipients: %s", body)
	}
	urs, err := ha.st.ListUploadRequests(context.Background(), &col.ID)
	if err != nil || len(urs) != 1 {
		t.Fatalf("list: %v (%d)", err, len(urs))
	}
	if got := strings.Join(urs[0].NotifyEmails, ","); got != "a@example.com,b@example.com" {
		t.Errorf("stored = %q", got)
	}
}

// TestCreateUploadRequest_NotifyDisabledWithoutSMTP: without SMTP the field is
// disabled with a note naming the missing settings, and a forged submission is
// refused.
func TestCreateUploadRequest_NotifyDisabledWithoutSMTP(t *testing.T) {
	ha := newHarness(t)
	col := &store.Collection{Name: "inbox", Metadata: []byte(`{}`)}
	if err := ha.st.CreateCollection(context.Background(), col); err != nil {
		t.Fatalf("create collection: %v", err)
	}
	body := postUploadRequest(t, ha, url.Values{"collection": {"inbox"}, "notify_emails": {"a@example.com"}})
	if !strings.Contains(body, "ARTIFACTSD_SMTP_HOST") || !strings.Contains(body, "nc-error") {
		t.Errorf("want a refusal naming the setting: %s", body)
	}
	if !regexp.MustCompile(`name="notify_emails"[^>]*disabled`).MatchString(body) ||
		!strings.Contains(body, "Email notifications are unavailable: no SMTP server is configured") {
		t.Errorf("field must be disabled with an explanatory note: %s", body)
	}
	if urs, _ := ha.st.ListUploadRequests(context.Background(), &col.ID); len(urs) != 0 {
		t.Errorf("link created despite the refusal")
	}
}

// TestCreateUploadRequest_TargetFolder: the form normalizes the folder like
// the API and refuses one that is not a valid path.
func TestCreateUploadRequest_TargetFolder(t *testing.T) {
	ha := newHarness(t)
	col := &store.Collection{Name: "inbox", Metadata: []byte(`{}`)}
	if err := ha.st.CreateCollection(context.Background(), col); err != nil {
		t.Fatalf("create collection: %v", err)
	}
	body := postUploadRequest(t, ha, url.Values{"collection": {"inbox"}, "target_folder": {"a/../b"}})
	if !strings.Contains(body, "invalid target folder") {
		t.Errorf("traversal not refused: %s", body)
	}
	postUploadRequest(t, ha, url.Values{"collection": {"inbox"}, "target_folder": {" /reports//2026/ "}})
	urs, err := ha.st.ListUploadRequests(context.Background(), &col.ID)
	if err != nil || len(urs) != 1 {
		t.Fatalf("list: %v (%d links, want 1)", err, len(urs))
	}
	if urs[0].TargetFolder != "reports/2026" {
		t.Errorf("stored folder = %q, want reports/2026", urs[0].TargetFolder)
	}
}

// TestEditUploadRequest: the edit page shows the stored settings; saving
// changes them (an empty field clears, an unchecked box turns off), keeps
// file_metadata keys the form does not show, and leaves the status alone.
func TestEditUploadRequest(t *testing.T) {
	ha := newHarness(t)
	ctx := context.Background()
	col := &store.Collection{Name: "inbox", Metadata: []byte(`{}`)}
	if err := ha.st.CreateCollection(ctx, col); err != nil {
		t.Fatalf("create collection: %v", err)
	}
	label, maxFiles, maxSize := "Old label", int64(5), int64(10<<20)
	ur := &store.UploadRequest{
		RequestID: "urq_admineditABCDEFGH", CollectionID: col.ID, TargetFolder: "old",
		Label: &label, MaxFiles: &maxFiles, MaxFileSize: &maxSize, SingleUse: true,
		FileMetadata: []byte(`{"access":{"visibility":"unlisted"},"crawl":{"indexable":false}}`),
	}
	if err := ha.st.CreateUploadRequest(ctx, ur); err != nil {
		t.Fatalf("create upload request: %v", err)
	}
	if err := ha.st.CloseUploadRequest(ctx, ur.RequestID, store.UploadRequestClosed, time.Now()); err != nil {
		t.Fatalf("close: %v", err)
	}
	other := &store.Collection{Name: "archive", Metadata: []byte(`{}`)}
	if err := ha.st.CreateCollection(ctx, other); err != nil {
		t.Fatalf("create collection: %v", err)
	}
	id := &session.Identity{Subject: "u1", Email: "admin@example.com", Expiry: time.Now().Add(time.Hour)}

	rec := httptest.NewRecorder()
	ha.h.ServeHTTP(rec, withIdentity(httptest.NewRequest(http.MethodGet, "/upload-requests/"+ur.RequestID, http.NoBody), id))
	if rec.Code != http.StatusOK {
		t.Fatalf("edit page = %d, body %s", rec.Code, rec.Body.String())
	}
	page := rec.Body.String()
	for _, want := range []string{
		`value="Old label"`, `value="old"`, `value="5"`, `value="10MB"`,
		`<option value="unlisted" selected>`, `name="single_use" value="on" checked`,
		`<option value="inbox" selected>`, `<option value="archive">`,
		`<option value="modern" selected>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("edit page lacks %s", want)
		}
	}

	save := func(form url.Values) string {
		t.Helper()
		r := withIdentity(httptest.NewRequest(http.MethodPost, "/upload-requests/"+ur.RequestID,
			strings.NewReader(form.Encode())), id)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		ha.h.ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("save = %d, body %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	body := save(url.Values{
		"collection":      {"archive"},
		"style":           {"retro"},
		"target_folder":   {"new"},
		"label":           {"New label"},
		"description":     {"Added later"},
		"file_visibility": {"private"},
		"max_file_size":   {"1MB"},
	})
	if !strings.Contains(body, "nc-saved") || strings.Contains(body, "nc-error") {
		t.Fatalf("save did not report success: %s", body)
	}
	got, err := ha.st.GetUploadRequest(ctx, ur.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CollectionID != other.ID {
		t.Errorf("collection_id = %d, want %d (archive)", got.CollectionID, other.ID)
	}
	if got.Style != store.UploadPageRetro {
		t.Errorf("style = %q, want retro", got.Style)
	}
	if got.TargetFolder != "new" || got.Label == nil || *got.Label != "New label" ||
		got.Description == nil || *got.Description != "Added later" {
		t.Errorf("folder/label/description = %q/%v/%v", got.TargetFolder, got.Label, got.Description)
	}
	if got.MaxFiles != nil || got.MaxFileSize == nil || *got.MaxFileSize != 1<<20 || got.SingleUse {
		t.Errorf("max_files/max_file_size/single_use = %v/%v/%v, want cleared/1MB/off", got.MaxFiles, got.MaxFileSize, got.SingleUse)
	}
	if !strings.Contains(string(got.FileMetadata), `"visibility":"private"`) ||
		!strings.Contains(string(got.FileMetadata), `"indexable":false`) {
		t.Errorf("file_metadata = %s, want private with crawl settings kept", got.FileMetadata)
	}
	if got.Status != store.UploadRequestClosed {
		t.Errorf("status = %q, want closed (saving must not reopen)", got.Status)
	}

	if body := save(url.Values{"collection": {"nope"}, "label": {"New label"}}); !strings.Contains(body, "unknown collection: nope") {
		t.Errorf("unknown collection: want an error, body %s", body)
	}

	// Invalid input changes nothing and shows the stored settings again.
	body = save(url.Values{"label": {"Rejected"}, "file_visibility": {"private"}, "allow_uploader_access": {"on"}})
	if !strings.Contains(body, "requires public or unlisted") || !strings.Contains(body, `value="New label"`) {
		t.Errorf("invalid save: want error and stored values, body %s", body)
	}
	if again, _ := ha.st.GetUploadRequest(ctx, ur.RequestID); *again.Label != "New label" {
		t.Errorf("label after rejected save = %q", *again.Label)
	}

	rec = httptest.NewRecorder()
	ha.h.ServeHTTP(rec, withIdentity(httptest.NewRequest(http.MethodGet, "/upload-requests/urq_nosuchlink", http.NoBody), id))
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown link = %d, want 404", rec.Code)
	}
}

// TestEditUploadRequest_NotifyEmails: the edit form shows and changes the
// addresses. Without SMTP the field is disabled, so browsers do not send it,
// and saving must keep the stored addresses.
func TestEditUploadRequest_NotifyEmails(t *testing.T) {
	for name, tc := range map[string]struct {
		env    map[string]string
		form   url.Values
		stored string
		errMsg string
	}{
		"change": {
			env:  map[string]string{"ARTIFACTSD_SMTP_HOST": "mail.example.com", "ARTIFACTSD_SMTP_FROM": "artifacts@example.com"},
			form: url.Values{"notify_emails": {"b@example.com, c@example.com"}}, stored: "b@example.com,c@example.com",
		},
		"clear": {
			env:  map[string]string{"ARTIFACTSD_SMTP_HOST": "mail.example.com", "ARTIFACTSD_SMTP_FROM": "artifacts@example.com"},
			form: url.Values{"notify_emails": {""}}, stored: "",
		},
		"without SMTP": {form: url.Values{"label": {"New"}}, stored: "a@example.com"},
		"forged without SMTP": {
			form: url.Values{"notify_emails": {"b@example.com"}}, stored: "a@example.com", errMsg: "ARTIFACTSD_SMTP_HOST",
		},
	} {
		t.Run(name, func(t *testing.T) {
			ha := newHarnessEnv(t, tc.env)
			ctx := context.Background()
			col := &store.Collection{Name: "inbox", Metadata: []byte(`{}`)}
			if err := ha.st.CreateCollection(ctx, col); err != nil {
				t.Fatal(err)
			}
			ur := &store.UploadRequest{
				RequestID: "urq_adminnotifyABCDE", CollectionID: col.ID, FileMetadata: []byte(`{}`),
				NotifyEmails: []string{"a@example.com"},
			}
			if err := ha.st.CreateUploadRequest(ctx, ur); err != nil {
				t.Fatal(err)
			}
			id := &session.Identity{Subject: "u1", Email: "admin@example.com", Expiry: time.Now().Add(time.Hour)}
			path := "/upload-requests/" + ur.RequestID

			rec := httptest.NewRecorder()
			ha.h.ServeHTTP(rec, withIdentity(httptest.NewRequest(http.MethodGet, path, http.NoBody), id))
			if !strings.Contains(rec.Body.String(), `name="notify_emails" value="a@example.com"`) {
				t.Errorf("edit page lacks the stored address: %s", rec.Body)
			}

			r := withIdentity(httptest.NewRequest(http.MethodPost, path, strings.NewReader(tc.form.Encode())), id)
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rec = httptest.NewRecorder()
			ha.h.ServeHTTP(rec, r)
			if failed := strings.Contains(rec.Body.String(), "nc-error"); failed != (tc.errMsg != "") ||
				!strings.Contains(rec.Body.String(), tc.errMsg) {
				t.Errorf("save: want error %q, body %s", tc.errMsg, rec.Body)
			}
			got, err := ha.st.GetUploadRequest(ctx, ur.RequestID)
			if err != nil {
				t.Fatal(err)
			}
			if s := strings.Join(got.NotifyEmails, ","); s != tc.stored {
				t.Errorf("stored = %q, want %q", s, tc.stored)
			}
		})
	}
}

// TestStaticFont: the admin keeps serving the VT323 font at its old URL from
// internal/webfont, which the retro upload page shares.
func TestStaticFont(t *testing.T) {
	ha := newHarness(t)
	rec := httptest.NewRecorder()
	ha.h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/fonts/vt323.woff2", http.NoBody))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "font/woff2" {
		t.Fatalf("font = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !bytes.Equal(rec.Body.Bytes(), webfont.VT323) || !bytes.HasPrefix(webfont.VT323, []byte("wOF2")) {
		t.Errorf("font body: %d bytes, want the embedded WOFF2 (%d bytes)", rec.Body.Len(), len(webfont.VT323))
	}
	rec = httptest.NewRecorder()
	ha.h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/admin.css", http.NoBody))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `url("fonts/vt323.woff2")`) {
		t.Errorf("admin.css = %d, want it to reference fonts/vt323.woff2", rec.Code)
	}
}
