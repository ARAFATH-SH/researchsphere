package http

import (
	"context"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/api/gen"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/moderation/domain"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/httpx"
)

// RemovePost removes a post for everyone (FR-15.2).
func (h *Handler) RemovePost(ctx context.Context, req gen.RemovePostRequestObject) (gen.RemovePostResponseObject, error) {
	if req.Body == nil {
		return gen.RemovePost400JSONResponse{ModerationInvalidJSONResponse: gen.ModerationInvalidJSONResponse(badRequest)}, nil
	}
	r, err := h.remove(ctx, domain.ContentPost, req.PostId, *req.Body)
	switch {
	case err != nil:
		return nil, err
	case r.unauthenticated:
		return gen.RemovePost401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	case r.refusal == nil:
		return gen.RemovePost200JSONResponse(r.body), nil
	case r.refusal.invalid != nil:
		return gen.RemovePost400JSONResponse{ModerationInvalidJSONResponse: *r.refusal.invalid}, nil
	case r.refusal.forbidden != nil:
		return gen.RemovePost403JSONResponse{ModerationForbiddenJSONResponse: *r.refusal.forbidden}, nil
	case r.refusal.notFound:
		return gen.RemovePost404JSONResponse(notFound), nil
	default:
		return gen.RemovePost409JSONResponse(*r.refusal.conflict), nil
	}
}

// RemoveComment removes a comment for everyone (FR-15.2).
func (h *Handler) RemoveComment(ctx context.Context, req gen.RemoveCommentRequestObject) (gen.RemoveCommentResponseObject, error) {
	if req.Body == nil {
		return gen.RemoveComment400JSONResponse{ModerationInvalidJSONResponse: gen.ModerationInvalidJSONResponse(badRequest)}, nil
	}
	r, err := h.remove(ctx, domain.ContentComment, req.CommentId, *req.Body)
	switch {
	case err != nil:
		return nil, err
	case r.unauthenticated:
		return gen.RemoveComment401JSONResponse{UnauthorizedJSONResponse: unauthenticated}, nil
	case r.refusal == nil:
		return gen.RemoveComment200JSONResponse(r.body), nil
	case r.refusal.invalid != nil:
		return gen.RemoveComment400JSONResponse{ModerationInvalidJSONResponse: *r.refusal.invalid}, nil
	case r.refusal.forbidden != nil:
		return gen.RemoveComment403JSONResponse{ModerationForbiddenJSONResponse: *r.refusal.forbidden}, nil
	case r.refusal.notFound:
		return gen.RemoveComment404JSONResponse(notFound), nil
	default:
		return gen.RemoveComment409JSONResponse(*r.refusal.conflict), nil
	}
}

type removal struct {
	unauthenticated bool
	refusal         *refusal
	body            gen.ModerationAction
}

func (h *Handler) remove(ctx context.Context, kind domain.ContentKind, id string, b gen.RemoveContentRequest) (removal, error) {
	admin, ok := httpx.UserID(ctx)
	if !ok {
		return removal{unauthenticated: true}, nil
	}
	a, err := h.svc.RemoveContent(ctx, admin, kind, id, domain.Input{Reason: b.Reason, Note: b.Note, ReportID: b.ReportId})
	if r := refusalOf(err); r != nil {
		return removal{refusal: r}, nil
	}
	if err != nil {
		return removal{}, err
	}
	body, err := actionBody(a)
	if err != nil {
		return removal{}, err
	}
	return removal{body: body}, nil
}
