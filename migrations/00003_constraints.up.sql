ALTER TABLE meet_memo.meeting_files
    ADD CONSTRAINT meeting_files_id_meeting_id_key UNIQUE (id, meeting_id);

ALTER TABLE meet_memo.meeting_files
    ADD CONSTRAINT meeting_files_position_check CHECK (position >= 0);

ALTER TABLE meet_memo.meeting_files
    ADD CONSTRAINT meeting_files_size_bytes_check CHECK (size_bytes > 0);

ALTER TABLE meet_memo.transcriptions
    DROP CONSTRAINT transcriptions_file_id_fkey;

ALTER TABLE meet_memo.transcriptions
    ADD CONSTRAINT transcriptions_file_id_meeting_id_fkey
        FOREIGN KEY (file_id, meeting_id) REFERENCES meet_memo.meeting_files (id, meeting_id) ON DELETE CASCADE;
