package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jdelic/artifactsd/internal/testserver"
	"github.com/jdelic/artifactsd/pkg/apiclient"
)

// TestE2E_UploadRequestLifecycle drives create (with file-metadata flags,
// artifactsd-nml), list, show, close, and revoke end-to-end.
func TestE2E_UploadRequestLifecycle(t *testing.T) {
	e := newE2E(t)
	if code, _, errOut := e.run("collection", "create", "inbox"); code != exitOK {
		t.Fatalf("create collection: code=%d err=%s", code, errOut)
	}

	code, out, errOut := e.run("--output", "json", "upload-request", "create", "inbox",
		"--target-folder", "q2", "--label", "Q2 deliverables",
		"--max-files", "50", "--max-file-size", "10MB",
		"--private", "--no-index", "--expires-in", "7d",
		"--use-submission-folders")
	if code != exitOK {
		t.Fatalf("create: code=%d err=%s", code, errOut)
	}
	var ur apiclient.UploadRequest
	if err := json.Unmarshal([]byte(out), &ur); err != nil {
		t.Fatalf("create json: %v (%s)", err, out)
	}
	if ur.Status != "active" || ur.TargetFolder != "q2" || !ur.UseSubmissionFolders {
		t.Errorf("created = %+v", ur)
	}
	if ur.MaxFileSize == nil || *ur.MaxFileSize != 10<<20 {
		t.Errorf("max_file_size = %v, want %d (1024-based 10MB)", ur.MaxFileSize, 10<<20)
	}
	meta := string(ur.FileMetadata)
	if !strings.Contains(meta, `"private"`) || !strings.Contains(meta, `"indexable"`) {
		t.Errorf("file_metadata = %s, want visibility private + indexable false", meta)
	}

	// show is the primary verb; get stays as an alias (artifactsd-9mp).
	for _, verb := range []string{"show", "get"} {
		if code, out, errOut := e.run("upload-request", verb, ur.RequestID); code != exitOK || !strings.Contains(out, ur.RequestID) {
			t.Fatalf("%s: code=%d out=%q err=%s", verb, code, out, errOut)
		}
	}

	if code, out, errOut := e.run("upload-request", "list"); code != exitOK || !strings.Contains(out, ur.RequestID) {
		t.Fatalf("list: code=%d out=%q err=%s", code, out, errOut)
	}
	if code, _, errOut := e.run("upload-request", "close", ur.RequestID); code != exitOK {
		t.Fatalf("close: code=%d err=%s", code, errOut)
	}
	if code, _, errOut := e.run("upload-request", "revoke", ur.RequestID); code != exitOK {
		t.Fatalf("revoke: code=%d err=%s", code, errOut)
	}
	code, out, errOut = e.run("--output", "json", "upload-request", "show", ur.RequestID)
	if code != exitOK {
		t.Fatalf("show after revoke: code=%d err=%s", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &ur); err != nil {
		t.Fatalf("show json: %v", err)
	}
	if ur.Status != "revoked" {
		t.Errorf("status = %q, want revoked", ur.Status)
	}
}

// TestE2E_UploadRequestNotify: --notify sends the list to the server, which
// validates it, and show prints it. Without SMTP the server refuses.
func TestE2E_UploadRequestNotify(t *testing.T) {
	e := &e2e{t: t, ts: testserver.NewWithEnv(t, map[string]string{
		"ARTIFACTSD_SMTP_HOST": "mail.example.com",
		"ARTIFACTSD_SMTP_FROM": "artifacts@example.com",
	})}
	if code, _, errOut := e.run("collection", "create", "inbox"); code != exitOK {
		t.Fatalf("create collection: code=%d err=%s", code, errOut)
	}
	code, out, errOut := e.run("--output", "json", "upload-request", "create", "inbox",
		"--notify", "a@example.com, b@example.com")
	if code != exitOK {
		t.Fatalf("create: code=%d err=%s", code, errOut)
	}
	var ur apiclient.UploadRequest
	if err := json.Unmarshal([]byte(out), &ur); err != nil {
		t.Fatalf("create json: %v (%s)", err, out)
	}
	if strings.Join(ur.NotifyEmails, ",") != "a@example.com,b@example.com" {
		t.Errorf("notify_emails = %q", ur.NotifyEmails)
	}
	if code, out, _ := e.run("upload-request", "show", ur.RequestID); code != exitOK ||
		!strings.Contains(out, "notify:     a@example.com, b@example.com") {
		t.Errorf("show: code=%d out=%s", code, out)
	}
	if code, out, errOut := e.run("upload-request", "update", ur.RequestID, "--notify", "c@example.com"); code != exitOK ||
		!strings.Contains(out, "notify:     c@example.com\n") {
		t.Errorf("update --notify: code=%d out=%s err=%s", code, out, errOut)
	}
	if code, out, _ := e.run("upload-request", "update", ur.RequestID, "--label", "L"); !strings.Contains(out, "c@example.com") {
		t.Errorf("update --label must keep the addresses: code=%d out=%s", code, out)
	}
	if code, out, errOut := e.run("upload-request", "update", ur.RequestID, "--notify", ""); code != exitOK ||
		strings.Contains(out, "notify:") {
		t.Errorf("update --notify '': code=%d out=%s err=%s", code, out, errOut)
	}
	if code, _, errOut := e.run("upload-request", "create", "inbox", "--notify", "nope"); code == exitOK ||
		!strings.Contains(errOut, "invalid notification email") {
		t.Errorf("invalid address: code=%d err=%s", code, errOut)
	}

	plain := newE2E(t) // no SMTP
	if code, _, errOut := plain.run("collection", "create", "inbox"); code != exitOK {
		t.Fatalf("create collection: code=%d err=%s", code, errOut)
	}
	if code, _, errOut := plain.run("upload-request", "create", "inbox", "--notify", "a@example.com"); code == exitOK ||
		!strings.Contains(errOut, "ARTIFACTSD_SMTP_HOST") {
		t.Errorf("without SMTP: code=%d err=%s", code, errOut)
	}
}

// TestE2E_UploadRequestUpdate: update changes only the flags passed, clears
// with "" / 0 / --no-expiry, and merges metadata flags into the existing
// file_metadata.
func TestE2E_UploadRequestUpdate(t *testing.T) {
	e := newE2E(t)
	if code, _, errOut := e.run("collection", "create", "inbox"); code != exitOK {
		t.Fatalf("create collection: code=%d err=%s", code, errOut)
	}
	if code, _, errOut := e.run("collection", "create", "archive"); code != exitOK {
		t.Fatalf("create collection archive: code=%d err=%s", code, errOut)
	}
	code, out, errOut := e.run("--output", "json", "upload-request", "create", "inbox",
		"--label", "Old", "--max-files", "5", "--no-index", "--expires-in", "7d", "--single-use",
		"--style", "retro")
	if code != exitOK {
		t.Fatalf("create: code=%d err=%s", code, errOut)
	}
	var ur apiclient.UploadRequest
	if err := json.Unmarshal([]byte(out), &ur); err != nil {
		t.Fatalf("create json: %v (%s)", err, out)
	}

	code, out, errOut = e.run("--output", "json", "upload-request", "update", ur.RequestID,
		"--description", "PDF please", "--unlisted", "--allow-uploader-access",
		"--max-files", "0", "--no-expiry", "--single-use=false", "--target-folder", "drop",
		"--collection", "archive", "--style", "modern")
	if code != exitOK {
		t.Fatalf("update: code=%d err=%s", code, errOut)
	}
	var got apiclient.UploadRequest
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("update json: %v (%s)", err, out)
	}
	if ur.Style != "retro" || got.Style != "modern" {
		t.Errorf("style created/updated = %q/%q, want retro/modern", ur.Style, got.Style)
	}
	if got.Collection != "archive" {
		t.Errorf("collection = %q, want archive", got.Collection)
	}
	if got.Label == nil || *got.Label != "Old" {
		t.Errorf("label = %v, want unchanged", got.Label)
	}
	if got.Description == nil || *got.Description != "PDF please" || got.TargetFolder != "drop" {
		t.Errorf("description/folder = %v/%q", got.Description, got.TargetFolder)
	}
	if got.MaxFiles != nil || got.ExpiresAt != nil || got.SingleUse || !got.AllowUploaderAccess {
		t.Errorf("max_files/expires/single_use/uploader_access = %v/%v/%v/%v",
			got.MaxFiles, got.ExpiresAt, got.SingleUse, got.AllowUploaderAccess)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, got.FileMetadata); err != nil {
		t.Fatalf("file_metadata: %v", err)
	}
	if meta := compact.String(); !strings.Contains(meta, `"unlisted"`) || !strings.Contains(meta, `"indexable":false`) {
		t.Errorf("file_metadata = %s, want unlisted with indexable false kept", got.FileMetadata)
	}

	if code, _, _ := e.run("upload-request", "update", ur.RequestID, "--no-expiry", "--expires-in", "1d"); code == exitOK {
		t.Error("--no-expiry with --expires-in: want a usage error")
	}
}
