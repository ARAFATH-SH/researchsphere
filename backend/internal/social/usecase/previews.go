package usecase

import (
	"context"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/social/domain"
)

// Link previews (FR-8.8; docs/decisions.md 2026-12-03). A post's first web address is
// queued when the post is saved; a worker in the API fetches the page through the safe
// client, keeps og:title, og:site_name, og:description and og:image (encoded again, stored
// by us), and caches the card per address for 24 hours. Any failure means no card.
const (
	// MaxPreviewURL is the longest address previewed (the database's limit too).
	MaxPreviewURL = 2048
	// PreviewWorkers is how many pages are fetched at once; PreviewLease how long a claim
	// lasts; PreviewPoll how often the worker looks when nobody woke it.
	PreviewWorkers = 2
	PreviewLease   = 2 * time.Minute
	PreviewPoll    = 30 * time.Second
	// PreviewPurgeEvery is how often previews no live post uses are deleted.
	PreviewPurgeEvery = time.Hour
)

// PreviewDeps is what previews need besides the attachments' storage and image check.
type PreviewDeps struct {
	Store   domain.PreviewStore
	Fetcher domain.PreviewFetcher
}

// FirstLink returns the first web address in a post's text that a preview may be made for,
// in the form it is cached by, or nil (FR-8.8). An address starts with http:// or https://
// (any case) at the start of the text or after a character that is not a letter or digit,
// and runs to the next space, control character or one of <>"'`; trailing punctuation
// (.,;:!?) and closing brackets without their opening one are not part of it. An address with
// a user name or password, without a host, or over MaxPreviewURL is skipped for the next one.
// The fragment is dropped; the scheme and host are written in lower case.
func FirstLink(text string) *string {
	lower := strings.ToLower(text)
	for i := 0; i < len(text); {
		j := nextScheme(lower, i)
		if j < 0 {
			return nil
		}
		end := j
		for end < len(text) && !stopsLink(text[end]) {
			end++
		}
		candidate := trimLink(text[j:end])
		i = end
		if u := previewURL(candidate); u != nil {
			return u
		}
		if i == j {
			i++
		}
	}
	return nil
}

func nextScheme(lower string, from int) int {
	for i := from; i < len(lower); i++ {
		if !strings.HasPrefix(lower[i:], "http://") && !strings.HasPrefix(lower[i:], "https://") {
			continue
		}
		if i > 0 && isWordByte(lower[i-1]) {
			continue
		}
		return i
	}
	return -1
}

func isWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b >= 0x80
}

func stopsLink(b byte) bool {
	return b <= ' ' || b == 0x7f || strings.IndexByte(`<>"'`+"`", b) >= 0
}

// trimLink drops trailing punctuation and unbalanced closing brackets.
func trimLink(s string) string {
	for len(s) > 0 {
		last := s[len(s)-1]
		switch {
		case strings.IndexByte(".,;:!?", last) >= 0:
			s = s[:len(s)-1]
		case last == ')' && strings.Count(s, "(") < strings.Count(s, ")"),
			last == ']' && strings.Count(s, "[") < strings.Count(s, "]"),
			last == '}' && strings.Count(s, "{") < strings.Count(s, "}"):
			s = s[:len(s)-1]
		default:
			return s
		}
	}
	return s
}

func previewURL(s string) *string {
	if len(s) > MaxPreviewURL {
		return nil
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil
	}
	if scheme := strings.ToLower(u.Scheme); scheme != "http" && scheme != "https" {
		return nil
	}
	if u.User != nil || u.Hostname() == "" || u.Opaque != "" {
		return nil
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Fragment, u.RawFragment = "", ""
	out := u.String()
	if len(out) < 10 || len(out) > MaxPreviewURL || strings.ContainsAny(out, " \t\r\n") {
		return nil
	}
	return &out
}

// queuePreview queues the address in the write's transaction.
func (s *FeedService) queuePreview(ctx context.Context, url *string) error {
	if url == nil || s.d.Previews.Store == nil {
		return nil
	}
	return s.d.Previews.Store.EnsurePreview(ctx, *url)
}

// wakePreviews tells the worker, once the post is committed, that there may be work.
func (s *FeedService) wakePreviews(url *string) {
	if url == nil {
		return
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// RunPreviews fetches queued previews until ctx ends: when woken by a post, and every
// PreviewPoll; and deletes the previews no live post uses every PreviewPurgeEvery.
func (s *FeedService) RunPreviews(ctx context.Context) {
	if s.d.Previews.Store == nil || s.d.Previews.Fetcher == nil || s.attachmentsOn() != nil {
		return
	}
	poll := time.NewTicker(PreviewPoll)
	defer poll.Stop()
	lastPurge := time.Time{}
	for {
		for ctx.Err() == nil {
			if s.PreviewRound(ctx) == 0 {
				break
			}
		}
		if time.Since(lastPurge) >= PreviewPurgeEvery {
			lastPurge = time.Now()
			if n, err := s.PurgePreviews(ctx); err != nil && ctx.Err() == nil {
				s.d.Logger.ErrorContext(ctx, "link preview purge failed", slog.Any("error", err))
			} else if n > 0 {
				s.d.Logger.InfoContext(ctx, "link previews purged", slog.Int("previews", n))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-poll.C:
		}
	}
}

// PreviewRound claims up to PreviewWorkers queued previews, fetches them at once and returns
// how many it claimed.
func (s *FeedService) PreviewRound(ctx context.Context) int {
	jobs, err := s.d.Previews.Store.ClaimPreviews(ctx, PreviewWorkers, PreviewLease)
	if err != nil {
		if ctx.Err() == nil {
			s.d.Logger.ErrorContext(ctx, "link preview claim failed", slog.Any("error", err))
		}
		return 0
	}
	var wg sync.WaitGroup
	for _, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.preview(ctx, j)
		}()
	}
	wg.Wait()
	return len(jobs)
}

// preview fetches one page and stores its card, or that there is none. The host and the
// outcome are logged, never the page's text.
func (s *FeedService) preview(ctx context.Context, job domain.PreviewJob) {
	host := ""
	if u, err := url.Parse(job.URL); err == nil {
		host = u.Hostname()
	}
	var result domain.PreviewResult
	card, err := s.d.Previews.Fetcher.Page(ctx, job.URL)
	if err != nil {
		s.d.Logger.InfoContext(ctx, "no link preview", slog.String("host", host), slog.Any("error", err))
	} else {
		result.Card = &card
		if card.ImageURL != "" {
			result.Image = s.previewImage(ctx, job, card.ImageURL, host)
		}
	}
	var keys []string
	var finished bool
	err = s.d.Tx.InTx(ctx, func(ctx context.Context) error {
		var err error
		finished, keys, err = s.d.Previews.Store.FinishPreview(ctx, job, result)
		if err == nil {
			s.d.Attachments.Remover.RemoveAfterCommit(ctx, keys)
		}
		return err
	})
	if (err != nil || !finished) && result.Image != nil {
		s.dropPreviewImage(ctx, *result.Image)
	}
	if err != nil && ctx.Err() == nil {
		s.d.Logger.ErrorContext(ctx, "link preview not stored", slog.String("host", host), slog.Any("error", err))
	}
}

// previewImage fetches, checks, encodes and stores the card's image; nil when any step fails.
func (s *FeedService) previewImage(ctx context.Context, job domain.PreviewJob, imageURL, host string) *domain.StoredImage {
	data, err := s.d.Previews.Fetcher.Image(ctx, imageURL)
	if err != nil {
		s.d.Logger.InfoContext(ctx, "no link preview image", slog.String("host", host), slog.Any("error", err))
		return nil
	}
	img, err := s.d.Attachments.Files.PreviewImage(ctx, data)
	if err != nil {
		s.d.Logger.InfoContext(ctx, "link preview image refused", slog.String("host", host), slog.Any("error", err))
		return nil
	}
	id, err := newID()
	if err != nil {
		return nil
	}
	stored := domain.StoredImage{FileID: id, ObjectKey: "link-previews/" + job.ID + "/" + id,
		ContentType: img.ContentType, Size: int64(len(img.Data)), Width: img.Width, Height: img.Height}
	if err := s.d.Attachments.Objects.Put(ctx, stored.ObjectKey, img.Data, img.ContentType); err != nil {
		s.d.Logger.WarnContext(ctx, "link preview image not stored", slog.Any("error", err))
		return nil
	}
	if err := s.d.Previews.Store.InsertPreviewImage(ctx, stored); err != nil {
		s.dropObjects(ctx, []string{stored.ObjectKey})
		s.d.Logger.WarnContext(ctx, "link preview image not recorded", slog.Any("error", err))
		return nil
	}
	return &stored
}

// dropPreviewImage deletes an image no preview took; its row's trigger queues the object.
func (s *FeedService) dropPreviewImage(ctx context.Context, img domain.StoredImage) {
	ctx = context.WithoutCancel(ctx)
	if err := s.d.Previews.Store.DeletePreviewImage(ctx, img.FileID); err != nil {
		s.d.Logger.WarnContext(ctx, "unused link preview image not deleted", slog.Any("error", err))
		return
	}
	s.dropObjects(ctx, []string{img.ObjectKey})
}

// PurgePreviews deletes a batch of previews no live post uses, with their images.
func (s *FeedService) PurgePreviews(ctx context.Context) (int, error) {
	var keys []string
	err := s.d.Tx.InTx(ctx, func(ctx context.Context) error {
		var err error
		keys, err = s.d.Previews.Store.PurgePreviews(ctx, SweepBatch)
		if err == nil {
			s.d.Attachments.Remover.RemoveAfterCommit(ctx, keys)
		}
		return err
	})
	return len(keys), err
}

// PreviewImageURL returns a short-lived URL of the card image of a post viewerID may see.
func (s *FeedService) PreviewImageURL(ctx context.Context, viewerID, postID string) (*url.URL, error) {
	if s.d.Previews.Store == nil || s.attachmentsOn() != nil {
		return nil, domain.ErrNotFound
	}
	if _, err := s.d.Store.AuthorOf(ctx, viewerID, postID); err != nil {
		return nil, err
	}
	key, ct, err := s.d.Previews.Store.PreviewImageKey(ctx, postID)
	if err != nil {
		return nil, err
	}
	return s.d.Attachments.Objects.PresignDownload(ctx, key, DownloadExpiry, "preview"+displayExt(ct), ct)
}
