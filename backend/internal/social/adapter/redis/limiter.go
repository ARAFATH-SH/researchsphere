// Package redis implements the social domain's RequestLimiter with a Redis counter per user
// that expires at the end of its window (FR-7.1, docs/decisions.md).
package redis

import (
	"context"
	"errors"
	"fmt"
	"time"

	goredis "github.com/redis/go-redis/v9"

	platformredis "github.com/ARAFATH-SH/researchsphere/backend/internal/platform/redis"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/social/domain"
)

// keyPrefix is followed by the user ID. User IDs are UUIDs, not personal data.
const keyPrefix = "social:connect:"

// callTimeout bounds each call. A connection request waits at most this long for Redis
// before going on without the limit (fail open, as the login lockout).
const callTimeout = 300 * time.Millisecond

// Limiter counts connection requests, or with Named another feed write, through a client of
// its own.
type Limiter struct {
	client *goredis.Client
	prefix string
}

var _ domain.RequestLimiter = (*Limiter)(nil)

// New returns a Limiter with a client of its own, made from the shared client's address
// and credentials, that gives up after callTimeout (see auth/adapter/redis.New). Close
// the Limiter at shutdown.
func New(shared *goredis.Client) *Limiter {
	opts := *shared.Options()
	opts.ContextTimeoutEnabled = true
	opts.PoolSize = 5
	opts.MaxRetries = -1
	opts.DialTimeout = callTimeout
	opts.ReadTimeout = callTimeout
	opts.WriteTimeout = callTimeout
	platformredis.ApplyDefaults(&opts)
	return &Limiter{client: goredis.NewClient(&opts), prefix: keyPrefix}
}

// Named returns a limiter on the same client that counts under social:<name>:<userId>: the
// feed's posts, edits, comments, reports and searches (docs/decisions.md, 2026-12-02). Close
// only the Limiter New returned.
func (l *Limiter) Named(name string) *Limiter {
	return &Limiter{client: l.client, prefix: "social:" + name + ":"}
}

// Close closes the Limiter's own client.
func (l *Limiter) Close() error { return l.client.Close() }

// Used reads the counter and the time until it expires.
func (l *Limiter) Used(ctx context.Context, userID string) (int, time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	k := l.prefix + userID
	var (
		get  *goredis.StringCmd
		pttl *goredis.DurationCmd
	)
	_, err := l.client.Pipelined(ctx, func(p goredis.Pipeliner) error {
		get = p.Get(ctx, k)
		pttl = p.PTTL(ctx, k)
		return nil
	})
	if err != nil && !errors.Is(err, goredis.Nil) {
		return 0, 0, fmt.Errorf("read %scount: %w", l.prefix, err)
	}
	n, err := get.Int()
	if errors.Is(err, goredis.Nil) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, fmt.Errorf("read %scount: %w", l.prefix, err)
	}
	left := max(pttl.Val(), 0) // -1 (no expiry) or -2 (gone meanwhile) count as none left
	return n, left, nil
}

// Record increments the counter. The first request of a window sets it to expire after
// window; later ones leave the expiry alone (PEXPIRE NX), so the window is fixed.
func (l *Limiter) Record(ctx context.Context, userID string, window time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	k := l.prefix + userID
	_, err := l.client.TxPipelined(ctx, func(p goredis.Pipeliner) error {
		p.Incr(ctx, k)
		p.Do(ctx, "pexpire", k, window.Milliseconds(), "nx")
		return nil
	})
	if err != nil {
		return fmt.Errorf("record %s: %w", l.prefix, err)
	}
	return nil
}

// RecordN adds n to the counter, as Record adds 1: a byte count, such as the bytes of post
// attachments started in a day (FR-8.7).
func (l *Limiter) RecordN(ctx context.Context, userID string, n int64, window time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	k := l.prefix + userID
	_, err := l.client.TxPipelined(ctx, func(p goredis.Pipeliner) error {
		p.IncrBy(ctx, k, n)
		p.Do(ctx, "pexpire", k, window.Milliseconds(), "nx")
		return nil
	})
	if err != nil {
		return fmt.Errorf("record %s: %w", l.prefix, err)
	}
	return nil
}
