package http

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/api/gen"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/httpx"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/social/domain"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/social/usecase"
)

// Error codes of the post attachment operations (FR-8.7; docs/openapi.yaml).
const (
	CodeUnsupportedType  = "unsupported_type"
	CodeTypeMismatch     = "type_mismatch"
	CodeInvalidImage     = "invalid_image"
	CodeFileTooLarge     = "file_too_large"
	CodeStorageLimit     = "storage_limit_reached"
	CodeUploadIncomplete = "upload_incomplete"
	CodeScanPending      = "scan_pending"
	CodeScanFailed       = "scan_failed"
	CodeFileRemoved      = "file_removed"
	CodeInvalidAttach    = "invalid_attachment"
)

// PDFPolicy is the Content-Security-Policy of a PDF shown in the app: the same as a compiled
// PDF's (slice 23.2), so a PDF's scripts cannot run on this origin.
const PDFPolicy = "sandbox; default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'; frame-ancestors 'self'"

// AttachmentService is what the post attachment and preview handlers need (FR-8.7, FR-8.8).
type AttachmentService interface {
	StartUpload(ctx context.Context, userID string, in domain.UploadStart) (domain.UploadTicket, error)
	CompleteUpload(ctx context.Context, userID, uploadID string) (domain.PostAttachment, error)
	AttachmentURL(ctx context.Context, viewerID, postID, fileID string, v usecase.AttachmentVariant) (*url.URL, error)
	AttachmentPDF(ctx context.Context, viewerID, postID, fileID string) (usecase.PDFStream, error)
	ReportAttachmentURL(ctx context.Context, adminID, reportID, fileID string) (*url.URL, error)
	PreviewImageURL(ctx context.Context, viewerID, postID string) (*url.URL, error)
}

var (
	invalidAttachment = gen.Error{Code: CodeInvalidAttach, Field: ptr("attachmentIds"),
		Message: "Attach up to 4 images or 1 file that you uploaded in the last day."}
	attachmentNotFound = gen.NotFoundJSONResponse{Code: httpx.CodeNotFound, Message: "This attachment does not exist."}
	uploadNotFound     = gen.NotFoundJSONResponse{Code: httpx.CodeNotFound, Message: "This upload does not exist or has expired."}
	previewNotFound    = gen.NotFoundJSONResponse{Code: httpx.CodeNotFound, Message: "This post has no preview image."}
)

func attachmentIDs(ids *gen.PostAttachmentIds) []string {
	if ids == nil {
		return nil
	}
	out := make([]string, len(*ids))
	for i, id := range *ids {
		out[i] = id.String()
	}
	return out
}

func attachmentBodies(as []domain.PostAttachment) ([]gen.PostAttachment, error) {
	out := make([]gen.PostAttachment, 0, len(as))
	for _, a := range as {
		b, err := attachmentBody(a)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

func attachmentBody(a domain.PostAttachment) (gen.PostAttachment, error) {
	id, err := uuid(a.ID)
	if err != nil {
		return gen.PostAttachment{}, err
	}
	return gen.PostAttachment{Id: id, Kind: gen.PostAttachmentKind(a.Kind), Name: a.Name, Size: a.Size,
		ContentType: gen.PostAttachmentContentType(a.ContentType), Status: gen.PostAttachmentStatus(a.Status),
		Width: a.Width, Height: a.Height}, nil
}

func formatMB(b int64) string {
	return fmt.Sprintf("%d MB", b>>20)
}

func tooLarge(e *domain.FileTooLargeError) gen.PostAttachmentTooLargeJSONResponse {
	return gen.PostAttachmentTooLargeJSONResponse{Code: CodeFileTooLarge, LimitBytes: &e.LimitBytes,
		Message: "This file is over the limit of " + formatMB(e.LimitBytes) + "."}
}

func storageFull(e *domain.StorageLimitError) gen.PostAttachmentTooLargeJSONResponse {
	return gen.PostAttachmentTooLargeJSONResponse{Code: CodeStorageLimit, UsedBytes: &e.UsedBytes, LimitBytes: &e.LimitBytes,
		Message: "Your post attachments have reached their storage limit. Delete some posts' files to add more."}
}

func uploadLimited(e *domain.RateLimitedError) gen.PostUploadRateLimitedJSONResponse {
	return gen.PostUploadRateLimitedJSONResponse{
		Body:    gen.Error{Code: CodeRateLimited, Message: "You have uploaded too many files for now. Try again later."},
		Headers: gen.PostUploadRateLimitedResponseHeaders{RetryAfter: retryAfter(e)},
	}
}

func notReady(err error) gen.AttachmentNotReadyJSONResponse {
	if errors.Is(err, domain.ErrScanFailed) {
		return gen.AttachmentNotReadyJSONResponse{Code: CodeScanFailed, Message: "This file could not be checked for malware, so it cannot be downloaded."}
	}
	return gen.AttachmentNotReadyJSONResponse{Code: CodeScanPending, Message: "This file is still being checked for malware. Try again in a moment."}
}

func fileRemoved() gen.AttachmentRemovedJSONResponse {
	return gen.AttachmentRemovedJSONResponse{Code: CodeFileRemoved, Message: "This file was removed because it contained malware."}
}

func redirectTo(u *url.URL) gen.AttachmentRedirectResponse {
	return gen.AttachmentRedirectResponse{Headers: gen.AttachmentRedirectResponseHeaders{
		Location: u.String(), CacheControl: "no-store", XContentTypeOptions: "nosniff",
	}}
}

// StartPostAttachmentUpload starts an upload straight to storage (FR-8.7).
func (h *Handler) StartPostAttachmentUpload(ctx context.Context, req gen.StartPostAttachmentUploadRequestObject) (gen.StartPostAttachmentUploadResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.StartPostAttachmentUpload401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	if req.Body == nil {
		return gen.StartPostAttachmentUpload400JSONResponse(badBody), nil
	}
	t, err := h.feed.StartUpload(ctx, id, domain.UploadStart{Kind: domain.AttachmentKind(req.Body.Kind), Name: req.Body.Name, Size: req.Body.Size})
	var (
		suspended *domain.SuspendedError
		field     *domain.InvalidFieldError
		lim       *domain.RateLimitedError
		big       *domain.FileTooLargeError
		full      *domain.StorageLimitError
	)
	switch {
	case errors.Is(err, domain.ErrAttachmentsOff):
		return nil, err
	case errors.As(err, &suspended):
		return gen.StartPostAttachmentUpload403JSONResponse{AccountSuspendedOrForbiddenJSONResponse: suspendedBody(suspended)}, nil
	case errors.As(err, &field):
		msg := "This field is not valid."
		switch field.Field {
		case "kind":
			msg = "Choose image or file."
		case "name":
			msg = "Give the file a name."
		case "size":
			msg = "The size must be at least 1 byte."
		}
		return gen.StartPostAttachmentUpload400JSONResponse{Code: httpx.CodeBadRequest, Message: msg, Field: &field.Field}, nil
	case errors.As(err, &lim):
		return gen.StartPostAttachmentUpload429JSONResponse{PostUploadRateLimitedJSONResponse: uploadLimited(lim)}, nil
	case errors.As(err, &big):
		return gen.StartPostAttachmentUpload413JSONResponse{PostAttachmentTooLargeJSONResponse: tooLarge(big)}, nil
	case errors.As(err, &full):
		return gen.StartPostAttachmentUpload413JSONResponse{PostAttachmentTooLargeJSONResponse: storageFull(full)}, nil
	case err != nil:
		return nil, err
	}
	uid, err := uuid(t.ID)
	if err != nil {
		return nil, err
	}
	return gen.StartPostAttachmentUpload201JSONResponse{Id: uid, Url: t.URL.String(), Fields: t.Fields, ExpiresAt: t.ExpiresAt}, nil
}

// CompletePostAttachmentUpload checks and records an upload (FR-8.7).
func (h *Handler) CompletePostAttachmentUpload(ctx context.Context, req gen.CompletePostAttachmentUploadRequestObject) (gen.CompletePostAttachmentUploadResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.CompletePostAttachmentUpload401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	a, err := h.feed.CompleteUpload(ctx, id, req.UploadId)
	var (
		suspended *domain.SuspendedError
		big       *domain.FileTooLargeError
		full      *domain.StorageLimitError
	)
	switch {
	case errors.As(err, &suspended):
		return gen.CompletePostAttachmentUpload403JSONResponse{AccountSuspendedOrForbiddenJSONResponse: suspendedBody(suspended)}, nil
	case errors.Is(err, domain.ErrNotFound):
		return gen.CompletePostAttachmentUpload404JSONResponse{NotFoundJSONResponse: uploadNotFound}, nil
	case errors.Is(err, domain.ErrUploadIncomplete):
		return gen.CompletePostAttachmentUpload409JSONResponse{Code: CodeUploadIncomplete, Message: "The file has not arrived in storage yet."}, nil
	case errors.As(err, &big):
		return gen.CompletePostAttachmentUpload413JSONResponse{PostAttachmentTooLargeJSONResponse: tooLarge(big)}, nil
	case errors.As(err, &full):
		return gen.CompletePostAttachmentUpload413JSONResponse{PostAttachmentTooLargeJSONResponse: storageFull(full)}, nil
	case errors.Is(err, domain.ErrUnsupportedType):
		return gen.CompletePostAttachmentUpload415JSONResponse{Code: CodeUnsupportedType,
			Message: "Attach a JPG, PNG or WebP image, or a PDF, Word, PowerPoint or Excel file."}, nil
	case errors.Is(err, domain.ErrTypeMismatch):
		return gen.CompletePostAttachmentUpload400JSONResponse{Code: CodeTypeMismatch, Message: "This file is not of the kind chosen for it."}, nil
	case errors.Is(err, domain.ErrInvalidImage):
		return gen.CompletePostAttachmentUpload400JSONResponse{Code: CodeInvalidImage, Message: "This image cannot be read, or it is over 8,000 pixels on a side."}, nil
	case err != nil:
		return nil, err
	}
	b, err := attachmentBody(a)
	if err != nil {
		return nil, err
	}
	return gen.CompletePostAttachmentUpload201JSONResponse(b), nil
}

// GetPostAttachment redirects to a short-lived download URL (FR-8.7).
func (h *Handler) GetPostAttachment(ctx context.Context, req gen.GetPostAttachmentRequestObject) (gen.GetPostAttachmentResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.GetPostAttachment401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	v := usecase.VariantOriginal
	if req.Params.Variant != nil {
		switch *req.Params.Variant {
		case "display":
			v = usecase.VariantDisplay
		case "original":
		default:
			return gen.GetPostAttachment404JSONResponse{NotFoundJSONResponse: attachmentNotFound}, nil
		}
	}
	u, err := h.feed.AttachmentURL(ctx, id, req.PostId, req.AttachmentId, v)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return gen.GetPostAttachment404JSONResponse{NotFoundJSONResponse: attachmentNotFound}, nil
	case errors.Is(err, domain.ErrScanPending), errors.Is(err, domain.ErrScanFailed):
		return gen.GetPostAttachment409JSONResponse{AttachmentNotReadyJSONResponse: notReady(err)}, nil
	case errors.Is(err, domain.ErrFileRemoved):
		return gen.GetPostAttachment410JSONResponse{AttachmentRemovedJSONResponse: fileRemoved()}, nil
	case err != nil:
		return nil, err
	}
	return gen.GetPostAttachment302Response(redirectTo(u)), nil
}

// ViewPostAttachmentPdf streams a PDF attachment for the in-app viewer, which runs no
// scripts (FR-8.7).
func (h *Handler) ViewPostAttachmentPdf(ctx context.Context, req gen.ViewPostAttachmentPdfRequestObject) (gen.ViewPostAttachmentPdfResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.ViewPostAttachmentPdf401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	pdf, err := h.feed.AttachmentPDF(ctx, id, req.PostId, req.AttachmentId)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return gen.ViewPostAttachmentPdf404JSONResponse{NotFoundJSONResponse: attachmentNotFound}, nil
	case errors.Is(err, domain.ErrScanPending), errors.Is(err, domain.ErrScanFailed):
		return gen.ViewPostAttachmentPdf409JSONResponse{AttachmentNotReadyJSONResponse: notReady(err)}, nil
	case errors.Is(err, domain.ErrFileRemoved):
		return gen.ViewPostAttachmentPdf410JSONResponse{AttachmentRemovedJSONResponse: fileRemoved()}, nil
	case err != nil:
		return nil, err
	}
	return gen.ViewPostAttachmentPdf200ApplicationpdfResponse{
		Body: closingReader{pdf.Body}, ContentLength: pdf.Size,
		Headers: gen.ViewPostAttachmentPdf200ResponseHeaders{
			ContentDisposition:    mime.FormatMediaType("inline", map[string]string{"filename": pdf.Name}),
			ContentSecurityPolicy: PDFPolicy,
			XContentTypeOptions:   "nosniff",
		},
	}, nil
}

// closingReader closes the object once it is read to the end.
type closingReader struct{ rc io.ReadCloser }

func (c closingReader) Read(p []byte) (int, error) {
	n, err := c.rc.Read(p)
	if err != nil {
		_ = c.rc.Close()
	}
	return n, err
}

// GetReportedPostAttachment lets an administrator download an attachment of a reported post
// (FR-15.2); the download is recorded.
func (h *Handler) GetReportedPostAttachment(ctx context.Context, req gen.GetReportedPostAttachmentRequestObject) (gen.GetReportedPostAttachmentResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.GetReportedPostAttachment401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	u, err := h.feed.ReportAttachmentURL(ctx, id, req.ReportId, req.AttachmentId)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return gen.GetReportedPostAttachment404JSONResponse{NotFoundJSONResponse: attachmentNotFound}, nil
	case errors.Is(err, domain.ErrScanPending), errors.Is(err, domain.ErrScanFailed):
		return gen.GetReportedPostAttachment409JSONResponse{AttachmentNotReadyJSONResponse: notReady(err)}, nil
	case errors.Is(err, domain.ErrFileRemoved):
		return gen.GetReportedPostAttachment410JSONResponse{AttachmentRemovedJSONResponse: fileRemoved()}, nil
	case err != nil:
		return nil, err
	}
	return gen.GetReportedPostAttachment302Response(redirectTo(u)), nil
}

// GetLinkPreviewImage redirects to the stored image of a post's preview card (FR-8.8).
func (h *Handler) GetLinkPreviewImage(ctx context.Context, req gen.GetLinkPreviewImageRequestObject) (gen.GetLinkPreviewImageResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.GetLinkPreviewImage401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	u, err := h.feed.PreviewImageURL(ctx, id, req.PostId)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return gen.GetLinkPreviewImage404JSONResponse{NotFoundJSONResponse: previewNotFound}, nil
	case err != nil:
		return nil, err
	}
	return gen.GetLinkPreviewImage302Response(redirectTo(u)), nil
}
