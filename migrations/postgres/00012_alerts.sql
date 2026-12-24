-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- 0 is never for expires_at.
CREATE TABLE alerts (
    id             uuid     PRIMARY KEY,
    owner_id       uuid     NOT NULL,
    name           text     NOT NULL,
    instrument_key text     NOT NULL,
    tf             smallint NOT NULL,
    condition      jsonb    NOT NULL,
    policy         text     NOT NULL CHECK (policy IN ('once', 'once_per_bar', 'once_per_bar_close', 'every_time')),
    rearm_ms       bigint   NOT NULL,
    expires_at     bigint   NOT NULL,
    enabled        boolean  NOT NULL,
    version        integer  NOT NULL CHECK (version > 0),
    generation     integer  NOT NULL DEFAULT 0,
    created_at     bigint   NOT NULL,
    updated_at     bigint   NOT NULL
);

CREATE INDEX alerts_owner ON alerts (owner_id, id);
CREATE INDEX alerts_series ON alerts (instrument_key, tf) WHERE enabled;

CREATE TABLE alert_state (
    alert_id   uuid   PRIMARY KEY REFERENCES alerts (id) ON DELETE CASCADE,
    state      jsonb  NOT NULL,
    updated_at bigint NOT NULL
);

CREATE TABLE alert_events (
    id       uuid    PRIMARY KEY,
    alert_id uuid    NOT NULL REFERENCES alerts (id) ON DELETE CASCADE,
    bar_t    bigint  NOT NULL,
    fired_at bigint  NOT NULL,
    vals     jsonb   NOT NULL,
    late     boolean NOT NULL
);

CREATE INDEX alert_events_alert ON alert_events (alert_id, id);

-- A row without a channel is the notification in the app itself.
CREATE TABLE notification_outbox (
    id              uuid    PRIMARY KEY,
    event_id        uuid    NOT NULL REFERENCES alert_events (id) ON DELETE CASCADE,
    channel_id      uuid,
    idempotency_key text    NOT NULL,
    status          text    NOT NULL CHECK (status IN ('pending', 'delivered', 'failed')),
    attempts        integer NOT NULL,
    next_attempt_at bigint  NOT NULL,
    last_error      text,
    created_at      bigint  NOT NULL,
    updated_at      bigint  NOT NULL
);

CREATE UNIQUE INDEX notification_outbox_key ON notification_outbox (idempotency_key);
CREATE INDEX notification_outbox_due ON notification_outbox (status, next_attempt_at);
