ALTER TABLE compile_jobs
    DROP COLUMN IF EXISTS error_context,
    DROP COLUMN IF EXISTS source_texts;

ALTER TABLE assistant_requests
    DROP CONSTRAINT IF EXISTS assistant_requests_outcome_at,
    DROP CONSTRAINT IF EXISTS assistant_requests_outcome_status,
    DROP CONSTRAINT IF EXISTS assistant_requests_latency_status,
    DROP CONSTRAINT IF EXISTS assistant_requests_finished,
    DROP COLUMN IF EXISTS outcome_at,
    DROP COLUMN IF EXISTS outcome,
    DROP COLUMN IF EXISTS finished_at,
    DROP COLUMN IF EXISTS latency_ms,
    DROP COLUMN IF EXISTS model,
    DROP COLUMN IF EXISTS provider,
    DROP COLUMN IF EXISTS status,
    ALTER COLUMN id SET DEFAULT gen_random_uuid(),
    ADD COLUMN accepted boolean;

ALTER TABLE users
    DROP CONSTRAINT IF EXISTS users_ai_consent_complete,
    DROP COLUMN IF EXISTS ai_consent_provider,
    DROP COLUMN IF EXISTS ai_consent_version;
