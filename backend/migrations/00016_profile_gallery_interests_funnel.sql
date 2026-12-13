-- +goose Up
ALTER TABLE users ADD COLUMN interests TEXT NOT NULL DEFAULT '[]';
ALTER TABLE users ADD COLUMN goal VARCHAR(24) NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN photos TEXT NOT NULL DEFAULT '[]';
ALTER TABLE bot_sessions ADD COLUMN suggested_name VARCHAR(100) NOT NULL DEFAULT '';
ALTER TABLE bot_sessions ADD COLUMN draft_interests TEXT NOT NULL DEFAULT '[]';
ALTER TABLE bot_sessions ADD COLUMN draft_goal VARCHAR(24) NOT NULL DEFAULT '';
ALTER TABLE bot_sessions ADD COLUMN draft_photos TEXT NOT NULL DEFAULT '[]';
ALTER TABLE bot_sessions ADD COLUMN photo_index INTEGER NOT NULL DEFAULT 0;
ALTER TABLE bot_sessions ADD COLUMN funnel_mask BIGINT NOT NULL DEFAULT 0;
CREATE TABLE registration_counters (
 channel VARCHAR(16) NOT NULL,
 stage VARCHAR(32) NOT NULL,
 count BIGINT NOT NULL DEFAULT 0,
 PRIMARY KEY(channel,stage)
);

-- +goose Down
DROP TABLE registration_counters;
ALTER TABLE bot_sessions DROP COLUMN funnel_mask;
ALTER TABLE bot_sessions DROP COLUMN photo_index;
ALTER TABLE bot_sessions DROP COLUMN draft_photos;
ALTER TABLE bot_sessions DROP COLUMN draft_goal;
ALTER TABLE bot_sessions DROP COLUMN draft_interests;
ALTER TABLE bot_sessions DROP COLUMN suggested_name;
ALTER TABLE users DROP COLUMN photos;
ALTER TABLE users DROP COLUMN goal;
ALTER TABLE users DROP COLUMN interests;
