package domain

import (
	"context"
	"errors"
	"time"
)

// The feed (FR-8.1 to FR-8.6), post reports and removals (FR-15.2) and post search (AI-5.3);
// slice 27, chunk 27.1. Who may see a post is one rule everywhere (docs/decisions.md,
// 2026-12-02): its author and the author's connections, when neither has blocked the other,
// the post is neither deleted nor removed, and the author is verified and not suspended now.

// LinkKind is what a post links to (FR-8.1).
type LinkKind string

// Link kinds. The values are the contract's.
const (
	LinkPublication LinkKind = "publication"
	LinkProject     LinkKind = "project"
)

// LinkRef names the work a post links to, as an author gives it.
type LinkRef struct {
	Kind LinkKind
	ID   string
}

// PostLink is a post's link as a viewer may see it, with the work's title now.
type PostLink struct {
	Kind  LinkKind
	ID    string
	Title string
}

// Post is one post as a viewer sees it.
type Post struct {
	ID           string
	Author       Person
	Body         string
	Link         *PostLink // nil without a link, or when the viewer may not see the project
	Attachments  []PostAttachment
	Preview      *LinkPreview // nil until fetched, and when the page gave no card
	LikeCount    int
	LikedByMe    bool
	CommentCount int
	CreatedAt    time.Time
	EditedAt     *time.Time
	// MatchedOn is set by search only: MatchText or MatchMeaning.
	MatchedOn string
}

// PostPage is one page of the feed or of a user's posts. NextCursor is nil on the last page.
type PostPage struct {
	Items      []Post
	NextCursor *string
}

// Comment is one comment as a viewer sees it.
type Comment struct {
	ID        string
	PostID    string
	Author    Person
	Body      string
	CreatedAt time.Time
	// CanDelete: the viewer wrote the comment or its post (FR-8.4).
	CanDelete bool
}

// CommentPage is one page of a post's comments, oldest first.
type CommentPage struct {
	Items      []Comment
	NextCursor *string
}

// Cursor is the position after the last item of a page: a time and an ID, in the list's order.
type Cursor struct {
	At time.Time
	ID string
}

// Likes is a post's like count and whether the viewer is among them (FR-8.3).
type Likes struct {
	Count     int
	LikedByMe bool
}

// NewPost is a post to store; Body is already checked.
type NewPost struct {
	AuthorID       string
	Body           string
	Link           *LinkRef
	HasAttachments bool
	PreviewURL     *string
}

// PostEdit is the change to a post (FR-8.5). A nil Body keeps the text; SetLink replaces the
// link with Link, which nil removes.
type PostEdit struct {
	Body    *string
	SetLink bool
	Link    *LinkRef
	// SetAttachments replaces the attachments with AttachmentIDs, in order (FR-8.7).
	SetAttachments bool
	AttachmentIDs  []string
}

// PostUpdate is an edit to store.
type PostUpdate struct {
	Body           string
	Link           *LinkRef
	HasAttachments bool
	PreviewURL     *string
}

// OwnPost is a live post as its author's write sees it, locked.
type OwnPost struct {
	ID             string
	AuthorID       string
	Body           string
	Link           *LinkRef
	HasAttachments bool
}

// CommentTarget is a live comment and the author of its post, for a delete.
type CommentTarget struct {
	ID           string
	PostID       string
	AuthorID     string
	PostAuthorID string
}

// ReportInput is a report as a user makes it; the usecase checks it.
type ReportInput struct {
	Reason  string
	Details *string
}

// NewPostReport is a report to store.
type NewPostReport struct {
	PostID     string
	CommentID  *string
	ReporterID string
	Reason     string
	Details    *string
}

// ReportReceipt is a stored report.
type ReportReceipt struct {
	ID        string
	CreatedAt time.Time
}

// ReportPerson is a reporter or an author as an administrator sees them.
type ReportPerson struct {
	Person
	Admin bool
}

// PostReport is a report of a post or a comment as an administrator sees it.
type PostReport struct {
	ID         string
	PostID     string
	CommentID  *string
	Resolved   bool
	Reason     string
	Details    *string
	Reporter   ReportPerson
	Author     ReportPerson // the reported item's author
	CreatedAt  time.Time
	Outcome    *string
	Note       *string
	ResolvedAt *time.Time
}

// PostReportPage is one page of reports.
type PostReportPage struct {
	Items    []PostReport
	Page     int
	PageSize int
	Total    int
}

// ReportedContent is a reported post or comment as it is now, whatever its state.
type ReportedContent struct {
	ID            string
	Body          string
	CreatedAt     time.Time
	EditedAt      *time.Time
	DeletedAt     *time.Time
	RemovedAt     *time.Time
	RemovalReason *string
}

// PostReportDetail is a report and the item it names.
type PostReportDetail struct {
	Report      PostReport
	Post        ReportedContent
	Comment     *ReportedContent
	Attachments []PostAttachment
}

// ContentKind is what an administrator removes (FR-15.2).
type ContentKind string

// Content kinds.
const (
	ContentPost    ContentKind = "post"
	ContentComment ContentKind = "comment"
)

// Search matches: a post found by its text, or only by meaning.
const (
	MatchText    = "text"
	MatchMeaning = "meaning"
)

// SearchMode is the search a caller asks for.
type SearchMode string

// Search modes, as researcher and project search have them.
const (
	SearchAuto    SearchMode = "auto"
	SearchKeyword SearchMode = "keyword"
)

// ResultMode says how a search's results were found. The values are the contract's.
type ResultMode string

// Result modes.
const (
	ResultHybrid          ResultMode = "hybrid"
	ResultKeyword         ResultMode = "keyword"
	ResultKeywordFallback ResultMode = "keyword_fallback" // the AI service did not answer (AI-5.4)
)

// QueryVector is a search text's embedding and the model that made it.
type QueryVector struct {
	Model  string
	Values []float32
}

// QueryEmbedder embeds a search text as a query. It returns an error when the AI service is
// not configured, does not answer or answers with an error.
type QueryEmbedder interface {
	EmbedQuery(ctx context.Context, text string) (QueryVector, error)
}

// QueryVectorCache keeps query vectors by model and normalized search text.
type QueryVectorCache interface {
	Get(ctx context.Context, model, text string) ([]float32, bool, error)
	Set(ctx context.Context, text string, v QueryVector, ttl time.Duration) error
}

// PostSearchQuery is one page of a post search.
type PostSearchQuery struct {
	ViewerID string
	Q        string
	Limit    int
	Offset   int
}

// PostSearchResult is one page of results.
type PostSearchResult struct {
	Mode  ResultMode
	Items []Post
	Total int
}

// FeedStore reads and writes posts, likes, comments and post reports. Writes run in the
// transaction the context carries. Every read for a viewer applies the visibility rule above;
// an ID that is not a UUID matches nothing.
type FeedStore interface {
	// OwnsPublication reports whether the user has confirmed the publication on their profile.
	OwnsPublication(ctx context.Context, userID, publicationID string) (bool, error)
	// MemberOf reports whether the user is a member of the project, in any role.
	MemberOf(ctx context.Context, userID, projectID string) (bool, error)
	CreatePost(ctx context.Context, p NewPost) (string, error)
	// LockOwnPost locks the author's live post; ErrNotFound for anyone else's, a deleted or
	// a removed one.
	LockOwnPost(ctx context.Context, postID, authorID string) (OwnPost, error)
	// UpdatePost, DeletePost, DeleteComment, ResolveReport and RemoveContent stamp the
	// database's time, so edited_at is never before created_at.
	UpdatePost(ctx context.Context, postID string, u PostUpdate) error
	DeletePost(ctx context.Context, postID string) error
	// Posts returns the posts among ids that viewerID may see, in the order of ids.
	Posts(ctx context.Context, viewerID string, ids []string) ([]Post, error)
	// Feed and UserPosts return up to limit visible posts, newest first, after the cursor.
	Feed(ctx context.Context, viewerID string, after *Cursor, limit int) ([]Post, error)
	UserPosts(ctx context.Context, viewerID, authorID string, after *Cursor, limit int) ([]Post, error)
	// AuthorOf returns the author of a post viewerID may see, else ErrNotFound. Inside a
	// transaction it holds the post's row FOR SHARE, so a delete or a removal waits.
	AuthorOf(ctx context.Context, viewerID, postID string) (string, error)
	// Like and Unlike change the viewer's like; changed is false when nothing changed.
	Like(ctx context.Context, postID, userID string) (changed bool, err error)
	Unlike(ctx context.Context, postID, userID string) (changed bool, err error)
	Likes(ctx context.Context, postID, viewerID string) (Likes, error)
	CreateComment(ctx context.Context, postID, authorID, body string) (string, error)
	// Comments returns up to limit visible comments of the post, oldest first, after the cursor.
	Comments(ctx context.Context, viewerID, postID string, after *Cursor, limit int) ([]Comment, error)
	// Comment returns one visible comment of a visible post, else ErrNotFound.
	Comment(ctx context.Context, viewerID, postID, commentID string) (Comment, error)
	// LockComment locks a live comment of a live post; ErrNotFound otherwise.
	LockComment(ctx context.Context, postID, commentID string) (CommentTarget, error)
	DeleteComment(ctx context.Context, commentID string) error
	// CreateReport stores a report; ErrAlreadyReported when the reporter has one open about
	// the same item.
	CreateReport(ctx context.Context, r NewPostReport) (ReportReceipt, error)
	ListReports(ctx context.Context, resolved bool, limit, offset int) ([]PostReport, int, error)
	// Report returns a report and its item; ErrNotFound for an unknown ID.
	Report(ctx context.Context, reportID string) (PostReportDetail, error)
	// LockReport locks a report; ErrNotFound for an unknown ID.
	LockReport(ctx context.Context, reportID string) (PostReport, error)
	ResolveReport(ctx context.Context, reportID, adminID, outcome string, note *string) error
	// ContentAuthor returns who wrote a post or comment that is not deleted, and whether an
	// administrator has removed it; ErrNotFound when there is none.
	ContentAuthor(ctx context.Context, kind ContentKind, id string) (authorID string, removed bool, err error)
	// RemoveContent marks a live post or comment removed (FR-15.2); false when it is not live.
	RemoveContent(ctx context.Context, kind ContentKind, id, adminID, reason string) (bool, error)
	// RemovalReasons returns, for the IDs of the user's own removed posts and comments, the
	// reason the administrator gave.
	RemovalReasons(ctx context.Context, userID string, ids []string) (map[string]string, error)
	// SearchKeyword returns one page of visible posts containing the text, newest first, and
	// the total.
	SearchKeyword(ctx context.Context, q PostSearchQuery) ([]Post, int, error)
	// KeywordCandidates and MeaningCandidates return the IDs of up to limit visible posts,
	// best first, for hybrid search.
	KeywordCandidates(ctx context.Context, viewerID, q string, limit int) ([]string, error)
	MeaningCandidates(ctx context.Context, viewerID string, v QueryVector, limit int) ([]string, error)
}

// FeedNotifier tells post authors about likes and comments (FR-9.3, FR-9.7) and takes back
// what was said about a deleted or removed post. It is called inside the change's
// transaction; an error rolls the change back.
type FeedNotifier interface {
	// Liked: likerID liked authorID's post.
	Liked(ctx context.Context, postID, authorID, likerID string) error
	// Unliked: likerID took back a like of authorID's post. The notification then names the
	// latest other liker, or goes when nobody else likes the post.
	Unliked(ctx context.Context, postID, authorID, likerID string) error
	// Commented: commenterID commented on authorID's post.
	Commented(ctx context.Context, postID, authorID, commenterID string) error
	// PostGone: the post was deleted or removed; its like and comment notifications go.
	PostGone(ctx context.Context, postID string) error
	// ContentRemoved: an administrator removed the user's post or comment (FR-15.2). A system
	// notification about the item, whose reason the list shows.
	ContentRemoved(ctx context.Context, kind ContentKind, contentID, userID string) error
}

// FeedLimits are the daily limits of feed writes (docs/decisions.md, 2026-12-02).
type FeedLimits struct {
	Posts    RequestLimiter
	Edits    RequestLimiter
	Comments RequestLimiter
	Reports  RequestLimiter
	Searches RequestLimiter // shared with researcher and project search
}

// Errors of the feed.
var (
	ErrInvalidCursor      = errors.New("social: cursor is not valid")
	ErrCannotReportOwn    = errors.New("social: cannot report one's own post or comment")
	ErrAlreadyReported    = errors.New("social: an open report of this item already exists")
	ErrReportResolved     = errors.New("social: report already resolved")
	ErrReportAboutOther   = errors.New("social: report is about another item")
	ErrAlreadyRemoved     = errors.New("social: already removed")
	ErrInvalidSearchMode  = errors.New("social: search mode is not auto or keyword")
	ErrInvalidSearchQuery = errors.New("social: the search text must have 2 to 300 characters (100 by keyword)")
)

// InvalidFieldError names the request field that broke its rule.
type InvalidFieldError struct {
	Field string
}

func (e *InvalidFieldError) Error() string { return "social: invalid " + e.Field }
