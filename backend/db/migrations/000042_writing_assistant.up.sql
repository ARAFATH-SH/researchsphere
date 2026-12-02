-- Writing assistant (AI-7.1, AI-7.2, AI-8.1 to AI-8.6, NFR-9.2; slice 26, chunk 26.1).
-- docs/decisions.md 2026-12-01 (writing assistant).
--
-- users.ai_consent_at and assistant_requests exist since 000001 and no code wrote them
-- before this slice.

-- ---------------------------------------------------------------------------
-- users: the notice the user accepted (AI-8.3). ai_consent_version is a hash of the exact
-- notice text the user agreed to (it names the provider and the daily limit), so any change
-- of wording, provider or limit asks again; ai_consent_provider records who it named.
-- A consent time without a notice (left by this migration's down, which keeps the column
-- of 000001) cannot say what was agreed to, so it does not count: cleared, asked again.
-- ---------------------------------------------------------------------------
UPDATE users SET ai_consent_at = NULL WHERE ai_consent_at IS NOT NULL;

ALTER TABLE users
    ADD COLUMN ai_consent_version text CONSTRAINT users_ai_consent_version CHECK (ai_consent_version ~ '^[0-9a-f]{32}$'),
    ADD COLUMN ai_consent_provider text CONSTRAINT users_ai_consent_provider CHECK (length(ai_consent_provider) BETWEEN 1 AND 100),
    ADD CONSTRAINT users_ai_consent_complete CHECK (
        (ai_consent_at IS NULL) = (ai_consent_version IS NULL)
        AND (ai_consent_at IS NULL) = (ai_consent_provider IS NULL));

-- ---------------------------------------------------------------------------
-- assistant_requests: the log (AI-8.6) and the daily limit (AI-8.5). It holds no text of
-- the request or of the answer, on purpose: there is no column for it.
-- A request is `pending` while the model works, `succeeded` when it answered and `failed`
-- when it did not; failed requests do not count against the limit.
-- ---------------------------------------------------------------------------
ALTER TABLE assistant_requests
    DROP COLUMN accepted,
    ALTER COLUMN id SET DEFAULT uuid_v7(),
    ADD COLUMN status text NOT NULL DEFAULT 'pending' CONSTRAINT assistant_requests_status CHECK (status IN ('pending', 'succeeded', 'failed')),
    ADD COLUMN provider text NOT NULL DEFAULT '' CONSTRAINT assistant_requests_provider CHECK (length(provider) BETWEEN 1 AND 100),
    ADD COLUMN model text NOT NULL DEFAULT '' CONSTRAINT assistant_requests_model CHECK (length(model) BETWEEN 1 AND 200),
    ADD COLUMN latency_ms integer CONSTRAINT assistant_requests_latency CHECK (latency_ms >= 0),
    ADD COLUMN finished_at timestamptz,
    ADD COLUMN outcome text CONSTRAINT assistant_requests_outcome CHECK (outcome IN ('accepted', 'edited', 'rejected')),
    ADD COLUMN outcome_at timestamptz,
    ADD CONSTRAINT assistant_requests_finished CHECK ((status = 'pending') = (finished_at IS NULL)),
    ADD CONSTRAINT assistant_requests_latency_status CHECK (latency_ms IS NULL OR status <> 'pending'),
    ADD CONSTRAINT assistant_requests_outcome_status CHECK (outcome IS NULL OR status = 'succeeded'),
    ADD CONSTRAINT assistant_requests_outcome_at CHECK ((outcome IS NULL) = (outcome_at IS NULL));

ALTER TABLE assistant_requests ALTER COLUMN provider DROP DEFAULT, ALTER COLUMN model DROP DEFAULT;

-- ---------------------------------------------------------------------------
-- compile_jobs: the lines around the first error (AI-7.2).
-- source_texts holds the text files a running compile read (gzip of a JSON object, path to
-- text), so its finish can keep the 20 lines around the first error as they were compiled;
-- it is cleared when the job ends. error_context is those lines:
-- {file, line, startLine, lines[]}.
-- ---------------------------------------------------------------------------
ALTER TABLE compile_jobs
    ADD COLUMN source_texts bytea CONSTRAINT compile_jobs_source_texts CHECK (
        source_texts IS NULL OR (status = 'running' AND octet_length(source_texts) <= 8388608)),
    ADD COLUMN error_context jsonb CONSTRAINT compile_jobs_error_context CHECK (
        error_context IS NULL OR (jsonb_typeof(error_context) = 'object' AND octet_length(error_context::text) <= 32768));
