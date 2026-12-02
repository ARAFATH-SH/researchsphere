package imaging

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"testing"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/media/domain"
)

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name) //nolint:gosec // fixed test file names
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func redish(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return r > 0xb000 && g < 0x5000 && b < 0x5000
}

// FR-8.7: the display copy of a photo taken sideways is upright.
func TestFitTurnsUpright(t *testing.T) {
	out, err := Codec{}.Fit(bytes.NewReader(readTestdata(t, "rotated.jpg")), domain.FormatJPEG, 1600, 85)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(out.Data))
	if err != nil {
		t.Fatal(err)
	}
	if out.ContentType != "image/jpeg" || out.Width != 32 || out.Height != 64 || img.Bounds().Dx() != 32 {
		t.Fatalf("fit = %s %dx%d", out.ContentType, out.Width, out.Height)
	}
	if !redish(img.At(16, 8)) || redish(img.At(16, 56)) {
		t.Error("the copy is not upright (red on top)")
	}
	if bytes.Contains(out.Data, []byte("Exif")) {
		t.Error("the copy carries EXIF")
	}
}

func TestFitScalesDownOnly(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 400, 100))
	var buf bytes.Buffer
	_ = png.Encode(&buf, src) // fully transparent
	out, err := Codec{}.Fit(bytes.NewReader(buf.Bytes()), domain.FormatPNG, 200, 85)
	if err != nil || out.Width != 200 || out.Height != 50 || out.ContentType != "image/png" {
		t.Errorf("scaled = %+v, %v", out, err)
	}
	out, err = Codec{}.Fit(bytes.NewReader(readTestdata(t, "still.webp")), domain.FormatWebP, 1600, 85)
	if err != nil || out.Width != 48 || out.Height != 36 || out.ContentType != "image/jpeg" {
		t.Errorf("small webp = %+v, %v", out, err)
	}
}

func TestFitWebPOrientationAndGIF(t *testing.T) {
	still := readTestdata(t, "still.webp")
	vp8x := make([]byte, 10)
	vp8x[0] = 0x08
	vp8x[4], vp8x[7] = 47, 35
	tiff := []byte("II*\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00")
	chunk := func(f string, p []byte) []byte {
		return append(append([]byte(f), binary.LittleEndian.AppendUint32(nil, uint32(len(p)))...), p...) //nolint:gosec // small test chunks
	}
	body := append([]byte("WEBP"), chunk("VP8X", vp8x)...)
	body = append(body, still[12:]...)
	body = append(body, chunk("EXIF", tiff)...)
	webp := append(append([]byte("RIFF"), binary.LittleEndian.AppendUint32(nil, uint32(len(body)))...), body...) //nolint:gosec // small test file
	out, err := Codec{}.Fit(bytes.NewReader(webp), domain.FormatWebP, 1600, 85)
	if err != nil || out.Width != 36 || out.Height != 48 {
		t.Errorf("rotated webp = %dx%d, %v", out.Width, out.Height, err)
	}

	pal := image.NewPaletted(image.Rect(0, 0, 20, 10), color.Palette{color.RGBA{255, 0, 0, 255}})
	var g bytes.Buffer
	_ = gif.Encode(&g, pal, nil)
	out, err = Codec{}.Fit(bytes.NewReader(g.Bytes()), domain.FormatGIF, 1200, 85)
	if err != nil || out.Width != 20 || out.ContentType != "image/jpeg" {
		t.Errorf("gif = %+v, %v", out, err)
	}
	if _, err := (Codec{}).Fit(bytes.NewReader([]byte("GIF89a broken")), domain.FormatGIF, 1200, 85); err == nil {
		t.Error("a broken gif fits")
	}
}
