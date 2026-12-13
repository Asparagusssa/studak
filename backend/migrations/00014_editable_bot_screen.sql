-- +goose Up
CREATE TABLE bot_screens (
 channel VARCHAR(16) NOT NULL,
 external_id BIGINT NOT NULL CHECK(external_id > 0),
 reference TEXT NOT NULL,
 PRIMARY KEY(channel,external_id)
);

-- +goose Down
DROP TABLE bot_screens;
