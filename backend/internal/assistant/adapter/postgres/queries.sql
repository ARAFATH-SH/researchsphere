-- Writing assistant (AI-7, AI-8; slice 26, migration 000042). No query reads or writes the
-- text of a request or of an answer: the tables have no column for it (AI-8.6).

-- name: AssistantConsent :one
SELECT ai_consent_at, ai_consent_version, ai_consent_provider FROM users WHERE id = @user_id;

-- name: AcceptAssistantConsent :exec
UPDATE users
SET ai_consent_at = now(), ai_consent_version = @version, ai_consent_provider = @provider, updated_at = now()
WHERE id = @user_id;

-- name: WithdrawAssistantConsent :exec
UPDATE users
SET ai_consent_at = NULL, ai_consent_version = NULL, ai_consent_provider = NULL, updated_at = now()
WHERE id = @user_id AND ai_consent_at IS NOT NULL;

-- name: LockAssistantUser :exec
-- Serialises one user's reservations so two requests never both take the last one.
SELECT pg_advisory_xact_lock(hashtextextended('assistant:' || @user_id::text, 0));

-- name: AssistantRequestsSince :one
-- The requests that count against the daily limit: every one the model did not fail.
SELECT count(*)::int FROM assistant_requests
WHERE user_id = @user_id AND created_at >= @since AND status <> 'failed';

-- name: InsertAssistantRequest :one
INSERT INTO assistant_requests (user_id, project_id, kind, provider, model, created_at)
VALUES (@user_id, @project_id, @kind, @provider, @model, @created_at)
RETURNING id;

-- name: FinishAssistantRequest :exec
UPDATE assistant_requests
SET status = @status, latency_ms = @latency_ms, finished_at = now()
WHERE id = @id AND status = 'pending';

-- name: AssistantRequestForOutcome :one
SELECT status, outcome FROM assistant_requests WHERE id = @id AND user_id = @user_id FOR UPDATE;

-- name: SetAssistantOutcome :exec
UPDATE assistant_requests SET outcome = @outcome, outcome_at = now()
WHERE id = @id AND outcome IS NULL AND status = 'succeeded';
