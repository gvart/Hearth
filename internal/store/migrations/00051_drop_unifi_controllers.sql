-- SPDX-License-Identifier: AGPL-3.0-only
-- The official UniFi plugin (plugins/unifi, docs/unifi.md) replaces the
-- built-in UniFi controllers: their table goes, with the sealed API keys and
-- logins it held. No migration carries them over (pre-1.0): the hub logs the
-- names of the controllers it dropped once, and each is added again as an
-- instance of the plugin.

-- +goose Up
DROP TABLE unifi_controllers;

-- +goose Down
CREATE TABLE unifi_controllers (
    id         TEXT    PRIMARY KEY,
    name       TEXT    NOT NULL UNIQUE,
    connection BLOB    NOT NULL, -- sealed: nonce || ciphertext
    created_at INTEGER NOT NULL,
    _hlc       INTEGER NOT NULL DEFAULT 0,
    _origin    TEXT    NOT NULL DEFAULT '',
    _deleted   INTEGER NOT NULL DEFAULT 0 CHECK (_deleted IN (0, 1))
) STRICT;
