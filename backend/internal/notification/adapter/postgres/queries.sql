-- Notifications (FR-9). user_id is the recipient and entity_id the item, whose kind the
-- type gives (notification/domain.Registry). A notification is visible while its actor is
-- verified and not suspended, or when it has none: a system notification is never hidden.
-- Every read and every mark-as-read leaves the others out, so the unread count matches the
-- list.

-- name: PutNotification :one
-- For the connection types notifications_connection_pair_uq allows one per recipient,
-- actor and type: a new one replaces the old (new item, created now, unread). Other types
-- are not covered by that index and are simply inserted.
INSERT INTO notifications (user_id, actor_id, type, entity_id)
VALUES (@user_id, sqlc.narg('actor_id'), @type, @entity_id)
ON CONFLICT (user_id, actor_id, type)
    WHERE type IN ('connection_request_received', 'connection_request_accepted')
    DO UPDATE SET entity_id = EXCLUDED.entity_id, created_at = clock_timestamp(), read_at = NULL
RETURNING id;

-- name: PutProjectNotification :one
-- For the project types notifications_project_uq allows one per recipient, actor, type and
-- project: a new one replaces the old (created now, unread).
INSERT INTO notifications (user_id, actor_id, type, entity_id)
VALUES (@user_id, @actor_id, @type, @entity_id)
ON CONFLICT (user_id, actor_id, type, entity_id)
    WHERE type IN ('project_join_request', 'project_join_request_accepted', 'project_join_request_rejected',
                   'project_invitation', 'project_invitation_accepted', 'project_invitation_rejected',
                   'project_member_role_changed', 'project_member_removed', 'project_ownership_transferred')
    DO UPDATE SET created_at = clock_timestamp(), read_at = NULL
RETURNING id;

-- name: PutPostLikeNotification :one
-- notifications_post_like_uq allows one post_like per recipient and post (FR-9.7): a new like
-- names its liker as the actor and makes it new and unread again; the list counts the others.
INSERT INTO notifications (user_id, actor_id, type, entity_id)
VALUES (@user_id, @actor_id, 'post_like', @entity_id)
ON CONFLICT (user_id, type, entity_id) WHERE type = 'post_like'
    DO UPDATE SET actor_id = EXCLUDED.actor_id, created_at = clock_timestamp(), read_at = NULL
RETURNING id;

-- name: PutPostCommentNotification :one
-- notifications_post_comment_uq allows one post_comment per recipient, commenter and post
-- (FR-9.3): a new comment makes it new and unread again.
INSERT INTO notifications (user_id, actor_id, type, entity_id)
VALUES (@user_id, @actor_id, 'post_comment', @entity_id)
ON CONFLICT (user_id, actor_id, type, entity_id) WHERE type = 'post_comment'
    DO UPDATE SET created_at = clock_timestamp(), read_at = NULL
RETURNING id;

-- name: HandOverPostLikeNotification :execrows
-- After liker_id took back a like: the notification that names them names the latest other
-- liker instead (the recipient's own like does not count). Its time and read state stay.
UPDATE notifications n
SET actor_id = (SELECT l.user_id FROM post_likes l
                WHERE l.post_id = n.entity_id AND l.user_id <> n.user_id
                ORDER BY l.created_at DESC, l.user_id DESC LIMIT 1)
WHERE n.type = 'post_like' AND n.entity_id = @entity_id AND n.user_id = @user_id AND n.actor_id = @liker_id
  AND EXISTS (SELECT 1 FROM post_likes l WHERE l.post_id = n.entity_id AND l.user_id <> n.user_id);

-- name: DeleteLonelyPostLikeNotification :execrows
-- The post_like notification goes once nobody but the recipient likes the post.
DELETE FROM notifications n
WHERE n.type = 'post_like' AND n.entity_id = @entity_id AND n.user_id = @user_id
  AND NOT EXISTS (SELECT 1 FROM post_likes l WHERE l.post_id = n.entity_id AND l.user_id <> n.user_id);

-- name: DeleteNotificationsFrom :many
DELETE FROM notifications WHERE type = @type AND entity_id = @entity_id AND actor_id = @actor_id
RETURNING user_id;

-- name: DeleteNotificationsBySubject :many
DELETE FROM notifications WHERE type = @type AND entity_id = @entity_id
RETURNING user_id;

-- name: DeleteNotificationsFor :execrows
DELETE FROM notifications WHERE type = @type AND entity_id = @entity_id AND user_id = @user_id;

-- name: DeleteNotificationsBetween :exec
-- Everything either user was told about the other, of any type (FR-16.9).
DELETE FROM notifications
WHERE (user_id = @a AND actor_id = @b) OR (user_id = @b AND actor_id = @a);

-- name: ListNotifications :many
-- Newest first, then by id, after the cursor when has_cursor; notifications_user_idx
-- serves the order. request_pending is the state of the connection request a received
-- notification is about; others_count, for post_like, how many others like the post now.
SELECT n.id, n.actor_id, n.type, n.entity_id, n.created_at, n.read_at,
       COALESCE(p.full_name, '')::text AS full_name, p.photo_file_id,
       COALESCE(c.status = 'pending', false)::boolean AS request_pending,
       (CASE WHEN n.type = 'post_like' THEN
            (SELECT count(*) FROM post_likes l JOIN users lu ON lu.id = l.user_id
             WHERE l.post_id = n.entity_id AND l.user_id <> n.actor_id AND l.user_id <> n.user_id
               AND lu.email_verified_at IS NOT NULL
               AND (lu.suspended_at IS NULL OR lu.suspended_until <= now()))
        ELSE 0 END)::int AS others_count
FROM notifications n
LEFT JOIN users a ON a.id = n.actor_id
LEFT JOIN profiles p ON p.user_id = a.id
LEFT JOIN connections c ON n.type = 'connection_request_received' AND c.id = n.entity_id
WHERE n.user_id = @user_id
  AND (n.actor_id IS NULL OR (a.email_verified_at IS NOT NULL AND a.suspended_at IS NULL))
  AND (NOT @has_cursor::boolean OR (n.created_at, n.id) < (@cursor_at::timestamptz, @cursor_id::uuid))
ORDER BY n.created_at DESC, n.id DESC
LIMIT @lim;

-- name: FindNotification :one
-- One row of ListNotifications.
SELECT n.id, n.actor_id, n.type, n.entity_id, n.created_at, n.read_at,
       COALESCE(p.full_name, '')::text AS full_name, p.photo_file_id,
       COALESCE(c.status = 'pending', false)::boolean AS request_pending,
       (CASE WHEN n.type = 'post_like' THEN
            (SELECT count(*) FROM post_likes l JOIN users lu ON lu.id = l.user_id
             WHERE l.post_id = n.entity_id AND l.user_id <> n.actor_id AND l.user_id <> n.user_id
               AND lu.email_verified_at IS NOT NULL
               AND (lu.suspended_at IS NULL OR lu.suspended_until <= now()))
        ELSE 0 END)::int AS others_count
FROM notifications n
LEFT JOIN users a ON a.id = n.actor_id
LEFT JOIN profiles p ON p.user_id = a.id
LEFT JOIN connections c ON n.type = 'connection_request_received' AND c.id = n.entity_id
WHERE n.id = @id AND n.user_id = @user_id
  AND (n.actor_id IS NULL OR (a.email_verified_at IS NOT NULL AND a.suspended_at IS NULL));

-- name: CountUnreadNotifications :one
-- notifications_unread_idx finds the unread rows.
SELECT count(*)
FROM notifications n
LEFT JOIN users a ON a.id = n.actor_id
WHERE n.user_id = @user_id AND n.read_at IS NULL
  AND (n.actor_id IS NULL OR (a.email_verified_at IS NOT NULL AND a.suspended_at IS NULL));

-- name: MarkNotificationRead :execrows
-- Keeps the first read time, so marking twice succeeds and changes nothing.
UPDATE notifications n
SET read_at = COALESCE(n.read_at, now())
WHERE n.id = @id AND n.user_id = @user_id
  AND (n.actor_id IS NULL OR EXISTS (
      SELECT 1 FROM users a
      WHERE a.id = n.actor_id AND a.email_verified_at IS NOT NULL AND a.suspended_at IS NULL));

-- name: MarkAllNotificationsRead :execrows
UPDATE notifications n
SET read_at = now()
WHERE n.user_id = @user_id AND n.read_at IS NULL
  AND (n.actor_id IS NULL OR EXISTS (
      SELECT 1 FROM users a
      WHERE a.id = n.actor_id AND a.email_verified_at IS NOT NULL AND a.suspended_at IS NULL));
