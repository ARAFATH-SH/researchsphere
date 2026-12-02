package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/social/adapter/postgres/sqlcgen"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/social/domain"
)

// Post attachments (FR-8.7) and link previews (FR-8.8): the AttachmentStore and PreviewStore
// of the feed, on the same pool and transactions as its posts.

var (
	_ domain.AttachmentStore = (*FeedStore)(nil)
	_ domain.PreviewStore    = (*FeedStore)(nil)
)

// Stored file purposes of 000046.
const (
	purposeAttachment = "post_attachment"
	purposeDisplay    = "post_display"
	purposePreview    = "link_preview"
)

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func int4(p *int) pgtype.Int4 {
	if p == nil {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: int32(*p), Valid: true} //nolint:gosec // image sides are at most 8000
}

func intPtr(v pgtype.Int4) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int32)
	return &n
}

func uuids(ids []string) []pgtype.UUID {
	out := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		if u, ok := parseUUID(id); ok {
			out = append(out, u)
		}
	}
	return out
}

func (s *FeedStore) InsertUpload(ctx context.Context, u domain.PostUpload) (string, error) {
	user, ok := parseUUID(u.UserID)
	if !ok {
		return "", fmt.Errorf("insert upload: user %q is not a UUID", u.UserID)
	}
	id, err := s.q(ctx).InsertPostUpload(ctx, sqlcgen.InsertPostUploadParams{
		UserID: user, ObjectKey: u.ObjectKey, Kind: string(u.Kind), Name: u.Name, SizeBytes: u.Size, ExpiresAt: ts(u.ExpiresAt),
	})
	if err != nil {
		return "", fmt.Errorf("insert upload: %w", err)
	}
	return id.String(), nil
}

func (s *FeedStore) Upload(ctx context.Context, uploadID, userID string) (domain.PostUpload, error) {
	id, ok1 := parseUUID(uploadID)
	user, ok2 := parseUUID(userID)
	if !ok1 || !ok2 {
		return domain.PostUpload{}, domain.ErrNotFound
	}
	r, err := s.q(ctx).PostUpload(ctx, sqlcgen.PostUploadParams{ID: id, UserID: user})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PostUpload{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.PostUpload{}, fmt.Errorf("read upload: %w", err)
	}
	return domain.PostUpload{ID: r.ID.String(), UserID: r.UserID.String(), ObjectKey: r.ObjectKey,
		Kind: domain.AttachmentKind(r.Kind), Name: r.Name, Size: r.SizeBytes, ExpiresAt: r.ExpiresAt.Time}, nil
}

func (s *FeedStore) ClaimUpload(ctx context.Context, uploadID string) (bool, error) {
	id, ok := parseUUID(uploadID)
	if !ok {
		return false, nil
	}
	n, err := s.q(ctx).ClaimPostUpload(ctx, id)
	if err != nil {
		return false, fmt.Errorf("claim upload: %w", err)
	}
	return n == 1, nil
}

func (s *FeedStore) StorageUsed(ctx context.Context, userID string) (int64, error) {
	user, ok := parseUUID(userID)
	if !ok {
		return 0, nil
	}
	n, err := s.q(ctx).PostStorageUsed(ctx, user)
	if err != nil {
		return 0, fmt.Errorf("read storage used: %w", err)
	}
	return n, nil
}

func (s *FeedStore) PendingUploadBytes(ctx context.Context, userID string, since time.Time) (int64, error) {
	user, ok := parseUUID(userID)
	if !ok {
		return 0, nil
	}
	n, err := s.q(ctx).PendingPostUploadBytes(ctx, sqlcgen.PendingPostUploadBytesParams{UserID: user, Since: ts(since)})
	if err != nil {
		return 0, fmt.Errorf("read pending uploads: %w", err)
	}
	return n, nil
}

func (s *FeedStore) InsertAttachment(ctx context.Context, a domain.NewAttachment) error {
	file, ok1 := parseUUID(a.FileID)
	user, ok2 := parseUUID(a.UploaderID)
	if !ok1 || !ok2 {
		return fmt.Errorf("insert attachment: IDs are not UUIDs")
	}
	q := s.q(ctx)
	if err := q.InsertPostFile(ctx, sqlcgen.InsertPostFileParams{
		ID: file, OwnerUserID: user, Purpose: purposeAttachment, ObjectKey: a.ObjectKey, ContentType: a.ContentType,
		SizeBytes: a.Size, Width: int4(a.Width), Height: int4(a.Height), ScanStatus: string(domain.StatusPending),
	}); err != nil {
		return fmt.Errorf("insert attachment file: %w", err)
	}
	var display pgtype.UUID
	if d := a.Display; d != nil {
		var ok bool
		if display, ok = parseUUID(d.FileID); !ok {
			return fmt.Errorf("insert attachment: display ID is not a UUID")
		}
		w, h := d.Width, d.Height
		if err := q.InsertPostFile(ctx, sqlcgen.InsertPostFileParams{
			ID: display, OwnerUserID: user, Purpose: purposeDisplay, ObjectKey: d.ObjectKey, ContentType: d.ContentType,
			SizeBytes: d.Size, Width: int4(&w), Height: int4(&h), ScanStatus: string(domain.StatusClean),
		}); err != nil {
			return fmt.Errorf("insert display copy: %w", err)
		}
	}
	if err := q.InsertPostAttachment(ctx, sqlcgen.InsertPostAttachmentParams{
		FileID: file, UploaderID: user, DisplayFileID: display, Kind: string(a.Kind), Name: a.Name, ExpiresAt: ts(a.ExpiresAt),
	}); err != nil {
		return fmt.Errorf("insert attachment: %w", err)
	}
	return nil
}

func (s *FeedStore) Attachable(ctx context.Context, authorID, postID string, ids []string) ([]domain.Attachable, error) {
	author, ok := parseUUID(authorID)
	if !ok {
		return nil, nil
	}
	post, _ := parseUUID(postID) // "" is no post: only unattached ones
	rows, err := s.q(ctx).LockAttachable(ctx, sqlcgen.LockAttachableParams{Ids: uuids(ids), AuthorID: author, PostID: post})
	if err != nil {
		return nil, fmt.Errorf("lock attachments: %w", err)
	}
	out := make([]domain.Attachable, len(rows))
	for i, r := range rows {
		out[i] = domain.Attachable{ID: r.FileID.String(), Kind: domain.AttachmentKind(r.Kind)}
	}
	return out, nil
}

func (s *FeedStore) SetAttachments(ctx context.Context, postID string, ids []string) ([]string, error) {
	post, ok := parseUUID(postID)
	if !ok {
		return nil, domain.ErrNotFound
	}
	q := s.q(ctx)
	keep := uuids(ids)
	keys, err := q.DetachPostAttachments(ctx, sqlcgen.DetachPostAttachmentsParams{PostID: post, Keep: keep})
	if err != nil {
		return nil, fmt.Errorf("detach attachments: %w", err)
	}
	for i, id := range keep {
		if err := q.AttachToPost(ctx, sqlcgen.AttachToPostParams{
			PostID: post, Position: pgtype.Int2{Int16: int16(i), Valid: true}, FileID: id, //nolint:gosec // at most 4
		}); err != nil {
			return nil, fmt.Errorf("attach: %w", err)
		}
	}
	return keys, nil
}

func attachmentsOf(ctx context.Context, q *sqlcgen.Queries, posts []pgtype.UUID) (map[string][]domain.PostAttachment, error) {
	out := map[string][]domain.PostAttachment{}
	if len(posts) == 0 {
		return out, nil
	}
	rows, err := q.PostAttachmentsOf(ctx, posts)
	if err != nil {
		return nil, fmt.Errorf("read attachments: %w", err)
	}
	for _, r := range rows {
		a := domain.PostAttachment{
			ID: r.FileID.String(), Kind: domain.AttachmentKind(r.Kind), Name: r.Name, Size: r.SizeBytes,
			ContentType: r.ContentType, Status: domain.AttachmentStatus(r.ScanStatus),
		}
		if a.Kind == domain.AttachImage {
			a.Width, a.Height = intPtr(r.Width), intPtr(r.Height)
		}
		out[r.PostID.String()] = append(out[r.PostID.String()], a)
	}
	return out, nil
}

func (s *FeedStore) Attachments(ctx context.Context, postID string) ([]domain.PostAttachment, error) {
	post, ok := parseUUID(postID)
	if !ok {
		return []domain.PostAttachment{}, nil
	}
	byPost, err := attachmentsOf(ctx, s.q(ctx), []pgtype.UUID{post})
	if err != nil {
		return nil, err
	}
	if a := byPost[postID]; a != nil {
		return a, nil
	}
	return []domain.PostAttachment{}, nil
}

func attachmentFile(r sqlcgen.PostAttachmentFileRow) domain.AttachmentFile {
	return domain.AttachmentFile{
		ID: r.FileID.String(), Kind: domain.AttachmentKind(r.Kind), Name: r.Name, ContentType: r.ContentType,
		ObjectKey: r.ObjectKey, Status: domain.AttachmentStatus(r.ScanStatus), Size: r.SizeBytes,
		DisplayKey: r.DisplayKey, DisplayContentType: r.DisplayContentType,
	}
}

func (s *FeedStore) AttachmentFile(ctx context.Context, postID, fileID string) (domain.AttachmentFile, error) {
	post, ok1 := parseUUID(postID)
	file, ok2 := parseUUID(fileID)
	if !ok1 || !ok2 {
		return domain.AttachmentFile{}, domain.ErrNotFound
	}
	r, err := s.q(ctx).PostAttachmentFile(ctx, sqlcgen.PostAttachmentFileParams{PostID: post, FileID: file})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.AttachmentFile{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.AttachmentFile{}, fmt.Errorf("read attachment: %w", err)
	}
	return attachmentFile(r), nil
}

func (s *FeedStore) ReportAttachmentFile(ctx context.Context, adminID, reportID, fileID string) (domain.AttachmentFile, error) {
	admin, ok0 := parseUUID(adminID)
	report, ok1 := parseUUID(reportID)
	file, ok2 := parseUUID(fileID)
	if !ok0 || !ok1 || !ok2 {
		return domain.AttachmentFile{}, domain.ErrNotFound
	}
	q := s.q(ctx)
	r, err := q.ReportPostAttachmentFile(ctx, sqlcgen.ReportPostAttachmentFileParams{ReportID: report, FileID: file})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.AttachmentFile{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.AttachmentFile{}, fmt.Errorf("read reported attachment: %w", err)
	}
	if err := q.InsertPostAttachmentDownload(ctx, sqlcgen.InsertPostAttachmentDownloadParams{ReportID: report, FileID: file, AdminID: admin}); err != nil {
		return domain.AttachmentFile{}, fmt.Errorf("record download: %w", err)
	}
	return attachmentFile(sqlcgen.PostAttachmentFileRow(r)), nil
}

func (s *FeedStore) InfectedAttachment(ctx context.Context, fileID string) (domain.InfectedAttachment, bool, error) {
	file, ok := parseUUID(fileID)
	if !ok {
		return domain.InfectedAttachment{}, false, nil
	}
	q := s.q(ctx)
	r, err := q.InfectedPostAttachment(ctx, file)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.InfectedAttachment{}, false, nil
	}
	if err != nil {
		return domain.InfectedAttachment{}, false, fmt.Errorf("read infected attachment: %w", err)
	}
	if r.DisplayFileID.Valid {
		if err := q.DeleteStoredFile(ctx, r.DisplayFileID); err != nil {
			return domain.InfectedAttachment{}, false, fmt.Errorf("delete display copy: %w", err)
		}
	}
	return domain.InfectedAttachment{PostID: uuidPtr(r.PostID), DisplayKey: r.DisplayKey}, true, nil
}

func (s *FeedStore) ExpireUploads(ctx context.Context, limit int) (int, error) {
	n, err := s.q(ctx).ExpirePostUploads(ctx, int32(limit)) //nolint:gosec // a small batch size
	if err != nil {
		return 0, fmt.Errorf("expire uploads: %w", err)
	}
	return int(n), nil
}

func (s *FeedStore) ExpireAttachments(ctx context.Context, limit int) ([]string, error) {
	keys, err := s.q(ctx).ExpirePostAttachments(ctx, int32(limit)) //nolint:gosec // a small batch size
	if err != nil {
		return nil, fmt.Errorf("expire attachments: %w", err)
	}
	return keys, nil
}

func (s *FeedStore) EnsurePreview(ctx context.Context, url string) error {
	if err := s.q(ctx).EnsureLinkPreview(ctx, url); err != nil {
		return fmt.Errorf("queue preview: %w", err)
	}
	return nil
}

func (s *FeedStore) ClaimPreviews(ctx context.Context, limit int, lease time.Duration) ([]domain.PreviewJob, error) {
	rows, err := s.q(ctx).ClaimLinkPreviews(ctx, sqlcgen.ClaimLinkPreviewsParams{
		LeaseSeconds: lease.Seconds(), MaxRows: int32(limit), //nolint:gosec // a small batch size
	})
	if err != nil {
		return nil, fmt.Errorf("claim previews: %w", err)
	}
	out := make([]domain.PreviewJob, len(rows))
	for i, r := range rows {
		out[i] = domain.PreviewJob{ID: r.ID.String(), URL: r.Url, LeaseToken: r.LeaseToken.String()}
	}
	return out, nil
}

func (s *FeedStore) FinishPreview(ctx context.Context, job domain.PreviewJob, r domain.PreviewResult) (bool, []string, error) {
	id, ok1 := parseUUID(job.ID)
	token, ok2 := parseUUID(job.LeaseToken)
	if !ok1 || !ok2 {
		return false, nil, nil
	}
	q := s.q(ctx)
	old, err := q.LockLeasedPreview(ctx, sqlcgen.LockLeasedPreviewParams{ID: id, LeaseToken: token})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil, nil // the lease ran out and another worker has it
	}
	if err != nil {
		return false, nil, fmt.Errorf("lock preview: %w", err)
	}
	p := sqlcgen.FinishLinkPreviewParams{ID: id, Status: "failed"}
	if c := r.Card; c != nil {
		p.Status, p.Title, p.SiteName, p.Description = "ready", text(&c.Title), text(c.SiteName), text(c.Description)
		if r.Image != nil {
			p.ImageFileID, _ = parseUUID(r.Image.FileID)
		}
	}
	if err := q.FinishLinkPreview(ctx, p); err != nil {
		return false, nil, fmt.Errorf("finish preview: %w", err)
	}
	var keys []string
	if old.Valid && old != p.ImageFileID {
		gone, err := q.DeleteStoredFileReturningKey(ctx, old)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return false, nil, fmt.Errorf("delete old preview image: %w", err)
		}
		if gone != "" {
			keys = append(keys, gone)
		}
	}
	return true, keys, nil
}

func (s *FeedStore) InsertPreviewImage(ctx context.Context, img domain.StoredImage) error {
	id, ok := parseUUID(img.FileID)
	if !ok {
		return fmt.Errorf("insert preview image: ID is not a UUID")
	}
	w, h := img.Width, img.Height
	if err := s.q(ctx).InsertPostFile(ctx, sqlcgen.InsertPostFileParams{
		ID: id, Purpose: purposePreview, ObjectKey: img.ObjectKey, ContentType: img.ContentType, SizeBytes: img.Size,
		Width: int4(&w), Height: int4(&h), ScanStatus: string(domain.StatusClean),
	}); err != nil {
		return fmt.Errorf("insert preview image: %w", err)
	}
	return nil
}

func (s *FeedStore) DeletePreviewImage(ctx context.Context, fileID string) error {
	id, ok := parseUUID(fileID)
	if !ok {
		return nil
	}
	if err := s.q(ctx).DeleteStoredFile(ctx, id); err != nil {
		return fmt.Errorf("delete preview image: %w", err)
	}
	return nil
}

func (s *FeedStore) PreviewImageKey(ctx context.Context, postID string) (string, string, error) {
	post, ok := parseUUID(postID)
	if !ok {
		return "", "", domain.ErrNotFound
	}
	r, err := s.q(ctx).PostPreviewImageKey(ctx, post)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", domain.ErrNotFound
	}
	if err != nil {
		return "", "", fmt.Errorf("read preview image: %w", err)
	}
	return r.ObjectKey, r.ContentType, nil
}

func (s *FeedStore) PurgePreviews(ctx context.Context, limit int) ([]string, error) {
	keys, err := s.q(ctx).PurgeLinkPreviews(ctx, int32(limit)) //nolint:gosec // a small batch size
	if err != nil {
		return nil, fmt.Errorf("purge previews: %w", err)
	}
	return keys, nil
}
