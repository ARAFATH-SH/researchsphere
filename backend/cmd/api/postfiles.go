package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/media/adapter/imaging"
	mediadomain "github.com/ARAFATH-SH/researchsphere/backend/internal/media/domain"
	mediausecase "github.com/ARAFATH-SH/researchsphere/backend/internal/media/usecase"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/config"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/safehttp"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/storage"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/social/adapter/linkpreview"
	socialpg "github.com/ARAFATH-SH/researchsphere/backend/internal/social/adapter/postgres"
	socialredis "github.com/ARAFATH-SH/researchsphere/backend/internal/social/adapter/redis"
	socialdomain "github.com/ARAFATH-SH/researchsphere/backend/internal/social/domain"
	socialusecase "github.com/ARAFATH-SH/researchsphere/backend/internal/social/usecase"
)

// Post attachments (FR-8.7) and link previews (FR-8.8) join the social module, which decides
// who may see a post, with media, which checks a file by its content and strips an image, the
// bucket, and the malware scan, which takes every pending stored file
// (docs/decisions.md 2026-12-03).

// Link preview fetching (FR-8.8): the whole fetch of a page or image, and the hops.
const (
	previewTimeout      = 5 * time.Second
	previewMaxRedirects = 3
	previewUserAgent    = "ResearchSphereBot/1.0 (link preview)"
)

// postFeed is what the feed's files need from main.
type postFeed struct {
	pool   *pgxpool.Pool
	rdb    *goredis.Client
	files  storage.Storage
	images *mediausecase.Images
	cfg    config.Config
	// fetcher replaces the safe client's fetcher in tests; nil is the real one.
	fetcher socialdomain.PreviewFetcher
}

func (p postFeed) intake() postIntake {
	return postIntake{files: mediausecase.NewPostFiles(p.images, imaging.Codec{})}
}

func (p postFeed) attachments(store *socialpg.FeedStore, limiter *socialredis.Limiter, logger *slog.Logger) socialdomain.AttachmentDeps {
	if p.files == nil || p.images == nil {
		return socialdomain.AttachmentDeps{}
	}
	return socialdomain.AttachmentDeps{
		Store:       store,
		Files:       p.intake(),
		Objects:     postObjects{p.files},
		Remover:     postRemover{objectRemover{files: p.files, logger: logger}},
		Uploads:     limiter.Named("post-upload"),
		UploadBytes: limiter.Named("post-upload-bytes"),
		Limits: socialdomain.AttachmentLimits{
			ImageMaxBytes:  p.cfg.PostImageMaxBytes,
			FileMaxBytes:   p.cfg.PostFileMaxBytes,
			BytesPerDay:    p.cfg.PostUploadBytesPerDay,
			StoragePerUser: p.cfg.PostStoragePerUserBytes,
			UploadsPerHour: p.cfg.PostUploadsPerHour,
		},
	}
}

func (p postFeed) previews(store *socialpg.FeedStore) socialusecase.PreviewDeps {
	if p.files == nil || p.images == nil {
		return socialusecase.PreviewDeps{}
	}
	f := p.fetcher
	if f == nil {
		f = linkpreview.New(safehttp.New(safehttp.Options{
			Timeout: previewTimeout, MaxRedirects: previewMaxRedirects, UserAgent: previewUserAgent,
		}))
	}
	return socialusecase.PreviewDeps{Store: store, Fetcher: f}
}

// postIntake gives the feed media's checks, with media's errors mapped to the social domain's.
type postIntake struct {
	files *mediausecase.PostFiles
}

var _ socialdomain.FileIntake = postIntake{}

func (i postIntake) Prepare(ctx context.Context, data []byte, kind socialdomain.AttachmentKind) (socialdomain.PreparedFile, error) {
	f, err := i.files.Prepare(ctx, data, mediadomain.PostFileKind(kind))
	if err != nil {
		return socialdomain.PreparedFile{}, intakeError(err)
	}
	out := socialdomain.PreparedFile{Data: f.Data, ContentType: f.ContentType, Extensions: f.Extensions, Width: f.Width, Height: f.Height}
	if d := f.Display; d != nil {
		out.Display = &socialdomain.EncodedImage{Data: d.Data, ContentType: d.ContentType, Width: d.Width, Height: d.Height}
	}
	return out, nil
}

func (i postIntake) PreviewImage(ctx context.Context, data []byte) (socialdomain.EncodedImage, error) {
	f, err := i.files.PreviewImage(ctx, data)
	if err != nil {
		return socialdomain.EncodedImage{}, intakeError(err)
	}
	return socialdomain.EncodedImage{Data: f.Data, ContentType: f.ContentType, Width: f.Width, Height: f.Height}, nil
}

func intakeError(err error) error {
	switch {
	case errors.Is(err, mediadomain.ErrUnsupportedType):
		return socialdomain.ErrUnsupportedType
	case errors.Is(err, mediadomain.ErrKindMismatch):
		return socialdomain.ErrTypeMismatch
	case errors.Is(err, mediadomain.ErrInvalidImage), errors.Is(err, mediadomain.ErrImageTooLarge),
		errors.Is(err, mediadomain.ErrFileTooLarge):
		return socialdomain.ErrInvalidImage
	}
	return err
}

// postObjects is the bucket as the feed sees it.
type postObjects struct {
	storage.Storage
}

var _ socialdomain.Objects = postObjects{}

func postObjectError(err error) error {
	switch {
	case errors.Is(err, storage.ErrNotFound):
		return socialdomain.ErrObjectMissing
	case errors.Is(err, storage.ErrChanged):
		return socialdomain.ErrObjectChanged
	}
	return err
}

func (o postObjects) PresignPost(ctx context.Context, key string, size int64, expiry time.Duration) (socialdomain.PresignedPost, error) {
	p, err := o.Storage.PresignPost(ctx, key, size, expiry)
	if err != nil {
		return socialdomain.PresignedPost{}, err
	}
	return socialdomain.PresignedPost{URL: p.URL, Fields: p.Fields, ExpiresAt: p.ExpiresAt}, nil
}

func (o postObjects) Stat(ctx context.Context, key string) (socialdomain.ObjectVersion, error) {
	info, err := o.Storage.Stat(ctx, key)
	if err != nil {
		return socialdomain.ObjectVersion{}, postObjectError(err)
	}
	return socialdomain.ObjectVersion{Size: info.Size, ETag: info.ETag}, nil
}

func (o postObjects) Open(ctx context.Context, key, etag string) (io.ReadCloser, error) {
	r, err := o.GetIfMatch(ctx, key, etag)
	if err != nil {
		return nil, postObjectError(err)
	}
	return r, nil
}

func (o postObjects) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	r, err := o.Storage.Get(ctx, key)
	if err != nil {
		return nil, postObjectError(err)
	}
	return r, nil
}

func (o postObjects) Put(ctx context.Context, key string, data []byte, contentType string) error {
	return o.Storage.Put(ctx, key, bytes.NewReader(data), int64(len(data)), contentType)
}

func (o postObjects) PresignDownload(ctx context.Context, key string, expiry time.Duration, filename, contentType string) (*url.URL, error) {
	return o.Storage.PresignDownload(ctx, key, expiry, filename, contentType)
}

// postRemover deletes the objects of deleted post files after the commit (objectRemover).
type postRemover struct {
	objectRemover
}

var _ socialdomain.ObjectRemover = postRemover{}
