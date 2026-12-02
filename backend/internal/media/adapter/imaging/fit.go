package imaging

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"

	"golang.org/x/image/draw"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/media/domain"
)

var _ domain.ImageFitter = Codec{}

// Fit decodes the image, turns it upright, scales it down with Catmull-Rom to fit maxSide and
// encodes it again (FR-8.7 display copies, FR-8.8 preview images).
func (Codec) Fit(r io.Reader, f domain.Format, maxSide, quality int) (domain.FittedImage, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return domain.FittedImage{}, fmt.Errorf("read image: %w", err)
	}
	var src image.Image
	if f == domain.FormatGIF {
		src, err = gif.Decode(bytes.NewReader(data)) // the first frame
		if err != nil {
			return domain.FittedImage{}, fmt.Errorf("%w: %v", domain.ErrInvalidImage, err) //nolint:errorlint // as in Size
		}
	} else if src, err = decode(bytes.NewReader(data), f); err != nil {
		return domain.FittedImage{}, err
	}

	orientation := 1
	switch f {
	case domain.FormatJPEG:
		orientation = exifOrientation(data)
	case domain.FormatWebP:
		orientation = webpOrientation(data)
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return domain.FittedImage{}, domain.ErrInvalidImage
	}
	if longer := max(w, h); longer > maxSide {
		w, h = max(1, w*maxSide/longer), max(1, h*maxSide/longer)
	}
	transparent := !opaque(src)
	scaled := image.NewRGBA(image.Rect(0, 0, w, h))
	if !transparent {
		draw.Draw(scaled, scaled.Bounds(), image.White, image.Point{}, draw.Src)
	}
	draw.CatmullRom.Scale(scaled, scaled.Bounds(), src, b, draw.Over, nil)
	img := orient(scaled, orientation)

	var buf bytes.Buffer
	out := domain.FittedImage{ContentType: "image/jpeg", Width: img.Bounds().Dx(), Height: img.Bounds().Dy()}
	if transparent {
		out.ContentType = "image/png"
		err = (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&buf, img)
	} else {
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality})
	}
	if err != nil {
		return domain.FittedImage{}, fmt.Errorf("encode: %w", err)
	}
	out.Data = buf.Bytes()
	return out, nil
}

// webpOrientation reads the Orientation of an extended WebP's EXIF chunk, or 1.
func webpOrientation(data []byte) int {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 1
	}
	end := min(len(data), 8+int(binary.LittleEndian.Uint32(data[4:8])))
	for pos := 12; pos+8 <= end; {
		size := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		if pos+8+size > end {
			return 1
		}
		if string(data[pos:pos+4]) == "EXIF" {
			return tiffOrientation(bytes.TrimPrefix(data[pos+8:pos+8+size], []byte("Exif\x00\x00")))
		}
		pos += 8 + size + size%2
	}
	return 1
}
