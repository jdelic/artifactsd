package audit_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jdelic/artifactsd/internal/audit"
	"github.com/jdelic/artifactsd/internal/auth"
)

func capabilityIDs(t *testing.T) []string {
	t.Helper()
	var ids []string
	for _, gen := range []func() (string, error){
		auth.GenerateShareID, auth.GenerateUploadID, auth.GenerateUploadRequestID,
	} {
		id, err := gen()
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func TestAccessLogger_RedactsCapabilityIDs(t *testing.T) {
	for _, id := range capabilityIDs(t) {
		for _, path := range []string{
			"/s/" + id + "/a/b.html", "/r/" + id, "/r/" + id + "/status", "/api/v1/uploads/" + id,
			"/api/v1/shares/" + id, "/admin/upload-requests/" + id + "/revoke", "/nowhere/" + id,
		} {
			var buf bytes.Buffer
			audit.NewAccessLogger(&buf).Log(&audit.AccessEvent{Path: path, Query: "x=" + id, RequestID: "req-1"})
			out := buf.String()
			if strings.Contains(out, id) || strings.Contains(out, "query") {
				t.Errorf("%s: credential or query logged: %s", path, out)
			}
			want := strings.Replace(path, id, id[:8]+"***", 1)
			if !strings.Contains(out, `"path":"`+want+`"`) || !strings.Contains(out, "req-1") {
				t.Errorf("%s: want path %s in %s", path, want, out)
			}

			buf.Reset()
			audit.NewAccessLogger(&buf).WithFullURLs(true).Log(&audit.AccessEvent{Path: path, Query: "x=" + id})
			if out := buf.String(); !strings.Contains(out, `"path":"`+path+`"`) || !strings.Contains(out, `"query":"x=`+id+`"`) {
				t.Errorf("%s: full URL logging: %s", path, out)
			}
		}
	}
}

// Ordinary paths, including ones that merely resemble an id, stay readable.
func TestAccessLogger_KeepsOrdinaryPaths(t *testing.T) {
	for _, path := range []string{"/c/demo/shr_report.pdf", "/c/demo/sub_1a2b3c4d5e6/x.txt", "/api/v1/tokens/17", "/"} {
		var buf bytes.Buffer
		audit.NewAccessLogger(&buf).Log(&audit.AccessEvent{Path: path})
		if !strings.Contains(buf.String(), `"path":"`+path+`"`) {
			t.Errorf("path %s altered: %s", path, buf.String())
		}
	}
}

// Everything on stderr goes through the app logger: panics, errors, and the
// audit mirror. The persisted audit record keeps the full id.
func TestAppLogger_RedactsCapabilityIDs(t *testing.T) {
	for _, id := range capabilityIDs(t) {
		for _, full := range []bool{false, true} {
			var buf bytes.Buffer
			log := audit.NewAppLogger(&buf, "info", audit.LogFullURLs(full))
			log.With("path", "/s/"+id+"/x").Error("failed for "+id, "error", errors.New("no row "+id))
			sink := &captureSink{}
			if err := audit.NewRecorder(sink, log).Record(context.Background(), &audit.Entry{
				Action: audit.ActionShareCreate, Target: "demo " + id, Details: []byte(`{"id":"` + id + `"}`),
			}); err != nil {
				t.Fatal(err)
			}
			if got := strings.Count(buf.String(), id); full && got != 5 || !full && got != 0 {
				t.Errorf("full=%v: id appears %d times:\n%s", full, got, buf.String())
			}
			if sink.got.Target != "demo "+id {
				t.Errorf("persisted target = %q, want the full id", sink.got.Target)
			}
		}
	}
}

type captureSink struct{ got audit.Entry }

func (s *captureSink) AppendAudit(_ context.Context, e *audit.Entry) error {
	s.got = *e
	return nil
}
