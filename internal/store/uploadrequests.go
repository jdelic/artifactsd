package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const uploadRequestCols = `id, request_id, collection_id, target_folder, label, description,
	file_metadata, allow_uploader_access, single_use, use_submission_folders,
	max_files, max_file_size, files_uploaded, status, created_at, expires_at, revoked_at, last_used_at,
	allow_overwrite, notify_emails, style`

func scanUploadRequest(row interface{ Scan(...any) error }) (*UploadRequest, error) {
	var (
		ur          UploadRequest
		label       sql.NullString
		description sql.NullString
		meta        string
		maxFiles    sql.NullInt64
		maxFileSize sql.NullInt64
		created     string
		expires     sql.NullString
		revoked     sql.NullString
		lastUsed    sql.NullString
		notify      string
	)
	if err := row.Scan(
		&ur.ID, &ur.RequestID, &ur.CollectionID, &ur.TargetFolder,
		&label, &description, &meta,
		&ur.AllowUploaderAccess, &ur.SingleUse, &ur.UseSubmissionFolders,
		&maxFiles, &maxFileSize, &ur.FilesUploaded,
		&ur.Status, &created, &expires, &revoked, &lastUsed,
		&ur.AllowOverwrite, &notify, &ur.Style,
	); err != nil {
		return nil, err
	}
	ur.NotifyEmails = splitEmails(notify)
	ur.FileMetadata = []byte(meta)
	if label.Valid {
		ur.Label = &label.String
	}
	if description.Valid {
		ur.Description = &description.String
	}
	if maxFiles.Valid {
		ur.MaxFiles = &maxFiles.Int64
	}
	if maxFileSize.Valid {
		ur.MaxFileSize = &maxFileSize.Int64
	}
	var err error
	if ur.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	if ur.ExpiresAt, err = parseTimePtr(expires); err != nil {
		return nil, err
	}
	if ur.RevokedAt, err = parseTimePtr(revoked); err != nil {
		return nil, err
	}
	if ur.LastUsedAt, err = parseTimePtr(lastUsed); err != nil {
		return nil, err
	}
	return &ur, nil
}

// CreateUploadRequest inserts a new upload request link.
func (s *Store) CreateUploadRequest(ctx context.Context, ur *UploadRequest) error {
	ur.CreatedAt = s.now()
	if ur.Status == "" {
		ur.Status = UploadRequestActive
	}
	if ur.Style == "" {
		ur.Style = UploadPageModern
	}
	res, err := s.db.sql.ExecContext(
		ctx,
		`INSERT INTO upload_requests
			(request_id, collection_id, target_folder, label, description, file_metadata,
			 allow_uploader_access, single_use, use_submission_folders,
			 max_files, max_file_size, files_uploaded, status, created_at, expires_at,
			 allow_overwrite, notify_emails, style)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?)`,
		ur.RequestID, ur.CollectionID, ur.TargetFolder,
		ur.Label, ur.Description, defaultJSON(ur.FileMetadata),
		boolToInt(ur.AllowUploaderAccess), boolToInt(ur.SingleUse), boolToInt(ur.UseSubmissionFolders),
		ur.MaxFiles, ur.MaxFileSize,
		ur.Status, fmtTime(ur.CreatedAt), fmtTimePtr(ur.ExpiresAt),
		boolToInt(ur.AllowOverwrite), strings.Join(ur.NotifyEmails, ","), ur.Style,
	)
	if err != nil {
		return err
	}
	ur.ID, err = res.LastInsertId()
	return err
}

// GetUploadRequest returns an upload request by its public request_id.
func (s *Store) GetUploadRequest(ctx context.Context, requestID string) (*UploadRequest, error) {
	row := s.db.sql.QueryRowContext(ctx,
		`SELECT `+uploadRequestCols+` FROM upload_requests WHERE request_id = ?`, requestID)
	ur, err := scanUploadRequest(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return ur, err
}

// GetUploadRequestByID returns an upload request by its internal primary key.
func (s *Store) GetUploadRequestByID(ctx context.Context, id int64) (*UploadRequest, error) {
	row := s.db.sql.QueryRowContext(ctx,
		`SELECT `+uploadRequestCols+` FROM upload_requests WHERE id = ?`, id)
	ur, err := scanUploadRequest(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return ur, err
}

// ListUploadRequests returns all upload requests ordered by creation time (newest
// first). A non-nil collectionID filters to one collection.
func (s *Store) ListUploadRequests(ctx context.Context, collectionID *int64) ([]*UploadRequest, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if collectionID != nil {
		rows, err = s.db.sql.QueryContext(ctx,
			`SELECT `+uploadRequestCols+` FROM upload_requests WHERE collection_id = ? ORDER BY created_at DESC`,
			*collectionID)
	} else {
		rows, err = s.db.sql.QueryContext(ctx,
			`SELECT `+uploadRequestCols+` FROM upload_requests ORDER BY created_at DESC`)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []*UploadRequest
	for rows.Next() {
		ur, err := scanUploadRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ur)
	}
	return out, rows.Err()
}

// UpdateUploadRequest saves the settings of an upload request: collection,
// target folder, label, description, page style, file metadata, behavior
// toggles, limits and expiry. It never writes status, revoked_at or files_uploaded, so an edit
// cannot reopen a link that a concurrent upload closed (single_use) or that was
// revoked; use CloseUploadRequest to change the status. Files already uploaded
// stay where they are and keep the metadata they were stored with:
// file_metadata is copied onto each file at upload time.
func (s *Store) UpdateUploadRequest(ctx context.Context, ur *UploadRequest) error {
	res, err := s.db.sql.ExecContext(
		ctx,
		`UPDATE upload_requests
		 SET collection_id = ?, target_folder = ?, label = ?, description = ?, file_metadata = ?,
		     allow_uploader_access = ?, single_use = ?, use_submission_folders = ?,
		     allow_overwrite = ?, max_files = ?, max_file_size = ?, expires_at = ?,
		     notify_emails = ?, style = ?
		 WHERE request_id = ?`,
		ur.CollectionID, ur.TargetFolder, ur.Label, ur.Description, defaultJSON(ur.FileMetadata),
		boolToInt(ur.AllowUploaderAccess), boolToInt(ur.SingleUse), boolToInt(ur.UseSubmissionFolders),
		boolToInt(ur.AllowOverwrite), ur.MaxFiles, ur.MaxFileSize, fmtTimePtr(ur.ExpiresAt),
		strings.Join(ur.NotifyEmails, ","), ur.Style,
		ur.RequestID,
	)
	if err != nil {
		return err
	}
	return requireOne(res)
}

// CloseUploadRequest sets status to closed/revoked and records revoked_at.
// Closing transitions only from active; revoking (the stronger state) also
// escalates an already-closed request.
func (s *Store) CloseUploadRequest(ctx context.Context, requestID, status string, at time.Time) error {
	res, err := s.db.sql.ExecContext(ctx,
		`UPDATE upload_requests SET status = ?, revoked_at = ?
		 WHERE request_id = ? AND status IN (?, ?) AND status != ?`,
		status, fmtTime(at), requestID, UploadRequestActive, UploadRequestClosed, status)
	if err != nil {
		return err
	}
	return requireOne(res)
}

// CommitUploadRequestFiles links the files received through an upload link
// and records the submission, all in ONE transaction (artifactsd-m9e.2):
//
//  1. re-reads the request row: it must still be active (else
//     ErrUploadRequestNotActive) and the files must fit max_files (else
//     ErrUploadRequestQuotaExceeded);
//  2. checks each target path (artifactsd-m9e.1): a path that already holds a
//     node is refused with a *FileExistsError unless the link allows overwrite
//     AND the existing node is a file this same link wrote. Replacements do not
//     count toward max_files;
//  3. materializes each file's parent folders and upserts the file node with
//     UploadRequestID set to the link, recomputing its denormalized columns;
//  4. inserts the submission row (FileCount counts new files only; TotalBytes
//     all bytes received)
//     and bumps files_uploaded, closing the request when singleUse is set.
//
// Any error rolls back everything, so no file of a rejected submission becomes
// visible. Blobs already stored for the files stay unreferenced and are
// collected by the janitor. Each file's ParentID and ID are set on success.
func (s *Store) CommitUploadRequestFiles(
	ctx context.Context,
	sub *UploadRequestSubmission,
	files []*Node,
	singleUse bool,
	now time.Time,
) error {
	tx, err := s.db.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Re-read status inside the transaction: this is the authoritative check.
	var status string
	var filesUploaded int64
	var maxFiles sql.NullInt64
	var allowOverwrite bool
	var expiresAt sql.NullString
	if err := tx.QueryRowContext(
		ctx,
		`SELECT status, files_uploaded, max_files, allow_overwrite, expires_at FROM upload_requests WHERE id = ?`,
		sub.UploadRequestID,
	).Scan(&status, &filesUploaded, &maxFiles, &allowOverwrite, &expiresAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if status != UploadRequestActive {
		return ErrUploadRequestNotActive
	}
	// Expiry is re-checked here too: the link may have expired (or had its
	// expiry moved) while the body was being received (artifactsd-7tl.3).
	exp, err := parseTimePtr(expiresAt)
	if err != nil {
		return err
	}
	if exp != nil && !now.Before(*exp) {
		return ErrUploadRequestNotActive
	}

	sub.FileCount = 0
	sub.TotalBytes = 0
	for _, f := range files {
		if f.Size != nil {
			sub.TotalBytes += *f.Size
		}
		existing, err := getNode(ctx, tx, f.CollectionID, f.Path)
		switch {
		case errors.Is(err, ErrNotFound):
			sub.FileCount++
		case err != nil:
			return err
		case allowOverwrite && existing.Kind == KindFile &&
			existing.UploadRequestID != nil && *existing.UploadRequestID == sub.UploadRequestID:
			// Replacing this link's own file: allowed, not counted.
		default:
			return &FileExistsError{Path: f.Path}
		}
		id := sub.UploadRequestID
		f.UploadRequestID = &id
	}
	if maxFiles.Valid && maxFiles.Int64 > 0 && filesUploaded+sub.FileCount > maxFiles.Int64 {
		return ErrUploadRequestQuotaExceeded
	}

	for _, f := range files {
		parentID, err := s.ensureParentFolders(ctx, tx, f.CollectionID, f.Path)
		if err != nil {
			return err
		}
		f.ParentID = parentID
		if err := s.upsertNode(ctx, tx, f); err != nil {
			return err
		}
		if err := s.recomputeNodeDenormalized(ctx, tx, f.ID); err != nil {
			return err
		}
	}

	sub.CreatedAt = now
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO upload_request_submissions
			(upload_request_id, submission_id, file_count, total_bytes, client_ip, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		sub.UploadRequestID, sub.SubmissionID, sub.FileCount, sub.TotalBytes,
		sub.ClientIP, fmtTime(sub.CreatedAt),
	); err != nil {
		return err
	}

	newStatus := UploadRequestActive
	if singleUse {
		newStatus = UploadRequestClosed
	}
	if _, err := tx.ExecContext(
		ctx,
		`UPDATE upload_requests
		 SET files_uploaded = files_uploaded + ?, last_used_at = ?, status = ?
		 WHERE id = ?`,
		sub.FileCount, fmtTime(now), newStatus, sub.UploadRequestID,
	); err != nil {
		return err
	}

	return tx.Commit()
}

// ListUploadRequestSubmissions returns submissions for one request, newest first.
func (s *Store) ListUploadRequestSubmissions(ctx context.Context, uploadRequestID int64) ([]*UploadRequestSubmission, error) {
	rows, err := s.db.sql.QueryContext(ctx,
		`SELECT id, upload_request_id, submission_id, file_count, total_bytes, client_ip, created_at
		 FROM upload_request_submissions WHERE upload_request_id = ? ORDER BY created_at DESC`,
		uploadRequestID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []*UploadRequestSubmission
	for rows.Next() {
		var sub UploadRequestSubmission
		var clientIP sql.NullString
		var created string
		if err := rows.Scan(
			&sub.ID, &sub.UploadRequestID, &sub.SubmissionID,
			&sub.FileCount, &sub.TotalBytes, &clientIP, &created,
		); err != nil {
			return nil, err
		}
		if clientIP.Valid {
			sub.ClientIP = &clientIP.String
		}
		if sub.CreatedAt, err = parseTime(created); err != nil {
			return nil, err
		}
		out = append(out, &sub)
	}
	return out, rows.Err()
}

// ListExpiredUploadRequests returns active upload requests whose expires_at has
// passed, up to limit (for the janitor to mark expired).
func (s *Store) ListExpiredUploadRequests(ctx context.Context, now time.Time, limit int) ([]*UploadRequest, error) {
	rows, err := s.db.sql.QueryContext(ctx,
		`SELECT `+uploadRequestCols+` FROM upload_requests
		 WHERE status = ? AND expires_at IS NOT NULL AND expires_at <= ? ORDER BY expires_at LIMIT ?`,
		UploadRequestActive, fmtTime(now), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []*UploadRequest
	for rows.Next() {
		ur, err := scanUploadRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ur)
	}
	return out, rows.Err()
}

// SetUploadRequestStatus sets an upload request's status (e.g. expired).
func (s *Store) SetUploadRequestStatus(ctx context.Context, requestID, status string) error {
	res, err := s.db.sql.ExecContext(ctx,
		`UPDATE upload_requests SET status = ? WHERE request_id = ?`, status, requestID)
	if err != nil {
		return err
	}
	return requireOne(res)
}

// boolToInt converts a bool to 0/1 for SQLite BOOLEAN columns.
func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Sentinel errors for upload-request operations.
var (
	ErrUploadRequestNotActive     = errors.New("store: upload request is not active")
	ErrUploadRequestQuotaExceeded = errors.New("store: upload request max_files quota exceeded")
	// ErrUploadRequestFileExists is matched (errors.Is) by *FileExistsError.
	ErrUploadRequestFileExists = errors.New("store: a node already exists at the upload target")
)

// FileExistsError reports an upload-link target path that already holds a
// node the link may not replace (artifactsd-m9e.1).
type FileExistsError struct{ Path string }

func (e *FileExistsError) Error() string {
	return ErrUploadRequestFileExists.Error() + ": " + e.Path
}

// Is makes errors.Is(err, ErrUploadRequestFileExists) match.
func (e *FileExistsError) Is(target error) bool { return target == ErrUploadRequestFileExists }

// splitEmails parses the stored comma-separated notify_emails column; the
// addresses were validated before they were stored.
func splitEmails(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}
