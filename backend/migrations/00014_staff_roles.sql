-- +goose Up
CREATE TABLE staff_policy_locks (id BIGINT PRIMARY KEY CHECK (id = 1));
INSERT INTO staff_policy_locks (id) VALUES (1);
CREATE TABLE staff_grants (
 channel VARCHAR(16) NOT NULL CHECK (channel IN ('telegram','max')),
 external_id BIGINT NOT NULL CHECK (external_id > 0),
 role VARCHAR(16) NOT NULL CHECK (role IN ('','owner','admin','moderator')),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
 PRIMARY KEY (channel, external_id)
);
CREATE TABLE staff_audits (
 id BIGSERIAL PRIMARY KEY,
 actor_channel VARCHAR(16) NOT NULL CHECK (actor_channel IN ('telegram','max')),
 actor_external_id BIGINT NOT NULL CHECK (actor_external_id > 0),
 target_channel VARCHAR(16) NOT NULL CHECK (target_channel IN ('telegram','max')),
 target_external_id BIGINT NOT NULL CHECK (target_external_id > 0),
 previous_role VARCHAR(16) NOT NULL,
 new_role VARCHAR(16) NOT NULL,
 created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX staff_audits_created_at_idx ON staff_audits (created_at DESC, id DESC);

-- +goose Down
DROP TABLE staff_audits;
DROP TABLE staff_grants;
DROP TABLE staff_policy_locks;
