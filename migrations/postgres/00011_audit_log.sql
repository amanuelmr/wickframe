-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- The security audit log (FR-USER-07). It is append-only: the triggers refuse
-- to change, remove or truncate an entry. detail is a JSON object of strings.
CREATE TABLE audit_log (
    id         uuid   PRIMARY KEY,
    at         bigint NOT NULL,
    actor_id   uuid,
    action     text   NOT NULL,
    target     text   NOT NULL,
    ip         text   NOT NULL,
    user_agent text   NOT NULL,
    outcome    text   NOT NULL CHECK (outcome IN ('success', 'failure')),
    detail     jsonb  NOT NULL
);

CREATE INDEX audit_log_at ON audit_log (at);

-- +goose StatementBegin
CREATE FUNCTION audit_log_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit_log is append-only';
END
$$;
-- +goose StatementEnd

CREATE TRIGGER audit_log_no_change BEFORE UPDATE OR DELETE ON audit_log
    FOR EACH ROW EXECUTE FUNCTION audit_log_append_only();
CREATE TRIGGER audit_log_no_truncate BEFORE TRUNCATE ON audit_log
    FOR EACH STATEMENT EXECUTE FUNCTION audit_log_append_only();
