package uploadrequest_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jdelic/artifactsd/internal/testserver"
)

// getPage fetches the upload page of link id as a browser would and returns
// the body and the Content-Security-Policy header.
func getPage(t *testing.T, ts *testserver.Server, id string) (page, csp string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, ts.BaseURL+"/r/"+id, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/html")
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /r/%s: %d", id, resp.StatusCode)
	}
	return string(b), resp.Header.Get("Content-Security-Policy")
}

// TestUploadPage_Styles: modern (the default) keeps the card layout and its
// CSP; retro renders the terminal layout with the font inlined, and only its
// CSP additionally allows data: fonts.
func TestUploadPage_Styles(t *testing.T) {
	ts := newDemo(t)
	modern := createLink(t, ts, `{"collection":"demo","label":"Inbox","description":"PDF please","max_file_size":1048576}`)
	retro := createLink(t, ts, `{"collection":"demo","label":"Inbox","description":"PDF please","max_file_size":1048576,"style":"retro"}`)

	page, csp := getPage(t, ts, modern)
	if !strings.Contains(page, `<div class="card">`) || strings.Contains(page, "nc-screen") || strings.Contains(page, "VT323") {
		t.Error("modern page: want the card layout without retro markup or font")
	}
	if strings.Contains(csp, "font-src") {
		t.Errorf("modern CSP allows fonts: %q", csp)
	}
	if !strings.Contains(page, `<p class="hint">Max file size:`) {
		t.Error("modern page lacks the size hint in the drop zone")
	}

	page, csp = getPage(t, ts, retro)
	for _, want := range []string{
		`<div class="nc-screen">`, `<h1 class="nc-title">Inbox</h1>`, `data-label="Upload"`,
		`<p class="desc">PDF please</p>`, `id="status">READY</span>`, `Max file size:`,
		`@font-face{font-family:"VT323";src:url("data:font/woff2;base64,`,
		`id="upload-form"`, `id="result"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("retro page lacks %s", want)
		}
	}
	if strings.Contains(page, `<div class="card">`) {
		t.Error("retro page still contains the modern card")
	}
	if !strings.HasSuffix(csp, "; font-src data:") || !strings.Contains(csp, "default-src 'none'") {
		t.Errorf("retro CSP = %q, want the modern policy plus font-src data:", csp)
	}
	if strings.Contains(page, ` style="`) {
		t.Error("retro page uses an inline style attribute")
	}

	// Switching an existing link's style changes its page.
	mustAPI(t, ts, http.MethodPatch, "/api/v1/upload-requests/"+modern, `{"style":"retro"}`)
	if page, _ := getPage(t, ts, modern); !strings.Contains(page, "nc-screen") {
		t.Error("PATCH style=retro did not switch the page")
	}
}
