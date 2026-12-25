-- Migration 0010: repair unnormalized paths (artifactsd-aur).
-- Forward-only; destructive changes get a new numbered migration.
--
-- Upload links created in the admin UI stored their target folder as typed, so
-- uploads could land under paths like 'in//x.txt' that no URL can open. The
-- path rules live in Go; this flag asks the server to repair such rows once at
-- startup.
INSERT INTO maintenance_flags (name, created_at)
VALUES ('repair_node_paths', strftime('%Y-%m-%dT%H:%M:%SZ', 'now'));
