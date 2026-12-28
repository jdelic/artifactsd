package uploadrequest

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jdelic/artifactsd/internal/notify"
	"github.com/jdelic/artifactsd/internal/store"
)

type fakeNotifier struct {
	mu   sync.Mutex
	msgs []*notify.Message
}

func (f *fakeNotifier) Dispatch(m *notify.Message) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs = append(f.msgs, m)
	return true
}

func (f *fakeNotifier) sent() []*notify.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.msgs)
}

func openBatches(d *digester) map[int64]*batch {
	d.mu.Lock()
	defer d.mu.Unlock()
	return maps.Clone(d.open)
}

func testSubmission(id string, names ...string) *submission {
	s := &submission{id: id, at: time.Now()}
	for _, n := range names {
		s.files = append(s.files, notifiedFile{name: n, path: n, size: 1, reason: "private"})
	}
	return s
}

// advance moves the fake clock past one digest window and lets timers finish.
func advance(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func TestDigester_FirstAtOnceThenOneSummary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &fakeNotifier{}
		d := newDigester(n, func(ur *store.UploadRequest) []string { return ur.NotifyEmails })
		label := "Q2"
		a := &store.UploadRequest{ID: 1, Label: &label, NotifyEmails: []string{"a@example.com"}}
		b := &store.UploadRequest{ID: 2, NotifyEmails: []string{"b@example.com"}}

		d.add(a, "demo", testSubmission("sub_1", "one.txt"))
		d.add(a, "demo", testSubmission("sub_2", "two.txt", "three.txt"))
		advance(time.Minute)
		d.add(a, "demo", testSubmission("sub_3", "four.txt"))
		d.add(b, "demo", testSubmission("sub_9", "other.txt")) // links do not affect each other
		if len(n.sent()) != 2 {
			t.Fatalf("%d mails before the window ends, want the first of each link", len(n.sent()))
		}

		advance(digestWindow)
		if len(n.sent()) != 3 {
			t.Fatalf("%d mails after the window, want 3", len(n.sent()))
		}
		m := n.sent()[2]
		if m.Subject != `[artifactsd] 3 files uploaded via "Q2" (2 uploads)` {
			t.Errorf("subject = %q", m.Subject)
		}
		for _, want := range []string{"sub_2", "sub_3", "- two.txt", "- three.txt", "- four.txt"} {
			if !strings.Contains(m.Body, want) {
				t.Errorf("summary lacks %q:\n%s", want, m.Body)
			}
		}
		if strings.Contains(m.Body, "one.txt") {
			t.Errorf("summary repeats a file already announced:\n%s", m.Body)
		}

		// A summary opens a new window; a quiet window closes it again.
		d.add(a, "demo", testSubmission("sub_4", "five.txt"))
		if len(n.sent()) != 3 {
			t.Fatal("upload right after a summary was mailed at once")
		}
		advance(digestWindow)
		if len(n.sent()) != 4 || n.sent()[3].Subject != `[artifactsd] 1 file uploaded via "Q2"` {
			t.Fatalf("%d mails, want a second one for the single late upload", len(n.sent()))
		}
		advance(digestWindow)
		if len(openBatches(d)) != 0 {
			t.Errorf("%d windows still open after a quiet one", len(openBatches(d)))
		}
		d.add(a, "demo", testSubmission("sub_5", "six.txt"))
		if len(n.sent()) != 5 {
			t.Error("first upload after a quiet window was not mailed at once")
		}
		advance(digestWindow)
	})
}

// Recipients are looked up again when the summary goes out.
func TestDigester_UsesCurrentRecipients(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &fakeNotifier{}
		var current atomic.Value
		current.Store([]string{"new@example.com"})
		d := newDigester(n, func(*store.UploadRequest) []string { return current.Load().([]string) })
		ur := &store.UploadRequest{ID: 1, NotifyEmails: []string{"old@example.com"}}
		d.add(ur, "demo", testSubmission("sub_1", "1"))
		d.add(ur, "demo", testSubmission("sub_2", "2"))
		advance(digestWindow)
		if len(n.sent()) != 2 || strings.Join(n.sent()[1].To, ",") != "new@example.com" {
			t.Fatalf("summary went to the wrong recipients: %+v", n.sent())
		}
		d.add(ur, "demo", testSubmission("sub_3", "3"))
		current.Store([]string(nil)) // notifications turned off meanwhile
		advance(2 * digestWindow)
		if len(n.sent()) != 2 {
			t.Error("summary sent although notifications were turned off")
		}
	})
}

func TestDigester_BoundsListedFiles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &fakeNotifier{}
		d := newDigester(n, func(ur *store.UploadRequest) []string { return ur.NotifyEmails })
		ur := &store.UploadRequest{ID: 1, NotifyEmails: []string{"a@example.com"}}
		for i := range maxDigestFiles + 11 { // the first one is mailed at once
			d.add(ur, "demo", testSubmission(fmt.Sprintf("sub_%d", i), fmt.Sprintf("f%d.txt", i)))
		}
		if got := len(openBatches(d)[1].subs); got != maxDigestFiles {
			t.Errorf("%d submissions kept in memory, want %d", got, maxDigestFiles)
		}
		advance(digestWindow)
		m := n.sent()[1]
		if got := strings.Count(m.Body, "\n- f"); got != maxDigestFiles {
			t.Errorf("%d files listed, want %d", got, maxDigestFiles)
		}
		total := maxDigestFiles + 10
		if !strings.Contains(m.Subject, fmt.Sprintf("%d files", total)) || !strings.Contains(m.Subject, fmt.Sprintf("(%d uploads)", total)) ||
			!strings.Contains(m.Body, "10 more files are not listed") {
			t.Errorf("omitted files not accounted for: %s\n%s", m.Subject, m.Body[len(m.Body)-300:])
		}
		advance(digestWindow)
	})
}

// TestDigester_MovedLink: a summary names the link's current collection and
// folder, and where earlier uploads went if that differs.
func TestDigester_MovedLink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &fakeNotifier{}
		d := newDigester(n, func(ur *store.UploadRequest) []string { return ur.NotifyEmails })
		old := &store.UploadRequest{ID: 1, TargetFolder: "q1", NotifyEmails: []string{"a@example.com"}}
		moved := &store.UploadRequest{ID: 1, TargetFolder: "q2", NotifyEmails: []string{"a@example.com"}}
		d.add(old, "inbox", testSubmission("sub_1", "one.txt"))
		d.add(old, "inbox", testSubmission("sub_2", "two.txt"))
		d.add(moved, "archive", testSubmission("sub_3", "three.txt"))
		advance(digestWindow)

		msgs := n.sent()
		if len(msgs) != 2 {
			t.Fatalf("%d emails, want 2", len(msgs))
		}
		m := msgs[1]
		if !strings.Contains(m.Subject, "archive/q2") || !strings.Contains(m.Body, "Collection:  archive\nFolder:      q2\n") {
			t.Errorf("summary does not name the current place: %s\n%s", m.Subject, m.Body)
		}
		if strings.Count(m.Body, "Uploaded to:") != 1 || !strings.Contains(m.Body, "Uploaded to: inbox/q1\nSubmission:  sub_2") {
			t.Errorf("summary does not name the earlier place of sub_2 only:\n%s", m.Body)
		}
		advance(digestWindow)
	})
}
