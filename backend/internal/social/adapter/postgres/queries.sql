-- Connection requests and connections (FR-7). A user is visible when verified and not
-- suspended, the rule of the profile view (FR-4.5); lists leave out other users who are not.

-- name: UserVisible :one
SELECT EXISTS (
    SELECT 1 FROM users
    WHERE id = @id AND email_verified_at IS NOT NULL AND suspended_at IS NULL
) AS visible;

-- name: FindPerson :one
SELECT u.id, COALESCE(p.full_name, '')::text AS full_name, p.headline, p.institution, p.photo_file_id
FROM users u
LEFT JOIN profiles p ON p.user_id = u.id
WHERE u.id = @id;

-- name: CreateRequest :one
-- Stores a pending request unless the pair already has a pending request or a connection
-- in either direction: connections_live_pair_uq decides, so of two requests sent at the
-- same moment one is stored and the other returns no row (FR-7.2).
INSERT INTO connections (requester_id, receiver_id)
VALUES (@requester_id, @receiver_id)
ON CONFLICT ((LEAST(requester_id, receiver_id)), (GREATEST(requester_id, receiver_id)))
    WHERE status IN ('pending', 'accepted')
    DO NOTHING
RETURNING id, created_at;

-- name: FindLiveLink :one
-- The pending request or connection between two users, in either direction.
SELECT id, requester_id, receiver_id, status
FROM connections
WHERE LEAST(requester_id, receiver_id) = LEAST(@a::uuid, @b::uuid)
  AND GREATEST(requester_id, receiver_id) = GREATEST(@a::uuid, @b::uuid)
  AND status IN ('pending', 'accepted');

-- name: ListLiveLinks :many
-- The pending request or connection between the viewer and each of the other users, in
-- one statement for a whole page; the join matches connections_live_pair_uq.
SELECT c.id, c.requester_id, c.receiver_id, c.status
FROM unnest(@other_ids::uuid[]) AS o(id)
JOIN connections c
  ON LEAST(c.requester_id, c.receiver_id) = LEAST(@viewer_id::uuid, o.id)
 AND GREATEST(c.requester_id, c.receiver_id) = GREATEST(@viewer_id::uuid, o.id)
 AND c.status IN ('pending', 'accepted');

-- name: AnswerRequest :one
-- Accepts or rejects a pending request the receiver received from a visible sender.
UPDATE connections c
SET status = @status, responded_at = clock_timestamp()
FROM users s
WHERE c.id = @id AND c.receiver_id = @receiver_id AND c.status = 'pending'
  AND s.id = c.requester_id AND s.email_verified_at IS NOT NULL AND s.suspended_at IS NULL
RETURNING c.id, c.requester_id, c.receiver_id, c.created_at, c.responded_at;

-- name: CancelRequest :one
-- A cancelled request is deleted: the enum has no cancelled state, and nothing else
-- refers to it. It returns the receiver, whose recommendations change with it.
DELETE FROM connections
WHERE id = @id AND requester_id = @requester_id AND status = 'pending'
RETURNING receiver_id;

-- name: RemoveConnection :execrows
DELETE FROM connections
WHERE LEAST(requester_id, receiver_id) = LEAST(@user_id::uuid, @other_id::uuid)
  AND GREATEST(requester_id, receiver_id) = GREATEST(@user_id::uuid, @other_id::uuid)
  AND status = 'accepted';

-- name: ListConnections :many
-- Most recently connected first, leaving out anyone who blocked the viewer (FR-16.9). On
-- the caller's own list the viewer is the user.
SELECT c.id, c.responded_at, o.id AS other_id, COALESCE(p.full_name, '')::text AS full_name,
       p.headline, p.institution, p.photo_file_id
FROM connections c
JOIN users o ON o.id = CASE WHEN c.requester_id = @user_id::uuid THEN c.receiver_id ELSE c.requester_id END
LEFT JOIN profiles p ON p.user_id = o.id
WHERE (c.requester_id = @user_id::uuid OR c.receiver_id = @user_id::uuid) AND c.status = 'accepted'
  AND o.email_verified_at IS NOT NULL AND o.suspended_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM blocks b WHERE b.blocker_id = o.id AND b.blocked_id = @viewer_id::uuid)
ORDER BY c.responded_at DESC, c.id DESC
LIMIT @lim OFFSET @off;

-- Connection search (FR-16.6, the group member picker): the caller's own connections, as
-- ListConnections shows them, matched on name, institution and headline by the rule of the
-- researcher search (profile queries.sql). Parameters: q the trimmed text; pattern
-- '%' || q || '%' with \ % _ escaped, for ILIKE; fuzzy true when no connection's name contains
-- q, so names similar to it (full_name %> q, the threshold SetWordSimilarityThreshold sets in
-- the same transaction) match instead. Ranks: 0 exact name, 1 name prefix, 2 name contains,
-- 3 similar name (most similar first), 4 institution, 5 headline; then newest first. A person has thousands of connections at most,
-- so the connection list is read first and matched in memory.

-- name: SetWordSimilarityThreshold :exec
-- Transaction-local (is_local true), so it ends with the search's transaction.
SELECT set_config('pg_trgm.word_similarity_threshold', @threshold::text, true);

-- name: AnyConnectionNameContains :one
SELECT EXISTS (
    SELECT 1
    FROM connections c
    JOIN users o ON o.id = CASE WHEN c.requester_id = @user_id::uuid THEN c.receiver_id ELSE c.requester_id END
    JOIN profiles p ON p.user_id = o.id
    WHERE (c.requester_id = @user_id::uuid OR c.receiver_id = @user_id::uuid) AND c.status = 'accepted'
      AND o.email_verified_at IS NOT NULL AND o.suspended_at IS NULL
      AND NOT EXISTS (SELECT 1 FROM blocks b WHERE b.blocker_id = o.id AND b.blocked_id = @user_id::uuid)
      AND p.full_name ILIKE @pattern::text
)::boolean;

-- name: SearchConnections :many
WITH mine AS (
    SELECT c.id, c.responded_at, o.id AS other_id, COALESCE(p.full_name, '')::text AS full_name,
           p.headline, p.institution, p.photo_file_id
    FROM connections c
    JOIN users o ON o.id = CASE WHEN c.requester_id = @user_id::uuid THEN c.receiver_id ELSE c.requester_id END
    LEFT JOIN profiles p ON p.user_id = o.id
    WHERE (c.requester_id = @user_id::uuid OR c.receiver_id = @user_id::uuid) AND c.status = 'accepted'
      AND o.email_verified_at IS NOT NULL AND o.suspended_at IS NULL
      AND NOT EXISTS (SELECT 1 FROM blocks b WHERE b.blocker_id = o.id AND b.blocked_id = @user_id::uuid)
), ranked AS (
    SELECT mine.*,
           CASE WHEN NOT @fuzzy::boolean AND lower(full_name) = lower(@q::text) THEN 0
                WHEN NOT @fuzzy::boolean AND starts_with(lower(full_name), lower(@q::text)) THEN 1
                WHEN NOT @fuzzy::boolean AND full_name ILIKE @pattern::text THEN 2
                WHEN @fuzzy::boolean AND full_name %> @q::text THEN 3
                WHEN institution ILIKE @pattern::text THEN 4
                WHEN headline ILIKE @pattern::text THEN 5
           END AS rank
    FROM mine
)
SELECT id, responded_at, other_id, full_name, headline, institution, photo_file_id, count(*) OVER ()::bigint AS total
FROM ranked
WHERE rank IS NOT NULL
ORDER BY rank, CASE WHEN rank = 3 THEN word_similarity(@q::text, full_name) END DESC NULLS LAST, responded_at DESC, id DESC
LIMIT @lim OFFSET @off;

-- name: CountConnections :one
SELECT count(*)
FROM connections c
JOIN users o ON o.id = CASE WHEN c.requester_id = @user_id::uuid THEN c.receiver_id ELSE c.requester_id END
WHERE (c.requester_id = @user_id::uuid OR c.receiver_id = @user_id::uuid) AND c.status = 'accepted'
  AND o.email_verified_at IS NOT NULL AND o.suspended_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM blocks b WHERE b.blocker_id = o.id AND b.blocked_id = @viewer_id::uuid);

-- name: ListReceived :many
-- Pending requests the user received, newest first; the other user is the sender.
SELECT c.id, c.created_at, o.id AS other_id, COALESCE(p.full_name, '')::text AS full_name,
       p.headline, p.institution, p.photo_file_id
FROM connections c
JOIN users o ON o.id = c.requester_id
LEFT JOIN profiles p ON p.user_id = o.id
WHERE c.receiver_id = @user_id AND c.status = 'pending'
  AND o.email_verified_at IS NOT NULL AND o.suspended_at IS NULL
ORDER BY c.created_at DESC, c.id DESC
LIMIT @lim OFFSET @off;

-- name: CountReceived :one
SELECT count(*)
FROM connections c
JOIN users o ON o.id = c.requester_id
WHERE c.receiver_id = @user_id AND c.status = 'pending'
  AND o.email_verified_at IS NOT NULL AND o.suspended_at IS NULL;

-- name: ListSent :many
-- Pending requests the user sent, newest first; the other user is the receiver.
SELECT c.id, c.created_at, o.id AS other_id, COALESCE(p.full_name, '')::text AS full_name,
       p.headline, p.institution, p.photo_file_id
FROM connections c
JOIN users o ON o.id = c.receiver_id
LEFT JOIN profiles p ON p.user_id = o.id
WHERE c.requester_id = @user_id AND c.status = 'pending'
  AND o.email_verified_at IS NOT NULL AND o.suspended_at IS NULL
ORDER BY c.created_at DESC, c.id DESC
LIMIT @lim OFFSET @off;

-- name: CountSent :one
SELECT count(*)
FROM connections c
JOIN users o ON o.id = c.receiver_id
WHERE c.requester_id = @user_id AND c.status = 'pending'
  AND o.email_verified_at IS NOT NULL AND o.suspended_at IS NULL;

-- name: LockPair :exec
-- Runs blocks, connection requests and sends between two users one at a time (FR-16.9):
-- each takes this lock first in its transaction and reads the block in a later statement,
-- so nothing can pass the check once a block has committed. The key is the same whichever
-- way round the two are given.
SELECT pg_advisory_xact_lock(hashtextextended(LEAST(@a::uuid, @b::uuid)::text || GREATEST(@a::uuid, @b::uuid)::text, 0));

-- name: BlockBetween :one
SELECT EXISTS (SELECT 1 FROM blocks b WHERE b.blocker_id = @me::uuid AND b.blocked_id = @other::uuid)::boolean AS by_me,
       EXISTS (SELECT 1 FROM blocks b WHERE b.blocker_id = @other::uuid AND b.blocked_id = @me::uuid)::boolean AS by_them;

-- name: BlockedAmong :many
-- Which of the IDs are in a block with the user, either way: a blocked pair cannot be put in a
-- new group by either of them (FR-16.6). blocks_blocked_idx serves the second half.
SELECT b.blocked_id AS user_id FROM blocks b WHERE b.blocker_id = @user_id::uuid AND b.blocked_id = ANY(@ids::uuid[])
UNION
SELECT b.blocker_id FROM blocks b WHERE b.blocked_id = @user_id::uuid AND b.blocker_id = ANY(@ids::uuid[]);

-- name: AddBlock :execrows
INSERT INTO blocks (blocker_id, blocked_id) VALUES (@blocker_id, @blocked_id)
ON CONFLICT (blocker_id, blocked_id) DO NOTHING;

-- name: RemoveBlock :exec
DELETE FROM blocks WHERE blocker_id = @blocker_id AND blocked_id = @blocked_id;

-- name: RemoveLiveLink :exec
-- The pending request or connection between two users, in either direction. A rejected row
-- stays as history (FR-7.6).
DELETE FROM connections
WHERE LEAST(requester_id, receiver_id) = LEAST(@a::uuid, @b::uuid)
  AND GREATEST(requester_id, receiver_id) = GREATEST(@a::uuid, @b::uuid)
  AND status IN ('pending', 'accepted');

-- name: ListBlocks :many
-- Most recently blocked first; suspended and unverified users are left out, as in every list.
SELECT b.created_at, o.id AS other_id, COALESCE(p.full_name, '')::text AS full_name,
       p.headline, p.institution, p.photo_file_id
FROM blocks b
JOIN users o ON o.id = b.blocked_id
LEFT JOIN profiles p ON p.user_id = o.id
WHERE b.blocker_id = @user_id
  AND o.email_verified_at IS NOT NULL AND o.suspended_at IS NULL
ORDER BY b.created_at DESC, o.id DESC
LIMIT @lim OFFSET @off;

-- name: CountBlocks :one
SELECT count(*)
FROM blocks b
JOIN users o ON o.id = b.blocked_id
WHERE b.blocker_id = @user_id
  AND o.email_verified_at IS NOT NULL AND o.suspended_at IS NULL;

-- ---------------------------------------------------------------------------
-- The feed (FR-8.1 to FR-8.6), post reports and removals (FR-15.2) and post search (AI-5.3);
-- slice 27, migration 000043. One visibility rule everywhere (docs/decisions.md, 2026-12-02):
-- a post p by author a is seen by viewer_id when it is neither deleted nor removed, the
-- author is verified and not suspended now (a timed suspension counts until it ends), the
-- viewer is the author or one of the author's connections, and neither has blocked the
-- other. Each query below repeats that rule; keep them alike.
-- ---------------------------------------------------------------------------

-- name: LockOwnedPublication :one
-- The author's confirmed link to the publication, FOR SHARE: unlinking it waits until the
-- post is stored, and then its trigger drops the post's link (000043).
SELECT publication_id FROM user_publications
WHERE user_id = @user_id AND publication_id = @publication_id AND confirmed_at IS NOT NULL
FOR SHARE;

-- name: LockMembership :one
-- The author's membership of the project, FOR SHARE, for the same reason.
SELECT project_id FROM project_members
WHERE user_id = @user_id AND project_id = @project_id
FOR SHARE;

-- name: InsertPost :one
INSERT INTO posts (author_id, body, publication_id, project_id, has_attachments, preview_url)
VALUES (@author_id, @body, sqlc.narg('publication_id'), sqlc.narg('project_id'), @has_attachments, sqlc.narg('preview_url'))
RETURNING id;

-- name: LockOwnPost :one
SELECT id, author_id, body, publication_id, project_id, has_attachments
FROM posts
WHERE id = @id AND author_id = @author_id AND deleted_at IS NULL AND removed_at IS NULL
FOR UPDATE;

-- name: UpdatePost :exec
UPDATE posts
SET body = @body, publication_id = sqlc.narg('publication_id'), project_id = sqlc.narg('project_id'),
    has_attachments = @has_attachments, preview_url = sqlc.narg('preview_url'), edited_at = now()
WHERE id = @id;

-- name: SoftDeletePost :exec
UPDATE posts SET deleted_at = now() WHERE id = @id AND deleted_at IS NULL;

-- name: PostCards :many
-- The posts among ids that viewer_id may see, with their author, link, counts and the
-- viewer's like. The link title is empty when the viewer may not see the project: a member
-- sees any; anyone else an open or closed project whose owner is verified, not suspended and
-- has not blocked them (as VisibleProjectTitles of the project module). The like count leaves
-- out suspended likers; the comment count is what the viewer's comment list shows.
SELECT p.id, p.author_id, p.body, p.created_at, p.edited_at,
       coalesce(ap.full_name, '')::text AS author_name, ap.headline AS author_headline,
       ap.institution AS author_institution, ap.photo_file_id AS author_photo,
       (CASE WHEN p.publication_id IS NOT NULL THEN 'publication'
             WHEN p.project_id IS NOT NULL THEN 'project' ELSE '' END)::text AS link_kind,
       coalesce(p.publication_id, p.project_id) AS link_id,
       coalesce(CASE
           WHEN p.publication_id IS NOT NULL THEN
               (SELECT pub.title FROM publications pub WHERE pub.id = p.publication_id)
           WHEN p.project_id IS NOT NULL THEN
               (SELECT pr.title FROM projects pr
                JOIN project_members o ON o.project_id = pr.id AND o.role = 'owner'
                JOIN users ou ON ou.id = o.user_id
                WHERE pr.id = p.project_id
                  AND (EXISTS (SELECT 1 FROM project_members m WHERE m.project_id = pr.id AND m.user_id = @viewer_id::uuid)
                       OR (pr.status <> 'archived' AND ou.email_verified_at IS NOT NULL
                           AND (ou.suspended_at IS NULL OR ou.suspended_until <= now())
                           AND NOT EXISTS (SELECT 1 FROM blocks x WHERE x.blocker_id = o.user_id AND x.blocked_id = @viewer_id::uuid))))
       END, '')::text AS link_title,
       (SELECT count(*) FROM post_likes l JOIN users lu ON lu.id = l.user_id
        WHERE l.post_id = p.id AND (lu.suspended_at IS NULL OR lu.suspended_until <= now()))::int AS like_count,
       EXISTS (SELECT 1 FROM post_likes l WHERE l.post_id = p.id AND l.user_id = @viewer_id::uuid)::boolean AS liked_by_me,
       (SELECT count(*) FROM post_comments c JOIN users cu ON cu.id = c.author_id
        WHERE c.post_id = p.id AND c.deleted_at IS NULL AND c.removed_at IS NULL
          AND cu.email_verified_at IS NOT NULL AND (cu.suspended_at IS NULL OR cu.suspended_until <= now())
          AND NOT EXISTS (SELECT 1 FROM blocks b
                          WHERE (b.blocker_id = c.author_id AND b.blocked_id = @viewer_id::uuid)
                             OR (b.blocker_id = @viewer_id::uuid AND b.blocked_id = c.author_id)))::int AS comment_count,
       lp.url AS preview_url, lp.title AS preview_title, lp.site_name AS preview_site_name,
       lp.description AS preview_description, (lp.image_file_id IS NOT NULL)::boolean AS preview_has_image
FROM posts p
JOIN users a ON a.id = p.author_id
LEFT JOIN profiles ap ON ap.user_id = p.author_id
LEFT JOIN link_previews lp ON lp.url = p.preview_url AND lp.title IS NOT NULL
WHERE p.id = ANY (@ids::uuid[])
  AND p.deleted_at IS NULL AND p.removed_at IS NULL
  AND a.email_verified_at IS NOT NULL AND (a.suspended_at IS NULL OR a.suspended_until <= now())
  AND (p.author_id = @viewer_id::uuid
       OR EXISTS (SELECT 1 FROM connections c WHERE c.status = 'accepted'
                  AND ((c.requester_id = p.author_id AND c.receiver_id = @viewer_id::uuid)
                       OR (c.requester_id = @viewer_id::uuid AND c.receiver_id = p.author_id))))
  AND NOT EXISTS (SELECT 1 FROM blocks b
                  WHERE (b.blocker_id = p.author_id AND b.blocked_id = @viewer_id::uuid)
                     OR (b.blocker_id = @viewer_id::uuid AND b.blocked_id = p.author_id));

-- name: FeedPostIDs :many
-- The viewer's feed (FR-8.2): visible posts by the viewer and their connections, newest
-- first, after the cursor. posts_author_idx serves each author.
SELECT p.id
FROM posts p
JOIN users a ON a.id = p.author_id
WHERE p.author_id IN (
          SELECT @viewer_id::uuid
          UNION ALL
          SELECT CASE WHEN c.requester_id = @viewer_id::uuid THEN c.receiver_id ELSE c.requester_id END
          FROM connections c
          WHERE (c.requester_id = @viewer_id::uuid OR c.receiver_id = @viewer_id::uuid) AND c.status = 'accepted')
  AND p.deleted_at IS NULL AND p.removed_at IS NULL
  AND a.email_verified_at IS NOT NULL AND (a.suspended_at IS NULL OR a.suspended_until <= now())
  AND NOT EXISTS (SELECT 1 FROM blocks b
                  WHERE (b.blocker_id = p.author_id AND b.blocked_id = @viewer_id::uuid)
                     OR (b.blocker_id = @viewer_id::uuid AND b.blocked_id = p.author_id))
  AND (NOT @has_cursor::boolean OR (p.created_at, p.id) < (@cursor_at::timestamptz, @cursor_id::uuid))
ORDER BY p.created_at DESC, p.id DESC
LIMIT @lim;

-- name: UserPostIDs :many
-- One author's visible posts (FR-8.6), newest first, after the cursor.
SELECT p.id
FROM posts p
JOIN users a ON a.id = p.author_id
WHERE p.author_id = @author_id::uuid
  AND p.deleted_at IS NULL AND p.removed_at IS NULL
  AND a.email_verified_at IS NOT NULL AND (a.suspended_at IS NULL OR a.suspended_until <= now())
  AND (p.author_id = @viewer_id::uuid
       OR EXISTS (SELECT 1 FROM connections c WHERE c.status = 'accepted'
                  AND ((c.requester_id = p.author_id AND c.receiver_id = @viewer_id::uuid)
                       OR (c.requester_id = @viewer_id::uuid AND c.receiver_id = p.author_id))))
  AND NOT EXISTS (SELECT 1 FROM blocks b
                  WHERE (b.blocker_id = p.author_id AND b.blocked_id = @viewer_id::uuid)
                     OR (b.blocker_id = @viewer_id::uuid AND b.blocked_id = p.author_id))
  AND (NOT @has_cursor::boolean OR (p.created_at, p.id) < (@cursor_at::timestamptz, @cursor_id::uuid))
ORDER BY p.created_at DESC, p.id DESC
LIMIT @lim;

-- name: VisiblePostAuthor :one
-- The author of a post the viewer may see. FOR SHARE: a like or comment stored in the same
-- transaction never lands on a post deleted or removed meanwhile.
SELECT p.author_id
FROM posts p
JOIN users a ON a.id = p.author_id
WHERE p.id = @post_id
  AND p.deleted_at IS NULL AND p.removed_at IS NULL
  AND a.email_verified_at IS NOT NULL AND (a.suspended_at IS NULL OR a.suspended_until <= now())
  AND (p.author_id = @viewer_id::uuid
       OR EXISTS (SELECT 1 FROM connections c WHERE c.status = 'accepted'
                  AND ((c.requester_id = p.author_id AND c.receiver_id = @viewer_id::uuid)
                       OR (c.requester_id = @viewer_id::uuid AND c.receiver_id = p.author_id))))
  AND NOT EXISTS (SELECT 1 FROM blocks b
                  WHERE (b.blocker_id = p.author_id AND b.blocked_id = @viewer_id::uuid)
                     OR (b.blocker_id = @viewer_id::uuid AND b.blocked_id = p.author_id))
FOR SHARE OF p;

-- name: InsertLike :execrows
INSERT INTO post_likes (post_id, user_id) VALUES (@post_id, @user_id) ON CONFLICT DO NOTHING;

-- name: DeleteLike :execrows
DELETE FROM post_likes WHERE post_id = @post_id AND user_id = @user_id;

-- name: PostLikes :one
-- As PostCards counts them.
SELECT (SELECT count(*) FROM post_likes l JOIN users lu ON lu.id = l.user_id
        WHERE l.post_id = @post_id AND (lu.suspended_at IS NULL OR lu.suspended_until <= now()))::int AS like_count,
       EXISTS (SELECT 1 FROM post_likes l WHERE l.post_id = @post_id AND l.user_id = @viewer_id::uuid)::boolean AS liked_by_me;

-- name: InsertComment :one
INSERT INTO post_comments (post_id, author_id, body) VALUES (@post_id, @author_id, @body)
RETURNING id;

-- name: CommentCards :many
-- A post's comments the viewer sees (FR-8.4), oldest first, after the cursor; with only_id,
-- just that one. The caller has checked that the viewer may see the post.
SELECT c.id, c.post_id, c.author_id, c.body, c.created_at,
       coalesce(cp.full_name, '')::text AS author_name, cp.headline AS author_headline,
       cp.institution AS author_institution, cp.photo_file_id AS author_photo,
       (c.author_id = @viewer_id::uuid OR p.author_id = @viewer_id::uuid)::boolean AS can_delete
FROM post_comments c
JOIN posts p ON p.id = c.post_id
JOIN users cu ON cu.id = c.author_id
LEFT JOIN profiles cp ON cp.user_id = c.author_id
WHERE c.post_id = @post_id
  AND c.deleted_at IS NULL AND c.removed_at IS NULL
  AND cu.email_verified_at IS NOT NULL AND (cu.suspended_at IS NULL OR cu.suspended_until <= now())
  AND NOT EXISTS (SELECT 1 FROM blocks b
                  WHERE (b.blocker_id = c.author_id AND b.blocked_id = @viewer_id::uuid)
                     OR (b.blocker_id = @viewer_id::uuid AND b.blocked_id = c.author_id))
  AND (NOT @has_cursor::boolean OR (c.created_at, c.id) > (@cursor_at::timestamptz, @cursor_id::uuid))
  AND (NOT @has_id::boolean OR c.id = @only_id::uuid)
ORDER BY c.created_at, c.id
LIMIT @lim;

-- name: LockComment :one
-- A live comment of a live post, and the post's author, for a delete.
SELECT c.id, c.post_id, c.author_id, p.author_id AS post_author_id
FROM post_comments c
JOIN posts p ON p.id = c.post_id
WHERE c.id = @id AND c.post_id = @post_id
  AND c.deleted_at IS NULL AND c.removed_at IS NULL
  AND p.deleted_at IS NULL AND p.removed_at IS NULL
FOR UPDATE OF c;

-- name: SoftDeleteComment :exec
UPDATE post_comments SET deleted_at = now() WHERE id = @id AND deleted_at IS NULL;

-- name: InsertPostReport :one
-- post_reports_open_uq refuses a second open report of the same item by the same reporter.
INSERT INTO post_reports (post_id, comment_id, reporter_id, reason, details)
VALUES (@post_id, sqlc.narg('comment_id'), @reporter_id, @reason, sqlc.narg('details'))
RETURNING id, created_at;

-- name: PostReports :many
-- Reports with the reporter, the reported item's author and the item as it is now: one
-- report by ID (only_id), or one page of open or resolved ones, newest first.
SELECT r.id, r.post_id, r.comment_id, r.reason, r.details, r.created_at, r.resolved_at, r.outcome, r.resolution_note,
       r.reporter_id, coalesce(rp.full_name, '')::text AS reporter_name, rp.headline AS reporter_headline,
       rp.photo_file_id AS reporter_photo, (ru.role = 'admin')::boolean AS reporter_admin,
       au.id AS author_id, coalesce(ap.full_name, '')::text AS author_name, ap.headline AS author_headline,
       ap.photo_file_id AS author_photo, (au.role = 'admin')::boolean AS author_admin,
       p.body AS post_body, p.created_at AS post_created_at, p.edited_at AS post_edited_at,
       p.deleted_at AS post_deleted_at, p.removed_at AS post_removed_at, p.removal_reason AS post_removal_reason,
       c.body AS comment_body, c.created_at AS comment_created_at, c.deleted_at AS comment_deleted_at,
       c.removed_at AS comment_removed_at, c.removal_reason AS comment_removal_reason
FROM post_reports r
JOIN users ru ON ru.id = r.reporter_id
LEFT JOIN profiles rp ON rp.user_id = r.reporter_id
JOIN posts p ON p.id = r.post_id
LEFT JOIN post_comments c ON c.id = r.comment_id
JOIN users au ON au.id = coalesce(c.author_id, p.author_id)
LEFT JOIN profiles ap ON ap.user_id = au.id
WHERE (NOT @has_id::boolean OR r.id = @only_id::uuid)
  AND (@has_id::boolean OR (r.resolved_at IS NOT NULL) = @resolved::boolean)
ORDER BY r.created_at DESC, r.id DESC
LIMIT @lim OFFSET @off;

-- name: CountPostReports :one
SELECT count(*) FROM post_reports WHERE (resolved_at IS NOT NULL) = @resolved::boolean;

-- name: LockPostReport :one
SELECT id, post_id, comment_id, resolved_at FROM post_reports WHERE id = @id FOR UPDATE;

-- name: ResolvePostReport :exec
UPDATE post_reports
SET resolved_at = now(), resolved_by = @admin_id, outcome = @outcome, resolution_note = sqlc.narg('note')
WHERE id = @id AND resolved_at IS NULL;

-- name: PostForRemoval :one
-- A post its author has not deleted, and whether it is removed (FR-15.2).
SELECT author_id, (removed_at IS NOT NULL)::boolean AS removed FROM posts WHERE id = @id AND deleted_at IS NULL;

-- name: CommentForRemoval :one
SELECT author_id, (removed_at IS NOT NULL)::boolean AS removed FROM post_comments WHERE id = @id AND deleted_at IS NULL;

-- name: RemovePost :execrows
UPDATE posts SET removed_at = now(), removal_reason = @reason, removed_by = @admin_id
WHERE id = @id AND removed_at IS NULL AND deleted_at IS NULL;

-- name: RemoveComment :execrows
UPDATE post_comments SET removed_at = now(), removal_reason = @reason, removed_by = @admin_id
WHERE id = @id AND removed_at IS NULL AND deleted_at IS NULL;

-- name: RemovalReasons :many
-- The reasons the user's own posts and comments among ids were removed with.
SELECT p.id, coalesce(p.removal_reason, '')::text AS reason FROM posts p
WHERE p.id = ANY (@ids::uuid[]) AND p.author_id = @user_id::uuid AND p.removed_at IS NOT NULL
UNION ALL
SELECT c.id, coalesce(c.removal_reason, '')::text AS reason FROM post_comments c
WHERE c.id = ANY (@ids::uuid[]) AND c.author_id = @user_id::uuid AND c.removed_at IS NOT NULL;

-- name: SearchPostIDs :many
-- Visible posts whose text contains the pattern, ignoring letter case, newest first
-- (AI-5.3 keyword mode). pattern is a parameter with \ % _ escaped; posts_body_trgm_idx
-- serves it.
SELECT p.id
FROM posts p
JOIN users a ON a.id = p.author_id
WHERE p.body ILIKE @pattern::text
  AND p.deleted_at IS NULL AND p.removed_at IS NULL
  AND a.email_verified_at IS NOT NULL AND (a.suspended_at IS NULL OR a.suspended_until <= now())
  AND (p.author_id = @viewer_id::uuid
       OR EXISTS (SELECT 1 FROM connections c WHERE c.status = 'accepted'
                  AND ((c.requester_id = p.author_id AND c.receiver_id = @viewer_id::uuid)
                       OR (c.requester_id = @viewer_id::uuid AND c.receiver_id = p.author_id))))
  AND NOT EXISTS (SELECT 1 FROM blocks b
                  WHERE (b.blocker_id = p.author_id AND b.blocked_id = @viewer_id::uuid)
                     OR (b.blocker_id = @viewer_id::uuid AND b.blocked_id = p.author_id))
ORDER BY p.created_at DESC, p.id DESC
LIMIT @lim OFFSET @off;

-- name: CountSearchPosts :one
SELECT count(*)
FROM posts p
JOIN users a ON a.id = p.author_id
WHERE p.body ILIKE @pattern::text
  AND p.deleted_at IS NULL AND p.removed_at IS NULL
  AND a.email_verified_at IS NOT NULL AND (a.suspended_at IS NULL OR a.suspended_until <= now())
  AND (p.author_id = @viewer_id::uuid
       OR EXISTS (SELECT 1 FROM connections c WHERE c.status = 'accepted'
                  AND ((c.requester_id = p.author_id AND c.receiver_id = @viewer_id::uuid)
                       OR (c.requester_id = @viewer_id::uuid AND c.receiver_id = p.author_id))))
  AND NOT EXISTS (SELECT 1 FROM blocks b
                  WHERE (b.blocker_id = p.author_id AND b.blocked_id = @viewer_id::uuid)
                     OR (b.blocker_id = @viewer_id::uuid AND b.blocked_id = p.author_id));

-- name: SetPostHNSWIterativeScan :exec
-- Lets the nearest-neighbour index keep scanning when the visibility rule filters out most
-- candidates. Local to the transaction.
SELECT set_config('hnsw.iterative_scan', 'relaxed_order', true);

-- name: SetPostHNSWEfSearch :exec
SELECT set_config('hnsw.ef_search', @ef_search::text, true);

-- name: SemanticPostIDs :many
-- The lim visible posts whose embedding is closest in cosine distance to the query vector,
-- among embeddings of the query's model, through post_embeddings_hnsw_idx (AI-5.3). Only the
-- distance orders them, then the ID.
WITH cand AS MATERIALIZED (
    SELECT e.post_id, (e.embedding <=> CAST(@embedding::text AS vector))::float8 AS distance
    FROM post_embeddings e
    JOIN posts p ON p.id = e.post_id
    JOIN users a ON a.id = p.author_id
    WHERE e.model = @model::text
      AND p.deleted_at IS NULL AND p.removed_at IS NULL
      AND a.email_verified_at IS NOT NULL AND (a.suspended_at IS NULL OR a.suspended_until <= now())
      AND (p.author_id = @viewer_id::uuid
           OR EXISTS (SELECT 1 FROM connections c WHERE c.status = 'accepted'
                      AND ((c.requester_id = p.author_id AND c.receiver_id = @viewer_id::uuid)
                           OR (c.requester_id = @viewer_id::uuid AND c.receiver_id = p.author_id))))
      AND NOT EXISTS (SELECT 1 FROM blocks b
                      WHERE (b.blocker_id = p.author_id AND b.blocked_id = @viewer_id::uuid)
                         OR (b.blocker_id = @viewer_id::uuid AND b.blocked_id = p.author_id))
    ORDER BY e.embedding <=> CAST(@embedding::text AS vector)
    LIMIT @lim
)
SELECT post_id FROM cand ORDER BY distance, post_id;

-- ---------------------------------------------------------------------------
-- Post attachments (FR-8.7) and link previews (FR-8.8); docs/decisions.md 2026-12-03.
-- ---------------------------------------------------------------------------

-- name: InsertPostUpload :one
INSERT INTO post_uploads (user_id, object_key, kind, name, size_bytes, expires_at)
VALUES (@user_id, @object_key, @kind, @name, @size_bytes, @expires_at)
RETURNING id;

-- name: PostUpload :one
SELECT id, user_id, object_key, kind, name, size_bytes, expires_at
FROM post_uploads
WHERE id = @id AND user_id = @user_id AND expires_at > now();

-- name: ClaimPostUpload :execrows
DELETE FROM post_uploads WHERE id = @id;

-- name: PostStorageUsed :one
SELECT coalesce(sum(size_bytes), 0)::bigint
FROM stored_files
WHERE owner_user_id = @user_id AND purpose IN ('post_attachment', 'post_display') AND scan_status <> 'infected';

-- name: PendingPostUploadBytes :one
SELECT coalesce(sum(size_bytes), 0)::bigint
FROM post_uploads
WHERE user_id = @user_id AND created_at >= @since;

-- name: InsertPostFile :exec
INSERT INTO stored_files (id, owner_user_id, purpose, object_key, content_type, size_bytes, width, height,
                          scan_status, scanned_at)
VALUES (@id, sqlc.narg('owner_user_id'), @purpose, @object_key, @content_type, @size_bytes,
        sqlc.narg('width'), sqlc.narg('height'), @scan_status,
        CASE WHEN @scan_status::text = 'clean' THEN now() END);

-- name: InsertPostAttachment :exec
INSERT INTO post_attachments (file_id, uploader_id, display_file_id, kind, name, expires_at)
VALUES (@file_id, @uploader_id, sqlc.narg('display_file_id'), @kind, @name, @expires_at);

-- name: LockAttachable :many
-- The author's attachments among ids that a post may take: unattached and unexpired, or
-- already on this post; never one the scan refused.
SELECT a.file_id, a.kind
FROM post_attachments a
JOIN stored_files f ON f.id = a.file_id
WHERE a.file_id = ANY (@ids::uuid[]) AND a.uploader_id = @author_id
  AND ((a.post_id IS NULL AND a.expires_at > now()) OR a.post_id = sqlc.narg('post_id')::uuid)
  AND f.scan_status IN ('pending', 'clean')
FOR UPDATE OF a;

-- name: DetachPostAttachments :many
-- Deletes the post's attachments not among keep; their trigger deletes the stored files and
-- queues the objects, which this returns for deleting after the commit.
WITH gone AS (
    DELETE FROM post_attachments
    WHERE post_id = @post_id AND NOT (file_id = ANY (@keep::uuid[]))
    RETURNING file_id, display_file_id
)
SELECT f.object_key FROM stored_files f
WHERE f.id IN (SELECT file_id FROM gone UNION ALL SELECT display_file_id FROM gone WHERE display_file_id IS NOT NULL);

-- name: AttachToPost :exec
UPDATE post_attachments SET post_id = @post_id, position = @position WHERE file_id = @file_id;

-- name: PostAttachmentsOf :many
SELECT a.post_id::uuid AS post_id, a.file_id, a.kind, a.name, f.size_bytes, f.content_type, f.scan_status,
       d.width AS display_width, d.height AS display_height, f.width, f.height
FROM post_attachments a
JOIN stored_files f ON f.id = a.file_id
LEFT JOIN stored_files d ON d.id = a.display_file_id
WHERE a.post_id = ANY (@post_ids::uuid[])
ORDER BY a.post_id, a.position;

-- name: PostAttachmentFile :one
SELECT a.file_id, a.kind, a.name, f.content_type, f.object_key, f.scan_status, f.size_bytes,
       coalesce(d.object_key, '')::text AS display_key, coalesce(d.content_type, '')::text AS display_content_type
FROM post_attachments a
JOIN stored_files f ON f.id = a.file_id
LEFT JOIN stored_files d ON d.id = a.display_file_id
WHERE a.post_id = @post_id AND a.file_id = @file_id;

-- name: ReportPostAttachmentFile :one
SELECT a.file_id, a.kind, a.name, f.content_type, f.object_key, f.scan_status, f.size_bytes,
       coalesce(d.object_key, '')::text AS display_key, coalesce(d.content_type, '')::text AS display_content_type
FROM post_reports r
JOIN post_attachments a ON a.post_id = r.post_id
JOIN stored_files f ON f.id = a.file_id
LEFT JOIN stored_files d ON d.id = a.display_file_id
WHERE r.id = @report_id AND a.file_id = @file_id;

-- name: InsertPostAttachmentDownload :exec
INSERT INTO post_report_attachment_downloads (report_id, file_id, admin_id) VALUES (@report_id, @file_id, @admin_id);

-- name: InfectedPostAttachment :one
-- The attachment of an infected file, with its display copy, which goes now.
SELECT a.post_id, coalesce(d.object_key, '')::text AS display_key, a.display_file_id
FROM post_attachments a
LEFT JOIN stored_files d ON d.id = a.display_file_id
WHERE a.file_id = @file_id
FOR UPDATE OF a;

-- name: DeleteStoredFile :exec
DELETE FROM stored_files WHERE id = @id;

-- name: ExpirePostUploads :execrows
DELETE FROM post_uploads
WHERE id IN (SELECT u.id FROM post_uploads u WHERE u.expires_at < now()
             ORDER BY u.expires_at LIMIT @max_rows FOR UPDATE SKIP LOCKED);

-- name: ExpirePostAttachments :many
WITH gone AS (
    DELETE FROM post_attachments
    WHERE file_id IN (SELECT x.file_id FROM post_attachments x
                      WHERE x.post_id IS NULL AND x.expires_at < now()
                      ORDER BY x.expires_at LIMIT @max_rows FOR UPDATE SKIP LOCKED)
    RETURNING file_id, display_file_id
)
SELECT f.object_key FROM stored_files f
WHERE f.id IN (SELECT file_id FROM gone UNION ALL SELECT display_file_id FROM gone WHERE display_file_id IS NOT NULL);

-- name: EnsureLinkPreview :exec
-- Queues the address, or queues it again when its last fetch is over a day old.
INSERT INTO link_previews (url) VALUES (@url)
ON CONFLICT (url) DO UPDATE SET status = 'pending'
WHERE link_previews.status <> 'pending' AND link_previews.fetched_at < now() - interval '24 hours';

-- name: ClaimLinkPreviews :many
UPDATE link_previews l
SET lease_until = now() + make_interval(secs => @lease_seconds::double precision), lease_token = gen_random_uuid()
WHERE l.id IN (
    SELECT x.id FROM link_previews x
    WHERE x.status = 'pending' AND (x.lease_until IS NULL OR x.lease_until < now())
    ORDER BY x.created_at
    LIMIT @max_rows
    FOR UPDATE SKIP LOCKED
)
RETURNING l.id, l.url, l.lease_token::uuid AS lease_token;

-- name: LockLeasedPreview :one
SELECT image_file_id FROM link_previews WHERE id = @id AND lease_token = @lease_token AND status = 'pending' FOR UPDATE;

-- name: FinishLinkPreview :exec
UPDATE link_previews
SET status = @status, title = sqlc.narg('title'), site_name = sqlc.narg('site_name'),
    description = sqlc.narg('description'), image_file_id = sqlc.narg('image_file_id'),
    fetched_at = now(), lease_until = NULL, lease_token = NULL
WHERE id = @id;

-- name: PostPreviewImageKey :one
SELECT f.object_key, f.content_type
FROM posts p
JOIN link_previews l ON l.url = p.preview_url AND l.title IS NOT NULL
JOIN stored_files f ON f.id = l.image_file_id
WHERE p.id = @post_id;

-- name: PurgeLinkPreviews :many
WITH gone AS (
    DELETE FROM link_previews
    WHERE id IN (SELECT l.id FROM link_previews l
                 WHERE (l.fetched_at < now() - interval '24 hours'
                        OR (l.fetched_at IS NULL AND l.created_at < now() - interval '24 hours'))
                   AND NOT EXISTS (SELECT 1 FROM posts p WHERE p.preview_url = l.url
                                   AND p.deleted_at IS NULL AND p.removed_at IS NULL)
                 LIMIT @max_rows FOR UPDATE SKIP LOCKED)
    RETURNING image_file_id
)
SELECT f.object_key FROM stored_files f WHERE f.id IN (SELECT image_file_id FROM gone);

-- name: DeleteStoredFileReturningKey :one
DELETE FROM stored_files WHERE id = @id RETURNING object_key;
