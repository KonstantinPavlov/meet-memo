CREATE SCHEMA IF NOT EXISTS meet_memo;

CREATE TABLE IF NOT EXISTS meet_memo.users (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    source       TEXT NOT NULL CHECK (source IN ('cli', 'vk', 'tg')),
    external_id  TEXT NOT NULL,
    display_name TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT users_source_external_id_key UNIQUE (source, external_id)
);

CREATE TABLE IF NOT EXISTS meet_memo.meetings (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id   uuid NOT NULL REFERENCES meet_memo.users (id) ON DELETE CASCADE,
    title      text NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS meetings_owner_created_idx ON meet_memo.meetings (owner_id, created_at DESC);

CREATE TABLE IF NOT EXISTS meet_memo.meeting_files (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    meeting_id        uuid NOT NULL REFERENCES meet_memo.meetings(id) ON DELETE CASCADE,
    position          integer NOT NULL,
    original_filename text NOT NULL,
    content_type      text NOT NULL,
    size_bytes        bigint NOT NULL,
    checksum_sha256   text NOT NULL,
    storage_key       text NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT meeting_files_meeting_position_key UNIQUE (meeting_id, position),
    CONSTRAINT meeting_files_meeting_checksum_key UNIQUE (meeting_id, checksum_sha256)
);

CREATE TABLE IF NOT EXISTS meet_memo.processing_jobs (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    meeting_id        uuid NOT NULL REFERENCES meet_memo.meetings(id) ON DELETE CASCADE,
    status            text NOT NULL CHECK (status IN ('created', 'processing', 'transcribed', 'summarized', 'completed', 'failed')),
    stage             text NOT NULL CHECK (stage IN ('transcribe', 'summarize', 'close')),
    attempts          integer NOT NULL DEFAULT 0,
    max_attempts      integer NOT NULL DEFAULT 3,
    locked_by         text,
    locked_until      TIMESTAMPTZ,
    last_error_code   text,
    last_error_text   text,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    status_changed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at      TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS processing_jobs_ready_idx ON meet_memo.processing_jobs (created_at) WHERE status IN ('created', 'transcribed', 'summarized');
CREATE INDEX IF NOT EXISTS processing_jobs_lease_idx ON meet_memo.processing_jobs (locked_until) WHERE status = 'processing';
CREATE INDEX IF NOT EXISTS processing_jobs_status_idx ON meet_memo.processing_jobs (status);

CREATE TABLE IF NOT EXISTS meet_memo.job_events (
    id          bigserial PRIMARY KEY,
    job_id      uuid NOT NULL REFERENCES meet_memo.processing_jobs(id) ON DELETE CASCADE,
    from_status text,
    to_status   text NOT NULL,
    reason      text,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS job_events_job_created_idx ON meet_memo.job_events (job_id, created_at);

CREATE TABLE IF NOT EXISTS meet_memo.transcriptions (
    file_id        uuid NOT NULL REFERENCES meet_memo.meeting_files(id) ON DELETE CASCADE,
    meeting_id     uuid NOT NULL REFERENCES meet_memo.meetings(id) ON DELETE CASCADE,
    position       integer NOT NULL,
    text           text NOT NULL,
    language       text,
    provider       text NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    search_vector  tsvector GENERATED ALWAYS AS (to_tsvector('russian', text)) STORED
);

CREATE INDEX IF NOT EXISTS transcriptions_meeting_position_idx ON meet_memo.transcriptions (meeting_id, position);
CREATE INDEX IF NOT EXISTS transcriptions_search_idx ON meet_memo.transcriptions USING gin (search_vector);

CREATE TABLE IF NOT EXISTS meet_memo.summaries (
    meeting_id     uuid NOT NULL REFERENCES meet_memo.meetings(id) ON DELETE CASCADE,
    text           text NOT NULL,
    provider       text NOT NULL,
    model          text,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    search_vector  tsvector GENERATED ALWAYS AS (to_tsvector('russian', text)) STORED
);

CREATE INDEX IF NOT EXISTS summaries_search_idx ON meet_memo.summaries USING gin (search_vector);

CREATE TABLE IF NOT EXISTS meet_memo.chat_messages (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     uuid NOT NULL REFERENCES meet_memo.users (id) ON DELETE CASCADE,
    meeting_id  uuid NOT NULL REFERENCES meet_memo.meetings(id) ON DELETE CASCADE,
    role        text NOT NULL CHECK (role IN ('user', 'assistant')),
    content     text NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS chat_messages_user_meeting_created_idx ON meet_memo.chat_messages (user_id, meeting_id, created_at);