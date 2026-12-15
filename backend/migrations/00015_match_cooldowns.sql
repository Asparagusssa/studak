-- +goose Up
CREATE TABLE match_cooldowns (
    first_user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    second_user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (first_user_id, second_user_id),
    CONSTRAINT chk_match_cooldowns_pair CHECK (first_user_id < second_user_id)
);
CREATE INDEX idx_match_cooldowns_second_user_id ON match_cooldowns (second_user_id);
CREATE INDEX idx_match_cooldowns_expires_at ON match_cooldowns (expires_at);

-- +goose Down
DROP TABLE match_cooldowns;
