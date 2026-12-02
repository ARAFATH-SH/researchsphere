-- Post notifications (FR-9.3, FR-9.7, FR-15.2; slice 27, chunk 27.1).
--
-- A post's likes make one notification per author and post: each like replaces it, naming the
-- latest liker as the actor (new time, unread), and the list adds how many others liked it
-- ("X and N others"). A comment makes one per author, commenter and post, replaced by the
-- commenter's next comment. A removal is a system notification without an actor; its subject
-- is the moderation action, which carries the reason.
CREATE UNIQUE INDEX notifications_post_like_uq ON notifications (user_id, type, entity_id)
    WHERE type = 'post_like';
CREATE UNIQUE INDEX notifications_post_comment_uq ON notifications (user_id, actor_id, type, entity_id)
    WHERE type = 'post_comment';
ALTER TABLE notifications
    DROP CONSTRAINT notifications_actor_by_type,
    ADD CONSTRAINT notifications_actor_by_type
        CHECK ((actor_id IS NULL) = (type IN ('account_warning', 'attachment_blocked', 'post_removed', 'comment_removed')));
