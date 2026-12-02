package usecase

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/social/domain"
)

// Post attachments (FR-8.7; docs/decisions.md 2026-12-03). The file goes from the browser
// straight to storage with a presigned POST; CompleteUpload reads what arrived, checks it by
// its content, strips an image's metadata but its Orientation, makes its display copy and
// records it, pending its malware scan. createPost and updatePost attach it.
const (
	// MaxPostAttachments is the most images a post may have; a post has at most 1 file.
	MaxPostAttachments = 4
	MaxPostFiles       = 1
	// AttachmentUploadPostExpiry is how long the presigned POST works, AttachmentUploadExpiry
	// how long the upload may be confirmed, and AttachmentExpiry how long a confirmed
	// attachment waits to be attached before the sweep deletes it.
	AttachmentUploadPostExpiry = 15 * time.Minute
	AttachmentUploadExpiry     = time.Hour
	AttachmentExpiry           = 24 * time.Hour
	// DownloadExpiry is how long a download URL works, as for message attachments.
	DownloadExpiry  = 5 * time.Minute
	UploadWindow    = time.Hour
	UploadDayWindow = 24 * time.Hour
	// MaxAttachmentName is the longest display name, extension included.
	MaxAttachmentName = 200
	// SweepBatch is how many expired uploads or attachments one sweep deletes.
	SweepBatch = 500
)

// checkAttachmentIDs checks the IDs a post is to have: at most MaxPostAttachments, each a
// UUID, no repeats; and that attachments are on.
func (s *FeedService) checkAttachmentIDs(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if s.d.Attachments.Store == nil || s.d.Attachments.Objects == nil || len(ids) > MaxPostAttachments {
		return domain.ErrInvalidAttachment
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		id = strings.ToLower(id)
		if !isUUID(id) || seen[id] {
			return domain.ErrInvalidAttachment
		}
		seen[id] = true
	}
	return nil
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !isHex(c) {
				return false
			}
		}
	}
	return true
}

func isHex(c rune) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// attach makes ids the post's attachments, in the write's transaction: every one must be
// the author's, not refused by the scan, and unattached (or already on this post); at most 4
// images or exactly 1 file, never both.
func (s *FeedService) attach(ctx context.Context, authorID, postID string, ids []string, isNew bool) error {
	a := s.d.Attachments
	if len(ids) > 0 && a.Store == nil {
		return domain.ErrInvalidAttachment
	}
	if a.Store == nil {
		return nil
	}
	owner := postID
	if isNew {
		owner = "" // nothing is on a new post yet
	}
	rows, err := a.Store.Attachable(ctx, authorID, owner, ids)
	if err != nil {
		return err
	}
	if len(rows) != len(ids) {
		return domain.ErrInvalidAttachment
	}
	images, files := 0, 0
	for _, r := range rows {
		if r.Kind == domain.AttachImage {
			images++
		} else {
			files++
		}
	}
	if images > MaxPostAttachments || files > MaxPostFiles || (images > 0 && files > 0) {
		return domain.ErrInvalidAttachment
	}
	keys, err := a.Store.SetAttachments(ctx, postID, ids)
	if err != nil {
		return err
	}
	a.Remover.RemoveAfterCommit(ctx, keys)
	return nil
}

func (s *FeedService) attachmentsOn() error {
	if s.d.Attachments.Store == nil || s.d.Attachments.Objects == nil || s.d.Attachments.Files == nil {
		return domain.ErrAttachmentsOff
	}
	return nil
}

func (s *FeedService) maxBytes(kind domain.AttachmentKind) int64 {
	if kind == domain.AttachImage {
		return s.d.Attachments.Limits.ImageMaxBytes
	}
	return s.d.Attachments.Limits.FileMaxBytes
}

// StartUpload starts an upload straight to storage. Errors, in order: *SuspendedError;
// *InvalidFieldError (kind, name, size); *RateLimitedError (uploads an hour, bytes a day);
// *FileTooLargeError; *StorageLimitError.
func (s *FeedService) StartUpload(ctx context.Context, userID string, in domain.UploadStart) (domain.UploadTicket, error) {
	if err := s.attachmentsOn(); err != nil {
		return domain.UploadTicket{}, err
	}
	if err := s.refuseSuspended(ctx, userID); err != nil {
		return domain.UploadTicket{}, err
	}
	if in.Kind != domain.AttachImage && in.Kind != domain.AttachFile {
		return domain.UploadTicket{}, &domain.InvalidFieldError{Field: "kind"}
	}
	name, ok := CleanFileName(in.Name)
	if !ok {
		return domain.UploadTicket{}, &domain.InvalidFieldError{Field: "name"}
	}
	if in.Size < 1 {
		return domain.UploadTicket{}, &domain.InvalidFieldError{Field: "size"}
	}
	a := s.d.Attachments
	if err := s.checkLimit(ctx, a.Uploads, userID, a.Limits.UploadsPerHour); err != nil {
		return domain.UploadTicket{}, err
	}
	used, left, err := a.UploadBytes.Used(ctx, userID)
	switch {
	case err != nil:
		s.d.Logger.WarnContext(ctx, "upload byte limit unavailable, allowing the upload", slog.Any("error", err))
	case int64(used)+in.Size > a.Limits.BytesPerDay:
		return domain.UploadTicket{}, &domain.RateLimitedError{RetryAfter: left}
	}
	if limit := s.maxBytes(in.Kind); in.Size > limit {
		return domain.UploadTicket{}, &domain.FileTooLargeError{LimitBytes: limit}
	}
	now := s.d.Now()
	if err := s.checkStorage(ctx, userID, in.Size, now.Add(-AttachmentUploadPostExpiry)); err != nil {
		return domain.UploadTicket{}, err
	}
	random, err := newID()
	if err != nil {
		return domain.UploadTicket{}, err
	}
	key := "posts/uploads/" + userID + "/" + random
	post, err := a.Objects.PresignPost(ctx, key, in.Size, AttachmentUploadPostExpiry)
	if err != nil {
		return domain.UploadTicket{}, fmt.Errorf("start upload: %w", err)
	}
	id, err := a.Store.InsertUpload(ctx, domain.PostUpload{
		UserID: userID, ObjectKey: key, Kind: in.Kind, Name: name, Size: in.Size, ExpiresAt: now.Add(AttachmentUploadExpiry),
	})
	if err != nil {
		return domain.UploadTicket{}, err
	}
	if err := a.UploadBytes.RecordN(ctx, userID, in.Size, UploadDayWindow); err != nil {
		s.d.Logger.WarnContext(ctx, "upload bytes not recorded", slog.Any("error", err))
	}
	return domain.UploadTicket{ID: id, PresignedPost: post}, nil
}

// checkStorage refuses size more bytes when the user's attachments, and the uploads started
// after since (none when zero), leave no room.
func (s *FeedService) checkStorage(ctx context.Context, userID string, size int64, since time.Time) error {
	a := s.d.Attachments
	used, err := a.Store.StorageUsed(ctx, userID)
	if err != nil {
		return err
	}
	if !since.IsZero() {
		pending, err := a.Store.PendingUploadBytes(ctx, userID, since)
		if err != nil {
			return err
		}
		used += pending
	}
	if used+size > a.Limits.StoragePerUser {
		return &domain.StorageLimitError{UsedBytes: used, LimitBytes: a.Limits.StoragePerUser}
	}
	return nil
}

// CompleteUpload records what the browser sent for an upload the user started. Errors, in
// order: *SuspendedError; ErrNotFound (unknown, expired, completed or another's);
// ErrUploadIncomplete; *FileTooLargeError; ErrUnsupportedType, ErrTypeMismatch,
// ErrInvalidImage; then in the transaction ErrNotFound (completed meanwhile) and
// *StorageLimitError.
func (s *FeedService) CompleteUpload(ctx context.Context, userID, uploadID string) (domain.PostAttachment, error) {
	if err := s.attachmentsOn(); err != nil {
		return domain.PostAttachment{}, err
	}
	if err := s.refuseSuspended(ctx, userID); err != nil {
		return domain.PostAttachment{}, err
	}
	a := s.d.Attachments
	up, err := a.Store.Upload(ctx, uploadID, userID)
	if err != nil {
		return domain.PostAttachment{}, err
	}
	limit := s.maxBytes(up.Kind)
	obj, err := a.Objects.Stat(ctx, up.ObjectKey)
	if errors.Is(err, domain.ErrObjectMissing) {
		return domain.PostAttachment{}, domain.ErrUploadIncomplete
	}
	if err != nil {
		return domain.PostAttachment{}, fmt.Errorf("complete upload: %w", err)
	}
	if obj.Size > limit || obj.Size > up.Size {
		return domain.PostAttachment{}, &domain.FileTooLargeError{LimitBytes: limit}
	}
	data, err := s.readObject(ctx, up.ObjectKey, obj, limit)
	if err != nil {
		return domain.PostAttachment{}, err
	}
	prepared, err := a.Files.Prepare(ctx, data, up.Kind)
	if err != nil {
		return domain.PostAttachment{}, err
	}

	fileID, err := newID()
	if err != nil {
		return domain.PostAttachment{}, err
	}
	na := domain.NewAttachment{
		FileID: fileID, UploaderID: userID, Kind: up.Kind, Name: withExtension(up.Name, prepared.Extensions),
		ObjectKey: "posts/" + userID + "/attachments/" + fileID, ContentType: prepared.ContentType,
		Size: int64(len(prepared.Data)), ExpiresAt: s.d.Now().Add(AttachmentExpiry),
	}
	if up.Kind == domain.AttachImage {
		w, h := prepared.Width, prepared.Height
		na.Width, na.Height = &w, &h
	}
	keys := []string{na.ObjectKey}
	if d := prepared.Display; d != nil {
		displayID, err := newID()
		if err != nil {
			return domain.PostAttachment{}, err
		}
		na.Display = &domain.StoredImage{FileID: displayID, ObjectKey: "posts/" + userID + "/attachments/" + displayID,
			ContentType: d.ContentType, Size: int64(len(d.Data)), Width: d.Width, Height: d.Height}
		if err := a.Objects.Put(ctx, na.Display.ObjectKey, d.Data, d.ContentType); err != nil {
			return domain.PostAttachment{}, fmt.Errorf("store display copy: %w", err)
		}
		keys = append(keys, na.Display.ObjectKey)
	}
	if err := a.Objects.Put(ctx, na.ObjectKey, prepared.Data, prepared.ContentType); err != nil {
		s.dropObjects(ctx, keys)
		return domain.PostAttachment{}, fmt.Errorf("store attachment: %w", err)
	}
	total := na.Size
	if na.Display != nil {
		total += na.Display.Size
	}
	err = s.d.Tx.InTx(ctx, func(ctx context.Context) error {
		claimed, err := a.Store.ClaimUpload(ctx, up.ID)
		if err != nil {
			return err
		}
		if !claimed {
			return domain.ErrNotFound
		}
		if err := s.checkStorage(ctx, userID, total, time.Time{}); err != nil {
			return err
		}
		if err := a.Store.InsertAttachment(ctx, na); err != nil {
			return err
		}
		// The claim queued the upload's object for deletion; delete it now, after the commit.
		a.Remover.RemoveAfterCommit(ctx, []string{up.ObjectKey})
		return nil
	})
	if err != nil {
		s.dropObjects(ctx, keys) // no row points at them, so the cleanup queue does not know them
		return domain.PostAttachment{}, err
	}
	s.record(ctx, a.Uploads, userID, UploadWindow)
	return domain.PostAttachment{ID: fileID, Kind: na.Kind, Name: na.Name, Size: na.Size, ContentType: na.ContentType,
		Status: domain.StatusPending, Width: na.Width, Height: na.Height}, nil
}

// readObject reads the version of the object that was checked, at most limit bytes.
func (s *FeedService) readObject(ctx context.Context, key string, obj domain.ObjectVersion, limit int64) ([]byte, error) {
	r, err := s.d.Attachments.Objects.Open(ctx, key, obj.ETag)
	if errors.Is(err, domain.ErrObjectMissing) || errors.Is(err, domain.ErrObjectChanged) {
		return nil, domain.ErrUploadIncomplete
	}
	if err != nil {
		return nil, fmt.Errorf("read upload: %w", err)
	}
	defer func() { _ = r.Close() }()
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read upload: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, &domain.FileTooLargeError{LimitBytes: limit}
	}
	return data, nil
}

func (s *FeedService) dropObjects(ctx context.Context, keys []string) {
	for _, k := range keys {
		if err := s.d.Attachments.Objects.Delete(context.WithoutCancel(ctx), k); err != nil {
			s.d.Logger.ErrorContext(ctx, "orphaned object after a failed post upload",
				slog.String("object_key", k), slog.Any("error", err))
		}
	}
}

// AttachmentVariant is the original file or an image's display copy.
type AttachmentVariant string

// Variants.
const (
	VariantOriginal AttachmentVariant = "original"
	VariantDisplay  AttachmentVariant = "display"
)

// AttachmentURL returns a short-lived download URL of an attachment of a post viewerID may
// see. Errors: ErrNotFound, ErrScanPending, ErrScanFailed, ErrFileRemoved.
func (s *FeedService) AttachmentURL(ctx context.Context, viewerID, postID, fileID string, v AttachmentVariant) (*url.URL, error) {
	f, err := s.visibleAttachment(ctx, viewerID, postID, fileID)
	if err != nil {
		return nil, err
	}
	return s.downloadURL(ctx, f, v)
}

func (s *FeedService) visibleAttachment(ctx context.Context, viewerID, postID, fileID string) (domain.AttachmentFile, error) {
	if s.attachmentsOn() != nil {
		return domain.AttachmentFile{}, domain.ErrNotFound
	}
	author, err := s.d.Store.AuthorOf(ctx, viewerID, postID)
	if err != nil {
		return domain.AttachmentFile{}, err
	}
	f, err := s.d.Attachments.Store.AttachmentFile(ctx, postID, fileID)
	if err != nil {
		return domain.AttachmentFile{}, err
	}
	// Anyone but the author is not told that a file is waiting for its scan or was removed:
	// for them it is not on the post (Post.attachments).
	if !f.Status.VisibleTo(viewerID, author) {
		return domain.AttachmentFile{}, domain.ErrNotFound
	}
	return f, nil
}

func servable(f domain.AttachmentFile) error {
	switch f.Status {
	case domain.StatusClean:
		return nil
	case domain.StatusPending:
		return domain.ErrScanPending
	case domain.StatusInfected:
		return domain.ErrFileRemoved
	}
	return domain.ErrScanFailed
}

func (s *FeedService) downloadURL(ctx context.Context, f domain.AttachmentFile, v AttachmentVariant) (*url.URL, error) {
	if err := servable(f); err != nil {
		return nil, err
	}
	key, ct, name := f.ObjectKey, f.ContentType, f.Name
	if v == VariantDisplay {
		if f.DisplayKey == "" {
			return nil, domain.ErrNotFound
		}
		key, ct = f.DisplayKey, f.DisplayContentType
		name = strings.TrimSuffix(name, pathExt(name)) + displayExt(ct)
	}
	return s.d.Attachments.Objects.PresignDownload(ctx, key, DownloadExpiry, name, ct)
}

func pathExt(name string) string {
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		return name[i:]
	}
	return ""
}

func displayExt(ct string) string {
	if ct == "image/png" {
		return ".png"
	}
	return ".jpg"
}

// PDFStream is a PDF attachment to stream to the in-app viewer.
type PDFStream struct {
	Body io.ReadCloser
	Name string
	Size int64
}

// AttachmentPDF opens a clean PDF attachment of a post viewerID may see; ErrNotFound for
// anything but a PDF.
func (s *FeedService) AttachmentPDF(ctx context.Context, viewerID, postID, fileID string) (PDFStream, error) {
	f, err := s.visibleAttachment(ctx, viewerID, postID, fileID)
	if err != nil {
		return PDFStream{}, err
	}
	if f.ContentType != "application/pdf" {
		return PDFStream{}, domain.ErrNotFound
	}
	if err := servable(f); err != nil {
		return PDFStream{}, err
	}
	r, err := s.d.Attachments.Objects.Get(ctx, f.ObjectKey)
	if errors.Is(err, domain.ErrObjectMissing) {
		return PDFStream{}, domain.ErrFileRemoved
	}
	if err != nil {
		return PDFStream{}, err
	}
	return PDFStream{Body: r, Name: f.Name, Size: f.Size}, nil
}

// ReportAttachmentURL lets an administrator download an attachment of a reported post,
// recording the download in the same transaction.
func (s *FeedService) ReportAttachmentURL(ctx context.Context, adminID, reportID, fileID string) (*url.URL, error) {
	if s.attachmentsOn() != nil {
		return nil, domain.ErrNotFound
	}
	var f domain.AttachmentFile
	err := s.d.Tx.InTx(ctx, func(ctx context.Context) error {
		var err error
		f, err = s.d.Attachments.Store.ReportAttachmentFile(ctx, adminID, reportID, fileID)
		if err != nil {
			return err
		}
		return servable(f)
	})
	if err != nil {
		return nil, err
	}
	return s.downloadURL(ctx, f, VariantOriginal)
}

// AttachmentInfected is called in the scan's transaction when a file is infected. For a post
// attachment it deletes the display copy (its object after the commit) and returns the post
// it is on (nil when not attached yet); found is false for any other file.
func (s *FeedService) AttachmentInfected(ctx context.Context, fileID string) (postID *string, found bool, err error) {
	if s.d.Attachments.Store == nil {
		return nil, false, nil
	}
	inf, found, err := s.d.Attachments.Store.InfectedAttachment(ctx, fileID)
	if err != nil || !found {
		return nil, found, err
	}
	if inf.DisplayKey != "" {
		s.d.Attachments.Remover.RemoveAfterCommit(ctx, []string{inf.DisplayKey})
	}
	return inf.PostID, true, nil
}

// SweepAttachments deletes expired uploads and attachments never attached, a batch each. It
// returns how many uploads it deleted and how many objects of attachments (an image has two:
// the original and its display copy).
func (s *FeedService) SweepAttachments(ctx context.Context) (uploads, objects int, err error) {
	if s.d.Attachments.Store == nil {
		return 0, 0, nil
	}
	if uploads, err = s.d.Attachments.Store.ExpireUploads(ctx, SweepBatch); err != nil {
		return 0, 0, err
	}
	var keys []string
	err = s.d.Tx.InTx(ctx, func(ctx context.Context) error {
		var err error
		keys, err = s.d.Attachments.Store.ExpireAttachments(ctx, SweepBatch)
		if err == nil {
			s.d.Attachments.Remover.RemoveAfterCommit(ctx, keys)
		}
		return err
	})
	return uploads, len(keys), err
}

// RunAttachmentSweep sweeps every interval until ctx ends.
func (s *FeedService) RunAttachmentSweep(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if u, a, err := s.SweepAttachments(ctx); err != nil && ctx.Err() == nil {
			s.d.Logger.ErrorContext(ctx, "post attachment sweep failed", slog.Any("error", err))
		} else if u+a > 0 {
			s.d.Logger.InfoContext(ctx, "post attachments swept", slog.Int("uploads", u), slog.Int("objects", a))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// CleanFileName keeps a file name for display only: the last part of a path (either slash),
// without control or format characters (bidi overrides included) or quotes, trimmed of
// spaces and trailing dots, at most MaxAttachmentName characters. ok is false when nothing
// is left.
func CleanFileName(name string) (string, bool) {
	if !utf8.ValidString(name) {
		return "", false
	}
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) || r == '"' || r == '\'' || r == '`' {
			return -1
		}
		return r
	}, name)
	name = strings.TrimRight(strings.TrimSpace(name), ". ")
	if name == "" {
		return "", false
	}
	if r := []rune(name); len(r) > MaxAttachmentName {
		name = string(r[:MaxAttachmentName])
	}
	return name, true
}

// withExtension makes name end in an extension of the detected type: kept when it does, else
// the type's usual extension is appended, within MaxAttachmentName.
func withExtension(name string, exts []string) string {
	lower := strings.ToLower(name)
	for _, e := range exts {
		if strings.HasSuffix(lower, e) {
			return name
		}
	}
	if len(exts) == 0 {
		return name
	}
	ext := exts[0]
	r := []rune(name)
	if len(r)+len(ext) > MaxAttachmentName {
		r = r[:MaxAttachmentName-len(ext)]
	}
	return string(r) + ext
}

// newID returns a random (version 4) UUID.
func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("new id: %w", err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
