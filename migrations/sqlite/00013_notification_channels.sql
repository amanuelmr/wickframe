-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- settings is JSON; secrets is sealed JSON, or '' for none.
CREATE TABLE notification_channels (
    id         BLOB    PRIMARY KEY CHECK (length(id) = 16),
    owner_id   BLOB    NOT NULL CHECK (length(owner_id) = 16),
    kind       TEXT    NOT NULL CHECK (kind IN ('webhook', 'email', 'telegram', 'discord', 'ntfy')),
    name       TEXT    NOT NULL,
    settings   TEXT    NOT NULL,
    secrets    TEXT    NOT NULL,
    enabled    INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    problem    TEXT    NOT NULL,
    version    INTEGER NOT NULL CHECK (version > 0),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

CREATE INDEX notification_channels_owner ON notification_channels (owner_id, id);

CREATE TABLE alert_channels (
    alert_id   BLOB NOT NULL REFERENCES alerts (id) ON DELETE CASCADE,
    channel_id BLOB NOT NULL REFERENCES notification_channels (id) ON DELETE CASCADE,
    PRIMARY KEY (alert_id, channel_id)
) STRICT;

CREATE TABLE notification_attempts (
    id          BLOB    PRIMARY KEY CHECK (length(id) = 16),
    outbox_id   BLOB    NOT NULL REFERENCES notification_outbox (id) ON DELETE CASCADE,
    at          INTEGER NOT NULL,
    duration_ms INTEGER NOT NULL,
    result      TEXT    NOT NULL CHECK (result IN ('ok', 'retry', 'failed')),
    http_status INTEGER,
    error       TEXT
) STRICT;

CREATE INDEX notification_attempts_outbox ON notification_attempts (outbox_id, id);

ALTER TABLE alerts ADD COLUMN message TEXT NOT NULL DEFAULT '';
