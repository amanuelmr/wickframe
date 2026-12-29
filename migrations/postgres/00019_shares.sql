-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Layouts, with their drawings, and watchlists an owner shares with other
-- users, read-only or to edit (FR-USER-05). A share goes with its layout or
-- watchlist.
CREATE TABLE layout_shares (
    layout_id  uuid    NOT NULL REFERENCES layouts (id) ON DELETE CASCADE,
    user_id    uuid    NOT NULL REFERENCES users (id),
    access     text    NOT NULL CHECK (access IN ('read', 'edit')),
    created_at bigint  NOT NULL,
    PRIMARY KEY (layout_id, user_id)
);

CREATE INDEX layout_shares_user ON layout_shares (user_id);

CREATE TABLE watchlist_shares (
    watchlist_id uuid    NOT NULL REFERENCES watchlists (id) ON DELETE CASCADE,
    user_id      uuid    NOT NULL REFERENCES users (id),
    access       text    NOT NULL CHECK (access IN ('read', 'edit')),
    created_at   bigint  NOT NULL,
    PRIMARY KEY (watchlist_id, user_id)
);

CREATE INDEX watchlist_shares_user ON watchlist_shares (user_id);

