package store

import (
	"context"
	"path"
	"slices"
	"strings"
	"testing"
)

func TestNormalizePath(t *testing.T) {
	for in, want := range map[string]string{
		"a/b.txt": "a/b.txt", "in//x": "in/x", "/a//b/": "a/b", "a/../b": "a/b", "./a": "a",
		`a\b/x`: "a_b/x", "C:/x": "C_/x", "a\nb": "a_b", "": "", "/": "", "..": "",
	} {
		got := normalizePath(in)
		if got != want || got != "" && !isNormalized(got) {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// commitUpload stores files the way an upload link with this folder did.
func commitUpload(t *testing.T, s *Store, ctx context.Context, collID int64, id, folder string, names ...string) {
	t.Helper()
	ur := &UploadRequest{RequestID: id, CollectionID: collID, TargetFolder: folder, FileMetadata: []byte(`{}`)}
	if err := s.CreateUploadRequest(ctx, ur); err != nil {
		t.Fatal(err)
	}
	var files []*Node
	for _, name := range names {
		size, blob := int64(1), "blob-"+id+"-"+name
		files = append(files, &Node{
			CollectionID: collID, Path: folder + "/" + name, Name: name, Kind: KindFile,
			BlobID: &blob, Size: &size, Metadata: []byte(`{"access":{"visibility":"private"}}`),
		})
	}
	if err := s.CommitUploadRequestFiles(ctx, &UploadRequestSubmission{UploadRequestID: ur.ID, SubmissionID: "sub_" + id}, files, false, fixedNow); err != nil {
		t.Fatalf("%q: %v", folder, err)
	}
}

func TestRepairNodePaths(t *testing.T) {
	s, ctx := newStore(t)
	c := mustCollection(t, s, ctx, "inbox")

	// The first upload creates a folder with an empty path that becomes the
	// parent of the normalized folder "reports", which later gets good files.
	commitUpload(t, s, ctx, c.ID, "urq_1", "/reports//2026", "a.txt")
	commitUpload(t, s, ctx, c.ID, "urq_2", "reports", "good.txt", "taken.txt")
	commitUpload(t, s, ctx, c.ID, "urq_3", "reports/", "taken.txt", "new.txt")
	commitUpload(t, s, ctx, c.ID, "urq_4", "x/../y", "z.txt")
	commitUpload(t, s, ctx, c.ID, "urq_5", "reports//good.txt", "deep.txt") // needs a file as a folder

	blobs := func() map[string]string { // blob → path
		nodes, err := s.ListCollectionNodes(ctx, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, n := range nodes {
			if n.Kind == KindFile {
				out[*n.BlobID] = n.Path
			}
		}
		return out
	}
	before := blobs()

	rep, err := s.RunPendingMaintenance(ctx, "private")
	if err != nil {
		t.Fatal(err)
	}
	after := blobs()
	for blob, want := range map[string]string{
		"blob-urq_1-a.txt":     "reports/2026/a.txt",
		"blob-urq_2-good.txt":  "reports/good.txt",
		"blob-urq_2-taken.txt": "reports/taken.txt",
		"blob-urq_3-taken.txt": "reports/taken-recovered-1.txt",
		"blob-urq_3-new.txt":   "reports/new.txt",
		"blob-urq_4-z.txt":     "x/y/z.txt",
		"blob-urq_5-deep.txt":  "reports/good.txt-recovered-1/deep.txt",
	} {
		if after[blob] != want {
			t.Errorf("%s is at %q, want %q", blob, after[blob], want)
		}
	}
	if len(after) != len(before) {
		t.Errorf("%d files after the repair, %d before", len(after), len(before))
	}
	if len(rep.MovedFiles) != 5 || rep.RepairedLinks != 4 {
		t.Errorf("report = %+v, want 5 files and 4 links", rep)
	}
	if !slices.Contains(rep.MovedFiles, MovedFile{Collection: "inbox", From: "reports//new.txt", To: "reports/new.txt"}) {
		t.Errorf("report lacks a move: %+v", rep.MovedFiles)
	}

	assertTreeConsistent(t, s, ctx, c.ID)
	urs, err := s.ListUploadRequests(ctx, &c.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ur := range urs {
		if !isNormalized(ur.TargetFolder) {
			t.Errorf("link %s still has folder %q", ur.RequestID, ur.TargetFolder)
		}
	}

	// One-time: a second start does nothing.
	if rep, err := s.RunPendingMaintenance(ctx, "private"); err != nil || len(rep.MovedFiles) != 0 || rep.RepairedLinks != 0 {
		t.Errorf("second run: %+v, %v", rep, err)
	}
}

// assertTreeConsistent checks that every node has a normalized path and hangs
// below the folder its path names.
func assertTreeConsistent(t *testing.T, s *Store, ctx context.Context, collID int64) {
	t.Helper()
	nodes, err := s.ListCollectionNodes(ctx, collID)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[int64]*Node{}
	for _, n := range nodes {
		byID[n.ID] = n
	}
	for _, n := range nodes {
		if !isNormalized(n.Path) || n.Name != path.Base(n.Path) {
			t.Errorf("node path %q, name %q", n.Path, n.Name)
		}
		want, got := "", ""
		if strings.Contains(n.Path, "/") {
			want = path.Dir(n.Path)
		}
		if n.ParentID != nil {
			got = byID[*n.ParentID].Path
		}
		if got != want {
			t.Errorf("%q hangs below %q, want %q", n.Path, got, want)
		}
	}
}
