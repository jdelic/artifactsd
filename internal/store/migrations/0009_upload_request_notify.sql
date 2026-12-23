-- Migration 0009: email notifications for upload links (artifactsd-7s2,
-- design/15 §12). Forward-only; destructive changes get a new numbered migration.
--
-- notify_emails is a comma-separated list of validated addresses that receive
-- an email when a submission through the link commits. '' = no notifications.
ALTER TABLE upload_requests ADD COLUMN notify_emails TEXT NOT NULL DEFAULT '';
