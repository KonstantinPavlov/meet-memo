ALTER TABLE meet_memo.processing_jobs
    ADD CONSTRAINT processing_jobs_meeting_id_key UNIQUE (meeting_id);

ALTER TABLE meet_memo.transcriptions
    ADD CONSTRAINT transcriptions_pkey PRIMARY KEY (file_id);

ALTER TABLE meet_memo.summaries
    ADD CONSTRAINT summaries_pkey PRIMARY KEY (meeting_id);

ALTER TABLE meet_memo.chat_messages
    ALTER COLUMN meeting_id DROP NOT NULL;
