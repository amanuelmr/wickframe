-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- condition and state are JSON; 0 is never for expires_at.
CREATE TABLE alerts (
    id             BLOB    PRIMARY KEY CHECK (length(id) = 16),
    owner_id       BLOB    NOT NULL CHECK (length(owner_id) = 16),
    name           TEXT    NOT NULL,
    instrument_key TEXT    NOT NULL,
    tf             INTEGER NOT NULL,
    condition      TEXT    NOT NULL,
    policy         TEXT    NOT NULL CHECK (policy IN ('once', 'once_per_bar', 'once_per_bar_close', 'every_time')),
    rearm_ms       INTEGER NOT NULL,
    expires_at     INTEGER NOT NULL,
    enabled        INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    version        INTEGER NOT NULL CHECK (version > 0),
    generation     INTEGER NOT NULL DEFAULT 0,
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL
) STRICT;

CREATE INDEX alerts_owner ON alerts (owner_id, id);
CREATE INDEX alerts_series ON alerts (instrument_key, tf) WHERE enabled = 1;

CREATE TABLE alert_state (
    alert_id   BLOB    PRIMARY KEY REFERENCES alerts (id) ON DELETE CASCADE,
    state      TEXT    NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE alert_events (
    id       BLOB    PRIMARY KEY CHECK (length(id) = 16),
    alert_id BLOB    NOT NULL REFERENCES alerts (id) ON DELETE CASCADE,
    bar_t    INTEGER NOT NULL,
    fired_at INTEGER NOT NULL,
    vals     TEXT    NOT NULL,
    late     INTEGER NOT NULL CHECK (late IN (0, 1))
) STRICT;

CREATE INDEX alert_events_alert ON alert_events (alert_id, id);

-- A row without a channel is the notification in the app itself.
CREATE TABLE notification_outbox (
    id              BLOB    PRIMARY KEY CHECK (length(id) = 16),
    event_id        BLOB    NOT NULL REFERENCES alert_events (id) ON DELETE CASCADE,
    channel_id      BLOB    CHECK (channel_id IS NULL OR length(channel_id) = 16),
    idempotency_key TEXT    NOT NULL,
    status          TEXT    NOT NULL CHECK (status IN ('pending', 'delivered', 'failed')),
    attempts        INTEGER NOT NULL,
    next_attempt_at INTEGER NOT NULL,
    last_error      TEXT,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
) STRICT;

CREATE UNIQUE INDEX notification_outbox_key ON notification_outbox (idempotency_key);
CREATE INDEX notification_outbox_due ON notification_outbox (status, next_attempt_at);
