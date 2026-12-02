package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/postgres"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/social/adapter/postgres/sqlcgen"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/social/domain"
)

// HybridEfSearch is the HNSW candidate list size of a meaning search, as in researcher and
// project search.
const HybridEfSearch = 100

// FeedStore implements domain.FeedStore. Writes run in the transaction the context carries.
type FeedStore struct {
	pool *pgxpool.Pool
}

var _ domain.FeedStore = (*FeedStore)(nil)

// NewFeedStore returns a FeedStore that uses pool.
func NewFeedStore(pool *pgxpool.Pool) *FeedStore {
	return &FeedStore{pool: pool}
}

func (s *FeedStore) q(ctx context.Context) *sqlcgen.Queries {
	return sqlcgen.New(postgres.Conn(ctx, s.pool))
}

// OwnsPublication holds the link FOR SHARE until the transaction ends.
func (s *FeedStore) OwnsPublication(ctx context.Context, userID, publicationID string) (bool, error) {
	u, ok1 := parseUUID(userID)
	p, ok2 := parseUUID(publicationID)
	if !ok1 || !ok2 {
		return false, nil
	}
	_, err := s.q(ctx).LockOwnedPublication(ctx, sqlcgen.LockOwnedPublicationParams{UserID: u, PublicationID: p})
	return found(err, "check publication")
}

// MemberOf holds the membership FOR SHARE until the transaction ends.
func (s *FeedStore) MemberOf(ctx context.Context, userID, projectID string) (bool, error) {
	u, ok1 := parseUUID(userID)
	p, ok2 := parseUUID(projectID)
	if !ok1 || !ok2 {
		return false, nil
	}
	_, err := s.q(ctx).LockMembership(ctx, sqlcgen.LockMembershipParams{UserID: u, ProjectID: p})
	return found(err, "check membership")
}

func found(err error, what string) (bool, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	return true, nil
}

// linkIDs splits a link into the two columns; the usecase has checked it.
func linkIDs(l *domain.LinkRef) (publication, project pgtype.UUID, err error) {
	if l == nil {
		return
	}
	id, ok := parseUUID(l.ID)
	if !ok {
		return publication, project, fmt.Errorf("link id %q is not a UUID", l.ID)
	}
	if l.Kind == domain.LinkPublication {
		return id, project, nil
	}
	return publication, id, nil
}

// CreatePost stores the post.
func (s *FeedStore) CreatePost(ctx context.Context, p domain.NewPost) (string, error) {
	author, ok := parseUUID(p.AuthorID)
	if !ok {
		return "", fmt.Errorf("create post: author %q is not a UUID", p.AuthorID)
	}
	pub, proj, err := linkIDs(p.Link)
	if err != nil {
		return "", err
	}
	id, err := s.q(ctx).InsertPost(ctx, sqlcgen.InsertPostParams{AuthorID: author, Body: p.Body, PublicationID: pub, ProjectID: proj,
		HasAttachments: p.HasAttachments, PreviewUrl: text(p.PreviewURL)})
	if err != nil {
		return "", fmt.Errorf("create post: %w", err)
	}
	return id.String(), nil
}

// LockOwnPost returns domain.ErrNotFound for another's post or one that is not live.
func (s *FeedStore) LockOwnPost(ctx context.Context, postID, authorID string) (domain.OwnPost, error) {
	id, ok1 := parseUUID(postID)
	author, ok2 := parseUUID(authorID)
	if !ok1 || !ok2 {
		return domain.OwnPost{}, domain.ErrNotFound
	}
	r, err := s.q(ctx).LockOwnPost(ctx, sqlcgen.LockOwnPostParams{ID: id, AuthorID: author})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.OwnPost{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.OwnPost{}, fmt.Errorf("lock post: %w", err)
	}
	p := domain.OwnPost{ID: r.ID.String(), AuthorID: r.AuthorID.String(), Body: r.Body, HasAttachments: r.HasAttachments}
	switch {
	case r.PublicationID.Valid:
		p.Link = &domain.LinkRef{Kind: domain.LinkPublication, ID: r.PublicationID.String()}
	case r.ProjectID.Valid:
		p.Link = &domain.LinkRef{Kind: domain.LinkProject, ID: r.ProjectID.String()}
	}
	return p, nil
}

// UpdatePost changes the text, the link and the preview address and marks the post edited.
func (s *FeedStore) UpdatePost(ctx context.Context, postID string, u domain.PostUpdate) error {
	id, ok := parseUUID(postID)
	if !ok {
		return domain.ErrNotFound
	}
	pub, proj, err := linkIDs(u.Link)
	if err != nil {
		return err
	}
	if err := s.q(ctx).UpdatePost(ctx, sqlcgen.UpdatePostParams{ID: id, Body: u.Body, PublicationID: pub, ProjectID: proj,
		HasAttachments: u.HasAttachments, PreviewUrl: text(u.PreviewURL)}); err != nil {
		return fmt.Errorf("update post: %w", err)
	}
	return nil
}

// DeletePost marks the post deleted.
func (s *FeedStore) DeletePost(ctx context.Context, postID string) error {
	id, ok := parseUUID(postID)
	if !ok {
		return domain.ErrNotFound
	}
	if err := s.q(ctx).SoftDeletePost(ctx, id); err != nil {
		return fmt.Errorf("delete post: %w", err)
	}
	return nil
}

// Posts keeps the order of ids; IDs that are not UUIDs, and posts the viewer may not see,
// are left out.
func (s *FeedStore) Posts(ctx context.Context, viewerID string, ids []string) ([]domain.Post, error) {
	viewer, ok := parseUUID(viewerID)
	if !ok {
		return []domain.Post{}, nil
	}
	uids := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		if u, ok := parseUUID(id); ok {
			uids = append(uids, u)
		}
	}
	return s.cards(ctx, s.q(ctx), viewer, uids)
}

func (s *FeedStore) cards(ctx context.Context, q *sqlcgen.Queries, viewer pgtype.UUID, ids []pgtype.UUID) ([]domain.Post, error) {
	out := make([]domain.Post, 0, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.PostCards(ctx, sqlcgen.PostCardsParams{ViewerID: viewer, Ids: ids})
	if err != nil {
		return nil, fmt.Errorf("read posts: %w", err)
	}
	byID := make(map[[16]byte]sqlcgen.PostCardsRow, len(rows))
	for _, r := range rows {
		byID[r.ID.Bytes] = r
	}
	for _, id := range ids {
		r, ok := byID[id.Bytes]
		if !ok {
			continue
		}
		delete(byID, id.Bytes) // an ID asked twice appears once
		p := domain.Post{
			ID: r.ID.String(), Body: r.Body, CreatedAt: r.CreatedAt.Time, EditedAt: timePtr(r.EditedAt),
			Author:    person(r.AuthorID, r.AuthorName, r.AuthorHeadline, r.AuthorInstitution, r.AuthorPhoto),
			LikeCount: int(r.LikeCount), LikedByMe: r.LikedByMe, CommentCount: int(r.CommentCount),
		}
		if r.LinkKind != "" && r.LinkTitle != "" && r.LinkID.Valid {
			p.Link = &domain.PostLink{Kind: domain.LinkKind(r.LinkKind), ID: r.LinkID.String(), Title: r.LinkTitle}
		}
		if r.PreviewTitle.Valid && r.PreviewUrl.Valid {
			p.Preview = &domain.LinkPreview{URL: r.PreviewUrl.String, Title: r.PreviewTitle.String,
				SiteName: textPtr(r.PreviewSiteName), Description: textPtr(r.PreviewDescription), HasImage: r.PreviewHasImage}
		}
		out = append(out, p)
	}
	if err := s.withAttachments(ctx, q, out); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].HideUnscannedFrom(viewer.String())
	}
	return out, nil
}

// withAttachments fills in the posts' attachments, in order.
func (s *FeedStore) withAttachments(ctx context.Context, q *sqlcgen.Queries, posts []domain.Post) error {
	if len(posts) == 0 {
		return nil
	}
	ids := make([]pgtype.UUID, 0, len(posts))
	for _, p := range posts {
		if u, ok := parseUUID(p.ID); ok {
			ids = append(ids, u)
		}
	}
	byPost, err := attachmentsOf(ctx, q, ids)
	if err != nil {
		return err
	}
	for i := range posts {
		posts[i].Attachments = byPost[posts[i].ID]
		if posts[i].Attachments == nil {
			posts[i].Attachments = []domain.PostAttachment{}
		}
	}
	return nil
}

// cursorParams turns a cursor into query parameters; a cursor whose ID is not a UUID is
// domain.ErrInvalidCursor.
func cursorParams(after *domain.Cursor) (has bool, at pgtype.Timestamptz, id pgtype.UUID, err error) {
	if after == nil {
		return false, at, id, nil
	}
	u, ok := parseUUID(after.ID)
	if !ok {
		return false, at, id, domain.ErrInvalidCursor
	}
	return true, pgtype.Timestamptz{Time: after.At, Valid: true}, u, nil
}

// readOnly runs fn in a read-only snapshot, so a page's IDs and cards agree.
func (s *FeedStore) readOnly(ctx context.Context, fn func(q *sqlcgen.Queries) error) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly},
		func(tx pgx.Tx) error { return fn(sqlcgen.New(tx)) })
}

// Feed reads the IDs and then the cards in one snapshot.
func (s *FeedStore) Feed(ctx context.Context, viewerID string, after *domain.Cursor, limit int) ([]domain.Post, error) {
	viewer, ok := parseUUID(viewerID)
	if !ok {
		return []domain.Post{}, nil
	}
	has, at, cid, err := cursorParams(after)
	if err != nil {
		return nil, err
	}
	var out []domain.Post
	err = s.readOnly(ctx, func(q *sqlcgen.Queries) error {
		ids, err := q.FeedPostIDs(ctx, sqlcgen.FeedPostIDsParams{ViewerID: viewer, HasCursor: has, CursorAt: at, CursorID: cid, Lim: clamp(limit)})
		if err != nil {
			return fmt.Errorf("list feed: %w", err)
		}
		out, err = s.cards(ctx, q, viewer, ids)
		return err
	})
	return out, err
}

// UserPosts is empty for an author ID that is not a UUID.
func (s *FeedStore) UserPosts(ctx context.Context, viewerID, authorID string, after *domain.Cursor, limit int) ([]domain.Post, error) {
	viewer, ok1 := parseUUID(viewerID)
	author, ok2 := parseUUID(authorID)
	has, at, cid, err := cursorParams(after)
	if err != nil {
		return nil, err
	}
	if !ok1 || !ok2 {
		return []domain.Post{}, nil
	}
	var out []domain.Post
	err = s.readOnly(ctx, func(q *sqlcgen.Queries) error {
		ids, err := q.UserPostIDs(ctx, sqlcgen.UserPostIDsParams{AuthorID: author, ViewerID: viewer, HasCursor: has, CursorAt: at, CursorID: cid, Lim: clamp(limit)})
		if err != nil {
			return fmt.Errorf("list user posts: %w", err)
		}
		out, err = s.cards(ctx, q, viewer, ids)
		return err
	})
	return out, err
}

// AuthorOf returns domain.ErrNotFound for a post the viewer may not see.
func (s *FeedStore) AuthorOf(ctx context.Context, viewerID, postID string) (string, error) {
	viewer, ok1 := parseUUID(viewerID)
	post, ok2 := parseUUID(postID)
	if !ok1 || !ok2 {
		return "", domain.ErrNotFound
	}
	a, err := s.q(ctx).VisiblePostAuthor(ctx, sqlcgen.VisiblePostAuthorParams{PostID: post, ViewerID: viewer})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", domain.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("find post: %w", err)
	}
	return a.String(), nil
}

// Like is idempotent.
func (s *FeedStore) Like(ctx context.Context, postID, userID string) (bool, error) {
	post, ok1 := parseUUID(postID)
	user, ok2 := parseUUID(userID)
	if !ok1 || !ok2 {
		return false, domain.ErrNotFound
	}
	n, err := s.q(ctx).InsertLike(ctx, sqlcgen.InsertLikeParams{PostID: post, UserID: user})
	if err != nil {
		return false, fmt.Errorf("like post: %w", err)
	}
	return n > 0, nil
}

// Unlike is idempotent.
func (s *FeedStore) Unlike(ctx context.Context, postID, userID string) (bool, error) {
	post, ok1 := parseUUID(postID)
	user, ok2 := parseUUID(userID)
	if !ok1 || !ok2 {
		return false, domain.ErrNotFound
	}
	n, err := s.q(ctx).DeleteLike(ctx, sqlcgen.DeleteLikeParams{PostID: post, UserID: user})
	if err != nil {
		return false, fmt.Errorf("unlike post: %w", err)
	}
	return n > 0, nil
}

// Likes counts as PostCards does.
func (s *FeedStore) Likes(ctx context.Context, postID, viewerID string) (domain.Likes, error) {
	post, ok1 := parseUUID(postID)
	viewer, ok2 := parseUUID(viewerID)
	if !ok1 || !ok2 {
		return domain.Likes{}, domain.ErrNotFound
	}
	r, err := s.q(ctx).PostLikes(ctx, sqlcgen.PostLikesParams{PostID: post, ViewerID: viewer})
	if err != nil {
		return domain.Likes{}, fmt.Errorf("count likes: %w", err)
	}
	return domain.Likes{Count: int(r.LikeCount), LikedByMe: r.LikedByMe}, nil
}

// CreateComment stores the comment.
func (s *FeedStore) CreateComment(ctx context.Context, postID, authorID, body string) (string, error) {
	post, ok1 := parseUUID(postID)
	author, ok2 := parseUUID(authorID)
	if !ok1 || !ok2 {
		return "", domain.ErrNotFound
	}
	id, err := s.q(ctx).InsertComment(ctx, sqlcgen.InsertCommentParams{PostID: post, AuthorID: author, Body: body})
	if err != nil {
		return "", fmt.Errorf("create comment: %w", err)
	}
	return id.String(), nil
}

func (s *FeedStore) comments(ctx context.Context, viewerID, postID string, after *domain.Cursor, only *string, limit int) ([]domain.Comment, error) {
	viewer, ok1 := parseUUID(viewerID)
	post, ok2 := parseUUID(postID)
	has, at, cid, err := cursorParams(after)
	if err != nil {
		return nil, err
	}
	if !ok1 || !ok2 {
		return []domain.Comment{}, nil
	}
	p := sqlcgen.CommentCardsParams{ViewerID: viewer, PostID: post, HasCursor: has, CursorAt: at, CursorID: cid, Lim: clamp(limit)}
	if only != nil {
		id, ok := parseUUID(*only)
		if !ok {
			return []domain.Comment{}, nil
		}
		p.HasID, p.OnlyID = true, id
	}
	rows, err := s.q(ctx).CommentCards(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("list comments: %w", err)
	}
	out := make([]domain.Comment, len(rows))
	for i, r := range rows {
		out[i] = domain.Comment{
			ID: r.ID.String(), PostID: r.PostID.String(), Body: r.Body, CreatedAt: r.CreatedAt.Time, CanDelete: r.CanDelete,
			Author: person(r.AuthorID, r.AuthorName, r.AuthorHeadline, r.AuthorInstitution, r.AuthorPhoto),
		}
	}
	return out, nil
}

// Comments lists the post's comments; the usecase has checked the post.
func (s *FeedStore) Comments(ctx context.Context, viewerID, postID string, after *domain.Cursor, limit int) ([]domain.Comment, error) {
	return s.comments(ctx, viewerID, postID, after, nil, limit)
}

// Comment checks the post, then reads the one comment.
func (s *FeedStore) Comment(ctx context.Context, viewerID, postID, commentID string) (domain.Comment, error) {
	if _, err := s.AuthorOf(ctx, viewerID, postID); err != nil {
		return domain.Comment{}, err
	}
	items, err := s.comments(ctx, viewerID, postID, nil, &commentID, 1)
	if err != nil {
		return domain.Comment{}, err
	}
	if len(items) == 0 {
		return domain.Comment{}, domain.ErrNotFound
	}
	return items[0], nil
}

// LockComment returns domain.ErrNotFound unless the comment and its post are live.
func (s *FeedStore) LockComment(ctx context.Context, postID, commentID string) (domain.CommentTarget, error) {
	post, ok1 := parseUUID(postID)
	id, ok2 := parseUUID(commentID)
	if !ok1 || !ok2 {
		return domain.CommentTarget{}, domain.ErrNotFound
	}
	r, err := s.q(ctx).LockComment(ctx, sqlcgen.LockCommentParams{ID: id, PostID: post})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.CommentTarget{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.CommentTarget{}, fmt.Errorf("lock comment: %w", err)
	}
	return domain.CommentTarget{ID: r.ID.String(), PostID: r.PostID.String(), AuthorID: r.AuthorID.String(), PostAuthorID: r.PostAuthorID.String()}, nil
}

// DeleteComment marks the comment deleted.
func (s *FeedStore) DeleteComment(ctx context.Context, commentID string) error {
	id, ok := parseUUID(commentID)
	if !ok {
		return domain.ErrNotFound
	}
	if err := s.q(ctx).SoftDeleteComment(ctx, id); err != nil {
		return fmt.Errorf("delete comment: %w", err)
	}
	return nil
}

// CreateReport maps the open-report index to domain.ErrAlreadyReported.
func (s *FeedStore) CreateReport(ctx context.Context, r domain.NewPostReport) (domain.ReportReceipt, error) {
	post, ok1 := parseUUID(r.PostID)
	reporter, ok2 := parseUUID(r.ReporterID)
	if !ok1 || !ok2 {
		return domain.ReportReceipt{}, domain.ErrNotFound
	}
	var comment pgtype.UUID
	if r.CommentID != nil {
		c, ok := parseUUID(*r.CommentID)
		if !ok {
			return domain.ReportReceipt{}, domain.ErrNotFound
		}
		comment = c
	}
	row, err := s.q(ctx).InsertPostReport(ctx, sqlcgen.InsertPostReportParams{
		PostID: post, CommentID: comment, ReporterID: reporter, Reason: r.Reason, Details: text(r.Details),
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "post_reports_open_uq" {
		return domain.ReportReceipt{}, domain.ErrAlreadyReported
	}
	if err != nil {
		return domain.ReportReceipt{}, fmt.Errorf("create post report: %w", err)
	}
	return domain.ReportReceipt{ID: row.ID.String(), CreatedAt: row.CreatedAt.Time}, nil
}

// ListReports reads a page and its total in one snapshot.
func (s *FeedStore) ListReports(ctx context.Context, resolved bool, limit, offset int) ([]domain.PostReport, int, error) {
	var (
		items []domain.PostReport
		total int64
	)
	err := s.readOnly(ctx, func(q *sqlcgen.Queries) error {
		rows, err := q.PostReports(ctx, sqlcgen.PostReportsParams{Resolved: resolved, Lim: clamp(limit), Off: clamp(offset)})
		if err != nil {
			return err
		}
		items = make([]domain.PostReport, len(rows))
		for i, r := range rows {
			items[i] = postReport(r)
		}
		total, err = q.CountPostReports(ctx, resolved)
		return err
	})
	if err != nil {
		return nil, 0, fmt.Errorf("list post reports: %w", err)
	}
	return items, int(total), nil
}

// Report returns domain.ErrNotFound for an unknown ID.
func (s *FeedStore) Report(ctx context.Context, reportID string) (domain.PostReportDetail, error) {
	id, ok := parseUUID(reportID)
	if !ok {
		return domain.PostReportDetail{}, domain.ErrNotFound
	}
	rows, err := s.q(ctx).PostReports(ctx, sqlcgen.PostReportsParams{HasID: true, OnlyID: id, Lim: 1})
	if err != nil {
		return domain.PostReportDetail{}, fmt.Errorf("read post report: %w", err)
	}
	if len(rows) == 0 {
		return domain.PostReportDetail{}, domain.ErrNotFound
	}
	r := rows[0]
	d := domain.PostReportDetail{
		Report: postReport(r),
		Post: domain.ReportedContent{
			ID: r.PostID.String(), Body: r.PostBody, CreatedAt: r.PostCreatedAt.Time, EditedAt: timePtr(r.PostEditedAt),
			DeletedAt: timePtr(r.PostDeletedAt), RemovedAt: timePtr(r.PostRemovedAt), RemovalReason: textPtr(r.PostRemovalReason),
		},
	}
	if r.CommentID.Valid {
		d.Comment = &domain.ReportedContent{
			ID: r.CommentID.String(), Body: r.CommentBody.String, CreatedAt: r.CommentCreatedAt.Time,
			DeletedAt: timePtr(r.CommentDeletedAt), RemovedAt: timePtr(r.CommentRemovedAt), RemovalReason: textPtr(r.CommentRemovalReason),
		}
	}
	byPost, err := attachmentsOf(ctx, s.q(ctx), []pgtype.UUID{r.PostID})
	if err != nil {
		return domain.PostReportDetail{}, err
	}
	d.Attachments = byPost[r.PostID.String()]
	if d.Attachments == nil {
		d.Attachments = []domain.PostAttachment{}
	}
	return d, nil
}

func postReport(r sqlcgen.PostReportsRow) domain.PostReport {
	p := domain.PostReport{
		ID: r.ID.String(), PostID: r.PostID.String(), CommentID: uuidPtr(r.CommentID), Resolved: r.ResolvedAt.Valid,
		Reason: r.Reason, Details: textPtr(r.Details), CreatedAt: r.CreatedAt.Time,
		Outcome: textPtr(r.Outcome), Note: textPtr(r.ResolutionNote), ResolvedAt: timePtr(r.ResolvedAt),
		Reporter: domain.ReportPerson{Person: domain.Person{UserID: r.ReporterID.String(), FullName: r.ReporterName,
			Headline: textPtr(r.ReporterHeadline), PhotoFileID: uuidPtr(r.ReporterPhoto)}, Admin: r.ReporterAdmin},
		Author: domain.ReportPerson{Person: domain.Person{UserID: r.AuthorID.String(), FullName: r.AuthorName,
			Headline: textPtr(r.AuthorHeadline), PhotoFileID: uuidPtr(r.AuthorPhoto)}, Admin: r.AuthorAdmin},
	}
	return p
}

// LockReport returns domain.ErrNotFound for an unknown ID.
func (s *FeedStore) LockReport(ctx context.Context, reportID string) (domain.PostReport, error) {
	id, ok := parseUUID(reportID)
	if !ok {
		return domain.PostReport{}, domain.ErrNotFound
	}
	r, err := s.q(ctx).LockPostReport(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PostReport{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.PostReport{}, fmt.Errorf("lock post report: %w", err)
	}
	return domain.PostReport{ID: r.ID.String(), PostID: r.PostID.String(), CommentID: uuidPtr(r.CommentID), Resolved: r.ResolvedAt.Valid}, nil
}

// ResolveReport closes an open report.
func (s *FeedStore) ResolveReport(ctx context.Context, reportID, adminID, outcome string, note *string) error {
	id, ok1 := parseUUID(reportID)
	admin, ok2 := parseUUID(adminID)
	if !ok1 || !ok2 {
		return domain.ErrNotFound
	}
	err := s.q(ctx).ResolvePostReport(ctx, sqlcgen.ResolvePostReportParams{
		ID: id, AdminID: admin, Outcome: pgtype.Text{String: outcome, Valid: true}, Note: text(note),
	})
	if err != nil {
		return fmt.Errorf("resolve post report: %w", err)
	}
	return nil
}

// ContentAuthor returns domain.ErrNotFound for a deleted or unknown item.
func (s *FeedStore) ContentAuthor(ctx context.Context, kind domain.ContentKind, id string) (string, bool, error) {
	uid, ok := parseUUID(id)
	if !ok {
		return "", false, domain.ErrNotFound
	}
	var (
		author  pgtype.UUID
		removed bool
		err     error
	)
	switch kind {
	case domain.ContentPost:
		var r sqlcgen.PostForRemovalRow
		r, err = s.q(ctx).PostForRemoval(ctx, uid)
		author, removed = r.AuthorID, r.Removed
	case domain.ContentComment:
		var r sqlcgen.CommentForRemovalRow
		r, err = s.q(ctx).CommentForRemoval(ctx, uid)
		author, removed = r.AuthorID, r.Removed
	default:
		return "", false, fmt.Errorf("content kind %q", kind)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, domain.ErrNotFound
	}
	if err != nil {
		return "", false, fmt.Errorf("find %s: %w", kind, err)
	}
	return author.String(), removed, nil
}

// RemoveContent is false when the item is not live.
func (s *FeedStore) RemoveContent(ctx context.Context, kind domain.ContentKind, id, adminID, reason string) (bool, error) {
	uid, ok1 := parseUUID(id)
	admin, ok2 := parseUUID(adminID)
	if !ok1 || !ok2 {
		return false, domain.ErrNotFound
	}
	r := pgtype.Text{String: reason, Valid: true}
	var (
		n   int64
		err error
	)
	switch kind {
	case domain.ContentPost:
		n, err = s.q(ctx).RemovePost(ctx, sqlcgen.RemovePostParams{ID: uid, AdminID: admin, Reason: r})
	case domain.ContentComment:
		n, err = s.q(ctx).RemoveComment(ctx, sqlcgen.RemoveCommentParams{ID: uid, AdminID: admin, Reason: r})
	default:
		return false, fmt.Errorf("content kind %q", kind)
	}
	if err != nil {
		return false, fmt.Errorf("remove %s: %w", kind, err)
	}
	return n > 0, nil
}

// RemovalReasons leaves out IDs that are not UUIDs.
func (s *FeedStore) RemovalReasons(ctx context.Context, userID string, ids []string) (map[string]string, error) {
	user, ok := parseUUID(userID)
	if !ok {
		return map[string]string{}, nil
	}
	uids := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		if u, ok := parseUUID(id); ok {
			uids = append(uids, u)
		}
	}
	rows, err := s.q(ctx).RemovalReasons(ctx, sqlcgen.RemovalReasonsParams{Ids: uids, UserID: user})
	if err != nil {
		return nil, fmt.Errorf("read removal reasons: %w", err)
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.ID.String()] = r.Reason
	}
	return out, nil
}

// containsPattern is the ILIKE pattern of text anywhere in a value, passed as a parameter.
func containsPattern(text string) string {
	return "%" + likeEscaper.Replace(text) + "%"
}

// SearchKeyword reads a page, its cards and the total in one snapshot.
func (s *FeedStore) SearchKeyword(ctx context.Context, sq domain.PostSearchQuery) ([]domain.Post, int, error) {
	viewer, ok := parseUUID(sq.ViewerID)
	if !ok {
		return []domain.Post{}, 0, nil
	}
	pattern := containsPattern(sq.Q)
	var (
		out   []domain.Post
		total int64
	)
	err := s.readOnly(ctx, func(q *sqlcgen.Queries) error {
		ids, err := q.SearchPostIDs(ctx, sqlcgen.SearchPostIDsParams{Pattern: pattern, ViewerID: viewer, Lim: clamp(sq.Limit), Off: clamp(sq.Offset)})
		if err != nil {
			return err
		}
		if out, err = s.cards(ctx, q, viewer, ids); err != nil {
			return err
		}
		total, err = q.CountSearchPosts(ctx, sqlcgen.CountSearchPostsParams{Pattern: pattern, ViewerID: viewer})
		return err
	})
	if err != nil {
		return nil, 0, fmt.Errorf("search posts: %w", err)
	}
	return out, int(total), nil
}

// KeywordCandidates returns the first limit keyword results.
func (s *FeedStore) KeywordCandidates(ctx context.Context, viewerID, q string, limit int) ([]string, error) {
	viewer, ok := parseUUID(viewerID)
	if !ok {
		return nil, nil
	}
	ids, err := s.q(ctx).SearchPostIDs(ctx, sqlcgen.SearchPostIDsParams{Pattern: containsPattern(q), ViewerID: viewer, Lim: clamp(limit)})
	if err != nil {
		return nil, fmt.Errorf("list keyword candidates: %w", err)
	}
	return strs(ids), nil
}

// MeaningCandidates runs in a transaction of its own, so the HNSW settings stay local to it.
func (s *FeedStore) MeaningCandidates(ctx context.Context, viewerID string, v domain.QueryVector, limit int) ([]string, error) {
	viewer, ok := parseUUID(viewerID)
	if !ok {
		return nil, nil
	}
	var ids []pgtype.UUID
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlcgen.New(tx)
		if err := q.SetPostHNSWIterativeScan(ctx); err != nil {
			return err
		}
		if err := q.SetPostHNSWEfSearch(ctx, strconv.Itoa(HybridEfSearch)); err != nil {
			return err
		}
		var err error
		ids, err = q.SemanticPostIDs(ctx, sqlcgen.SemanticPostIDsParams{Embedding: vectorText(v.Values), Model: v.Model, ViewerID: viewer, Lim: clamp(limit)})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("list meaning candidates: %w", err)
	}
	return strs(ids), nil
}

func strs(ids []pgtype.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}

// vectorText is the pgvector text form of v, passed as a parameter.
func vectorText(v []float32) string {
	var b strings.Builder
	b.Grow(len(v) * 12)
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(x), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String()
}

func timePtr(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

func text(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *s, Valid: true}
}
