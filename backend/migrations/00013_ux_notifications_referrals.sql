-- +goose Up
ALTER TABLE bot_sessions ADD COLUMN draft_photo TEXT NOT NULL DEFAULT '';
ALTER TABLE bot_sessions ADD COLUMN preview_token VARCHAR(32) NOT NULL DEFAULT '';
ALTER TABLE bot_sessions ADD COLUMN referred_by_id BIGINT REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE users ADD COLUMN invite_code VARCHAR(32) NOT NULL DEFAULT '';
CREATE UNIQUE INDEX idx_users_invite_code ON users(invite_code) WHERE invite_code <> '';
CREATE TABLE referrals(
 id BIGSERIAL PRIMARY KEY,
 channel VARCHAR(16) NOT NULL,
 external_id BIGINT NOT NULL,
 referrer_id BIGINT REFERENCES users(id) ON DELETE SET NULL,
 invitee_id BIGINT REFERENCES users(id) ON DELETE SET NULL,
 created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
 UNIQUE(channel,external_id)
);
CREATE INDEX idx_referrals_referrer ON referrals(referrer_id);
CREATE TABLE notifications(
 id BIGSERIAL PRIMARY KEY,
 key VARCHAR(128) UNIQUE NOT NULL,
 channel VARCHAR(16) NOT NULL,
 kind VARCHAR(16) NOT NULL,
 recipient_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 peer_id BIGINT REFERENCES users(id) ON DELETE CASCADE,
 reaction_id BIGINT REFERENCES likes(id) ON DELETE CASCADE,
 data TEXT NOT NULL DEFAULT '',
 available_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
 lease_until TIMESTAMPTZ,
 lease_token VARCHAR(36) NOT NULL DEFAULT '',
 attempts INTEGER NOT NULL DEFAULT 0,
 dead BOOLEAN NOT NULL DEFAULT FALSE,
 last_error VARCHAR(64) NOT NULL DEFAULT '',
 created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_notifications_ready ON notifications(channel,dead,available_at);
CREATE INDEX idx_notifications_recipient ON notifications(recipient_id);
CREATE INDEX idx_notifications_peer ON notifications(peer_id);
CREATE INDEX idx_notifications_reaction ON notifications(reaction_id);
CREATE INDEX idx_notifications_dead_updated ON notifications(updated_at) WHERE dead = TRUE;
-- Recover only undelivered mutuality notifications from the previous version.
INSERT INTO notifications(key,channel,kind,recipient_id,peer_id,reaction_id)
 SELECT 'match:'||likes.id,
 CASE WHEN users.telegram_id IS NOT NULL AND users.max_id IS NULL THEN 'telegram' ELSE 'max' END,
 'match',likes.from_user_id,likes.to_user_id,likes.id FROM likes JOIN users ON users.id=likes.from_user_id
 WHERE likes.is_mutual AND likes.is_like AND NOT likes.match_notified AND NOT users.banned
 AND ((users.telegram_id IS NOT NULL AND users.max_id IS NULL) OR (users.max_id IS NOT NULL AND users.telegram_id IS NULL));

-- +goose Down
DROP TABLE notifications;
DROP TABLE referrals;
DROP INDEX idx_users_invite_code;
ALTER TABLE users DROP COLUMN invite_code;
ALTER TABLE bot_sessions DROP COLUMN referred_by_id;
ALTER TABLE bot_sessions DROP COLUMN preview_token;
ALTER TABLE bot_sessions DROP COLUMN draft_photo;
