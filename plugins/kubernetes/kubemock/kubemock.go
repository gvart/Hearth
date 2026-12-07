// SPDX-License-Identifier: AGPL-3.0-only

// Package kubemock is a fake Kubernetes API server for tests: list (paged
// with limit and continue), watch (with bookmarks, timeoutSeconds, replay
// from a resource version and 410 Gone after a compaction), pod logs, and
// the writes of the plugin's commands (GET, PATCH and DELETE of one object,
// a workload's scale, a pod's eviction), for the resources the plugin
// reads. It serves over TLS with certificates of its own CA, HTTP/2 and
// HTTP/1.1 (or HTTP/1.1 only), and takes a bearer token or a client
// certificate of that CA. It can play a stalled API, dropped watches, a
// refused eviction, a malformed or oversize object and a write whose answer
// never comes.
package kubemock

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Paths are the list paths the fake serves, as the API server does.
var Paths = []string{
	"/api/v1/nodes", "/api/v1/namespaces", "/api/v1/pods", "/api/v1/events",
	"/apis/apps/v1/deployments", "/apis/apps/v1/statefulsets", "/apis/apps/v1/daemonsets",
}

// Path names.
const (
	Nodes        = "/api/v1/nodes"
	Namespaces   = "/api/v1/namespaces"
	Pods         = "/api/v1/pods"
	Events       = "/api/v1/events"
	Deployments  = "/apis/apps/v1/deployments"
	StatefulSets = "/apis/apps/v1/statefulsets"
	DaemonSets   = "/apis/apps/v1/daemonsets"
)

// PKI is the cluster's CA: it signs the API server's certificate and the
// clients'.
type PKI struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	// CAPEM is the CA certificate, PEM.
	CAPEM []byte
}

// NewPKI makes a CA.
func NewPKI() (*PKI, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "kubernetes"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &PKI{cert: cert, key: key, CAPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}, nil
}

var serial atomic.Int64

// issue signs tmpl: the certificate and its key, PEM.
func (p *PKI) issue(tmpl *x509.Certificate) (crt, key []byte, err error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tmpl.SerialNumber = big.NewInt(serial.Add(1) + 1)
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.cert, &k.PublicKey, p.key)
	if err != nil {
		return nil, nil, err
	}
	kd, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd}), nil
}

// Client issues a client certificate for user, valid until notAfter (in
// the past for an expired one): it and its key, PEM.
func (p *PKI) Client(user string, notAfter time.Time) (crt, key []byte, err error) {
	return p.issue(&x509.Certificate{
		Subject:   pkix.Name{CommonName: user, Organization: []string{"hearth:readers"}},
		NotBefore: notAfter.Add(-48 * time.Hour), NotAfter: notAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
}

func (p *PKI) serverCert() (tls.Certificate, error) {
	crt, key, err := p.issue(&x509.Certificate{
		Subject:   pkix.Name{CommonName: "kube-apiserver"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}, DNSNames: []string{"localhost", "kubernetes.default"},
	})
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.X509KeyPair(crt, key)
}

// Base64 is b as a kubeconfig holds certificate data.
func Base64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// Options set the fake up.
type Options struct {
	// PKI is the cluster's CA; nil makes one.
	PKI *PKI
	// Token is the bearer token it takes; empty takes none.
	Token string
	// HTTP1Only offers only http/1.1 in the handshake.
	HTTP1Only bool
	// PageSize is the most items a list page holds; 0 is 500 (what a
	// client asks for).
	PageSize int
}

// Server is the fake API server.
type Server struct {
	srv  *httptest.Server
	opts Options
	// PKI is its CA.
	PKI *PKI

	mu       sync.Mutex
	rv       int
	objs     map[string]map[string][]byte // path -> key -> object JSON
	watchers map[string][]*watcher
	history  map[string][]event // every change by path, to replay a watch
	logs     map[string]string  // namespace/pod/container -> log
	// compacted is, by path, the oldest resource version a watch may start
	// from; older ones answer 410 Gone.
	compacted map[string]int
	lists     map[string]int
	watches   map[string]int
	actions   []string
	refuse    map[string]int
	stalled   bool
	stall     chan struct{}
	// noAnswer makes writes hang up without an answer, after acting.
	noAnswer bool
	// endless makes every list page empty, with a continue token.
	endless bool
	// requests counts the requests that reached the handler, by user.
	users map[string]int
}

type event struct {
	rv   int
	line []byte
}

type watcher struct {
	ch   chan []byte
	done chan struct{}
	once sync.Once
}

func (w *watcher) drop() { w.once.Do(func() { close(w.done) }) }

// New starts a fake API server on 127.0.0.1.
func New(o Options) (*Server, error) {
	if o.PKI == nil {
		p, err := NewPKI()
		if err != nil {
			return nil, err
		}
		o.PKI = p
	}
	if o.PageSize <= 0 {
		o.PageSize = 500
	}
	cert, err := o.PKI.serverCert()
	if err != nil {
		return nil, err
	}
	s := &Server{
		opts: o, PKI: o.PKI,
		objs: map[string]map[string][]byte{}, watchers: map[string][]*watcher{}, history: map[string][]event{},
		logs: map[string]string{}, compacted: map[string]int{}, lists: map[string]int{}, watches: map[string]int{},
		refuse: map[string]int{}, stall: make(chan struct{}), users: map[string]int{},
	}
	for _, p := range Paths {
		s.objs[p] = map[string][]byte{}
	}
	pool := x509.NewCertPool()
	pool.AddCert(o.PKI.cert)
	s.srv = httptest.NewUnstartedServer(http.HandlerFunc(s.serve))
	s.srv.Config.ErrorLog = log.New(io.Discard, "", 0) // dropped connections are part of the tests
	s.srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12,
		ClientAuth: tls.VerifyClientCertIfGiven, ClientCAs: pool,
	}
	if !o.HTTP1Only {
		s.srv.EnableHTTP2 = true
	} else {
		s.srv.TLS.NextProtos = []string{"http/1.1"}
	}
	s.srv.StartTLS()
	return s, nil
}

// Close stops the server, ending every watch.
func (s *Server) Close() {
	s.mu.Lock()
	for _, ws := range s.watchers {
		for _, w := range ws {
			w.drop()
		}
	}
	if s.stalled {
		s.stalled = false
		close(s.stall)
	}
	s.mu.Unlock()
	s.srv.Close()
}

// URL is the server's URL, https://127.0.0.1:port.
func (s *Server) URL() string { return s.srv.URL }

// HostPort is the server's host:port.
func (s *Server) HostPort() string { return strings.TrimPrefix(s.srv.URL, "https://") }

// Fingerprint is the SHA-256 of the server's certificate, hex.
func (s *Server) Fingerprint() string {
	sum := sha256.Sum256(s.srv.Certificate().Raw)
	return hex.EncodeToString(sum[:])
}

// Kubeconfig is a kubeconfig for the server with a token (if tok is set),
// or a client certificate and key (PEM).
func (s *Server) Kubeconfig(tok string, crt, key []byte) string {
	user := fmt.Sprintf("{token: %s}", tok)
	if tok == "" {
		user = fmt.Sprintf("{client-certificate-data: %s, client-key-data: %s}", Base64(crt), Base64(key))
	}
	return fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: lab
clusters:
- name: lab
  cluster: {server: %q, certificate-authority-data: %s}
contexts:
- name: lab
  context: {cluster: lab, user: admin}
users:
- name: admin
  user: %s
`, s.srv.URL, Base64(s.PKI.CAPEM), user)
}

// SetStalled holds every request after the TLS handshake until it is set
// false again: an API server that does not answer.
func (s *Server) SetStalled(stalled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case stalled && !s.stalled:
		s.stall = make(chan struct{})
	case !stalled && s.stalled:
		close(s.stall)
	}
	s.stalled = stalled
}

// SetEndlessPages makes every list page empty, with a continue token: a
// server that never ends a list.
func (s *Server) SetEndlessPages(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.endless = v
}

// SetNoAnswer makes writes act, then hang up without answering.
func (s *Server) SetNoAnswer(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noAnswer = v
}

// DropWatches ends every watch stream, as an API server restart does.
func (s *Server) DropWatches() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for path, ws := range s.watchers {
		for _, w := range ws {
			w.drop()
		}
		delete(s.watchers, path)
	}
}

// Compact makes a watch of path from a resource version up to now answer
// 410 Gone, as after an etcd compaction, and ends its watches.
func (s *Server) Compact(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.compacted[path] = s.rv + 1
	for _, w := range s.watchers[path] {
		w.drop()
	}
	delete(s.watchers, path)
}

// Refuse makes the next n evictions of pod namespace/name answer 429, as a
// PodDisruptionBudget does.
func (s *Server) Refuse(nsName string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuse[nsName] = n
}

// SetLog sets the log of a pod's container.
func (s *Server) SetLog(ns, pod, container, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs[ns+"/"+pod+"/"+container] = text
}

// Lists is the number of list requests of path so far.
func (s *Server) Lists(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lists[path]
}

// Watches is the number of watch requests of path so far.
func (s *Server) Watches(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.watches[path]
}

// Actions are the requests other than lists and watches so far: "METHOD
// path".
func (s *Server) Actions() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.actions)
}

// Users are the users the requests so far came as ("token" or a client
// certificate's common name), with their counts.
func (s *Server) Users() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]int{}
	for k, v := range s.users {
		out[k] = v
	}
	return out
}

// Object is a copy of the object at key of list path ("ns/name", or
// "/name" for a cluster-scoped one), nil if none.
func (s *Server) Object(path, key string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.objs[path][key]
	if !ok {
		return nil
	}
	var o map[string]any
	_ = json.Unmarshal(b, &o)
	return o
}

// Count is the number of objects of path.
func (s *Server) Count(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.objs[path])
}

// ObjKey is the key of o: "namespace/name".
func ObjKey(o map[string]any) string {
	m, _ := o["metadata"].(map[string]any)
	ns, _ := m["namespace"].(string)
	name, _ := m["name"].(string)
	return ns + "/" + name
}

// Put adds or replaces o and tells the watchers of path.
func (s *Server) Put(path string, o map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.putLocked(path, o)
}

func (s *Server) putLocked(path string, o map[string]any) {
	s.rv++
	o["metadata"].(map[string]any)["resourceVersion"] = strconv.Itoa(s.rv)
	typ := "MODIFIED"
	if _, ok := s.objs[path][ObjKey(o)]; !ok {
		typ = "ADDED"
	}
	b, _ := json.Marshal(o)
	s.objs[path][ObjKey(o)] = b
	s.notify(path, typ, b)
}

// PutRaw stores raw as the object at key of path, as it is, malformed or
// not, and tells the watchers of path.
func (s *Server) PutRaw(path, key string, raw []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rv++
	s.objs[path][key] = raw
	s.notify(path, "MODIFIED", raw)
}

// Delete removes o and tells the watchers of path.
func (s *Server) Delete(path string, o map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delLocked(path, ObjKey(o))
}

func (s *Server) delLocked(path, key string) {
	b, ok := s.objs[path][key]
	if !ok {
		return
	}
	s.rv++
	delete(s.objs[path], key)
	s.notify(path, "DELETED", b)
}

func (s *Server) notify(path, typ string, obj []byte) {
	line := make([]byte, 0, len(obj)+32)
	line = append(line, `{"type":"`...)
	line = append(line, typ...)
	line = append(line, `","object":`...)
	line = append(line, obj...)
	line = append(line, "}\n"...)
	s.history[path] = append(s.history[path], event{rv: s.rv, line: line})
	s.watchers[path] = slices.DeleteFunc(s.watchers[path], func(w *watcher) bool {
		select {
		case w.ch <- line:
			return false
		default:
			w.drop() // a watcher that fell behind loses its watch, as on the API server
			return true
		}
	})
}

// Bookmark sends a BOOKMARK at the current resource version to the
// watchers of path.
func (s *Server) Bookmark(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	line := fmt.Appendf(nil, `{"type":"BOOKMARK","object":{"metadata":{"resourceVersion":"%d"}}}`+"\n", s.rv)
	for _, w := range s.watchers[path] {
		select {
		case w.ch <- line:
		default:
		}
	}
}

type status struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Reason  string `json:"reason,omitempty"`
	Code    int    `json:"code"`
}

func writeStatus(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(status{Kind: "Status", Code: code, Message: msg})
}

// user is who r comes as: "token", a verified client certificate's common
// name, or "" when neither.
func (s *Server) user(r *http.Request) string {
	if s.opts.Token != "" && r.Header.Get("Authorization") == "Bearer "+s.opts.Token {
		return "token"
	}
	if r.TLS != nil && len(r.TLS.VerifiedChains) > 0 {
		return r.TLS.VerifiedChains[0][0].Subject.CommonName
	}
	return ""
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	stall := s.stall
	stalled := s.stalled
	s.mu.Unlock()
	if stalled {
		select {
		case <-stall:
		case <-r.Context().Done():
			return
		}
	}
	user := s.user(r)
	if user == "" {
		writeStatus(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	s.mu.Lock()
	s.users[user]++
	s.mu.Unlock()
	if strings.HasSuffix(r.URL.Path, "/log") {
		s.serveLog(w, r)
		return
	}
	s.mu.Lock()
	if _, list := s.objs[r.URL.Path]; !list || r.URL.Query().Get("fieldSelector") != "" {
		s.actions = append(s.actions, r.Method+" "+r.URL.Path)
	}
	s.mu.Unlock()
	if s.serveObject(w, r) {
		return
	}
	s.mu.Lock()
	if _, ok := s.objs[r.URL.Path]; !ok {
		s.mu.Unlock()
		writeStatus(w, http.StatusNotFound, "the server could not find the requested resource")
		return
	}
	if r.URL.Query().Get("watch") == "1" || r.URL.Query().Get("watch") == "true" {
		s.serveWatch(w, r) // unlocks
		return
	}
	s.serveList(w, r) // unlocks
}

func (s *Server) serveLog(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(r.URL.Path, "/") // "", api, v1, namespaces, ns, pods, pod, log
	if len(parts) != 8 {
		writeStatus(w, http.StatusNotFound, "not found")
		return
	}
	s.mu.Lock()
	s.actions = append(s.actions, r.Method+" "+r.URL.Path)
	text, ok := s.logs[parts[4]+"/"+parts[6]+"/"+r.URL.Query().Get("container")]
	var containers []string
	if r.URL.Query().Get("container") == "" {
		// As an API server: a pod of one container gives its log, one of
		// several wants it named.
		for k, v := range s.logs {
			if c, found := strings.CutPrefix(k, parts[4]+"/"+parts[6]+"/"); found {
				text, ok = v, true
				containers = append(containers, c)
			}
		}
	}
	s.mu.Unlock()
	if len(containers) > 1 {
		slices.Sort(containers)
		writeStatus(w, http.StatusBadRequest, "a container name must be specified for pod "+parts[6]+
			", choose one of: ["+strings.Join(containers, " ")+"]")
		return
	}
	if !ok {
		writeStatus(w, http.StatusNotFound, `pods "`+parts[6]+`" not found`)
		return
	}
	if n, err := strconv.Atoi(r.URL.Query().Get("tailLines")); err == nil && n >= 0 {
		lines := strings.SplitAfter(text, "\n")
		if lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		text = strings.Join(lines[max(0, len(lines)-n):], "")
	}
	if n, err := strconv.Atoi(r.URL.Query().Get("limitBytes")); err == nil && n >= 0 && n < len(text) {
		text = text[:n]
	}
	_, _ = io.WriteString(w, text)
}

// serveWatch streams the changes of r's path after its resource version;
// s.mu is held and released.
func (s *Server) serveWatch(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	s.watches[path]++
	from, _ := strconv.Atoi(r.URL.Query().Get("resourceVersion"))
	if from < s.compacted[path] {
		s.mu.Unlock()
		writeStatus(w, http.StatusGone, "too old resource version: "+strconv.Itoa(from))
		return
	}
	wt := &watcher{ch: make(chan []byte, 1<<16), done: make(chan struct{})}
	for _, e := range s.history[path] {
		if e.rv > from {
			select {
			case wt.ch <- e.line:
			default:
			}
		}
	}
	s.watchers[path] = append(s.watchers[path], wt)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.watchers[path] = slices.DeleteFunc(s.watchers[path], func(x *watcher) bool { return x == wt })
	}()
	ctx := r.Context()
	if sec, err := strconv.Atoi(r.URL.Query().Get("timeoutSeconds")); err == nil && sec > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(sec)*time.Second)
		defer cancel()
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	if fl != nil {
		fl.Flush()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-wt.done:
			return
		case line := <-wt.ch:
			// A dropped watch sends nothing more, as a restarted API
			// server's: select may pick a line though done is closed.
			select {
			case <-wt.done:
				return
			default:
			}
			if _, err := w.Write(line); err != nil {
				return
			}
			// Flush what is queued at once, as the API server's
			// encoder does per event.
			for more := true; more; {
				select {
				case l := <-wt.ch:
					if _, err := w.Write(l); err != nil {
						return
					}
				default:
					more = false
				}
			}
			if fl != nil {
				fl.Flush()
			}
		}
	}
}

// serveList serves a page of r's path, paged by limit (at most the page
// size) with the offset as continue token; s.mu is held and released.
func (s *Server) serveList(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	s.lists[path]++
	objs := s.objs[path]
	keys := make([]string, 0, len(objs))
	nodeName, byNode := strings.CutPrefix(r.URL.Query().Get("fieldSelector"), "spec.nodeName=")
	for k, b := range objs {
		if byNode && !strings.Contains(string(b), `"nodeName":"`+nodeName+`"`) {
			continue
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	limit := s.opts.PageSize
	if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l > 0 && l < limit {
		limit = l
	}
	// A continue token is the offset of the next page and the resource
	// version of the list's first page: every page of a list reports the
	// first page's, as the API server's do (it serves them all from that
	// version's snapshot). A change between two pages may shift what this
	// fake's next page holds; a watch from the list's version replays it.
	offset, rv, _ := strings.Cut(r.URL.Query().Get("continue"), ":")
	from, _ := strconv.Atoi(offset)
	listRV, err := strconv.Atoi(rv)
	if err != nil {
		listRV = s.rv
	}
	from = min(from, len(keys))
	to := min(from+limit, len(keys))
	var buf strings.Builder
	cont := ""
	if to < len(keys) {
		cont = strconv.Itoa(to) + ":" + strconv.Itoa(listRV)
	}
	if s.endless {
		from, to, cont = 0, 0, strconv.Itoa(s.lists[path])
	}
	fmt.Fprintf(&buf, `{"kind":"List","apiVersion":"v1","metadata":{"resourceVersion":"%d","continue":%q},"items":[`, listRV, cont)
	for i, k := range keys[from:to] {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.Write(objs[k])
	}
	buf.WriteString("]}\n")
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, buf.String())
}

// objectPath maps the path of one object to the list path it is kept under
// and its key there, and names its subresource ("scale", "eviction").
func objectPath(p string) (list, key, sub string, ok bool) {
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	switch {
	case len(parts) == 4 && parts[0] == "api" && parts[2] == "nodes":
		return Nodes, "/" + parts[3], "", true
	case len(parts) >= 6 && parts[0] == "api" && parts[2] == "namespaces" && parts[4] == "pods":
		return Pods, parts[3] + "/" + parts[5], strings.Join(parts[6:], "/"), true
	case len(parts) >= 7 && parts[0] == "apis" && parts[1] == "apps" && parts[3] == "namespaces":
		return "/apis/apps/v1/" + parts[5], parts[4] + "/" + parts[6], strings.Join(parts[7:], "/"), true
	}
	return "", "", "", false
}

// mergeInto applies a JSON merge patch (RFC 7386) to o.
func mergeInto(o, patch map[string]any) {
	for k, v := range patch {
		pv, isMap := v.(map[string]any)
		ov, _ := o[k].(map[string]any)
		switch {
		case v == nil:
			delete(o, k)
		case isMap && ov != nil:
			mergeInto(ov, pv)
		case isMap:
			o[k] = map[string]any{}
			mergeInto(o[k].(map[string]any), pv)
		default:
			o[k] = v
		}
	}
}

// hangUp drops the connection of w without an answer.
func hangUp(w http.ResponseWriter) {
	if hj, ok := w.(http.Hijacker); ok {
		if c, _, err := hj.Hijack(); err == nil {
			_ = c.Close()
			return
		}
	}
	panic(http.ErrAbortHandler) // HTTP/2: resets the stream
}

// serveObject serves a request on one object and reports whether the path
// was one.
func (s *Server) serveObject(w http.ResponseWriter, r *http.Request) bool {
	list, key, sub, ok := objectPath(r.URL.Path)
	if !ok {
		return false
	}
	s.mu.Lock()
	b, found := s.objs[list][key]
	noAnswer := s.noAnswer
	refuse := s.refuse[key]
	if r.Method == http.MethodPost && sub == "eviction" && refuse > 0 {
		s.refuse[key]--
	}
	s.mu.Unlock()
	if !found {
		writeStatus(w, http.StatusNotFound, "not found")
		return true
	}
	var o map[string]any
	_ = json.Unmarshal(b, &o)
	answer := func(code int, v any) {
		if noAnswer && r.Method != http.MethodGet {
			hangUp(w)
			return
		}
		if st, ok := v.(string); ok {
			writeStatus(w, code, st)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	switch {
	case r.Method == http.MethodGet && sub == "":
		answer(http.StatusOK, o)
	case r.Method == http.MethodPatch && (sub == "" || sub == "scale"):
		var patch map[string]any
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&patch); err != nil {
			writeStatus(w, http.StatusBadRequest, err.Error())
			return true
		}
		if o == nil {
			writeStatus(w, http.StatusInternalServerError, "the stored object is malformed")
			return true
		}
		mergeInto(o, patch)
		s.Put(list, o)
		answer(http.StatusOK, o)
	case r.Method == http.MethodDelete && sub == "":
		s.mu.Lock()
		s.delLocked(list, key)
		s.mu.Unlock()
		answer(http.StatusOK, "")
	case r.Method == http.MethodPost && sub == "eviction":
		if refuse > 0 {
			writeStatus(w, http.StatusTooManyRequests, "Cannot evict pod as it would violate the pod's disruption budget.")
			return true
		}
		s.mu.Lock()
		s.delLocked(list, key)
		s.mu.Unlock()
		answer(http.StatusCreated, "")
	default:
		writeStatus(w, http.StatusMethodNotAllowed, "method not allowed")
	}
	return true
}
