package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/jdelic/artifactsd/internal/paths"
)

// flagRepairNodePaths asks for repairNodePaths (migration 0010).
const flagRepairNodePaths = "repair_node_paths"

// MovedFile is a file repairNodePaths moved to a path that can be opened.
type MovedFile struct {
	Collection string
	From, To   string
}

// isNormalized reports whether p is a path the rest of the code can address.
func isNormalized(p string) bool {
	clean, err := paths.Clean(p)
	return err == nil && clean == p
}

// normalizePath turns any stored path into a normalized one: empty, "." and
// ".." segments are dropped, characters paths.Clean refuses become "_". It
// returns "" when nothing is left.
func normalizePath(p string) string {
	if isNormalized(p) {
		return p
	}
	var segs []string
	for _, seg := range strings.Split(p, "/") {
		if seg != "" && seg != "." && seg != ".." {
			segs = append(segs, strings.Map(func(r rune) rune {
				if r < 0x20 || r == 0x7f || r == '\\' {
					return '_'
				}
				return r
			}, seg))
		}
	}
	p = strings.Join(segs, "/")
	if p != "" && !isNormalized(p) {
		// All that is left to object to is a drive prefix ("C:").
		p = strings.Replace(p, ":", "_", 1)
	}
	return p
}

type nodeRef struct {
	id, collectionID int64
	parentID         sql.NullInt64
	path, kind       string
}

// repairNodePaths moves files stored under unnormalized paths to normalized
// ones, removes the folders left over, and normalizes the target folders of
// upload links. Existing files are never replaced: a moved file whose place is
// taken gets a suffix. It runs in tx, all or nothing.
func (s *Store) repairNodePaths(ctx context.Context, tx *sql.Tx) (moved []MovedFile, links int, err error) {
	nodes, err := listNodeRefs(ctx, tx)
	if err != nil {
		return nil, 0, err
	}
	badFolders := map[int64]bool{}
	for _, n := range nodes {
		if n.kind == KindFolder && !isNormalized(n.path) {
			badFolders[n.id] = true
		}
	}

	names := map[int64]string{}
	for _, n := range nodes {
		misplaced := n.parentID.Valid && badFolders[n.parentID.Int64]
		if badFolders[n.id] || isNormalized(n.path) && !misplaced {
			continue
		}
		// Normalized nodes can be children of a bad folder too: '/in/x' created
		// a folder with an empty path as the parent of 'in'. They only need the
		// right parent, so that deleting the bad folder does not cascade.
		to := n.path
		if !isNormalized(n.path) {
			if to, err = freePath(ctx, tx, &n); err != nil {
				return nil, 0, err
			}
		}
		if err := s.relocateNode(ctx, tx, &n, to); err != nil {
			return nil, 0, fmt.Errorf("moving %q to %q: %w", n.path, to, err)
		}
		if to == n.path {
			continue
		}
		if _, ok := names[n.collectionID]; !ok {
			var name string
			if err := tx.QueryRowContext(ctx, `SELECT name FROM collections WHERE id = ?`, n.collectionID).Scan(&name); err != nil {
				return nil, 0, err
			}
			names[n.collectionID] = name
		}
		moved = append(moved, MovedFile{Collection: names[n.collectionID], From: n.path, To: to})
	}

	// Only bad folders are left below bad folders now.
	for id := range badFolders {
		if _, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, id); err != nil {
			return nil, 0, err
		}
	}
	links, err = repairTargetFolders(ctx, tx)
	return moved, links, err
}

func listNodeRefs(ctx context.Context, q querier) ([]nodeRef, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, collection_id, parent_id, path, kind FROM nodes ORDER BY collection_id, path`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []nodeRef
	for rows.Next() {
		var n nodeRef
		if err := rows.Scan(&n.id, &n.collectionID, &n.parentID, &n.path, &n.kind); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// relocateNode sets n's path to the normalized path to, below the right parent.
func (s *Store) relocateNode(ctx context.Context, q querier, n *nodeRef, to string) error {
	parentID, err := s.ensureParentFolders(ctx, q, n.collectionID, to)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `UPDATE nodes SET path = ?, name = ?, parent_id = ? WHERE id = ?`,
		to, path.Base(to), parentID, n.id)
	return err
}

// freePath returns the normalized form of n's path, with a suffix added to
// each segment that would replace an existing file or need a file as a folder.
func freePath(ctx context.Context, q querier, n *nodeRef) (string, error) {
	to := normalizePath(n.path)
	if to == "" {
		to = "recovered"
	}
	segs := strings.Split(to, "/")
	prefix := ""
	for i, seg := range segs {
		last := i == len(segs)-1
		for try := 0; ; try++ {
			candidate := seg
			if try > 0 {
				ext := ""
				if last {
					ext = path.Ext(seg)
				}
				candidate = fmt.Sprintf("%s-recovered-%d%s", strings.TrimSuffix(seg, ext), try, ext)
			}
			p := path.Join(prefix, candidate)
			existing, err := getNode(ctx, q, n.collectionID, p)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return "", err
			}
			if existing == nil || !last && existing.Kind == KindFolder {
				prefix = p
				break
			}
		}
	}
	return prefix, nil
}

func repairTargetFolders(ctx context.Context, q querier) (int, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, target_folder FROM upload_requests WHERE target_folder != ''`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	fixes := map[int64]string{}
	for rows.Next() {
		var id int64
		var folder string
		if err := rows.Scan(&id, &folder); err != nil {
			return 0, err
		}
		if !isNormalized(folder) {
			fixes[id] = normalizePath(folder)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for id, folder := range fixes {
		if _, err := q.ExecContext(ctx, `UPDATE upload_requests SET target_folder = ? WHERE id = ?`, folder, id); err != nil {
			return 0, err
		}
	}
	return len(fixes), nil
}
