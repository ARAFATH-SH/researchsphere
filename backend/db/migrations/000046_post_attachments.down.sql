DROP TABLE link_previews;
DROP FUNCTION link_preview_deleted();
DROP TABLE post_report_attachment_downloads;
DROP TRIGGER posts_has_attachments ON posts;
DROP TABLE post_attachments;
DROP FUNCTION post_attachments_valid();
DROP FUNCTION post_attachment_deleted();
DROP TABLE post_uploads;

-- The posts that only the attachments kept valid lose their files' rows above; give them a
-- placeholder text so the old rule holds.
UPDATE posts SET body = '(attachments removed)' WHERE length(btrim(body)) = 0;
DROP INDEX posts_preview_url_idx;
ALTER TABLE posts
    DROP CONSTRAINT posts_id_author_key,
    DROP CONSTRAINT posts_body_check,
    ADD CONSTRAINT posts_body_check CHECK (length(btrim(body)) >= 1 AND length(btrim(body)) <= 5000),
    DROP COLUMN preview_url,
    DROP COLUMN has_attachments;

DELETE FROM stored_files WHERE purpose IN ('post_attachment', 'post_display', 'link_preview');
ALTER TABLE stored_files
    DROP CONSTRAINT stored_files_id_purpose_key,
    DROP CONSTRAINT stored_files_derived_image,
    DROP CONSTRAINT stored_files_post_attachment_size,
    DROP CONSTRAINT stored_files_scanned,
    ADD CONSTRAINT stored_files_scanned CHECK ((scan_status = 'pending') = (scanned_at IS NULL)
                                               OR purpose NOT IN ('attachment', 'figure')),
    DROP CONSTRAINT stored_files_one_owner,
    ADD CONSTRAINT stored_files_one_owner CHECK ((owner_user_id IS NULL) <> (project_id IS NULL)),
    DROP CONSTRAINT stored_files_purpose_check,
    ADD CONSTRAINT stored_files_purpose_check
        CHECK (purpose IN ('photo', 'cover', 'figure', 'pdf', 'attachment'));
