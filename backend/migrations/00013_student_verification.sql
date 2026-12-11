-- +goose Up
ALTER TABLE users ADD COLUMN verified_at TIMESTAMPTZ;
ALTER TABLE users ADD COLUMN verified_university_id BIGINT;
ALTER TABLE users ADD COLUMN search_pool VARCHAR(16) NOT NULL DEFAULT 'all'
 CONSTRAINT chk_users_search_pool CHECK (search_pool IN ('all','verified'));
ALTER TABLE bot_sessions ADD COLUMN verification_photo_token TEXT NOT NULL DEFAULT '';
ALTER TABLE bot_sessions ADD COLUMN verification_university_id BIGINT;
ALTER TABLE bot_sessions ADD COLUMN verification_token VARCHAR(32) NOT NULL DEFAULT '';
CREATE TABLE student_verification_requests (
 id BIGSERIAL PRIMARY KEY,
 user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 university_id BIGINT NOT NULL,
 channel VARCHAR(16) NOT NULL CONSTRAINT chk_verification_channel CHECK (channel IN ('max','telegram')),
 proof_token TEXT NOT NULL DEFAULT '',
 status VARCHAR(16) NOT NULL DEFAULT 'pending' CONSTRAINT chk_verification_status CHECK (status IN ('pending','approved','rejected','cancelled')),
 reason VARCHAR(300) NOT NULL DEFAULT '',
 reviewer_channel VARCHAR(16) NOT NULL DEFAULT '',
 reviewer_external_id BIGINT NOT NULL DEFAULT 0,
 reviewed_at TIMESTAMPTZ,
 created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX idx_verification_one_pending ON student_verification_requests(user_id) WHERE status = 'pending';
CREATE INDEX idx_verification_queue ON student_verification_requests(status,created_at,id);
CREATE INDEX idx_verification_user ON student_verification_requests(user_id,id DESC);

-- +goose Down
DROP TABLE student_verification_requests;
ALTER TABLE bot_sessions DROP COLUMN verification_token;
ALTER TABLE bot_sessions DROP COLUMN verification_university_id;
ALTER TABLE bot_sessions DROP COLUMN verification_photo_token;
ALTER TABLE users DROP COLUMN search_pool;
ALTER TABLE users DROP COLUMN verified_university_id;
ALTER TABLE users DROP COLUMN verified_at;
