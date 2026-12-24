-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- The security audit log (FR-USER-07). It is append-only: the triggers refuse
-- to change or remove an entry. detail is a JSON object of strings.
CREATE TABLE audit_log (
    id         BLOB    PRIMARY KEY CHECK (length(id) = 16),
    at         INTEGER NOT NULL,
    actor_id   BLOB    CHECK (actor_id IS NULL OR length(actor_id) = 16),
    action     TEXT    NOT NULL,
    target     TEXT    NOT NULL,
    ip         TEXT    NOT NULL,
    user_agent TEXT    NOT NULL,
    outcome    TEXT    NOT NULL CHECK (outcome IN ('success', 'failure')),
    detail     TEXT    NOT NULL
) STRICT;

CREATE INDEX audit_log_at ON audit_log (at);

-- +goose StatementBegin
CREATE TRIGGER audit_log_no_update BEFORE UPDATE ON audit_log
BEGIN
    SELECT RAISE(ABORT, 'audit_log is append-only');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER audit_log_no_delete BEFORE DELETE ON audit_log
BEGIN
    SELECT RAISE(ABORT, 'audit_log is append-only');
END;
-- +goose StatementEnd
