-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE layouts (
    id             uuid     PRIMARY KEY,
    owner_id       uuid     NOT NULL,
    name           text     NOT NULL,
    name_key       text     NOT NULL,
    doc            jsonb    NOT NULL,
    schema_version integer  NOT NULL,
    is_default     boolean  NOT NULL,
    version        integer  NOT NULL CHECK (version > 0),
    created_at     bigint   NOT NULL,
    updated_at     bigint   NOT NULL
);

CREATE UNIQUE INDEX layouts_owner_name ON layouts (owner_id, name_key);
CREATE UNIQUE INDEX layouts_owner_default ON layouts (owner_id) WHERE is_default;
CREATE INDEX layouts_owner_updated ON layouts (owner_id, updated_at);

DROP INDEX drawings_owner_instrument;
DROP INDEX drawings_layout;
CREATE INDEX drawings_layout_instrument ON drawings (layout_id, instrument_key);
