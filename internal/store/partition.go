// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Placement of rows and routing of commands in a sharded (AP) cluster
// (docs/design/ap-cluster.md §5.1).
//
// Every row of a sharded table has a partition key: the rows of one key live
// on the same replicas, so a command that reads and writes them runs on one
// of those replicas. The key is the device id for devices and certs, the
// panel id for panels and panel_links, the automation for its runs (so
// pruning the oldest runs of one stays on one replica), an audit
// entry's operation (so an action's entry and its outcome stay together),
// and otherwise the primary key. Small tables that every member needs, and
// tables whose commands read all their rows, are global: every storage
// member holds all of them. The global tables whose rows grant access (sign-in
// sessions, MCP and dashboard tokens, shared panels and their links) are
// master tables: only masters hold them (#384). So are runbook runs, which
// only masters run (#387).

// ShardBuckets is the number of digest buckets of the sharded rows, and of
// the positions on the hash ring: a row's bucket is the top 16 bits of the
// token of its partition key, and a ring position is a bucket, so every row
// of one bucket has the same replicas.
const ShardBuckets = 1 << 16

// GlobalBuckets is the number of digest buckets of the global rows.
const GlobalBuckets = 1 << 8

// partitionCols are the partition key columns of the sharded tables.
var partitionCols = map[string]string{
	"devices":         "id",
	"certs":           "device_id",
	"tokens":          "hash",
	"join_tokens":     "hash",
	"automation_runs": "automation_id",
	"approvals":       "id",
	"approval_links":  "hash",
	"device_routes":   "device_id",
}

// globalTables are replicated to every storage member.
var globalTables = map[string]bool{
	"admin":        true,
	"telemetry":    true,
	"cluster_hubs": true,
	"hub_certs":    true,
	"ca_rotations": true,
	// Exec plugins for devices (#223): every master hands them to its agents.
	"device_plugins": true,
	// Hub plugins and their sources (plugin-ecosystem.md, P1): every master
	// runs every install; the rows grant nothing by themselves.
	"plugin_installs":    true,
	"plugin_indexes":     true,
	"plugin_revocations": true,
	// Hub plugin instances and their sealed secrets (plugin-ecosystem.md
	// §3): global, not master-only, as device_plugins: the secrets are
	// ciphertext only masters can open, and members take global rows only
	// from a peer that proved it holds the CA key.
	"plugin_instances": true,
	"plugin_secrets":   true,
	// Their key/value stores (P2c), written by the master that runs each
	// instance: global, not critical.
	"plugin_kv": true,
	// Capability ceilings (#346): global, so only masters write them (#382).
	"device_ceilings": true,
	"network_hosts":   true,
	"config_docs":     true, // item 5 (ap-config): every member serves the configuration
	// The master tables (#384).
	"sessions":         true,
	"mcp_tokens":       true,
	"dashboard_tokens": true,
	"panels":           true,
	"panel_links":      true,
	"runbook_runs":     true,
	"audit_keys":       true,
}

// masterTables are the global tables only masters hold (#384): their rows
// grant access (a sign-in, an MCP or dashboard token, a panel's share link,
// and the panel it shows), so a storage-only member, which could forge a row
// it holds or answer a read of one as it likes, neither holds nor serves
// them. Masters write them, replicate them to each other only, and read them
// on their own copy. Runbook runs are master rows too (#387): a run's state
// says which step a master runs next, and only masters run runbooks. So are
// the sealed audit MAC keys of earlier hub CAs: only masters check seals.
var masterTables = map[string]bool{
	"sessions":         true,
	"mcp_tokens":       true,
	"dashboard_tokens": true,
	"panels":           true,
	"panel_links":      true,
	"runbook_runs":     true,
	"audit_keys":       true,
}

// criticalTables are written with W = min(2, N) acknowledgements (W = 1
// when at most two members hold the row: cluster.writeQuorum).
var criticalTables = map[string]bool{
	auditTable:           true,
	"certs":              true,
	"config_docs":        true,
	"hub_certs":          true,
	"tokens":             true,
	"join_tokens":        true,
	"mcp_tokens":         true,
	"dashboard_tokens":   true,
	"approvals":          true,
	"approval_links":     true,
	"panel_links":        true,
	"runbook_runs":       true,
	"sessions":           true,
	"admin":              true,
	"ca_rotations":       true,
	"device_ceilings":    true,
	"plugin_installs":    true,
	"plugin_revocations": true,
	"plugin_instances":   true,
	"plugin_secrets":     true,
}

// GlobalTable reports whether table is global: only masters write its rows.
// A master table is global too.
func GlobalTable(table string) bool { return globalTables[table] }

// MasterTable reports whether table is a master table: only masters hold
// it.
func MasterTable(table string) bool { return masterTables[table] }

// MasterTables are the master tables, sorted.
func MasterTables() []string { return slices.Sorted(maps.Keys(masterTables)) }

// CriticalTable reports whether writes to table wait for W = min(2, N)
// replicas (one when at most two members hold the row).
func CriticalTable(table string) bool { return criticalTables[table] }

// ReplicatedTables are the replicated tables, the audit log included, in
// dependency order: a parent before the tables whose rows reference it, so
// a batch of rows merged in this order meets every foreign key.
func ReplicatedTables() []string {
	out := []string{"devices", "panels"}
	for _, t := range sortedTables() {
		if t != "devices" && t != "panels" {
			out = append(out, t)
		}
	}
	return append(out, auditTable)
}

// tableRank is each replicated table's place in ReplicatedTables.
var tableRank = func() map[string]int {
	m := map[string]int{}
	for i, t := range ReplicatedTables() {
		m[t] = i
	}
	return m
}()

// TableRank is table's place in ReplicatedTables: sort a batch of rows by
// it to merge parents first.
func TableRank(table string) int { return tableRank[table] }

// Placement is where a row lives: on every storage member and master
// (Global), on every master only (Global and Master), or on the replicas of
// its partition Key.
type Placement struct {
	Global bool
	Master bool
	Key    string
}

// Token is the position of partition key on the hash ring.
func Token(key string) uint64 {
	h := sha256.Sum256([]byte(key))
	return binary.BigEndian.Uint64(h[:8])
}

// BucketOf is the shard bucket of token.
func BucketOf(token uint64) int { return int(token >> 48) }

// keyString renders a key column's value as a partition key.
func keyString(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case []byte:
		return hex.EncodeToString(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case nil:
		return ""
	default:
		return fmt.Sprint(v)
	}
}

// PlacementOf returns where the row of table with columns r lives.
func PlacementOf(table string, r map[string]any) (Placement, error) {
	if masterTables[table] {
		return Placement{Global: true, Master: true}, nil
	}
	if globalTables[table] {
		return Placement{Global: true}, nil
	}
	if table == auditTable {
		return Placement{Key: auditPartition(r)}, nil
	}
	col, ok := partitionCols[table]
	if !ok {
		return Placement{}, fmt.Errorf("placement: unknown table %q", table)
	}
	k := keyString(r[col])
	if k == "" {
		return Placement{}, fmt.Errorf("placement: %s row without %s", table, col)
	}
	return Placement{Key: k}, nil
}

// Placement returns where m's row lives.
func (m Mutation) Placement() (Placement, error) { return PlacementOf(m.Table, m.Row) }

// parentKeys are the tables with a foreign key: the column, and the table
// it references. A child has its parent's partition key, so its replicas
// are the parent's; a replica may still lack the parent (a stand-in, or one
// the parent's write has not reached yet), so it is sent with the child.
var parentKeys = map[string][2]string{
	"certs":       {"device_id", "devices"},
	"panel_links": {"panel_id", "panels"},
}

// ParentRef returns the row m's row references, if its table has a foreign
// key: a member that takes m must hold it first.
func (m Mutation) ParentRef() (RowRef, bool) {
	fk, ok := parentKeys[m.Table]
	if !ok {
		return RowRef{}, false
	}
	v, ok := m.Row[fk[0]]
	if !ok || v == nil {
		return RowRef{}, false
	}
	return RowRef{Table: fk[1], Key: Values{v}}, true
}

// auditPartition is the partition key of an audit entry: its operation, so
// an action's entry and its outcome stay on the same replicas and the fold
// of the two runs on one; else its once-key, so AppendAuditOnce finds the
// entry it would repeat; else the fields every replica of the entry has.
func auditPartition(r map[string]any) string {
	detail, _ := r["detail"].(string)
	if op := auditOpOf(detail); op != "" {
		return "audit-op:" + op
	}
	if k, _ := r["audit_key"].(string); k != "" {
		return "audit-key:" + k
	}
	return "audit:" + strings.Join([]string{
		keyString(r["ts"]), keyString(r["actor_kind"]), keyString(r["actor_id"]),
		keyString(r["action"]), keyString(r["target"]),
	}, "\x00")
}

// auditOpOf returns the operation id an entry's detail carries, as entry or
// as outcome; "" if none.
func auditOpOf(detail string) string {
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(detail), &m) != nil {
		return ""
	}
	for _, k := range []string{AuditOpKey, AuditOutcomeOfKey} {
		raw, ok := m[k]
		if !ok || string(raw) == "null" {
			continue
		}
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
		return string(raw)
	}
	return ""
}

// RouteKind says where a command runs in a sharded cluster.
type RouteKind int

const (
	// RouteKey runs the command on one replica of Route.Key, which copies
	// the rows it wrote to the other replicas.
	RouteKey RouteKind = iota
	// RouteGlobal runs the command on this member, a master, which copies
	// the rows it wrote to every other member holding them: it writes global
	// tables only.
	RouteGlobal
	// RouteEvery runs the command on every storage member, each on the rows
	// it holds; their results merge with MergeResults.
	RouteEvery
	// RouteSplit splits the command into one per partition key with
	// SplitCommand; their results merge with MergeResults.
	RouteSplit
)

// Route says where a command runs and how many replicas must take it.
type Route struct {
	Kind RouteKind
	// Key is the partition key of a RouteKey command.
	Key string
	// Critical commands wait for W = min(2, N) replicas (one when at most
	// two members hold the row).
	Critical bool
	// Majority commands of a Master route (a runbook run's start, saves and
	// re-seal) need a strict majority of the masters, each counted only once
	// it proved the hub CA key, to read the rows they decide on and to take
	// the write: the minority side of a split refuses them with
	// ErrNoMajority (#307, #387).
	Majority bool
	// First commands of a Master route run on the first live master that
	// proves the hub CA key, even when this member is another master: of two
	// such commands that read and write one row, one master runs both, in
	// turn.
	First bool
	// Master commands of a RouteGlobal write master tables: the masters
	// are their replicas, and the rows they read are read on masters only.
	// They are never Critical.
	Master bool
}

// ErrNoRoute refuses a command that has no place in a sharded cluster.
var ErrNoRoute = errors.New("command has no route in a sharded cluster")

// RouteOf returns where cmd runs in a sharded cluster.
func RouteOf(cmd Command) (Route, error) {
	key := func(k string, critical bool) (Route, error) {
		if k == "" {
			return Route{}, fmt.Errorf("%w: %s without a partition key", ErrNoRoute, cmd.Op())
		}
		return Route{Kind: RouteKey, Key: k, Critical: critical}, nil
	}
	global := func(critical bool) (Route, error) { return Route{Kind: RouteGlobal, Critical: critical}, nil }
	// A master command waits for no quorum (#384): a grant is written on
	// this master and sent to the others, and a revocation, monotone, is
	// never refused for want of one.
	master := func() (Route, error) { return Route{Kind: RouteGlobal, Master: true}, nil }
	switch c := cmd.(type) {
	case UpsertDevice:
		return key(c.ID, false)
	case RemoveDevice:
		return key(c.ID, false)
	case ReportFacts:
		return key(c.ID, false)
	case MarkSeen:
		return key(c.ID, false)
	case SetBootTime:
		return key(c.ID, false)
	case SetDeviceCeiling:
		return global(true)
	case SetDeviceRoute:
		return key(c.DeviceID, false)
	case MarkOffline:
		return Route{Kind: RouteEvery}, nil
	case MarkDevicesOffline:
		return Route{Kind: RouteSplit}, nil
	case CloseOwnedRows:
		// Each row where its single-row command goes, critical as those are.
		if err := c.checkSize(); err != nil {
			return Route{}, err
		}
		return Route{Kind: RouteSplit, Critical: true}, nil
	case SetHubURL:
		return global(false)
	case RecordHubCert, RevokeHubCerts, PutConfigDocs, DeleteConfigDoc:
		return global(true)
	case SetPasswordHash:
		// It ends every session: the masters hold them, and the master that
		// runs it reads first every session the other live masters hold. The
		// time it stamps on the admin row ends the ones it still misses.
		return master()
	case StartCARotation, AdvanceCARotation:
		return global(true)
	case PutAuditKey:
		return master()
	case RevokeCACerts:
		return Route{Kind: RouteEvery}, nil
	case ResealSecrets:
		// One secret per command in a sharded cluster: a runbook run's is
		// written on the masters, taken by a majority of them (#387), the
		// others are global.
		if len(c.Secrets) != 1 {
			return Route{}, fmt.Errorf("%w: re-seal one secret per command in a sharded cluster", ErrNoRoute)
		}
		if c.Secrets[0].Table == SealedRunbookRuns {
			r, err := master()
			r.Majority = true
			return r, err
		}
		if c.Secrets[0].Table == SealedAuditKeys {
			return master()
		}
		return global(true)
	case CreateToken:
		return key(keyString(c.Hash), true)
	case ConsumeToken:
		return key(keyString(c.Hash), true)
	case CreateJoinToken:
		return key(keyString(c.Hash), true)
	case ConsumeJoinToken:
		return key(keyString(c.Hash), true)
	case CreateCert:
		return key(c.DeviceID, true)
	case RevokeDevice:
		return key(c.DeviceID, true)
	case PinCert:
		return key(c.DeviceID, true)
	case AppendAudit:
		return key(auditPartition(c.row("")), true)
	case AppendAuditOnce:
		return key(auditPartition(c.row(c.Key)), true)
	case CreateSession, DeleteSession, CreateDashboardToken, RevokeDashboardToken, CreateMCPToken, RevokeMCPToken:
		return master()
	case CreateApproval:
		return key(c.ID, true)
	case DecideApproval:
		return key(c.ID, true)
	case CreateApprovalLink:
		return key(keyString(c.Hash), true)
	case UseApprovalLink:
		return key(keyString(c.Hash), true)
	case CreatePanel, UpdatePanel, DeletePanel, CreatePanelLink, RevokePanelLink:
		return master()
	case RecordAutomationRun:
		return key(c.AutomationID, false)
	case CreateRunbookRun:
		// On the masters (#387): read and taken by a majority of them.
		r, err := master()
		r.Majority = true
		return r, err
	case SaveRunbookRun:
		// Its version check runs on one master, the first live one: two
		// saves from one version, from two masters, are decided there and
		// one is refused. A majority of the masters reads and takes it, so
		// of two sides of a split at most one records a step (#307, #387).
		r, err := master()
		r.First, r.Majority = true, true
		return r, err
	case SetTelemetry, MarkTelemetrySent, RecordNetworkScan, SetNetworkHostState, RecordNetworkImport:
		return global(false)
	case SetDevicePlugin, RemoveDevicePlugin:
		return global(false)
	case SetPluginInstall, RevokePluginInstall, RemovePluginInstall:
		return global(true)
	case SetPluginIndex, RemovePluginIndex:
		return global(false)
	case SetPluginInstance, RemovePluginInstances:
		return global(true)
	case SetPluginKV:
		return global(false)
	}
	return Route{}, fmt.Errorf("%w: %s", ErrNoRoute, cmd.Op())
}

// row is the audit_log row c appends, with once-key key, for placement.
func (c AppendAudit) row(key string) map[string]any {
	return map[string]any{
		"ts": c.TS, "actor_kind": c.ActorKind, "actor_id": c.ActorID, "action": c.Action, "target": c.Target,
		"detail": c.Detail, "audit_key": key,
	}
}

// SplitCommand splits a RouteSplit command into one command per group:
// group maps a partition key to the group (the member) that runs it. The
// commands keep cmd's stamp.
func SplitCommand(cmd Command, group func(key string) string) (map[string]Command, error) {
	switch c := cmd.(type) {
	case MarkDevicesOffline:
		parts := map[string][]string{}
		for _, id := range c.IDs {
			g := group(id)
			parts[g] = append(parts[g], id)
		}
		out := make(map[string]Command, len(parts))
		for g, ids := range parts {
			out[g] = MarkDevicesOffline{Stamp: c.Stamp, IDs: ids, Cutoff: c.Cutoff}
		}
		return out, nil
	case CloseOwnedRows:
		parts := map[string]CloseOwnedRows{}
		part := func(key string) (string, CloseOwnedRows) {
			g := group(key)
			p, ok := parts[g]
			if !ok {
				p = CloseOwnedRows{Stamp: c.Stamp, Master: c.Master, Now: c.Now, By: c.By}
			}
			return g, p
		}
		for _, h := range c.Tokens {
			g, p := part(keyString(h))
			p.Tokens = append(p.Tokens, h)
			parts[g] = p
		}
		for _, h := range c.JoinTokens {
			g, p := part(keyString(h))
			p.JoinTokens = append(p.JoinTokens, h)
			parts[g] = p
		}
		for _, id := range c.Approvals {
			g, p := part(id)
			p.Approvals = append(p.Approvals, id)
			parts[g] = p
		}
		out := make(map[string]Command, len(parts))
		for g, p := range parts {
			out[g] = p
		}
		return out, nil
	}
	return nil, fmt.Errorf("%w: %s does not split", ErrNoRoute, cmd.Op())
}

// SplitKeys returns the partition key of each row of a RouteSplit command.
func SplitKeys(cmd Command) []string {
	var keys []string
	_, _ = SplitCommand(cmd, func(key string) string {
		keys = append(keys, key)
		return ""
	})
	return keys
}

// MergeResults merges the results of the parts of a RouteEvery or
// RouteSplit command: devices by id (once each, in id order), the rows
// closed, counts summed for a split command and the largest for one every
// member ran (each replica of a row counts it).
func MergeResults(cmd Command, rs []Result) Result {
	var out Result
	seen := map[string]bool{}
	_, split := cmd.(MarkDevicesOffline)
	for _, r := range rs {
		out.Closed = append(out.Closed, r.Closed...)
		for _, d := range r.Devices {
			if !seen[d.ID] {
				seen[d.ID] = true
				out.Devices = append(out.Devices, d)
			}
		}
		if split {
			out.Count += r.Count
		} else {
			out.Count = max(out.Count, r.Count)
		}
	}
	sortDevices(out.Devices)
	return out
}
