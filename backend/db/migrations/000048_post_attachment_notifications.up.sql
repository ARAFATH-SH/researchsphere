-- post_attachment_blocked is a system notification (no actor), like attachment_blocked.
ALTER TABLE notifications
    DROP CONSTRAINT notifications_actor_by_type,
    ADD CONSTRAINT notifications_actor_by_type
        CHECK ((actor_id IS NULL) = (type IN ('account_warning', 'attachment_blocked', 'post_removed',
                                              'comment_removed', 'post_attachment_blocked')));
