// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"github.com/gvart/hearth/internal/cluster"
)

// The cluster port over the tailnet (--cluster-tailscale, docs/tailscale.md):
// the tailnet is only a transport. The members' mutual TLS with the hub CA,
// the CA key proof between them and the join token's CA pin run over it as
// over the LAN; nothing trusts a peer for being on the tailnet.

// tailnetClusterFile keeps, in the tailnet state directory, the tailnet
// address the member advertises its cluster port at, so it advertises the
// same one at a restart without waiting for the tailnet.
const tailnetClusterFile = "cluster-address"

// tailnetPrefixes are the addresses Tailscale gives nodes: the CGNAT range
// and its IPv6 ULA.
var tailnetPrefixes = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fd7a:115c:a1e0::/48"),
}

// isTailnetHost reports whether host is a tailnet address or a MagicDNS name,
// one only the tailnet reaches.
func isTailnetHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		for _, p := range tailnetPrefixes {
			if p.Contains(ip) {
				return true
			}
		}
		return false
	}
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	return strings.HasSuffix(h, ".ts.net")
}

// clusterDialer opens the cluster's connections to tailnet addresses and
// MagicDNS names through node, and the others over the OS's TCP. nil node
// (no --tailscale) leaves the dialing to the cluster.
func clusterDialer(node tailnetNode) cluster.DialFunc {
	if node == nil {
		return nil
	}
	return tailnetDialer(node, (&net.Dialer{}).DialContext)
}

// tailnetDialer is clusterDialer with the OS's dialer os. A dial through
// the node that fails (the node not up, or an address it does not know: a
// peer reached through the host's own tailscaled, or another 100.64.0.0/10
// network) is tried again with os.
func tailnetDialer(node tailnetNode, os cluster.DialFunc) cluster.DialFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if host, _, err := net.SplitHostPort(addr); err == nil && isTailnetHost(host) {
			c, err := node.Dial(ctx, network, addr)
			if err == nil {
				return c, nil
			}
			if c, oerr := os(ctx, network, addr); oerr == nil {
				return c, nil
			}
			return nil, err
		}
		return os(ctx, network, addr)
	}
}

// tailnetClusterAddr is the cluster address to advertise on the tailnet: the
// node's IPv4 tailnet address, which every member's node reaches, else its
// IPv6 one, at port.
func tailnetClusterAddr(ips []netip.Addr, port string) (string, error) {
	var v6 string
	for _, ip := range ips {
		if !isTailnetHost(ip.String()) {
			continue
		}
		if ip.Is4() {
			return net.JoinHostPort(ip.String(), port), nil
		}
		if v6 == "" {
			v6 = net.JoinHostPort(ip.String(), port)
		}
	}
	if v6 == "" {
		return "", errors.New("the tailnet node has no tailnet address")
	}
	return v6, nil
}

// clusterTailnet is the hub's tailnet node as the cluster member uses it.
type clusterTailnet struct {
	node tailnetNode
	// dir is the node's state directory, where tailnetClusterFile is.
	dir string
	// cluster is --cluster-tailscale: the member advertises its cluster
	// port on the tailnet and listens there too.
	cluster bool
	// fan is the member's cluster listener, which the tailnet's joins once
	// the node runs, at port; advertised is the member's cluster address.
	// Set by startClusterNode with --cluster-tailscale.
	fan              *cluster.FanIn
	port, advertised string
}

// advertise returns the tailnet address to advertise the cluster at, at
// port: the one advertised before, or, on a first start, the node's once
// it runs (which this waits for: a member that clusters over the tailnet
// has no address without it).
func (c *clusterTailnet) advertise(ctx context.Context, port string, log *slog.Logger) (string, error) {
	if b, err := os.ReadFile(filepath.Join(c.dir, tailnetClusterFile)); err == nil {
		if host := strings.TrimSpace(string(b)); isTailnetHost(host) {
			return net.JoinHostPort(host, port), nil
		}
	}
	log.InfoContext(ctx, "--cluster-tailscale: waiting for the tailnet, to advertise the cluster port on it")
	_, ips, err := c.node.Up(ctx)
	if err != nil {
		return "", fmt.Errorf("--cluster-tailscale: the tailnet node is not up: %w", err)
	}
	addr, err := tailnetClusterAddr(ips, port)
	if err != nil {
		return "", fmt.Errorf("--cluster-tailscale: %w", err)
	}
	host, _, _ := net.SplitHostPort(addr)
	if err := os.WriteFile(filepath.Join(c.dir, tailnetClusterFile), []byte(host+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("--cluster-tailscale: %w", err)
	}
	return addr, nil
}

// serve waits for the node to run, then has the member's cluster listener
// take the tailnet's connections to the cluster port too, until ctx ends. A
// tailnet that fails leaves the member on the LAN.
func (c *clusterTailnet) serve(ctx context.Context, log *slog.Logger) error {
	advertised := c.advertised
	_, ips, err := c.node.Up(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.ErrorContext(ctx, "--cluster-tailscale: the cluster port is not on the tailnet", "err", err)
		}
		return nil
	}
	if now, err := tailnetClusterAddr(ips, c.port); err == nil && now != advertised {
		log.WarnContext(ctx, "--cluster-tailscale: the node's tailnet address changed; restart the hub to advertise the new one",
			"advertised", advertised, "now", now)
		if host, _, err := net.SplitHostPort(now); err == nil {
			_ = os.WriteFile(filepath.Join(c.dir, tailnetClusterFile), []byte(host+"\n"), 0o600)
		}
	}
	ln, err := c.node.Listen(":" + c.port)
	if err != nil {
		log.ErrorContext(ctx, "--cluster-tailscale: listen on the tailnet", "port", c.port, "err", err)
		return nil
	}
	if err := c.fan.Add(ln); err != nil {
		return nil // the member stopped
	}
	log.InfoContext(ctx, "cluster port on the tailnet", "address", advertised)
	return nil
}
