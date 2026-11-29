// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"syscall"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// A static host, one a plugin's manifest grants (its index, registry or
// repository), is a name the plugin's author chose: it may resolve to
// anything, now or after its TTL. The hub checks the address it actually
// connects to, at the dial, so a name rebinding to the hub itself is
// refused too: never loopback, link-local (cloud metadata included),
// unspecified or multicast, nor one of the hub's own listening addresses.
// LAN addresses stay allowed (plugin-ecosystem.md, threat row E). A host
// an admin typed into an instance's setting is not checked: the admin chose
// it, and may well mean a service on the hub itself.

// errDialRefused is a static host's dial refused by the address it reached.
var errDialRefused = errors.New("refused")

// dialGuard checks the addresses a plugin's static hosts connect to.
type dialGuard struct {
	// ports are the hub's listening ports; local tells whether an address
	// is one of this machine's.
	ports map[uint16]bool
	local func(netip.Addr) bool
	// allowLocal lets static hosts reach loopback: tests only.
	allowLocal bool
}

func newDialGuard(o Options) *dialGuard {
	g := &dialGuard{ports: map[uint16]bool{}, local: isLocalAddr, allowLocal: o.allowLocalStatic}
	for _, a := range o.HubAddrs {
		if _, port, err := net.SplitHostPort(a); err == nil {
			if n, err := strconv.ParseUint(port, 10, 16); err == nil && n != 0 {
				g.ports[uint16(n)] = true
			}
		}
	}
	return g
}

// check refuses address, the ip:port a dial connects to, unless a static
// host may reach it.
func (g *dialGuard) check(address string) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: address %q", errDialRefused, address)
	}
	ip := ap.Addr().Unmap().WithZone("")
	switch {
	case g.allowLocal && ip.IsLoopback():
		return nil
	case ip.IsLoopback():
		return fmt.Errorf("%w: %s is loopback", errDialRefused, ip)
	case ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast():
		return fmt.Errorf("%w: %s is link-local", errDialRefused, ip)
	case ip.IsUnspecified():
		return fmt.Errorf("%w: %s is unspecified", errDialRefused, ip)
	case ip.IsMulticast():
		return fmt.Errorf("%w: %s is multicast", errDialRefused, ip)
	case g.ports[ap.Port()] && g.local(ip):
		return fmt.Errorf("%w: %s is the hub's own", errDialRefused, ap)
	}
	return nil
}

// control is g as a net.Dialer's Control: it runs on the address each
// attempt connects to, after the name was resolved.
func (g *dialGuard) control(_, address string, _ syscall.RawConn) error {
	return g.check(address)
}

// isLocalAddr reports whether ip is an address of one of this machine's
// interfaces.
func isLocalAddr(ip netip.Addr) bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if la, ok := netip.AddrFromSlice(n.IP); ok && la.Unmap() == ip {
				return true
			}
		}
	}
	return false
}

// dialer is how the plugin dials hostport: through the guard when the
// host is static.
func (p *plugin) dialer(static bool, timeout time.Duration) *net.Dialer {
	d := &net.Dialer{Timeout: timeout}
	if static {
		d.Control = newDialGuard(p.o).control
	}
	return d
}

// auditRefused audits a dial a static host's address refused: the
// decision allowed the host, the address it reached is not.
func (p *plugin) auditRefused(ctx context.Context, function, hostport string, err error) {
	scrub := p.scrubber()
	reason := scrub.ScrubFold(err.Error())
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = p.pol.Do(ctx, policy.Request{
		ActorKind: policy.ActorHub, ActorID: actorID, Action: policy.PluginHostCall,
		Target: p.m.Name + "/" + function,
		Detail: map[string]any{"plugin": p.m.Name, "version": p.m.Version, "function": function, "host": scrub.ScrubFold(hostport)},
		Precheck: func(context.Context) error {
			return fmt.Errorf("plugin %s: %s: %w", p.m.Name, reason, policy.ErrDenied)
		},
	}, func(context.Context) error { return nil })
}
