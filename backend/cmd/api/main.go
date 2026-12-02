// Command api runs the ResearchSphere API server. Settings come from environment
// variables; see .env.example in the repository root. This is the only package that
// wires modules and platform together.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/api/gen"
	assistanthttp "github.com/ARAFATH-SH/researchsphere/backend/internal/assistant/adapter/http"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/auth/adapter/argon2"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/auth/adapter/emaildomain"
	authhttp "github.com/ARAFATH-SH/researchsphere/backend/internal/auth/adapter/http"
	authpg "github.com/ARAFATH-SH/researchsphere/backend/internal/auth/adapter/postgres"
	authredis "github.com/ARAFATH-SH/researchsphere/backend/internal/auth/adapter/redis"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/auth/adapter/smtp"
	authusecase "github.com/ARAFATH-SH/researchsphere/backend/internal/auth/usecase"
	compilehttp "github.com/ARAFATH-SH/researchsphere/backend/internal/compile/adapter/http"
	embeddinghttp "github.com/ARAFATH-SH/researchsphere/backend/internal/embedding/adapter/http"
	healthpg "github.com/ARAFATH-SH/researchsphere/backend/internal/health/adapter/postgres"
	healthredis "github.com/ARAFATH-SH/researchsphere/backend/internal/health/adapter/redis"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/media/adapter/clamav"
	mediahttp "github.com/ARAFATH-SH/researchsphere/backend/internal/media/adapter/http"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/media/adapter/imaging"
	mediapg "github.com/ARAFATH-SH/researchsphere/backend/internal/media/adapter/postgres"
	mediaredis "github.com/ARAFATH-SH/researchsphere/backend/internal/media/adapter/redis"
	mediausecase "github.com/ARAFATH-SH/researchsphere/backend/internal/media/usecase"
	messaginghttp "github.com/ARAFATH-SH/researchsphere/backend/internal/messaging/adapter/http"
	messagingpg "github.com/ARAFATH-SH/researchsphere/backend/internal/messaging/adapter/postgres"
	messagingredis "github.com/ARAFATH-SH/researchsphere/backend/internal/messaging/adapter/redis"
	messagingusecase "github.com/ARAFATH-SH/researchsphere/backend/internal/messaging/usecase"
	moderationhttp "github.com/ARAFATH-SH/researchsphere/backend/internal/moderation/adapter/http"
	moderationpg "github.com/ARAFATH-SH/researchsphere/backend/internal/moderation/adapter/postgres"
	moderationusecase "github.com/ARAFATH-SH/researchsphere/backend/internal/moderation/usecase"
	notificationhttp "github.com/ARAFATH-SH/researchsphere/backend/internal/notification/adapter/http"
	notificationpg "github.com/ARAFATH-SH/researchsphere/backend/internal/notification/adapter/postgres"
	notificationusecase "github.com/ARAFATH-SH/researchsphere/backend/internal/notification/usecase"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/accesstoken"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/aiclient"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/config"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/httpserver"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/httpx"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/logging"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/postgres"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/redis"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/storage"
	profilehttp "github.com/ARAFATH-SH/researchsphere/backend/internal/profile/adapter/http"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/profile/adapter/openalex"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/profile/adapter/orcid"
	profilepg "github.com/ARAFATH-SH/researchsphere/backend/internal/profile/adapter/postgres"
	profileredis "github.com/ARAFATH-SH/researchsphere/backend/internal/profile/adapter/redis"
	profileusecase "github.com/ARAFATH-SH/researchsphere/backend/internal/profile/usecase"
	projecthttp "github.com/ARAFATH-SH/researchsphere/backend/internal/project/adapter/http"
	realtimehttp "github.com/ARAFATH-SH/researchsphere/backend/internal/realtime/adapter/http"
	realtimeusecase "github.com/ARAFATH-SH/researchsphere/backend/internal/realtime/usecase"
	recommendationhttp "github.com/ARAFATH-SH/researchsphere/backend/internal/recommendation/adapter/http"
	socialhttp "github.com/ARAFATH-SH/researchsphere/backend/internal/social/adapter/http"
	socialpg "github.com/ARAFATH-SH/researchsphere/backend/internal/social/adapter/postgres"
	socialredis "github.com/ARAFATH-SH/researchsphere/backend/internal/social/adapter/redis"
	socialusecase "github.com/ARAFATH-SH/researchsphere/backend/internal/social/usecase"
)

// accessTTL is how long an access token is valid (FR-2.1).
const accessTTL = 15 * time.Minute

// cleanupInterval is how often queued objects are deleted from storage (docs/decisions.md).
const cleanupInterval = time.Minute

// uploadSweepInterval is how often expired figure uploads are deleted (FR-12.2).
const uploadSweepInterval = 10 * time.Minute

// attachmentPurgeInterval is how often attachments not sent within a day are deleted (FR-16.7).
const attachmentPurgeInterval = 10 * time.Minute

// unverifiedPurgeInterval is how often accounts still unverified after
// UNVERIFIED_ACCOUNT_DAYS are deleted (FR-17.4).
const unverifiedPurgeInterval = time.Hour

func main() {
	purgeOnce := flag.Bool("purge-unverified", false, "delete the accounts still unverified after UNVERIFIED_ACCOUNT_DAYS once (FR-17.4), then exit; make purge-unverified runs it")
	digestsOnce := flag.Bool("send-digests", false, "send the unread message digests now due once (FR-16.11), then exit; make send-digests runs it")
	backfillOnce := flag.Bool("embed-backfill", false, "queue every eligible profile, project, venue and post for embedding once (AI-1.5), then exit; make embed-backfill runs it")
	venueSyncOnce := flag.Bool("venue-sync", false, "run the automatic venue import once now (FR-14.5), print each source's counts, then exit; make venue-sync runs it")
	venueSyncDry := flag.Bool("dry-run", false, "with -venue-sync: read the sources and report, writing no venue")
	venueSyncSources := flag.String("sources", "", "with -venue-sync: comma-separated sources (ccfddl, hci_deadlines, openalex); all when empty")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	runner := run
	switch {
	case btoi(*purgeOnce)+btoi(*digestsOnce)+btoi(*backfillOnce)+btoi(*venueSyncOnce) > 1:
		fmt.Fprintln(os.Stderr, "api: use one of -purge-unverified, -send-digests, -embed-backfill and -venue-sync")
		stop()
		os.Exit(2)
	case (*venueSyncDry || *venueSyncSources != "") && !*venueSyncOnce:
		fmt.Fprintln(os.Stderr, "api: -dry-run and -sources go with -venue-sync")
		stop()
		os.Exit(2)
	case *venueSyncOnce:
		runner = runVenueSyncOnce(*venueSyncSources, *venueSyncDry)
	case *backfillOnce:
		runner = runEmbedBackfillOnce
	case *purgeOnce:
		runner = runPurgeOnce
	case *digestsOnce:
		runner = runDigestsOnce
	}
	if err := runner(ctx, os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "api:", err)
		stop()
		os.Exit(1)
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// run starts the server and blocks until ctx is cancelled, then shuts down gracefully.
func run(ctx context.Context, getenv func(string) string, logOut io.Writer) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}

	logger := logging.New(logOut, cfg.LogLevel)
	logger.Info("starting api", slog.Any("config", cfg))
	warnIgnoredSettings(cfg, logger)

	// No client connects until first used, so the server starts while the database,
	// Redis or storage is down; the health check reports it.
	pool, err := postgres.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := checkSchema(ctx, pool, logger); err != nil {
		return err
	}

	rdb, err := redis.NewClient(cfg.RedisURL, logger)
	if err != nil {
		return err
	}
	defer func() { _ = rdb.Close() }()

	files, err := storage.NewS3(cfg.Storage)
	if err != nil {
		return err
	}
	mediaStore := mediapg.NewStore(pool)
	// Deletes the objects of stored_files rows that are gone; stops with ctx.
	go mediausecase.NewCleaner(mediaStore, files, logger).Run(ctx, cleanupInterval)
	uploads := mediaredis.New(rdb)
	defer func() { _ = uploads.Close() }()
	images := mediausecase.NewImages(mediaStore, files, imaging.Codec{}, uploads, logger)

	attempts := authredis.New(rdb)
	defer func() { _ = attempts.Close() }()

	connectLimiter := socialredis.New(rdb)
	defer func() { _ = connectLimiter.Close() }()
	// Messaging and social ask what a user may do now; moderation needs messaging, so this part
	// stands on its own.
	moderationStore := moderationpg.NewStore(pool)
	standings := moderationusecase.NewStandings(moderationStore, time.Now)
	// Real-time delivery hears from most modules and reads from some; bind closes the loop.
	realtime := newRealtime(rdb, standings, realtimeusecase.DefaultConfig(), logger)
	defer realtime.close()
	// Real-time editing (slice 22): changes that end access reach the sync server.
	syncEv := newSyncEvents(rdb, logger)
	defer func() { _ = syncEv.Close() }()
	realtime.events.sync = syncEv
	go realtime.hub.Run(ctx)
	titles := &subjectTitles{}
	reasons := &feedReasons{}
	notifications := notificationusecase.New(notificationpg.NewStore(pool), notificationusecase.WithPublisher(realtime.events),
		notificationusecase.WithSubjectTitles(titles), notificationusecase.WithRemovalReasons(reasons))
	messageLimiter := messagingredis.New(rdb)
	defer func() { _ = messageLimiter.Close() }()
	// Messaging asks social who is connected or blocked, and social tells messaging about
	// new connections and blocks, so the checker gets social once that exists.
	connected := &connectionChecker{}
	messaging := messagingusecase.New(messagingpg.NewStore(pool), postgres.NewTransactor(pool), connected, connected, messagingActors{standings: standings}, messageLimiter,
		realtime.events, groupNotifier{notifications: notifications}, messagingusecase.Limits{
			MessagesPerMinute: cfg.MessagesPerMinute, MessagesPerDay: cfg.MessagesPerDay,
			RequestsPerMinute: cfg.RequestsPerMinute, RequestsPerDay: cfg.RequestsPerDay,
			EditWindow: cfg.MessageEditWindow, SearchesPerMinute: cfg.SearchesPerMinute,
		}, time.Now, logger)
	// A connection change and its notification are written in one transaction (FR-9.1).
	// A block also withdraws pending project join requests and invitations between the two;
	// the project usecase is set below, once built.
	memberships := &projectMemberships{}
	social := socialusecase.New(socialpg.NewStore(pool), postgres.NewTransactor(pool), connectLimiter,
		connectionNotifier{notifications: notifications, messaging: messaging, events: realtime.events, memberships: memberships},
		socialActors{standings: standings}, logger)
	connected.social = social
	titles.messaging = messaging
	realtime.bind(messaging, notifications)
	// Attachments (FR-16.7): media checks types and scans, messaging owns who may see a file.
	fileChecks := mediausecase.NewAttachments(images, imaging.Codec{})
	messaging.UseFiles(messagingusecase.FileDeps{Intake: fileIntake{media: fileChecks}, Objects: files})
	go messaging.RunAttachmentPurge(ctx, attachmentPurgeInterval)

	lookups := profileredis.New(rdb)
	defer func() { _ = lookups.Close() }()
	// The AI service (AI-1): the health check reports it, the embedding worker makes
	// profile embeddings with it and researcher search embeds its queries (AI-5.1).
	ai := aiclient.New(aiclient.Config{BaseURL: cfg.AIServiceURL, Token: cfg.AIServiceToken})
	profileStore := profilepg.NewStore(pool)
	profiles := profileusecase.New(profileStore,
		profileusecase.WithDOILookup(profileusecase.DOILookup{
			Source:  openalex.New(openalex.Config{BaseURL: cfg.OpenAlexBaseURL, Mailto: cfg.OpenAlexMailto}),
			Cache:   lookups,
			Limiter: lookups,
			Logger:  logger,
		}),
		profileusecase.WithORCIDImport(profileusecase.ORCIDImport{
			Source:  orcid.New(orcid.Config{BaseURL: cfg.ORCIDBaseURL}),
			Cache:   lookups,
			Limiter: lookups.ORCIDLimiter(),
			Logger:  logger,
		}),
		profileusecase.WithPeopleSearch(profileusecase.PeopleSearch{
			Searcher:  profileStore,
			Limiter:   lookups.SearchLimiter(),
			Embedder:  queryEmbedder{ai: ai},
			Cache:     lookups.QueryVectors(),
			AITimeout: cfg.SearchAITimeout,
			Logger:    logger,
		}),
		profileusecase.WithConnections(connectionLookup{social: social}),
		profileusecase.WithConversations(conversationLookup{messaging: messaging}),
	)

	tokens := accesstoken.New(cfg.JWTSecret, accessTTL)
	mailer := newMailer(cfg)
	// The unread message digest (FR-16.11): hourly, batched, safe with several instances.
	digests := newDigests(messagingpg.NewStore(pool), postgres.NewTransactor(pool), mailer, cfg, logger)
	go digests.RunDigests(ctx, digestInterval)
	authCfg := authConfig(cfg, logger)
	authCfg.Sessions, authCfg.Restrictions = realtime.events, standings
	auth := authusecase.New(authpg.NewStore(pool), argon2.New(argon2.DefaultParams), mailer, tokens, attempts, authCfg, time.Now, logger)
	go auth.RunUnverifiedPurge(ctx, unverifiedPurgeInterval)
	moderation := moderationusecase.New(moderationStore, postgres.NewTransactor(pool), moderationAccounts{auth: auth, events: realtime.events},
		moderationReports{messaging: messaging}, moderationNotifier{notifications: notifications},
		moderationMailer{mailer: mailer}, time.Now, logger)
	// The feed (FR-8): posts, likes, comments, their reports and post search (AI-5.3). An
	// administrator's removal (FR-15.2) is a moderation action that hides the item here.
	feed := newFeed(pool, connectLimiter, standings, notifications, feedSearch{
		embedder: feedQueryEmbedder{q: queryEmbedder{ai: ai}},
		vectors:  feedQueryVectors{cache: lookups.QueryVectors()},
		timeout:  cfg.SearchAITimeout,
	}, postFeed{pool: pool, rdb: rdb, files: files, images: images, cfg: cfg}, logger)
	reasons.feed = feed
	// Post attachments (FR-8.7) never attached expire; link previews (FR-8.8) are fetched by
	// the server only, through the safe client.
	go feed.RunAttachmentSweep(ctx, uploadSweepInterval)
	go feed.RunPreviews(ctx)
	// The malware scan (FR-16.7, FR-12.2, FR-8.7) takes every pending stored file; it tells
	// messaging and the feed what it found, so it starts once both exist.
	go mediausecase.NewScanWorker(mediaStore, postgres.NewTransactor(pool), scanObjects{files: files}, files, clamav.New(cfg.ClamAVAddr, cfg.ClamAVMaxBytes),
		scanListener{messaging: messaging, feed: feed, notifications: notifications, logger: logger}, logger).Run(ctx)
	moderation.UseContent(moderationContent{feed: feed})
	// The embedding worker makes profile embeddings from the queue the database triggers
	// fill (AI-1.5), every 5 s.
	embeddings, embedWorker := newEmbeddings(pool, ai, logger)
	// Collaborator recommendations (AI-2.1): social clears both users' kept lists on every
	// link change.
	recommendations, recStore, recCache, err := newRecommendations(pool, rdb, cfg, social, logger)
	if err != nil {
		return err
	}
	defer func() { _ = recCache.Close() }()
	// Research projects (FR-10), with hybrid search (AI-5.1) and membership (FR-11); their
	// status, owner and membership changes and deletions renew the recommendations, and
	// membership events are notified (FR-9.2).
	projects, projectLimits := newProjects(pool, rdb, standings, projectSearch{
		embedder: projectQueryEmbedder{q: queryEmbedder{ai: ai}},
		vectors:  projectQueryVectors{cache: lookups.QueryVectors()},
		timeout:  cfg.SearchAITimeout,
	}, projectChanges{recs: recommendations, people: recCache, sync: syncEv, logger: logger}, projectNotifier{notifications: notifications}, files,
		figureLimits{figure: cfg.FigureMaxBytes, storage: cfg.ProjectStorageMaxBytes}, syncEv, cfg.ArchiveMaxBytes, logger)
	defer func() { _ = projectLimits.Close() }()
	// Figure uploads never completed expire; the database queues their objects (FR-12.2).
	go projects.RunUploadSweep(ctx, uploadSweepInterval)
	memberships.projects = projects
	titles.projects = projects
	// Project matching (AI-3.1, AI-2.3); new project embeddings renew its lists. The worker
	// starts only now, so it never tells a service that is still being wired.
	if err := enableProjectMatching(recommendations, recStore, recCache, projects, cfg); err != nil {
		return err
	}
	// Venue recommendations (AI-6): venue changes and title-and-abstract embeddings renew them.
	if err := enableVenueMatching(recommendations, recStore, recCache, projects, cfg); err != nil {
		return err
	}
	embedWorker.Watch(embeddingChanges{recs: recommendations})
	go embedWorker.Run(ctx)
	// Compile (slice 23): jobs queue here; the compile worker runs them (docs/compile.md).
	compiles, compileKeys := newCompile(pool, rdb, cfg, projects, files, realtime.events, logger)
	defer func() { _ = compileKeys.Close() }()
	go compiles.RunSweep(ctx, compileSweepInterval)
	// The writing assistant (slice 26): off, answering assistant_unavailable, until
	// ASSISTANT_BASE_URL names a language model (NFR-10.2).
	assistant := newAssistant(pool, cfg.Assistant, newAssistantModel(cfg.Assistant, logger), projects, compiles, logger)
	if !cfg.Assistant.Enabled {
		logger.Warn("ASSISTANT_BASE_URL is not set: the writing assistant is off")
	}
	// The automatic venue import (FR-14.5): daily when VENUE_SYNC_DAILY is on, and on demand.
	venueSync := newVenueSyncer(ctx, pool, cfg, newVenueFeeds(cfg), venueChanges{recs: recommendations}, logger)
	go venueSync.RunSchedule(ctx, venueSyncInterval)
	handler := newRouter(logger, healthpg.NewPinger(pool), healthredis.NewPinger(rdb), files, ai,
		authhttp.NewHandler(auth, authhttp.CookieConfig{Secure: cfg.CookieSecure}),
		profilehttp.NewHandler(profiles),
		mediahttp.NewHandler(images),
		socialhttp.NewHandler(social).WithFeed(feed),
		notificationhttp.NewHandler(notifications),
		messaginghttp.NewHandler(messaging, messaginghttp.WithDigests(digests)),
		moderationhttp.NewHandler(moderation),
		realtimehttp.NewHandler(realtime.hub, cfg.AppBaseURL, logger),
		embeddinghttp.NewHandler(embeddings),
		recommendationhttp.NewHandler(recommendations),
		projecthttp.NewHandler(projects),
		compilehttp.NewHandler(compiles),
		newVenues(pool, venueSync, venueChanges{recs: recommendations}),
		assistanthttp.NewHandler(assistant),
		serviceAndSessionAuth([]byte(cfg.SyncServiceToken), []byte(cfg.CompileServiceToken), httpx.RequireAuth(tokens, time.Now)))

	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", ":"+strconv.Itoa(cfg.Port))
	if err != nil {
		return fmt.Errorf("listen on port %d: %w", cfg.Port, err)
	}
	// The internal operations of the sync server and the compile worker listen apart
	// (docs/sync.md, docs/compile.md); without either token there is nothing to serve there.
	if cfg.SyncServiceToken == "" {
		logger.Warn("SYNC_SERVICE_TOKEN is not set: real-time editing is off")
	}
	if cfg.CompileServiceToken == "" {
		logger.Warn("COMPILE_SERVICE_TOKEN is not set: compiles are refused as unavailable")
	}
	if cfg.SyncServiceToken == "" && cfg.CompileServiceToken == "" {
		return httpserver.Serve(ctx, ln, publicOnly(handler), logger, realtime.hub.Shutdown)
	}
	internalLn, err := lc.Listen(ctx, "tcp", cfg.InternalAPIAddr)
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("listen on %s: %w", cfg.InternalAPIAddr, err)
	}
	// Either server stopping on an error stops the other, so the API never runs half-served.
	srvCtx, stopServers := context.WithCancel(ctx)
	defer stopServers()
	internalErr := make(chan error, 1)
	go func() {
		err := httpserver.Serve(srvCtx, internalLn, internalOnly(handler), logger.With(slog.String("listener", "internal")))
		stopServers()
		internalErr <- err
	}()
	err = httpserver.Serve(srvCtx, ln, publicOnly(handler), logger, realtime.hub.Shutdown)
	stopServers()
	return errors.Join(err, <-internalErr)
}

// serviceAndSessionAuth checks the sync server's and the compile worker's tokens on the
// operations the contract gives each, then the session on the rest
// (httpx.RequireServiceTokens, httpx.RequireAuth).
func serviceAndSessionAuth(syncToken, compileToken []byte, requireAuth func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	service := httpx.RequireServiceTokens(
		httpx.ServiceScheme{Scopes: gen.SyncTokenScopes, Token: syncToken},
		httpx.ServiceScheme{Scopes: gen.CompileTokenScopes, Token: compileToken},
	)
	return func(next http.Handler) http.Handler { return service(requireAuth(next)) }
}

// newMailer sends through the SMTP server the settings name: Mailpit locally, a provider in
// production (FR-17.1).
func newMailer(cfg config.Config) *smtp.Mailer {
	return smtp.New(smtp.Options{
		Host: cfg.SMTPHost, Port: cfg.SMTPPort, From: cfg.MailFrom, TLS: smtp.TLSMode(cfg.SMTPTLS),
		Username: cfg.SMTPUsername, Password: cfg.SMTPPassword,
	})
}

// authConfig holds the auth settings that come from the environment: the sign-up domain
// checks (FR-17.2), the test domains (FR-17.9, none in production) and the age at which an
// unverified account is deleted (FR-17.4).
func authConfig(cfg config.Config, logger *slog.Logger) authusecase.Config {
	return authusecase.Config{
		AppBaseURL:           cfg.AppBaseURL,
		EmailDomains:         emaildomain.New(logger),
		TestEmailDomains:     cfg.TestEmailDomains,
		UnverifiedAccountAge: time.Duration(cfg.UnverifiedAccountDays) * 24 * time.Hour,
	}
}

// warnIgnoredSettings logs the settings production ignores (FR-17.9).
func warnIgnoredSettings(cfg config.Config, logger *slog.Logger) {
	if cfg.TestEmailDomainsIgnored {
		logger.Warn("TEST_EMAIL_DOMAINS is set but ignored in production: every address gets the domain checks and the purge")
	}
}

// runPurgeOnce runs one pass of the purge of unverified accounts (FR-17.4) with the API's
// settings, logs what it deleted and returns. `make purge-unverified` runs it, so the job
// can be tried without waiting for the hourly loop.
func runPurgeOnce(ctx context.Context, getenv func(string) string, logOut io.Writer) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	logger := logging.New(logOut, cfg.LogLevel)
	warnIgnoredSettings(cfg, logger)
	pool, err := postgres.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	rdb, err := redis.NewClient(cfg.RedisURL, logger)
	if err != nil {
		return err
	}
	defer func() { _ = rdb.Close() }()
	attempts := authredis.New(rdb)
	defer func() { _ = attempts.Close() }()

	auth := authusecase.New(authpg.NewStore(pool), argon2.New(argon2.DefaultParams), newMailer(cfg),
		accesstoken.New(cfg.JWTSecret, accessTTL), attempts, authConfig(cfg, logger), time.Now, logger)
	n, err := auth.PurgeUnverified(ctx)
	if err != nil {
		return err
	}
	logger.Info("purge of unverified accounts finished", slog.Int("deleted", n),
		slog.Int("unverified_account_days", cfg.UnverifiedAccountDays), slog.Any("kept_test_domains", cfg.TestEmailDomains))
	return nil
}
