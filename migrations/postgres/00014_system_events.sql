-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Events of the app itself, such as a data source going down, for event
-- webhooks: type names the payload in data.
CREATE TABLE system_events (
    id         uuid   PRIMARY KEY,
    type       text   NOT NULL,
    data       jsonb  NOT NULL,
    created_at bigint NOT NULL
);

-- A delivery is of an alert event or of a system event.
ALTER TABLE notification_outbox
    ALTER COLUMN event_id DROP NOT NULL,
    ADD COLUMN system_event_id uuid REFERENCES system_events (id) ON DELETE CASCADE,
    ADD CHECK ((event_id IS NULL) <> (system_event_id IS NULL));
