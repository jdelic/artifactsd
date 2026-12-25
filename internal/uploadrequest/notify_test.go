package uploadrequest_test

import (
	"context"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/http"
	"net/mail"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jdelic/artifactsd/internal/notify/smtptest"
	"github.com/jdelic/artifactsd/internal/testserver"
	"github.com/jdelic/artifactsd/internal/uploadrequest"
)

// newMailDemo boots a server wired to a fake SMTP server, with collection demo.
func newMailDemo(t *testing.T) (*testserver.Server, *smtptest.Server) {
	t.Helper()
	srv := smtptest.New(t, smtptest.Options{})
	ts := testserver.NewWithEnv(t, map[string]string{
		"ARTIFACTSD_SMTP_HOST": srv.Host,
		"ARTIFACTSD_SMTP_PORT": srv.PortString(),
		"ARTIFACTSD_SMTP_FROM": "artifacts@example.com",
		"ARTIFACTSD_SMTP_TLS":  "none",
	})
	createCollection(t, ts, "demo")
	return ts, srv
}

// received is a decoded notification.
type received struct {
	to      []string
	subject string
	body    string
}

func waitMail(t *testing.T, srv *smtptest.Server) received {
	t.Helper()
	raw := srv.Wait(t, 10*time.Second)
	msg, err := mail.ReadMessage(raw.Reader())
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	subj, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(quotedprintable.NewReader(msg.Body))
	if err != nil {
		t.Fatal(err)
	}
	return received{to: raw.To, subject: subj, body: string(body)}
}

func mustUpload(t *testing.T, ts *testserver.Server, id string, parts ...part) {
	t.Helper()
	if code, b := upload(t, ts, id, parts...); code != http.StatusOK {
		t.Fatalf("upload: %d %s", code, b)
	}
}

var urlRE = regexp.MustCompile(`https?://\S+`)

func TestNotify_MultiFilePublicLinks(t *testing.T) {
	ts, srv := newMailDemo(t)
	id := createLink(t, ts, `{"collection":"demo","target_folder":"in","label":"Q2 reports",
		"notify_emails":["a@example.com","b@example.com"],
		"file_metadata":{"access":{"visibility":"unlisted"}}}`)
	mustUpload(t, ts, id, part{"one.txt", "1"}, part{"two words.txt", "22"})

	m := waitMail(t, srv)
	if strings.Join(m.to, ",") != "a@example.com,b@example.com" {
		t.Errorf("recipients = %v", m.to)
	}
	if m.subject != `[artifactsd] 2 files uploaded via "Q2 reports"` {
		t.Errorf("subject = %q", m.subject)
	}
	for _, want := range []string{"2 files were uploaded", "Collection:  demo", "Folder:      in", "- one.txt (1 B)", "- two words.txt (2 B)"} {
		if !strings.Contains(m.body, want) {
			t.Errorf("body lacks %q:\n%s", want, m.body)
		}
	}
	urls := urlRE.FindAllString(m.body, -1)
	if len(urls) != 2 {
		t.Fatalf("want 2 links, got %v:\n%s", urls, m.body)
	}
	for _, u := range urls {
		if strings.Contains(u, "/r/") {
			t.Errorf("email leaks the upload link: %s", u)
		}
		if c := anonGet(t, u); c != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", u, c)
		}
	}
	srv.ExpectNone(t, 100*time.Millisecond)
}

func TestNotify_SingleFileUsesSingular(t *testing.T) {
	ts, srv := newMailDemo(t)
	id := createLink(t, ts, `{"collection":"demo","target_folder":"in","notify_emails":["a@example.com"]}`)
	mustUpload(t, ts, id, part{"only.txt", "x"})
	m := waitMail(t, srv)
	if m.subject != "[artifactsd] 1 file uploaded to demo/in" || !strings.Contains(m.body, "1 file was uploaded") {
		t.Errorf("subject %q, body:\n%s", m.subject, m.body)
	}
}

func TestNotify_PrivateFilesHaveNoLink(t *testing.T) {
	ts, srv := newMailDemo(t)
	id := createLink(t, ts, `{"collection":"demo","notify_emails":["a@example.com"]}`) // private by default
	mustUpload(t, ts, id, part{"secret.txt", "s"})
	m := waitMail(t, srv)
	if !strings.Contains(m.body, "- secret.txt") || !strings.Contains(m.body, "no link: private") {
		t.Errorf("body:\n%s", m.body)
	}
	if urlRE.MatchString(m.body) {
		t.Errorf("private file linked:\n%s", m.body)
	}
}

func TestNotify_NoLinkUnderPrivateAncestor(t *testing.T) {
	ts, srv := newMailDemo(t)
	mustAPI(t, ts, http.MethodPatch, "/api/v1/collections/demo/folders/in?meta", `{"access":{"visibility":"private"}}`)
	id := createLink(t, ts, `{"collection":"demo","target_folder":"in","notify_emails":["a@example.com"],
		"file_metadata":{"access":{"visibility":"public"}}}`)
	mustUpload(t, ts, id, part{"a.txt", "a"})
	if m := waitMail(t, srv); urlRE.MatchString(m.body) || !strings.Contains(m.body, "no link: private") {
		t.Errorf("body:\n%s", m.body)
	}
}

func TestNotify_ProtectedLinksOnlyWithAuth(t *testing.T) {
	ts, srv := newMailDemo(t)
	withAuth := createLink(t, ts, `{"collection":"demo","target_folder":"auth","notify_emails":["a@example.com"],
		"file_metadata":{"access":{"visibility":"protected","auth":[{"type":"basic","username":"u","password":"pw"}]}}}`)
	mustUpload(t, ts, withAuth, part{"a.txt", "a"})
	m := waitMail(t, srv)
	urls := urlRE.FindAllString(m.body, -1)
	if len(urls) != 1 || !strings.HasSuffix(urls[0], "/c/demo/auth/a.txt") {
		t.Fatalf("protected file with auth: want one link, body:\n%s", m.body)
	}
	if c := anonGet(t, urls[0]); c != http.StatusUnauthorized {
		t.Errorf("anonymous GET = %d, want 401 (the link needs credentials)", c)
	}

	noAuth := createLink(t, ts, `{"collection":"demo","target_folder":"noauth","notify_emails":["a@example.com"],
		"file_metadata":{"access":{"visibility":"protected"}}}`)
	mustUpload(t, ts, noAuth, part{"b.txt", "b"})
	m = waitMail(t, srv)
	if urlRE.MatchString(m.body) || !strings.Contains(m.body, "no credentials are configured") {
		t.Errorf("protected without auth:\n%s", m.body)
	}
}

func TestNotify_NothingWithoutRecipientsOrOnFailure(t *testing.T) {
	ts, srv := newMailDemo(t)
	quiet := createLink(t, ts, `{"collection":"demo","target_folder":"q"}`)
	mustUpload(t, ts, quiet, part{"a.txt", "a"})

	capped := createLink(t, ts, `{"collection":"demo","target_folder":"c","max_files":1,"notify_emails":["a@example.com"]}`)
	if code, b := upload(t, ts, capped, part{"a.txt", "a"}, part{"b.txt", "b"}); code != http.StatusConflict {
		t.Fatalf("over quota: %d %s", code, b)
	}
	srv.ExpectNone(t, 300*time.Millisecond)
}

// Only the first upload is mailed at once; what follows is collected (the
// summary itself is tested with a fake clock in digest_internal_test.go).
func TestNotify_FollowingUploadsAreCollected(t *testing.T) {
	ts, srv := newMailDemo(t)
	id := createLink(t, ts, `{"collection":"demo","notify_emails":["a@example.com"]}`)
	mustUpload(t, ts, id, part{"1.txt", "1"})
	mustUpload(t, ts, id, part{"2.txt", "2"})
	mustUpload(t, ts, id, part{"3.txt", "3"})
	if m := waitMail(t, srv); !strings.Contains(m.body, "- 1.txt") {
		t.Errorf("first mail:\n%s", m.body)
	}
	srv.ExpectNone(t, 300*time.Millisecond)
}

func TestNotify_SubmissionFolderPathShown(t *testing.T) {
	ts, srv := newMailDemo(t)
	id := createLink(t, ts, `{"collection":"demo","target_folder":"in","use_submission_folders":true,"notify_emails":["a@example.com"]}`)
	mustUpload(t, ts, id, part{"a.txt", "a"})
	m := waitMail(t, srv)
	if !regexp.MustCompile(`path: in/\w+/a\.txt`).MatchString(m.body) {
		t.Errorf("body lacks the submission path:\n%s", m.body)
	}
}

func TestParseNotifyEmails(t *testing.T) {
	got, err := uploadrequest.ParseNotifyEmails(" a@example.com, b@example.com ,,a@example.com")
	if err != nil || strings.Join(got, "|") != "a@example.com|b@example.com" {
		t.Errorf("got %q, %v", got, err)
	}
	if got, err := uploadrequest.ParseNotifyEmails("  "); err != nil || got != nil {
		t.Errorf("blank: %q, %v", got, err)
	}
	for _, bad := range []string{"nope", "a@example.com; b@example.com", "Bob <b@example.com>", "a@example.com\r\nBcc: x@example.com"} {
		if _, err := uploadrequest.ParseNotifyEmails(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	many := strings.TrimSuffix(strings.Repeat("x@example.com,", 1), ",")
	for i := range uploadrequest.MaxNotifyEmails {
		many += ",u" + string(rune('a'+i)) + "@example.com"
	}
	if _, err := uploadrequest.ParseNotifyEmails(many); err == nil {
		t.Errorf("%d addresses accepted", uploadrequest.MaxNotifyEmails+1)
	}
}

func TestNotify_SummaryRecipientsAreReRead(t *testing.T) {
	ts, _ := newMailDemo(t)
	id := createLink(t, ts, `{"collection":"demo","notify_emails":["old@example.com"]}`)
	ur, err := ts.Store.GetUploadRequest(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	h := uploadrequest.New(uploadrequest.Deps{Store: ts.Store})
	mustAPI(t, ts, http.MethodPatch, "/api/v1/upload-requests/"+id, `{"notify_emails":["new@example.com"]}`)
	if got := strings.Join(h.CurrentRecipients(ur), ","); got != "new@example.com" {
		t.Errorf("after PATCH: %q", got)
	}
	mustAPI(t, ts, http.MethodDelete, "/api/v1/collections/demo", "")
	if got := h.CurrentRecipients(ur); len(got) != 0 {
		t.Errorf("link deleted with its collection: %q, want none", got)
	}
}
