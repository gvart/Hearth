// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"

	"github.com/gvart/hearth/internal/policy"
)

// WASM plugins (#74): a WebAssembly module (WASI preview 1) that speaks the
// exec plugins' protocol on its stdin and stdout, run in-process by wazero.
// It has no filesystem, no network, no environment but HEARTH_PLUGIN, and its
// memory is capped; it reaches out only through the host functions of the
// "hearth" module its manifest grants, each call decided and audited by
// policy. Nothing of wazero is set up until a WASM plugin first starts.

// Host function limits.
const (
	// maxHostRequest bounds a host call's request.
	maxHostRequest = 128 << 10
	// maxHostRate is the most host calls a WASM plugin may make in a
	// second; one that makes more is stopped.
	maxHostRate = 10
	// maxHTTPBody bounds an http call's request body, and
	// defaultHTTPResponse its response's, unless the manifest's
	// permissions.http_response asks for more, up to maxHTTPResponse.
	maxHTTPBody         = 64 << 10
	defaultHTTPResponse = 1 << 20
	maxHTTPResponse     = 8 << 20
	// httpTimeout bounds an http call, unless it asks for less.
	httpTimeout = 10 * time.Second

	// A plugin of kind llm sends a model its whole prompt in one call and
	// waits for the answer, which a model on a small machine takes minutes
	// to write: its request body may be up to maxLLMHTTPBody (its host
	// call's request, base64 in JSON, up to maxLLMHostRequest), and a call
	// may ask for up to maxLLMHTTPTimeout.
	maxLLMHTTPBody    = 1 << 20
	maxLLMHostRequest = 2 << 20
	maxLLMHTTPTimeout = time.Hour
)

// isLLM reports whether the plugin declares kind llm: its http calls get
// the larger limits.
func (p *plugin) isLLM() bool { return slices.Contains(p.m.Kinds, PluginKindLLM) }

// httpLimits are the plugin's http call limits: its request body, its host
// call's request and the longest timeout a call may ask for.
func (p *plugin) httpLimits() (body, hostRequest int, timeout time.Duration) {
	if p.isLLM() {
		return maxLLMHTTPBody, maxLLMHostRequest, maxLLMHTTPTimeout
	}
	return maxHTTPBody, maxHostRequest, httpTimeout
}

// hostRequestLimit bounds the request of a call of host function name: an
// llm plugin's http call may carry a prompt; any other call, kv, inventory
// or metrics included, keeps maxHostRequest whatever the kind.
func (p *plugin) hostRequestLimit(name string) int {
	if name == hostHTTP {
		_, req, _ := p.httpLimits()
		return req
	}
	return maxHostRequest
}

// Host functions a manifest may grant.
const hostHTTP = "http"

// wasmRuntime is a WASM plugin's runtime, made when it first starts. It
// keeps the module compiled across restarts while its SHA-256 stays the
// same.
type wasmRuntime struct {
	rt       wazero.Runtime
	compiled wazero.CompiledModule
	sha256   string
	client   *http.Client
	// clientPins are the certificate pins client checks (pinsKey): a
	// change of an instance's pin makes a new client, the old one's
	// connections closed.
	clientPins string
	// cur is the running instance, which host calls are of. One runs at a
	// time: runOnce waits for an instance to end before it starts another.
	cur *wasmInstance
}

// wasmInstance is one run of a WASM plugin's module.
type wasmInstance struct {
	// fail stops the instance for a reason.
	fail context.CancelCauseFunc
	// conns are its connections, which end with it.
	conns *connTable
	// reply is the last host call's reply, until the plugin takes it.
	reply []byte
	// windowStart and calls count host calls, for maxHostRate.
	windowStart time.Time
	calls       int
}

// wasmCache shares compiled modules between a Manager's WASM plugins: a
// plugin's runtime is made, and closed, with the plugin, while its compiled
// module is worth keeping. It is made on first use, so that nothing of
// wazero is set up without a WASM plugin.
type wasmCache struct {
	once  sync.Once
	cache wazero.CompilationCache
}

func (c *wasmCache) get() wazero.CompilationCache {
	c.once.Do(func() { c.cache = wazero.NewCompilationCache() })
	return c.cache
}

// closeWasm releases the plugin's WASM runtime, if it has one.
func (p *plugin) closeWasm() {
	if p.wasm == nil {
		return
	}
	_ = p.wasm.rt.Close(context.Background())
	if p.wasm.client != nil {
		p.wasm.client.CloseIdleConnections()
	}
	p.wasm = nil
}

// wasmRuntimeFor returns the plugin's runtime, made on first use.
func (p *plugin) wasmRuntimeFor(ctx context.Context) (*wasmRuntime, error) {
	if p.wasm != nil {
		return p.wasm, nil
	}
	cfg := wazero.NewRuntimeConfig()
	if p.o.interpreter {
		cfg = wazero.NewRuntimeConfigInterpreter()
	}
	cfg = cfg.
		WithCompilationCache(p.o.wasmCache.get()).
		// Cancelling an instance's context stops it, even in a tight loop.
		WithCloseOnContextDone(!p.o.noStopOnCancel).
		WithMemoryLimitPages(uint32(p.m.wasmMemory()) * 16) //nolint:gosec // at most 1024 MiB: 16384 pages of 64 KiB
	rt := wazero.NewRuntimeWithConfig(ctx, cfg)
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("plugin %s: wasi: %w", p.m.Name, err)
	}
	w := &wasmRuntime{rt: rt}
	// Every host function is there, granted or not, so that a module that
	// imports one still runs: a call the manifest does not grant is denied
	// and audited when it is made.
	_, err := rt.NewHostModuleBuilder("hearth").
		NewFunctionBuilder().WithFunc(func(ctx context.Context, mod api.Module, namePtr, nameLen, reqPtr, reqLen uint32) int32 {
		return p.hostCall(ctx, w.cur, mod, namePtr, nameLen, reqPtr, reqLen)
	}).Export("call").
		NewFunctionBuilder().WithFunc(func(_ context.Context, mod api.Module, ptr, capacity uint32) int32 {
		return hostReply(w.cur, mod, ptr, capacity)
	}).Export("reply").
		NewFunctionBuilder().WithFunc(func(_ context.Context, mod api.Module, conn int32, ptr, capacity uint32) int32 {
		return p.hostRaw(w.cur, mod.Memory(), false, conn, ptr, capacity)
	}).Export("read").
		NewFunctionBuilder().WithFunc(func(_ context.Context, mod api.Module, conn int32, ptr, n uint32) int32 {
		return p.hostRaw(w.cur, mod.Memory(), true, conn, ptr, n)
	}).Export("write").
		Instantiate(ctx)
	if err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("plugin %s: host functions: %w", p.m.Name, err)
	}
	p.wasm = w
	return w, nil
}

// readModule reads the plugin's .wasm file, checked as an exec plugin's
// program is, and returns it with its resolved path and SHA-256.
func (p *plugin) readModule() ([]byte, string, string, error) {
	path, err := p.resolve()
	if err != nil {
		return nil, "", "", err
	}
	f, resolved, err := openTrusted(path)
	if err != nil {
		return nil, "", "", fmt.Errorf("plugin %s: %w", p.m.Name, err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, MaxProgramSize+1))
	if err != nil {
		return nil, "", "", fmt.Errorf("plugin %s: read %s: %w", p.m.Name, resolved, err)
	}
	if len(b) > MaxProgramSize {
		return nil, "", "", fmt.Errorf("plugin %s: %s is larger than %d bytes", p.m.Name, resolved, MaxProgramSize)
	}
	sum := sha256.Sum256(b)
	return b, resolved, hex.EncodeToString(sum[:]), nil
}

// wasmDigest pins a WASM plugin's release: the SHA-256, in hex, of its
// module's SHA-256 and of the SHA-256 of its manifest in canonical JSON, as
// Release.Digest does for a device plugin.
func wasmDigest(m Manifest, moduleSHA string) string {
	b, _ := json.Marshal(struct { // plain strings, slices and ints: it cannot fail
		Name         string        `json:"name"`
		Version      string        `json:"version"`
		Args         []string      `json:"args"`
		Capabilities []string      `json:"capabilities"`
		Commands     []CommandSpec `json:"commands"`
		Memory       int           `json:"memory"`
		Host         HostGrants    `json:"host"`
		Permissions  *Permissions  `json:"permissions,omitempty"`
	}{m.Name, m.Version, nonNil(m.Args), nonNil(m.Capabilities), nonNil(m.Commands), m.wasmMemory(), m.Host, m.Permissions})
	mh := sha256.Sum256(b)
	d := sha256.Sum256([]byte(moduleSHA + "\n" + hex.EncodeToString(mh[:])))
	return hex.EncodeToString(d[:])
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// startWasm starts a WASM plugin's module through policy, on a context of
// pctx: the hub's ends of its pipes are returned, as of a process.
func (p *plugin) startWasm(ctx, pctx context.Context) (*running, error) {
	b, path, sum, err := p.readModule()
	if err != nil {
		return nil, err
	}
	if p.m.SHA256 != "" && sum != p.m.SHA256 {
		return nil, fmt.Errorf("plugin %s: %s is %s: %w", p.m.Name, path, sum, ErrPinMismatch)
	}
	w, err := p.wasmRuntimeFor(ctx)
	if err != nil {
		return nil, err
	}
	if w.sha256 != sum {
		if w.compiled != nil {
			_ = w.compiled.Close(ctx)
			w.compiled, w.sha256 = nil, ""
		}
		// Compiled from the bytes hashed, never read again by path.
		c, err := w.rt.CompileModule(ctx, b)
		if err != nil {
			return nil, fmt.Errorf("plugin %s: compile %s: %w", p.m.Name, path, err)
		}
		w.compiled, w.sha256 = c, sum
	}
	pipes, err := stdioPipes(p.m.Name)
	if err != nil {
		return nil, err
	}
	inR, inW, outR, outW, errR, errW := pipes[0], pipes[1], pipes[2], pipes[3], pipes[4], pipes[5]
	mctx, fail := context.WithCancelCause(pctx)
	sleep := func(ns int64) {
		// The plugin's sleep ends when it is stopped.
		t := time.NewTimer(time.Duration(ns))
		defer t.Stop()
		select {
		case <-t.C:
		case <-mctx.Done():
		}
	}
	// No filesystem, no network, no environment but HEARTH_PLUGIN: only
	// stdio, its args, a clock and random numbers. stdin is a real pipe, so
	// that a module may poll it (as Go's runtime does, see pkg/sdk) and run
	// timers while it waits. stdout and stderr are plain writers, which
	// wazero does not close: the hub closes them once the plugin ended, so
	// that the plugin's end, not its closed stdout, is why it stopped.
	cfg := wazero.NewModuleConfig().
		WithName("").
		WithArgs(append([]string{p.m.Name}, p.m.Args...)...).
		WithEnv("HEARTH_PLUGIN", p.m.Name).
		WithStdin(inR).WithStdout(struct{ io.Writer }{outW}).WithStderr(struct{ io.Writer }{errW}).
		WithSysWalltime().WithSysNanotime().WithNanosleep(sleep).
		WithRandSource(crand.Reader)
	events := make(chan []byte, 4*p.connLimit())
	inst := &wasmInstance{fail: fail, conns: newConnTable(mctx, p, events)}
	inst.conns.wg.Go(func() { inst.conns.janitor(p.o.ConnIdle) })
	w.cur = inst
	done := make(chan error, 1)
	started := false
	var grants []string
	if p.m.Host.HTTP != nil || len(p.instanceHosts()) > 0 {
		grants = append(grants, hostHTTP)
	}
	if p.m.Protocol >= 2 && len(grants) > 0 {
		grants = append(grants, hostNetDial, hostTLSDial)
	}
	detail := map[string]any{
		"version": p.m.Version, "runtime": RuntimeWasm, "module": path, "sha256": sum,
		"digest": wasmDigest(p.m, sum), "memory_mib": p.m.wasmMemory(), "host": nonNil(grants),
	}
	if p.m.Protocol >= 2 {
		ids := make([]string, 0, len(p.m.Instances))
		for _, in := range p.m.Instances {
			ids = append(ids, in.ID)
		}
		detail["protocol"], detail["instances"], detail["instance_hosts"] = p.m.Protocol, ids, nonNil(p.instanceHosts())
	}
	err = p.pol.Do(ctx, policy.Request{
		ActorKind: policy.ActorHub,
		ActorID:   actorID,
		Action:    policy.PluginStart,
		Target:    p.m.Name,
		Detail:    p.m.originDetail(detail),
	}, func(context.Context) error {
		started = true
		compiled := w.compiled
		go func() { // owned: wait, or the failed start below, receives its end
			mod, err := w.rt.InstantiateModule(mctx, compiled, cfg)
			if mod != nil {
				_ = mod.Close(context.WithoutCancel(mctx))
			}
			done <- err
		}()
		return nil
	})
	// Its ends of the pipes, and its connections; wazero may have closed
	// stdin already.
	release := func() {
		inst.conns.closeAll()
		_, _, _ = inR.Close(), outW.Close(), errW.Close()
	}
	wait := func() error {
		err := <-done
		if cause := context.Cause(mctx); cause != nil && !errors.Is(cause, context.Canceled) {
			return cause
		}
		var exit *sys.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 0 {
			return nil
		}
		return err
	}
	// Stopping cancels the instance, which ends it even in a tight loop;
	// closing the hub's end of stdin wakes it from a read or a poll.
	stop := func() { fail(context.Canceled) }
	if err != nil {
		if started {
			// It started, but its outcome could not be audited.
			stop()
			_, _, _ = inW.Close(), outR.Close(), errR.Close()
			_ = wait()
		} else {
			fail(context.Canceled)
			_, _, _ = inW.Close(), outR.Close(), errR.Close()
		}
		release()
		return nil, fmt.Errorf("start plugin %s: %w", p.m.Name, err)
	}
	return &running{stdin: inW, stdout: outR, stderr: errR, wait: wait, stop: stop, release: release, events: events}, nil
}

// hostCall runs the host function named at namePtr with the JSON request
// at reqPtr, through policy, and keeps its JSON reply for hostReply. It
// returns the reply's length, or -1 if the call itself is malformed.
func (p *plugin) hostCall(ctx context.Context, inst *wasmInstance, mod api.Module, namePtr, nameLen, reqPtr, reqLen uint32) int32 {
	if inst == nil {
		return -1
	}
	inst.reply = nil
	if now := p.now(); now.Sub(inst.windowStart) >= time.Second {
		inst.windowStart, inst.calls = now, 0
	}
	if inst.calls++; inst.calls > maxHostRate {
		inst.fail(violation("more than %d host calls a second", maxHostRate))
		// Stopped now, as proc_exit stops a module: no code of it runs after
		// this call. wazero turns the panic into the instance's end.
		_ = mod.CloseWithExitCode(ctx, 1)
		panic(sys.NewExitError(1)) //nolint:forbidigo // wazero's way to end a module from a host function
	}
	if nameLen > 64 || reqLen > maxLLMHostRequest {
		return -1
	}
	name, ok := mod.Memory().Read(namePtr, nameLen)
	if !ok || reqLen > uint32(p.hostRequestLimit(string(name))) { //nolint:gosec // a few MiB
		return -1
	}
	req, ok := mod.Memory().Read(reqPtr, reqLen)
	if !ok {
		return -1
	}
	var (
		result any
		err    error
	)
	if string(name) == hostNetClose {
		// Not decided: the dial was. Its end is audited with what went
		// through.
		var cr closeRequest
		if err = json.Unmarshal(req, &cr); err == nil {
			err = inst.conns.close(cr.Conn, "closed by the plugin")
		} else {
			err = fmt.Errorf("%w: net.close: %w", errHostRequest, err)
		}
	} else {
		result, err = p.host(ctx, inst, string(name), slices.Clone(req))
	}
	r := struct {
		OK     bool   `json:"ok"`
		Result any    `json:"result,omitempty"`
		Error  string `json:"error,omitempty"`
	}{OK: err == nil, Result: result}
	if err != nil {
		r.Error = err.Error()
	}
	inst.reply, _ = json.Marshal(r) // plain values: it cannot fail
	return int32(len(inst.reply))   //nolint:gosec // at most a few MiB
}

// hostReply copies the last host call's reply to ptr, if it fits in
// capacity, and forgets it. It returns its length, or -1.
func hostReply(inst *wasmInstance, mod api.Module, ptr, capacity uint32) int32 {
	if inst == nil || uint64(len(inst.reply)) > uint64(capacity) {
		return -1
	}
	if !mod.Memory().Write(ptr, inst.reply) {
		return -1
	}
	n := len(inst.reply)
	inst.reply = nil
	return int32(n) //nolint:gosec // at most a few MiB
}

// errHostRequest is a malformed host call: it is not an action, and is
// neither decided nor audited.
var errHostRequest = errors.New("bad host call")

// host runs host function name, through policy: the action is
// plugin.host.call, target <plugin>/<name>. A host function the manifest
// does not grant, or a host its grant does not allow, is denied and
// audited.
func (p *plugin) host(ctx context.Context, inst *wasmInstance, name string, req []byte) (any, error) {
	// What the plugin chose is audited scrubbed: the function's name, the
	// host, the TLS server name and ALPN, a denial's reason, an error.
	scrub := p.scrubber()
	switch {
	case name == hostHTTP, name == hostNetDial, name == hostTLSDial:
	case isHostFunc(name):
		return p.hostService(ctx, name, req)
	case !idRE().MatchString(name), scrub.ScrubFold(name) != name:
		name = "invalid"
	}
	preq := policy.Request{
		ActorKind: policy.ActorHub,
		ActorID:   actorID,
		Action:    policy.PluginHostCall,
		Target:    p.m.Name + "/" + name,
		Detail:    map[string]any{"plugin": p.m.Name, "version": p.m.Version, "function": name},
	}
	deny := func(format string, args ...any) {
		reason := scrub.ScrubFold(fmt.Sprintf(format, args...))
		preq.Precheck = func(context.Context) error {
			return fmt.Errorf("plugin %s: %s: %w", p.m.Name, reason, policy.ErrDenied)
		}
	}
	var run func(context.Context) (any, error)
	sent := 0 // an http call's request body, for its roll-up
	switch name {
	case hostHTTP:
		var hr httpRequest
		var hreq *http.Request
		var hostport string
		var timeout time.Duration
		err := json.Unmarshal(req, &hr)
		if err != nil {
			err = fmt.Errorf("%w: http: %w", errHostRequest, err)
		} else if hreq, hostport, timeout, err = hr.build(p.httpLimits()); err == nil {
			// The host and method only: a path or a query may hold a secret.
			preq.Detail["method"], preq.Detail["host"] = hreq.Method, scrub.ScrubFold(hostport)
		}
		switch {
		case p.m.Host.HTTP == nil && len(p.instanceHosts()) == 0:
			// Denied and audited, however malformed the request.
			deny("its manifest grants no http host function")
		case err != nil:
			return nil, err
		case !p.httpAllowed(hostport):
			deny("its manifest does not allow http to %s", hostport)
		default:
			sent = len(hr.Body)
			run = func(ctx context.Context) (any, error) { return p.doHTTP(ctx, hreq, timeout) }
		}
	case hostNetDial, hostTLSDial:
		dr, hostport, err := parseDial(name, req)
		if err == nil {
			preq.Detail["host"] = scrub.ScrubFold(hostport)
			if dr.TLS != nil {
				alpn := make([]string, 0, len(dr.TLS.ALPN))
				for _, a := range dr.TLS.ALPN {
					alpn = append(alpn, scrub.ScrubFold(a))
				}
				preq.Detail["tls"], preq.Detail["alpn"] = dr.TLS.mode(), alpn
				if dr.TLS.ServerName != "" {
					preq.Detail["server_name"] = scrub.ScrubFold(dr.TLS.ServerName)
				}
				if dr.TLS.ClientCert != "" || dr.TLS.ClientKey != "" {
					// The fields it names, never their values.
					preq.Detail["client_cert"] = scrub.ScrubFold(dr.TLS.ClientCert + "," + dr.TLS.ClientKey)
					preq.Detail["instance"] = scrub.ScrubFold(dr.TLS.Instance)
				}
			}
		}
		// A client certificate is checked once the host is: it goes only
		// to a host its instance grants.
		why := ""
		if p.m.Protocol >= 2 && err == nil && p.httpAllowed(hostport) {
			why = p.clientCert(dr.TLS, hostport)
		}
		switch {
		case p.m.Protocol < 2:
			deny("protocol %d grants no connections: its manifest must be of format 2", p.m.Protocol)
		case err != nil:
			return nil, err
		case !p.httpAllowed(hostport):
			deny("its grants do not allow %s", hostport)
		case why != "":
			deny("%s", why)
		default:
			_, static := p.hostGrant(hostport)
			run = func(context.Context) (any, error) {
				id, err := inst.conns.open(name, hostport, static, dr.TLS)
				if err != nil {
					return nil, err
				}
				return map[string]int{"conn": id}, nil
			}
		}
	default:
		deny("no host function %q", name)
	}
	if name == hostHTTP && run != nil {
		// An allowed call is not audited on its own: it is rolled up per
		// host and hour (rollup.go). One policy does not allow goes through
		// Do, which audits it.
		if decision, _ := p.pol.Check(preq); decision == policy.Allow {
			host, _ := preq.Detail["host"].(string)
			result, err := run(ctx)
			p.rollup(ctx, host, sent, result, err)
			if err != nil {
				err = scrubbedError{msg: scrub.ScrubFold(err.Error()), err: err}
			}
			return result, err
		}
	}
	var result any
	err := p.pol.Do(ctx, preq, func(ctx context.Context) error {
		if run == nil {
			return fmt.Errorf("host function %s: %w", name, policy.ErrDenied)
		}
		var err error
		if result, err = run(ctx); err != nil {
			err = scrubbedError{msg: scrub.ScrubFold(err.Error()), err: err}
		}
		return err
	})
	return result, err
}

// scrubbedError is err with the secrets its text holds scrubbed: it is
// audited and logged.
type scrubbedError struct {
	msg string
	err error
}

func (e scrubbedError) Error() string { return e.msg }
func (e scrubbedError) Unwrap() error { return e.err }

// httpRequest is an http host call's request. Body is base64 in JSON.
type httpRequest struct {
	Method string            `json:"method"`
	URL    string            `json:"url"`
	Header map[string]string `json:"header,omitempty"`
	Body   []byte            `json:"body,omitempty"`
	// TimeoutSeconds bounds the call; 0 is httpTimeout.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// httpResponse is an http host call's result.
type httpResponse struct {
	Status int               `json:"status"`
	Header map[string]string `json:"header"`
	Body   []byte            `json:"body"`
}

// build checks the request against the plugin's limits (httpLimits) and
// makes it, with the host:port it goes to and its timeout.
func (r httpRequest) build(maxBody, _ int, maxTimeout time.Duration) (*http.Request, string, time.Duration, error) {
	method := r.Method
	if method == "" {
		method = http.MethodGet
	}
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return nil, "", 0, fmt.Errorf("%w: http: method %.16q", errHostRequest, method)
	}
	if len(r.Body) > maxBody {
		return nil, "", 0, fmt.Errorf("%w: http: body larger than %d bytes", errHostRequest, maxBody)
	}
	timeout := httpTimeout
	if r.TimeoutSeconds != 0 {
		timeout = time.Duration(r.TimeoutSeconds) * time.Second
		if r.TimeoutSeconds < 0 || timeout > maxTimeout {
			return nil, "", 0, fmt.Errorf("%w: http: timeout_seconds must be between 1 and %d", errHostRequest, int(maxTimeout.Seconds()))
		}
	}
	u, err := url.Parse(r.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, "", 0, fmt.Errorf("%w: http: want an http or https URL", errHostRequest)
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	hostport, err := allowedHost(net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return nil, "", 0, fmt.Errorf("%w: http: %w", errHostRequest, err)
	}
	req, err := http.NewRequest(method, u.String(), bytes.NewReader(r.Body)) //nolint:noctx // its context is set when it runs
	if err != nil {
		return nil, "", 0, fmt.Errorf("%w: http: %w", errHostRequest, err)
	}
	for k, v := range r.Header {
		req.Header.Set(k, v)
	}
	return req, hostport, timeout, nil
}

// allowedHost normalises a host:port of an http grant.
func allowedHost(a string) (string, error) {
	host, port, err := net.SplitHostPort(a)
	if err != nil || host == "" {
		return "", fmt.Errorf("%q: want host:port", a)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("%q: invalid port", a)
	}
	// An IP literal in its one form: [::ffff:192.168.1.50] is 192.168.1.50,
	// [fe80:0::1] is [fe80::1], so a grant matches the dial of the same IP.
	if ip, err := netip.ParseAddr(host); err == nil {
		host = ip.Unmap().String()
	}
	return net.JoinHostPort(strings.ToLower(host), strconv.Itoa(n)), nil
}

// httpAllowed reports whether the plugin's grants allow hostport: its
// static hosts, or a host its instances' settings grant.
func (p *plugin) httpAllowed(hostport string) bool {
	ok, _ := p.hostGrant(hostport)
	return ok
}

// hostGrant reports whether the plugin's grants allow hostport, and
// whether only a static host does: the dial is then checked by the address
// it reaches (dialguard.go). A host only an instance's setting grants, an
// admin typed, is not checked. A host the manifest names stays static even
// when a setting names it too: a setting cannot take the check off a fixed
// grant.
func (p *plugin) hostGrant(hostport string) (allowed, static bool) {
	if p.m.Host.HTTP != nil {
		for _, a := range p.m.Host.HTTP.Allow {
			if n, err := allowedHost(a); err == nil && n == hostport {
				return true, true
			}
		}
	}
	return slices.Contains(p.instanceHosts(), hostport), false
}

// instanceHosts are the hosts the settings of the plugin's instances grant,
// normalized.
func (p *plugin) instanceHosts() []string {
	var out []string
	for _, in := range p.m.Instances {
		for _, h := range in.Hosts {
			if n, err := allowedHost(h); err == nil && !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	return out
}

// hostRaw is net.read (write false) or net.write of conn on the n bytes at
// ptr: it never blocks. The range is checked before a read takes anything:
// a bad pointer loses no byte read ahead.
func (p *plugin) hostRaw(inst *wasmInstance, mem api.Memory, write bool, conn int32, ptr, n uint32) int32 {
	if inst == nil {
		return rawUnknown
	}
	if !inst.conns.rawCall(write) {
		// Over the second's budget: busy, for the plugin to wait a moment.
		return rawBusy
	}
	n = min(n, connBuffer)
	// A view of the guest's memory, not a copy: a read copies straight
	// into it, with no buffer of its own.
	b, ok := mem.Read(ptr, n)
	if !ok {
		return rawUnknown
	}
	if write {
		return inst.conns.write(int(conn), b)
	}
	return inst.conns.read(int(conn), b)
}

// httpClient is the http host function's client: no proxy, no redirect, a
// dial only to an allowed host, whatever the URL, and the certificate of a
// pinned host checked against its pins alone (pins.go); any other https
// host's against the system's roots.
func (p *plugin) httpClient(pins map[string][]string) *http.Client {
	// The transport's addr is the URL's host as typed: it is matched against
	// grants and pins, and dialed, in their one form (allowedHost), so
	// [::ffff:10.0.0.5]:443 is 10.0.0.5:443.
	canonical := func(addr string) (string, error) {
		hostport, err := allowedHost(addr)
		if err != nil {
			return "", fmt.Errorf("dial %s: not allowed: %w", addr, policy.ErrDenied)
		}
		return hostport, nil
	}
	dial := func(ctx context.Context, network, hostport string) (net.Conn, error) {
		ok, static := p.hostGrant(hostport)
		if !ok {
			return nil, fmt.Errorf("dial %s: not allowed: %w", hostport, policy.ErrDenied)
		}
		c, err := p.dialer(static, 5*time.Second).DialContext(ctx, network, hostport)
		if errors.Is(err, errDialRefused) {
			p.auditRefused(ctx, hostHTTP, hostport, err)
			return nil, fmt.Errorf("dial %s: %w: %w", hostport, unwrapOp(err), policy.ErrDenied)
		}
		return c, err
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				// A pinned host is reached over TLS only: plain http to its
				// host:port would send the instance's login in the clear.
				hostport, err := canonical(addr)
				if err != nil {
					return nil, err
				}
				if len(pins[hostport]) > 0 {
					p.auditRefused(ctx, hostHTTP, hostport, errPinnedPlain)
					return nil, fmt.Errorf("dial %s: %w: %w", hostport, errPinnedPlain, policy.ErrDenied)
				}
				return dial(ctx, network, hostport)
			},
			DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				hostport, err := canonical(addr)
				if err != nil {
					return nil, err
				}
				c, err := dial(ctx, network, hostport)
				if err != nil {
					return nil, err
				}
				host, _, _ := net.SplitHostPort(hostport)
				cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host}
				if pinned, ok := pins[hostport]; ok {
					cfg = pinnedTLS(host, pinned)
				}
				tc := tls.Client(c, cfg)
				hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				if err := tc.HandshakeContext(hctx); err != nil {
					_ = c.Close()
					if errors.Is(err, errPinMismatch) {
						// The host is allowed; the certificate it showed is not.
						p.auditRefused(ctx, hostHTTP, hostport, errPinMismatch)
						return nil, fmt.Errorf("dial %s: %w: %w", hostport, errPinMismatch, policy.ErrDenied)
					}
					return nil, err
				}
				return tc, nil
			},
			MaxIdleConns:    4,
			IdleConnTimeout: 30 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// doHTTP makes an allowed http request with httpClient.
func (p *plugin) doHTTP(ctx context.Context, req *http.Request, timeout time.Duration) (httpResponse, error) {
	w := p.wasm
	// The call's own bound, its body read included: the client has none.
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	pins := p.pins()
	if key := pinsKey(pins); w.client == nil || key != w.clientPins {
		if w.client != nil {
			w.client.CloseIdleConnections()
		}
		w.client, w.clientPins = p.httpClient(pins), key
	}
	resp, err := w.client.Do(req.WithContext(callCtx))
	if err != nil {
		// Its host only: a URL's path or query may hold a secret, and the
		// error is audited.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		if ctx.Err() == nil && errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("no answer within %s", timeout)
		}
		return httpResponse{}, fmt.Errorf("http %s %s: %w", req.Method, req.URL.Host, err)
	}
	defer func() { _ = resp.Body.Close() }()
	limit := p.m.httpResponseLimit()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return httpResponse{}, fmt.Errorf("http: read the response: %w", err)
	}
	if int64(len(body)) > limit {
		return httpResponse{}, fmt.Errorf("http: response larger than %d bytes", limit)
	}
	h := make(map[string]string, len(resp.Header))
	for k := range resp.Header {
		h[k] = resp.Header.Get(k)
	}
	// Every cookie a login sets, one a line: a header line holds no newline.
	if c := resp.Header.Values("Set-Cookie"); len(c) > 1 {
		h["Set-Cookie"] = strings.Join(c, "\n")
	}
	return httpResponse{Status: resp.StatusCode, Header: h, Body: body}, nil
}
