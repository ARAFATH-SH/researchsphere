package httpx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/logging"
)

// RequestIDHeader carries the request ID back to the client.
const RequestIDHeader = "X-Request-ID"

// RequestID gives every request a new random ID, stores it in the context and sets the
// X-Request-ID response header. An ID sent by the client is ignored, so a client cannot
// write arbitrary text into the logs.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := newID()
		w.Header().Set(RequestIDHeader, id)
		next.ServeHTTP(w, r.WithContext(logging.WithRequestID(r.Context(), id)))
	})
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error since Go 1.24.
	return hex.EncodeToString(b)
}

// AccessLog writes one log line per request with the method, path, status and duration.
// The query string is left out because it may carry tokens. A request that failed (status
// 500, or an error recorded with SetError) gets that one line at ERROR level with the error,
// so a 500 is never logged without its cause, nor twice. Bodies and headers are never logged.
func AccessLog(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w}
			slot := &failure{}
			next.ServeHTTP(rec, r.WithContext(context.WithValue(r.Context(), failureKey{}, slot)))
			status := rec.Status()
			attrs := []slog.Attr{
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", status),
				slog.Float64("duration_ms", float64(time.Since(start).Microseconds())/1000),
			}
			level := slog.LevelInfo
			if status == http.StatusInternalServerError || slot.err != nil {
				level = slog.LevelError
				attrs = append(attrs, slog.String("error", slot.describe()))
				if slot.stack != "" {
					attrs = append(attrs, slog.String("stack", slot.stack))
				}
			}
			logger.LogAttrs(r.Context(), level, "request", attrs...)
		})
	}
}

// failure is the error behind a request's failure, kept for its access log line.
type failure struct {
	err   error
	stack string
}

type failureKey struct{}

// noErrorRecorded stands in for the cause of a 500 that was written without SetError.
const noErrorRecorded = "no error recorded: a 500 was written without one"

func (f *failure) describe() string {
	if f.err == nil {
		return noErrorRecorded
	}
	return SafeError(f.err)
}

// SetError records err as the reason the request failed; AccessLog logs it on the
// request's one line. It reports false outside AccessLog, where the caller must log err
// itself. Only the first error is kept.
func SetError(ctx context.Context, err error) bool {
	f, ok := ctx.Value(failureKey{}).(*failure)
	if !ok {
		return false
	}
	if f.err == nil && err != nil {
		f.err = err
	}
	return true
}

// SafeError is err's text for a log line. A PostgreSQL error's message can quote a value
// that was sent (22P02 "invalid input syntax for type integer: ..."), so it is replaced by its
// SQLSTATE and the names of the constraint, table and column it names; the wrapping text of
// our own code stays.
func SafeError(err error) string {
	text := err.Error()
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return text
	}
	safe := "postgres error SQLSTATE " + pg.Code
	for _, kv := range [][2]string{{"constraint", pg.ConstraintName}, {"table", pg.TableName}, {"column", pg.ColumnName}} {
		if kv[1] != "" {
			safe += " " + kv[0] + " " + kv[1]
		}
	}
	if prefix, ok := strings.CutSuffix(text, pg.Error()); ok {
		return prefix + safe
	}
	return safe
}

// Recover turns a panic into a 500 in the error shape. The panic value and stack go to
// the log only, never to the client.
func Recover(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec := &statusRecorder{ResponseWriter: w}
			defer func() {
				v := recover()
				if v == nil {
					return
				}
				if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(v) // net/http uses this panic to abort a response on purpose.
				}
				stack := string(debug.Stack())
				if f, ok := r.Context().Value(failureKey{}).(*failure); ok && f.err == nil {
					// AccessLog logs it on the request's line.
					f.err, f.stack = fmt.Errorf("panic recovered: %v", v), stack
				} else {
					logger.LogAttrs(r.Context(), slog.LevelError, "panic recovered",
						slog.Any("panic", v),
						slog.String("stack", stack),
					)
				}
				if rec.wroteHeader {
					return // Too late to change the response.
				}
				WriteError(rec, http.StatusInternalServerError, CodeInternal, "An unexpected error occurred.")
			}()
			next.ServeHTTP(rec, r)
		})
	}
}

// statusRecorder remembers the status code written through it.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(status int) {
	if !r.wroteHeader {
		r.status = status
		r.wroteHeader = true
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	return r.ResponseWriter.Write(b)
}

// Status returns the status sent, or 200 if the handler wrote nothing.
func (r *statusRecorder) Status() int {
	if !r.wroteHeader {
		return http.StatusOK
	}
	return r.status
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
