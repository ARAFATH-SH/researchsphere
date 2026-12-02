DROP TRIGGER IF EXISTS posts_embedding_delete ON posts;
DROP TRIGGER IF EXISTS posts_embedding_hidden ON posts;
DROP TRIGGER IF EXISTS posts_embedding_update ON posts;
DROP TRIGGER IF EXISTS posts_embedding_insert ON posts;
DROP FUNCTION IF EXISTS embedding_drop_post();
DROP FUNCTION IF EXISTS embedding_enqueue_post();
DELETE FROM embedding_jobs WHERE owner_type = 'post';
ALTER TABLE embedding_jobs DROP CONSTRAINT embedding_jobs_owner_type;
ALTER TABLE embedding_jobs ADD CONSTRAINT embedding_jobs_owner_type
    CHECK (owner_type IN ('profile', 'project', 'venue'));

DELETE FROM moderation_actions WHERE action IN ('post_removed', 'comment_removed');
ALTER TABLE moderation_actions
    DROP CONSTRAINT moderation_actions_content,
    DROP CONSTRAINT moderation_actions_report,
    ADD CONSTRAINT moderation_actions_report CHECK (
        report_id IS NULL OR action IN ('warning', 'restriction', 'suspension')),
    DROP CONSTRAINT moderation_actions_action,
    ADD CONSTRAINT moderation_actions_action CHECK (
        action IN ('warning', 'restriction', 'restriction_lifted', 'suspension', 'restoration')),
    DROP COLUMN content_id;

DROP TABLE IF EXISTS post_reports;

DROP TRIGGER IF EXISTS project_members_drop_post_link ON project_members;
DROP TRIGGER IF EXISTS user_publications_drop_post_link ON user_publications;
DROP FUNCTION IF EXISTS posts_drop_project_link();
DROP FUNCTION IF EXISTS posts_drop_publication_link();

DROP INDEX IF EXISTS post_comments_removed_by_idx;
DROP INDEX IF EXISTS post_comments_author_idx;
DROP INDEX IF EXISTS post_comments_post_idx;
CREATE INDEX post_comments_post_idx ON post_comments (post_id, created_at);
DROP INDEX IF EXISTS posts_removed_by_idx;
DROP INDEX IF EXISTS posts_project_idx;
DROP INDEX IF EXISTS posts_publication_idx;
DROP INDEX IF EXISTS posts_body_trgm_idx;
DROP INDEX IF EXISTS posts_author_idx;
CREATE INDEX posts_author_idx ON posts (author_id, created_at DESC) WHERE removed_at IS NULL;

-- Deleted posts and comments had no state before this migration: they go for good. A reason
-- shorter than 10 characters was allowed before, so nothing needs changing for the old check.
DELETE FROM post_comments WHERE deleted_at IS NOT NULL;
DELETE FROM posts WHERE deleted_at IS NOT NULL;
ALTER TABLE post_comments
    DROP CONSTRAINT post_comments_id_post_uq,
    DROP CONSTRAINT post_comments_removed_by,
    DROP CONSTRAINT post_comments_removal_reason_length,
    DROP COLUMN removed_by,
    DROP COLUMN deleted_at,
    ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE posts
    DROP CONSTRAINT posts_edited_after_created,
    DROP CONSTRAINT posts_removed_by,
    DROP CONSTRAINT posts_removal_reason_length,
    DROP COLUMN removed_by,
    DROP COLUMN deleted_at,
    DROP COLUMN edited_at,
    ALTER COLUMN id SET DEFAULT gen_random_uuid();
