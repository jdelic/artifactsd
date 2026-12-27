package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
)

func mkUploadRequestHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	if rec := h.do(t, h.token, http.MethodPost, "/api/v1/collections", []byte(`{"name":"inbox"}`), nil); rec.Code != http.StatusCreated {
		t.Fatalf("create collection = %d (%s)", rec.Code, rec.Body)
	}
	return h
}

func TestUploadRequests_API_CRUD(t *testing.T) {
	h := mkUploadRequestHarness(t)

	// Create.
	body := []byte(`{
		"collection": "inbox",
		"target_folder": "uploads",
		"label": "Test Link",
		"file_metadata": {"access":{"visibility":"private"}},
		"allow_uploader_access": false,
		"single_use": false
	}`)
	rec := h.do(t, h.token, http.MethodPost, "/api/v1/upload-requests", body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create upload request = %d (%s)", rec.Code, rec.Body)
	}
	var uv uploadRequestView
	if err := json.Unmarshal(rec.Body.Bytes(), &uv); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !bytes.HasPrefix([]byte(uv.RequestID), []byte("urq_")) {
		t.Errorf("request_id = %q, want urq_ prefix", uv.RequestID)
	}
	if uv.URL != "https://x.example.com/r/"+uv.RequestID {
		t.Errorf("url = %q", uv.URL)
	}
	if uv.Collection != "inbox" || uv.TargetFolder != "uploads" {
		t.Errorf("unexpected view: %+v", uv)
	}
	if uv.Label == nil || *uv.Label != "Test Link" {
		t.Errorf("label = %v, want 'Test Link'", uv.Label)
	}
	if uv.Status != "active" {
		t.Errorf("status = %q, want active", uv.Status)
	}

	// Get by request_id.
	rec = h.do(t, h.token, http.MethodGet, "/api/v1/upload-requests/"+uv.RequestID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get upload request = %d (%s)", rec.Code, rec.Body)
	}

	// List.
	rec = h.do(t, h.token, http.MethodGet, "/api/v1/upload-requests", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list upload requests = %d (%s)", rec.Code, rec.Body)
	}
	var list listResponse[uploadRequestView]
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list.Items) != 1 {
		t.Errorf("list items = %d, want 1", len(list.Items))
	}

	// Patch label.
	rec = h.do(t, h.token, http.MethodPatch, "/api/v1/upload-requests/"+uv.RequestID,
		[]byte(`{"label":"Updated Label"}`), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch upload request = %d (%s)", rec.Code, rec.Body)
	}
	var patched uploadRequestView
	_ = json.Unmarshal(rec.Body.Bytes(), &patched)
	if patched.Label == nil || *patched.Label != "Updated Label" {
		t.Errorf("patched label = %v, want 'Updated Label'", patched.Label)
	}

	// List submissions (empty).
	rec = h.do(t, h.token, http.MethodGet, "/api/v1/upload-requests/"+uv.RequestID+"/submissions", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list submissions = %d (%s)", rec.Code, rec.Body)
	}
	var subList listResponse[uploadRequestSubmissionView]
	_ = json.Unmarshal(rec.Body.Bytes(), &subList)
	if len(subList.Items) != 0 {
		t.Errorf("submissions = %d, want 0", len(subList.Items))
	}

	// Delete (revoke).
	rec = h.do(t, h.token, http.MethodDelete, "/api/v1/upload-requests/"+uv.RequestID, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete upload request = %d (%s)", rec.Code, rec.Body)
	}

	// Get after revoke still returns the record (with revoked status).
	rec = h.do(t, h.token, http.MethodGet, "/api/v1/upload-requests/"+uv.RequestID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get after revoke = %d (%s)", rec.Code, rec.Body)
	}
	var revoked uploadRequestView
	_ = json.Unmarshal(rec.Body.Bytes(), &revoked)
	if revoked.Status != "revoked" {
		t.Errorf("status after revoke = %q, want revoked", revoked.Status)
	}
}

func TestUploadRequests_API_RequiresAdmin(t *testing.T) {
	h := mkUploadRequestHarness(t)

	// Collections:read token must not reach upload-requests endpoints.
	rec := h.do(t, h.roToken, http.MethodGet, "/api/v1/upload-requests", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Errorf("list with ro token = %d, want 403", rec.Code)
	}
}

func TestUploadRequests_API_UnknownCollection(t *testing.T) {
	h := mkUploadRequestHarness(t)

	rec := h.do(t, h.token, http.MethodPost, "/api/v1/upload-requests",
		[]byte(`{"collection":"nosuchcollection"}`), nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("create for missing collection = %d, want 404", rec.Code)
	}
}

func TestUploadRequests_API_MaxFileSizeValidation(t *testing.T) {
	h := mkUploadRequestHarness(t)

	// max_file_size over the server limit (default 1 GiB = 1073741824).
	rec := h.do(t, h.token, http.MethodPost, "/api/v1/upload-requests",
		[]byte(`{"collection":"inbox","max_file_size":9999999999}`), nil)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("create with too-large max_file_size = %d, want 400", rec.Code)
	}
}

func TestUploadRequests_API_SingleUse(t *testing.T) {
	h := mkUploadRequestHarness(t)

	rec := h.do(t, h.token, http.MethodPost, "/api/v1/upload-requests",
		[]byte(`{"collection":"inbox","single_use":true}`), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create single_use = %d (%s)", rec.Code, rec.Body)
	}
	var uv uploadRequestView
	_ = json.Unmarshal(rec.Body.Bytes(), &uv)
	if !uv.SingleUse {
		t.Error("single_use should be true in response")
	}
}

func TestUploadRequests_API_NotFound(t *testing.T) {
	h := mkUploadRequestHarness(t)

	rec := h.do(t, h.token, http.MethodGet, "/api/v1/upload-requests/urq_doesnotexist", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("get missing = %d, want 404", rec.Code)
	}
}

var smtpEnv = map[string]string{
	"ARTIFACTSD_SMTP_HOST": "mail.example.com",
	"ARTIFACTSD_SMTP_FROM": "artifacts@example.com",
}

func TestUploadRequests_API_NotifyEmails(t *testing.T) {
	h := newHarnessEnv(t, smtpEnv)
	if rec := h.do(t, h.token, http.MethodPost, "/api/v1/collections", []byte(`{"name":"inbox"}`), nil); rec.Code != http.StatusCreated {
		t.Fatalf("create collection = %d (%s)", rec.Code, rec.Body)
	}

	rec := h.do(t, h.token, http.MethodPost, "/api/v1/upload-requests",
		[]byte(`{"collection":"inbox","notify_emails":[" a@example.com","b@example.com","A@example.com",""]}`), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d (%s)", rec.Code, rec.Body)
	}
	var uv uploadRequestView
	if err := json.Unmarshal(rec.Body.Bytes(), &uv); err != nil {
		t.Fatal(err)
	}
	if len(uv.NotifyEmails) != 2 || uv.NotifyEmails[0] != "a@example.com" || uv.NotifyEmails[1] != "b@example.com" {
		t.Errorf("notify_emails = %q, want trimmed and deduplicated", uv.NotifyEmails)
	}

	for _, bad := range []string{`["not-an-email"]`, `["Name <a@example.com>"]`, `["a@example.com, b@example.com"]`} {
		rec = h.do(t, h.token, http.MethodPost, "/api/v1/upload-requests",
			[]byte(`{"collection":"inbox","notify_emails":`+bad+`}`), nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("notify_emails %s: create = %d (%s), want 400", bad, rec.Code, rec.Body)
		}
	}

	// PATCH replaces the list; an empty list turns notifications off.
	rec = h.do(t, h.token, http.MethodPatch, "/api/v1/upload-requests/"+uv.RequestID,
		[]byte(`{"notify_emails":["c@example.com"]}`), nil)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"notify_emails":["c@example.com"]`)) {
		t.Fatalf("patch = %d (%s)", rec.Code, rec.Body)
	}
	rec = h.do(t, h.token, http.MethodPatch, "/api/v1/upload-requests/"+uv.RequestID, []byte(`{"notify_emails":[]}`), nil)
	if rec.Code != http.StatusOK || bytes.Contains(rec.Body.Bytes(), []byte(`notify_emails`)) {
		t.Fatalf("patch clear = %d (%s)", rec.Code, rec.Body)
	}
	rec = h.do(t, h.token, http.MethodPatch, "/api/v1/upload-requests/"+uv.RequestID, []byte(`{"notify_emails":["bad"]}`), nil)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("patch invalid = %d, want 400", rec.Code)
	}
}

func TestUploadRequests_API_NotifyEmailsNeedSMTP(t *testing.T) {
	h := mkUploadRequestHarness(t) // no SMTP configured
	rec := h.do(t, h.token, http.MethodPost, "/api/v1/upload-requests",
		[]byte(`{"collection":"inbox","notify_emails":["a@example.com"]}`), nil)
	if rec.Code != http.StatusBadRequest || !bytes.Contains(rec.Body.Bytes(), []byte("ARTIFACTSD_SMTP_HOST")) {
		t.Fatalf("create without SMTP = %d (%s), want 400 naming the setting", rec.Code, rec.Body)
	}
	// Turning notifications off never needs SMTP.
	rec = h.do(t, h.token, http.MethodPost, "/api/v1/upload-requests", []byte(`{"collection":"inbox","notify_emails":[]}`), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create with empty list = %d (%s)", rec.Code, rec.Body)
	}
	var uv uploadRequestView
	_ = json.Unmarshal(rec.Body.Bytes(), &uv)
	rec = h.do(t, h.token, http.MethodPatch, "/api/v1/upload-requests/"+uv.RequestID, []byte(`{"notify_emails":[]}`), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch clear without SMTP = %d (%s)", rec.Code, rec.Body)
	}
}

// TestUploadRequests_API_PatchSettings: PATCH changes any setting but the
// collection, "" and 0 clear optional settings, and the same validation as
// on create applies.
func TestUploadRequests_API_PatchSettings(t *testing.T) {
	h := mkUploadRequestHarness(t)
	rec := h.do(t, h.token, http.MethodPost, "/api/v1/upload-requests",
		[]byte(`{"collection":"inbox","label":"L","max_files":3,"expires_at":"2099-01-01T00:00:00Z"}`), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d (%s)", rec.Code, rec.Body)
	}
	var uv uploadRequestView
	_ = json.Unmarshal(rec.Body.Bytes(), &uv)
	path := "/api/v1/upload-requests/" + uv.RequestID
	patch := func(body string) (int, uploadRequestView, string) {
		t.Helper()
		rec := h.do(t, h.token, http.MethodPatch, path, []byte(body), nil)
		var out uploadRequestView
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out, rec.Body.String()
	}

	code, got, body := patch(`{
		"target_folder": "/q3//drop/",
		"description": "PDF please",
		"file_metadata": {"access":{"visibility":"unlisted"},"crawl":{"indexable":false}},
		"allow_uploader_access": true,
		"single_use": true,
		"use_submission_folders": true,
		"allow_overwrite": true,
		"max_file_size": 1024
	}`)
	if code != http.StatusOK {
		t.Fatalf("patch settings = %d (%s)", code, body)
	}
	if got.TargetFolder != "q3/drop" || got.Description == nil || *got.Description != "PDF please" {
		t.Errorf("folder/description = %q/%v", got.TargetFolder, got.Description)
	}
	if !got.AllowUploaderAccess || !got.SingleUse || !got.UseSubmissionFolders || !got.AllowOverwrite {
		t.Errorf("toggles = %+v", got)
	}
	if got.MaxFileSize == nil || *got.MaxFileSize != 1024 || got.MaxFiles == nil || *got.MaxFiles != 3 {
		t.Errorf("limits = %v/%v (max_files must be kept)", got.MaxFileSize, got.MaxFiles)
	}
	if got.Label == nil || *got.Label != "L" {
		t.Errorf("label = %v, want kept", got.Label)
	}
	if !bytes.Contains(got.FileMetadata, []byte(`"unlisted"`)) || !bytes.Contains(got.FileMetadata, []byte(`"indexable":false`)) {
		t.Errorf("file_metadata = %s", got.FileMetadata)
	}

	code, got, body = patch(`{"label":"","description":"","max_files":0,"max_file_size":0,"expires_at":""}`)
	if code != http.StatusOK {
		t.Fatalf("patch clear = %d (%s)", code, body)
	}
	if got.Label != nil || got.Description != nil || got.MaxFiles != nil || got.MaxFileSize != nil || got.ExpiresAt != nil {
		t.Errorf("cleared settings still set: %+v", got)
	}

	for name, bad := range map[string]string{
		"private with uploader access": `{"file_metadata":{"access":{"visibility":"private"}}}`,
		"over server limit":            `{"max_file_size":999999999999999}`,
		"negative max_files":           `{"max_files":-1}`,
		"past expiry":                  `{"expires_at":"2000-01-01T00:00:00Z"}`,
		"bad folder":                   `{"target_folder":"../up"}`,
		"reopen":                       `{"status":"active"}`,
	} {
		if code, _, body := patch(bad); code != http.StatusBadRequest {
			t.Errorf("%s: status %d (%s), want 400", name, code, body)
		}
	}
	// Turning uploader access off first makes private files acceptable.
	if code, _, body := patch(`{"allow_uploader_access":false,"file_metadata":{}}`); code != http.StatusOK {
		t.Errorf("uploader access off + default visibility = %d (%s)", code, body)
	} else if _, got, _ := patch(`{}`); !bytes.Contains(got.FileMetadata, []byte(`"private"`)) {
		t.Errorf("empty file_metadata should default to private, got %s", got.FileMetadata)
	}
}

// TestUploadRequests_API_PatchCloseNeverDowngradesRevoke: closing via PATCH
// moves only an active link; a revoked link stays revoked (and can still be
// relabeled).
func TestUploadRequests_API_PatchCloseNeverDowngradesRevoke(t *testing.T) {
	h := mkUploadRequestHarness(t)
	rec := h.do(t, h.token, http.MethodPost, "/api/v1/upload-requests", []byte(`{"collection":"inbox"}`), nil)
	var uv uploadRequestView
	_ = json.Unmarshal(rec.Body.Bytes(), &uv)
	path := "/api/v1/upload-requests/" + uv.RequestID

	if rec := h.do(t, h.token, http.MethodPatch, path, []byte(`{"status":"closed"}`), nil); rec.Code != http.StatusOK ||
		!bytes.Contains(rec.Body.Bytes(), []byte(`"status":"closed"`)) {
		t.Fatalf("close = %d (%s)", rec.Code, rec.Body)
	}
	if rec := h.do(t, h.token, http.MethodDelete, path, nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke = %d (%s)", rec.Code, rec.Body)
	}
	rec = h.do(t, h.token, http.MethodPatch, path, []byte(`{"status":"closed","label":"archived"}`), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch revoked = %d (%s)", rec.Code, rec.Body)
	}
	var got uploadRequestView
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Status != "revoked" || got.Label == nil || *got.Label != "archived" {
		t.Errorf("status/label = %q/%v, want revoked/archived", got.Status, got.Label)
	}
}

// TestUploadRequests_API_Style: links default to the modern page style; create
// and PATCH accept modern or retro and reject anything else.
func TestUploadRequests_API_Style(t *testing.T) {
	h := mkUploadRequestHarness(t)
	create := func(body string) (int, uploadRequestView) {
		t.Helper()
		rec := h.do(t, h.token, http.MethodPost, "/api/v1/upload-requests", []byte(body), nil)
		var v uploadRequestView
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		return rec.Code, v
	}
	if code, v := create(`{"collection":"inbox"}`); code != http.StatusCreated || v.Style != "modern" {
		t.Errorf("default: %d style=%q, want 201 modern", code, v.Style)
	}
	code, v := create(`{"collection":"inbox","style":"retro"}`)
	if code != http.StatusCreated || v.Style != "retro" {
		t.Fatalf("retro: %d style=%q", code, v.Style)
	}
	if code, _ := create(`{"collection":"inbox","style":"neon"}`); code != http.StatusBadRequest {
		t.Errorf("create unknown style = %d, want 400", code)
	}
	path := "/api/v1/upload-requests/" + v.RequestID
	if rec := h.do(t, h.token, http.MethodPatch, path, []byte(`{"style":"neon"}`), nil); rec.Code != http.StatusBadRequest {
		t.Errorf("patch unknown style = %d, want 400", rec.Code)
	}
	rec := h.do(t, h.token, http.MethodPatch, path, []byte(`{"style":"modern"}`), nil)
	var got uploadRequestView
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != http.StatusOK || got.Style != "modern" {
		t.Errorf("patch to modern: %d style=%q", rec.Code, got.Style)
	}
}
