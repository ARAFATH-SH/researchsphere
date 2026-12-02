-- PostgreSQL cannot drop an enum value, so the type is rebuilt without it, as in 000044. The
-- partial indexes and the check compare the column with enum values, so they are rebuilt too,
-- as 000045 left them (000048's down already deleted the notifications of this type).
DROP INDEX notifications_connection_pair_uq;
DROP INDEX notifications_project_uq;
DROP INDEX notifications_post_like_uq;
DROP INDEX notifications_post_comment_uq;
ALTER TABLE notifications DROP CONSTRAINT notifications_actor_by_type;

ALTER TYPE notification_type RENAME TO notification_type_old;
CREATE TYPE notification_type AS ENUM (
    'connection_request_received',
    'connection_request_accepted',
    'project_join_request',
    'project_invitation',
    'project_join_request_accepted',
    'project_join_request_rejected',
    'project_invitation_accepted',
    'project_invitation_rejected',
    'post_comment',
    'post_like',
    'account_warning',
    'group_added',
    'attachment_blocked',
    'project_member_role_changed',
    'project_member_removed',
    'project_ownership_transferred',
    'post_removed',
    'comment_removed'
);
ALTER TABLE notifications
    ALTER COLUMN type TYPE notification_type USING type::text::notification_type;
DROP TYPE notification_type_old;

CREATE UNIQUE INDEX notifications_connection_pair_uq ON notifications (user_id, actor_id, type)
    WHERE type IN ('connection_request_received', 'connection_request_accepted');
CREATE UNIQUE INDEX notifications_project_uq ON notifications (user_id, actor_id, type, entity_id)
    WHERE type IN ('project_join_request', 'project_join_request_accepted', 'project_join_request_rejected',
                   'project_invitation', 'project_invitation_accepted', 'project_invitation_rejected',
                   'project_member_role_changed', 'project_member_removed', 'project_ownership_transferred');
CREATE UNIQUE INDEX notifications_post_like_uq ON notifications (user_id, type, entity_id)
    WHERE type = 'post_like';
CREATE UNIQUE INDEX notifications_post_comment_uq ON notifications (user_id, actor_id, type, entity_id)
    WHERE type = 'post_comment';
ALTER TABLE notifications
    ADD CONSTRAINT notifications_actor_by_type
        CHECK ((actor_id IS NULL) = (type IN ('account_warning', 'attachment_blocked', 'post_removed', 'comment_removed')));
