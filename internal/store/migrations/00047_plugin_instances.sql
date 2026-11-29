-- SPDX-License-Identifier: AGPL-3.0-only
-- Plugin instances (docs/design/plugin-ecosystem.md §3, P2).
-- plugin_instances holds each configured connection of a hub plugin: its
-- plain settings (JSON, never a secret) and the hosts its settings grant.
-- plugin_secrets holds the instance's secret fields, one row each, sealed
-- with a key derived from the hub CA key (purpose "hearth plugin secret
-- v1"), the row's id the associated data: storage-only members hold
-- ciphertext only, and a CA rotation re-seals them.

-- +goose Up
CREATE TABLE plugin_instances (
    id         TEXT    PRIMARY KEY,
    plugin     TEXT    NOT NULL,
    instance   TEXT    NOT NULL,
    settings   TEXT    NOT NULL DEFAULT '{}',
    hosts      TEXT    NOT NULL DEFAULT '[]',
    created_at INTEGER NOT NULL,
    created_by TEXT    NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL,
    updated_by TEXT    NOT NULL DEFAULT '',
    _hlc       INTEGER NOT NULL DEFAULT 0,
    _origin    TEXT    NOT NULL DEFAULT '',
    _deleted   INTEGER NOT NULL DEFAULT 0 CHECK (_deleted IN (0, 1))
) STRICT;

CREATE TABLE plugin_secrets (
    id         TEXT    PRIMARY KEY,
    plugin     TEXT    NOT NULL,
    instance   TEXT    NOT NULL,
    field      TEXT    NOT NULL,
    sealed     BLOB    NOT NULL,
    updated_at INTEGER NOT NULL DEFAULT 0,
    _hlc       INTEGER NOT NULL DEFAULT 0,
    _origin    TEXT    NOT NULL DEFAULT '',
    _deleted   INTEGER NOT NULL DEFAULT 0 CHECK (_deleted IN (0, 1))
) STRICT;

-- +goose Down
DROP TABLE plugin_secrets;
DROP TABLE plugin_instances;
