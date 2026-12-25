package uploadrequest_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/jdelic/artifactsd/internal/store"
	"github.com/jdelic/artifactsd/internal/testserver"
	"github.com/jdelic/artifactsd/internal/uploadrequest"
)

func TestCleanTargetFolder(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "  ": "", "/": "", "in": "in", " in/ ": "in", "/reports//2026": "reports/2026",
	} {
		if got, err := uploadrequest.CleanTargetFolder(in); err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"a/../b", "..", ".", `a\b`, "C:/x", "a\nb"} {
		if got, err := uploadrequest.CleanTargetFolder(in); err == nil {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}

// The admin UI used to store the folder as typed (artifactsd-o1c). Uploads
// through such links must land where they can be opened, or be refused.
func TestUpload_LinkWithUncleanStoredFolder(t *testing.T) {
	ts := testserver.New(t)
	createCollection(t, ts, "demo")
	ctx := context.Background()
	c, err := ts.Store.GetCollectionByName(ctx, "demo")
	if err != nil {
		t.Fatal(err)
	}
	for id, tc := range map[string]struct{ folder, url string }{
		"urq_a": {"/reports//2026", "/c/demo/reports/2026/a.txt"},
		"urq_b": {"ok/", "/c/demo/ok/a.txt"},
		"urq_c": {"/", "/c/demo/a.txt"},
		"urq_d": {"a/../b", ""},
	} {
		if err := ts.Store.CreateUploadRequest(ctx, &store.UploadRequest{
			RequestID: id, CollectionID: c.ID, TargetFolder: tc.folder,
			FileMetadata: []byte(`{"access":{"visibility":"public"}}`),
		}); err != nil {
			t.Fatal(err)
		}
		code, b := upload(t, ts, id, part{"a.txt", "a"})
		if tc.url == "" {
			if code != http.StatusConflict {
				t.Errorf("%q: %d %s, want 409", tc.folder, code, b)
			}
			continue
		}
		if code != http.StatusOK {
			t.Errorf("%q: %d %s", tc.folder, code, b)
		} else if got := anonGet(t, ts.BaseURL+tc.url); got != http.StatusOK {
			t.Errorf("%q: GET %s = %d, want 200", tc.folder, tc.url, got)
		}
	}
}
