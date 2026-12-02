package usecase

import (
	"bufio"
	"bytes"
	"encoding/binary"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/media/domain"
)

// markerAPP1 holds EXIF and XMP in a JPEG.
const markerAPP1 = 0xE1

// StripPostImage removes an image's metadata without encoding it again (FR-8.7), as a
// project figure's is (StripFigure: the pixel data is kept byte for byte), except that a JPEG
// or WebP whose EXIF said it is rotated or mirrored gets a minimal EXIF back holding only
// that Orientation. It returns the image and its Orientation (1 when upright). Errors wrap
// domain.ErrInvalidImage.
func StripPostImage(data []byte, f domain.Format) ([]byte, int, error) {
	switch f {
	case domain.FormatJPEG:
		orientation := jpegOrientation(data)
		var buf bytes.Buffer
		if _, err := stripJPEG(bufio.NewReader(bytes.NewReader(data)), &buf); err != nil {
			return nil, 0, err
		}
		out := buf.Bytes()
		if orientation == 1 {
			return out, 1, nil
		}
		// Right after the start of image, where EXIF readers look first.
		withExif := make([]byte, 0, len(out)+40)
		withExif = append(withExif, out[:2]...)
		withExif = append(withExif, minimalJPEGExif(orientation)...)
		return append(withExif, out[2:]...), orientation, nil
	case domain.FormatPNG:
		var buf bytes.Buffer
		if _, err := stripPNG(bufio.NewReader(bytes.NewReader(data)), &buf); err != nil {
			return nil, 0, err
		}
		return buf.Bytes(), 1, nil
	case domain.FormatWebP:
		return stripWebP(data)
	}
	return nil, 0, invalid("unknown format %q", f)
}

// WebP chunks kept: the image itself, its alpha, animation frames and the colour profile.
// EXIF and XMP, and every chunk unknown to the format, are dropped.
var webpKept = map[string]bool{"VP8X": true, "VP8 ": true, "VP8L": true, "ALPH": true, "ANIM": true, "ANMF": true, "ICCP": true}

// VP8X flags.
const (
	webpFlagEXIF = 0x08
	webpFlagXMP  = 0x04
)

// stripWebP walks the RIFF chunks of a WebP, keeping the image chunks byte for byte. Only the
// extended format (VP8X) can carry EXIF; its flags are set to what is left, and a minimal
// EXIF chunk with the Orientation is written at the end, where the format puts metadata.
// Anything after the RIFF container is dropped.
func stripWebP(data []byte) ([]byte, int, error) {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return nil, 0, invalid("webp: not a RIFF WEBP container")
	}
	end := 8 + int(binary.LittleEndian.Uint32(data[4:8]))
	if end > len(data) || end < 12 {
		return nil, 0, invalid("webp: truncated container")
	}
	var (
		kept        [][]byte
		vp8x        []byte
		orientation = 1
		image       bool
	)
	for pos := 12; pos < end; {
		if pos+8 > end {
			return nil, 0, invalid("webp: truncated chunk header")
		}
		fourcc := string(data[pos : pos+4])
		size := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		next := pos + 8 + size + size%2
		if size < 0 || pos+8+size > end || next > end+1 {
			return nil, 0, invalid("webp: chunk %q runs past the container", fourcc)
		}
		next = min(next, end)
		payload := data[pos+8 : pos+8+size]
		switch {
		case fourcc == "EXIF":
			orientation = tiffOrientation(bytes.TrimPrefix(payload, []byte("Exif\x00\x00")))
		case webpKept[fourcc]:
			chunk := append([]byte(nil), data[pos:next]...)
			if len(chunk)%2 == 1 {
				chunk = append(chunk, 0)
			}
			if fourcc == "VP8X" {
				if vp8x != nil || size < 10 {
					return nil, 0, invalid("webp: bad extended header")
				}
				vp8x = chunk
			}
			if fourcc == "VP8 " || fourcc == "VP8L" || fourcc == "ANMF" {
				image = true
			}
			kept = append(kept, chunk)
		}
		pos = next
	}
	if !image {
		return nil, 0, invalid("webp: no image data")
	}
	if vp8x == nil {
		orientation = 1 // the simple format cannot hold EXIF
	} else {
		vp8x[8] &^= webpFlagEXIF | webpFlagXMP
		if orientation != 1 {
			vp8x[8] |= webpFlagEXIF
		}
	}
	if orientation != 1 {
		tiff := minimalTIFF(orientation)
		chunk := append([]byte("EXIF"), binary.LittleEndian.AppendUint32(nil, uint32(len(tiff)))...) //nolint:gosec // 26 bytes
		kept = append(kept, append(chunk, tiff...))                                                  // 26 bytes: no padding
	}
	out := []byte("RIFF\x00\x00\x00\x00WEBP")
	for _, c := range kept {
		out = append(out, c...)
	}
	binary.LittleEndian.PutUint32(out[4:8], uint32(len(out)-8)) //nolint:gosec // at most the input, which the size limit keeps far below 4 GiB
	return out, orientation, nil
}
