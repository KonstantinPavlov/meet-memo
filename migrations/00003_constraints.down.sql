ALTER TABLE meet_memo.transcriptions
    DROP CONSTRAINT transcriptions_file_id_meeting_id_fkey;

ALTER TABLE meet_memo.transcriptions
    ADD CONSTRAINT transcriptions_file_id_fkey;
        FOREIGN KEY (file_id) REFERENCES meet_memo.meeting_files (id) ON DELETE CASCADE;

ALTER TABLE meet_memo.meeting_files
    DROP CONSTRAINT meeting_files_size_bytes_check;

ALTER TABLE meet_memo.meeting_files
    DROP CONSTRAINT meeting_files_position_check;

ALTER TABLE meet_memo.meeting_files
    DROP CONSTRAINT meeting_files_id_meeting_id_key;
