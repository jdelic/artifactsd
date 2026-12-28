package uploadrequest

import (
	"sync"
	"time"

	"github.com/jdelic/artifactsd/internal/store"
)

const (
	// digestWindow is the minimum time between two emails about one link.
	digestWindow = 10 * time.Minute
	// maxDigestFiles bounds the files one summary lists, and with it what is
	// kept in memory per link; further files are only counted.
	maxDigestFiles = 500
)

// submission is one committed upload, as announced by email.
type submission struct {
	id         string
	at         time.Time
	collection string // where the files went: the link may move
	folder     string
	files      []notifiedFile
}

// batch collects the submissions announced in one email.
type batch struct {
	ur         *store.UploadRequest
	collection string
	subs       []submission
	uploads    int // submissions, listed or not
	files      int // files, listed or not
	listed     int
}

// add collects s. The email describes the link as it was for the latest upload.
func (b *batch) add(ur *store.UploadRequest, collection string, s *submission) {
	b.ur, b.collection = ur, collection
	s.collection, s.folder = collection, ur.TargetFolder
	b.uploads++
	b.files += len(s.files)
	if room := maxDigestFiles - b.listed; len(s.files) > room {
		s.files = s.files[:room]
	}
	if len(s.files) > 0 {
		b.listed += len(s.files)
		b.subs = append(b.subs, *s)
	}
}

// digester limits the emails per upload link (artifactsd-c89): anyone holding
// a link can upload many times, and every upload used to send one. The first
// upload is announced at once and opens a window; those that follow within it
// are announced together when it ends, which opens the next one. Collected
// uploads live in memory only: a restart loses their announcement, not the
// files.
type digester struct {
	notifier Notifier
	// recipients returns a link's current recipients; none drops the summary.
	recipients func(*store.UploadRequest) []string

	mu   sync.Mutex
	open map[int64]*batch // by upload request ID, while its window is open
}

func newDigester(n Notifier, recipients func(*store.UploadRequest) []string) *digester {
	return &digester{notifier: n, recipients: recipients, open: map[int64]*batch{}}
}

// add announces s now, or with the link's next summary.
func (d *digester) add(ur *store.UploadRequest, collection string, s *submission) {
	d.mu.Lock()
	b, waiting := d.open[ur.ID]
	if waiting {
		b.add(ur, collection, s)
	} else {
		d.openWindow(ur, collection)
	}
	d.mu.Unlock()
	if waiting {
		return
	}
	now := &batch{}
	now.add(ur, collection, s)
	d.notifier.Dispatch(buildNotification(now, ur.NotifyEmails))
}

// openWindow starts collecting for ur; the caller holds d.mu.
func (d *digester) openWindow(ur *store.UploadRequest, collection string) {
	d.open[ur.ID] = &batch{ur: ur, collection: collection}
	time.AfterFunc(digestWindow, func() { d.closeWindow(ur.ID) })
}

func (d *digester) closeWindow(id int64) {
	d.mu.Lock()
	b := d.open[id]
	delete(d.open, id)
	if b.uploads > 0 {
		d.openWindow(b.ur, b.collection)
	}
	d.mu.Unlock()
	if b.uploads == 0 {
		return
	}
	if to := d.recipients(b.ur); len(to) > 0 {
		d.notifier.Dispatch(buildNotification(b, to))
	}
}
