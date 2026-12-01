-- SPDX-License-Identifier: AGPL-3.0-only
-- The official Kubernetes plugin (plugins/kubernetes, docs/kubernetes.md)
-- replaces the built-in Kubernetes clusters: their table goes, with the sealed
-- kubeconfigs it held. No migration carries them over (pre-1.0): the hub logs
-- the names of the clusters it dropped once, and each is added again as an
-- instance of the plugin.

-- +goose Up
DROP TABLE kube_clusters;

-- +goose Down
CREATE TABLE kube_clusters (
    id         TEXT    PRIMARY KEY,
    name       TEXT    NOT NULL UNIQUE,
    kubeconfig BLOB    NOT NULL, -- sealed: nonce || ciphertext
    created_at INTEGER NOT NULL,
    _hlc       INTEGER NOT NULL DEFAULT 0,
    _origin    TEXT    NOT NULL DEFAULT '',
    _deleted   INTEGER NOT NULL DEFAULT 0 CHECK (_deleted IN (0, 1))
) STRICT;
