package domain

import (
	"context"
	"time"
)

// Store reads and writes accounts. Writes that must happen together go through RunInTx.
type Store interface {
	// RunInTx runs fn in one database transaction. It commits when fn returns nil and
	// rolls back otherwise, returning fn's error.
	RunInTx(ctx context.Context, fn func(tx Tx) error) error
	// FindUserByEmail returns ErrNotFound when no user has the address, ignoring letter case.
	FindUserByEmail(ctx context.Context, email string) (User, error)
	// FindCredentialsByEmail is FindUserByEmail with the password hash.
	FindCredentialsByEmail(ctx context.Context, email string) (Credentials, error)
	// FindUserByID returns ErrNotFound when no user has the ID.
	FindUserByID(ctx context.Context, id string) (User, error)
	// ListUsers returns at most limit users after skipping offset, newest first, with
	// CreatedAt filled (FR-15.3).
	ListUsers(ctx context.Context, f UserFilter, limit, offset int) ([]User, error)
	// CountUsers returns how many users the filter matches.
	CountUsers(ctx context.Context, f UserFilter) (int, error)
	// FindCredentialsByID is FindUserByID with the password hash.
	FindCredentialsByID(ctx context.Context, id string) (Credentials, error)
	CreateSession(ctx context.Context, s NewSession) error
	// ClearExpiredSuspension clears the user's suspension when it has an end time that is not
	// after now, and changes nothing otherwise (FR-15.7).
	ClearExpiredSuspension(ctx context.Context, userID string, now time.Time) error
	// LockUser locks the user's row until the transaction the context carries ends, so a
	// moderation action and the checks of a send run one after the other. It returns
	// ErrNotFound when no user has the ID, or the ID is not a UUID.
	LockUser(ctx context.Context, userID string) (User, error)
	// Suspend suspends the user from at, until until or for good when until is nil, and ends
	// every session of the user, in the transaction the context carries (FR-15.7).
	Suspend(ctx context.Context, userID string, at time.Time, until *time.Time, reason string) error
	// Restore ends the user's suspension, in the transaction the context carries (FR-15.3).
	Restore(ctx context.Context, userID string) error
	// ListEndedSuspensions returns the IDs of at most limit users whose timed suspension ended
	// at or before now but is not cleared yet, the longest ended first.
	ListEndedSuspensions(ctx context.Context, now time.Time, limit int) ([]string, error)
	// ListUnverifiedBefore returns the IDs of at most limit accounts whose email address is
	// still unverified and that signed up before cutoff, oldest first, leaving out the
	// addresses at skipDomains (FR-17.4, FR-17.9).
	ListUnverifiedBefore(ctx context.Context, cutoff time.Time, skipDomains []string, limit int) ([]string, error)
	// RevokeSessionByToken ends the session whose current refresh token has this hash and
	// returns it. It returns ErrNotFound, and changes nothing, when there is no such
	// session or it has already ended.
	RevokeSessionByToken(ctx context.Context, hash string, at time.Time) (Session, error)
}

// Tx is the set of writes available inside a transaction.
type Tx interface {
	// CreateUser returns the new user's ID, or ErrEmailTaken when the address is
	// already registered, ignoring letter case.
	CreateUser(ctx context.Context, u NewUser) (string, error)
	CreateProfile(ctx context.Context, userID, fullName string) error
	CreateToken(ctx context.Context, t NewToken) error
	// DeleteUnusedTokens removes the user's tokens for purpose that have not been used.
	DeleteUnusedTokens(ctx context.Context, userID string, purpose TokenPurpose) error
	// FindTokenForUpdate locks the token with this hash until the transaction ends, and
	// fills its UserSuspendedAt. It returns ErrNotFound when there is none.
	FindTokenForUpdate(ctx context.Context, hash string, purpose TokenPurpose) (Token, error)
	MarkTokenUsed(ctx context.Context, tokenID string, at time.Time) error
	// MarkEmailVerified sets the verified time unless it is already set.
	MarkEmailVerified(ctx context.Context, userID string, at time.Time) error
	// FindSessionForUpdate locks the session whose current refresh token has this hash
	// until the transaction ends, and fills its UserSuspendedAt. It returns ErrNotFound
	// when there is none.
	FindSessionForUpdate(ctx context.Context, hash string) (Session, error)
	// FindSessionByRetiredTokenForUpdate locks the session that once had a refresh token
	// with this hash and has since replaced it. It returns ErrNotFound when there is none.
	FindSessionByRetiredTokenForUpdate(ctx context.Context, hash string) (Session, error)
	// RotateSession gives the session a new refresh token hash and records oldHash as
	// retired at at.
	RotateSession(ctx context.Context, sessionID, oldHash, newHash string, at time.Time) error
	// RevokeSession ends the session at at, unless it has already ended.
	RevokeSession(ctx context.Context, sessionID string, at time.Time) error
	// UpdatePasswordHash replaces the user's stored password hash.
	UpdatePasswordHash(ctx context.Context, userID, hash string) error
	// ClearExpiredSuspension is Store.ClearExpiredSuspension inside this transaction.
	ClearExpiredSuspension(ctx context.Context, userID string, now time.Time) error
	// RevokeUserSessions ends every session of the user that has not ended yet (FR-2.5).
	RevokeUserSessions(ctx context.Context, userID string, at time.Time) error
	// RevokeOtherUserSessions is RevokeUserSessions except for the session with
	// keepSessionID, which stays as it is (FR-2.5 after a password change).
	RevokeOtherUserSessions(ctx context.Context, userID, keepSessionID string, at time.Time) error
	// LockOwnedProjects locks the projects the user owns until the transaction ends, so
	// nobody can join them meanwhile (FR-2.9).
	LockOwnedProjects(ctx context.Context, userID string) error
	// FindSharedOwnedProjects returns the projects the user owns that have other members,
	// ordered by title (FR-2.9).
	FindSharedOwnedProjects(ctx context.Context, userID string) ([]ProjectRef, error)
	// DeleteSoloProjects deletes the projects where the user is the only member and
	// returns how many it deleted.
	DeleteSoloProjects(ctx context.Context, userID string) (int64, error)
	// DeleteUserPublications removes the user's links to publications, then deletes those
	// publications that no author links to any more, and returns how many it deleted. A
	// publication another user is linked to stays.
	DeleteUserPublications(ctx context.Context, userID string) (int64, error)
	// LockUnverifiedBefore locks the user until the transaction ends and reports whether
	// the address is still unverified and the account signed up before cutoff, so a user who
	// verifies while the purge runs is kept (FR-17.4). A missing user reports false.
	LockUnverifiedBefore(ctx context.Context, userID string, cutoff time.Time) (bool, error)
	// DeleteUser deletes the user; the database deletes the rows that belong to the user
	// with it (FR-2.8). It returns ErrNotFound when there is no such user.
	DeleteUser(ctx context.Context, userID string) error
}

// PasswordHasher turns a password into a salted hash (NFR-5) and checks a password
// against one.
type PasswordHasher interface {
	Hash(password string) (string, error)
	// Verify reports whether password matches encoded, a hash made by Hash.
	Verify(password, encoded string) (bool, error)
}

// AccessTokenSigner issues the short-lived access token given at login (FR-2.1).
type AccessTokenSigner interface {
	// Sign returns a token for userID with the platform role and whether the email
	// address is verified (FR-17.3), issued at now, and the time it expires.
	Sign(userID, role string, verified bool, now time.Time) (string, time.Time, error)
}

// LoginAttempts counts failed logins per account and holds account locks (FR-2.7). key
// names the account; the usecase passes the normalized email address, which may belong
// to no account.
type LoginAttempts interface {
	// RecordFailure adds a failed login and returns how many the current window holds.
	// A window starts at the first failure and lasts window; the first failure after it
	// starts a new one.
	RecordFailure(ctx context.Context, key string, window time.Duration) (int, error)
	// Reset forgets the account's failed logins.
	Reset(ctx context.Context, key string) error
	// Lock refuses logins for the account until until.
	Lock(ctx context.Context, key string, until time.Time) error
	// LockedUntil returns when the account's lock ends, or the zero time when it has none.
	LockedUntil(ctx context.Context, key string) (time.Time, error)
}

// Mailer sends email.
type Mailer interface {
	SendVerification(ctx context.Context, msg VerificationEmail) error
	SendPasswordReset(ctx context.Context, msg PasswordResetEmail) error
}

// EmailDomainChecker decides whether an email domain may be used to sign up (FR-17.2): it
// must not be a known disposable domain, and it must be able to receive email.
type EmailDomainChecker interface {
	// AllowsEmailDomain reports false only when the domain is disposable or definitely
	// cannot receive email. A lookup that fails or times out allows it (and is logged).
	AllowsEmailDomain(ctx context.Context, domain string) bool
}

// RestrictionLookup says when a user's messaging restriction ends. The moderation module owns
// restrictions; cmd/api implements this with its usecase.
type RestrictionLookup interface {
	// MessagingRestrictedUntil returns nil when the user has no active restriction.
	MessagingRestrictedUntil(ctx context.Context, userID string) (*time.Time, error)
}

// SessionListener hears when a user's sessions end, after the commit. It cannot fail the change.
// Access tokens name no session, so it hears only the user: every socket of that user closes,
// and those of the sessions that remain refresh and reconnect (docs/decisions.md).
type SessionListener interface {
	SessionsEnded(ctx context.Context, userID string)
}
