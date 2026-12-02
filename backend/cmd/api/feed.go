package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	moderationdomain "github.com/ARAFATH-SH/researchsphere/backend/internal/moderation/domain"
	moderationusecase "github.com/ARAFATH-SH/researchsphere/backend/internal/moderation/usecase"
	notificationdomain "github.com/ARAFATH-SH/researchsphere/backend/internal/notification/domain"
	notificationusecase "github.com/ARAFATH-SH/researchsphere/backend/internal/notification/usecase"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/postgres"
	profiledomain "github.com/ARAFATH-SH/researchsphere/backend/internal/profile/domain"
	socialpg "github.com/ARAFATH-SH/researchsphere/backend/internal/social/adapter/postgres"
	socialredis "github.com/ARAFATH-SH/researchsphere/backend/internal/social/adapter/redis"
	socialdomain "github.com/ARAFATH-SH/researchsphere/backend/internal/social/domain"
	socialusecase "github.com/ARAFATH-SH/researchsphere/backend/internal/social/usecase"
)

// feedSearch is what post search (AI-5.3) needs from outside the social module.
type feedSearch struct {
	embedder socialdomain.QueryEmbedder
	vectors  socialdomain.QueryVectorCache
	timeout  time.Duration
}

// newFeed builds the feed (FR-8, FR-15.2, AI-5.3). Its daily limits count in Redis beside
// the connection requests, each under its own key (docs/decisions.md, 2026-12-02).
func newFeed(pool *pgxpool.Pool, limiter *socialredis.Limiter, standings *moderationusecase.Standings,
	notifications *notificationusecase.Service, search feedSearch, files postFeed, logger *slog.Logger,
) *socialusecase.FeedService {
	store := socialpg.NewFeedStore(pool)
	return socialusecase.NewFeed(socialusecase.FeedDeps{
		Store:    store,
		Tx:       postgres.NewTransactor(pool),
		Actors:   socialActors{standings: standings},
		Notifier: feedNotifier{notifications: notifications},
		Limits: socialdomain.FeedLimits{
			Posts:    limiter.Named("post"),
			Edits:    limiter.Named("post-edit"),
			Comments: limiter.Named("comment"),
			Reports:  limiter.Named("post-report"),
			Searches: limiter.Named("post-search"),
		},
		Embedder:    search.embedder,
		VectorCache: search.vectors,
		AITimeout:   search.timeout,
		Logger:      logger,
		Attachments: files.attachments(store, limiter, logger),
		Previews:    files.previews(store),
	})
}

// feedNotifier tells post authors about likes and comments (FR-9.3, FR-9.7) and about
// removals (FR-15.2), in the change's transaction.
type feedNotifier struct {
	notifications *notificationusecase.Service
}

var _ socialdomain.FeedNotifier = feedNotifier{}

func (n feedNotifier) Liked(ctx context.Context, postID, authorID, likerID string) error {
	return n.notifications.PostLiked(ctx, postID, authorID, likerID)
}

func (n feedNotifier) Unliked(ctx context.Context, postID, authorID, likerID string) error {
	return n.notifications.PostUnliked(ctx, postID, authorID, likerID)
}

func (n feedNotifier) Commented(ctx context.Context, postID, authorID, commenterID string) error {
	return n.notifications.PostCommented(ctx, postID, authorID, commenterID)
}

func (n feedNotifier) PostGone(ctx context.Context, postID string) error {
	return n.notifications.PostGone(ctx, postID)
}

func (n feedNotifier) ContentRemoved(ctx context.Context, kind socialdomain.ContentKind, contentID, userID string) error {
	t := notificationdomain.TypePostRemoved
	if kind == socialdomain.ContentComment {
		t = notificationdomain.TypeCommentRemoved
	}
	return n.notifications.ContentRemoved(ctx, t, contentID, userID)
}

// feedReasons gives removal notifications their reason from the feed, which is built after
// the notification service.
type feedReasons struct {
	feed *socialusecase.FeedService
}

var _ notificationdomain.RemovalReasons = (*feedReasons)(nil)

func (r *feedReasons) RemovalReasons(ctx context.Context, userID string, ids []string) (map[string]string, error) {
	if r.feed == nil {
		return nil, nil
	}
	return r.feed.RemovalReasons(ctx, userID, ids)
}

// feedQueryEmbedder gives post search its query vectors, as researcher search gets them.
type feedQueryEmbedder struct {
	q queryEmbedder
}

var _ socialdomain.QueryEmbedder = feedQueryEmbedder{}

func (e feedQueryEmbedder) EmbedQuery(ctx context.Context, text string) (socialdomain.QueryVector, error) {
	v, err := e.q.EmbedQuery(ctx, text)
	if err != nil {
		return socialdomain.QueryVector{}, err
	}
	return socialdomain.QueryVector{Model: v.Model, Values: v.Values}, nil
}

// feedQueryVectors shares researcher search's query vector cache: the same text and model
// give the same vector.
type feedQueryVectors struct {
	cache profiledomain.QueryVectorCache
}

var _ socialdomain.QueryVectorCache = feedQueryVectors{}

func (c feedQueryVectors) Get(ctx context.Context, model, text string) ([]float32, bool, error) {
	return c.cache.Get(ctx, model, text)
}

func (c feedQueryVectors) Set(ctx context.Context, text string, v socialdomain.QueryVector, ttl time.Duration) error {
	return c.cache.Set(ctx, text, profiledomain.QueryVector{Model: v.Model, Values: v.Values}, ttl)
}

// moderationContent lets moderation remove posts and comments (FR-15.2) through the feed,
// in the action's transaction.
type moderationContent struct {
	feed *socialusecase.FeedService
}

var _ moderationdomain.Content = moderationContent{}

func contentKind(k moderationdomain.ContentKind) socialdomain.ContentKind {
	if k == moderationdomain.ContentComment {
		return socialdomain.ContentComment
	}
	return socialdomain.ContentPost
}

func (c moderationContent) Author(ctx context.Context, kind moderationdomain.ContentKind, id string) (string, bool, error) {
	author, err := c.feed.ContentAuthor(ctx, contentKind(kind), id)
	switch {
	case errors.Is(err, socialdomain.ErrAlreadyRemoved):
		return "", true, nil
	case errors.Is(err, socialdomain.ErrNotFound):
		return "", false, moderationdomain.ErrNotFound
	}
	return author, false, err
}

func (c moderationContent) Remove(ctx context.Context, kind moderationdomain.ContentKind, id, authorID, adminID, reason string) error {
	err := c.feed.RemoveContent(ctx, contentKind(kind), id, authorID, adminID, reason)
	switch {
	case errors.Is(err, socialdomain.ErrAlreadyRemoved):
		return moderationdomain.ErrAlreadyRemoved
	case errors.Is(err, socialdomain.ErrNotFound):
		return moderationdomain.ErrNotFound
	}
	return err
}

func (c moderationContent) ResolveReport(ctx context.Context, adminID, reportID string, kind moderationdomain.ContentKind, id string, note *string) error {
	err := c.feed.ResolveReportForRemoval(ctx, adminID, reportID, contentKind(kind), id, note)
	switch {
	case errors.Is(err, socialdomain.ErrNotFound):
		return moderationdomain.ErrReportNotFound
	case errors.Is(err, socialdomain.ErrReportResolved):
		return moderationdomain.ErrReportResolved
	case errors.Is(err, socialdomain.ErrReportAboutOther):
		return &moderationdomain.InvalidFieldError{Field: "reportId"}
	}
	return err
}
