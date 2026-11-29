-- SPDX-License-Identifier: AGPL-3.0-only
-- Plugin key/value stores (docs/design/plugin-ecosystem.md §3, P2c).
-- plugin_kv holds each hub plugin instance's own keys, written by the
-- master that runs the instance through the kv host functions, within the
-- quota its manifest's kv permission names. Removing the instance, or the
-- plugin, removes its keys in the same write.

-- +goose Up
CREATE TABLE plugin_kv (
    id         TEXT    PRIMARY KEY,
    plugin     TEXT    NOT NULL,
    instance   TEXT    NOT NULL,
    key        TEXT    NOT NULL,
    value      BLOB    NOT NULL,
    updated_at INTEGER NOT NULL DEFAULT 0,
    _hlc       INTEGER NOT NULL DEFAULT 0,
    _origin    TEXT    NOT NULL DEFAULT '',
    _deleted   INTEGER NOT NULL DEFAULT 0 CHECK (_deleted IN (0, 1))
) STRICT;

-- +goose Down
DROP TABLE plugin_kv;
