-- Post attachments and link previews (FR-8.7, FR-8.8; slice 27, chunk 27.1b).
-- docs/decisions.md, 2026-12-03.
--
-- An attachment is uploaded first, straight to the bucket with a presigned POST (post_uploads,
-- like project_figure_uploads of 000036), confirmed by the API into a stored file and a
-- post_attachments row, and attached to a post later; an unattached one expires after 24
-- hours. An image also gets a display copy (purpose post_display) made by the API from the
-- checked image. Nobody downloads a file before its malware scan says clean.

-- ---------------------------------------------------------------------------
-- stored_files: three purposes. post_attachment is the uploaded file (the setting's limit,
-- 10 MB for an image and 20 MB for a file by default; 100 MiB is the hard ceiling).
-- post_display and link_preview are images the API itself encoded from checked input, so they
-- are stored clean, like the compiled PDF (000040). A link preview image belongs to no user:
-- several users' posts may show it.
-- ---------------------------------------------------------------------------
ALTER TABLE stored_files
    DROP CONSTRAINT stored_files_purpose_check,
    ADD CONSTRAINT stored_files_purpose_check
        CHECK (purpose IN ('photo', 'cover', 'figure', 'pdf', 'attachment', 'post_attachment', 'post_display', 'link_preview')),
    DROP CONSTRAINT stored_files_one_owner,
    ADD CONSTRAINT stored_files_one_owner CHECK (
        CASE WHEN purpose = 'link_preview' THEN owner_user_id IS NULL AND project_id IS NULL
             ELSE (owner_user_id IS NULL) <> (project_id IS NULL) END),
    DROP CONSTRAINT stored_files_scanned,
    ADD CONSTRAINT stored_files_scanned CHECK ((scan_status = 'pending') = (scanned_at IS NULL)
                                               OR purpose NOT IN ('attachment', 'figure', 'post_attachment')),
    ADD CONSTRAINT stored_files_post_attachment_size CHECK (purpose <> 'post_attachment' OR size_bytes <= 104857600),
    ADD CONSTRAINT stored_files_derived_image CHECK (purpose NOT IN ('post_display', 'link_preview')
        OR (scan_status = 'clean' AND size_bytes <= 10485760 AND content_type IN ('image/jpeg', 'image/png'))),
    -- The worker's claim: link preview images no row uses any more.
    ADD CONSTRAINT stored_files_id_purpose_key UNIQUE (id, purpose);

-- ---------------------------------------------------------------------------
-- posts: a post may carry attachments instead of text (FR-8.7), and keeps the first web link
-- of its text for the preview card (FR-8.8). The flag is checked against the attachments at
-- commit by the trigger below.
-- ---------------------------------------------------------------------------
ALTER TABLE posts
    ADD COLUMN has_attachments boolean NOT NULL DEFAULT false,
    ADD COLUMN preview_url text
        CONSTRAINT posts_preview_url_check CHECK (char_length(preview_url) BETWEEN 10 AND 2048
                                                   AND preview_url ~ '^https?://[^[:space:][:cntrl:]]+$'),
    DROP CONSTRAINT posts_body_check,
    ADD CONSTRAINT posts_body_check
        CHECK (char_length(body) <= 5000 AND (length(btrim(body)) >= 1 OR (has_attachments AND body = ''))),
    -- An attachment belongs to its post's author (post_attachments_post_fk).
    ADD CONSTRAINT posts_id_author_key UNIQUE (id, author_id);
CREATE INDEX posts_preview_url_idx ON posts (preview_url)
    WHERE preview_url IS NOT NULL AND removed_at IS NULL AND deleted_at IS NULL;

-- ---------------------------------------------------------------------------
-- post_uploads: an upload the browser sends straight to the bucket, until the API confirms
-- it. Every deletion, also by cascade, queues its object (000007's function).
-- ---------------------------------------------------------------------------
CREATE TABLE post_uploads (
    id         uuid PRIMARY KEY DEFAULT uuid_v7(),
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    object_key text NOT NULL CONSTRAINT post_uploads_object_key_key UNIQUE
               CONSTRAINT post_uploads_object_key_check
               CHECK (object_key ~ '^posts/uploads/[0-9a-f-]{36}/[0-9a-f-]{36}$'),
    kind       text NOT NULL CONSTRAINT post_uploads_kind_check CHECK (kind IN ('image', 'file')),
    -- The usecase is stricter (sanitized, no path, no quotes).
    name       text NOT NULL CONSTRAINT post_uploads_name_check CHECK (
                   char_length(name) BETWEEN 1 AND 200 AND name !~ '[[:cntrl:]]' AND position('/' IN name) = 0),
    -- The size the presigned POST allows, exactly.
    size_bytes bigint NOT NULL CONSTRAINT post_uploads_size_check CHECK (size_bytes BETWEEN 1 AND 104857600),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    CONSTRAINT post_uploads_expiry CHECK (expires_at > created_at)
);
CREATE INDEX post_uploads_user_idx ON post_uploads (user_id, created_at);
CREATE INDEX post_uploads_expires_idx ON post_uploads (expires_at);
CREATE TRIGGER post_uploads_queue_deletion AFTER DELETE ON post_uploads
    FOR EACH ROW EXECUTE FUNCTION queue_stored_file_deletion();

-- ---------------------------------------------------------------------------
-- post_attachments: one row per confirmed attachment, keyed by its stored file, which belongs
-- to the uploader. post_id is empty until the attachment is attached, then never changes; a
-- post has at most 4 images or exactly 1 file, never both, in position order.
-- ---------------------------------------------------------------------------
CREATE TABLE post_attachments (
    file_id         uuid        PRIMARY KEY,
    uploader_id     uuid        NOT NULL,
    display_file_id uuid        CONSTRAINT post_attachments_display_key UNIQUE,
    post_id         uuid,
    position        smallint,
    kind            text        NOT NULL CONSTRAINT post_attachments_kind_check CHECK (kind IN ('image', 'file')),
    name            text        NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    expires_at      timestamptz NOT NULL,
    CONSTRAINT post_attachments_file_fk FOREIGN KEY (file_id, uploader_id)
        REFERENCES stored_files (id, owner_user_id) ON DELETE CASCADE,
    CONSTRAINT post_attachments_display_fk FOREIGN KEY (display_file_id, uploader_id)
        REFERENCES stored_files (id, owner_user_id) ON DELETE SET NULL (display_file_id),
    CONSTRAINT post_attachments_post_fk FOREIGN KEY (post_id, uploader_id)
        REFERENCES posts (id, author_id) ON DELETE CASCADE,
    CONSTRAINT post_attachments_attached CHECK ((post_id IS NULL) = (position IS NULL)),
    CONSTRAINT post_attachments_position CHECK (position BETWEEN 0 AND 3),
    CONSTRAINT post_attachments_display_image CHECK (kind = 'image' OR display_file_id IS NULL),
    CONSTRAINT post_attachments_name CHECK (
        char_length(name) BETWEEN 1 AND 200 AND name !~ '[[:cntrl:]]' AND position('/' IN name) = 0),
    CONSTRAINT post_attachments_expiry CHECK (expires_at > created_at),
    CONSTRAINT post_attachments_post_position_uq UNIQUE (post_id, position) DEFERRABLE INITIALLY DEFERRED
);
CREATE INDEX post_attachments_post_idx ON post_attachments (post_id, position) WHERE post_id IS NOT NULL;
CREATE INDEX post_attachments_unused_idx ON post_attachments (expires_at) WHERE post_id IS NULL;
CREATE INDEX post_attachments_uploader_idx ON post_attachments (uploader_id);

-- A row that goes (detached by an edit, its post deleted, the sweep, a deleted account) takes
-- its stored files with it; their trigger (000007) queues the objects.
CREATE FUNCTION post_attachment_deleted() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM stored_files WHERE id IN (OLD.file_id, OLD.display_file_id);
    RETURN NULL;
END;
$$;
CREATE TRIGGER post_attachments_delete_files
    AFTER DELETE ON post_attachments
    FOR EACH ROW EXECUTE FUNCTION post_attachment_deleted();

-- At commit, every live post touched holds at most 4 images or exactly 1 file, never both, and
-- its has_attachments says whether it has any.
CREATE FUNCTION post_attachments_valid() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    pid    uuid;
    images integer;
    files  integer;
    flag   boolean;
BEGIN
    IF TG_TABLE_NAME = 'posts' THEN
        pid := NEW.id;
    ELSIF TG_OP = 'DELETE' THEN
        pid := OLD.post_id;
    ELSE
        pid := COALESCE(NEW.post_id, OLD.post_id);
    END IF;
    IF pid IS NULL THEN
        RETURN NULL;
    END IF;
    SELECT p.has_attachments INTO flag FROM posts p WHERE p.id = pid AND p.deleted_at IS NULL;
    IF NOT FOUND THEN
        RETURN NULL; -- gone, or deleted by its author
    END IF;
    SELECT count(*) FILTER (WHERE kind = 'image'), count(*) FILTER (WHERE kind = 'file')
    INTO images, files FROM post_attachments WHERE post_id = pid;
    IF images > 4 OR files > 1 OR (images > 0 AND files > 0) THEN
        RAISE EXCEPTION 'post % may have at most 4 images or 1 file', pid
            USING ERRCODE = 'check_violation', CONSTRAINT = 'post_attachments_per_post';
    END IF;
    IF flag <> (images + files > 0) THEN
        RAISE EXCEPTION 'post % has_attachments does not match its attachments', pid
            USING ERRCODE = 'check_violation', CONSTRAINT = 'posts_has_attachments';
    END IF;
    RETURN NULL;
END;
$$;
CREATE CONSTRAINT TRIGGER post_attachments_per_post
    AFTER INSERT OR UPDATE OR DELETE ON post_attachments
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION post_attachments_valid();
CREATE CONSTRAINT TRIGGER posts_has_attachments
    AFTER INSERT OR UPDATE OF has_attachments, deleted_at ON posts
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION post_attachments_valid();

-- ---------------------------------------------------------------------------
-- post_report_attachment_downloads: one row for every administrator's download of a post's
-- attachment through a report. Like message_report_attachment_downloads (000024), no foreign
-- key on report and file: the record outlives both.
-- ---------------------------------------------------------------------------
CREATE TABLE post_report_attachment_downloads (
    id            uuid        PRIMARY KEY DEFAULT uuid_v7(),
    report_id     uuid        NOT NULL,
    file_id       uuid        NOT NULL,
    admin_id      uuid        REFERENCES users (id) ON DELETE SET NULL,
    downloaded_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX post_report_attachment_downloads_report_idx
    ON post_report_attachment_downloads (report_id, downloaded_at DESC);
CREATE INDEX post_report_attachment_downloads_admin_idx
    ON post_report_attachment_downloads (admin_id);

-- ---------------------------------------------------------------------------
-- link_previews: the preview card of a web address (FR-8.8), fetched by the API's worker and
-- shared by every post with that address. A row is pending until fetched, then ready (with a
-- title) or failed (with nothing). It is fetched again when a post names it 24 hours after the
-- last fetch; until then a refresh keeps showing the old card. Text is plain (NFR-8.2).
-- ---------------------------------------------------------------------------
CREATE TABLE link_previews (
    id            uuid        PRIMARY KEY DEFAULT uuid_v7(),
    url           text        NOT NULL CONSTRAINT link_previews_url_key UNIQUE
                              CONSTRAINT link_previews_url_check CHECK (char_length(url) BETWEEN 10 AND 2048
                                                                        AND url ~ '^https?://[^[:space:][:cntrl:]]+$'),
    status        text        NOT NULL DEFAULT 'pending'
                              CONSTRAINT link_previews_status_check CHECK (status IN ('pending', 'ready', 'failed')),
    title         text        CONSTRAINT link_previews_title_check
                              CHECK (char_length(title) BETWEEN 1 AND 300 AND title !~ '[[:cntrl:]]'),
    site_name     text        CONSTRAINT link_previews_site_name_check
                              CHECK (char_length(site_name) BETWEEN 1 AND 100 AND site_name !~ '[[:cntrl:]]'),
    description   text        CONSTRAINT link_previews_description_check
                              CHECK (char_length(description) BETWEEN 1 AND 500 AND description !~ '[[:cntrl:]]'),
    image_file_id uuid        CONSTRAINT link_previews_image_key UNIQUE,
    image_purpose text        NOT NULL DEFAULT 'link_preview' CONSTRAINT link_previews_image_purpose CHECK (image_purpose = 'link_preview'),
    fetched_at    timestamptz,
    lease_until   timestamptz,
    lease_token   uuid,
    created_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT link_previews_image_fk FOREIGN KEY (image_file_id, image_purpose)
        REFERENCES stored_files (id, purpose) ON DELETE SET NULL (image_file_id),
    CONSTRAINT link_previews_lease_pair CHECK ((lease_until IS NULL) = (lease_token IS NULL)),
    CONSTRAINT link_previews_ready CHECK (status <> 'ready' OR (title IS NOT NULL AND fetched_at IS NOT NULL)),
    CONSTRAINT link_previews_failed CHECK (status <> 'failed' OR (
        title IS NULL AND site_name IS NULL AND description IS NULL AND image_file_id IS NULL AND fetched_at IS NOT NULL)),
    CONSTRAINT link_previews_card CHECK (title IS NOT NULL OR (site_name IS NULL AND description IS NULL AND image_file_id IS NULL))
);
CREATE INDEX link_previews_pending_idx ON link_previews (created_at) WHERE status = 'pending';
CREATE INDEX link_previews_fetched_idx ON link_previews (fetched_at);

-- A preview that goes takes its image with it.
CREATE FUNCTION link_preview_deleted() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.image_file_id IS NOT NULL THEN
        DELETE FROM stored_files WHERE id = OLD.image_file_id;
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER link_previews_delete_image
    AFTER DELETE ON link_previews
    FOR EACH ROW EXECUTE FUNCTION link_preview_deleted();
