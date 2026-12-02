package domain

import (
	"context"
	"errors"
	"io"
	"net/url"
	"time"
)

// Post attachments (FR-8.7) and link previews (FR-8.8); slice 27, chunk 27.1b,
// docs/decisions.md 2026-12-03. An attachment is uploaded straight to the bucket, confirmed
// into a stored file, and attached to a post by createPost or updatePost. It is served only
// as its post is seen and only once its malware scan says clean.

// AttachmentKind is an image or a file. The values are the contract's.
type AttachmentKind string

// Attachment kinds.
const (
	AttachImage AttachmentKind = "image"
	AttachFile  AttachmentKind = "file"
)

// AttachmentStatus is a stored file's scan status. The values match stored_files.scan_status.
type AttachmentStatus string

// Attachment statuses.
const (
	StatusPending  AttachmentStatus = "pending"
	StatusClean    AttachmentStatus = "clean"
	StatusInfected AttachmentStatus = "infected"
	StatusFailed   AttachmentStatus = "failed"
)

// PostAttachment is an attachment as a viewer of its post sees it. Only the post's author
// sees one that is not clean (Post.HideUnscannedFrom).
type PostAttachment struct {
	ID          string
	Kind        AttachmentKind
	Name        string
	Size        int64
	ContentType string
	Status      AttachmentStatus
	Width       *int // an image's size as shown upright; nil for a file
	Height      *int
}

// LinkPreview is the card of the post's first web address (FR-8.8).
type LinkPreview struct {
	URL         string
	Title       string
	SiteName    *string
	Description *string
	HasImage    bool
}

// UploadStart is an upload a user starts.
type UploadStart struct {
	Kind AttachmentKind
	Name string
	Size int64
}

// PresignedPost is a form upload the browser sends straight to storage.
type PresignedPost struct {
	URL       *url.URL
	Fields    map[string]string
	ExpiresAt time.Time
}

// UploadTicket is a started upload.
type UploadTicket struct {
	ID string
	PresignedPost
}

// PostUpload is an upload not yet confirmed.
type PostUpload struct {
	ID        string
	UserID    string
	ObjectKey string
	Kind      AttachmentKind
	Name      string
	Size      int64
	ExpiresAt time.Time
}

// StoredImage is an image the API made itself (a display copy, a preview image).
type StoredImage struct {
	FileID      string
	ObjectKey   string
	ContentType string
	Size        int64
	Width       int
	Height      int
}

// NewAttachment is a confirmed attachment to store, with its stored file and, for an image,
// its display copy.
type NewAttachment struct {
	FileID      string
	UploaderID  string
	Kind        AttachmentKind
	Name        string
	ObjectKey   string
	ContentType string
	Size        int64
	Width       *int
	Height      *int
	Display     *StoredImage
	ExpiresAt   time.Time
}

// Attachable is an attachment a post may take: the author's, not infected or failed, and
// either unattached and unexpired or already on this post.
type Attachable struct {
	ID   string
	Kind AttachmentKind
}

// AttachmentFile is where an attachment's bytes are, for a download.
type AttachmentFile struct {
	ID          string
	Kind        AttachmentKind
	Name        string
	ContentType string
	ObjectKey   string
	Status      AttachmentStatus
	Size        int64
	// DisplayKey is an image's display copy; empty for a file.
	DisplayKey         string
	DisplayContentType string
}

// InfectedAttachment is what the scan's verdict touches: the post, when attached, and the
// display copy's object, which goes with the original.
type InfectedAttachment struct {
	PostID     *string
	DisplayKey string
}

// AttachmentStore reads and writes uploads and attachments. Writes run in the transaction the
// context carries.
type AttachmentStore interface {
	InsertUpload(ctx context.Context, u PostUpload) (string, error)
	// Upload returns the user's unexpired upload; ErrNotFound otherwise.
	Upload(ctx context.Context, uploadID, userID string) (PostUpload, error)
	// ClaimUpload deletes the upload; false when it is gone (completed or expired meanwhile).
	ClaimUpload(ctx context.Context, uploadID string) (bool, error)
	// StorageUsed is the bytes of the user's post attachments and display copies, infected
	// ones left out; PendingUploadBytes the uploads the user started since then.
	StorageUsed(ctx context.Context, userID string) (int64, error)
	PendingUploadBytes(ctx context.Context, userID string, since time.Time) (int64, error)
	InsertAttachment(ctx context.Context, a NewAttachment) error
	// Attachable locks and returns those of ids the post may take (postID "" for a new
	// post), in no particular order.
	Attachable(ctx context.Context, authorID, postID string, ids []string) ([]Attachable, error)
	// SetAttachments makes ids, in order, the post's attachments: the others it had are
	// deleted, with their files. It returns the objects to delete after the commit.
	SetAttachments(ctx context.Context, postID string, ids []string) ([]string, error)
	// Attachments returns the post's attachments, in order, whatever the post's state.
	Attachments(ctx context.Context, postID string) ([]PostAttachment, error)
	// AttachmentFile returns an attachment of the post; ErrNotFound otherwise.
	AttachmentFile(ctx context.Context, postID, fileID string) (AttachmentFile, error)
	// ReportAttachmentFile returns an attachment of the report's post and records the
	// administrator's download, in the transaction the context carries; ErrNotFound otherwise.
	ReportAttachmentFile(ctx context.Context, adminID, reportID, fileID string) (AttachmentFile, error)
	// InfectedAttachment deletes the display copy of an infected post attachment and says
	// which post it is on; found is false for any other file.
	InfectedAttachment(ctx context.Context, fileID string) (InfectedAttachment, bool, error)
	// ExpireUploads and ExpireAttachments delete up to limit expired uploads and unattached
	// attachments; the second returns the objects to delete.
	ExpireUploads(ctx context.Context, limit int) (int, error)
	ExpireAttachments(ctx context.Context, limit int) ([]string, error)
}

// PreparedFile is a checked attachment, ready to store.
type PreparedFile struct {
	Data          []byte
	ContentType   string
	Extensions    []string
	Width, Height int // upright; 0 for a file
	Display       *EncodedImage
}

// EncodedImage is an image the media module encoded.
type EncodedImage struct {
	Data          []byte
	ContentType   string
	Width, Height int
}

// FileIntake checks attachments by their content and encodes images (the media module).
type FileIntake interface {
	// Prepare errors: ErrUnsupportedType, ErrTypeMismatch, ErrInvalidImage, *FileTooLargeError.
	Prepare(ctx context.Context, data []byte, kind AttachmentKind) (PreparedFile, error)
	// PreviewImage encodes a linked page's image again; any error means no image.
	PreviewImage(ctx context.Context, data []byte) (EncodedImage, error)
}

// ObjectVersion is an object's size and ETag.
type ObjectVersion struct {
	Size int64
	ETag string
}

// Objects is the bucket as the feed sees it.
type Objects interface {
	PresignPost(ctx context.Context, key string, size int64, expiry time.Duration) (PresignedPost, error)
	// Stat returns ErrObjectMissing when there is no object.
	Stat(ctx context.Context, key string) (ObjectVersion, error)
	// Open reads the version with this ETag; ErrObjectMissing or ErrObjectChanged.
	Open(ctx context.Context, key, etag string) (io.ReadCloser, error)
	Put(ctx context.Context, key string, data []byte, contentType string) error
	Delete(ctx context.Context, key string) error
	// Get reads the object; ErrObjectMissing when there is none.
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	// PresignDownload returns a URL that downloads the object as an attachment named
	// filename with the content type, until expiry.
	PresignDownload(ctx context.Context, key string, expiry time.Duration, filename, contentType string) (*url.URL, error)
}

// ObjectRemover deletes objects once the transaction the context carries commits (at once
// outside one, never after a rollback); the database's storage_deletions queue is the backup.
type ObjectRemover interface {
	RemoveAfterCommit(ctx context.Context, keys []string)
}

// ByteLimiter counts bytes in a fixed window per user.
type ByteLimiter interface {
	Used(ctx context.Context, userID string) (int, time.Duration, error)
	RecordN(ctx context.Context, userID string, n int64, window time.Duration) error
}

// AttachmentLimits are the settings of FR-8.7.
type AttachmentLimits struct {
	ImageMaxBytes  int64
	FileMaxBytes   int64
	BytesPerDay    int64
	StoragePerUser int64
	UploadsPerHour int
}

// AttachmentDeps is what attachments need; a nil Objects turns them off.
type AttachmentDeps struct {
	Store       AttachmentStore
	Files       FileIntake
	Objects     Objects
	Remover     ObjectRemover
	Uploads     RequestLimiter // confirmed uploads an hour
	UploadBytes ByteLimiter    // bytes started a day
	Limits      AttachmentLimits
}

// PreviewCard is what a linked page says about itself, already plain text within its limits.
type PreviewCard struct {
	Title       string
	SiteName    *string
	Description *string
	ImageURL    string // absolute http(s), or empty
}

// PreviewFetcher reads linked pages and their images through the safe client.
type PreviewFetcher interface {
	// Page fetches and reads the page; any error means no card.
	Page(ctx context.Context, url string) (PreviewCard, error)
	// Image fetches an image; any error means no image.
	Image(ctx context.Context, url string) ([]byte, error)
}

// PreviewJob is a claimed preview.
type PreviewJob struct {
	ID         string
	URL        string
	LeaseToken string
}

// PreviewResult is a fetch's outcome: Card nil means failed.
type PreviewResult struct {
	Card  *PreviewCard
	Image *StoredImage
}

// PreviewStore keeps the preview cache.
type PreviewStore interface {
	// EnsurePreview queues the address unless it was fetched within the last 24 hours or
	// is queued already.
	EnsurePreview(ctx context.Context, url string) error
	ClaimPreviews(ctx context.Context, limit int, lease time.Duration) ([]PreviewJob, error)
	// FinishPreview stores the outcome while the lease holds (false otherwise) and returns
	// the objects to delete: the previous image when it was replaced.
	FinishPreview(ctx context.Context, job PreviewJob, r PreviewResult) (bool, []string, error)
	// InsertPreviewImage records an image of a preview not yet finished.
	InsertPreviewImage(ctx context.Context, img StoredImage) error
	DeletePreviewImage(ctx context.Context, fileID string) error
	// PreviewImageKey returns the object of the post's card image and its content type;
	// ErrNotFound when there is none.
	PreviewImageKey(ctx context.Context, postID string) (key, contentType string, err error)
	// PurgePreviews deletes up to limit previews no live post uses, fetched over a day ago,
	// and returns their images' objects.
	PurgePreviews(ctx context.Context, limit int) ([]string, error)
}

// FileTooLargeError: a file over the largest of its kind.
type FileTooLargeError struct {
	LimitBytes int64
}

func (e *FileTooLargeError) Error() string { return "social: file too large" }

// StorageLimitError: the user's attachments would pass their storage limit.
type StorageLimitError struct {
	UsedBytes, LimitBytes int64
}

func (e *StorageLimitError) Error() string { return "social: storage limit reached" }

// Errors of attachments.
var (
	ErrAttachmentsOff    = errors.New("social: attachments are not configured")
	ErrUploadIncomplete  = errors.New("social: storage has no file for the upload yet")
	ErrUnsupportedType   = errors.New("social: the file is not an allowed type")
	ErrTypeMismatch      = errors.New("social: the file is not of the kind named")
	ErrInvalidImage      = errors.New("social: the image cannot be read")
	ErrInvalidAttachment = errors.New("social: an attachment cannot be attached")
	ErrScanPending       = errors.New("social: the malware scan has not finished")
	ErrScanFailed        = errors.New("social: the scanner could not read the file")
	ErrFileRemoved       = errors.New("social: the file was removed by the malware scan")
	ErrObjectMissing     = errors.New("social: no object")
	ErrObjectChanged     = errors.New("social: the object changed")
)

// VisibleTo says whether viewerID may see or download an attachment of a post by authorID
// that has this status: the author always, anyone else only once it is clean. A pending,
// infected or failed file is the author's business alone (slice 27, chunk 27.2).
func (st AttachmentStatus) VisibleTo(viewerID, authorID string) bool {
	return st == StatusClean || viewerID == authorID
}

// HideUnscannedFrom leaves out of the post the attachments viewerID may not see, keeping
// the order (VisibleTo).
func (p *Post) HideUnscannedFrom(viewerID string) {
	kept := make([]PostAttachment, 0, len(p.Attachments))
	for _, a := range p.Attachments {
		if a.Status.VisibleTo(viewerID, p.Author.UserID) {
			kept = append(kept, a)
		}
	}
	p.Attachments = kept
}
