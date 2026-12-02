package domain

import (
	"errors"
	"io"
)

// Post attachments (FR-8.7) and link preview images (FR-8.8); slice 27, chunk 27.1b.

// FormatGIF is read only for link preview images, which are always encoded again.
const FormatGIF Format = "gif"

// PostFileKind is what a user said they attach: an image or a file. The values are the
// contract's.
type PostFileKind string

// Post file kinds.
const (
	KindImage PostFileKind = "image"
	KindFile  PostFileKind = "file"
)

// FittedImage is an image the API encoded itself: a display copy or a preview image.
type FittedImage struct {
	Data          []byte
	ContentType   string // image/jpeg or image/png
	Width, Height int
}

// PreparedPostFile is a checked post attachment, ready to store.
type PreparedPostFile struct {
	Data        []byte // an image without its metadata (but its Orientation), a document as uploaded
	ContentType string
	Extensions  []string
	// Width and Height are an image's size as shown upright; 0 for a file.
	Width, Height int
	// Display is an image's display copy; nil for a file.
	Display *FittedImage
}

// ImageFitter makes the API's own copies of images.
type ImageFitter interface {
	// Fit decodes an image in format f (a GIF's first frame), turns it upright by its EXIF
	// Orientation (JPEG and WebP), scales it down so that its longer side is at most maxSide
	// (never up) and encodes it: as a PNG when it has transparent pixels, else as a JPEG of
	// the given quality. Nothing of the original file but its pixels is kept. It returns
	// ErrInvalidImage when the image cannot be decoded.
	Fit(r io.Reader, f Format, maxSide, quality int) (FittedImage, error)
}

// ErrKindMismatch: the content is an allowed type, but not of the kind the upload named.
var ErrKindMismatch = errors.New("media: the file is not of the kind named")
