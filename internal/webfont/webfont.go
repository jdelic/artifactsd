// Package webfont holds the VT323 typeface shared by the admin UI and the
// retro upload page (design/09 §1, design/15 §4). See NOTICE.md for its
// origin and license.
package webfont

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"net/http"
	"time"
)

// VT323 is the latin subset of the VT323 typeface as WOFF2.
//
//go:embed vt323.woff2
var VT323 []byte

// vt323DataURI is VT323 as a data: URI, for pages whose CSP allows no font
// URL (only font-src data:).
var vt323DataURI = "data:font/woff2;base64," + base64.StdEncoding.EncodeToString(VT323)

// VT323DataURI returns VT323 as a data:font/woff2 URI.
func VT323DataURI() string { return vt323DataURI }

// ServeVT323 serves VT323 as font/woff2, honoring conditional and range
// requests like the admin's other static files.
func ServeVT323(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "font/woff2")
	http.ServeContent(w, r, "vt323.woff2", time.Time{}, bytes.NewReader(VT323))
}
