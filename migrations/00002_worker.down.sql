ALTER TABLE meet_memo.chat_messages
    ALTER COLUMN meeting_id SET NOT NULL;

ALTER TABLE meet_memo.summaries
    DROP CONSTRAINT summaries_pkey;

ALTER TABLE meet_memo.transcriptions
    DROP CONSTRAINT transcriptions_pkey;

ALTER TABLE meet_memo.processing_jobs
    DROP CONSTRAINT processing_jobs_meeting_id_key;