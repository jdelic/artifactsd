package uploadrequest_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// TestEdit_AppliesToNewUploadsOnly: editing a link changes what later uploads
// get (folder, metadata) and what the upload page shows, while files uploaded
// before the edit keep the metadata they were stored with.
func TestEdit_AppliesToNewUploadsOnly(t *testing.T) {
	ts := newDemo(t)
	id := createLink(t, ts, `{"collection":"demo","target_folder":"before",
		"file_metadata":{"access":{"visibility":"unlisted"}}}`)
	if code, b := upload(t, ts, id, part{"old.txt", "old"}); code != http.StatusOK {
		t.Fatalf("upload before edit: %d %s", code, b)
	}

	mustAPI(t, ts, http.MethodPatch, "/api/v1/upload-requests/"+id, `{
		"target_folder": "after",
		"label": "Edited title",
		"description": "Added after creation",
		"file_metadata": {"access":{"visibility":"private"}}
	}`)
	if code, b := upload(t, ts, id, part{"new.txt", "new"}); code != http.StatusOK {
		t.Fatalf("upload after edit: %d %s", code, b)
	}

	ctx := context.Background()
	c, err := ts.Store.GetCollectionByName(ctx, "demo")
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"before/old.txt": `"visibility":"unlisted"`,
		"after/new.txt":  `"visibility":"private"`,
	} {
		n, err := ts.Store.GetNode(ctx, c.ID, path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if !strings.Contains(string(n.Metadata), want) {
			t.Errorf("%s metadata = %s, want %s", path, n.Metadata, want)
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.BaseURL+"/r/"+id, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/html")
	req.Header.Set("User-Agent", "Mozilla/5.0") // non-browser agents get JSON
	_, page := do(t, ts, req)
	for _, want := range []string{"Edited title", "Added after creation"} {
		if !strings.Contains(string(page), want) {
			t.Errorf("upload page lacks %q", want)
		}
	}
}

// TestEdit_MoveToAnotherCollection: after the link moves, new uploads land in
// the new collection; files uploaded before stay in the old one.
func TestEdit_MoveToAnotherCollection(t *testing.T) {
	ts := newDemo(t)
	createCollection(t, ts, "other")
	id := createLink(t, ts, `{"collection":"demo","target_folder":"in"}`)
	if code, b := upload(t, ts, id, part{"first.txt", "1"}); code != http.StatusOK {
		t.Fatalf("upload before move: %d %s", code, b)
	}
	b := mustAPI(t, ts, http.MethodPatch, "/api/v1/upload-requests/"+id, `{"collection":"other"}`)
	if !strings.Contains(string(b), `"collection":"other"`) {
		t.Fatalf("patch response: %s", b)
	}
	if code, b := upload(t, ts, id, part{"second.txt", "2"}); code != http.StatusOK {
		t.Fatalf("upload after move: %d %s", code, b)
	}
	if got, ok := fileContent(t, ts, "demo", "in/first.txt"); !ok || got != "1" {
		t.Errorf("demo/in/first.txt = %q, %v; want it kept", got, ok)
	}
	if got, ok := fileContent(t, ts, "other", "in/second.txt"); !ok || got != "2" {
		t.Errorf("other/in/second.txt = %q, %v; want the new upload there", got, ok)
	}
	assertAbsent(t, ts, "demo", "in/second.txt")
	assertAbsent(t, ts, "other", "in/first.txt")

	if code, _ := apiDo(t, ts, http.MethodPatch, "/api/v1/upload-requests/"+id, `{"collection":"nope"}`); code != http.StatusNotFound {
		t.Errorf("move to unknown collection = %d, want 404", code)
	}
}
