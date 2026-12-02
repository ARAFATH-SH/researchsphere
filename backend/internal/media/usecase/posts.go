package usecase

import (
	"bytes"
	"context"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/media/domain"
)

// Post attachments (FR-8.7) and link preview images (FR-8.8); docs/decisions.md, 2026-12-03.
const (
	// DisplayMaxSide and DisplayQuality make an attached image's display copy.
	DisplayMaxSide = 1600
	DisplayQuality = 85
	// PreviewMaxSide and PreviewQuality make a link preview's image.
	PreviewMaxSide = 1200
	PreviewQuality = 85
	// MaxDerivedBytes is the largest copy the API makes (the database's limit too).
	MaxDerivedBytes = 10 << 20
	// TypeWebP is a WebP image's content type; a post keeps the WebP as uploaded.
	TypeWebP = "image/webp"
)

// PostFiles checks post attachments and makes the API's own image copies. Its images share
// the decoding slots of the profile images.
type PostFiles struct {
	images *Images
	fitter domain.ImageFitter
}

// NewPostFiles returns a PostFiles that reads headers with the codec of images.
func NewPostFiles(images *Images, fitter domain.ImageFitter) *PostFiles {
	return &PostFiles{images: images, fitter: fitter}
}

// Prepare checks a post attachment by its content (FR-8.7). An image is a JPEG, PNG or still
// WebP; its metadata is removed losslessly but for its Orientation (StripPostImage) and it
// gets a display copy. A file is a PDF or an Office Open XML document, stored as uploaded.
// Errors: ErrUnsupportedType, ErrKindMismatch, ErrImageTooLarge, ErrInvalidImage,
// ErrFileTooLarge (a display copy over MaxDerivedBytes). The caller checks the size first.
func (p *PostFiles) Prepare(ctx context.Context, data []byte, kind domain.PostFileKind) (domain.PreparedPostFile, error) {
	if format, ok := sniff(data); ok {
		if kind != domain.KindImage {
			return domain.PreparedPostFile{}, domain.ErrKindMismatch
		}
		return p.prepareImage(ctx, data, format)
	}
	var (
		ct  string
		ext []string
	)
	switch {
	case bytes.HasPrefix(data, []byte("%PDF-")):
		ct, ext = TypePDF, []string{".pdf"}
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		var err error
		if ct, ext, err = officeType(data); err != nil {
			return domain.PreparedPostFile{}, err
		}
	default:
		return domain.PreparedPostFile{}, domain.ErrUnsupportedType
	}
	if kind != domain.KindFile {
		return domain.PreparedPostFile{}, domain.ErrKindMismatch
	}
	return domain.PreparedPostFile{Data: data, ContentType: ct, Extensions: ext}, nil
}

func (p *PostFiles) prepareImage(ctx context.Context, data []byte, format domain.Format) (domain.PreparedPostFile, error) {
	if err := p.checkHeader(data, format); err != nil {
		return domain.PreparedPostFile{}, err
	}
	stripped, orientation, err := StripPostImage(data, format)
	if err != nil {
		return domain.PreparedPostFile{}, err
	}
	display, err := p.fit(ctx, stripped, format, DisplayMaxSide, DisplayQuality)
	if err != nil {
		return domain.PreparedPostFile{}, err
	}
	f := domain.PreparedPostFile{Data: stripped, Display: &display}
	switch format {
	case domain.FormatJPEG:
		f.ContentType, f.Extensions = TypeJPEG, []string{".jpg", ".jpeg"}
	case domain.FormatPNG:
		f.ContentType, f.Extensions = TypePNG, []string{".png"}
	default:
		f.ContentType, f.Extensions = TypeWebP, []string{".webp"}
	}
	size, _ := p.images.codec.Size(bytes.NewReader(stripped), format)
	f.Width, f.Height = size.Width, size.Height
	if orientation >= 5 { // a quarter turn: shown the other way round
		f.Width, f.Height = f.Height, f.Width
	}
	return f, nil
}

// PreviewImage checks an image a linked page names and encodes it again as the preview's
// image (FR-8.8): a JPEG, PNG, GIF (its first frame) or still WebP, at most 8,000 pixels a
// side, made at most PreviewMaxSide. Errors: ErrUnsupportedType, ErrImageTooLarge,
// ErrInvalidImage, ErrFileTooLarge.
func (p *PostFiles) PreviewImage(ctx context.Context, data []byte) (domain.FittedImage, error) {
	format, ok := sniff(data)
	if !ok && (bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a"))) {
		format, ok = domain.FormatGIF, true
	}
	if !ok {
		return domain.FittedImage{}, domain.ErrUnsupportedType
	}
	if format != domain.FormatGIF {
		if err := p.checkHeader(data, format); err != nil {
			return domain.FittedImage{}, err
		}
	} else if err := gifHeader(data); err != nil {
		return domain.FittedImage{}, err
	}
	return p.fit(ctx, data, format, PreviewMaxSide, PreviewQuality)
}

// checkHeader refuses an image whose header cannot be read or is over MaxImageSide a side,
// before anything is decoded (a decompression bomb never reaches the decoder).
func (p *PostFiles) checkHeader(data []byte, format domain.Format) error {
	size, err := p.images.codec.Size(bytes.NewReader(data), format)
	if err != nil {
		return err
	}
	if size.Width <= 0 || size.Height <= 0 {
		return domain.ErrInvalidImage
	}
	if size.Width > MaxImageSide || size.Height > MaxImageSide {
		return domain.ErrImageTooLarge
	}
	return nil
}

// gifHeader checks a GIF's logical screen size, from its header, the same way.
func gifHeader(data []byte) error {
	if len(data) < 10 {
		return domain.ErrInvalidImage
	}
	w := int(data[6]) | int(data[7])<<8
	h := int(data[8]) | int(data[9])<<8
	if w == 0 || h == 0 {
		return domain.ErrInvalidImage
	}
	if w > MaxImageSide || h > MaxImageSide {
		return domain.ErrImageTooLarge
	}
	return nil
}

// fit decodes in one of the shared slots.
func (p *PostFiles) fit(ctx context.Context, data []byte, format domain.Format, maxSide, quality int) (domain.FittedImage, error) {
	select {
	case p.images.renders <- struct{}{}:
	case <-ctx.Done():
		return domain.FittedImage{}, ctx.Err()
	}
	out, err := p.fitter.Fit(bytes.NewReader(data), format, maxSide, quality)
	<-p.images.renders
	if err != nil {
		return domain.FittedImage{}, err
	}
	if len(out.Data) > MaxDerivedBytes {
		return domain.FittedImage{}, domain.ErrFileTooLarge
	}
	return out, nil
}
