//go:build integration

// End-to-end tests of post attachments (FR-8.7) and link previews (FR-8.8) through the real
// router, the PostgreSQL adapters, Redis and MinIO, on the test database. The malware scan
// runs with the fake clamd; link previews with a fake fetcher (the safe client's SSRF rules
// are tested in internal/platform/safehttp, the page parser in social/adapter/linkpreview).
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/config"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/testenv"
	socialdomain "github.com/ARAFATH-SH/researchsphere/backend/internal/social/domain"
)

// cleanPostObjects deletes, when the test ends, every object of a post upload, attachment,
// display copy or preview image still recorded: emptying the database does not empty the
// bucket.
func (e mediaEnv) cleanPostObjects(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		rows, err := e.pool.Query(context.Background(), `
			SELECT object_key FROM stored_files WHERE purpose IN ('post_attachment', 'post_display', 'link_preview')
			UNION ALL SELECT object_key FROM post_uploads`)
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			if rows.Scan(&k) == nil {
				_ = e.files.Delete(context.Background(), k)
			}
		}
	})
}

func (e mediaEnv) startPostUpload(t *testing.T, userID, kind, name string, size int) (int, map[string]any) {
	t.Helper()
	return e.call(t, userID, http.MethodPost, "/api/v1/posts/attachments/uploads", fmt.Sprintf(`{"kind":%q,"name":%q,"size":%d}`, kind, name, size))
}

// postAttachment uploads content the way the web client does: start, POST to storage,
// complete. It returns the complete call's answer.
func (e mediaEnv) postAttachment(t *testing.T, userID, kind, name string, content []byte) (int, map[string]any) {
	t.Helper()
	code, ticket := e.startPostUpload(t, userID, kind, name, len(content))
	if code != http.StatusCreated {
		return code, ticket
	}
	if status := postToStorage(t, ticket, content); status != http.StatusNoContent {
		t.Fatalf("storage refused the POST: %d", status)
	}
	return e.call(t, userID, http.MethodPost, "/api/v1/posts/attachments/uploads/"+ticket["id"].(string)+"/complete", "")
}

func (e mediaEnv) mustAttach(t *testing.T, userID, kind, name string, content []byte) string {
	t.Helper()
	code, a := e.postAttachment(t, userID, kind, name, content)
	if code != http.StatusCreated {
		t.Fatalf("attach %s: %d %v", name, code, a)
	}
	return a["id"].(string)
}

func (e mediaEnv) postWith(t *testing.T, userID, body string, ids ...string) (int, map[string]any) {
	t.Helper()
	return e.call(t, userID, http.MethodPost, "/api/v1/posts", fmt.Sprintf(`{"body":%q,"attachmentIds":%s}`, body, idList(ids...)))
}

// attachmentKeys returns the object keys of an attachment and of its display copy.
func (e mediaEnv) attachmentKeys(t *testing.T, fileID string) []string {
	t.Helper()
	rows, err := e.pool.Query(t.Context(), `SELECT f.object_key FROM post_attachments a
		JOIN stored_files f ON f.id = a.file_id OR f.id = a.display_file_id WHERE a.file_id = $1`, fileID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k)
	}
	return keys
}

// fetched is storage's answer to a followed redirect.
type fetched struct {
	StatusCode int
	Header     http.Header
}

// fetch follows a 302 to storage and returns its status, headers and body.
func fetch(t *testing.T, location string) (fetched, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, location, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return fetched{StatusCode: resp.StatusCode, Header: resp.Header}, b
}

func postFilePath(postID, fileID string) string {
	return "/api/v1/posts/" + postID + "/attachments/" + fileID
}

func pngImage(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 200, 255}) //nolint:gosec // small test images
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// docxFile is a minimal Word document that passes the type check.
func docxFile(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, body := range map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ` +
			`ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
		"word/document.xml": "<x/>",
	} {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// phonePhoto is a 64x32 JPEG (left red, right blue) as a phone takes it: EXIF Orientation
// 6 (shown turned 90 degrees clockwise: 32x64, red on top), a camera make and a GPS position.
func phonePhoto(t *testing.T) []byte {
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
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	tiff := []byte("II*\x00\x08\x00\x00\x00")
	tiff = le.AppendUint16(tiff, 3)
	entry := func(tag, typ uint16, count, value uint32) {
		tiff = le.AppendUint16(tiff, tag)
		tiff = le.AppendUint16(tiff, typ)
		tiff = le.AppendUint32(tiff, count)
		tiff = le.AppendUint32(tiff, value)
	}
	makeAt := uint32(8 + 2 + 3*12 + 4)
	gpsAt := makeAt + 16
	entry(0x010F, 2, 16, makeAt)
	entry(0x0112, 3, 1, 6)
	entry(0x8825, 4, 1, gpsAt)
	tiff = le.AppendUint32(tiff, 0)
	tiff = append(tiff, []byte("SECRET-CAMERA\x00\x00\x00")...)
	tiff = le.AppendUint16(tiff, 1)
	entry(0x0002, 2, 12, gpsAt+2+12+4)
	tiff = le.AppendUint32(tiff, 0)
	tiff = append(tiff, []byte("SECRET-GPS\x00\x00")...)
	exif := append([]byte("Exif\x00\x00"), tiff...)
	seg := []byte{0xFF, 0xE1}
	seg = binary.BigEndian.AppendUint16(seg, uint16(len(exif)+2)) //nolint:gosec // a small segment
	seg = append(seg, exif...)
	plain := buf.Bytes()
	out := append([]byte{}, plain[:2]...)
	out = append(out, seg...)
	return append(out, plain[2:]...)
}

// FR-8.7: the start refuses a bad kind, name or size, a file over its limit, more than the
// user's storage and too many uploads; the content decides the type, whatever the name says.
func TestPostAttachmentUploadRules(t *testing.T) {
	cfg := envOptions{}.postConfig()
	cfg.PostStoragePerUserBytes = 64 << 10
	cfg.PostUploadsPerHour = 4
	e := newMediaEnvOnPool(t, testenv.DB(t), "", "", envOptions{postLimits: &cfg})
	e.cleanPostObjects(t)
	ada := e.newProfileUser(t)

	for _, c := range []struct {
		body, field string
	}{
		{`{"kind":"video","name":"a.mp4","size":10}`, "kind"},
		{`{"kind":"image","name":" ","size":10}`, "name"},
		{`{"kind":"image","name":"a.png","size":0}`, "size"},
	} {
		if code, p := e.call(t, ada, http.MethodPost, "/api/v1/posts/attachments/uploads", c.body); code != http.StatusBadRequest || p["field"] != c.field {
			t.Errorf("%s: %d %v, want 400 on %s", c.body, code, p, c.field)
		}
	}
	if code, p := e.startPostUpload(t, ada, "image", "big.png", int(config.DefaultPostImageMaxBytes)+1); code != http.StatusRequestEntityTooLarge || p["code"] != "file_too_large" {
		t.Errorf("image over 10 MB: %d %v", code, p)
	}
	if code, p := e.startPostUpload(t, ada, "file", "big.pdf", int(config.DefaultPostFileMaxBytes)+1); code != http.StatusRequestEntityTooLarge || p["code"] != "file_too_large" {
		t.Errorf("file over 20 MB: %d %v", code, p)
	}
	if code, p := e.startPostUpload(t, ada, "file", "quota.pdf", 65<<10); code != http.StatusRequestEntityTooLarge || p["code"] != "storage_limit_reached" {
		t.Errorf("over the storage quota: %d %v", code, p)
	}

	// Sniffing: text is no file, a PNG is no file, a PDF is no image; the name gets the
	// type's extension.
	if code, p := e.postAttachment(t, ada, "file", "notes.pdf", []byte("just some text, not a PDF")); code != http.StatusUnsupportedMediaType || p["code"] != "unsupported_type" {
		t.Errorf("text as a file: %d %v", code, p)
	}
	if code, p := e.postAttachment(t, ada, "file", "pic.pdf", pngImage(t, 8, 8)); code != http.StatusBadRequest || p["code"] != "type_mismatch" {
		t.Errorf("an image as a file: %d %v", code, p)
	}
	if code, p := e.postAttachment(t, ada, "image", "doc.png", []byte(samplePDF)); code != http.StatusBadRequest || p["code"] != "type_mismatch" {
		t.Errorf("a PDF as an image: %d %v", code, p)
	}
	code, a := e.postAttachment(t, ada, "file", "Quarterly report", docxFile(t))
	if code != http.StatusCreated || a["name"] != "Quarterly report.docx" || a["status"] != "pending" ||
		a["contentType"] != "application/vnd.openxmlformats-officedocument.wordprocessingml.document" || a["width"] != nil {
		t.Errorf("docx: %d %v", code, a)
	}

	// A completed upload cannot be completed again, nor one whose file never arrived.
	code, ticket := e.startPostUpload(t, ada, "image", "late.png", 100)
	if code != http.StatusCreated {
		t.Fatalf("start: %d %v", code, ticket)
	}
	complete := "/api/v1/posts/attachments/uploads/" + ticket["id"].(string) + "/complete"
	if code, p := e.call(t, ada, http.MethodPost, complete, ""); code != http.StatusConflict || p["code"] != "upload_incomplete" {
		t.Errorf("complete before the file arrived: %d %v", code, p)
	}
	bob := e.newProfileUser(t)
	if code, _ := e.call(t, bob, http.MethodPost, complete, ""); code != http.StatusNotFound {
		t.Errorf("another user completes the upload: %d, want 404", code)
	}

	// Four confirmed uploads an hour (POST_UPLOADS_PER_HOUR here): the next start is refused.
	for i := range 3 { // the docx was the first
		e.mustAttach(t, ada, "image", fmt.Sprintf("p%d.png", i), pngImage(t, 4, 4))
	}
	code, p := e.startPostUpload(t, ada, "image", "one-too-many.png", 100)
	if code != http.StatusTooManyRequests || p["code"] != "rate_limited" {
		t.Errorf("fifth upload in the hour: %d %v", code, p)
	}
}

// FR-8.7: a file is served only once the scan found it clean, only to whoever may see the
// post, always as a download; a PDF may also be shown in the viewer with scripts off.
func TestPostAttachmentScanAndVisibility(t *testing.T) {
	e := newMediaEnv(t)
	e.cleanPostObjects(t)
	ada, bob, cat := e.newProfileUser(t), e.newProfileUser(t), e.newProfileUser(t)
	e.friends(t, ada, bob)

	pdf := e.mustAttach(t, ada, "file", "paper.pdf", []byte(samplePDF))
	code, p := e.postWith(t, ada, "", pdf)
	if code != http.StatusCreated || p["body"] != "" {
		t.Fatalf("post with only a file: %d %v", code, p)
	}
	postID := p["id"].(string)
	atts := p["attachments"].([]any)
	if len(atts) != 1 || atts[0].(map[string]any)["status"] != "pending" {
		t.Errorf("attachments = %v", atts)
	}
	// Pending: not served yet. The author is told why; anyone else sees the post without the
	// file, as if it were not there.
	if rec := e.send(t, ada, http.MethodGet, postFilePath(postID, pdf), nil, ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "scan_pending") {
		t.Errorf("the author reads a pending file: %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{postFilePath(postID, pdf), postFilePath(postID, pdf) + "/pdf"} {
		if rec := e.send(t, bob, http.MethodGet, path, nil, ""); rec.Code != http.StatusNotFound {
			t.Errorf("a connection reads pending %s: %d %s", path, rec.Code, rec.Body)
		}
	}
	if _, got := e.call(t, bob, http.MethodGet, "/api/v1/posts/"+postID, ""); len(got["attachments"].([]any)) != 0 {
		t.Errorf("a connection sees pending attachments: %v", got["attachments"])
	}
	if _, got := e.call(t, bob, http.MethodGet, "/api/v1/feed", ""); len(got["items"].([]any)) != 1 ||
		len(got["items"].([]any)[0].(map[string]any)["attachments"].([]any)) != 0 {
		t.Errorf("a connection's feed shows pending attachments: %v", got["items"])
	}
	if _, got := e.call(t, ada, http.MethodGet, "/api/v1/posts/"+postID, ""); len(got["attachments"].([]any)) != 1 {
		t.Errorf("the author's own view lost the pending attachment: %v", got["attachments"])
	}
	e.scanAll(t, &fakeClamd{})
	if _, got := e.call(t, bob, http.MethodGet, "/api/v1/users/"+ada+"/posts", ""); len(got["items"].([]any)) != 1 ||
		len(got["items"].([]any)[0].(map[string]any)["attachments"].([]any)) != 1 {
		t.Errorf("a connection does not see the clean attachment: %v", got["items"])
	}

	rec := e.send(t, bob, http.MethodGet, postFilePath(postID, pdf), nil, "")
	if rec.Code != http.StatusFound || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("clean file: %d %s", rec.Code, rec.Body)
	}
	resp, body := fetch(t, rec.Header().Get("Location"))
	if resp.StatusCode != http.StatusOK || string(body) != samplePDF || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Errorf("download: %d %q %q", resp.StatusCode, resp.Header.Get("Content-Disposition"), body)
	}
	// The viewer's copy: inline, with the compiled PDF's policy (scripts off).
	rec = e.send(t, bob, http.MethodGet, postFilePath(postID, pdf)+"/pdf", nil, "")
	if rec.Code != http.StatusOK || rec.Body.String() != samplePDF || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "inline") {
		t.Errorf("pdf view: %d %v", rec.Code, rec.Header())
	}

	// Visibility is the post's: a non-connection, a blocked user and anyone after the
	// author's delete get 404.
	for _, path := range []string{postFilePath(postID, pdf), postFilePath(postID, pdf) + "/pdf"} {
		if rec := e.send(t, cat, http.MethodGet, path, nil, ""); rec.Code != http.StatusNotFound {
			t.Errorf("a non-connection reads %s: %d", path, rec.Code)
		}
	}
	if rec := e.send(t, bob, http.MethodGet, postFilePath(postID, e.mustAttach(t, ada, "file", "x.pdf", []byte(samplePDF))), nil, ""); rec.Code != http.StatusNotFound {
		t.Errorf("an attachment of no post read through this post: %d", rec.Code)
	}

	// An Office file is never shown inline.
	docx := e.mustAttach(t, ada, "file", "notes.docx", docxFile(t))
	code, p = e.postWith(t, ada, "Notes attached", docx)
	if code != http.StatusCreated {
		t.Fatalf("post: %d %v", code, p)
	}
	docPost := p["id"].(string)
	e.scanAll(t, &fakeClamd{})
	if rec := e.send(t, bob, http.MethodGet, postFilePath(docPost, docx)+"/pdf", nil, ""); rec.Code != http.StatusNotFound {
		t.Errorf("an Office file in the PDF viewer: %d", rec.Code)
	}
	rec = e.send(t, bob, http.MethodGet, postFilePath(docPost, docx), nil, "")
	if rec.Code != http.StatusFound {
		t.Fatalf("docx: %d %s", rec.Code, rec.Body)
	}
	if resp, _ := fetch(t, rec.Header().Get("Location")); !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") ||
		resp.Header.Get("Content-Type") != "application/vnd.openxmlformats-officedocument.wordprocessingml.document" {
		t.Errorf("docx download headers: %v", resp.Header)
	}

	e.block(t, ada, bob)
	if rec := e.send(t, bob, http.MethodGet, postFilePath(docPost, docx), nil, ""); rec.Code != http.StatusNotFound {
		t.Errorf("a blocked user downloads: %d", rec.Code)
	}

	keys := e.attachmentKeys(t, pdf)
	if code, _ := e.call(t, ada, http.MethodDelete, "/api/v1/posts/"+postID, ""); code != http.StatusNoContent {
		t.Fatalf("delete post: %d", code)
	}
	if rec := e.send(t, ada, http.MethodGet, postFilePath(postID, pdf), nil, ""); rec.Code != http.StatusNotFound {
		t.Errorf("the author reads a deleted post's file: %d", rec.Code)
	}
	for _, k := range keys {
		if e.objectExists(t, k) {
			t.Errorf("object %s kept after the post was deleted", k)
		}
	}
}

// FR-8.7: an infected file is deleted and its author told; it is never served.
func TestPostAttachmentInfected(t *testing.T) {
	e := newMediaEnv(t)
	e.cleanPostObjects(t)
	ada, bob := e.newProfileUser(t), e.newProfileUser(t)
	e.friends(t, ada, bob)
	bad := e.mustAttach(t, ada, "file", "invoice.pdf", []byte(eicarPDF))
	code, p := e.postWith(t, ada, "Read this", bad)
	if code != http.StatusCreated {
		t.Fatalf("post: %d %v", code, p)
	}
	postID := p["id"].(string)
	keys := e.attachmentKeys(t, bad)
	e.scanAll(t, &fakeClamd{})

	if rec := e.send(t, ada, http.MethodGet, postFilePath(postID, bad), nil, ""); rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), "file_removed") {
		t.Errorf("the author reads the infected file: %d %s", rec.Code, rec.Body)
	}
	if rec := e.send(t, bob, http.MethodGet, postFilePath(postID, bad), nil, ""); rec.Code != http.StatusNotFound {
		t.Errorf("a connection reads the infected file: %d %s", rec.Code, rec.Body)
	}
	for _, k := range keys {
		if e.objectExists(t, k) {
			t.Errorf("infected object %s kept", k)
		}
	}
	// Only the author learns that a file was removed; a connection sees the post without it.
	_, got := e.call(t, ada, http.MethodGet, "/api/v1/posts/"+postID, "")
	if a := got["attachments"].([]any); len(a) != 1 || a[0].(map[string]any)["status"] != "infected" {
		t.Errorf("the author's attachments = %v", a)
	}
	_, got = e.call(t, bob, http.MethodGet, "/api/v1/posts/"+postID, "")
	if a := got["attachments"].([]any); len(a) != 0 || got["body"] != "Read this" {
		t.Errorf("a connection's view = %v", got)
	}
	items, _ := e.notifications(t, ada, "")
	if len(items) == 0 || items[0]["type"] != "post_attachment_blocked" || items[0]["link"] != "/posts/"+postID {
		t.Errorf("notifications = %v", items)
	}
	// An infected file cannot go on another post.
	if code, p := e.postWith(t, ada, "Again", bad); code != http.StatusBadRequest || p["code"] != "invalid_attachment" {
		t.Errorf("reattach infected: %d %v", code, p)
	}
}

// FR-8.7: at most 4 images or 1 file, never both, the author's own and on one post only; an
// edit adds, removes and reorders them, deleting what it removes.
func TestPostAttachmentEdits(t *testing.T) {
	e := newMediaEnv(t)
	e.cleanPostObjects(t)
	ada, bob := e.newProfileUser(t), e.newProfileUser(t)
	imgs := make([]string, 5)
	for i := range imgs {
		imgs[i] = e.mustAttach(t, ada, "image", fmt.Sprintf("i%d.png", i), pngImage(t, 10+i, 10))
	}
	file := e.mustAttach(t, ada, "file", "f.pdf", []byte(samplePDF))
	bobs := e.mustAttach(t, bob, "image", "b.png", pngImage(t, 4, 4))
	for name, ids := range map[string][]string{
		"five images":    imgs,
		"image and file": {imgs[0], file},
		"another's":      {bobs},
		"repeated":       {imgs[0], imgs[0]},
		"unknown":        {"00000000-0000-4000-8000-000000000000"},
	} {
		if code, p := e.postWith(t, ada, "x", ids...); code != http.StatusBadRequest || p["code"] != "invalid_attachment" || p["field"] != "attachmentIds" {
			t.Errorf("%s: %d %v", name, code, p)
		}
	}
	if code, p := e.call(t, ada, http.MethodPost, "/api/v1/posts", `{"body":"  "}`); code != http.StatusBadRequest || p["field"] != "body" {
		t.Errorf("empty post without attachments: %d %v", code, p)
	}

	code, p := e.postWith(t, ada, "Four pictures", imgs[:4]...)
	if code != http.StatusCreated {
		t.Fatalf("post: %d %v", code, p)
	}
	postID := p["id"].(string)
	if code, p := e.postWith(t, ada, "Stolen", imgs[0]); code != http.StatusBadRequest {
		t.Errorf("an attachment of another post: %d %v", code, p)
	}
	gone := e.attachmentKeys(t, imgs[1])
	if len(gone) != 2 {
		t.Fatalf("an image has its original and display copy: %v", gone)
	}
	// Keep 3, 0 in that order, drop 1 and 2, add 4.
	code, p = e.call(t, ada, http.MethodPatch, "/api/v1/posts/"+postID, `{"attachmentIds":`+idList(imgs[3], imgs[0], imgs[4])+`}`)
	if code != http.StatusOK {
		t.Fatalf("edit: %d %v", code, p)
	}
	var order []string
	for _, a := range p["attachments"].([]any) {
		order = append(order, a.(map[string]any)["id"].(string))
	}
	if strings.Join(order, ",") != strings.Join([]string{imgs[3], imgs[0], imgs[4]}, ",") || p["edited"] != true {
		t.Errorf("order after edit = %v", order)
	}
	for _, k := range gone {
		if e.objectExists(t, k) {
			t.Errorf("object %s of a removed attachment kept", k)
		}
	}
	// Changing images for a file, then removing everything from a post without text.
	if code, p := e.call(t, ada, http.MethodPatch, "/api/v1/posts/"+postID, `{"attachmentIds":`+idList(file)+`}`); code != http.StatusOK || len(p["attachments"].([]any)) != 1 {
		t.Errorf("swap for a file: %d %v", code, p)
	}
	if code, p := e.call(t, ada, http.MethodPatch, "/api/v1/posts/"+postID, `{"body":"","attachmentIds":[]}`); code != http.StatusBadRequest || p["field"] != "body" {
		t.Errorf("edit to nothing: %d %v", code, p)
	}

	// Unattached ones expire after a day; the sweep deletes them and their objects.
	stray := e.mustAttach(t, ada, "image", "stray.png", pngImage(t, 4, 4))
	strayKeys := e.attachmentKeys(t, stray)
	if _, err := e.pool.Exec(t.Context(), "UPDATE post_attachments SET created_at = now() - interval '25 hours', expires_at = now() - interval '1 hour' WHERE file_id = $1", stray); err != nil {
		t.Fatal(err)
	}
	if _, n, err := e.feed.SweepAttachments(t.Context()); err != nil || n != len(strayKeys) {
		t.Fatalf("sweep: %d, %v", n, err)
	}
	for _, k := range strayKeys {
		if e.objectExists(t, k) {
			t.Errorf("expired object %s kept", k)
		}
	}
}

// FR-8.7: a phone photo is stored without its GPS position or camera, keeps its Orientation so
// the downloaded original shows upright, and its display copy is turned upright.
func TestPostPhotoUprightWithoutGPS(t *testing.T) {
	e := newMediaEnv(t)
	e.cleanPostObjects(t)
	ada := e.newProfileUser(t)
	code, a := e.postAttachment(t, ada, "image", "IMG_0001.jpg", phonePhoto(t))
	if code != http.StatusCreated || a["width"] != float64(32) || a["height"] != float64(64) || a["contentType"] != "image/jpeg" {
		t.Fatalf("photo: %d %v", code, a)
	}
	id := a["id"].(string)
	code, p := e.postWith(t, ada, "", id)
	if code != http.StatusCreated {
		t.Fatalf("post: %d %v", code, p)
	}
	postID := p["id"].(string)
	e.scanAll(t, &fakeClamd{})

	rec := e.send(t, ada, http.MethodGet, postFilePath(postID, id), nil, "")
	if rec.Code != http.StatusFound {
		t.Fatalf("original: %d %s", rec.Code, rec.Body)
	}
	_, original := fetch(t, rec.Header().Get("Location"))
	for _, secret := range []string{"SECRET-GPS", "SECRET-CAMERA"} {
		if bytes.Contains(original, []byte(secret)) {
			t.Errorf("the original carries %s", secret)
		}
	}
	// Orientation 6 as a little-endian IFD entry: tag 0x0112, SHORT, count 1, value 6.
	if !bytes.Contains(original, []byte{0x12, 0x01, 0x03, 0x00, 0x01, 0x00, 0x00, 0x00, 0x06, 0x00}) {
		t.Error("the original lost its Orientation, so it would show sideways")
	}
	if img, err := jpeg.Decode(bytes.NewReader(original)); err != nil || img.Bounds().Dx() != 64 {
		t.Errorf("the original's pixels were changed: %v", err)
	}

	rec = e.send(t, ada, http.MethodGet, postFilePath(postID, id)+"?variant=display", nil, "")
	if rec.Code != http.StatusFound {
		t.Fatalf("display: %d %s", rec.Code, rec.Body)
	}
	_, display := fetch(t, rec.Header().Get("Location"))
	img, err := jpeg.Decode(bytes.NewReader(display))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 32 || b.Dy() != 64 {
		t.Errorf("display copy is %v, want 32x64 upright", b)
	}
	if r, g, bl, _ := img.At(16, 8).RGBA(); r < 0xc000 || g > 0x4000 || bl > 0x4000 {
		t.Errorf("display copy top is not red: %x %x %x", r, g, bl)
	}
	if bytes.Contains(display, []byte("Exif")) {
		t.Error("the display copy carries EXIF")
	}
}

// FR-8.7, FR-15.2: an administrator's removal keeps the files, hidden, as a record; an
// administrator downloads one only through its report, and the download is recorded.
func TestReportedPostAttachment(t *testing.T) {
	e := newModEnv(t)
	e.cleanPostObjects(t)
	ada, bob := e.newProfileUser(t), e.newProfileUser(t)
	e.friends(t, ada, bob)
	file := e.mustAttach(t, ada, "file", "spam.pdf", []byte(samplePDF))
	code, p := e.postWith(t, ada, "Buy now", file)
	if code != http.StatusCreated {
		t.Fatalf("post: %d %v", code, p)
	}
	postID := p["id"].(string)
	e.scanAll(t, &fakeClamd{})
	code, r := e.call(t, bob, http.MethodPost, "/api/v1/posts/"+postID+"/reports", `{"reason":"spam"}`)
	if code != http.StatusCreated {
		t.Fatalf("report: %d %v", code, r)
	}
	reportID := r["id"].(string)
	if code, _ := e.adminDo(t, http.MethodPost, "/api/v1/admin/posts/"+postID+"/removal", `{"reason":"Advertising is not allowed"}`); code != http.StatusOK {
		t.Fatalf("remove: %d", code)
	}
	if rec := e.send(t, bob, http.MethodGet, postFilePath(postID, file), nil, ""); rec.Code != http.StatusNotFound {
		t.Errorf("a removed post's file: %d", rec.Code)
	}
	for _, k := range e.attachmentKeys(t, file) {
		if !e.objectExists(t, k) {
			t.Errorf("the removal deleted %s", k)
		}
	}
	code, detail := e.adminDo(t, http.MethodGet, "/api/v1/admin/post-reports/"+reportID, "")
	if code != http.StatusOK || len(detail["attachments"].([]any)) != 1 {
		t.Errorf("report detail: %d %v", code, detail)
	}
	path := "/api/v1/admin/post-reports/" + reportID + "/attachments/" + file
	if rec := e.send(t, bob, http.MethodGet, path, nil, ""); rec.Code != http.StatusForbidden {
		t.Errorf("a researcher downloads through the report: %d", rec.Code)
	}
	rec := e.asAdminRaw(t, e.admin, path)
	if rec.Code != http.StatusFound {
		t.Fatalf("admin download: %d %s", rec.Code, rec.Body)
	}
	if resp, body := fetch(t, rec.Header().Get("Location")); string(body) != samplePDF || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Errorf("admin download: %q", resp.Header.Get("Content-Disposition"))
	}
	var n int
	if err := e.pool.QueryRow(t.Context(), "SELECT count(*) FROM post_report_attachment_downloads WHERE report_id = $1 AND file_id = $2 AND admin_id = $3",
		reportID, file, e.admin).Scan(&n); err != nil || n != 1 {
		t.Errorf("recorded downloads = %d, %v", n, err)
	}
}

// fakeFetcher serves link previews from memory and counts the pages it fetched.
type fakeFetcher struct {
	mu     sync.Mutex
	pages  map[string]socialdomain.PreviewCard
	images map[string][]byte
	calls  map[string]int
}

func (f *fakeFetcher) Page(_ context.Context, url string) (socialdomain.PreviewCard, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[url]++
	c, ok := f.pages[url]
	if !ok {
		return socialdomain.PreviewCard{}, fmt.Errorf("blocked or missing: %s", url)
	}
	return c, nil
}

func (f *fakeFetcher) Image(_ context.Context, url string) ([]byte, error) {
	b, ok := f.images[url]
	if !ok {
		return nil, fmt.Errorf("no image: %s", url)
	}
	return b, nil
}

// noPreviews fetches nothing: test environments never reach the internet.
type noPreviews struct{}

func (noPreviews) Page(context.Context, string) (socialdomain.PreviewCard, error) {
	return socialdomain.PreviewCard{}, fmt.Errorf("no previews in tests")
}

func (noPreviews) Image(context.Context, string) ([]byte, error) {
	return nil, fmt.Errorf("no previews in tests")
}

// FR-8.8: the first link of a post gets a card the server fetched, with an image it stored;
// a page that cannot be fetched gives no card; a card is cached per address.
func TestLinkPreviews(t *testing.T) {
	site := "Example Journal"
	f := &fakeFetcher{
		pages: map[string]socialdomain.PreviewCard{
			"https://journal.example.org/paper": {Title: "A <b>bold</b> result", SiteName: &site, ImageURL: "https://cdn.example.org/fig.png"},
		},
		images: map[string][]byte{"https://cdn.example.org/fig.png": pngImage(t, 40, 20)},
		calls:  map[string]int{},
	}
	e := newMediaEnvOnPool(t, testenv.DB(t), "", "", envOptions{previewFetcher: f})
	e.cleanPostObjects(t)
	ada, bob, cat := e.newProfileUser(t), e.newProfileUser(t), e.newProfileUser(t)
	e.friends(t, ada, bob)

	p := e.post(t, ada, "New paper: https://journal.example.org/paper#results.")
	postID := p["id"].(string)
	if p["linkPreview"] != nil {
		t.Errorf("a card before the worker ran: %v", p["linkPreview"])
	}
	failed := e.post(t, ada, "Internal http://10.0.0.1/admin and https://journal.example.org/paper")["id"].(string)
	for e.feed.PreviewRound(t.Context()) > 0 {
	}
	_, got := e.call(t, bob, http.MethodGet, "/api/v1/posts/"+postID, "")
	card, _ := got["linkPreview"].(map[string]any)
	if card == nil || card["title"] != "A <b>bold</b> result" || card["siteName"] != site || card["hasImage"] != true ||
		card["url"] != "https://journal.example.org/paper" {
		t.Fatalf("card = %v", got["linkPreview"])
	}
	_, got = e.call(t, ada, http.MethodGet, "/api/v1/posts/"+failed, "")
	if got["linkPreview"] != nil {
		t.Errorf("a page that could not be fetched has a card: %v", got["linkPreview"])
	}
	if f.calls["http://10.0.0.1/admin"] != 1 {
		t.Errorf("fetches = %v", f.calls)
	}

	// The image is ours, re-encoded, and follows the post's visibility.
	rec := e.send(t, bob, http.MethodGet, "/api/v1/posts/"+postID+"/link-preview/image", nil, "")
	if rec.Code != http.StatusFound {
		t.Fatalf("preview image: %d %s", rec.Code, rec.Body)
	}
	if u := rec.Header().Get("Location"); strings.Contains(u, "cdn.example.org") {
		t.Errorf("the image is hotlinked: %s", u)
	}
	resp, img := fetch(t, rec.Header().Get("Location"))
	if cfg, format, err := image.DecodeConfig(bytes.NewReader(img)); err != nil || cfg.Width != 40 || resp.Header.Get("Content-Type") != "image/"+format {
		t.Errorf("stored image: %v %s %v", cfg, format, err)
	}
	if rec := e.send(t, cat, http.MethodGet, "/api/v1/posts/"+postID+"/link-preview/image", nil, ""); rec.Code != http.StatusNotFound {
		t.Errorf("a non-connection reads the preview image: %d", rec.Code)
	}

	// Cached for a day: another post with the same address fetches nothing.
	e.post(t, bob, "Same link https://journal.example.org/paper")
	for e.feed.PreviewRound(t.Context()) > 0 {
	}
	if n := f.calls["https://journal.example.org/paper"]; n != 1 {
		t.Errorf("the page was fetched %d times, want once", n)
	}

	// A preview no live post uses is purged after a day, with its image.
	var imageKey string
	if err := e.pool.QueryRow(t.Context(), `SELECT f.object_key FROM link_previews l JOIN stored_files f ON f.id = l.image_file_id
		WHERE l.url = 'https://journal.example.org/paper'`).Scan(&imageKey); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(t.Context(), "UPDATE posts SET deleted_at = now()"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(t.Context(), "UPDATE link_previews SET fetched_at = now() - interval '25 hours'"); err != nil {
		t.Fatal(err)
	}
	if n, err := e.feed.PurgePreviews(t.Context()); err != nil || n != 1 {
		t.Errorf("purge: %d, %v", n, err)
	}
	if e.objectExists(t, imageKey) {
		t.Error("the purged preview's image is kept")
	}
}
