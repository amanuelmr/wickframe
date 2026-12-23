-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE drawings (
    id             uuid     PRIMARY KEY,
    layout_id      uuid,
    owner_id       uuid     NOT NULL,
    instrument_key text     NOT NULL,
    tool           text     NOT NULL,
    anchors        jsonb    NOT NULL,
    style          jsonb    NOT NULL,
    text           text     NOT NULL,
    v              integer  NOT NULL,
    z              integer  NOT NULL,
    locked         boolean  NOT NULL,
    hidden         boolean  NOT NULL,
    version        integer  NOT NULL CHECK (version > 0),
    updated_at     bigint   NOT NULL
);

CREATE INDEX drawings_owner_instrument ON drawings (owner_id, instrument_key);
CREATE INDEX drawings_layout ON drawings (layout_id);
