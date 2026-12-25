-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- secrets is sealed JSON, or '' for none.
CREATE TABLE notification_channels (
    id         uuid     PRIMARY KEY,
    owner_id   uuid     NOT NULL,
    kind       text     NOT NULL CHECK (kind IN ('webhook', 'email', 'telegram', 'discord', 'ntfy')),
    name       text     NOT NULL,
    settings   jsonb    NOT NULL,
    secrets    text     NOT NULL,
    enabled    boolean  NOT NULL,
    problem    text     NOT NULL,
    version    integer  NOT NULL CHECK (version > 0),
    created_at bigint   NOT NULL,
    updated_at bigint   NOT NULL
);

CREATE INDEX notification_channels_owner ON notification_channels (owner_id, id);

CREATE TABLE alert_channels (
    alert_id   uuid NOT NULL REFERENCES alerts (id) ON DELETE CASCADE,
    channel_id uuid NOT NULL REFERENCES notification_channels (id) ON DELETE CASCADE,
    PRIMARY KEY (alert_id, channel_id)
);

CREATE TABLE notification_attempts (
    id          uuid    PRIMARY KEY,
    outbox_id   uuid    NOT NULL REFERENCES notification_outbox (id) ON DELETE CASCADE,
    at          bigint  NOT NULL,
    duration_ms integer NOT NULL,
    result      text    NOT NULL CHECK (result IN ('ok', 'retry', 'failed')),
    http_status integer,
    error       text
);

CREATE INDEX notification_attempts_outbox ON notification_attempts (outbox_id, id);

ALTER TABLE alerts ADD COLUMN message text NOT NULL DEFAULT '';
