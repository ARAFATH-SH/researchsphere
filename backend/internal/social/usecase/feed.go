package usecase

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/social/domain"
)

// Feed limits (FR-8, docs/decisions.md 2026-12-02).
const (
	MaxPostLength    = 5000 // FR-8.1
	MaxCommentLength = 2000 // FR-8.4
	MaxReportDetails = 1000
	FeedPageSize     = 20 // FR-8.2
	CommentPageSize  = 50
	PostsPerDay      = 20
	EditsPerDay      = 50
	CommentsPerDay   = 100
	ReportsPerDay    = 20
	FeedWindow       = 24 * time.Hour

	// Post search (AI-5.3), as project search.
	PostSearchPageSize    = 20
	MaxPostSearchPage     = 50
	MinPostQuery          = 2
	MaxPostKeywordQuery   = 100
	MaxPostMeaningQuery   = 300
	PostSearchesPerWindow = 60
	PostSearchWindow      = time.Minute
	// DefaultSearchAITimeout bounds a query embedding; after it the keyword search runs (AI-5.4).
	DefaultSearchAITimeout = 1500 * time.Millisecond
	// QueryVectorTTL is how long a query vector is kept.
	QueryVectorTTL = 24 * time.Hour
	// RRFK, HybridDepth and HybridMax are those of researcher and project search.
	RRFK        = 60
	HybridDepth = 50
	HybridMax   = 100
)

// The reasons a user may give for a report, as for messages and projects (FR-15.11).
var reportReasons = []string{"spam", "harassment", "inappropriate", "other"}

// FeedDeps is what FeedService needs.
type FeedDeps struct {
	Store       domain.FeedStore
	Tx          domain.Transactor
	Actors      domain.Actors
	Notifier    domain.FeedNotifier
	Limits      domain.FeedLimits
	Embedder    domain.QueryEmbedder // nil: every auto search falls back to keywords
	VectorCache domain.QueryVectorCache
	AITimeout   time.Duration
	Logger      *slog.Logger
	// Attachments (FR-8.7): a nil Store or Objects turns them off.
	Attachments domain.AttachmentDeps
	// Previews (FR-8.8): a nil Store turns them off; a nil Fetcher queues but never fetches.
	Previews PreviewDeps
	Now      func() time.Time
}

// FeedService handles posts, likes, comments and their reports (FR-8, FR-15.2) and post
// search (AI-5.3).
type FeedService struct {
	d    FeedDeps
	ai   searchAI
	wake chan struct{} // tells the preview worker a preview was queued
}

// searchAI is the state hybrid search keeps between calls.
type searchAI struct {
	down  atomic.Bool
	mu    sync.Mutex
	model string
}

func (a *searchAI) lastModel() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.model
}

func (a *searchAI) setModel(m string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.model = m
}

// NewFeed returns a FeedService.
func NewFeed(d FeedDeps) *FeedService {
	if d.AITimeout <= 0 {
		d.AITimeout = DefaultSearchAITimeout
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &FeedService{d: d, wake: make(chan struct{}, 1)}
}

// CleanText trims a body and checks it is plain text: 1 to maxLen characters, valid UTF-8,
// and no control character but a line break or a tab (NFR-8.2). Line breaks are kept as
// written, with \r\n made \n.
func CleanText(s string, maxLen int) (string, bool) {
	if !utf8.ValidString(s) {
		return "", false
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSpace(s)
	n := utf8.RuneCountInString(s)
	if n < 1 || n > maxLen {
		return "", false
	}
	for _, r := range s {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || r == ' ' || r == ' ') {
			return "", false
		}
	}
	return s, true
}

// refuseSuspended returns *SuspendedError when the user is suspended now. Inside a
// transaction it holds the user's row (decisions.md, 2026-11-05).
func (s *FeedService) refuseSuspended(ctx context.Context, userID string) error {
	st, err := s.d.Actors.Standing(ctx, userID)
	if err != nil {
		return err
	}
	if st.Suspended {
		return &domain.SuspendedError{Reason: st.SuspensionReason, Until: st.SuspendedUntil}
	}
	return nil
}

// checkLimit returns *RateLimitedError when the user has used up the limiter's window. When
// the count cannot be read the write goes ahead (fail open, as every limit).
func (s *FeedService) checkLimit(ctx context.Context, l domain.RequestLimiter, userID string, limit int) error {
	used, left, err := l.Used(ctx, userID)
	switch {
	case err != nil:
		s.d.Logger.WarnContext(ctx, "feed rate limit unavailable, allowing the write", slog.Any("error", err))
	case used >= limit:
		return &domain.RateLimitedError{RetryAfter: left}
	}
	return nil
}

func (s *FeedService) record(ctx context.Context, l domain.RequestLimiter, userID string, window time.Duration) {
	if err := l.Record(ctx, userID, window); err != nil {
		s.d.Logger.WarnContext(ctx, "feed rate limit not recorded", slog.Any("error", err))
	}
}

// checkLink checks that the author owns the linked work (FR-8.1), inside the write's
// transaction.
func (s *FeedService) checkLink(ctx context.Context, authorID string, l *domain.LinkRef) error {
	if l == nil {
		return nil
	}
	var (
		ok  bool
		err error
	)
	switch l.Kind {
	case domain.LinkPublication:
		ok, err = s.d.Store.OwnsPublication(ctx, authorID, l.ID)
	case domain.LinkProject:
		ok, err = s.d.Store.MemberOf(ctx, authorID, l.ID)
	default:
		return &domain.InvalidFieldError{Field: "link.type"}
	}
	if err != nil {
		return err
	}
	if !ok {
		return &domain.InvalidFieldError{Field: "link.id"}
	}
	return nil
}

// CreatePost publishes a post (FR-8.1) with its attachments (FR-8.7). Checks run in this
// order: *SuspendedError, the body, the link and the attachment IDs (*InvalidFieldError,
// ErrInvalidAttachment), *RateLimitedError; then in the transaction the link and the
// attachments again. The first web address of the body is queued for its preview (FR-8.8).
func (s *FeedService) CreatePost(ctx context.Context, authorID, body string, link *domain.LinkRef, attachmentIDs []string) (domain.Post, error) {
	if err := s.refuseSuspended(ctx, authorID); err != nil {
		return domain.Post{}, err
	}
	if err := s.checkAttachmentIDs(attachmentIDs); err != nil {
		return domain.Post{}, err
	}
	text, ok := cleanPostBody(body, len(attachmentIDs) > 0)
	if !ok {
		return domain.Post{}, &domain.InvalidFieldError{Field: "body"}
	}
	if link != nil && link.Kind != domain.LinkPublication && link.Kind != domain.LinkProject {
		return domain.Post{}, &domain.InvalidFieldError{Field: "link.type"}
	}
	if err := s.checkLimit(ctx, s.d.Limits.Posts, authorID, PostsPerDay); err != nil {
		return domain.Post{}, err
	}
	preview := FirstLink(text)
	var id string
	err := s.d.Tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.refuseSuspended(ctx, authorID); err != nil {
			return err
		}
		if err := s.checkLink(ctx, authorID, link); err != nil {
			return err
		}
		var err error
		id, err = s.d.Store.CreatePost(ctx, domain.NewPost{
			AuthorID: authorID, Body: text, Link: link, HasAttachments: len(attachmentIDs) > 0, PreviewURL: preview,
		})
		if err != nil {
			return err
		}
		if len(attachmentIDs) > 0 {
			if err := s.attach(ctx, authorID, id, attachmentIDs, true); err != nil {
				return err
			}
		}
		return s.queuePreview(ctx, preview)
	})
	if err != nil {
		return domain.Post{}, err
	}
	s.record(ctx, s.d.Limits.Posts, authorID, FeedWindow)
	s.wakePreviews(preview)
	return s.Post(ctx, authorID, id)
}

// cleanPostBody is CleanText, except that a post with attachments may have no text.
func cleanPostBody(body string, hasAttachments bool) (string, bool) {
	if hasAttachments && strings.TrimSpace(body) == "" {
		return "", true
	}
	return CleanText(body, MaxPostLength)
}

// UpdatePost edits the author's own post (FR-8.5): its text, link and attachments (FR-8.7).
// ErrNotFound for anyone else's post and for a deleted or removed one.
func (s *FeedService) UpdatePost(ctx context.Context, authorID, postID string, e domain.PostEdit) (domain.Post, error) {
	if err := s.refuseSuspended(ctx, authorID); err != nil {
		return domain.Post{}, err
	}
	if e.SetAttachments {
		if err := s.checkAttachmentIDs(e.AttachmentIDs); err != nil {
			return domain.Post{}, err
		}
	}
	var text *string
	if e.Body != nil {
		t, ok := cleanPostBody(*e.Body, true) // emptiness is judged below, with the attachments
		if !ok {
			return domain.Post{}, &domain.InvalidFieldError{Field: "body"}
		}
		text = &t
	}
	if e.SetLink && e.Link != nil && e.Link.Kind != domain.LinkPublication && e.Link.Kind != domain.LinkProject {
		return domain.Post{}, &domain.InvalidFieldError{Field: "link.type"}
	}
	if err := s.checkLimit(ctx, s.d.Limits.Edits, authorID, EditsPerDay); err != nil {
		return domain.Post{}, err
	}
	var preview *string
	err := s.d.Tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.refuseSuspended(ctx, authorID); err != nil {
			return err
		}
		own, err := s.d.Store.LockOwnPost(ctx, postID, authorID)
		if err != nil {
			return err
		}
		u := domain.PostUpdate{Body: own.Body, Link: own.Link, HasAttachments: own.HasAttachments}
		if text != nil {
			u.Body = *text
		}
		if e.SetLink {
			u.Link = e.Link
			if err := s.checkLink(ctx, authorID, u.Link); err != nil {
				return err
			}
		}
		if e.SetAttachments {
			u.HasAttachments = len(e.AttachmentIDs) > 0
		}
		if u.Body == "" && !u.HasAttachments {
			return &domain.InvalidFieldError{Field: "body"}
		}
		preview = FirstLink(u.Body)
		u.PreviewURL = preview
		if err := s.d.Store.UpdatePost(ctx, own.ID, u); err != nil {
			return err
		}
		if e.SetAttachments {
			if err := s.attach(ctx, authorID, own.ID, e.AttachmentIDs, false); err != nil {
				return err
			}
		}
		return s.queuePreview(ctx, preview)
	})
	if err != nil {
		return domain.Post{}, err
	}
	s.record(ctx, s.d.Limits.Edits, authorID, FeedWindow)
	s.wakePreviews(preview)
	return s.Post(ctx, authorID, postID)
}

// DeletePost soft-deletes the author's own post (FR-8.5), takes back its notifications and
// deletes its attachments, whose objects go once the transaction commits.
func (s *FeedService) DeletePost(ctx context.Context, authorID, postID string) error {
	if err := s.refuseSuspended(ctx, authorID); err != nil {
		return err
	}
	return s.d.Tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.refuseSuspended(ctx, authorID); err != nil {
			return err
		}
		own, err := s.d.Store.LockOwnPost(ctx, postID, authorID)
		if err != nil {
			return err
		}
		if err := s.d.Store.DeletePost(ctx, own.ID); err != nil {
			return err
		}
		if own.HasAttachments && s.d.Attachments.Store != nil {
			keys, err := s.d.Attachments.Store.SetAttachments(ctx, own.ID, nil)
			if err != nil {
				return err
			}
			s.d.Attachments.Remover.RemoveAfterCommit(ctx, keys)
		}
		return s.d.Notifier.PostGone(ctx, own.ID)
	})
}

// Post returns one post viewerID may see, else ErrNotFound.
func (s *FeedService) Post(ctx context.Context, viewerID, postID string) (domain.Post, error) {
	posts, err := s.d.Store.Posts(ctx, viewerID, []string{postID})
	if err != nil {
		return domain.Post{}, err
	}
	if len(posts) == 0 {
		return domain.Post{}, domain.ErrNotFound
	}
	return posts[0], nil
}

// Feed returns one page of posts by viewerID and their connections, newest first (FR-8.2).
func (s *FeedService) Feed(ctx context.Context, viewerID string, cursor *string) (domain.PostPage, error) {
	after, err := decodeCursor(cursor)
	if err != nil {
		return domain.PostPage{}, err
	}
	posts, err := s.d.Store.Feed(ctx, viewerID, after, FeedPageSize+1)
	if err != nil {
		return domain.PostPage{}, err
	}
	return postPage(posts), nil
}

// UserPosts returns one page of authorID's posts as viewerID may see them (FR-8.6).
func (s *FeedService) UserPosts(ctx context.Context, viewerID, authorID string, cursor *string) (domain.PostPage, error) {
	after, err := decodeCursor(cursor)
	if err != nil {
		return domain.PostPage{}, err
	}
	posts, err := s.d.Store.UserPosts(ctx, viewerID, authorID, after, FeedPageSize+1)
	if err != nil {
		return domain.PostPage{}, err
	}
	return postPage(posts), nil
}

func postPage(posts []domain.Post) domain.PostPage {
	p := domain.PostPage{Items: posts}
	if len(posts) > FeedPageSize {
		p.Items = posts[:FeedPageSize]
		last := p.Items[FeedPageSize-1]
		c := EncodeCursor(domain.Cursor{At: last.CreatedAt, ID: last.ID})
		p.NextCursor = &c
	}
	return p
}

// Like adds viewerID's like (FR-8.3); liking twice is liking once. The author hears of a new
// like (FR-9.7).
func (s *FeedService) Like(ctx context.Context, userID, postID string) (domain.Likes, error) {
	return s.like(ctx, userID, postID, true)
}

// Unlike removes viewerID's like, if there is one.
func (s *FeedService) Unlike(ctx context.Context, userID, postID string) (domain.Likes, error) {
	return s.like(ctx, userID, postID, false)
}

func (s *FeedService) like(ctx context.Context, userID, postID string, add bool) (domain.Likes, error) {
	if err := s.refuseSuspended(ctx, userID); err != nil {
		return domain.Likes{}, err
	}
	var likes domain.Likes
	err := s.d.Tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.refuseSuspended(ctx, userID); err != nil {
			return err
		}
		authorID, err := s.d.Store.AuthorOf(ctx, userID, postID)
		if err != nil {
			return err
		}
		var changed bool
		if add {
			changed, err = s.d.Store.Like(ctx, postID, userID)
		} else {
			changed, err = s.d.Store.Unlike(ctx, postID, userID)
		}
		if err != nil {
			return err
		}
		if likes, err = s.d.Store.Likes(ctx, postID, userID); err != nil {
			return err
		}
		if !changed || authorID == userID {
			return nil
		}
		if add {
			return s.d.Notifier.Liked(ctx, postID, authorID, userID)
		}
		return s.d.Notifier.Unliked(ctx, postID, authorID, userID)
	})
	if err != nil {
		return domain.Likes{}, err
	}
	return likes, nil
}

// Comments returns one page of a visible post's comments, oldest first (FR-8.4).
func (s *FeedService) Comments(ctx context.Context, viewerID, postID string, cursor *string) (domain.CommentPage, error) {
	after, err := decodeCursor(cursor)
	if err != nil {
		return domain.CommentPage{}, err
	}
	if _, err := s.d.Store.AuthorOf(ctx, viewerID, postID); err != nil {
		return domain.CommentPage{}, err
	}
	items, err := s.d.Store.Comments(ctx, viewerID, postID, after, CommentPageSize+1)
	if err != nil {
		return domain.CommentPage{}, err
	}
	p := domain.CommentPage{Items: items}
	if len(items) > CommentPageSize {
		p.Items = items[:CommentPageSize]
		last := p.Items[CommentPageSize-1]
		c := EncodeCursor(domain.Cursor{At: last.CreatedAt, ID: last.ID})
		p.NextCursor = &c
	}
	return p, nil
}

// CreateComment comments on a visible post (FR-8.4) and tells its author (FR-9.3).
func (s *FeedService) CreateComment(ctx context.Context, userID, postID, body string) (domain.Comment, error) {
	if err := s.refuseSuspended(ctx, userID); err != nil {
		return domain.Comment{}, err
	}
	if _, err := s.d.Store.AuthorOf(ctx, userID, postID); err != nil {
		return domain.Comment{}, err
	}
	text, ok := CleanText(body, MaxCommentLength)
	if !ok {
		return domain.Comment{}, &domain.InvalidFieldError{Field: "body"}
	}
	if err := s.checkLimit(ctx, s.d.Limits.Comments, userID, CommentsPerDay); err != nil {
		return domain.Comment{}, err
	}
	var id string
	err := s.d.Tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.refuseSuspended(ctx, userID); err != nil {
			return err
		}
		authorID, err := s.d.Store.AuthorOf(ctx, userID, postID)
		if err != nil {
			return err
		}
		if id, err = s.d.Store.CreateComment(ctx, postID, userID, text); err != nil {
			return err
		}
		if authorID == userID {
			return nil
		}
		return s.d.Notifier.Commented(ctx, postID, authorID, userID)
	})
	if err != nil {
		return domain.Comment{}, err
	}
	s.record(ctx, s.d.Limits.Comments, userID, FeedWindow)
	return s.d.Store.Comment(ctx, userID, postID, id)
}

// DeleteComment soft-deletes a comment; its author and the post's author may (FR-8.4).
// ErrNotFound for anyone else, and for a comment that is gone.
func (s *FeedService) DeleteComment(ctx context.Context, userID, postID, commentID string) error {
	if err := s.refuseSuspended(ctx, userID); err != nil {
		return err
	}
	return s.d.Tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.refuseSuspended(ctx, userID); err != nil {
			return err
		}
		c, err := s.d.Store.LockComment(ctx, postID, commentID)
		if err != nil {
			return err
		}
		if c.AuthorID != userID && c.PostAuthorID != userID {
			return domain.ErrNotFound
		}
		return s.d.Store.DeleteComment(ctx, c.ID)
	})
}

// ReportPost reports a visible post (FR-15.2). Checks run in this order: ErrNotFound,
// *SuspendedError, the fields (*InvalidFieldError), ErrCannotReportOwn, ErrAlreadyReported,
// *RateLimitedError.
func (s *FeedService) ReportPost(ctx context.Context, userID, postID string, in domain.ReportInput) (domain.ReportReceipt, error) {
	authorID, err := s.d.Store.AuthorOf(ctx, userID, postID)
	if err != nil {
		return domain.ReportReceipt{}, err
	}
	return s.report(ctx, userID, authorID, domain.NewPostReport{PostID: postID, ReporterID: userID}, in)
}

// ReportComment reports a visible comment of a visible post.
func (s *FeedService) ReportComment(ctx context.Context, userID, postID, commentID string, in domain.ReportInput) (domain.ReportReceipt, error) {
	c, err := s.d.Store.Comment(ctx, userID, postID, commentID)
	if err != nil {
		return domain.ReportReceipt{}, err
	}
	cid := c.ID
	return s.report(ctx, userID, c.Author.UserID, domain.NewPostReport{PostID: postID, CommentID: &cid, ReporterID: userID}, in)
}

func (s *FeedService) report(ctx context.Context, userID, authorID string, r domain.NewPostReport, in domain.ReportInput) (domain.ReportReceipt, error) {
	if err := s.refuseSuspended(ctx, userID); err != nil {
		return domain.ReportReceipt{}, err
	}
	if !slices.Contains(reportReasons, in.Reason) {
		return domain.ReportReceipt{}, &domain.InvalidFieldError{Field: "reason"}
	}
	if in.Details != nil {
		d := strings.TrimSpace(*in.Details)
		switch {
		case !utf8.ValidString(d) || utf8.RuneCountInString(d) > MaxReportDetails || strings.ContainsRune(d, 0):
			return domain.ReportReceipt{}, &domain.InvalidFieldError{Field: "details"}
		case d != "":
			r.Details = &d
		}
	}
	if authorID == userID {
		return domain.ReportReceipt{}, domain.ErrCannotReportOwn
	}
	if err := s.checkLimit(ctx, s.d.Limits.Reports, userID, ReportsPerDay); err != nil {
		return domain.ReportReceipt{}, err
	}
	r.Reason = in.Reason
	var receipt domain.ReportReceipt
	err := s.d.Tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.refuseSuspended(ctx, userID); err != nil {
			return err
		}
		var err error
		receipt, err = s.d.Store.CreateReport(ctx, r)
		return err
	})
	if err != nil {
		return domain.ReportReceipt{}, err
	}
	s.record(ctx, s.d.Limits.Reports, userID, FeedWindow)
	return receipt, nil
}

// ListReports returns one page of open or resolved reports, newest first. status is "open"
// (also when empty) or "resolved"; anything else is ErrInvalidPage's sibling,
// *InvalidFieldError{"status"}.
func (s *FeedService) ListReports(ctx context.Context, status string, page int) (domain.PostReportPage, error) {
	var resolved bool
	switch status {
	case "", "open":
	case "resolved":
		resolved = true
	default:
		return domain.PostReportPage{}, &domain.InvalidFieldError{Field: "status"}
	}
	if page < 1 || page-1 > math.MaxInt32/PageSize {
		return domain.PostReportPage{}, domain.ErrInvalidPage
	}
	items, total, err := s.d.Store.ListReports(ctx, resolved, PageSize, (page-1)*PageSize)
	if err != nil {
		return domain.PostReportPage{}, err
	}
	return domain.PostReportPage{Items: items, Page: page, PageSize: PageSize, Total: total}, nil
}

// Report returns one report and its item.
func (s *FeedService) Report(ctx context.Context, reportID string) (domain.PostReportDetail, error) {
	return s.d.Store.Report(ctx, reportID)
}

// ResolveReport closes an open report as dismissed or action_taken.
func (s *FeedService) ResolveReport(ctx context.Context, adminID, reportID, outcome string, note *string) (domain.PostReport, error) {
	if outcome != "dismissed" && outcome != "action_taken" {
		return domain.PostReport{}, &domain.InvalidFieldError{Field: "outcome"}
	}
	n, err := cleanNote(note)
	if err != nil {
		return domain.PostReport{}, err
	}
	err = s.d.Tx.InTx(ctx, func(ctx context.Context) error {
		r, err := s.d.Store.LockReport(ctx, reportID)
		if err != nil {
			return err
		}
		if r.Resolved {
			return domain.ErrReportResolved
		}
		return s.d.Store.ResolveReport(ctx, r.ID, adminID, outcome, n)
	})
	if err != nil {
		return domain.PostReport{}, err
	}
	d, err := s.d.Store.Report(ctx, reportID)
	return d.Report, err
}

func cleanNote(note *string) (*string, error) {
	if note == nil {
		return nil, nil
	}
	n := strings.TrimSpace(*note)
	if !utf8.ValidString(n) || utf8.RuneCountInString(n) > MaxReportDetails || strings.ContainsRune(n, 0) {
		return nil, &domain.InvalidFieldError{Field: "note"}
	}
	if n == "" {
		return nil, nil
	}
	return &n, nil
}

// ContentAuthor returns the author of a post or comment an administrator may remove:
// ErrNotFound when there is none or its author deleted it, ErrAlreadyRemoved when it is
// removed (FR-15.2).
func (s *FeedService) ContentAuthor(ctx context.Context, kind domain.ContentKind, id string) (string, error) {
	author, removed, err := s.d.Store.ContentAuthor(ctx, kind, id)
	if err != nil {
		return "", err
	}
	if removed {
		return "", domain.ErrAlreadyRemoved
	}
	return author, nil
}

// RemoveContent marks a post or comment removed by adminID with the reason, takes back a
// removed post's notifications and tells the author (FR-15.2). It runs in the caller's
// transaction (the moderation action's). ErrAlreadyRemoved or ErrNotFound when it is no
// longer live.
func (s *FeedService) RemoveContent(ctx context.Context, kind domain.ContentKind, id, authorID, adminID, reason string) error {
	ok, err := s.d.Store.RemoveContent(ctx, kind, id, adminID, reason)
	if err != nil {
		return err
	}
	if !ok {
		if _, err := s.ContentAuthor(ctx, kind, id); err != nil {
			return err
		}
		return domain.ErrAlreadyRemoved
	}
	if kind == domain.ContentPost {
		if err := s.d.Notifier.PostGone(ctx, id); err != nil {
			return err
		}
	}
	return s.d.Notifier.ContentRemoved(ctx, kind, id, authorID)
}

// ResolveReportForRemoval resolves a post report as action_taken in the removal's
// transaction. ErrNotFound for an unknown report, ErrReportResolved, ErrReportAboutOther when
// it names another item.
func (s *FeedService) ResolveReportForRemoval(ctx context.Context, adminID, reportID string, kind domain.ContentKind, id string, note *string) error {
	r, err := s.d.Store.LockReport(ctx, reportID)
	if err != nil {
		return err
	}
	about := (kind == domain.ContentPost && r.CommentID == nil && r.PostID == id) ||
		(kind == domain.ContentComment && r.CommentID != nil && *r.CommentID == id)
	if !about {
		return domain.ErrReportAboutOther
	}
	if r.Resolved {
		return domain.ErrReportResolved
	}
	return s.d.Store.ResolveReport(ctx, r.ID, adminID, "action_taken", note)
}

// RemovalReasons returns the reasons the user's own posts and comments among ids were
// removed with; the notification list shows them.
func (s *FeedService) RemovalReasons(ctx context.Context, userID string, ids []string) (map[string]string, error) {
	return s.d.Store.RemovalReasons(ctx, userID, ids)
}

// SearchPosts searches the posts viewerID may see (AI-5.3). It returns ErrInvalidSearchMode,
// ErrInvalidSearchQuery, ErrInvalidPage or *RateLimitedError; when the text cannot be
// embedded in time the keyword search runs and the result says so (AI-5.4).
func (s *FeedService) SearchPosts(ctx context.Context, viewerID string, q *string, mode string, page int) (domain.PostSearchResult, error) {
	m := domain.SearchMode(mode)
	switch m {
	case "":
		m = domain.SearchAuto
	case domain.SearchAuto, domain.SearchKeyword:
	default:
		return domain.PostSearchResult{}, domain.ErrInvalidSearchMode
	}
	maxLen := MaxPostKeywordQuery
	if m == domain.SearchAuto {
		maxLen = MaxPostMeaningQuery
	}
	if q == nil {
		return domain.PostSearchResult{}, domain.ErrInvalidSearchQuery
	}
	text := strings.Join(strings.Fields(*q), " ")
	if n := utf8.RuneCountInString(text); !utf8.ValidString(text) || strings.ContainsRune(text, 0) || n < MinPostQuery || n > maxLen {
		return domain.PostSearchResult{}, domain.ErrInvalidSearchQuery
	}
	if page < 1 || page > MaxPostSearchPage {
		return domain.PostSearchResult{}, domain.ErrInvalidPage
	}
	if err := s.checkLimit(ctx, s.d.Limits.Searches, viewerID, PostSearchesPerWindow); err != nil {
		return domain.PostSearchResult{}, err
	}
	s.record(ctx, s.d.Limits.Searches, viewerID, PostSearchWindow)
	sq := domain.PostSearchQuery{ViewerID: viewerID, Q: text, Limit: PostSearchPageSize, Offset: (page - 1) * PostSearchPageSize}
	if m == domain.SearchKeyword {
		return s.keywordSearch(ctx, sq, domain.ResultKeyword)
	}
	v, ok := s.queryVector(ctx, text)
	if !ok {
		return s.keywordSearch(ctx, sq, domain.ResultKeywordFallback)
	}
	kw, err := s.d.Store.KeywordCandidates(ctx, viewerID, text, HybridDepth)
	if err != nil {
		return domain.PostSearchResult{}, err
	}
	meaning, err := s.d.Store.MeaningCandidates(ctx, viewerID, v, HybridDepth)
	if err != nil {
		return domain.PostSearchResult{}, err
	}
	merged := FusePosts(kw, meaning)
	start := min(sq.Offset, len(merged))
	end := min(start+sq.Limit, len(merged))
	ids := make([]string, 0, end-start)
	matched := map[string]string{}
	for _, f := range merged[start:end] {
		ids = append(ids, f.ID)
		matched[f.ID] = f.MatchedOn
	}
	posts, err := s.d.Store.Posts(ctx, viewerID, ids)
	if err != nil {
		return domain.PostSearchResult{}, err
	}
	for i := range posts {
		posts[i].MatchedOn = matched[posts[i].ID]
	}
	return domain.PostSearchResult{Mode: domain.ResultHybrid, Items: posts, Total: len(merged)}, nil
}

func (s *FeedService) keywordSearch(ctx context.Context, sq domain.PostSearchQuery, mode domain.ResultMode) (domain.PostSearchResult, error) {
	posts, total, err := s.d.Store.SearchKeyword(ctx, sq)
	if err != nil {
		return domain.PostSearchResult{}, err
	}
	for i := range posts {
		posts[i].MatchedOn = domain.MatchText
	}
	return domain.PostSearchResult{Mode: mode, Items: posts, Total: total}, nil
}

// queryVector returns the vector of the normalized text: the kept one, else a new one within
// AITimeout. false means it could not be embedded. The log never holds the search text.
func (s *FeedService) queryVector(ctx context.Context, text string) (domain.QueryVector, bool) {
	d, ai := s.d, &s.ai
	key := strings.ToLower(text)
	if model := ai.lastModel(); d.VectorCache != nil && model != "" {
		values, ok, err := d.VectorCache.Get(ctx, model, key)
		switch {
		case err != nil:
			d.Logger.WarnContext(ctx, "query vector cache unavailable", slog.Any("error", err))
		case ok:
			return domain.QueryVector{Model: model, Values: values}, true
		}
	}
	if d.Embedder == nil {
		if ai.down.CompareAndSwap(false, true) {
			d.Logger.WarnContext(ctx, "semantic post search is off: the AI service is not configured; searching by keyword")
		}
		return domain.QueryVector{}, false
	}
	ectx, cancel := context.WithTimeout(ctx, d.AITimeout)
	v, err := d.Embedder.EmbedQuery(ectx, key)
	cancel()
	if err == nil && (v.Model == "" || len(v.Values) == 0) {
		err = errors.New("empty query vector")
	}
	if err != nil {
		if ctx.Err() != nil {
			return domain.QueryVector{}, false
		}
		if ai.down.CompareAndSwap(false, true) {
			d.Logger.WarnContext(ctx, "AI service not answering; searching posts by keyword until it is back", slog.Any("error", err))
		}
		return domain.QueryVector{}, false
	}
	if ai.down.CompareAndSwap(true, false) {
		d.Logger.InfoContext(ctx, "AI service answering again; searching posts by meaning")
	}
	ai.setModel(v.Model)
	if d.VectorCache != nil {
		if err := d.VectorCache.Set(ctx, key, v, QueryVectorTTL); err != nil {
			d.Logger.WarnContext(ctx, "query vector not kept", slog.Any("error", err))
		}
	}
	return v, true
}

// Fused is one result of a merged hybrid list.
type Fused struct {
	ID        string
	MatchedOn string
}

// FusePosts merges the keyword and meaning candidates, best first, by reciprocal rank fusion
// (k = RRFK); ties go to the keyword side, then keyword rank, then ID. It cuts the result at
// HybridMax. No popularity signal reaches it.
func FusePosts(keyword, meaning []string) []Fused {
	type scored struct {
		Fused
		score  float64
		kwRank int
	}
	byID := map[string]*scored{}
	var order []*scored
	get := func(id string) *scored {
		if c := byID[id]; c != nil {
			return c
		}
		c := &scored{Fused: Fused{ID: id, MatchedOn: domain.MatchMeaning}}
		byID[id] = c
		order = append(order, c)
		return c
	}
	for i, id := range keyword {
		if byID[id] != nil {
			continue
		}
		c := get(id)
		c.MatchedOn, c.kwRank = domain.MatchText, i+1
		c.score += 1.0 / float64(RRFK+i+1)
	}
	meant := map[string]bool{}
	for i, id := range meaning {
		if meant[id] {
			continue
		}
		meant[id] = true
		get(id).score += 1.0 / float64(RRFK+i+1)
	}
	slices.SortStableFunc(order, func(a, b *scored) int {
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
		if (a.kwRank == 0) != (b.kwRank == 0) {
			if a.kwRank != 0 {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(a.kwRank, b.kwRank); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	out := make([]Fused, 0, min(len(order), HybridMax))
	for _, c := range order[:min(len(order), HybridMax)] {
		out = append(out, c.Fused)
	}
	return out
}

// EncodeCursor makes a page cursor; DecodeCursor reads it back.
func EncodeCursor(c domain.Cursor) string {
	return base64.RawURLEncoding.EncodeToString([]byte(c.At.UTC().Format(time.RFC3339Nano) + "|" + c.ID))
}

func decodeCursor(s *string) (*domain.Cursor, error) {
	if s == nil || *s == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(*s)
	if err != nil {
		return nil, domain.ErrInvalidCursor
	}
	at, id, ok := strings.Cut(string(raw), "|")
	if !ok || id == "" {
		return nil, domain.ErrInvalidCursor
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrInvalidCursor, err)
	}
	return &domain.Cursor{At: t, ID: id}, nil
}
