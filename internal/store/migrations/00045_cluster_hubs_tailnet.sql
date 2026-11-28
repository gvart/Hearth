-- SPDX-License-Identifier: AGPL-3.0-only
-- The tailnet agent URL of a master that runs with --tailscale (#436): its
-- agent port at its tailnet name, which agents try after every LAN URL.
-- Empty for a hub that is not on a tailnet.

-- +goose Up
ALTER TABLE cluster_hubs ADD COLUMN tailnet_url TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE cluster_hubs DROP COLUMN tailnet_url;
