package http

import (
	"context"
	"errors"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/api/gen"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/httpx"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/social/domain"
)

// Error codes of the feed operations (docs/openapi.yaml).
const (
	CodeCannotReportOwn       = "cannot_report_own_content"
	CodeAlreadyReported       = "already_reported"
	CodeReportAlreadyResolved = "report_already_resolved"
	CodeInvalidQuery          = "invalid_query"
)

// FeedService is what the feed handlers need from the usecase (FR-8, FR-15.2, AI-5.3).
type FeedService interface {
	CreatePost(ctx context.Context, authorID, body string, link *domain.LinkRef, attachmentIDs []string) (domain.Post, error)
	UpdatePost(ctx context.Context, authorID, postID string, e domain.PostEdit) (domain.Post, error)
	DeletePost(ctx context.Context, authorID, postID string) error
	Post(ctx context.Context, viewerID, postID string) (domain.Post, error)
	Feed(ctx context.Context, viewerID string, cursor *string) (domain.PostPage, error)
	UserPosts(ctx context.Context, viewerID, authorID string, cursor *string) (domain.PostPage, error)
	Like(ctx context.Context, userID, postID string) (domain.Likes, error)
	Unlike(ctx context.Context, userID, postID string) (domain.Likes, error)
	Comments(ctx context.Context, viewerID, postID string, cursor *string) (domain.CommentPage, error)
	CreateComment(ctx context.Context, userID, postID, body string) (domain.Comment, error)
	DeleteComment(ctx context.Context, userID, postID, commentID string) error
	ReportPost(ctx context.Context, userID, postID string, in domain.ReportInput) (domain.ReportReceipt, error)
	ReportComment(ctx context.Context, userID, postID, commentID string, in domain.ReportInput) (domain.ReportReceipt, error)
	ListReports(ctx context.Context, status string, page int) (domain.PostReportPage, error)
	Report(ctx context.Context, reportID string) (domain.PostReportDetail, error)
	ResolveReport(ctx context.Context, adminID, reportID, outcome string, note *string) (domain.PostReport, error)
	SearchPosts(ctx context.Context, viewerID string, q *string, mode string, page int) (domain.PostSearchResult, error)
	AttachmentService
}

// WithFeed serves the feed operations with feed.
func (h *Handler) WithFeed(feed FeedService) *Handler {
	h.feed = feed
	return h
}

var (
	postNotFound    = gen.NotFoundJSONResponse{Code: httpx.CodeNotFound, Message: "This post does not exist."}
	commentNotFound = gen.NotFoundJSONResponse{Code: httpx.CodeNotFound, Message: "This comment does not exist."}
	reportNotFound  = gen.NotFoundJSONResponse{Code: httpx.CodeNotFound, Message: "This report does not exist."}
	badCursor       = gen.Error{Code: httpx.CodeBadRequest, Message: "The cursor is not valid.", Field: ptr("cursor")}
	badBody         = gen.Error{Code: httpx.CodeBadRequest, Message: "The request is not valid."}
)

func ptr[T any](v T) *T { return &v }

func suspendedBody(e *domain.SuspendedError) gen.AccountSuspendedOrForbiddenJSONResponse {
	return gen.AccountSuspendedOrForbiddenJSONResponse{Code: CodeAccountSuspended, Message: "This account is suspended. Contact support.", Reason: e.Reason, Until: e.Until}
}

// fieldError is the 400 of a field that broke its rule.
func fieldError(e *domain.InvalidFieldError) gen.Error {
	msg := "This field is not valid."
	switch e.Field {
	case "body":
		msg = "Write some plain text, within the length limit."
	case "link.id":
		msg = "Link only a publication on your profile or a project you are a member of."
	case "link.type":
		msg = "The link must be a publication or a project."
	case "reason":
		msg = "Choose a reason."
	case "details":
		msg = "The details are at most 1,000 characters."
	}
	return gen.Error{Code: httpx.CodeBadRequest, Message: msg, Field: &e.Field}
}

func limited(e *domain.RateLimitedError, what string) gen.FeedRateLimitedJSONResponse {
	return gen.FeedRateLimitedJSONResponse{
		Body:    gen.Error{Code: CodeRateLimited, Message: "You have reached today's limit for " + what + ". Try again later."},
		Headers: gen.FeedRateLimitedResponseHeaders{RetryAfter: retryAfter(e)},
	}
}

func linkRef(l *gen.PostLinkInput) *domain.LinkRef {
	if l == nil {
		return nil
	}
	return &domain.LinkRef{Kind: domain.LinkKind(l.Type), ID: l.Id}
}

// CreatePost publishes a post (FR-8.1).
func (h *Handler) CreatePost(ctx context.Context, req gen.CreatePostRequestObject) (gen.CreatePostResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.CreatePost401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	if req.Body == nil {
		return gen.CreatePost400JSONResponse{PostInvalidJSONResponse: gen.PostInvalidJSONResponse(badBody)}, nil
	}
	body := ""
	if req.Body.Body != nil {
		body = *req.Body.Body
	}
	p, err := h.feed.CreatePost(ctx, id, body, linkRef(req.Body.Link), attachmentIDs(req.Body.AttachmentIds))
	var (
		suspended *domain.SuspendedError
		field     *domain.InvalidFieldError
		lim       *domain.RateLimitedError
	)
	switch {
	case errors.As(err, &suspended):
		return gen.CreatePost403JSONResponse{AccountSuspendedOrForbiddenJSONResponse: suspendedBody(suspended)}, nil
	case errors.Is(err, domain.ErrInvalidAttachment):
		return gen.CreatePost400JSONResponse{PostInvalidJSONResponse: gen.PostInvalidJSONResponse(invalidAttachment)}, nil
	case errors.As(err, &field):
		return gen.CreatePost400JSONResponse{PostInvalidJSONResponse: gen.PostInvalidJSONResponse(fieldError(field))}, nil
	case errors.As(err, &lim):
		return gen.CreatePost429JSONResponse{FeedRateLimitedJSONResponse: limited(lim, "posts")}, nil
	case err != nil:
		return nil, err
	}
	b, err := postBody(p)
	if err != nil {
		return nil, err
	}
	return gen.CreatePost201JSONResponse(b), nil
}

// GetPost reads one post (FR-8.2).
func (h *Handler) GetPost(ctx context.Context, req gen.GetPostRequestObject) (gen.GetPostResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.GetPost401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	p, err := h.feed.Post(ctx, id, req.PostId)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return gen.GetPost404JSONResponse{NotFoundJSONResponse: postNotFound}, nil
	case err != nil:
		return nil, err
	}
	b, err := postBody(p)
	if err != nil {
		return nil, err
	}
	return gen.GetPost200JSONResponse(b), nil
}

// UpdatePost edits the caller's own post (FR-8.5).
func (h *Handler) UpdatePost(ctx context.Context, req gen.UpdatePostRequestObject) (gen.UpdatePostResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.UpdatePost401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	if req.Body == nil {
		return gen.UpdatePost400JSONResponse{PostInvalidJSONResponse: gen.PostInvalidJSONResponse(badBody)}, nil
	}
	e := domain.PostEdit{Body: req.Body.Body}
	if req.Body.AttachmentIds != nil {
		e.SetAttachments, e.AttachmentIDs = true, attachmentIDs(req.Body.AttachmentIds)
	}
	if req.Body.Link.IsSpecified() {
		e.SetLink = true
		if !req.Body.Link.IsNull() {
			l := req.Body.Link.MustGet()
			e.Link = linkRef(&l)
		}
	}
	p, err := h.feed.UpdatePost(ctx, id, req.PostId, e)
	var (
		suspended *domain.SuspendedError
		field     *domain.InvalidFieldError
		lim       *domain.RateLimitedError
	)
	switch {
	case errors.As(err, &suspended):
		return gen.UpdatePost403JSONResponse{AccountSuspendedOrForbiddenJSONResponse: suspendedBody(suspended)}, nil
	case errors.Is(err, domain.ErrInvalidAttachment):
		return gen.UpdatePost400JSONResponse{PostInvalidJSONResponse: gen.PostInvalidJSONResponse(invalidAttachment)}, nil
	case errors.As(err, &field):
		return gen.UpdatePost400JSONResponse{PostInvalidJSONResponse: gen.PostInvalidJSONResponse(fieldError(field))}, nil
	case errors.As(err, &lim):
		return gen.UpdatePost429JSONResponse{FeedRateLimitedJSONResponse: limited(lim, "edits")}, nil
	case errors.Is(err, domain.ErrNotFound):
		return gen.UpdatePost404JSONResponse{NotFoundJSONResponse: postNotFound}, nil
	case err != nil:
		return nil, err
	}
	b, err := postBody(p)
	if err != nil {
		return nil, err
	}
	return gen.UpdatePost200JSONResponse(b), nil
}

// DeletePost deletes the caller's own post (FR-8.5).
func (h *Handler) DeletePost(ctx context.Context, req gen.DeletePostRequestObject) (gen.DeletePostResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.DeletePost401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	err := h.feed.DeletePost(ctx, id, req.PostId)
	var suspended *domain.SuspendedError
	switch {
	case errors.As(err, &suspended):
		return gen.DeletePost403JSONResponse{AccountSuspendedOrForbiddenJSONResponse: suspendedBody(suspended)}, nil
	case errors.Is(err, domain.ErrNotFound):
		return gen.DeletePost404JSONResponse{NotFoundJSONResponse: postNotFound}, nil
	case err != nil:
		return nil, err
	}
	return gen.DeletePost204Response{}, nil
}

// GetFeed returns one page of the caller's feed (FR-8.2).
func (h *Handler) GetFeed(ctx context.Context, req gen.GetFeedRequestObject) (gen.GetFeedResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.GetFeed401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	p, err := h.feed.Feed(ctx, id, req.Params.Cursor)
	switch {
	case errors.Is(err, domain.ErrInvalidCursor):
		return gen.GetFeed400JSONResponse(badCursor), nil
	case err != nil:
		return nil, err
	}
	b, err := postPageBody(p)
	if err != nil {
		return nil, err
	}
	return gen.GetFeed200JSONResponse(b), nil
}

// ListUserPosts returns one page of a user's posts (FR-8.6).
func (h *Handler) ListUserPosts(ctx context.Context, req gen.ListUserPostsRequestObject) (gen.ListUserPostsResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.ListUserPosts401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	p, err := h.feed.UserPosts(ctx, id, req.UserId, req.Params.Cursor)
	switch {
	case errors.Is(err, domain.ErrInvalidCursor):
		return gen.ListUserPosts400JSONResponse(badCursor), nil
	case err != nil:
		return nil, err
	}
	b, err := postPageBody(p)
	if err != nil {
		return nil, err
	}
	return gen.ListUserPosts200JSONResponse(b), nil
}

// LikePost adds the caller's like (FR-8.3).
func (h *Handler) LikePost(ctx context.Context, req gen.LikePostRequestObject) (gen.LikePostResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.LikePost401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	l, err := h.feed.Like(ctx, id, req.PostId)
	var suspended *domain.SuspendedError
	switch {
	case errors.As(err, &suspended):
		return gen.LikePost403JSONResponse{AccountSuspendedOrForbiddenJSONResponse: suspendedBody(suspended)}, nil
	case errors.Is(err, domain.ErrNotFound):
		return gen.LikePost404JSONResponse{NotFoundJSONResponse: postNotFound}, nil
	case err != nil:
		return nil, err
	}
	return gen.LikePost200JSONResponse{LikeCount: l.Count, LikedByMe: l.LikedByMe}, nil
}

// UnlikePost removes the caller's like (FR-8.3).
func (h *Handler) UnlikePost(ctx context.Context, req gen.UnlikePostRequestObject) (gen.UnlikePostResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.UnlikePost401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	l, err := h.feed.Unlike(ctx, id, req.PostId)
	var suspended *domain.SuspendedError
	switch {
	case errors.As(err, &suspended):
		return gen.UnlikePost403JSONResponse{AccountSuspendedOrForbiddenJSONResponse: suspendedBody(suspended)}, nil
	case errors.Is(err, domain.ErrNotFound):
		return gen.UnlikePost404JSONResponse{NotFoundJSONResponse: postNotFound}, nil
	case err != nil:
		return nil, err
	}
	return gen.UnlikePost200JSONResponse{LikeCount: l.Count, LikedByMe: l.LikedByMe}, nil
}

// ListPostComments returns one page of a post's comments (FR-8.4).
func (h *Handler) ListPostComments(ctx context.Context, req gen.ListPostCommentsRequestObject) (gen.ListPostCommentsResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.ListPostComments401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	p, err := h.feed.Comments(ctx, id, req.PostId, req.Params.Cursor)
	switch {
	case errors.Is(err, domain.ErrInvalidCursor):
		return gen.ListPostComments400JSONResponse(badCursor), nil
	case errors.Is(err, domain.ErrNotFound):
		return gen.ListPostComments404JSONResponse{NotFoundJSONResponse: postNotFound}, nil
	case err != nil:
		return nil, err
	}
	items := make([]gen.Comment, 0, len(p.Items))
	for _, c := range p.Items {
		b, err := commentBody(c)
		if err != nil {
			return nil, err
		}
		items = append(items, b)
	}
	return gen.ListPostComments200JSONResponse{Items: items, NextCursor: p.NextCursor}, nil
}

// CreateComment comments on a post (FR-8.4).
func (h *Handler) CreateComment(ctx context.Context, req gen.CreateCommentRequestObject) (gen.CreateCommentResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.CreateComment401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	if req.Body == nil {
		return gen.CreateComment400JSONResponse{PostInvalidJSONResponse: gen.PostInvalidJSONResponse(badBody)}, nil
	}
	c, err := h.feed.CreateComment(ctx, id, req.PostId, req.Body.Body)
	var (
		suspended *domain.SuspendedError
		field     *domain.InvalidFieldError
		lim       *domain.RateLimitedError
	)
	switch {
	case errors.As(err, &suspended):
		return gen.CreateComment403JSONResponse{AccountSuspendedOrForbiddenJSONResponse: suspendedBody(suspended)}, nil
	case errors.Is(err, domain.ErrNotFound):
		return gen.CreateComment404JSONResponse{NotFoundJSONResponse: postNotFound}, nil
	case errors.As(err, &field):
		return gen.CreateComment400JSONResponse{PostInvalidJSONResponse: gen.PostInvalidJSONResponse(fieldError(field))}, nil
	case errors.As(err, &lim):
		return gen.CreateComment429JSONResponse{FeedRateLimitedJSONResponse: limited(lim, "comments")}, nil
	case err != nil:
		return nil, err
	}
	b, err := commentBody(c)
	if err != nil {
		return nil, err
	}
	return gen.CreateComment201JSONResponse(b), nil
}

// DeleteComment deletes a comment the caller wrote or that is on the caller's post (FR-8.4).
func (h *Handler) DeleteComment(ctx context.Context, req gen.DeleteCommentRequestObject) (gen.DeleteCommentResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.DeleteComment401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	err := h.feed.DeleteComment(ctx, id, req.PostId, req.CommentId)
	var suspended *domain.SuspendedError
	switch {
	case errors.As(err, &suspended):
		return gen.DeleteComment403JSONResponse{AccountSuspendedOrForbiddenJSONResponse: suspendedBody(suspended)}, nil
	case errors.Is(err, domain.ErrNotFound):
		return gen.DeleteComment404JSONResponse{NotFoundJSONResponse: commentNotFound}, nil
	case err != nil:
		return nil, err
	}
	return gen.DeleteComment204Response{}, nil
}

func reportInput(b *gen.ReportProjectRequest) domain.ReportInput {
	return domain.ReportInput{Reason: string(b.Reason), Details: b.Details}
}

// reportOutcome classifies a report's error for both report operations.
type reportOutcome struct {
	suspended *domain.SuspendedError
	bad       *gen.Error
	conflict  bool
	limited   *domain.RateLimitedError
	notFound  bool
}

func classifyReport(err error) (reportOutcome, error) {
	var (
		o     reportOutcome
		field *domain.InvalidFieldError
	)
	switch {
	case errors.As(err, &o.suspended):
	case errors.Is(err, domain.ErrNotFound):
		o.notFound = true
	case errors.As(err, &field):
		e := fieldError(field)
		o.bad = &e
	case errors.Is(err, domain.ErrCannotReportOwn):
		o.bad = &gen.Error{Code: CodeCannotReportOwn, Message: "You cannot report your own post or comment."}
	case errors.Is(err, domain.ErrAlreadyReported):
		o.conflict = true
	case errors.As(err, &o.limited):
	default:
		return o, err
	}
	return o, nil
}

var alreadyReported = gen.Error{Code: CodeAlreadyReported, Message: "You have already reported this. An administrator will look at it."}

// ReportPost reports a post (FR-15.2).
func (h *Handler) ReportPost(ctx context.Context, req gen.ReportPostRequestObject) (gen.ReportPostResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.ReportPost401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	if req.Body == nil {
		return gen.ReportPost400JSONResponse{ContentReportInvalidJSONResponse: gen.ContentReportInvalidJSONResponse(badBody)}, nil
	}
	r, err := h.feed.ReportPost(ctx, id, req.PostId, reportInput(req.Body))
	if err == nil {
		rid, err := uuid(r.ID)
		if err != nil {
			return nil, err
		}
		return gen.ReportPost201JSONResponse{Id: rid, CreatedAt: r.CreatedAt}, nil
	}
	o, err := classifyReport(err)
	switch {
	case err != nil:
		return nil, err
	case o.notFound:
		return gen.ReportPost404JSONResponse{NotFoundJSONResponse: postNotFound}, nil
	case o.suspended != nil:
		return gen.ReportPost403JSONResponse{AccountSuspendedOrForbiddenJSONResponse: suspendedBody(o.suspended)}, nil
	case o.bad != nil:
		return gen.ReportPost400JSONResponse{ContentReportInvalidJSONResponse: gen.ContentReportInvalidJSONResponse(*o.bad)}, nil
	case o.conflict:
		return gen.ReportPost409JSONResponse(alreadyReported), nil
	default:
		return gen.ReportPost429JSONResponse{FeedRateLimitedJSONResponse: limited(o.limited, "reports")}, nil
	}
}

// ReportComment reports a comment (FR-15.2).
func (h *Handler) ReportComment(ctx context.Context, req gen.ReportCommentRequestObject) (gen.ReportCommentResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.ReportComment401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	if req.Body == nil {
		return gen.ReportComment400JSONResponse{ContentReportInvalidJSONResponse: gen.ContentReportInvalidJSONResponse(badBody)}, nil
	}
	r, err := h.feed.ReportComment(ctx, id, req.PostId, req.CommentId, reportInput(req.Body))
	if err == nil {
		rid, err := uuid(r.ID)
		if err != nil {
			return nil, err
		}
		return gen.ReportComment201JSONResponse{Id: rid, CreatedAt: r.CreatedAt}, nil
	}
	o, err := classifyReport(err)
	switch {
	case err != nil:
		return nil, err
	case o.notFound:
		return gen.ReportComment404JSONResponse{NotFoundJSONResponse: commentNotFound}, nil
	case o.suspended != nil:
		return gen.ReportComment403JSONResponse{AccountSuspendedOrForbiddenJSONResponse: suspendedBody(o.suspended)}, nil
	case o.bad != nil:
		return gen.ReportComment400JSONResponse{ContentReportInvalidJSONResponse: gen.ContentReportInvalidJSONResponse(*o.bad)}, nil
	case o.conflict:
		return gen.ReportComment409JSONResponse(alreadyReported), nil
	default:
		return gen.ReportComment429JSONResponse{FeedRateLimitedJSONResponse: limited(o.limited, "reports")}, nil
	}
}

// ListPostReports lists reports for an administrator (FR-15.2).
func (h *Handler) ListPostReports(ctx context.Context, req gen.ListPostReportsRequestObject) (gen.ListPostReportsResponseObject, error) {
	if _, ok := httpx.UserID(ctx); !ok {
		return gen.ListPostReports401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	status := ""
	if req.Params.Status != nil {
		status = *req.Params.Status
	}
	page := 1
	if req.Params.Page != nil {
		page = *req.Params.Page
	}
	p, err := h.feed.ListReports(ctx, status, page)
	var field *domain.InvalidFieldError
	switch {
	case errors.As(err, &field):
		return gen.ListPostReports400JSONResponse{Code: httpx.CodeBadRequest, Message: "Status must be open or resolved.", Field: &field.Field}, nil
	case errors.Is(err, domain.ErrInvalidPage):
		return gen.ListPostReports400JSONResponse{Code: httpx.CodeBadRequest, Message: "Page must be a whole number of at least 1.", Field: ptr("page")}, nil
	case err != nil:
		return nil, err
	}
	items := make([]gen.PostReport, 0, len(p.Items))
	for _, r := range p.Items {
		b, err := postReportBody(r)
		if err != nil {
			return nil, err
		}
		items = append(items, b)
	}
	return gen.ListPostReports200JSONResponse{Items: items, Page: p.Page, PageSize: p.PageSize, Total: p.Total}, nil
}

// GetPostReport reads one report and its item (FR-15.2).
func (h *Handler) GetPostReport(ctx context.Context, req gen.GetPostReportRequestObject) (gen.GetPostReportResponseObject, error) {
	if _, ok := httpx.UserID(ctx); !ok {
		return gen.GetPostReport401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	d, err := h.feed.Report(ctx, req.ReportId)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return gen.GetPostReport404JSONResponse{NotFoundJSONResponse: reportNotFound}, nil
	case err != nil:
		return nil, err
	}
	r, err := postReportBody(d.Report)
	if err != nil {
		return nil, err
	}
	post, err := contentBody(d.Post)
	if err != nil {
		return nil, err
	}
	atts, err := attachmentBodies(d.Attachments)
	if err != nil {
		return nil, err
	}
	out := gen.GetPostReport200JSONResponse{Report: r, Post: post, Attachments: atts}
	if d.Comment != nil {
		c, err := contentBody(*d.Comment)
		if err != nil {
			return nil, err
		}
		out.Comment = &c
	}
	return out, nil
}

// ResolvePostReport closes a report (FR-15.2).
func (h *Handler) ResolvePostReport(ctx context.Context, req gen.ResolvePostReportRequestObject) (gen.ResolvePostReportResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.ResolvePostReport401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	if req.Body == nil {
		return gen.ResolvePostReport400JSONResponse(badBody), nil
	}
	r, err := h.feed.ResolveReport(ctx, id, req.ReportId, string(req.Body.Outcome), req.Body.Note)
	var field *domain.InvalidFieldError
	switch {
	case errors.As(err, &field):
		return gen.ResolvePostReport400JSONResponse(fieldError(field)), nil
	case errors.Is(err, domain.ErrNotFound):
		return gen.ResolvePostReport404JSONResponse{NotFoundJSONResponse: reportNotFound}, nil
	case errors.Is(err, domain.ErrReportResolved):
		return gen.ResolvePostReport409JSONResponse{Code: CodeReportAlreadyResolved, Message: "This report is already resolved."}, nil
	case err != nil:
		return nil, err
	}
	b, err := postReportBody(r)
	if err != nil {
		return nil, err
	}
	return gen.ResolvePostReport200JSONResponse(b), nil
}

// SearchPosts searches the posts the caller may see (AI-5.3).
func (h *Handler) SearchPosts(ctx context.Context, req gen.SearchPostsRequestObject) (gen.SearchPostsResponseObject, error) {
	id, ok := httpx.UserID(ctx)
	if !ok {
		return gen.SearchPosts401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	}
	mode := ""
	if req.Params.Mode != nil {
		mode = string(*req.Params.Mode)
	}
	page := 1
	if req.Params.Page != nil {
		page = *req.Params.Page
	}
	res, err := h.feed.SearchPosts(ctx, id, req.Params.Q, mode, page)
	var lim *domain.RateLimitedError
	switch {
	case errors.Is(err, domain.ErrInvalidSearchQuery):
		return gen.SearchPosts400JSONResponse{Code: CodeInvalidQuery, Message: "Enter 2 to 300 characters (100 for keyword search).", Field: ptr("q")}, nil
	case errors.Is(err, domain.ErrInvalidSearchMode):
		return gen.SearchPosts400JSONResponse{Code: httpx.CodeBadRequest, Message: "Mode must be auto or keyword.", Field: ptr("mode")}, nil
	case errors.Is(err, domain.ErrInvalidPage):
		return gen.SearchPosts400JSONResponse{Code: httpx.CodeBadRequest, Message: "Page must be a whole number from 1 to 50.", Field: ptr("page")}, nil
	case errors.As(err, &lim):
		return gen.SearchPosts429JSONResponse{SearchRateLimitedJSONResponse: gen.SearchRateLimitedJSONResponse{
			Body:    gen.Error{Code: CodeRateLimited, Message: "You are searching too often. Try again in a minute."},
			Headers: gen.SearchRateLimitedResponseHeaders{RetryAfter: retryAfter(lim)},
		}}, nil
	case err != nil:
		return nil, err
	}
	items := make([]gen.PostSearchResult, 0, len(res.Items))
	for _, p := range res.Items {
		b, err := postBody(p)
		if err != nil {
			return nil, err
		}
		items = append(items, gen.PostSearchResult{
			Id: b.Id, Author: b.Author, Body: b.Body, Link: b.Link, LikeCount: b.LikeCount, LikedByMe: b.LikedByMe,
			CommentCount: b.CommentCount, Edited: b.Edited, EditedAt: b.EditedAt, CreatedAt: b.CreatedAt,
			MatchedOn: gen.PostSearchResultMatchedOn(p.MatchedOn), Attachments: b.Attachments, LinkPreview: b.LinkPreview,
		})
	}
	return gen.SearchPosts200JSONResponse{Mode: gen.PostSearchPageMode(res.Mode), Items: items, Total: res.Total,
		Page: page, PageSize: 20}, nil
}

func personBody(p domain.Person) (gen.ProjectPerson, error) {
	uid, err := uuid(p.UserID)
	if err != nil {
		return gen.ProjectPerson{}, err
	}
	return gen.ProjectPerson{UserId: uid, FullName: p.FullName, Headline: p.Headline, PhotoUrl: mediaURL(p.PhotoFileID)}, nil
}

func postBody(p domain.Post) (gen.Post, error) {
	id, err := uuid(p.ID)
	if err != nil {
		return gen.Post{}, err
	}
	author, err := personBody(p.Author)
	if err != nil {
		return gen.Post{}, err
	}
	atts, err := attachmentBodies(p.Attachments)
	if err != nil {
		return gen.Post{}, err
	}
	b := gen.Post{Id: id, Author: author, Body: p.Body, LikeCount: p.LikeCount, LikedByMe: p.LikedByMe,
		CommentCount: p.CommentCount, Edited: p.EditedAt != nil, EditedAt: p.EditedAt, CreatedAt: p.CreatedAt,
		Attachments: atts}
	if v := p.Preview; v != nil {
		b.LinkPreview = &gen.LinkPreview{Url: v.URL, Title: v.Title, SiteName: v.SiteName, Description: v.Description, HasImage: v.HasImage}
	}
	if p.Link != nil {
		lid, err := uuid(p.Link.ID)
		if err != nil {
			return gen.Post{}, err
		}
		b.Link = &gen.PostLink{Type: gen.PostLinkType(p.Link.Kind), Id: lid, Title: p.Link.Title}
	}
	return b, nil
}

func postPageBody(p domain.PostPage) (gen.PostPage, error) {
	items := make([]gen.Post, 0, len(p.Items))
	for _, it := range p.Items {
		b, err := postBody(it)
		if err != nil {
			return gen.PostPage{}, err
		}
		items = append(items, b)
	}
	return gen.PostPage{Items: items, NextCursor: p.NextCursor}, nil
}

func commentBody(c domain.Comment) (gen.Comment, error) {
	id, err := uuid(c.ID)
	if err != nil {
		return gen.Comment{}, err
	}
	pid, err := uuid(c.PostID)
	if err != nil {
		return gen.Comment{}, err
	}
	author, err := personBody(c.Author)
	if err != nil {
		return gen.Comment{}, err
	}
	return gen.Comment{Id: id, PostId: pid, Author: author, Body: c.Body, CreatedAt: c.CreatedAt, CanDelete: c.CanDelete}, nil
}

func reportPersonBody(p domain.ReportPerson) (gen.MessageReportPerson, error) {
	uid, err := uuid(p.UserID)
	if err != nil {
		return gen.MessageReportPerson{}, err
	}
	role := gen.Role("researcher")
	if p.Admin {
		role = gen.Role("admin")
	}
	return gen.MessageReportPerson{UserId: uid, FullName: p.FullName, Headline: p.Headline, PhotoUrl: mediaURL(p.PhotoFileID), Role: role}, nil
}

func postReportBody(r domain.PostReport) (gen.PostReport, error) {
	id, err := uuid(r.ID)
	if err != nil {
		return gen.PostReport{}, err
	}
	pid, err := uuid(r.PostID)
	if err != nil {
		return gen.PostReport{}, err
	}
	var cid *openapi_types.UUID
	if r.CommentID != nil {
		c, err := uuid(*r.CommentID)
		if err != nil {
			return gen.PostReport{}, err
		}
		cid = &c
	}
	reporter, err := reportPersonBody(r.Reporter)
	if err != nil {
		return gen.PostReport{}, err
	}
	author, err := reportPersonBody(r.Author)
	if err != nil {
		return gen.PostReport{}, err
	}
	status := gen.PostReportStatusOpen
	if r.Resolved {
		status = gen.PostReportStatus("resolved")
	}
	var outcome *gen.PostReportOutcome
	if r.Outcome != nil {
		o := gen.PostReportOutcome(*r.Outcome)
		outcome = &o
	}
	return gen.PostReport{Id: id, PostId: pid, CommentId: cid, Status: status, Reason: gen.ReportReason(r.Reason),
		Details: r.Details, Reporter: reporter, Author: author, CreatedAt: r.CreatedAt, Outcome: outcome,
		Note: r.Note, ResolvedAt: r.ResolvedAt}, nil
}

func contentBody(c domain.ReportedContent) (gen.ReportedContent, error) {
	id, err := uuid(c.ID)
	if err != nil {
		return gen.ReportedContent{}, err
	}
	return gen.ReportedContent{Id: id, Body: c.Body, CreatedAt: c.CreatedAt, EditedAt: c.EditedAt,
		DeletedAt: c.DeletedAt, RemovedAt: c.RemovedAt, RemovalReason: c.RemovalReason}, nil
}
