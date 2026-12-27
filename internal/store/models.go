package store

import (
	"encoding/json"
	"time"
)

// Node kinds.
const (
	KindFile   = "file"
	KindFolder = "folder"
)

// Upload session statuses.
const (
	UploadPending   = "pending"
	UploadCompleted = "completed"
	UploadAborted   = "aborted"
	UploadExpired   = "expired"
)

// Collection is a top-level published namespace (design/02 §1).
type Collection struct {
	ID         int64
	Name       string
	Metadata   json.RawMessage
	CreatedAt  time.Time
	UpdatedAt  time.Time
	Visibility string     // denormalized effective visibility
	ExpiresAt  *time.Time // denormalized effective expiry
	// LastAccessAt is when anything in the collection was last served (or its
	// idle-expiry rule last changed); nil = never. Feeds delete_after_last_access.
	LastAccessAt *time.Time
}

// Node is a file or folder within a collection.
type Node struct {
	ID           int64
	CollectionID int64
	ParentID     *int64
	Path         string
	Name         string
	Kind         string
	// File-only fields (nil for folders):
	BlobID      *string
	Size        *int64
	ContentType *string
	Checksum    *string

	Metadata     json.RawMessage
	CreatedAt    time.Time
	UpdatedAt    time.Time
	LastAccessAt *time.Time
	// Denormalized (nil visibility = inherit):
	Visibility *string
	ExpiresAt  *time.Time
	// UploadRequestID is the upload link that wrote this file, or nil when any
	// other writer did (artifactsd-m9e.1). A link with allow_overwrite may only
	// replace files carrying its own id.
	UploadRequestID *int64
	// ContentTrusted is true when an admin-scoped principal wrote the file's
	// bytes. Only trusted content may be served without the CSP sandbox
	// (artifactsd-7tl.2). Fresh nodes default to untrusted; a metadata-only
	// update round-trips the loaded value.
	ContentTrusted bool
}

// Share is an unguessable-URL grant to a collection subtree (design/02 §2).
type Share struct {
	ID           int64
	ShareID      string
	CollectionID int64
	TargetPath   string
	TargetKind   string
	Metadata     json.RawMessage
	CreatedAt    time.Time
	ExpiresAt    *time.Time
	RevokedAt    *time.Time
	LastAccessAt *time.Time
}

// UploadSession tracks an in-progress direct/large upload.
type UploadSession struct {
	ID           int64
	UploadID     string
	CollectionID int64
	TargetPath   string
	Metadata     json.RawMessage
	// MetadataSupplied is false when the session was begun without a metadata
	// document: committing it over an existing file then keeps that file's
	// metadata (and content type) instead of replacing it (artifactsd-m9e.3).
	MetadataSupplied bool
	// ContentTrusted is true when an admin-scoped principal began the session;
	// the committed file inherits it (artifactsd-7tl.2).
	ContentTrusted bool
	ContentType    *string
	Status         string
	TempBlobID     *string
	CreatedAt      time.Time
	ExpiresAt      time.Time
	CompletedAt    *time.Time
}

// APIToken is a management/admin credential; only the hash is stored.
type APIToken struct {
	ID          int64
	Name        string
	TokenHash   string
	TokenPrefix string
	Scopes      json.RawMessage
	CreatedAt   time.Time
	LastUsedAt  *time.Time
	ExpiresAt   *time.Time
	RevokedAt   *time.Time
	// Restricted tokens reach only the collections in their grants (design/16).
	Restricted bool
}

// TokenGrant gives a restricted API token the listed scopes on one
// collection (design/16 §2). CollectionName, TokenName and TokenRevoked are
// filled on reads.
type TokenGrant struct {
	TokenID        int64
	CollectionID   int64
	CollectionName string
	TokenName      string
	TokenRevoked   bool
	Scopes         json.RawMessage
	CreatedAt      time.Time
}

// Upload request statuses (design/15 §3).
const (
	UploadRequestActive  = "active"
	UploadRequestClosed  = "closed"
	UploadRequestRevoked = "revoked"
	UploadRequestExpired = "expired"
)

// Upload page styles (design/15 §4).
const (
	UploadPageModern = "modern" // the original card layout; the default
	UploadPageRetro  = "retro"  // the terminal look of the admin UI
)

// ValidUploadPageStyle reports whether s is a known upload page style.
func ValidUploadPageStyle(s string) bool {
	return s == UploadPageModern || s == UploadPageRetro
}

// UploadRequest is a shareable capability link that allows third-party file
// uploads to a designated collection/folder (design/15).
type UploadRequest struct {
	ID                   int64
	RequestID            string
	CollectionID         int64
	TargetFolder         string
	Label                *string
	Description          *string
	FileMetadata         json.RawMessage
	AllowUploaderAccess  bool
	SingleUse            bool
	UseSubmissionFolders bool
	// AllowOverwrite lets the link replace files it uploaded itself (never
	// files from any other writer). Default false (artifactsd-m9e.1).
	AllowOverwrite bool
	// NotifyEmails receive an email for every committed submission
	// (design/15 §12). Empty = no notifications.
	NotifyEmails []string
	MaxFiles     *int64
	MaxFileSize  *int64
	// Style is how the public upload page looks: UploadPageModern or
	// UploadPageRetro. Empty means modern on create.
	Style         string
	FilesUploaded int64
	Status        string
	CreatedAt     time.Time
	ExpiresAt     *time.Time
	RevokedAt     *time.Time
	LastUsedAt    *time.Time
}

// IsActive reports whether the request can accept new uploads.
func (r *UploadRequest) IsActive(now time.Time) bool {
	if r.Status != UploadRequestActive {
		return false
	}
	if r.ExpiresAt != nil && !now.Before(*r.ExpiresAt) {
		return false
	}
	return true
}

// UploadRequestSubmission tracks one upload event (one POST with ≥1 file) to a
// request link. Used for admin analytics and for finding which files belong to
// which submission when use_submission_folders=true.
type UploadRequestSubmission struct {
	ID              int64
	UploadRequestID int64
	SubmissionID    string
	FileCount       int64
	TotalBytes      int64
	ClientIP        *string
	CreatedAt       time.Time
}

// AuditLog is an admin/deletion action record (SPEC §11/§17).
type AuditLog struct {
	ID        int64
	Timestamp time.Time
	Actor     *string
	Action    string
	Target    *string
	Details   json.RawMessage
	RequestID *string
}
