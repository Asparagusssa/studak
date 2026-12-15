-- +goose Up
ALTER TABLE bot_sessions ADD COLUMN feed_peer_id BIGINT REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE bot_sessions ADD COLUMN feed_inbox BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE bot_sessions ADD COLUMN feed_message TEXT NOT NULL DEFAULT '';
ALTER TABLE bot_sessions ADD COLUMN undo_reaction_id BIGINT REFERENCES likes(id) ON DELETE SET NULL;
ALTER TABLE bot_sessions ADD COLUMN undo_token VARCHAR(32) NOT NULL DEFAULT '';
ALTER TABLE bot_sessions ADD COLUMN undo_inbox BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE bot_sessions ADD COLUMN undo_message TEXT NOT NULL DEFAULT '';
ALTER TABLE bot_sessions ADD COLUMN pending_contact VARCHAR(512) NOT NULL DEFAULT '';
ALTER TABLE bot_sessions ADD COLUMN contact_token VARCHAR(32) NOT NULL DEFAULT '';
ALTER TABLE bot_sessions ADD COLUMN report_target_id BIGINT REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE bot_sessions ADD COLUMN report_token VARCHAR(32) NOT NULL DEFAULT '';
ALTER TABLE bot_sessions ADD COLUMN report_reason VARCHAR(32) NOT NULL DEFAULT '';
ALTER TABLE bot_sessions ADD COLUMN report_details VARCHAR(1000) NOT NULL DEFAULT '';
CREATE TABLE reports (
 id BIGSERIAL PRIMARY KEY,
 channel VARCHAR(16) NOT NULL,
 reporter_id BIGINT REFERENCES users(id) ON DELETE SET NULL,
 target_id BIGINT REFERENCES users(id) ON DELETE SET NULL,
 reason VARCHAR(32) NOT NULL,
 details VARCHAR(1000) NOT NULL DEFAULT '',
 status VARCHAR(16) NOT NULL DEFAULT 'open',
 created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX idx_reports_open_pair ON reports(reporter_id,target_id) WHERE status = 'open';
CREATE INDEX idx_reports_queue ON reports(channel,status,id);

-- +goose Down
DROP TABLE reports;
ALTER TABLE bot_sessions DROP COLUMN report_details;
ALTER TABLE bot_sessions DROP COLUMN report_reason;
ALTER TABLE bot_sessions DROP COLUMN report_token;
ALTER TABLE bot_sessions DROP COLUMN report_target_id;
ALTER TABLE bot_sessions DROP COLUMN contact_token;
ALTER TABLE bot_sessions DROP COLUMN pending_contact;
ALTER TABLE bot_sessions DROP COLUMN undo_message;
ALTER TABLE bot_sessions DROP COLUMN undo_inbox;
ALTER TABLE bot_sessions DROP COLUMN undo_token;
ALTER TABLE bot_sessions DROP COLUMN undo_reaction_id;
ALTER TABLE bot_sessions DROP COLUMN feed_message;
ALTER TABLE bot_sessions DROP COLUMN feed_inbox;
ALTER TABLE bot_sessions DROP COLUMN feed_peer_id;
