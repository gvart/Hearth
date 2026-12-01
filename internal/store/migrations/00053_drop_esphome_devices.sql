-- SPDX-License-Identifier: AGPL-3.0-only
-- The official ESPHome plugin (plugins/esphome, docs/esphome.md) replaces the
-- built-in ESPHome devices: their table goes, with the sealed encryption keys
-- and passwords it held. No migration carries them over (pre-1.0): the hub
-- logs the names of the devices it dropped once, and each is added again as
-- an instance of the plugin.

-- +goose Up
DROP TABLE esphome_devices;

-- +goose Down
CREATE TABLE esphome_devices (
    id         TEXT    PRIMARY KEY,
    name       TEXT    NOT NULL UNIQUE,
    connection BLOB    NOT NULL, -- sealed: nonce || ciphertext
    created_at INTEGER NOT NULL,
    _hlc       INTEGER NOT NULL DEFAULT 0,
    _origin    TEXT    NOT NULL DEFAULT '',
    _deleted   INTEGER NOT NULL DEFAULT 0 CHECK (_deleted IN (0, 1))
) STRICT;
