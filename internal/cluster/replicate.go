// SPDX-License-Identifier: AGPL-3.0-only

package cluster

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gvart/hearth/internal/hlc"
	"github.com/gvart/hearth/internal/store"
)

// Replication of a sharded (AP) cluster (docs/design/ap-cluster.md §5).
//
// The Replicator is the store's Applier and its Shards. A write runs on one
// replica of the rows it touches (the coordinator): the command is applied
// to that member's database, and the row mutations it made are sent to the
// other replicas, which merge them last-writer-wins. Placement is sloppy:
// a write meant for a replica that is down goes to the next live member of
// the preference list instead, and the coordinator keeps a hint (hints.go)
// that delivers it to the replica once it is back. Critical writes wait for
// W = min(2, N) replicas (W = 1 in a cluster of at most two members:
// writeQuorum), and fail fast with store.ErrUnavailable when fewer are
// live; every other write waits for the coordinator alone and is copied
// in the background.
//
// Members talk over the gossip port's mutual TLS (gossipReplica
// connections, one request after another, each a length-prefixed JSON
// frame), so replication is authenticated like gossip: a peer must present
// the hub node certificate of a current storage member. No CA key material
// is ever sent. Global rows, and commands to coordinate, are taken only from
// a member that proves it holds the hub CA key, a master (replauth.go).

// APPeers is the cluster as the replicator reaches it.
type APPeers interface {
	// Members lists the members, this one included.
	Members() []MemberInfo
	// DialReplica opens a replication connection to a live member.
	DialReplica(ctx context.Context, id string) (net.Conn, error)
}

// ReplicatorConfig configures a Replicator.
type ReplicatorConfig struct {
	// NodeID is this member's id: the origin of the writes it stamps.
	NodeID string
	Peers  APPeers
	// Replicas is N, the copies of each row; zero means min(2, storage
	// members). It is never more than the storage members.
	Replicas int
	// Hints keeps the writes for replicas that are down; nil keeps none.
	Hints *Hints
	// Master proves that this member holds the hub CA key, and checks the
	// proofs of its peers (replauth.go): required.
	Master MasterKey
	// LastContact is the file that records when this member last reached
	// the cluster (see CheckRejoin); empty records nothing.
	LastContact string
	// Broadcast, if set, sends a message to every member on the gossip
	// (Membership.Broadcast): revocations are announced with it.
	Broadcast func([]byte)
	Log       *slog.Logger

	// Tuning; zero values use the defaults.
	RequestTimeout time.Duration
	// QuickTimeout bounds the requests a client waits on: a read, and a
	// replica's acknowledgement of a critical write. A member that does not
	// answer in time is taken as down for SuspectFor.
	QuickTimeout     time.Duration
	SuspectFor       time.Duration
	AntiEntropyEvery time.Duration
	HintsEvery       time.Duration
	GCEvery          time.Duration
	// LoneMasterWait is how long a master that started or was promoted
	// keeps the master tables' rows closed while it finds no other master
	// live to compare them with (compareMasterRows).
	LoneMasterWait time.Duration
	Now            func() time.Time
	// OnSynced, if set, is called once a member promoted to storage has
	// copied the rows of every bucket it owns (see SetLocal).
	OnSynced func()
}

const (
	defaultRequestTimeout   = 10 * time.Second
	defaultQuickTimeout     = 1500 * time.Millisecond
	defaultSuspectFor       = 5 * time.Second
	defaultAntiEntropyEvery = 30 * time.Second
	defaultHintsEvery       = 5 * time.Second
	defaultGCEvery          = time.Hour
	// defaultLoneMasterWait is the time the gossip takes to find a
	// cluster; after it, a master alone reads its own copy of the rows
	// only masters hold, which may lack a sign-out or a reset made on a
	// master it cannot reach (an AP trade-off, docs/cluster.md).
	defaultLoneMasterWait = 30 * time.Second
	// replicaIdle closes a served replication connection after this long
	// without a request.
	replicaIdle = 2 * time.Minute
	// maxFrame bounds one request or response.
	maxFrame = 64 << 20
	// poolSize is how many idle connections are kept per member.
	poolSize = 4
	// asyncQueue is how many background jobs may wait.
	asyncQueue = 4096
)

// Replicator coordinates the writes and reads of a sharded cluster.
type Replicator struct {
	cfg ReplicatorConfig
	log *slog.Logger
	st  atomic.Pointer[store.Store]

	poolMu sync.Mutex
	pool   map[string][]*replConn

	ringMu  sync.Mutex
	ringKey string
	ring    *Ring

	jobs chan func(context.Context)
	// ctx is Run's, for the requests served; background before Run.
	ctx atomic.Pointer[context.Context]

	contactMu   sync.Mutex
	contactSeen time.Time

	// suspect holds the members a request just failed to reach, until when
	// they count as down whatever the gossip says: a member that died a
	// moment ago, or behind a cut link, costs one timeout, not one per
	// request until the gossip notices.
	suspectMu sync.Mutex
	suspect   map[string]time.Time

	// handed is the digest of each bucket this member does not own when
	// its rows were last handed off to the owners (see handOff).
	handedMu sync.Mutex
	handed   map[int]uint64

	// synced names, for each peer whose last anti-entropy round succeeded,
	// the ring it ran on (safestop.go).
	syncedMu sync.Mutex
	synced   map[string]string

	// uses are the master-owned rows this member used (owned.go).
	uses *ownedUses

	// proved records, for each peer reached, whether it proved the hub CA
	// key on the last connection that answered: only those count as
	// masters a critical global write or a sync waits for.
	provedMu sync.Mutex
	proved   map[string]bool
	// strikes counts, per member, the answers without a proof of the hub
	// CA key to a merge that held master rows, since its last proof
	// (hintWithheld).
	strikesMu sync.Mutex
	strikes   map[string]int
	// masterSynced is set once this member compared the global rows with a
	// master that proved the hub CA key.
	masterSynced atomic.Bool
	// masterRowsSynced is set once this master compared the master tables'
	// rows with every other live master that proved the key, since it
	// started or was promoted, or once it found none for LoneMasterWait:
	// until then it reads none of them (MasterRowsReady). pullMaster asks
	// for that comparison now. gateSince is when it started or was
	// promoted (unix nanoseconds); lone is set while it opened with no
	// other master to compare with (Uncompared).
	masterRowsSynced atomic.Bool
	pullMaster       chan struct{}
	gateSince        atomic.Int64
	lone             atomic.Bool
	// pullMu runs one comparison of the master tables' rows at a time.
	pullMu sync.Mutex

	// local is this member's own part in the storage ring (SetLocal).
	local atomic.Pointer[replicaLocal]
	// catchUpMu runs one CatchUp at a time.
	catchUpMu sync.Mutex
	// seeking is set while this member, told of a cluster to join, has not
	// found another member yet (SetSeeking): its ring is itself alone, so a
	// critical write would be acknowledged with its one copy.
	seeking atomic.Bool
	// alone is set while this member, told of a cluster, started without
	// finding it (StartAlone) and has not found it since: its ring is only
	// itself, so it is no majority of anything (#307).
	alone atomic.Bool
	// aeRounds counts the anti-entropy rounds run (tests wait on it).
	aeRounds atomic.Int64
}

// replicaLocal is whether this member is a storage member, and whether it
// is still catching up after its promotion.
type replicaLocal struct {
	storage, syncing bool
}

// NewReplicator returns a Replicator; bind it to the store with Bind (or
// open the store with store.WithShards and store.WithApplier) and run it
// with Run.
func NewReplicator(cfg ReplicatorConfig) (*Replicator, error) {
	if err := ValidNodeID(cfg.NodeID); err != nil {
		return nil, err
	}
	if cfg.Peers == nil {
		return nil, errors.New("replicator: no peers")
	}
	if cfg.Master == nil {
		return nil, errors.New("replicator: no hub CA key check")
	}
	if cfg.Replicas < 0 {
		return nil, errors.New("replicator: replicas must be at least 1")
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	setIfZero(&cfg.RequestTimeout, defaultRequestTimeout)
	setIfZero(&cfg.QuickTimeout, defaultQuickTimeout)
	setIfZero(&cfg.SuspectFor, defaultSuspectFor)
	setIfZero(&cfg.AntiEntropyEvery, defaultAntiEntropyEvery)
	setIfZero(&cfg.HintsEvery, defaultHintsEvery)
	setIfZero(&cfg.GCEvery, defaultGCEvery)
	setIfZero(&cfg.LoneMasterWait, defaultLoneMasterWait)
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	uses, err := newOwnedUses(context.Background(), cfg.Hints)
	if err != nil {
		return nil, err
	}
	r := &Replicator{
		cfg: cfg, log: cfg.Log.With("component", "replication"),
		pool: map[string][]*replConn{}, jobs: make(chan func(context.Context), asyncQueue),
		suspect: map[string]time.Time{}, handed: map[int]uint64{}, uses: uses,
		pullMaster: make(chan struct{}, 1),
		strikes:    map[string]int{},
	}
	bg := context.Background()
	r.ctx.Store(&bg)
	r.local.Store(&replicaLocal{storage: true})
	return r, nil
}

// SetLocal sets this member's part in the storage ring: storage puts it on
// the ring; syncing, after a promotion, keeps reads off it until it has
// copied the rows of its buckets from the others (OnSynced). A member that
// is not storage still holds the global rows.
func (r *Replicator) SetLocal(storage, syncing bool) {
	r.local.Store(&replicaLocal{storage: storage, syncing: storage && syncing})
}

// SetSeeking sets whether this member is still looking for the cluster it
// was told to join. Until it finds another member (the view notices), or
// SetSeeking(false) says it starts alone, critical writes fail fast with
// store.ErrUnavailable and write nothing.
func (r *Replicator) SetSeeking(seeking bool) { r.seeking.Store(seeking) }

// StartAlone lets this member, which did not find the cluster it was told
// to join, take critical writes alone. It still refuses the writes that need
// a majority of the masters (runbook runs) until it finds another member:
// alone it cannot know it is not the minority of a split.
func (r *Replicator) StartAlone() {
	r.alone.Store(true)
	r.seeking.Store(false)
}

// Syncing reports whether this member is still catching up after its
// promotion to storage.
func (r *Replicator) Syncing() bool { return r.local.Load().syncing }

func setIfZero[T comparable](dst *T, v T) {
	var zero T
	if *dst == zero {
		*dst = v
	}
}

// Bind records the store the replicator writes to and returns it as the
// store's Applier: pass it to store.WithApplier.
func (r *Replicator) Bind(s *store.Store) store.Applier {
	r.st.Store(s)
	return r
}

func (r *Replicator) store() *store.Store { return r.st.Load() }

// view is the ring and liveness of the moment.
type view struct {
	self string
	ring *Ring
	live map[string]bool
	n    int
	// everyone are the members holding the global rows: the storage
	// members and the masters, live or not.
	everyone []string
	// masterSet are the members holding the master tables' rows: this one
	// if it holds the hub CA key, and the others that say they are
	// masters, live or not. A row goes to one only once it proved the key
	// (call).
	masterSet []string
	// leftMasters are the masters that left the gossip, still members: the
	// master rows are hinted to them.
	leftMasters []string
	// syncing are the storage members still catching up after their
	// promotion: on the ring for writes, last for reads.
	syncing map[string]bool
	// masters are the other members that say they are masters.
	masters map[string]bool
	// suspected are the members the gossip has alive or suspect, taken as
	// down only because a request to them failed a moment ago
	// (markSuspect): they are not in live.
	suspected map[string]bool
	// liveMasters, set by replicate, are the other masters live as a write
	// began: a critical global row needs one's ack, even if they fail.
	liveMasters []string
}

// view returns the current view: the ring over the storage members not
// gone for good (dead ones stay on it, so a crash moves no data), and the
// members reachable now.
func (r *Replicator) view() view {
	members := r.cfg.Peers.Members()
	local := r.local.Load()
	var ids []string
	everyone := []string{r.cfg.NodeID}
	var masterSet []string
	if r.holdsKey() {
		masterSet = append(masterSet, r.cfg.NodeID)
	}
	live := map[string]bool{r.cfg.NodeID: true}
	syncing := map[string]bool{}
	masters := map[string]bool{}
	suspected := map[string]bool{}
	var leftMasters []string
	if local.storage {
		ids = append(ids, r.cfg.NodeID)
		if local.syncing {
			syncing[r.cfg.NodeID] = true
		}
	}
	for _, m := range members {
		if m.ID == r.cfg.NodeID || !m.Roles.Gossips() {
			continue
		}
		if m.State == MemberLeft {
			if m.Roles.Has(RoleMaster) {
				leftMasters = append(leftMasters, m.ID)
			}
			continue
		}
		everyone = append(everyone, m.ID)
		if m.Roles.Has(RoleMaster) {
			masters[m.ID] = true
			masterSet = append(masterSet, m.ID)
		}
		if m.State == MemberAlive || m.State == MemberSuspect {
			// The gossip found the cluster: the ring is not this member
			// alone any more.
			r.seeking.Store(false)
			r.alone.Store(false)
			if r.suspected(m.ID) {
				suspected[m.ID] = true
			} else {
				live[m.ID] = true
			}
		}
		if m.Roles.Has(RoleStorage) {
			ids = append(ids, m.ID)
			if m.Syncing {
				syncing[m.ID] = true
			}
		}
	}
	slices.Sort(everyone)
	everyone = slices.Compact(everyone)
	slices.Sort(masterSet)
	masterSet = slices.Compact(masterSet)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	key := strings.Join(ids, ",")
	r.ringMu.Lock()
	if key != r.ringKey || r.ring == nil {
		r.ring, r.ringKey = NewRing(ids), key
		r.forgetSynced()
	}
	ring := r.ring
	r.ringMu.Unlock()
	n := r.cfg.Replicas
	if n == 0 {
		n = 2
	}
	n = max(1, min(n, ring.Size()))
	return view{
		self: r.cfg.NodeID, ring: ring, live: live, n: n, everyone: everyone, masterSet: masterSet,
		syncing: syncing, masters: masters, leftMasters: leftMasters, suspected: suspected,
	}
}

// N is the replication factor in effect.
func (r *Replicator) N() int { return r.view().n }

// targets returns where a write of bucket goes: the live members among the
// first N of its preference list, filled up to N with the next live ones
// (stand-ins for replicas that are down), and the replicas that are down.
func (v view) targets(bucket int) (live, down []string) {
	pref := v.ring.Preference(bucket)
	for i, m := range pref {
		switch {
		case i < v.n && v.live[m]:
			live = append(live, m)
		case i < v.n:
			down = append(down, m)
		case len(live) < v.n && v.live[m]:
			live = append(live, m)
		}
	}
	return live, down
}

// all returns every storage member, live and down: where a command that
// runs on every shard runs.
func (v view) all() (live, down []string) {
	return v.split(v.ring.Members())
}

// globals returns every member holding the global rows, live and down:
// the storage members and the masters, which read them locally.
func (v view) globals() (live, down []string) {
	return v.split(v.everyone)
}

func (v view) split(ms []string) (live, down []string) {
	for _, m := range ms {
		if v.live[m] {
			live = append(live, m)
		} else {
			down = append(down, m)
		}
	}
	return live, down
}

// mastersHolding returns every member holding the master tables' rows,
// live and down (view.masterSet).
func (v view) mastersHolding() (live, down []string) {
	return v.split(v.masterSet)
}

// placementTargets returns the targets of a row placed at p.
func (v view) placementTargets(p store.Placement) (live, down []string) {
	if p.Master {
		return v.mastersHolding()
	}
	if p.Global {
		return v.globals()
	}
	return v.targets(store.BucketOf(store.Token(p.Key)))
}

// noteProved records whether peer proved the hub CA key on a connection.
func (r *Replicator) noteProved(peer string, proved bool) {
	r.provedMu.Lock()
	defer r.provedMu.Unlock()
	if r.proved == nil {
		r.proved = map[string]bool{}
	}
	r.proved[peer] = proved
}

// provenMasters are the other live members that say they are masters and
// proved the hub CA key on the last connection that answered: a member that
// only says it is one neither counts nor holds anything back.
func (r *Replicator) provenMasters(v view) []string {
	return slices.DeleteFunc(v.otherLiveMasters(), func(m string) bool { return !r.provedLast(m) })
}

// unproved reports whether peer answered on the last connection to it
// without proving the hub CA key.
func (r *Replicator) unproved(peer string) bool {
	r.provedMu.Lock()
	defer r.provedMu.Unlock()
	proved, known := r.proved[peer]
	return known && !proved
}

// provedLast reports whether peer proved the hub CA key on the last
// connection to it that answered.
func (r *Replicator) provedLast(peer string) bool {
	r.provedMu.Lock()
	defer r.provedMu.Unlock()
	return r.proved[peer]
}

// otherLiveMasters are the live members other than this one that say they
// are masters.
func (v view) otherLiveMasters() []string {
	var out []string
	for m := range v.masters {
		if m != v.self && v.live[m] {
			out = append(out, m)
		}
	}
	return out
}

// writeQuorum is W for a write of a row with n replicas, held by holders
// members in all (the storage members on the ring for a sharded row, every
// member holding the global rows for a global one), in a cluster of
// everyone members holding the global rows (view.everyone): min(2, n) for a
// critical one, else 1. A critical row takes W = 1 when the cluster has at
// most two members, so at most two hold it (#587): with one of the two down
// there is no stand-in to take a second copy, so the survivor writes it
// alone, waits for the other if it is live, and hints it otherwise; and,
// with no other member to reach, it is isolated after IsolationBound and
// fails closed. A third member, even one holding none of the row, keeps
// W = 2: a survivor that reaches it is never isolated.
func writeQuorum(critical bool, n, holders, everyone int) int {
	if critical && !survivorWrites(holders, everyone) {
		return min(2, n)
	}
	return 1
}

// survivorWrites reports whether a critical row that holders members hold,
// in a cluster of everyone members, is written by one of them alone when
// the other is down (writeQuorum).
func survivorWrites(holders, everyone int) bool { return holders <= 2 && everyone <= 2 }

// majority is W for a write that needs a strict majority of its n replicas
// (store.Route.Majority): two such writes always share a replica.
func majority(n int) int { return n/2 + 1 }

// masterQuorum returns the masters a Majority command counts (#387), sorted:
// this member, which holds the hub CA key, and the other members that say
// they are masters, live or down, but those that answered without proving
// the key, as they are none; and W, a strict majority of them. A master that
// left the gossip is off it, as a storage member that left is off the ring.
func (r *Replicator) masterQuorum(v view) (masters []string, w int) {
	masters = slices.DeleteFunc(slices.Clone(v.masterSet), func(m string) bool { return m != v.self && r.unproved(m) })
	return masters, majority(len(masters))
}

// checkMajority refuses a Majority command unless a strict majority of the
// masters (masterQuorum) is live. A member that has not found its cluster
// (seeking, or started alone) reaches no majority.
func (r *Replicator) checkMajority(cmd store.Command, v view) error {
	if r.seeking.Load() || r.alone.Load() {
		return fmt.Errorf("apply %s: this member has not found the rest of its cluster: %w", cmd.Op(), store.ErrNoMajority)
	}
	masters, w := r.masterQuorum(v)
	live := 0
	for _, m := range masters {
		if v.live[m] {
			live++
		}
	}
	if live < w {
		return fmt.Errorf("apply %s: %d of %d masters reachable, %d needed: %w",
			cmd.Op(), live, len(masters), w, store.ErrNoMajority)
	}
	return nil
}

// errUnreachable marks a member that could not be reached: its writes go
// to hints.
var errUnreachable = errors.New("member unreachable")

// Apply implements store.Applier. A command creating a master-owned row is
// owned by this member, and one using such a row is refused unless this
// member owns it (store.OwnedBy, owned.go).
func (r *Replicator) Apply(ctx context.Context, cmd store.Command) (store.Result, error) {
	cmd = store.OwnedBy(cmd, r.cfg.NodeID)
	if c, ok := cmd.(store.CloseOwnedRows); ok {
		return r.closeOwned(ctx, c)
	}
	if key, owner, ok := store.OwnedCreate(cmd); ok && owner == r.cfg.NodeID {
		// Kept before the row exists: a use of it needs the record.
		if err := r.uses.recordCreated(ctx, key, cmd); err != nil {
			return store.Result{}, fmt.Errorf("apply %s: %w", cmd.Op(), err)
		}
	}
	if key, ok := store.OwnedUse(cmd); ok {
		return r.applyOwned(ctx, key, cmd)
	}
	return r.applyRouted(ctx, cmd)
}

// applyRouted applies cmd where its route says.
func (r *Replicator) applyRouted(ctx context.Context, cmd store.Command) (store.Result, error) {
	route, err := store.RouteOf(cmd)
	if err != nil {
		return store.Result{}, err
	}
	v := r.view()
	switch route.Kind {
	case store.RouteEvery:
		live, _ := v.all()
		results := make([]store.Result, len(live))
		errs := make([]error, len(live))
		var wg sync.WaitGroup
		for i, m := range live {
			wg.Go(func() { results[i], errs[i] = r.applyOn(ctx, m, cmd) })
		}
		wg.Wait()
		if err := firstDomainError(errs); err != nil {
			return store.Result{}, err
		}
		// A critical one is not done until some member applied it.
		if route.Critical && !slices.Contains(errs, nil) {
			return store.Result{}, fmt.Errorf("apply %s: no storage member reachable: %w", cmd.Op(), store.ErrUnavailable)
		}
		return store.MergeResults(cmd, results), nil
	case store.RouteSplit:
		parts, err := store.SplitCommand(cmd, func(key string) string {
			return v.coordinator(store.BucketOf(store.Token(key)))
		})
		if err != nil {
			return store.Result{}, err
		}
		var results []store.Result
		for m, part := range parts {
			if m == "" {
				return store.Result{}, fmt.Errorf("apply %s: no live replica: %w", cmd.Op(), store.ErrUnavailable)
			}
			res, err := r.applyOn(ctx, m, part)
			if err != nil {
				return store.Result{}, err
			}
			results = append(results, res)
		}
		return store.MergeResults(cmd, results), nil
	case store.RouteGlobal:
		if route.First && r.holdsKey() {
			return r.applyOnFirstMaster(ctx, cmd, route, v)
		}
		return r.applyHere(ctx, cmd, route, v)
	}
	// RouteKey: on this member if it takes the write, else forwarded to
	// the first live one that does.
	live, _ := v.targets(store.BucketOf(store.Token(route.Key)))
	if slices.Contains(live, v.self) {
		return r.applyHere(ctx, cmd, route, v)
	}
	if len(live) < writeQuorum(route.Critical, v.n, v.ring.Size(), len(v.everyone)) {
		return store.Result{}, fmt.Errorf("apply %s: %d of %d replicas reachable: %w", cmd.Op(), len(live), v.n, store.ErrUnavailable)
	}
	var lastErr error
	for _, m := range live {
		res, err := r.applyOn(ctx, m, cmd)
		if err == nil || !errors.Is(err, errUnreachable) {
			return res, err
		}
		lastErr = err
	}
	return store.Result{}, fmt.Errorf("apply %s: %w: %w", cmd.Op(), lastErr, store.ErrUnavailable)
}

// applyOnFirstMaster applies a First command of the master tables (a runbook
// run's save, #387) on the first live master, in name order, that proves the
// hub CA key: of two such commands from two masters, one master runs both,
// in turn. A member is sent the command only once it proved the key on a
// connection (a hello goes first to one not asked yet), so a storage member
// that says it is a master is never the one that decides, nor learns the
// command. One that cannot be reached, or proves nothing, is passed over;
// this master, last of all, applies it itself.
func (r *Replicator) applyOnFirstMaster(ctx context.Context, cmd store.Command, route store.Route, v view) (store.Result, error) {
	masters, _ := r.masterQuorum(v)
	var b []byte
	for _, m := range masters {
		if m == v.self {
			return r.applyHere(ctx, cmd, route, v)
		}
		if !v.live[m] {
			continue
		}
		if !r.provedLast(m) {
			hctx, cancel := context.WithTimeout(ctx, r.cfg.QuickTimeout)
			_, err := r.call(hctx, m, apRequest{Op: opHello})
			cancel()
			if err != nil || !r.provedLast(m) {
				continue
			}
		}
		if b == nil {
			var err error
			if b, err = store.EncodeCommand(cmd); err != nil {
				return store.Result{}, err
			}
		}
		// It applies it and waits for a majority of the masters.
		actx, cancel := context.WithTimeout(ctx, 3*r.cfg.QuickTimeout)
		resp, err := r.call(actx, m, apRequest{Op: opApply, Cmd: b})
		cancel()
		switch {
		case errors.Is(err, errUnreachable) || errors.Is(err, errNotMaster):
			continue
		case err != nil:
			if st := r.store(); st != nil && store.IsDomainError(err) {
				// Refused (a save from a version the run moved past): this
				// master's copy may be what is behind, so it reads it again
				// on the next try.
				r.refresh(ctx, st, cmd, route, v)
			}
			return store.Result{}, err
		case !resp.fromMaster:
			continue // its answer is no master's
		case resp.Result == nil:
			return store.Result{}, nil
		}
		return *resp.Result, nil
	}
	return r.applyHere(ctx, cmd, route, v)
}

// coordinator is the member a write of bucket runs on: this one if it is a
// target, else the first live target; "" if there is none.
func (v view) coordinator(bucket int) string {
	live, _ := v.targets(bucket)
	if slices.Contains(live, v.self) {
		return v.self
	}
	if len(live) == 0 {
		return ""
	}
	return live[0]
}

// firstDomainError returns the first error of errs that is not a member
// being unreachable: a write every member runs succeeds on those it
// reaches.
func firstDomainError(errs []error) error {
	for _, err := range errs {
		if err != nil && !errors.Is(err, errUnreachable) {
			return err
		}
	}
	return nil
}

// applyOn applies cmd on member m, which then replicates it.
func (r *Replicator) applyOn(ctx context.Context, m string, cmd store.Command) (store.Result, error) {
	if m == r.cfg.NodeID {
		route, err := store.RouteOf(cmd)
		if err != nil {
			return store.Result{}, err
		}
		return r.applyHere(ctx, cmd, route, r.view())
	}
	b, err := store.EncodeCommand(cmd)
	if err != nil {
		return store.Result{}, err
	}
	// The member applies it and may wait for its replicas: two quick rounds.
	actx, cancel := context.WithTimeout(ctx, 3*r.cfg.QuickTimeout)
	defer cancel()
	resp, err := r.call(actx, m, apRequest{Op: opApply, Cmd: b})
	if err != nil {
		return store.Result{}, err
	}
	if resp.Result == nil {
		return store.Result{}, nil
	}
	return *resp.Result, nil
}

// applyHere applies cmd to this member's database and replicates the rows
// it wrote. A critical write first checks that W replicas are live, so it
// fails before writing anything when they are not. A Majority one needs a
// majority of the masters live, and to answer the refresh of the rows it
// reads (#387).
func (r *Replicator) applyHere(ctx context.Context, cmd store.Command, route store.Route, v view) (store.Result, error) {
	st := r.store()
	if st == nil {
		return store.Result{}, errors.New("replicator: no store bound")
	}
	if route.Kind == store.RouteGlobal && !r.holdsKey() {
		return store.Result{}, fmt.Errorf("apply %s: this member does not hold the hub CA key, and only a master writes "+
			"global rows: %w", cmd.Op(), errNotMaster)
	}
	if route.Critical {
		if r.seeking.Load() {
			return store.Result{}, fmt.Errorf("apply %s: this member has not found the cluster it joins yet: %w",
				cmd.Op(), store.ErrUnavailable)
		}
		// Each row's replicas on their own: a RouteKey command's one row, a
		// RouteSplit command's every row; a global row's are every member.
		keys := []string{route.Key}
		if route.Kind == store.RouteSplit {
			keys = store.SplitKeys(cmd)
		}
		for _, k := range keys {
			live, _ := v.globals()
			n, holders := len(v.everyone), len(v.everyone)
			if route.Kind == store.RouteKey || route.Kind == store.RouteSplit {
				live, _ = v.targets(store.BucketOf(store.Token(k)))
				n, holders = v.n, v.ring.Size()
			}
			if w := writeQuorum(true, n, holders, len(v.everyone)); len(live) < w {
				return store.Result{}, fmt.Errorf("apply %s: %d of %d replicas reachable, %d needed: %w",
					cmd.Op(), len(live), n, w, store.ErrUnavailable)
			}
		}
		// A global row also needs another master's ack when one is live
		// (writeGroup.needMaster): such a master is then among live, and
		// whether it proves the key only its answer tells (shortOf).
	}
	if route.Majority {
		if err := r.checkMajority(cmd, v); err != nil {
			return store.Result{}, err
		}
	}
	answered := r.refresh(ctx, st, cmd, route, v)
	if route.Majority && len(store.ReadsOf(cmd)) > 0 {
		if err := r.readMajority(cmd, v, answered); err != nil {
			return store.Result{}, err
		}
	}
	res, muts, err := st.ApplyLocalMutations(ctx, cmd)
	if err != nil {
		return store.Result{}, err
	}
	if store.Revokes(cmd) {
		r.announceRevocation(muts)
	}
	if route.Master && store.TakesAccess(cmd) {
		// Never refused: it reports how many masters took it.
		res.Reach = r.replicateRevocation(ctx, muts, v)
		return res, nil
	}
	if err := r.replicate(ctx, muts, route, v); err != nil {
		return store.Result{}, fmt.Errorf("apply %s: %w", cmd.Op(), err)
	}
	return res, nil
}

// refresh merges here the newest copy, on the other live members that may
// hold them, of the rows cmd reads (store.ReadsOf), so a command this member
// applies decides on them and not on a copy it missed a write of. It is
// best effort: a member that does not answer within QuickTimeout is
// skipped, and its rows reach this one by hints and anti-entropy. It returns
// the members whose rows it merged.
func (r *Replicator) refresh(ctx context.Context, st *store.Store, cmd store.Command, route store.Route, v view) map[string]bool {
	reads := store.ReadsOf(cmd)
	if len(reads) == 0 {
		return nil
	}
	var peers []string
	switch {
	case route.Kind == store.RouteKey:
		peers = v.readOrder(store.BucketOf(store.Token(route.Key)))
	case route.Kind == store.RouteSplit:
		// One fetch per member holding some of the rows, for all it holds.
		for _, k := range store.SplitKeys(cmd) {
			for _, m := range v.readOrder(store.BucketOf(store.Token(k))) {
				if !slices.Contains(peers, m) {
					peers = append(peers, m)
				}
			}
		}
	case route.Master:
		// The master tables' rows are read on masters only (replauth.go):
		// one that answered without a proof is not asked.
		peers, _ = v.mastersHolding()
		peers = slices.DeleteFunc(peers, r.unproved)
	default:
		peers, _ = v.globals()
	}
	peers = slices.DeleteFunc(slices.Clone(peers), func(m string) bool { return m == v.self })
	answered := map[string]bool{}
	if len(peers) == 0 {
		return answered
	}
	got := make([][]store.Mutation, len(peers))
	ok := make([]bool, len(peers))
	var wg sync.WaitGroup
	for i, m := range peers {
		wg.Go(func() {
			qctx, cancel := context.WithTimeout(ctx, r.cfg.QuickTimeout)
			defer cancel()
			ms, err := r.fetchReads(qctx, m, reads)
			if err != nil {
				r.log.DebugContext(ctx, "fetch the rows a write reads", "op", cmd.Op(), "member", m, "err", err)
				return
			}
			got[i], ok[i] = ms, true
		})
	}
	wg.Wait()
	for i, ms := range got {
		if !ok[i] {
			continue
		}
		if len(ms) > 0 {
			store.SortMutations(ms)
			if err := st.Merge(ctx, ms); err != nil {
				r.log.WarnContext(ctx, "merge the rows a write reads", "op", cmd.Op(), "member", peers[i], "err", err)
				continue
			}
		}
		answered[peers[i]] = true
	}
	return answered
}

// readMajority refuses a Majority command unless a majority of the masters
// (masterQuorum), this one included, gave it the rows it reads: then it
// decides on the newest copy any earlier Majority write left, as that
// write's majority and this one share a master. A member counts only if it
// proved the hub CA key on the connection it answered on: a storage member
// that says it is a master has its rows dropped (fetch), and no say.
func (r *Replicator) readMajority(cmd store.Command, v view, answered map[string]bool) error {
	masters, w := r.masterQuorum(v)
	n := 0
	for _, m := range masters {
		if m == v.self || (answered[m] && r.provedLast(m)) {
			n++
		}
	}
	if n < w {
		return fmt.Errorf("apply %s: %d of %d masters answered, %d needed: %w", cmd.Op(), n, len(masters), w, store.ErrNoMajority)
	}
	return nil
}

// fetchReads reads on member m the rows reads name.
func (r *Replicator) fetchReads(ctx context.Context, m string, reads []store.Read) ([]store.Mutation, error) {
	var refs []store.RowRef
	for _, rd := range reads {
		if ref, ok := rd.Ref(); ok {
			refs = append(refs, ref)
			continue
		}
		rows, err := r.readOn(ctx, m, rd.KeysQuery(), rd.Args)
		if err != nil {
			return nil, err
		}
		for _, key := range rows.Vals {
			refs = append(refs, store.RowRef{Table: rd.Table, Key: key})
		}
	}
	if len(refs) == 0 {
		return nil, nil
	}
	return r.fetch(ctx, m, refs)
}

// replicate sends muts, written here, to the other members that take them.
// Replicas that are down get hints. A critical write waits for W - 1 other
// replicas of every row; any other is sent in the background. A replica
// that fails to take a critical write though the gossip still has it live
// (it died a moment ago) is treated as down: it gets a hint, and the rows
// go to the next live stand-in instead. A Majority write of the master
// tables waits a quick timeout for the other masters and needs a strict
// majority of them (masterQuorum), this one included, to take it and prove
// the hub CA key (#387).
func (r *Replicator) replicate(ctx context.Context, muts []store.Mutation, route store.Route, v view) error {
	if len(muts) == 0 {
		return nil
	}
	critical := route.Critical
	v.liveMasters = r.provenMasters(v)
	batches, hinted, groups, err := r.plan(ctx, muts, critical, v)
	if err != nil {
		return err
	}
	for t, ms := range hinted {
		r.hint(t, ms)
	}
	if route.Master {
		took := r.sendMaster(ctx, batches, 0)
		if !route.Majority {
			return nil
		}
		masters, w := r.masterQuorum(v)
		n := 0
		for _, m := range masters {
			if m == v.self || took[m] {
				n++
			}
		}
		if n < w {
			return fmt.Errorf("%d of %d masters took a majority write, %d needed: %w", n, len(masters), w, store.ErrNoMajority)
		}
		return nil
	}
	if !critical {
		for t, ms := range batches {
			r.enqueue(func(ctx context.Context) {
				resp, err := r.call(ctx, t, apRequest{Op: opMerge, Muts: ms})
				if err != nil {
					r.log.DebugContext(ctx, "replicate: hinted", "member", t, "err", err)
					r.hint(t, ms)
					return
				}
				r.hintWithheld(t, resp)
			}, func() { r.hint(t, ms) })
		}
		return nil
	}
	acked := map[string]bool{v.self: true}
	failed := map[string]bool{}
	// masterAcked are the members that took it and proved they hold the
	// hub CA key.
	masterAcked := map[string]bool{v.self: true}
	for round := 0; ; round++ {
		r.sendCritical(ctx, batches, acked, failed, masterAcked)
		err := shortOf(groups, acked, masterAcked)
		if err == nil || round == 1 || len(failed) == 0 {
			return err
		}
		// Once more, with the members that failed as down.
		live := maps.Clone(v.live)
		for m := range failed {
			delete(live, m)
		}
		v.live = live
		if len(v.everyone) <= 2 {
			// Of two holders, the other master died as the write went: it
			// got a hint, and this one writes alone (#587).
			v.liveMasters = slices.DeleteFunc(slices.Clone(v.liveMasters), func(m string) bool { return failed[m] })
		}
		if batches, _, groups, err = r.plan(ctx, muts, critical, v); err != nil {
			return err
		}
		for t := range batches {
			if acked[t] || failed[t] {
				delete(batches, t)
			}
		}
	}
}

// shortOf returns ErrUnavailable if a row has fewer than W acks, or if a
// global row that needs another master has none (masterAcked) while one of
// them has not answered.
func shortOf(groups []writeGroup, acked, masterAcked map[string]bool) error {
	for _, g := range groups {
		if len(g.masters) > 0 && !slices.ContainsFunc(g.masters, func(t string) bool { return masterAcked[t] }) &&
			slices.ContainsFunc(g.masters, func(t string) bool { return !acked[t] }) {
			return fmt.Errorf("no other master took a critical global write: %w", store.ErrUnavailable)
		}
		n := 0
		for _, t := range g.live {
			if acked[t] {
				n++
			}
		}
		if n < g.w {
			return fmt.Errorf("%d of %d replicas took a critical write: %w", n, g.w, store.ErrUnavailable)
		}
	}
	return nil
}

// writeGroup is the live targets of one row and how many must take it.
type writeGroup struct {
	live []string
	w    int
	// masters, for a critical global row, are the other members that said
	// they were masters, live as the write began (view.liveMasters): one of them
	// must take it and prove it holds the hub CA key, as the storage members
	// never hand a global row on (replauth.go). One that takes it without a
	// proof is no master, and does not count.
	masters []string
}

// plan returns, for muts written here, the rows to send to each other live
// target, the rows to hint to each replica that is down, and each row's
// targets and W. Every target of a child row (a certificate) gets its
// parent (the device) first: a stand-in may never have held it, and an
// owner may not hold it yet, its copy still in a hint or in the
// background replication of the parent's write (#370).
func (r *Replicator) plan(ctx context.Context, muts []store.Mutation, critical bool, v view) (batches, hinted map[string][]store.Mutation, groups []writeGroup, err error) {
	batches, hinted = map[string][]store.Mutation{}, map[string][]store.Mutation{}
	parents := map[string][]store.RowRef{}
	master := r.holdsKey()
	for _, m := range muts {
		p, err := m.Placement()
		if err != nil {
			return nil, nil, nil, err
		}
		if p.Global && !master {
			// A member without the key sends no global row: the others
			// would refuse them from it (replauth.go).
			continue
		}
		live, down := v.placementTargets(p)
		n, holders := v.n, v.ring.Size()
		switch {
		case p.Master:
			n, holders = len(v.masterSet), len(v.masterSet)
		case p.Global:
			n, holders = len(v.everyone), len(v.everyone)
		}
		g := writeGroup{live: live, w: writeQuorum(critical, n, holders, len(v.everyone))}
		if critical && p.Global {
			g.masters = v.liveMasters
		}
		groups = append(groups, g)
		ref, hasParent := m.ParentRef()
		for _, t := range live {
			if t == v.self {
				continue
			}
			batches[t] = append(batches[t], m)
			if hasParent {
				parents[t] = append(parents[t], ref)
			}
		}
		for _, t := range down {
			hinted[t] = append(hinted[t], m)
		}
		if p.Master {
			// A master that left the gossip is still one: it gets them
			// when it is back.
			for _, t := range v.leftMasters {
				hinted[t] = append(hinted[t], m)
			}
		}
	}
	for t, refs := range parents {
		ps, err := r.store().ReadRows(ctx, refs)
		if err != nil {
			return nil, nil, nil, err
		}
		batches[t] = append(ps, batches[t]...)
	}
	return batches, hinted, groups, nil
}

// sendCritical sends each batch and waits: a member that takes it goes in
// acked; one that does not gets a hint and goes in failed.
func (r *Replicator) sendCritical(ctx context.Context, batches map[string][]store.Mutation, acked, failed, masterAcked map[string]bool) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	for t, ms := range batches {
		wg.Go(func() {
			qctx, cancel := context.WithTimeout(ctx, r.cfg.QuickTimeout)
			defer cancel()
			resp, err := r.call(qctx, t, apRequest{Op: opMerge, Muts: ms})
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				r.log.WarnContext(ctx, "replicate a critical write: hinted", "member", t, "err", err)
				r.hint(t, ms)
				failed[t] = true
				return
			}
			acked[t] = true
			masterAcked[t] = resp.fromMaster
			r.hintWithheld(t, resp)
		})
	}
	wg.Wait()
}

// sendMaster sends each batch of a master command's rows and waits a quick
// timeout for the answers, so the other live masters have them by the time
// it returns; it needs no ack (#384). A member that does not take them, or
// is sent none for want of a proof, gets a hint.
//
// A member that fails is tried again, every revokeRetry, for up to retry:
// a revocation is worth a few seconds of waiting before it lives on fewer
// masters. It returns the members that took the rows and proved the key.
func (r *Replicator) sendMaster(ctx context.Context, batches map[string][]store.Mutation, retry time.Duration) map[string]bool {
	var mu sync.Mutex
	took := map[string]bool{}
	deadline := time.Now().Add(retry)
	var wg sync.WaitGroup
	for t, ms := range batches {
		wg.Go(func() {
			for {
				qctx, cancel := context.WithTimeout(ctx, r.cfg.QuickTimeout)
				resp, err := r.call(qctx, t, apRequest{Op: opMerge, Muts: ms})
				cancel()
				if err == nil {
					r.hintWithheld(t, resp)
					mu.Lock()
					took[t] = resp.fromMaster && len(resp.withheld) == 0
					mu.Unlock()
					return
				}
				if ctx.Err() != nil || time.Now().Add(revokeRetry).After(deadline) {
					r.log.DebugContext(ctx, "replicate a master write: hinted", "member", t, "err", err)
					r.hint(t, ms)
					return
				}
				select {
				case <-ctx.Done():
				case <-time.After(revokeRetry):
				}
			}
		})
	}
	wg.Wait()
	return took
}

// revokeWait is how long a write that takes access away tries the masters
// that do not take it at once; revokeRetry how often.
const (
	revokeWait  = 3 * time.Second
	revokeRetry = 250 * time.Millisecond
)

// replicateRevocation sends a write that takes access away (a sign-out, a
// revocation, a password reset) to the other members holding its rows,
// waiting up to revokeWait for the masters, and hints it to the others. It
// is never refused (#384): it returns how many masters, this one included,
// hold it now, of how many masters there are (those down or that left the
// gossip included, not those that answered without a proof).
func (r *Replicator) replicateRevocation(ctx context.Context, muts []store.Mutation, v view) *store.Reach {
	// A master the gossip has alive, taken as down only because a request
	// to it failed a moment ago, is tried for revokeWait as well: else a
	// revocation right after a master stopped answering for a moment never
	// waits for it. One the gossip has dead is hinted at once.
	if len(v.suspected) > 0 {
		v.live = maps.Clone(v.live)
		for m := range v.suspected {
			if v.masters[m] {
				v.live[m] = true
			}
		}
	}
	batches, hinted, _, err := r.plan(ctx, muts, false, v)
	if err != nil {
		r.log.WarnContext(ctx, "replicate a revocation: kept here, the others get it by anti-entropy", "err", err)
		masters := slices.Compact(slices.Sorted(slices.Values(slices.Concat(v.masterSet, v.leftMasters))))
		return &store.Reach{Applied: 1, Of: max(1, len(slices.DeleteFunc(masters, func(m string) bool {
			return m != v.self && r.unproved(m)
		})))}
	}
	for t, ms := range hinted {
		r.hint(t, ms)
	}
	took := r.sendMaster(ctx, batches, revokeWait)
	masters := slices.Concat(v.masterSet, v.leftMasters)
	reach := &store.Reach{}
	for _, m := range slices.Compact(slices.Sorted(slices.Values(masters))) {
		switch {
		case m == v.self:
			reach.Applied++
		case r.unproved(m):
			continue // no master: it said it was one, and proved nothing
		case took[m]:
			reach.Applied++
		}
		reach.Of++
	}
	return reach
}

// Bounds of the master rows kept for a member that does not prove the hub
// CA key: past maxStrikes answers without a proof since its last one, none
// is kept for it any more; and no more than maxWithheldHints hints, or
// maxWithheldBytes of them, wait for it. A master that proves the key
// again gets the rows dropped by anti-entropy.
const (
	maxStrikes       = 20
	maxWithheldHints = 1000
	maxWithheldBytes = 8 << 20
)

// hintWithheld keeps for member t the master rows call did not send it, as
// it did not prove the hub CA key: they are not delivered. It keeps them
// within the bounds above.
func (r *Replicator) hintWithheld(t string, resp apResponse) {
	if len(resp.withheld) == 0 || !r.keepWithheld(t) {
		return
	}
	r.hint(t, resp.withheld)
}

// keepWithheld counts an answer without a proof from t, and reports
// whether master rows withheld from t are still kept for it.
func (r *Replicator) keepWithheld(t string) bool {
	r.strikesMu.Lock()
	r.strikes[t]++
	k := r.strikes[t]
	r.strikesMu.Unlock()
	if k > maxStrikes {
		if k == maxStrikes+1 {
			r.log.Warn("a member answers as no master again and again: the rows only masters hold are kept for it no more",
				"member", t, "answers", k)
		}
		return false
	}
	if r.cfg.Hints == nil {
		return false
	}
	n, size, err := r.cfg.Hints.Usage(context.Background(), t)
	if err != nil || n >= maxWithheldHints || size >= maxWithheldBytes {
		r.log.Warn("too many hints wait for a member that did not prove the hub CA key: the rows only masters hold are not kept",
			"member", t, "hints", n, "bytes", size, "err", err)
		return false
	}
	return true
}

// clearStrikes forgets t's answers without a proof: it proved the key.
func (r *Replicator) clearStrikes(t string) {
	r.strikesMu.Lock()
	delete(r.strikes, t)
	r.strikesMu.Unlock()
}

// hint keeps ms for member t.
func (r *Replicator) hint(t string, ms []store.Mutation) {
	if r.cfg.Hints == nil {
		return
	}
	if err := r.cfg.Hints.Add(t, ms); err != nil {
		r.log.Warn("keep a hint", "member", t, "err", err)
	}
}

// enqueue runs job in the background; full, it runs full instead.
func (r *Replicator) enqueue(job func(context.Context), full func()) {
	select {
	case r.jobs <- job:
	default:
		if full != nil {
			full()
		}
	}
}

// Holds implements store.Shards: this member reads its own copy of the
// rows it holds, unless it is still catching up after its promotion.
func (r *Replicator) Holds(key string) bool {
	v := r.view()
	return !v.syncing[v.self] && slices.Contains(v.ring.Owners(store.BucketOf(store.Token(key)), v.n), v.self)
}

// readOrder is where a read of bucket is tried: its live replicas in
// preference order, this member first, then the other live members (which
// may hold rows as stand-ins), and last the replicas still catching up
// after their promotion.
func (v view) readOrder(bucket int) []string {
	pref := v.ring.Preference(bucket)
	var out, late []string
	for i, m := range pref {
		switch {
		case !v.live[m] || i >= v.n:
		case v.syncing[m]:
			late = append(late, m)
		default:
			out = append(out, m)
		}
	}
	if i := slices.Index(out, v.self); i > 0 {
		out = append([]string{v.self}, slices.Delete(out, i, i+1)...)
	}
	for i, m := range pref {
		if v.live[m] && i >= v.n {
			out = append(out, m)
		}
	}
	return append(out, late...)
}

// ReadKey implements store.Shards.
func (r *Replicator) ReadKey(ctx context.Context, key, query string, args store.Values) (store.Rows, error) {
	v := r.view()
	lastErr := store.ErrUnavailable
	for _, m := range v.readOrder(store.BucketOf(store.Token(key))) {
		rows, err := r.readOn(ctx, m, query, args)
		if err == nil {
			return rows, nil
		}
		if !noAnswer(err) {
			return store.Rows{}, err
		}
		lastErr = err
	}
	return store.Rows{}, fmt.Errorf("read: no replica reachable: %w: %w", lastErr, store.ErrUnavailable)
}

// ReadReplicas implements store.Shards.
func (r *Replicator) ReadReplicas(ctx context.Context, key, query string, args store.Values) ([]store.Rows, error) {
	v := r.view()
	order := v.readOrder(store.BucketOf(store.Token(key)))
	out := make([]store.Rows, len(order))
	errs := make([]error, len(order))
	var wg sync.WaitGroup
	for i, m := range order {
		wg.Go(func() { out[i], errs[i] = r.readOn(ctx, m, query, args) })
	}
	wg.Wait()
	var rows []store.Rows
	lastErr := store.ErrUnavailable
	for i, err := range errs {
		if err != nil {
			if !noAnswer(err) {
				return nil, err
			}
			lastErr = err
			continue
		}
		rows = append(rows, out[i])
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("read: no replica reachable: %w: %w", lastErr, store.ErrUnavailable)
	}
	return rows, nil
}

// noAnswer reports whether a read on a member failed without an answer:
// the member could not be reached, or refused this one as not a member
// because its gossip has not learned this one yet (it just started). The
// read goes on with the other replicas.
func noAnswer(err error) bool {
	return errors.Is(err, errUnreachable) || errors.Is(err, errNotMember)
}

func (r *Replicator) readOn(ctx context.Context, m, query string, args store.Values) (store.Rows, error) {
	if m == r.cfg.NodeID {
		return r.store().ReadLocal(ctx, query, args)
	}
	resp, err := r.call(ctx, m, apRequest{Op: opRead, Query: query, Args: args})
	if err != nil {
		return store.Rows{}, err
	}
	if resp.Rows == nil {
		return store.Rows{Member: m}, nil
	}
	resp.Rows.Member = m
	return *resp.Rows, nil
}

// ReadAll implements store.Shards: it reads on every live storage member,
// and fails unless those that answered hold a replica of every bucket.
func (r *Replicator) ReadAll(ctx context.Context, query string, args store.Values) ([]store.Rows, error) {
	v := r.view()
	live, _ := v.all()
	out := make([]store.Rows, len(live))
	errs := make([]error, len(live))
	var wg sync.WaitGroup
	for i, m := range live {
		wg.Go(func() { out[i], errs[i] = r.readOn(ctx, m, query, args) })
	}
	wg.Wait()
	answered := map[string]bool{}
	var rows []store.Rows
	for i, err := range errs {
		if err != nil {
			if !noAnswer(err) {
				return nil, err
			}
			continue
		}
		if !v.syncing[live[i]] {
			answered[live[i]] = true
		}
		rows = append(rows, out[i])
	}
	for _, seg := range v.ring.Segments() {
		if !slices.ContainsFunc(v.ring.Owners(seg.Start, v.n), func(m string) bool { return answered[m] }) {
			return nil, fmt.Errorf("read: no replica of buckets %d-%d reachable: %w", seg.Start, seg.End-1, store.ErrUnavailable)
		}
	}
	return rows, nil
}

// Repair implements store.Shards: in the background, the rows refs name are
// read on every live member, and the newest version of each is merged into
// all its replicas.
func (r *Replicator) Repair(refs []store.RowRef) {
	r.enqueue(func(ctx context.Context) {
		if err := r.repair(ctx, refs); err != nil {
			r.log.DebugContext(ctx, "read repair", "err", err)
		}
	}, nil)
}

func (r *Replicator) repair(ctx context.Context, refs []store.RowRef) error {
	v := r.view()
	live, _ := v.globals()
	var muts []store.Mutation
	for _, m := range live {
		ms, err := r.fetch(ctx, m, refs)
		if err != nil {
			continue
		}
		muts = append(muts, ms...)
	}
	if !r.holdsKey() {
		muts = withoutGlobal(muts)
	}
	batches := map[string][]store.Mutation{}
	for _, m := range muts {
		p, err := m.Placement()
		if err != nil {
			return err
		}
		targets, _ := v.placementTargets(p)
		for _, t := range targets {
			batches[t] = append(batches[t], m)
		}
	}
	for t, ms := range batches {
		if err := r.mergeOn(ctx, t, ms); err != nil {
			r.log.DebugContext(ctx, "read repair", "member", t, "err", err)
		}
	}
	return nil
}

// fetch reads the rows refs name on member m.
func (r *Replicator) fetch(ctx context.Context, m string, refs []store.RowRef) ([]store.Mutation, error) {
	if m == r.cfg.NodeID {
		return r.store().ReadRows(ctx, refs)
	}
	resp, err := r.call(ctx, m, apRequest{Op: opFetch, Refs: refs})
	if err != nil {
		return nil, err
	}
	if !resp.fromMaster && hasGlobal(resp.Muts) {
		// Only a master writes them: another member's copy is not taken,
		// whatever its version (replauth.go).
		r.log.DebugContext(ctx, "dropped the global rows of a member that did not prove it holds the hub CA key", "member", m)
		return withoutGlobal(resp.Muts), nil
	}
	return resp.Muts, nil
}

// mergeOn merges ms into member m's database.
func (r *Replicator) mergeOn(ctx context.Context, m string, ms []store.Mutation) error {
	if len(ms) == 0 {
		return nil
	}
	if m == r.cfg.NodeID {
		return r.mergeHere(ctx, ms)
	}
	_, err := r.call(ctx, m, apRequest{Op: opMerge, Muts: ms})
	return err
}

// mergeHere merges ms into this member's database. A member that holds no
// hub CA key holds no master rows: it drops them.
func (r *Replicator) mergeHere(ctx context.Context, ms []store.Mutation) error {
	if !r.holdsKey() {
		ms = withoutMaster(ms)
	}
	if len(ms) == 0 {
		return nil
	}
	ms = slices.Clone(ms)
	store.SortMutations(ms)
	return r.store().Merge(ctx, ms)
}

// Run delivers hints, runs anti-entropy and the tombstone GC, and works the
// background jobs until ctx ends.
func (r *Replicator) Run(ctx context.Context) error {
	r.ctx.Store(&ctx)
	r.closeMasterRows()
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case job := <-r.jobs:
					jctx, cancel := context.WithTimeout(ctx, r.cfg.RequestTimeout)
					job(jctx)
					cancel()
				}
			}
		})
	}
	wg.Go(func() {
		// At the start, and each time it is asked (promotion, a read kept
		// waiting): a master compares the rows only masters hold with the
		// others before it reads its own.
		for {
			r.pullMasterRows(ctx)
			select {
			case <-ctx.Done():
				return
			case <-r.pullMaster:
			}
		}
	})
	wg.Go(func() { r.every(ctx, r.cfg.HintsEvery, r.deliverHints) })
	wg.Go(func() { r.every(ctx, r.cfg.AntiEntropyEvery, r.antiEntropy) })
	wg.Go(func() { r.every(ctx, r.cfg.GCEvery, r.gc) })
	wg.Wait()
	r.closePool()
	return nil
}

// every runs fn now and then every d until ctx ends.
func (r *Replicator) every(ctx context.Context, d time.Duration, fn func(context.Context)) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		fn(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// gc drops the tombstones older than store.TombstoneTTL.
func (r *Replicator) gc(ctx context.Context) {
	st := r.store()
	if st == nil {
		return
	}
	n, err := st.GCTombstones(ctx, r.cfg.Now())
	if err != nil {
		r.log.WarnContext(ctx, "tombstone gc", "err", err)
		return
	}
	if n > 0 {
		r.log.InfoContext(ctx, "dropped old tombstones", "count", n)
	}
}

// deliverHints sends the hints of every live member.
func (r *Replicator) deliverHints(ctx context.Context) {
	h := r.cfg.Hints
	if h == nil {
		return
	}
	members, err := h.Members(ctx)
	if err != nil {
		r.log.WarnContext(ctx, "read hints", "err", err)
		return
	}
	v := r.view()
	for _, m := range members {
		if !v.live[m] || m == v.self {
			continue
		}
		for ctx.Err() == nil {
			ids, ms, err := h.Take(ctx, m, hintBatch)
			if err != nil || len(ids) == 0 {
				break
			}
			if !r.holdsKey() {
				// Kept while this member was a master: the others take
				// global rows from masters only, and have them from one.
				ms = withoutGlobal(ms)
			}
			resp, err := r.call(ctx, m, apRequest{Op: opMerge, Muts: ms})
			if err != nil {
				r.log.DebugContext(ctx, "deliver hints", "member", m, "err", err)
				break
			}
			if len(resp.withheld) > 0 {
				// m did not prove the hub CA key: its master rows wait, in
				// place, for a connection on which it does, unless it
				// answered so too often.
				kept := resp.withheld
				if !r.keepWithheld(m) {
					kept = nil
				}
				if err := h.Replace(ctx, ids, kept); err != nil {
					r.log.WarnContext(ctx, "keep the hints not delivered", "err", err)
				}
				break
			}
			if err := h.Delete(ctx, ids); err != nil {
				r.log.WarnContext(ctx, "delete delivered hints", "err", err)
				break
			}
			r.log.DebugContext(ctx, "delivered hints", "member", m, "count", len(ms))
		}
	}
}

// Requests between members.
const (
	opApply  = "apply"
	opMerge  = "merge"
	opRead   = "read"
	opTree   = "tree"
	opLeaves = "leaves"
	opRows   = "rows"
	opFetch  = "fetch"
	// opHello carries the proofs of a new connection and nothing else: sent
	// before master rows, which go only to a peer that proved the key.
	opHello = "hello"
)

type apRequest struct {
	Op      string           `json:"op"`
	Cmd     json.RawMessage  `json:"cmd,omitempty"`
	Muts    []store.Mutation `json:"muts,omitempty"`
	Query   string           `json:"query,omitempty"`
	Args    store.Values     `json:"args,omitempty"`
	Space   store.Space      `json:"space,omitempty"`
	Ranges  []bucketRange    `json:"ranges,omitempty"`
	Buckets []int            `json:"buckets,omitempty"`
	Refs    []store.RowRef   `json:"refs,omitempty"`
	// Master, on the first request of a connection, proves the sender holds
	// the hub CA key (replauth.go).
	Master []byte `json:"master,omitempty"`
}

type apResponse struct {
	Error   *wireError        `json:"error,omitempty"`
	Result  *store.Result     `json:"result,omitempty"`
	Rows    *store.Rows       `json:"rows,omitempty"`
	Hashes  []uint64          `json:"hashes,omitempty"`
	Digests []store.RowDigest `json:"digests,omitempty"`
	Muts    []store.Mutation  `json:"muts,omitempty"`
	// Master, on the first answer on a connection, proves the member that
	// answers holds the hub CA key (replauth.go).
	Master []byte `json:"master,omitempty"`
	// fromMaster is set by call when the member that answered is this one
	// or proved it holds the hub CA key.
	fromMaster bool
	// withheld, set by call, are the master rows of a merge it did not send
	// to a member that did not prove the key: the caller keeps them.
	withheld []store.Mutation
}

// The store errors a member's answer carries beyond those of wireKinds.
var apKinds = map[string]error{
	"exists":       store.ErrExists,
	"skew":         hlc.ErrSkew,
	"no_route":     store.ErrNoRoute,
	"not_member":   errNotMember,
	"not_master":   errNotMaster,
	"cert_revoked": store.ErrCertRevoked,
}

// errNotMember refuses a replication request from a hub that is not a
// storage member or a master.
var errNotMember = errors.New("not a member of this cluster")

// errNotMaster refuses global rows, or a command to coordinate, from a
// member that did not prove it holds the hub CA key: only a master sends
// them (replauth.go). A member of a version before #382 proves nothing.
var errNotMaster = errors.New("only a master that proves it holds the hub CA key may send this " +
	"(a member of an older version proves nothing: upgrade it)")

func apWireError(err error) *wireError {
	for kind, target := range apKinds {
		if errors.Is(err, target) {
			return &wireError{Kind: kind, Message: err.Error()}
		}
	}
	return toWireError(err)
}

func apError(e *wireError) error {
	if target, ok := apKinds[e.Kind]; ok {
		return &kindError{msg: e.Message, target: target}
	}
	return e.toError()
}

// call sends req to member m and returns its answer. A member that cannot
// be reached fails with errUnreachable; its answer's error is returned as
// the store error it carries.
func (r *Replicator) call(ctx context.Context, m string, req apRequest) (apResponse, error) {
	if m == r.cfg.NodeID {
		resp := r.handle(ctx, m, true, req)
		resp.fromMaster = true
		if resp.Error != nil {
			return resp, apError(resp.Error)
		}
		return resp, nil
	}
	parent := ctx
	timeout := r.cfg.RequestTimeout
	if req.Op == opRead {
		timeout = r.cfg.QuickTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	unreachable := func(err error) (apResponse, error) {
		if !errors.Is(parent.Err(), context.Canceled) {
			// Not the caller giving up: the member is taken as down for a
			// while, and its other connections, likely dead too, dropped.
			r.markSuspect(m)
		}
		return apResponse{}, fmt.Errorf("%s: %w: %w", m, errUnreachable, err)
	}
	// A member that cannot be connected to in a quick timeout is down,
	// whatever the request may take once it is: a write forwarded to a
	// member cut off a moment ago costs that, not the request's timeout,
	// before the next target is tried.
	var (
		c        *replConn
		resp     apResponse
		withheld []store.Mutation
	)
	// A pooled connection may have been closed since it was pooled (a hub
	// CA rotation closes the connections of the old CA's certificates): its
	// request is sent again once, on a new connection. A merge or a read is
	// harmless again (a merge applies by its stamps); a command forwarded
	// for m to coordinate (opApply) is sent again only if it could not be
	// written, as m may have applied it.
	for tryPool := true; ; tryPool = false {
		dctx, dcancel := context.WithTimeout(ctx, r.cfg.QuickTimeout)
		var pooled bool
		var err error
		c, pooled, err = r.conn(dctx, m, tryPool)
		dcancel()
		if err != nil {
			return unreachable(err)
		}
		if pooled && req.Op == opApply {
			// A pooled connection skips the dial, the bound above: one to a
			// member whose network went away a moment ago takes the command
			// and never answers, and the forward would wait its whole
			// timeout before the next target is tried (#418). A hello in a
			// quick timeout proves the member is there first.
			_ = c.SetDeadline(time.Now().Add(r.cfg.QuickTimeout))
			var hello apResponse
			if _, err := r.roundTrip(c, m, apRequest{Op: opHello}, &hello); err != nil {
				_ = c.Close()
				if errors.Is(err, os.ErrDeadlineExceeded) {
					return unreachable(err)
				}
				// Closed since it was pooled: a new connection is dialed.
				continue
			}
		}
		d, _ := ctx.Deadline()
		_ = c.SetDeadline(d)
		sent := false
		out := req
		if hasMaster(out.Muts) {
			// Master rows go only to a peer that proved the key (replauth.go):
			// on a new connection, the proofs go first.
			if !c.proved {
				var hello apResponse
				if _, err = r.roundTrip(c, m, apRequest{Op: opHello}, &hello); err == nil && hello.Error != nil {
					err = apError(hello.Error)
				}
			}
			if err == nil && (!c.peerMaster || !r.saysMaster(m)) {
				r.log.DebugContext(ctx, "master rows not sent to a member that did not prove it holds the hub CA key", "member", m)
				withheld = onlyMaster(out.Muts)
				out.Muts = withoutMaster(out.Muts)
				if len(out.Muts) == 0 {
					_ = c.SetDeadline(time.Time{})
					r.putConn(m, c)
					return apResponse{withheld: withheld}, nil
				}
			}
		}
		if err == nil {
			sent, err = r.roundTrip(c, m, out, &resp)
		}
		if err == nil {
			resp.fromMaster = c.peerMaster && r.saysMaster(m)
			resp.withheld = withheld
			if resp.fromMaster {
				r.clearStrikes(m)
			}
			break
		}
		_ = c.Close()
		if !pooled || ctx.Err() != nil || (sent && req.Op == opApply) {
			return unreachable(err)
		}
		resp = apResponse{}
	}
	_ = c.SetDeadline(time.Time{})
	if resp.Error != nil && resp.Error.Kind == "not_member" {
		// The member hung up after refusing this one (ServeConn): a
		// pooled connection would fail the next request as unreachable.
		_ = c.Close()
	} else {
		r.putConn(m, c)
	}
	r.clearSuspect(m)
	r.touchContact()
	if resp.Error != nil {
		return resp, apError(resp.Error)
	}
	return resp, nil
}

// roundTrip sends req to member m on c and reads the answer into resp. The
// first request and answer on c carry the proofs of the hub CA key. sent
// reports whether req went.
func (r *Replicator) roundTrip(c *replConn, m string, req apRequest, resp *apResponse) (sent bool, err error) {
	if !c.proved {
		req.Master = r.proveMaster(proofDialer, bindingOf(c.Conn))
		c.keyed = req.Master != nil
	}
	if err := writeFrame(c, req); err != nil {
		return false, err
	}
	if err := readFrame(c, resp); err != nil {
		return true, err
	}
	if !c.proved {
		c.proved = true
		c.peerMaster = r.verifyMaster(proofServer, bindingOf(c.Conn), resp.Master)
		r.noteProved(m, c.peerMaster)
	}
	return true, nil
}

// markSuspect takes m as down for SuspectFor and drops its pooled
// connections.
func (r *Replicator) markSuspect(m string) {
	r.suspectMu.Lock()
	r.suspect[m] = r.cfg.Now().Add(r.cfg.SuspectFor)
	r.suspectMu.Unlock()
	r.poolMu.Lock()
	cs := r.pool[m]
	delete(r.pool, m)
	r.poolMu.Unlock()
	for _, c := range cs {
		_ = c.Close()
	}
}

// clearSuspect forgets that a request failed to reach m: m was heard from.
func (r *Replicator) clearSuspect(m string) {
	r.suspectMu.Lock()
	delete(r.suspect, m)
	r.suspectMu.Unlock()
}

// suspected reports whether a request failed to reach m a moment ago.
func (r *Replicator) suspected(m string) bool {
	r.suspectMu.Lock()
	defer r.suspectMu.Unlock()
	until, ok := r.suspect[m]
	if ok && !r.cfg.Now().Before(until) {
		delete(r.suspect, m)
		return false
	}
	return ok
}

// replConn is a replication connection this member dialed.
type replConn struct {
	net.Conn
	// proved is set once the first request and answer, which carry the
	// proofs of the hub CA key, went; peerMaster if the member that answers
	// proved it holds the key.
	proved, peerMaster bool
	// keyed is set if this member proved it holds the hub CA key on it.
	keyed bool
}

// conn returns a connection to m: a pooled one if pool and there is one
// (pooled is then true), else a new one.
func (r *Replicator) conn(ctx context.Context, m string, pool bool) (c *replConn, pooled bool, err error) {
	if pool {
		r.poolMu.Lock()
		keyed := r.holdsKey()
		for cs := r.pool[m]; len(cs) > 0; cs = r.pool[m] {
			c := cs[len(cs)-1]
			r.pool[m] = cs[:len(cs)-1]
			if c.keyed != keyed || (c.proved && c.peerMaster != r.saysMaster(m)) {
				// Pooled before this member or the peer was promoted to
				// master, or demoted: each end still takes the conn for
				// what the other was then.
				_ = c.Close()
				continue
			}
			r.poolMu.Unlock()
			return c, true, nil
		}
		r.poolMu.Unlock()
	}
	nc, err := r.cfg.Peers.DialReplica(ctx, m)
	if err != nil {
		return nil, false, err
	}
	return &replConn{Conn: nc}, false, nil
}

func (r *Replicator) putConn(m string, c *replConn) {
	r.poolMu.Lock()
	defer r.poolMu.Unlock()
	if len(r.pool[m]) >= poolSize {
		_ = c.Close()
		return
	}
	r.pool[m] = append(r.pool[m], c)
}

func (r *Replicator) closePool() {
	r.poolMu.Lock()
	defer r.poolMu.Unlock()
	for m, cs := range r.pool {
		for _, c := range cs {
			_ = c.Close()
		}
		delete(r.pool, m)
	}
}

// ServeConn serves the replication requests of peer, the hub node ID its
// certificate names, on c until c fails or stays idle; then it closes c.
// Pass it as MembershipConfig.Replica.
func (r *Replicator) ServeConn(c net.Conn, peer string) {
	defer func() { _ = c.Close() }()
	ctx := *r.ctx.Load()
	binding := bindingOf(c)
	var peerMaster, proved bool
	for ctx.Err() == nil {
		_ = c.SetReadDeadline(time.Now().Add(replicaIdle))
		var req apRequest
		if err := readFrame(c, &req); err != nil {
			return
		}
		_ = c.SetReadDeadline(time.Time{})
		rctx, cancel := context.WithTimeout(ctx, r.cfg.RequestTimeout)
		var resp apResponse
		if !peerMaster && len(req.Master) > 0 {
			peerMaster = r.verifyMaster(proofDialer, binding, req.Master)
		}
		if r.isMember(peer) {
			r.clearSuspect(peer) // it reached this member: it is up
			// A proof holds while the gossip says the peer is a master: a
			// demoted one deleted its key, though it may keep this conn.
			resp = r.handle(rctx, peer, peerMaster && r.saysMaster(peer), req)
		} else {
			r.log.Warn("refused a replication request from a non-member", "peer", peer, "op", req.Op)
			resp = apResponse{Error: apWireError(fmt.Errorf("%s: %w", peer, errNotMember))}
		}
		cancel()
		if !proved {
			resp.Master, proved = r.proveMaster(proofServer, binding), true
		}
		_ = c.SetWriteDeadline(time.Now().Add(r.cfg.RequestTimeout))
		if err := writeFrame(c, resp); err != nil {
			return
		}
		if resp.Error != nil && resp.Error.Kind == "not_member" {
			return
		}
	}
}

// isMember reports whether peer is a storage member or a master this
// member knows: a master that holds no shard still coordinates writes and
// reads, and holds the global rows.
// saysMaster reports whether the gossip says peer is a master.
func (r *Replicator) saysMaster(peer string) bool {
	for _, m := range r.cfg.Peers.Members() {
		if m.ID == peer {
			return m.Roles.Has(RoleMaster) && m.State != MemberLeft
		}
	}
	return false
}

func (r *Replicator) isMember(peer string) bool {
	if peer == "" || peer == r.cfg.NodeID {
		return false
	}
	for _, m := range r.cfg.Peers.Members() {
		if m.ID == peer && m.Roles.Gossips() && m.State != MemberLeft {
			return true
		}
	}
	return false
}

// handle answers one request of peer; master is set if peer proved it holds
// the hub CA key, or is this member.
func (r *Replicator) handle(ctx context.Context, peer string, master bool, req apRequest) apResponse {
	st := r.store()
	if st == nil {
		return apResponse{Error: apWireError(errors.New("replicator: no store bound"))}
	}
	fail := func(err error) apResponse { return apResponse{Error: apWireError(err)} }
	switch req.Op {
	case opApply:
		// Only a master originates a command: one coordinated here is
		// written in this member's name, global rows included.
		if !master {
			r.log.WarnContext(ctx, "refused a command from a member that did not prove it holds the hub CA key", "peer", peer)
			return fail(fmt.Errorf("%s: coordinate a command: %w", peer, errNotMaster))
		}
		cmd, err := store.DecodeCommand(req.Cmd)
		if err != nil {
			return fail(err)
		}
		route, err := store.RouteOf(cmd)
		if err != nil {
			return fail(err)
		}
		res, err := r.applyHere(ctx, cmd, route, r.view())
		if err != nil {
			return fail(err)
		}
		return apResponse{Result: &res}
	case opHello:
		return apResponse{}
	case opMerge:
		if !master && hasGlobal(req.Muts) {
			r.log.WarnContext(ctx, "refused global rows from a member that did not prove it holds the hub CA key", "peer", peer)
			return fail(fmt.Errorf("%s: merge global rows: %w", peer, errNotMaster))
		}
		if err := r.mergeHere(ctx, req.Muts); err != nil {
			if errors.Is(err, hlc.ErrSkew) {
				r.log.WarnContext(ctx, "refused rows stamped too far ahead of this clock", "peer", peer, "err", err)
			}
			return fail(err)
		}
		return apResponse{}
	case opRead:
		if !master && namesMasterTable(req.Query) {
			r.log.WarnContext(ctx, "refused a read of master rows from a member that did not prove it holds the hub CA key", "peer", peer)
			return fail(fmt.Errorf("%s: read master rows: %w", peer, errNotMaster))
		}
		read := st.ReadLocal
		if !master {
			// SQLite refuses it the master tables and the raw pages, whatever
			// the query's text (store.ReadLocalUnproven); the check above is
			// a first, cheaper refusal.
			read = st.ReadLocalUnproven
		}
		rows, err := read(ctx, req.Query, req.Args)
		if err != nil {
			if errors.Is(err, store.ErrReadRefused) {
				r.log.WarnContext(ctx, "refused a read from a member that did not prove it holds the hub CA key", "peer", peer, "err", err)
			}
			return fail(err)
		}
		return apResponse{Rows: &rows}
	case opFetch:
		ms, err := st.ReadRows(ctx, req.Refs)
		if err != nil {
			return fail(err)
		}
		if !master {
			ms = withoutMaster(ms)
		}
		return apResponse{Muts: ms}
	case opTree, opLeaves, opRows:
		if req.Space == store.SpaceMaster && !master {
			r.log.WarnContext(ctx, "refused to compare master rows with a member that did not prove it holds the hub CA key", "peer", peer)
			return fail(fmt.Errorf("%s: compare master rows: %w", peer, errNotMaster))
		}
		return r.handleAntiEntropy(ctx, st, req)
	}
	return fail(fmt.Errorf("unknown request %q", req.Op))
}

func writeFrame(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > maxFrame {
		return fmt.Errorf("frame of %d bytes exceeds %d", len(b), maxFrame)
	}
	buf := make([]byte, 4+len(b))
	binary.BigEndian.PutUint32(buf, uint32(len(b))) //nolint:gosec // bounded by maxFrame
	copy(buf[4:], b)
	_, err = w.Write(buf)
	return err
}

func readFrame(rd io.Reader, v any) error {
	var hdr [4]byte
	if _, err := io.ReadFull(rd, hdr[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n > maxFrame {
		return fmt.Errorf("frame of %d bytes exceeds %d", n, maxFrame)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(rd, b); err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// touchContact records that this member reached the cluster now (see
// CheckRejoin), at most once a minute.
func (r *Replicator) touchContact() {
	if r.cfg.LastContact == "" {
		return
	}
	now := r.cfg.Now()
	r.contactMu.Lock()
	defer r.contactMu.Unlock()
	if now.Sub(r.contactSeen) < time.Minute {
		return
	}
	r.contactSeen = now
	if err := writeLastContact(r.cfg.LastContact, now); err != nil {
		r.log.Warn("record last contact", "err", err)
	}
}

// ErrRejoinEmpty refuses to start a storage member that was cut off from
// the cluster for longer than the tombstone window: rows deleted meanwhile
// lost their tombstones elsewhere, so its copy could bring them back.
var ErrRejoinEmpty = errors.New("this member was away from the cluster for longer than the tombstone window " +
	"and must rejoin empty")

// CheckRejoin refuses a member whose database holds rows and whose last
// contact with the cluster (recorded in the file at path) is older than
// store.TombstoneTTL at now. A member alone in its cluster counts as in
// contact (the Replicator records it every anti-entropy round).
func CheckRejoin(path string, hasRows bool, now time.Time) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read last contact: %w", err)
	}
	last, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	if err != nil {
		return fmt.Errorf("read last contact %s: %w", path, err)
	}
	if hasRows && now.Sub(last) > store.TombstoneTTL {
		return fmt.Errorf("%w: last in contact %s ago (window %s); move the database (hearth.db) aside, "+
			"start the hub to resync from the cluster, then delete the old copy",
			ErrRejoinEmpty, now.Sub(last).Round(time.Hour), store.TombstoneTTL)
	}
	return nil
}

func writeLastContact(path string, t time.Time) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(t.UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
