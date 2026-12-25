package audit

import (
	"log/slog"
	"regexp"

	"github.com/jdelic/artifactsd/internal/auth"
)

// capabilityID matches share, upload-session and upload-request ids: whoever
// has one can use the URL it belongs to, so it is a credential. The minimum
// length (ids carry 128 bits, about 22 characters) spares file names that
// merely start with a prefix. The first four secret characters are kept so a
// log line can be matched to the entry in the admin UI.
var capabilityID = regexp.MustCompile(`((?:` + auth.SharePrefixValue + `|` + auth.UploadPrefixValue + `|` +
	auth.UploadRequestPrefixValue + `)[0-9A-Za-z]{4})[0-9A-Za-z]{8,}`)

// redactIDs shortens every capability id in s to its first characters.
func redactIDs(s string) string { return capabilityID.ReplaceAllString(s, "${1}***") }

// redactAttr is a slog ReplaceAttr that applies redactIDs to strings (the
// message included) and errors.
func redactAttr(_ []string, a slog.Attr) slog.Attr {
	switch a.Value.Kind() {
	case slog.KindString:
		a.Value = slog.StringValue(redactIDs(a.Value.String()))
	case slog.KindAny:
		if err, ok := a.Value.Any().(error); ok && err != nil {
			a.Value = slog.StringValue(redactIDs(err.Error()))
		}
	}
	return a
}
