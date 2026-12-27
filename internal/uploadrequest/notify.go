package uploadrequest

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"path"
	"strings"
	"time"

	"github.com/jdelic/artifactsd/internal/meta"
	"github.com/jdelic/artifactsd/internal/notify"
	"github.com/jdelic/artifactsd/internal/paths"
	"github.com/jdelic/artifactsd/internal/store"
)

// MaxNotifyEmails caps the recipients of one upload link's notifications.
const MaxNotifyEmails = 20

// ErrNotifyNeedsSMTP is returned when a link asks for email notifications but
// the server has no SMTP server configured.
var ErrNotifyNeedsSMTP = errors.New(
	"email notifications need an SMTP server: set ARTIFACTSD_SMTP_HOST and ARTIFACTSD_SMTP_FROM")

// Notifier queues an email for background delivery (notify.Dispatcher).
type Notifier interface {
	Dispatch(msg *notify.Message) bool
}

// ParseNotifyEmails parses a comma-separated address list (admin UI, CLI).
func ParseNotifyEmails(s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	return ValidateNotifyEmails(strings.Split(s, ","))
}

// ValidateNotifyEmails checks a list of notification recipients: each must be
// a bare address (no display name), at most MaxNotifyEmails, duplicates
// dropped. Empty entries are ignored; nil means no notifications.
func ValidateNotifyEmails(in []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, raw := range in {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		a, err := mail.ParseAddress(s)
		if err != nil || a.Name != "" || a.Address != s {
			return nil, fmt.Errorf("invalid notification email %q: want a bare address like name@example.com", s)
		}
		key := strings.ToLower(s)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s)
	}
	if len(out) > MaxNotifyEmails {
		return nil, fmt.Errorf("at most %d notification emails are allowed", MaxNotifyEmails)
	}
	return out, nil
}

// notifiedFile is one file listed in a notification.
type notifiedFile struct {
	name string
	path string
	size int64
	// url is empty when no working link exists; reason then says why.
	url    string
	reason string
}

// notifyLink decides whether a notification may link to a committed file: the
// link must work for its recipient. That holds when neither the collection
// nor an ancestor folder is private and the file is public or unlisted, or is
// protected with credentials configured (the recipient can authenticate). A
// private file, or a protected one without credentials (served as 404), gets
// no link. Lookup errors fail closed.
func (h *Handler) notifyLink(ctx context.Context, c *store.Collection, nodePath string, fileDoc *meta.Document) (url, reason string) {
	eff, private, err := h.resolveFile(ctx, c, nodePath, fileDoc)
	switch {
	case err != nil:
		return "", "link unavailable"
	case private || eff.Visibility == meta.VisibilityPrivate:
		return "", "private"
	case eff.ProtectedWithoutAuth():
		return "", "protected, but no credentials are configured"
	case eff.Visibility == meta.VisibilityPublic, eff.Visibility == meta.VisibilityUnlisted,
		eff.Visibility == meta.VisibilityProtected:
		return strings.TrimRight(h.baseURL, "/") + "/c/" + c.Name + "/" + paths.EscapeURL(nodePath), ""
	default:
		return "", "link unavailable"
	}
}

// buildNotification composes the email for the submissions in b. The upload
// link URL is deliberately left out: it is a capability, and the recipients
// need not hold it.
func buildNotification(b *batch, to []string) *notify.Message {
	ur := b.ur
	files, were := fmt.Sprintf("%d files", b.files), "were"
	if b.files == 1 {
		files, were = "1 file", "was"
	}
	dest := b.collection
	if ur.TargetFolder != "" {
		dest += "/" + ur.TargetFolder
	}

	var subject, via string
	if ur.Label != nil && *ur.Label != "" {
		subject = fmt.Sprintf("[artifactsd] %s uploaded via %q", files, *ur.Label)
		via = fmt.Sprintf("through the upload link %q", *ur.Label)
	} else {
		subject = fmt.Sprintf("[artifactsd] %s uploaded to %s", files, dest)
		via = "through an upload link"
	}
	if b.uploads > 1 {
		subject += fmt.Sprintf(" (%d uploads)", b.uploads)
		via += fmt.Sprintf(", in %d uploads since the last email", b.uploads)
	}

	var w strings.Builder
	fmt.Fprintf(&w, "%s %s uploaded %s.\n\n", files, were, via)
	fmt.Fprintf(&w, "Collection:  %s\n", b.collection)
	if ur.TargetFolder != "" {
		fmt.Fprintf(&w, "Folder:      %s\n", ur.TargetFolder)
	}
	for i := range b.subs {
		if b.uploads > 1 {
			w.WriteString("\n")
		}
		s := &b.subs[i]
		if s.collection != b.collection || s.folder != ur.TargetFolder {
			fmt.Fprintf(&w, "Uploaded to: %s\n", path.Join(s.collection, s.folder))
		}
		writeSubmission(&w, s)
	}
	if more := b.files - b.listed; more > 0 {
		fmt.Fprintf(&w, "\n%d more files are not listed here.\n", more)
	}
	fmt.Fprintf(&w, "\n-- \nSent by artifactsd because this address is set to be notified about this upload link.\n"+
		"Uploads in the next %d minutes are collected into one email.\n", int(digestWindow.Minutes()))

	return &notify.Message{To: append([]string(nil), to...), Subject: subject, Body: w.String()}
}

func writeSubmission(w *strings.Builder, s *submission) {
	fmt.Fprintf(w, "Submission:  %s\n", s.id)
	fmt.Fprintf(w, "Received:    %s\n\n", s.at.UTC().Format("2006-01-02 15:04:05 MST"))
	w.WriteString("Files:\n")
	for i := range s.files {
		f := &s.files[i]
		fmt.Fprintf(w, "- %s (%s)\n", f.name, humanBytes(f.size))
		if f.path != f.name {
			fmt.Fprintf(w, "  path: %s\n", f.path)
		}
		if f.url != "" {
			fmt.Fprintf(w, "  %s\n", f.url)
		} else {
			fmt.Fprintf(w, "  no link: %s\n", f.reason)
		}
	}
}

// notifySubmission announces a committed submission by email, if the link has
// recipients and mail is configured.
func (h *Handler) notifySubmission(ctx context.Context, ur *store.UploadRequest, c *store.Collection, submissionID string, files []*receivedFile, fileDoc *meta.Document) {
	if h.digest == nil || len(ur.NotifyEmails) == 0 {
		return
	}
	list := make([]notifiedFile, 0, len(files))
	for _, f := range files {
		url, reason := h.notifyLink(ctx, c, f.node.Path, fileDoc)
		list = append(list, notifiedFile{
			name: path.Base(f.node.Path), path: f.node.Path, size: *f.node.Size,
			url: url, reason: reason,
		})
	}
	h.digest.add(ur, c.Name, &submission{id: submissionID, at: time.Now(), files: list})
}

// currentRecipients re-reads a link's recipients, which may have changed since
// its uploads were collected. A link that is gone has none; if the lookup
// fails, the ones known at upload time are used.
func (h *Handler) currentRecipients(ur *store.UploadRequest) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	now, err := h.store.GetUploadRequest(ctx, ur.RequestID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return ur.NotifyEmails
	}
	return now.NotifyEmails
}
