-- SPDX-License-Identifier: AGPL-3.0-only
-- Plugin sources and tiers (docs/design/plugin-ecosystem.md, P1).
-- plugin_installs holds the hub plugins installed in the cluster, one row
-- per plugin: where it came from (an index, a GitHub repo, or a drop-in
-- directory), its tier, the release it pins (version, SHA-256, repo id),
-- the entry it runs with (JSON: never an env), the operator's settings, and
-- whether an index revoked it. Every master runs every row; the module is
-- not in the store: it is in the data dir of holder, and at module_url.
-- plugin_indexes holds the indexes the admin added, with their keys, and
-- the highest serial seen of every index, the built-in ones too.

-- +goose Up
CREATE TABLE plugin_installs (
    name         TEXT    PRIMARY KEY,
    tier         TEXT    NOT NULL,
    kind         TEXT    NOT NULL,
    source       TEXT    NOT NULL,
    repo         TEXT    NOT NULL DEFAULT '',
    repo_id      INTEGER NOT NULL DEFAULT 0,
    tag          TEXT    NOT NULL DEFAULT '',
    version      TEXT    NOT NULL,
    sha256       TEXT    NOT NULL,
    digest       TEXT    NOT NULL DEFAULT '',
    entry        TEXT    NOT NULL,
    settings     TEXT    NOT NULL DEFAULT '{}',
    module_url   TEXT    NOT NULL DEFAULT '',
    holder       TEXT    NOT NULL DEFAULT '',
    revoked      TEXT    NOT NULL DEFAULT '',
    installed_at INTEGER NOT NULL,
    installed_by TEXT    NOT NULL DEFAULT '',
    _hlc         INTEGER NOT NULL DEFAULT 0,
    _origin      TEXT    NOT NULL DEFAULT '',
    _deleted     INTEGER NOT NULL DEFAULT 0 CHECK (_deleted IN (0, 1))
) STRICT;

CREATE TABLE plugin_indexes (
    id         TEXT    PRIMARY KEY,
    url        TEXT    NOT NULL,
    tier       TEXT    NOT NULL,
    keys       TEXT    NOT NULL DEFAULT '[]',
    serial     INTEGER NOT NULL DEFAULT 0,
    added_at   INTEGER NOT NULL DEFAULT 0,
    added_by   TEXT    NOT NULL DEFAULT '',
    _hlc       INTEGER NOT NULL DEFAULT 0,
    _origin    TEXT    NOT NULL DEFAULT '',
    _deleted   INTEGER NOT NULL DEFAULT 0 CHECK (_deleted IN (0, 1))
) STRICT;

-- +goose Down
DROP TABLE plugin_indexes;
DROP TABLE plugin_installs;
