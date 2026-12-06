// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/gvart/hearth/internal/metrics"
	"github.com/gvart/hearth/internal/pki"
	"github.com/gvart/hearth/internal/policy"
	agentv1 "github.com/gvart/hearth/internal/proto/hearth/agent/v1"
	"github.com/gvart/hearth/internal/proto/hearth/agent/v1/agentv1connect"
	"github.com/gvart/hearth/internal/store"
)

// ProtocolMajor is the agent protocol major version this hub speaks.
const ProtocolMajor = 1

// DefaultHeartbeatInterval is how often agents are told to send heartbeats.
const DefaultHeartbeatInterval = 10 * time.Second

// AgentStream implements agentv1connect.AgentServiceHandler.
type AgentStream struct {
	log               *slog.Logger
	heartbeatInterval time.Duration
	registry          *Registry
	leadership        Leadership
	now               func() time.Time
	// certs, when set, re-checks each stream's client certificate on every
	// heartbeat, so a revocation (also one written by the CLI in another
	// process) ends a live stream within one heartbeat interval.
	certs certChecker
	// pins, when set, records the fingerprint of a client certificate
	// issued before fingerprints were (see pinCert).
	pins certPinner
	// audit, when set, records a client certificate that is not the one
	// recorded for its serial.
	audit auditAppender
	// ca, rotations and renew, when set, renew agents during a hub CA
	// rotation (carotation.go), and end streams of certificates of a CA no
	// longer trusted.
	ca        *pki.CA
	rotations rotationReader
	renew     certRecorder
	// agents tracks open streams so exec requests can be sent over them.
	agents *Agents
	// metrics, when set, records the agents' MetricsBatches.
	metrics *metrics.Store
	// netEdges, when set, records the agents' NetEdges.
	netEdges *NetEdges
	// masters and routes, in an AP cluster, record which master holds each
	// stream (forward.go).
	masters Masters
	routes  store.DeviceRoutes
	// ceilings, when set, are the capability ceilings the hub sets, pushed
	// to the agents (ceilingpush.go).
	ceilings ceilingReader
}

var _ agentv1connect.AgentServiceHandler = (*AgentStream)(nil)

// NewAgentStream returns an AgentService handler that reports to reg.
func NewAgentStream(log *slog.Logger, heartbeatInterval time.Duration, reg *Registry) *AgentStream {
	return &AgentStream{
		log: log, heartbeatInterval: heartbeatInterval, registry: reg, leadership: soloLeadership{}, now: time.Now,
		agents: NewAgents(reg.devices),
	}
}

// Connect serves one agent stream: it requires a Hello first, checks the protocol
// version, replies Welcome, then consumes messages until the agent hangs up.
// A hub that is not the cluster leader refuses the stream before reading it,
// with a NotLeader detail naming the leader.
// The device is identified by its client certificate; the device_id in Hello is
// never trusted.
func (s *AgentStream) Connect(ctx context.Context, stream *connect.BidiStream[agentv1.AgentMessage, agentv1.HubMessage]) error {
	deviceID, ok := deviceIDFrom(ctx)
	if !ok {
		return connect.NewError(connect.CodeUnauthenticated, errors.New("no device identity"))
	}
	if !s.leadership.IsLeader() {
		s.log.DebugContext(ctx, "agent refused: not the leader", "device_id", deviceID)
		return notLeaderError(s.leadership)
	}
	first, err := stream.Receive()
	if err != nil {
		return fmt.Errorf("receive hello: %w", err)
	}
	hello := first.GetHello()
	if hello == nil {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("first message must be Hello"))
	}
	if got := hello.GetProtocolVersion().GetMajor(); got != ProtocolMajor {
		return connect.NewError(connect.CodeFailedPrecondition,
			fmt.Errorf("unsupported protocol major version %d: hub speaks %d", got, ProtocolMajor))
	}

	log := s.log.With("device_id", deviceID)
	if claimed := hello.GetDeviceId(); claimed != "" && claimed != deviceID {
		log.WarnContext(ctx, "ignoring device_id claimed in Hello", "claimed_device_id", claimed)
	}
	log.InfoContext(ctx, "agent connected", "hostname", hello.GetHostname(), "agent_version", hello.GetAgentVersion())
	rollback, err := s.registry.ReportHello(ctx, deviceID, hello)
	if err != nil {
		log.ErrorContext(ctx, "record hello", "err", err)
		return connect.NewError(connect.CodeUnavailable, errors.New("cannot record device facts"))
	}
	if hello.GetRolledBackFrom() != "" && reportedRollback(hello) == "" {
		log.WarnContext(ctx, "ignoring a rolled_back_from that names no release", "length", len(hello.GetRolledBackFrom()))
	}
	pinned := s.pinCert(ctx, log, deviceID)
	if rollback != "" {
		s.auditRollback(ctx, log, deviceID, rollback, hello.GetAgentVersion())
	}
	// The rotation state is read before the renewal: a rotation that moves
	// on in between then ends the stream on its next heartbeat, rather than
	// passing as seen by a Welcome that did not carry it.
	rotation, _ := s.rotationState(ctx)
	cert, bundle := s.renewal(ctx, log, deviceID)

	hubs := s.leadership.AgentURLs()
	welcome := &agentv1.HubMessage{Payload: &agentv1.HubMessage_Welcome{Welcome: &agentv1.Welcome{
		ServerTime:        timestamppb.New(s.now()),
		HeartbeatInterval: durationpb.New(s.heartbeatInterval),
		Hubs:              hubs,
		Certificate:       cert,
		CaBundle:          bundle,
	}}}
	// From here on only Agents.Exec, Agents.Probe, Agents.PushHubs and
	// Shells send on the stream.
	sess, err := s.agents.attach(deviceID, hello, welcome, stream.Send, streamAbort(ctx))
	defer s.agents.detach(deviceID, sess)
	if err != nil {
		return fmt.Errorf("send welcome to %s: %w", deviceID, err)
	}
	s.forgetNetEdges(deviceID, hello.GetCeiling())
	hb := &heartbeatState{rotation: rotation, pinned: pinned}
	s.route(ctx, log, deviceID, &hb.routed)
	s.syncCeiling(ctx, log, sess)
	s.syncLocalRules(ctx, log, sess)
	s.syncPlugins(ctx, log, sess)

	// The store work of heartbeats and facts runs beside the receive loop,
	// so that log lines and terminal output never wait behind it (#514).
	// Connect owns the worker: every return below waits for it first (this
	// defer runs before detach's), so none of its store writes outlives the
	// stream. A verdict of the worker (a revoked certificate, a hub CA
	// rotation) ends the receive and is what the stream ends with.
	q := newStreamWork()
	go q.run(ctx, func(w work) error { return s.doWork(ctx, log, deviceID, sess, hb, w) }, endReceive(ctx))
	defer func() { _ = q.finish() }() // the returns that need its verdict take it themselves

	for {
		msg, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			// What the agent sent before it hung up is still done, and may
			// end the stream.
			if v := q.finish(); v != nil {
				return endedBy(ctx, log, v)
			}
			log.InfoContext(ctx, "agent disconnected")
			return nil
		}
		if err != nil {
			if v := q.finish(); v != nil {
				return endedBy(ctx, log, v)
			}
			if cause := context.Cause(ctx); errors.Is(cause, errStopping) {
				log.InfoContext(ctx, "agent stream ended: hub shutting down")
				return connect.NewError(connect.CodeUnavailable, cause)
			} else if errors.Is(cause, errStreamStalled) {
				log.WarnContext(ctx, "agent stream torn down: the agent stopped reading it")
				return connect.NewError(connect.CodeUnavailable, cause)
			}
			return fmt.Errorf("receive from %s: %w", deviceID, err)
		}
		if v := q.ended(); v != nil {
			return endedBy(ctx, log, v)
		}
		switch p := msg.GetPayload().(type) {
		case *agentv1.AgentMessage_Heartbeat:
			q.add(work{heartbeat: p.Heartbeat})
		case *agentv1.AgentMessage_Facts:
			log.DebugContext(ctx, "facts")
			sess.setCeiling(p.Facts.GetCeiling())
			sess.setNoUpgrade(p.Facts.GetNoSelfUpgrade())
			s.forgetNetEdges(deviceID, p.Facts.GetCeiling())
			q.add(work{facts: p.Facts})
		case *agentv1.AgentMessage_ExecResult:
			sess.deliver(p.ExecResult)
		case *agentv1.AgentMessage_PluginEvent:
			sess.pluginEvent(p.PluginEvent)
		case *agentv1.AgentMessage_ProbeResult:
			sess.deliverProbe(p.ProbeResult)
		case *agentv1.AgentMessage_ScanResult:
			sess.deliverScan(p.ScanResult)
		case *agentv1.AgentMessage_DockerResult:
			sess.deliverDocker(p.DockerResult)
		case *agentv1.AgentMessage_UpgradeResult:
			sess.deliverUpgrade(p.UpgradeResult)
		case *agentv1.AgentMessage_MetricsBatch:
			s.recordMetrics(ctx, log, deviceID, p.MetricsBatch)
		case *agentv1.AgentMessage_LogLines:
			sess.deliverLogs(p.LogLines)
		case *agentv1.AgentMessage_ShellEvent:
			sess.deliverShell(p.ShellEvent)
		case *agentv1.AgentMessage_NetEdges:
			s.recordNetEdges(ctx, log, deviceID, sess, p.NetEdges)
		case *agentv1.AgentMessage_LocalRuns:
			s.recordLocalRuns(ctx, log, sess, p.LocalRuns)
		case *agentv1.AgentMessage_Hello:
			return connect.NewError(connect.CodeInvalidArgument, errors.New("duplicate Hello"))
		}
	}
}

// endedBy is what the stream ends with for the worker's verdict v. Work
// that panicked is logged with its stack, as the HTTP server logs a
// handler's panic; the agent learns only that it failed.
func endedBy(ctx context.Context, log *slog.Logger, v error) error {
	var p *workPanic
	if !errors.As(v, &p) {
		return v
	}
	log.ErrorContext(ctx, "agent stream ended: heartbeat work panicked", "panic", fmt.Sprint(p.value), "stack", string(p.stack))
	return connect.NewError(connect.CodeInternal, errors.New("heartbeat work failed"))
}

// heartbeatState is what the heartbeats of one stream carry from one to the
// next. Only the stream's worker touches it.
type heartbeatState struct {
	rotation string    // the hub CA rotation state the Welcome carried
	pinned   bool      // pinCert settled the certificate
	routed   time.Time // when route last recorded the stream
}

// doWork is the store work of one heartbeat or facts report. An error ends
// the stream.
func (s *AgentStream) doWork(ctx context.Context, log *slog.Logger, deviceID string, sess *agentSession, hb *heartbeatState, w work) error {
	// A failed registry update is logged, not fatal: the next heartbeat retries.
	if w.facts != nil {
		if err := s.registry.ReportFacts(ctx, deviceID, w.facts); err != nil {
			log.WarnContext(ctx, "record facts", "err", err)
		}
		// A new ceiling may allow other plugins.
		s.syncPlugins(ctx, log, sess)
		return nil
	}
	if err := s.recheckCert(ctx, log, deviceID); err != nil {
		return err
	}
	if now, ok := s.rotationState(ctx); ok && now != hb.rotation {
		log.InfoContext(ctx, "agent stream ended: the hub CA rotation moved on; the agent reconnects for its certificate and CAs")
		return errRotationMoved
	}
	if !hb.pinned {
		hb.pinned = s.pinCert(ctx, log, deviceID)
	}
	if err := s.registry.Heartbeat(ctx, deviceID, w.heartbeat.GetUptime().AsDuration()); err != nil {
		log.WarnContext(ctx, "record heartbeat", "err", err)
	}
	if s.now().Sub(hb.routed) >= routeRefresh {
		s.route(ctx, log, deviceID, &hb.routed)
	}
	s.syncCeiling(ctx, log, sess)
	s.syncLocalRules(ctx, log, sess)
	s.syncPlugins(ctx, log, sess)
	// Logged once handled, so that a test that waits for it does not time
	// what follows against the rest of the handler (#499).
	log.DebugContext(ctx, "heartbeat")
	return nil
}

// route records, in an AP cluster, that this master holds the stream of
// deviceID, and when in at. A route is never cleared: a master's late clear
// could win over the write of the master the agent moved to. Calls for the
// device on other masters are forwarded here while this master is alive.
func (s *AgentStream) route(ctx context.Context, log *slog.Logger, deviceID string, at *time.Time) {
	if s.masters == nil {
		return
	}
	now := s.now()
	if err := s.routes.Set(ctx, deviceID, s.masters.Self(), now); err != nil {
		log.WarnContext(ctx, "record which hub holds the agent stream", "err", err)
		return
	}
	*at = now
}

// recheckCert re-runs the client certificate check of requireClientCert on an
// open stream. If the certificate is now revoked or unknown, it marks the
// device offline and returns the error that ends the stream. A failed lookup
// keeps the stream: the next heartbeat checks again.
func (s *AgentStream) recheckCert(ctx context.Context, log *slog.Logger, deviceID string) error {
	if !trustedLeaf(ctx, s.ca) {
		log.InfoContext(ctx, "agent stream ended: its certificate is of a hub CA no longer trusted")
		if err := s.registry.markOffline(ctx, deviceID); err != nil {
			log.WarnContext(ctx, "mark device offline", "err", err)
		}
		return errUntrustedCA
	}
	serial, ok := serialFrom(ctx)
	if s.certs == nil || !ok {
		return nil
	}
	err := s.certs.Check(ctx, serial, deviceID)
	revoked := errors.Is(err, store.ErrCertRevoked)
	switch {
	case err == nil:
		return nil
	case !revoked && !errors.Is(err, store.ErrNotFound):
		log.WarnContext(ctx, "recheck client certificate", "err", err)
		return nil
	}
	reason := "certificate unknown"
	if revoked {
		reason = "certificate revoked"
	}
	log.InfoContext(ctx, "agent stream ended: "+reason)
	if err := s.registry.markOffline(ctx, deviceID); err != nil {
		log.WarnContext(ctx, "mark device offline", "err", err)
	}
	return certRejection(revoked)
}

// revokedConnect is called when requireClientCert refuses a connect of
// deviceID for a revoked certificate. A device revoked while it had no open
// stream (it was reconnecting, say after a hub restart) would otherwise keep
// its persisted online status until the sweep: mark it offline now. A device
// that still streams, here or to another live master, is left to that
// stream's next heartbeat, which re-checks its certificate.
func (s *AgentStream) revokedConnect(ctx context.Context, deviceID string) {
	if s.agents.Local(deviceID) || s.agents.holder(ctx, deviceID) != "" {
		return
	}
	if err := s.registry.markOffline(ctx, deviceID); err != nil {
		s.log.WarnContext(ctx, "mark revoked device offline", "device_id", deviceID, "err", err)
	}
}

// markOffline marks one online device offline now and publishes
// device.offline, the transition Sweep makes for a silent device. It lives
// here rather than in registry.go only to keep this change apart from
// concurrent registry work; it belongs next to Sweep.
func (r *Registry) markOffline(ctx context.Context, deviceID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	devs, err := r.devices.MarkDevicesOffline(ctx, []string{deviceID})
	if err != nil {
		return err
	}
	for _, d := range devs {
		r.publish(ctx, Event{Type: EventDeviceOffline, Device: d})
	}
	return nil
}

// certPinner is the part of store.Certs that pinCert needs.
type certPinner interface {
	Fingerprint(ctx context.Context, serial, deviceID string) (string, error)
	Pin(ctx context.Context, serial, deviceID, fingerprint, caFP string, now time.Time) (store.PinOutcome, error)
}

// auditAppender is the part of store.Audit that pinCert needs.
type auditAppender interface {
	Append(ctx context.Context, e store.AuditEntry) (int64, error)
}

// ActionCertMismatch is the audit action of a client certificate that is not
// the one recorded for its serial (see AgentStream.pinCert).
const ActionCertMismatch = "agent.cert_mismatch"

// ActionUpgradeRolledBack is the audit action of an agent telling, in its
// Hello, that an upgrade was rolled back: the new binary reached no hub.
const ActionUpgradeRolledBack = "agent.upgrade.rolled_back"

// auditRollback records that the agent of deviceID, now running version,
// says it was rolled back from release from. Connect calls it only for a
// rollback the device's facts did not hold yet, so a reconnect that says it
// again records nothing. Both versions are the agent's word, so they go in
// the entry's detail only.
func (s *AgentStream) auditRollback(ctx context.Context, log *slog.Logger, deviceID, from, version string) {
	log.WarnContext(ctx, "the agent's upgrade was rolled back: the new binary reached no hub",
		"rolled_back_from", from, "agent_version", version)
	if s.audit == nil {
		return
	}
	detail, err := json.Marshal(map[string]string{"rolled_back_from": from, "agent_version": version})
	if err != nil {
		return
	}
	if _, err := s.audit.Append(ctx, store.AuditEntry{
		TS: s.now(), ActorKind: "agent", ActorID: deviceID, Action: ActionUpgradeRolledBack, Target: deviceID,
		Decision: policy.Allow, Result: "upgrade rolled back: the new version did not reach a hub", Detail: detail,
	}); err != nil {
		log.WarnContext(ctx, "audit an upgrade rollback", "err", err)
	}
}

// pinCert records the fingerprint of the stream's client certificate, and
// its CA's, when none is recorded for its serial: trust on first use, for a
// certificate issued before the hub recorded fingerprints at enrollment
// (store.CertPinsSchema). A hub CA rotation renews only a certificate whose exact
// fingerprint is recorded, since its serial and device ID are in every copy
// of the database. A certificate whose serial has another fingerprint was
// minted by someone else with the CA key: the first sighting is recorded on
// the certificate and in the audit log.
//
// It reports whether the certificate is settled: pinned, matching, or its
// mismatch recorded. Connect calls it again on every heartbeat until it is,
// so a stream that was open when the cluster was upgraded is pinned too.
func (s *AgentStream) pinCert(ctx context.Context, log *slog.Logger, deviceID string) bool {
	serial, ok := serialFrom(ctx)
	chain, hasChain := chainFrom(ctx)
	if s.pins == nil || !ok || !hasChain {
		return true
	}
	leaf := chain[0]
	fp := pki.FingerprintHex(leaf)
	recorded, err := s.pins.Fingerprint(ctx, serial, deviceID)
	switch {
	case errors.Is(err, store.ErrSchemaTooOld):
		return false
	case err != nil:
		log.WarnContext(ctx, "read the client certificate's recorded fingerprint", "err", err)
		return false
	case recorded == fp:
		return true
	}
	var caFP string
	if len(chain) > 1 {
		caFP = pki.FingerprintHex(chain[len(chain)-1])
	}
	if recorded == "" {
		// During a hub CA rotation an old-CA certificate is not pinned on
		// first use: renewal needs a pin from before the rotation, which a
		// certificate minted with a stolen old key cannot have.
		if rot, ok := s.activeRotation(ctx); ok && caFP != rot.NewCAFP {
			return true
		}
	}
	outcome, err := s.pins.Pin(ctx, serial, deviceID, fp, caFP, s.now())
	switch {
	case err != nil:
		log.WarnContext(ctx, "record the client certificate's fingerprint", "err", err)
		return false
	case outcome == store.Pinned:
		log.InfoContext(ctx, "recorded the client certificate's fingerprint", "serial", serial)
	case outcome == store.PinMismatch:
		// It works until the CA is rotated, which does not renew it.
		log.WarnContext(ctx, "agent presented a certificate that is not the one recorded for its serial: "+
			"someone minted it with the hub CA key; a hub CA rotation will not renew it",
			"serial", serial, "fingerprint", fp)
		s.auditMismatch(ctx, log, deviceID, serial, fp, recorded)
	}
	return true
}

func (s *AgentStream) auditMismatch(ctx context.Context, log *slog.Logger, deviceID, serial, fp, recorded string) {
	if s.audit == nil {
		return
	}
	detail, err := json.Marshal(map[string]string{"serial": serial, "fingerprint": fp, "recorded_fingerprint": recorded})
	if err != nil {
		return
	}
	if _, err := s.audit.Append(ctx, store.AuditEntry{
		TS: s.now(), ActorKind: "agent", ActorID: deviceID, Action: ActionCertMismatch, Target: deviceID,
		Decision: policy.Deny, Result: "client certificate is not the one recorded for its serial", Detail: detail,
	}); err != nil {
		log.WarnContext(ctx, "audit a certificate mismatch", "err", err)
	}
}
