-- The system notifications of an administrator's removal of a post or a comment (FR-15.2;
-- slice 27, chunk 27.1). post_comment (FR-9.3) and post_like (FR-9.7) exist since 000001. Like
-- 000033, a migration of its own: PostgreSQL cannot use a new enum value in the transaction
-- that adds it, and 000045 uses them.
ALTER TYPE notification_type ADD VALUE 'post_removed';
ALTER TYPE notification_type ADD VALUE 'comment_removed';
