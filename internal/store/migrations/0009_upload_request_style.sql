-- Migration 0009: upload page style (design/15 §4).
-- Forward-only; destructive changes get a new numbered migration.
--
-- An upload link chooses how its public upload page looks: 'modern' (the
-- original card layout, kept for existing links) or 'retro' (the terminal
-- look of the admin UI).

ALTER TABLE upload_requests ADD COLUMN style TEXT NOT NULL DEFAULT 'modern';
