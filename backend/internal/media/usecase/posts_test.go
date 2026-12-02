package usecase

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"os"
	"testing"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/media/domain"
)

// phoneTIFF is the EXIF of a phone photo: Orientation, Make and a GPS IFD with a position.
func phoneTIFF(orientation int) []byte {
	le := binary.LittleEndian
	t := []byte("II*\x00\x08\x00\x00\x00")
	t = le.AppendUint16(t, 3) // three entries in IFD0
	entry := func(tag, typ uint16, count, value uint32) {
		t = le.AppendUint16(t, tag)
		t = le.AppendUint16(t, typ)
		t = le.AppendUint32(t, count)
		t = le.AppendUint32(t, value)
	}
	makeAt := uint32(8 + 2 + 3*12 + 4)
	gpsAt := makeAt + 16
	entry(0x010F, 2, 16, makeAt)                     // Make, ASCII
	entry(tagOrientation, 3, 1, uint32(orientation)) //nolint:gosec // 1 to 8
	entry(0x8825, 4, 1, gpsAt)                       // GPSInfo IFD
	t = le.AppendUint32(t, 0)
	t = append(t, []byte("SECRET-CAMERA\x00\x00\x00")...)
	t = le.AppendUint16(t, 1)
	entry(0x0002, 2, 12, gpsAt+2+12+4) // GPSLatitude, stored as text for the test
	t = le.AppendUint32(t, 0)
	return append(t, []byte("SECRET-GPS\x00\x00")...)
}

// phonePhoto is a 64x32 JPEG (left red, right blue) with phoneTIFF in its APP1.
func phonePhoto(t *testing.T, orientation int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 64, 32))
	for y := range 32 {
		for x := range 64 {
			c := color.RGBA{255, 0, 0, 255}
			if x >= 32 {
				c = color.RGBA{0, 0, 255, 255}
			}
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	plain := buf.Bytes()
	exif := append([]byte("Exif\x00\x00"), phoneTIFF(orientation)...)
	seg := []byte{0xFF, 0xE1}
	seg = binary.BigEndian.AppendUint16(seg, uint16(len(exif)+2)) //nolint:gosec // a small segment
	seg = append(seg, exif...)
	out := append([]byte{}, plain[:2]...)
	out = append(out, seg...)
	return append(out, plain[2:]...)
}

// FR-8.7: a phone photo keeps its Orientation, and only that; its pixels are untouched.
func TestStripPostImageJPEGKeepsOnlyOrientation(t *testing.T) {
	in := phonePhoto(t, 6)
	out, o, err := StripPostImage(in, domain.FormatJPEG)
	if err != nil || o != 6 {
		t.Fatalf("strip: %d, %v", o, err)
	}
	if jpegOrientation(out) != 6 {
		t.Error("the stripped photo lost its Orientation")
	}
	for _, gone := range []string{"SECRET-CAMERA", "SECRET-GPS"} {
		if bytes.Contains(out, []byte(gone)) {
			t.Errorf("%s kept", gone)
		}
	}
	if !bytes.Contains(out, minimalJPEGExif(6)) {
		t.Error("the EXIF is not the minimal one")
	}
	// Without the inserted segment, the image is the original's without its EXIF segment.
	exifLen := 2 + int(binary.BigEndian.Uint16(in[4:6]))
	want := append(append([]byte{}, in[:2]...), in[2+exifLen:]...)
	got := append(append([]byte{}, out[:2]...), out[2+len(minimalJPEGExif(6)):]...)
	if !bytes.Equal(got, want) {
		t.Error("the image data changed")
	}
	// Upright: no EXIF at all.
	out, o, err = StripPostImage(phonePhoto(t, 1), domain.FormatJPEG)
	if err != nil || o != 1 || bytes.Contains(out, []byte("Exif")) {
		t.Errorf("upright photo: %d, %v, exif kept %v", o, err, bytes.Contains(out, []byte("Exif")))
	}
}

func riffChunk(fourcc string, payload []byte) []byte {
	c := append([]byte(fourcc), binary.LittleEndian.AppendUint32(nil, uint32(len(payload)))...) //nolint:gosec // small test chunks
	c = append(c, payload...)
	if len(payload)%2 == 1 {
		c = append(c, 0)
	}
	return c
}

// extendedWebP wraps the still fixture's VP8 chunk in the extended format with EXIF and XMP.
func extendedWebP(t *testing.T, orientation int) (webp, vp8 []byte) {
	t.Helper()
	still, err := os.ReadFile("../adapter/imaging/testdata/still.webp")
	if err != nil {
		t.Fatal(err)
	}
	vp8 = still[12:]
	vp8x := make([]byte, 10)
	vp8x[0] = webpFlagEXIF | webpFlagXMP
	w, h := 48-1, 36-1
	vp8x[4], vp8x[5], vp8x[6] = byte(w), byte(w>>8), byte(w>>16)
	vp8x[7], vp8x[8], vp8x[9] = byte(h), byte(h>>8), byte(h>>16)
	body := []byte("WEBP")
	body = append(body, riffChunk("VP8X", vp8x)...)
	body = append(body, vp8...)
	body = append(body, riffChunk("EXIF", phoneTIFF(orientation))...)
	body = append(body, riffChunk("XMP ", []byte("<x:xmpmeta>SECRET-XMP</x:xmpmeta>"))...)
	out := append([]byte("RIFF"), binary.LittleEndian.AppendUint32(nil, uint32(len(body)))...) //nolint:gosec // small test file
	return append(append(out, body...), "appended"...), vp8
}

func TestStripPostImageWebP(t *testing.T) {
	in, vp8 := extendedWebP(t, 8)
	out, o, err := StripPostImage(in, domain.FormatWebP)
	if err != nil || o != 8 {
		t.Fatalf("strip: %d, %v", o, err)
	}
	for _, gone := range []string{"SECRET-CAMERA", "SECRET-GPS", "SECRET-XMP", "XMP ", "appended"} {
		if bytes.Contains(out, []byte(gone)) {
			t.Errorf("%q kept", gone)
		}
	}
	if !bytes.Contains(out, vp8) {
		t.Error("the image chunk changed")
	}
	if flags := out[20]; flags&webpFlagEXIF == 0 || flags&webpFlagXMP != 0 {
		t.Errorf("VP8X flags = %08b", flags)
	}
	if !bytes.HasSuffix(out, riffChunk("EXIF", minimalTIFF(8))) {
		t.Error("the minimal EXIF chunk is not at the end")
	}
	if int(binary.LittleEndian.Uint32(out[4:8])) != len(out)-8 {
		t.Error("RIFF size is wrong")
	}

	in, _ = extendedWebP(t, 1)
	out, o, err = StripPostImage(in, domain.FormatWebP)
	if err != nil || o != 1 || bytes.Contains(out, []byte("EXIF")) || out[20]&webpFlagEXIF != 0 {
		t.Errorf("upright WebP: %d, %v", o, err)
	}
	still, _ := os.ReadFile("../adapter/imaging/testdata/still.webp")
	if out, _, err := StripPostImage(still, domain.FormatWebP); err != nil || !bytes.Equal(out, still) {
		t.Errorf("a simple WebP changed: %v", err)
	}
	for _, bad := range [][]byte{[]byte("RIFF\xff\x00\x00\x00WEBPVP8 "), []byte("RIFF\x04\x00\x00\x00WEBP")} {
		if _, _, err := StripPostImage(bad, domain.FormatWebP); !errors.Is(err, domain.ErrInvalidImage) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// fakeFitter records what it fits and returns a small JPEG description.
type fakeFitter struct {
	formats []domain.Format
	size    int
	err     error
}

func (f *fakeFitter) Fit(_ io.Reader, format domain.Format, maxSide, _ int) (domain.FittedImage, error) {
	f.formats = append(f.formats, format)
	if f.err != nil {
		return domain.FittedImage{}, f.err
	}
	n := f.size
	if n == 0 {
		n = 10
	}
	return domain.FittedImage{Data: make([]byte, n), ContentType: TypeJPEG, Width: maxSide, Height: maxSide / 2}, nil
}

func newPostFiles(codec *fakeCodec, fitter *fakeFitter) *PostFiles {
	f := newImagesFixture()
	f.svc.codec = codec
	return NewPostFiles(f.svc, fitter)
}

func TestPreparePostFile(t *testing.T) {
	fitter := &fakeFitter{}
	p := newPostFiles(&fakeCodec{size: domain.ImageSize{Width: 64, Height: 32}}, fitter)
	ctx := t.Context()

	f, err := p.Prepare(ctx, phonePhoto(t, 6), domain.KindImage)
	if err != nil || f.ContentType != TypeJPEG || f.Display == nil || f.Width != 32 || f.Height != 64 {
		t.Fatalf("photo: %+v, %v", f, err)
	}
	if bytes.Contains(f.Data, []byte("SECRET-GPS")) || jpegOrientation(f.Data) != 6 {
		t.Error("photo not stripped to its Orientation")
	}
	docx := officeFile(t, "word/document.xml", "application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml", "word/document.xml")
	docm := officeFile(t, "word/document.xml", "application/vnd.ms-word.document.macroEnabled.main+xml", "word/document.xml")
	tests := []struct {
		name string
		data []byte
		kind domain.PostFileKind
		want error
		ct   string
	}{
		{"pdf", []byte("%PDF-1.7\n..."), domain.KindFile, nil, TypePDF},
		{"docx", docx, domain.KindFile, nil, TypeDOCX},
		{"image named a file", phonePhoto(t, 1), domain.KindFile, domain.ErrKindMismatch, ""},
		{"pdf named an image", []byte("%PDF-1.7\n"), domain.KindImage, domain.ErrKindMismatch, ""},
		{"macro-enabled", docm, domain.KindFile, domain.ErrUnsupportedType, ""},
		{"program", []byte("MZ\x90\x00 this program"), domain.KindFile, domain.ErrUnsupportedType, ""},
		{"old Office", []byte("\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1"), domain.KindFile, domain.ErrUnsupportedType, ""},
		{"html", []byte("<html><script>"), domain.KindImage, domain.ErrUnsupportedType, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, err := p.Prepare(ctx, tt.data, tt.kind)
			if !errors.Is(err, tt.want) || (err == nil && (f.ContentType != tt.ct || f.Display != nil || !bytes.Equal(f.Data, tt.data))) {
				t.Errorf("Prepare = %+v, %v; want %s, %v", f.ContentType, err, tt.ct, tt.want)
			}
		})
	}
	big := newPostFiles(&fakeCodec{size: domain.ImageSize{Width: 8001, Height: 2}}, fitter)
	if _, err := big.Prepare(ctx, phonePhoto(t, 1), domain.KindImage); !errors.Is(err, domain.ErrImageTooLarge) {
		t.Errorf("an image over 8000 px: %v", err)
	}
}

// FR-8.8: a linked page's image is checked from its header and always encoded again.
func TestPreviewImage(t *testing.T) {
	fitter := &fakeFitter{}
	p := newPostFiles(&fakeCodec{size: domain.ImageSize{Width: 640, Height: 480}}, fitter)
	gif := []byte("GIF89a\x40\x00\x20\x00\x00\x00\x00;")
	if out, err := p.PreviewImage(t.Context(), gif); err != nil || out.Width != PreviewMaxSide || fitter.formats[0] != domain.FormatGIF {
		t.Errorf("gif: %+v, %v", out, err)
	}
	bomb := []byte("GIF89a\x28\x23\x28\x23\x00\x00\x00;") // 9000x9000
	if _, err := p.PreviewImage(t.Context(), bomb); !errors.Is(err, domain.ErrImageTooLarge) {
		t.Errorf("gif bomb: %v", err)
	}
	if _, err := p.PreviewImage(t.Context(), []byte("<svg onload=alert(1)>")); !errors.Is(err, domain.ErrUnsupportedType) {
		t.Errorf("svg: %v", err)
	}
	p = newPostFiles(&fakeCodec{size: domain.ImageSize{Width: 640, Height: 480}}, &fakeFitter{size: MaxDerivedBytes + 1})
	if _, err := p.PreviewImage(t.Context(), phonePhoto(t, 1)); !errors.Is(err, domain.ErrFileTooLarge) {
		t.Errorf("huge result: %v", err)
	}
}
