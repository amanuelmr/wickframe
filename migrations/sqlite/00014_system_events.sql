-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Events of the app itself, such as a data source going down, for event
-- webhooks: type names the payload in data, which is JSON.
CREATE TABLE system_events (
    id         BLOB    PRIMARY KEY CHECK (length(id) = 16),
    type       TEXT    NOT NULL,
    data       TEXT    NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;

-- A delivery is of an alert event or of a system event. SQLite cannot drop a
-- NOT NULL, so both tables are rebuilt; renaming each new table to the old
-- name moves the attempts' reference with it, and dropping the old outbox
-- after its attempts cascades to nothing.
CREATE TABLE notification_outbox_new (
    id              BLOB    PRIMARY KEY CHECK (length(id) = 16),
    event_id        BLOB    REFERENCES alert_events (id) ON DELETE CASCADE,
    system_event_id BLOB    REFERENCES system_events (id) ON DELETE CASCADE,
    channel_id      BLOB    CHECK (channel_id IS NULL OR length(channel_id) = 16),
    idempotency_key TEXT    NOT NULL,
    status          TEXT    NOT NULL CHECK (status IN ('pending', 'delivered', 'failed')),
    attempts        INTEGER NOT NULL,
    next_attempt_at INTEGER NOT NULL,
    last_error      TEXT,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    CHECK ((event_id IS NULL) <> (system_event_id IS NULL))
) STRICT;

INSERT INTO notification_outbox_new (id, event_id, channel_id, idempotency_key, status, attempts, next_attempt_at, last_error, created_at, updated_at)
SELECT id, event_id, channel_id, idempotency_key, status, attempts, next_attempt_at, last_error, created_at, updated_at FROM notification_outbox;

CREATE TABLE notification_attempts_new (
    id          BLOB    PRIMARY KEY CHECK (length(id) = 16),
    outbox_id   BLOB    NOT NULL REFERENCES notification_outbox_new (id) ON DELETE CASCADE,
    at          INTEGER NOT NULL,
    duration_ms INTEGER NOT NULL,
    result      TEXT    NOT NULL CHECK (result IN ('ok', 'retry', 'failed')),
    http_status INTEGER,
    error       TEXT
) STRICT;

INSERT INTO notification_attempts_new SELECT id, outbox_id, at, duration_ms, result, http_status, error FROM notification_attempts;

DROP TABLE notification_attempts;
DROP TABLE notification_outbox;
ALTER TABLE notification_outbox_new RENAME TO notification_outbox;
ALTER TABLE notification_attempts_new RENAME TO notification_attempts;

CREATE UNIQUE INDEX notification_outbox_key ON notification_outbox (idempotency_key);
CREATE INDEX notification_outbox_due ON notification_outbox (status, next_attempt_at);
CREATE INDEX notification_attempts_outbox ON notification_attempts (outbox_id, id);
