DELETE FROM notifications WHERE type IN ('post_removed', 'comment_removed');
ALTER TABLE notifications
    DROP CONSTRAINT notifications_actor_by_type,
    ADD CONSTRAINT notifications_actor_by_type
        CHECK ((actor_id IS NULL) = (type IN ('account_warning', 'attachment_blocked')));
DROP INDEX IF EXISTS notifications_post_comment_uq;
DROP INDEX IF EXISTS notifications_post_like_uq;
