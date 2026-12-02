-- The feed (FR-8.1 to FR-8.6), its moderation (FR-15.2) and post embeddings (AI-1.3, AI-5.3);
-- slice 27, chunk 27.1. posts, post_likes and post_comments exist since 000001; this adds what
-- the rules of docs/decisions.md (2026-12-02) need.

-- ---------------------------------------------------------------------------
-- Posts and comments
-- ---------------------------------------------------------------------------

-- New posts and comments get time-ordered IDs, like messages and projects. edited_at marks an
-- edited post (FR-8.5); deleted_at is the author's soft delete; removed_by is the administrator
-- who removed it (FR-15.2), cleared when that account is deleted. A removal reason is 10 to
-- 1,000 characters, as every moderation reason.
ALTER TABLE posts
    ALTER COLUMN id SET DEFAULT uuid_v7(),
    ADD COLUMN edited_at  timestamptz,
    ADD COLUMN deleted_at timestamptz,
    ADD COLUMN removed_by uuid REFERENCES users (id) ON DELETE SET NULL,
    ADD CONSTRAINT posts_removal_reason_length CHECK (char_length(removal_reason) BETWEEN 10 AND 1000),
    ADD CONSTRAINT posts_removed_by CHECK (removed_by IS NULL OR removed_at IS NOT NULL),
    ADD CONSTRAINT posts_edited_after_created CHECK (edited_at IS NULL OR edited_at >= created_at);

ALTER TABLE post_comments
    ALTER COLUMN id SET DEFAULT uuid_v7(),
    ADD COLUMN deleted_at timestamptz,
    ADD COLUMN removed_by uuid REFERENCES users (id) ON DELETE SET NULL,
    ADD CONSTRAINT post_comments_removal_reason_length CHECK (char_length(removal_reason) BETWEEN 10 AND 1000),
    ADD CONSTRAINT post_comments_removed_by CHECK (removed_by IS NULL OR removed_at IS NOT NULL),
    -- A report names a comment together with its post (post_reports below).
    ADD CONSTRAINT post_comments_id_post_uq UNIQUE (id, post_id);

-- The feed and a user's posts read live posts by author, newest first, in keyset order.
DROP INDEX posts_author_idx;
CREATE INDEX posts_author_idx ON posts (author_id, created_at DESC, id DESC)
    WHERE removed_at IS NULL AND deleted_at IS NULL;
-- Keyword search over live posts (AI-5.3, AI-5.4), like the trigram indexes of 000013.
CREATE INDEX posts_body_trgm_idx ON posts USING gin (body gin_trgm_ops)
    WHERE removed_at IS NULL AND deleted_at IS NULL;
-- The link-drop triggers below and the foreign keys' ON DELETE SET NULL.
CREATE INDEX posts_publication_idx ON posts (publication_id) WHERE publication_id IS NOT NULL;
CREATE INDEX posts_project_idx ON posts (project_id) WHERE project_id IS NOT NULL;
CREATE INDEX posts_removed_by_idx ON posts (removed_by) WHERE removed_by IS NOT NULL;

-- A post's comments, oldest first, in keyset order.
DROP INDEX post_comments_post_idx;
CREATE INDEX post_comments_post_idx ON post_comments (post_id, created_at, id);
CREATE INDEX post_comments_author_idx ON post_comments (author_id);
CREATE INDEX post_comments_removed_by_idx ON post_comments (removed_by) WHERE removed_by IS NOT NULL;

-- ---------------------------------------------------------------------------
-- A post links only to the author's own publication or project (FR-8.1). When the author no
-- longer has it (unlinks the publication, leaves or is removed from the project), the post
-- stays and the link is dropped. A deleted publication or project is dropped by the foreign
-- keys' ON DELETE SET NULL. When the whole account goes, its posts go with it, so a cascade
-- from a deleted user (the user row is already gone) skips the update.
-- ---------------------------------------------------------------------------

CREATE FUNCTION posts_drop_publication_link() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM users WHERE id = OLD.user_id) THEN
        UPDATE posts SET publication_id = NULL
        WHERE author_id = OLD.user_id AND publication_id = OLD.publication_id;
    END IF;
    RETURN NULL;
END;
$$;

CREATE FUNCTION posts_drop_project_link() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM users WHERE id = OLD.user_id)
       AND EXISTS (SELECT 1 FROM projects WHERE id = OLD.project_id) THEN
        UPDATE posts SET project_id = NULL
        WHERE author_id = OLD.user_id AND project_id = OLD.project_id;
    END IF;
    RETURN NULL;
END;
$$;

CREATE TRIGGER user_publications_drop_post_link AFTER DELETE ON user_publications
    FOR EACH ROW EXECUTE FUNCTION posts_drop_publication_link();
CREATE TRIGGER project_members_drop_post_link AFTER DELETE ON project_members
    FOR EACH ROW EXECUTE FUNCTION posts_drop_project_link();

-- ---------------------------------------------------------------------------
-- post_reports: a user reports a post or one of its comments (FR-15.2); an administrator
-- lists, reads and resolves them. Like project_reports (000031). comment_id is empty for a
-- report of the post itself; the composite key makes a reported comment belong to the post.
-- ---------------------------------------------------------------------------

CREATE TABLE post_reports (
    id              uuid        PRIMARY KEY DEFAULT uuid_v7(),
    post_id         uuid        NOT NULL REFERENCES posts (id) ON DELETE CASCADE,
    comment_id      uuid,
    reporter_id     uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    reason          text        NOT NULL,
    details         text,
    created_at      timestamptz NOT NULL DEFAULT clock_timestamp(),
    resolved_at     timestamptz,
    resolved_by     uuid        REFERENCES users (id) ON DELETE SET NULL,
    outcome         text,
    resolution_note text,
    CONSTRAINT post_reports_comment FOREIGN KEY (comment_id, post_id)
        REFERENCES post_comments (id, post_id) ON DELETE CASCADE,
    CONSTRAINT post_reports_reason CHECK (reason IN ('spam', 'harassment', 'inappropriate', 'other')),
    CONSTRAINT post_reports_details_length CHECK (char_length(details) <= 1000),
    CONSTRAINT post_reports_outcome CHECK (outcome IN ('dismissed', 'action_taken')),
    CONSTRAINT post_reports_note_length CHECK (char_length(resolution_note) <= 1000),
    CONSTRAINT post_reports_resolved CHECK ((resolved_at IS NULL) = (outcome IS NULL)),
    CONSTRAINT post_reports_open_has_no_resolution CHECK (
        resolved_at IS NOT NULL OR (resolved_by IS NULL AND resolution_note IS NULL))
);
-- One open report per reporter per item: a post, or one comment of it.
CREATE UNIQUE INDEX post_reports_open_uq ON post_reports (reporter_id, post_id, comment_id) NULLS NOT DISTINCT
    WHERE resolved_at IS NULL;
-- The open and resolved lists, newest first.
CREATE INDEX post_reports_status_idx ON post_reports ((resolved_at IS NULL), created_at DESC, id DESC);
CREATE INDEX post_reports_post_idx ON post_reports (post_id);
CREATE INDEX post_reports_comment_idx ON post_reports (comment_id) WHERE comment_id IS NOT NULL;
CREATE INDEX post_reports_resolved_by_idx ON post_reports (resolved_by);

-- ---------------------------------------------------------------------------
-- Moderation: removing a post or a comment is a moderation action (FR-15.2, FR-15.8), so it
-- is recorded, emailed and shown in the history (FR-15.9) like the others. content_id names
-- the post or comment; like report_id it has no foreign key, so the record never depends on
-- the content. A removal may resolve a post report.
-- ---------------------------------------------------------------------------

ALTER TABLE moderation_actions
    ADD COLUMN content_id uuid,
    DROP CONSTRAINT moderation_actions_action,
    ADD CONSTRAINT moderation_actions_action CHECK (
        action IN ('warning', 'restriction', 'restriction_lifted', 'suspension', 'restoration',
                   'post_removed', 'comment_removed')),
    DROP CONSTRAINT moderation_actions_report,
    ADD CONSTRAINT moderation_actions_report CHECK (
        report_id IS NULL OR action IN ('warning', 'restriction', 'suspension', 'post_removed', 'comment_removed')),
    ADD CONSTRAINT moderation_actions_content CHECK (
        (action IN ('post_removed', 'comment_removed')) = (content_id IS NOT NULL));

-- ---------------------------------------------------------------------------
-- Post embeddings (AI-1.3, AI-1.5): a new post and a change to a live post's text queue it; a
-- deletion or removal drops the embedding and the job at once, so it leaves search at once.
-- Like the venue triggers of 000039.
-- ---------------------------------------------------------------------------

ALTER TABLE embedding_jobs DROP CONSTRAINT embedding_jobs_owner_type;
ALTER TABLE embedding_jobs ADD CONSTRAINT embedding_jobs_owner_type
    CHECK (owner_type IN ('profile', 'project', 'venue', 'post'));

CREATE FUNCTION embedding_enqueue_post() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM embedding_enqueue('post', NEW.id);
    RETURN NULL;
END;
$$;

CREATE FUNCTION embedding_drop_post() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        DELETE FROM post_embeddings WHERE post_id = NEW.id;
        DELETE FROM embedding_jobs WHERE owner_type = 'post' AND owner_id = NEW.id;
    ELSE
        DELETE FROM embedding_jobs WHERE owner_type = 'post' AND owner_id = OLD.id;
    END IF;
    RETURN NULL;
END;
$$;

CREATE TRIGGER posts_embedding_insert AFTER INSERT ON posts
    FOR EACH ROW EXECUTE FUNCTION embedding_enqueue_post();
CREATE TRIGGER posts_embedding_update AFTER UPDATE OF body ON posts
    FOR EACH ROW
    WHEN (NEW.removed_at IS NULL AND NEW.deleted_at IS NULL AND OLD.body IS DISTINCT FROM NEW.body)
    EXECUTE FUNCTION embedding_enqueue_post();
CREATE TRIGGER posts_embedding_hidden AFTER UPDATE OF removed_at, deleted_at ON posts
    FOR EACH ROW
    WHEN ((OLD.removed_at IS NULL AND NEW.removed_at IS NOT NULL)
          OR (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL))
    EXECUTE FUNCTION embedding_drop_post();
CREATE TRIGGER posts_embedding_delete AFTER DELETE ON posts
    FOR EACH ROW EXECUTE FUNCTION embedding_drop_post();
