-- SPDX-License-Identifier: AGPL-3.0-only
-- Plugin sources and tiers (docs/design/plugin-ecosystem.md, P1).
-- plugin_installs holds the hub plugins installed in the cluster, one row
-- per plugin: where it came from (an index, a GitHub repo, or a drop-in
-- directory), its tier, the release it pins (version, SHA-256, repo id),
-- the entry it runs with (JSON: never an env) and the operator's settings.
-- Every master runs every row; the module is not in the store: it is in the
-- data dir of holder, and at module_url.
-- plugin_revocations holds the modules an index revoked, by SHA-256: a row
-- is never deleted or undone, so no later write of an install (a settings
-- change on the other side of a partition) brings a revoked module back.
-- plugin_indexes holds the indexes the admin added, with their keys, and
-- the highest serial seen of every index, the built-in ones too (kept in a
-- removed index's tombstone), with the names the official index listed.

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
    installed_at INTEGER NOT NULL,
    installed_by TEXT    NOT NULL DEFAULT '',
    _hlc         INTEGER NOT NULL DEFAULT 0,
    _origin      TEXT    NOT NULL DEFAULT '',
    _deleted     INTEGER NOT NULL DEFAULT 0 CHECK (_deleted IN (0, 1))
) STRICT;

CREATE TABLE plugin_revocations (
    sha256     TEXT    PRIMARY KEY,
    name       TEXT    NOT NULL DEFAULT '',
    reason     TEXT    NOT NULL DEFAULT '',
    revoked_at INTEGER,
    _hlc       INTEGER NOT NULL DEFAULT 0,
    _origin    TEXT    NOT NULL DEFAULT '',
    _deleted   INTEGER NOT NULL DEFAULT 0 CHECK (_deleted IN (0, 1))
) STRICT;

CREATE TABLE plugin_indexes (
    id         TEXT    PRIMARY KEY,
    url        TEXT    NOT NULL,
    tier       TEXT    NOT NULL,
    keys       TEXT    NOT NULL DEFAULT '[]',
    serial     INTEGER NOT NULL DEFAULT 0,
    added_at   INTEGER NOT NULL DEFAULT 0,
    added_by   TEXT    NOT NULL DEFAULT '',
    names      TEXT    NOT NULL DEFAULT '[]',
    _hlc       INTEGER NOT NULL DEFAULT 0,
    _origin    TEXT    NOT NULL DEFAULT '',
    _deleted   INTEGER NOT NULL DEFAULT 0 CHECK (_deleted IN (0, 1))
) STRICT;

-- +goose Down
DROP TABLE plugin_indexes;
DROP TABLE plugin_revocations;

DROP TABLE plugin_installs;
