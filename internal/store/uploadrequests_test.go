package store

import (
	"errors"
	"path"
	"testing"
	"time"
)

func TestUploadRequests_CRUD(t *testing.T) {
	s, ctx := newStore(t)
	c := mustCollection(t, s, ctx, "inbox")

	label := "Test Request"
	ur := &UploadRequest{
		RequestID:           "urq_testcrud1234567",
		CollectionID:        c.ID,
		TargetFolder:        "uploads",
		Label:               &label,
		FileMetadata:        []byte(`{}`),
		AllowUploaderAccess: true,
		SingleUse:           false,
		Status:              UploadRequestActive,
	}
	if err := s.CreateUploadRequest(ctx, ur); err != nil {
		t.Fatalf("CreateUploadRequest: %v", err)
	}
	if ur.ID == 0 {
		t.Fatal("ID not set after create")
	}
	if !ur.CreatedAt.Equal(fixedNow) {
		t.Errorf("CreatedAt = %v, want %v", ur.CreatedAt, fixedNow)
	}

	// GetUploadRequest
	got, err := s.GetUploadRequest(ctx, ur.RequestID)
	if err != nil {
		t.Fatalf("GetUploadRequest: %v", err)
	}
	if got.CollectionID != c.ID || got.TargetFolder != "uploads" {
		t.Errorf("unexpected fields: %+v", got)
	}
	if got.Label == nil || *got.Label != label {
		t.Errorf("Label = %v, want %q", got.Label, label)
	}
	if got.Style != UploadPageModern {
		t.Errorf("Style = %q, want %q by default", got.Style, UploadPageModern)
	}
	if !got.AllowUploaderAccess {
		t.Error("AllowUploaderAccess should be true")
	}

	// GetUploadRequestByID
	byID, err := s.GetUploadRequestByID(ctx, ur.ID)
	if err != nil || byID.RequestID != ur.RequestID {
		t.Fatalf("GetUploadRequestByID: %v %+v", err, byID)
	}

	// ListUploadRequests (all)
	list, err := s.ListUploadRequests(ctx, nil)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListUploadRequests all: %v (len=%d)", err, len(list))
	}

	// ListUploadRequests (by collection)
	list, err = s.ListUploadRequests(ctx, &c.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListUploadRequests by collection: %v (len=%d)", err, len(list))
	}

	// UpdateUploadRequest
	newLabel := "Updated"
	ur.Label = &newLabel
	if err := s.UpdateUploadRequest(ctx, ur); err != nil {
		t.Fatalf("UpdateUploadRequest: %v", err)
	}
	reloaded, _ := s.GetUploadRequest(ctx, ur.RequestID)
	if reloaded.Label == nil || *reloaded.Label != "Updated" {
		t.Errorf("label after update = %v, want Updated", reloaded.Label)
	}

	// CloseUploadRequest
	if err := s.CloseUploadRequest(ctx, ur.RequestID, UploadRequestRevoked, fixedNow); err != nil {
		t.Fatalf("CloseUploadRequest: %v", err)
	}
	closed, _ := s.GetUploadRequest(ctx, ur.RequestID)
	if closed.Status != UploadRequestRevoked {
		t.Errorf("status after close = %q, want %q", closed.Status, UploadRequestRevoked)
	}

	// GetUploadRequest on unknown id
	_, err = s.GetUploadRequest(ctx, "urq_doesnotexist")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("GetUploadRequest missing: want ErrNotFound, got %v", err)
	}
}

func TestUploadRequests_IsActive(t *testing.T) {
	now := fixedNow
	past := now.Add(-time.Hour)
	future := now.Add(time.Hour)

	tests := []struct {
		status    string
		expiresAt *time.Time
		want      bool
	}{
		{UploadRequestActive, nil, true},
		{UploadRequestActive, &future, true},
		{UploadRequestActive, &past, false},
		{UploadRequestClosed, nil, false},
		{UploadRequestRevoked, nil, false},
		{UploadRequestExpired, nil, false},
	}
	for _, tt := range tests {
		ur := &UploadRequest{Status: tt.status, ExpiresAt: tt.expiresAt}
		if got := ur.IsActive(now); got != tt.want {
			t.Errorf("status=%s expires=%v: IsActive=%v, want %v", tt.status, tt.expiresAt, got, tt.want)
		}
	}
}

func TestUploadRequests_CommitSubmission(t *testing.T) {
	s, ctx := newStore(t)
	c := mustCollection(t, s, ctx, "inbox")

	ur := &UploadRequest{
		RequestID:    "urq_submittest1234567",
		CollectionID: c.ID,
		FileMetadata: []byte(`{}`),
		Status:       UploadRequestActive,
	}
	if err := s.CreateUploadRequest(ctx, ur); err != nil {
		t.Fatalf("CreateUploadRequest: %v", err)
	}

	sub := &UploadRequestSubmission{
		UploadRequestID: ur.ID,
		SubmissionID:    "sub_test01",
	}
	if err := s.CommitUploadRequestFiles(ctx, sub, linkFiles(c.ID, "in/a.txt", "in/b.txt"), false, fixedNow); err != nil {
		t.Fatalf("CommitUploadRequestFiles: %v", err)
	}
	if n, err := s.GetNode(ctx, c.ID, "in/b.txt"); err != nil || n.ParentID == nil {
		t.Errorf("committed node in/b.txt: %+v, %v (want it under a materialized folder)", n, err)
	}

	reloaded, _ := s.GetUploadRequestByID(ctx, ur.ID)
	if reloaded.FilesUploaded != 2 {
		t.Errorf("FilesUploaded = %d, want 2", reloaded.FilesUploaded)
	}
	if reloaded.Status != UploadRequestActive {
		t.Errorf("status = %q, want active", reloaded.Status)
	}

	subs, err := s.ListUploadRequestSubmissions(ctx, ur.ID)
	if err != nil || len(subs) != 1 {
		t.Fatalf("ListUploadRequestSubmissions: %v (len=%d)", err, len(subs))
	}
	if subs[0].FileCount != 2 || subs[0].TotalBytes != 1024 { // 2 × 512 bytes
		t.Errorf("unexpected submission: %+v", subs[0])
	}
}

func TestUploadRequests_CommitSubmission_SingleUse(t *testing.T) {
	s, ctx := newStore(t)
	c := mustCollection(t, s, ctx, "inbox")

	ur := &UploadRequest{
		RequestID:    "urq_singleuse12345678",
		CollectionID: c.ID,
		FileMetadata: []byte(`{}`),
		SingleUse:    true,
		Status:       UploadRequestActive,
	}
	if err := s.CreateUploadRequest(ctx, ur); err != nil {
		t.Fatalf("CreateUploadRequest: %v", err)
	}

	sub := &UploadRequestSubmission{
		UploadRequestID: ur.ID,
		SubmissionID:    "sub_singleuse",
	}
	if err := s.CommitUploadRequestFiles(ctx, sub, linkFiles(c.ID, "a.txt"), true, fixedNow); err != nil {
		t.Fatalf("CommitUploadRequestFiles: %v", err)
	}

	// Should now be closed
	reloaded, _ := s.GetUploadRequestByID(ctx, ur.ID)
	if reloaded.Status != UploadRequestClosed {
		t.Errorf("status after single_use submit = %q, want %q", reloaded.Status, UploadRequestClosed)
	}

	// Second submission should fail: not active
	sub2 := &UploadRequestSubmission{
		UploadRequestID: ur.ID,
		SubmissionID:    "sub_singleuse2",
	}
	err := s.CommitUploadRequestFiles(ctx, sub2, linkFiles(c.ID, "b.txt"), true, fixedNow)
	if !errors.Is(err, ErrUploadRequestNotActive) {
		t.Errorf("second submit: want ErrUploadRequestNotActive, got %v", err)
	}
	if _, err := s.GetNode(ctx, c.ID, "b.txt"); !errors.Is(err, ErrNotFound) {
		t.Errorf("rejected submission's file exists (err=%v)", err)
	}
}

func TestUploadRequests_CommitSubmission_QuotaExceeded(t *testing.T) {
	s, ctx := newStore(t)
	c := mustCollection(t, s, ctx, "inbox")

	maxFiles := int64(2)
	ur := &UploadRequest{
		RequestID:    "urq_quotatest12345678",
		CollectionID: c.ID,
		FileMetadata: []byte(`{}`),
		MaxFiles:     &maxFiles,
		Status:       UploadRequestActive,
	}
	if err := s.CreateUploadRequest(ctx, ur); err != nil {
		t.Fatalf("CreateUploadRequest: %v", err)
	}

	sub := &UploadRequestSubmission{
		UploadRequestID: ur.ID,
		SubmissionID:    "sub_quota1",
	}
	if err := s.CommitUploadRequestFiles(ctx, sub, linkFiles(c.ID, "a.txt", "b.txt"), false, fixedNow); err != nil {
		t.Fatalf("first submit: %v", err)
	}

	sub2 := &UploadRequestSubmission{
		UploadRequestID: ur.ID,
		SubmissionID:    "sub_quota2",
	}
	err := s.CommitUploadRequestFiles(ctx, sub2, linkFiles(c.ID, "c.txt"), false, fixedNow)
	if !errors.Is(err, ErrUploadRequestQuotaExceeded) {
		t.Errorf("over quota: want ErrUploadRequestQuotaExceeded, got %v", err)
	}
	if _, err := s.GetNode(ctx, c.ID, "c.txt"); !errors.Is(err, ErrNotFound) {
		t.Errorf("over-quota file exists (err=%v)", err)
	}
}

// TestUploadRequests_CommitFiles_RollsBackOnConflict: a failure on a later file
// (here a kind conflict) leaves no earlier file, folder or submission behind.
func TestUploadRequests_CommitFiles_RollsBackOnConflict(t *testing.T) {
	s, ctx := newStore(t)
	c := mustCollection(t, s, ctx, "inbox")
	ur := &UploadRequest{
		RequestID: "urq_rollback123456789", CollectionID: c.ID,
		FileMetadata: []byte(`{}`), Status: UploadRequestActive,
	}
	if err := s.CreateUploadRequest(ctx, ur); err != nil {
		t.Fatal(err)
	}
	// An existing FILE at "x" makes "x/b.txt" a kind conflict.
	if err := s.UpsertNode(ctx, &Node{CollectionID: c.ID, Path: "x", Name: "x", Kind: KindFile}); err != nil {
		t.Fatal(err)
	}
	sub := &UploadRequestSubmission{UploadRequestID: ur.ID, SubmissionID: "sub_rb"}
	err := s.CommitUploadRequestFiles(ctx, sub, linkFiles(c.ID, "new/a.txt", "x/b.txt"), false, fixedNow)
	if !errors.Is(err, ErrKindConflict) {
		t.Fatalf("err = %v, want ErrKindConflict", err)
	}
	for _, p := range []string{"new", "new/a.txt"} {
		if _, err := s.GetNode(ctx, c.ID, p); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s exists after rollback (err=%v)", p, err)
		}
	}
	reloaded, _ := s.GetUploadRequestByID(ctx, ur.ID)
	if reloaded.FilesUploaded != 0 {
		t.Errorf("FilesUploaded = %d after rollback, want 0", reloaded.FilesUploaded)
	}
	if subs, _ := s.ListUploadRequestSubmissions(ctx, ur.ID); len(subs) != 0 {
		t.Errorf("%d submissions after rollback, want 0", len(subs))
	}
}

// linkFiles builds 512-byte file nodes at the given paths.
func linkFiles(collectionID int64, paths ...string) []*Node {
	out := make([]*Node, 0, len(paths))
	for _, p := range paths {
		size := int64(512)
		out = append(out, &Node{
			CollectionID: collectionID, Path: p, Name: path.Base(p), Kind: KindFile,
			Size: &size, Metadata: []byte(`{}`),
		})
	}
	return out
}

func TestUploadRequests_JanitorExpiry(t *testing.T) {
	s, ctx := newStore(t)
	c := mustCollection(t, s, ctx, "inbox")

	past := fixedNow.Add(-time.Hour)
	future := fixedNow.Add(time.Hour)
	ur1 := &UploadRequest{
		RequestID:    "urq_expired12345678901",
		CollectionID: c.ID,
		FileMetadata: []byte(`{}`),
		ExpiresAt:    &past,
		Status:       UploadRequestActive,
	}
	ur2 := &UploadRequest{
		RequestID:    "urq_notexpired1234567",
		CollectionID: c.ID,
		FileMetadata: []byte(`{}`),
		ExpiresAt:    &future,
		Status:       UploadRequestActive,
	}
	for _, ur := range []*UploadRequest{ur1, ur2} {
		if err := s.CreateUploadRequest(ctx, ur); err != nil {
			t.Fatalf("CreateUploadRequest: %v", err)
		}
	}

	expired, err := s.ListExpiredUploadRequests(ctx, fixedNow, 100)
	if err != nil {
		t.Fatalf("ListExpiredUploadRequests: %v", err)
	}
	if len(expired) != 1 || expired[0].RequestID != ur1.RequestID {
		t.Errorf("expired list = %v, want [%s]", expired, ur1.RequestID)
	}

	if err := s.SetUploadRequestStatus(ctx, ur1.RequestID, UploadRequestExpired); err != nil {
		t.Fatalf("SetUploadRequestStatus: %v", err)
	}
	reloaded, _ := s.GetUploadRequest(ctx, ur1.RequestID)
	if reloaded.Status != UploadRequestExpired {
		t.Errorf("status = %q, want expired", reloaded.Status)
	}
}

// TestCommitUploadRequestFiles_RejectsExpiredLink: the commit transaction is
// authoritative for expiry too, not just status (artifactsd-7tl.3).
func TestCommitUploadRequestFiles_RejectsExpiredLink(t *testing.T) {
	s, ctx := newStore(t)
	c := mustCollection(t, s, ctx, "inbox")
	expiry := fixedNow.Add(-time.Second)
	ur := &UploadRequest{RequestID: "urq_expiredcommit00001", CollectionID: c.ID, FileMetadata: []byte(`{}`), ExpiresAt: &expiry}
	if err := s.CreateUploadRequest(ctx, ur); err != nil {
		t.Fatal(err)
	}
	sub := &UploadRequestSubmission{UploadRequestID: ur.ID, SubmissionID: "sub_late"}
	if err := s.CommitUploadRequestFiles(ctx, sub, linkFiles(c.ID, "late.txt"), false, fixedNow); !errors.Is(err, ErrUploadRequestNotActive) {
		t.Fatalf("commit on an expired link = %v, want ErrUploadRequestNotActive", err)
	}
	if _, err := s.GetNode(ctx, c.ID, "late.txt"); !errors.Is(err, ErrNotFound) {
		t.Error("expired link committed a file")
	}
	reloaded, _ := s.GetUploadRequestByID(ctx, ur.ID)
	if reloaded.FilesUploaded != 0 {
		t.Errorf("files_uploaded = %d, want 0", reloaded.FilesUploaded)
	}
	if subs, _ := s.ListUploadRequestSubmissions(ctx, ur.ID); len(subs) != 0 {
		t.Errorf("%d submissions recorded for a rejected commit", len(subs))
	}
}

func TestUploadRequests_NotifyEmails(t *testing.T) {
	s, ctx := newStore(t)
	c := mustCollection(t, s, ctx, "inbox")

	plain := &UploadRequest{RequestID: "urq_notifynone12345", CollectionID: c.ID, FileMetadata: []byte(`{}`)}
	if err := s.CreateUploadRequest(ctx, plain); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetUploadRequest(ctx, plain.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	if got.NotifyEmails != nil {
		t.Errorf("NotifyEmails = %q, want none", got.NotifyEmails)
	}

	ur := &UploadRequest{
		RequestID: "urq_notifytwo123456", CollectionID: c.ID, FileMetadata: []byte(`{}`),
		NotifyEmails: []string{"a@example.com", "b@example.com"},
	}
	if err := s.CreateUploadRequest(ctx, ur); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetUploadRequest(ctx, ur.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.NotifyEmails) != 2 || got.NotifyEmails[0] != "a@example.com" || got.NotifyEmails[1] != "b@example.com" {
		t.Errorf("NotifyEmails = %q", got.NotifyEmails)
	}

	got.NotifyEmails = nil
	if err := s.UpdateUploadRequest(ctx, got); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetUploadRequest(ctx, ur.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	if got.NotifyEmails != nil {
		t.Errorf("after clearing: NotifyEmails = %q", got.NotifyEmails)
	}
}

// TestUpdateUploadRequest_AllSettings: an edit saves every setting but never
// the status or upload counter, so it cannot reopen a link that was closed
// (e.g. by a concurrent single-use upload) or revoked meanwhile.
func TestUpdateUploadRequest_AllSettings(t *testing.T) {
	s, ctx := newStore(t)
	c := mustCollection(t, s, ctx, "inbox")
	ur := &UploadRequest{RequestID: "urq_editall12345678", CollectionID: c.ID, FileMetadata: []byte(`{}`)}
	if err := s.CreateUploadRequest(ctx, ur); err != nil {
		t.Fatalf("CreateUploadRequest: %v", err)
	}
	stale := *ur // an editor's copy, loaded while the link was still active
	other := mustCollection(t, s, ctx, "other")

	if err := s.CloseUploadRequest(ctx, ur.RequestID, UploadRequestClosed, fixedNow); err != nil {
		t.Fatalf("CloseUploadRequest: %v", err)
	}

	label, desc := "Q2", "PDF please"
	maxFiles, maxSize := int64(5), int64(1024)
	exp := fixedNow.Add(24 * time.Hour)
	stale.CollectionID = other.ID
	stale.Style = UploadPageRetro
	stale.TargetFolder = "q2"
	stale.Label, stale.Description = &label, &desc
	stale.FileMetadata = []byte(`{"access":{"visibility":"unlisted"}}`)
	stale.AllowUploaderAccess, stale.SingleUse, stale.UseSubmissionFolders, stale.AllowOverwrite = true, true, true, true
	stale.MaxFiles, stale.MaxFileSize, stale.ExpiresAt = &maxFiles, &maxSize, &exp
	if err := s.UpdateUploadRequest(ctx, &stale); err != nil {
		t.Fatalf("UpdateUploadRequest: %v", err)
	}

	got, err := s.GetUploadRequest(ctx, ur.RequestID)
	if err != nil {
		t.Fatalf("GetUploadRequest: %v", err)
	}
	if got.Status != UploadRequestClosed {
		t.Errorf("status = %q, want %q (an edit must not reopen the link)", got.Status, UploadRequestClosed)
	}
	if got.CollectionID != other.ID {
		t.Errorf("collection_id = %d, want %d", got.CollectionID, other.ID)
	}
	if got.Style != UploadPageRetro {
		t.Errorf("style = %q, want retro", got.Style)
	}
	if got.TargetFolder != "q2" || got.Label == nil || *got.Label != label || got.Description == nil || *got.Description != desc {
		t.Errorf("folder/label/description = %q/%v/%v", got.TargetFolder, got.Label, got.Description)
	}
	if string(got.FileMetadata) != `{"access":{"visibility":"unlisted"}}` {
		t.Errorf("file_metadata = %s", got.FileMetadata)
	}
	if !got.AllowUploaderAccess || !got.SingleUse || !got.UseSubmissionFolders || !got.AllowOverwrite {
		t.Errorf("toggles not saved: %+v", got)
	}
	if got.MaxFiles == nil || *got.MaxFiles != 5 || got.MaxFileSize == nil || *got.MaxFileSize != 1024 {
		t.Errorf("limits = %v/%v", got.MaxFiles, got.MaxFileSize)
	}
	if got.ExpiresAt == nil || !got.ExpiresAt.Equal(exp) {
		t.Errorf("expires_at = %v, want %v", got.ExpiresAt, exp)
	}

	// Clearing optional settings stores NULL again.
	got.Label, got.Description, got.MaxFiles, got.MaxFileSize, got.ExpiresAt = nil, nil, nil, nil, nil
	if err := s.UpdateUploadRequest(ctx, got); err != nil {
		t.Fatalf("UpdateUploadRequest (clear): %v", err)
	}
	cleared, _ := s.GetUploadRequest(ctx, ur.RequestID)
	if cleared.Label != nil || cleared.Description != nil || cleared.MaxFiles != nil || cleared.MaxFileSize != nil || cleared.ExpiresAt != nil {
		t.Errorf("cleared settings still set: %+v", cleared)
	}

	if err := s.UpdateUploadRequest(ctx, &UploadRequest{RequestID: "urq_doesnotexist"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update missing: want ErrNotFound, got %v", err)
	}
}
