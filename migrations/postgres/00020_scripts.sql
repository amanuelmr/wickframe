-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Users' scripts (ADR-0018). declaration is the JSON of what the source
-- declares, kept so listing scripts runs none of them; disabled is why the
-- script stopped at this version, or ''.
CREATE TABLE scripts (
    id          uuid    PRIMARY KEY,
    owner_id    uuid    NOT NULL,
    source      text    NOT NULL,
    declaration jsonb   NOT NULL,
    disabled    text    NOT NULL,
    version     integer NOT NULL CHECK (version > 0),
    created_at  bigint  NOT NULL,
    updated_at  bigint  NOT NULL
);

CREATE INDEX scripts_owner ON scripts (owner_id, id);
