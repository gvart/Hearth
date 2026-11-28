// SPDX-License-Identifier: AGPL-3.0-only

package agent_test

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	stdlog "log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/agent"
	"github.com/gvart/hearth/internal/hub"
)

// tailnetHost is a hub's MagicDNS name, which only the fake tailnet reaches.
const tailnetHost = "hub-a.tail-scale.ts.net"

// fakeTailnet is the OS's network as a device with Tailscale sees it:
// loopback, plus the tailnet names it routes to a listener. Any other
// address (a LAN hub out of reach) fails at once. It records what was
// dialed, in order.
type fakeTailnet struct {
	mu     sync.Mutex
	routes map[string]string
	dialed []string
}

func (f *fakeTailnet) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	f.mu.Lock()
	f.dialed = append(f.dialed, addr)
	to, ok := f.routes[addr]
	f.mu.Unlock()
	host, _, _ := net.SplitHostPort(addr)
	if !ok && host != "127.0.0.1" {
		return nil, errors.New("fake network: no route to " + addr)
	}
	if !ok {
		to = addr
	}
	var d net.Dialer
	return d.DialContext(ctx, network, to)
}

func (f *fakeTailnet) dials() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.dialed)
}

// serveTailnet serves h's agent handler on a new listener, the hub's agent
// port on the tailnet, with a certificate of its CA naming hosts (the tailnet
// host, as `hearth hub --tailscale` does). It returns the listener's address.
func serveTailnet(t *testing.T, h *restartableHub, hosts ...string) string {
	t.Helper()
	if len(hosts) == 0 {
		hosts = []string{tailnetHost}
	}
	cert, err := h.ca.IssueServerCert(hosts, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{
		Handler:           h.handler,
		TLSConfig:         hub.TLSConfigFunc(h.ca, func() *tls.Certificate { return &cert }),
		ReadHeaderTimeout: 5 * time.Second,
		ErrorLog:          stdlog.New(io.Discard, "", 0),
	}
	go func() { _ = srv.ServeTLS(ln, "", "") }()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().String()
}

// TestRunFailsOverToTailnet: a master's tailnet URL comes after every LAN
// URL in the hub list, the agent saves it as listed, and when no LAN hub
// answers it reaches the master over the tailnet, with the same mutual TLS
// and hub CA (#436).
func TestRunFailsOverToTailnet(t *testing.T) {
	c := &cluster{}
	ma := &member{c: c}
	a := startClusterHub(t, time.Second, nil, ma)
	ma.url = a.url
	const lanB = "https://192.0.2.2:7443" // another master, out of reach
	tailnetURL := "https://" + tailnetHost + ":7443"
	c.urls = []string{a.url, lanB, tailnetURL}
	c.setLeader(a.url)
	tn := &fakeTailnet{routes: map[string]string{tailnetHost + ":7443": serveTailnet(t, a)}}

	id, dataDir := a.join(t)
	ag := startAgentWith(t, agent.WithDialer(agent.Config{DataDir: dataDir}, tn.dial))
	waitFor(t, 10*time.Second, "connection to A on the LAN", connectedTo(a, id, 1))
	want := a.url + "\n" + lanB + "\n" + tailnetURL + "\n"
	waitFor(t, 5*time.Second, "the hub list to be saved", func() bool {
		raw, err := os.ReadFile(filepath.Join(dataDir, agent.HubsFile))
		return err == nil && string(raw) == want
	})
	if d := tn.dials(); slices.Contains(d, tailnetHost+":7443") {
		t.Fatalf("dialed the tailnet while the LAN hub answered: %v", d)
	}

	a.stop() // A's LAN listener goes; its tailnet one stays
	waitFor(t, 10*time.Second, "failover to A over the tailnet", connectedTo(a, id, 2))
	ag.assertRunning(t)
	d := tn.dials()
	first := slices.Index(d, tailnetHost+":7443")
	lanA := strings.TrimPrefix(a.url, "https://")
	if first < 0 || !slices.Contains(d[:first], lanA) || !slices.Contains(d[:first], "192.0.2.2:7443") {
		t.Errorf("dials %v: want both LAN hubs tried before the tailnet", d)
	}
}

// TestRunRefusesTailnetOfAnotherCA: a tailnet address serving a certificate
// that names it but comes from another CA is refused by the agent's CA pin:
// the tailnet earns no trust.
func TestRunRefusesTailnetOfAnotherCA(t *testing.T) {
	c := &cluster{}
	ma := &member{c: c}
	a := startClusterHub(t, time.Second, nil, ma)
	ma.url = a.url
	tailnetURL := "https://" + tailnetHost + ":7443"
	c.urls = []string{a.url, tailnetURL}
	c.setLeader(a.url)
	// Another hub, with a CA of its own, at A's tailnet name.
	other := startClusterHub(t, time.Second, nil, &member{c: &cluster{}})
	tn := &fakeTailnet{routes: map[string]string{tailnetHost + ":7443": serveTailnet(t, other)}}

	id, dataDir := a.join(t)
	ag := startAgentWith(t, agent.WithDialer(agent.Config{DataDir: dataDir}, tn.dial))
	waitFor(t, 10*time.Second, "connection to A on the LAN", connectedTo(a, id, 1))
	waitFor(t, 5*time.Second, "the hub list to be saved", func() bool {
		raw, err := os.ReadFile(filepath.Join(dataDir, agent.HubsFile))
		return err == nil && string(raw) == a.url+"\n"+tailnetURL+"\n"
	})

	a.stop()
	waitFor(t, 10*time.Second, "the agent to refuse the other CA's certificate", func() bool {
		return strings.Contains(ag.logs.String(), "certificate signed by unknown authority")
	})
	if strings.Contains(other.logs.String(), "agent connected") {
		t.Error("the agent connected to the hub of another CA")
	}
	ag.assertRunning(t)
}

// TestRunRefusesTailnetCertOfAnotherHub: the agent's check binds to the
// host in the URL. A certificate of the same hub CA that names another hub
// (hub-b's) does not pass at hub-a's tailnet name.
func TestRunRefusesTailnetCertOfAnotherHub(t *testing.T) {
	c := &cluster{}
	ma := &member{c: c}
	a := startClusterHub(t, time.Second, nil, ma)
	ma.url = a.url
	tailnetURL := "https://" + tailnetHost + ":7443"
	c.urls = []string{a.url, tailnetURL}
	c.setLeader(a.url)
	tn := &fakeTailnet{routes: map[string]string{tailnetHost + ":7443": serveTailnet(t, a, "hub-b.tail-scale.ts.net")}}

	id, dataDir := a.join(t)
	ag := startAgentWith(t, agent.WithDialer(agent.Config{DataDir: dataDir}, tn.dial))
	waitFor(t, 10*time.Second, "connection to A on the LAN", connectedTo(a, id, 1))
	waitFor(t, 5*time.Second, "the hub list to be saved", func() bool {
		raw, err := os.ReadFile(filepath.Join(dataDir, agent.HubsFile))
		return err == nil && string(raw) == a.url+"\n"+tailnetURL+"\n"
	})
	a.stop()
	waitFor(t, 10*time.Second, "the agent to refuse a certificate for another name", func() bool {
		return strings.Contains(ag.logs.String(), "certificate is valid for hub-b.tail-scale.ts.net, not "+tailnetHost)
	})
	if strings.Count(a.logs.String(), `msg="agent connected" device_id=`+id) != 1 {
		t.Error("the agent connected at a name its hub's certificate does not have")
	}
	ag.assertRunning(t)
}
