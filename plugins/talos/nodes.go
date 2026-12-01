// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

// Service health, as Node.Services report it.
const (
	healthHealthy   = "healthy"
	healthUnhealthy = "unhealthy"
	healthUnknown   = "unknown"
)

// Node is what the Talos API reports for one node.
type Node struct {
	// Address is the address or name the node is read at, as the
	// instance's nodes name it.
	Address string `json:"address"`
	// Hostname is the node's own hostname.
	Hostname string `json:"hostname"`
	// Error is why the node could not be read; the other fields are then
	// empty.
	Error string `json:"error,omitempty"`
	// Version is the Talos version tag, e.g. v1.12.7.
	Version  string `json:"version"`
	Arch     string `json:"arch"`
	Platform string `json:"platform"`
	// Healthy is true when every service is running and none fails its
	// health check.
	Healthy  bool      `json:"healthy"`
	Services []Service `json:"services"`
	// MemTotal and MemAvailable are in bytes.
	MemTotal     uint64    `json:"mem_total"`
	MemAvailable uint64    `json:"mem_available"`
	Load1        float64   `json:"load1"`
	Load5        float64   `json:"load5"`
	Load15       float64   `json:"load15"`
	BootTime     time.Time `json:"boot_time"`
}

// Service is a Talos system service (machined, apid, etcd, kubelet, ...).
type Service struct {
	ID    string `json:"id"`
	State string `json:"state"`
	// Health is healthHealthy, healthUnhealthy or healthUnknown (a service
	// without a health check).
	Health  string `json:"health"`
	Message string `json:"message,omitempty"`
}

const (
	// maxServices caps the services read for one node.
	maxServices = 100
	// maxNodes caps the nodes an instance reads.
	maxNodes = 64
)

// read reads every node once through the first endpoint that answers: one
// call per read method, each fanned out to all nodes by apid. A node apid
// cannot reach comes back with its Error set; read fails only when no
// endpoint answers.
func (c *client) read(ctx context.Context) ([]Node, error) {
	var errs []error
	for _, ep := range c.order() {
		actx, cancel := context.WithTimeout(ctx, c.attempt)
		nodes, err := c.readAt(actx, ep)
		timedOut := actx.Err() != nil
		cancel()
		if err == nil {
			c.answered(ep)
			return nodes, nil
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s: no answer in time", ep)
		}
		if timedOut {
			err = fmt.Errorf("no answer within %s", c.attempt)
		}
		errs = append(errs, fmt.Errorf("%s: %w", ep, err))
	}
	return nil, errors.Join(errs...)
}

func (c *client) readAt(ctx context.Context, endpoint string) ([]Node, error) {
	byNode := map[string]*Node{}
	var order []string
	get := func(m meta) *Node {
		key := m.hostname
		n, ok := byNode[key]
		if !ok {
			n = &Node{Address: key}
			byNode[key] = n
			order = append(order, key)
		}
		if m.err != "" && n.Error == "" {
			n.Error = m.err
		}
		return n
	}
	for _, step := range []struct {
		method string
		fn     func(*Node, field) error
	}{
		{methodVersion, decodeVersion},
		{methodHostname, decodeHostname},
		{methodServiceList, decodeServices},
		{methodMemory, decodeMemory},
		{methodLoadAvg, decodeLoad},
		{methodSystemStat, decodeStat},
	} {
		b, err := c.callAt(ctx, endpoint, step.method)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", step.method, err)
		}
		metas, err := replies(b, func(m meta, f field) error { return step.fn(get(m), f) })
		if err != nil {
			return nil, fmt.Errorf("%s: %w", step.method, err)
		}
		for _, m := range metas {
			get(m) // a reply with no fields but an error
		}
		if len(order) > maxNodes {
			return nil, fmt.Errorf("%s: more than %d nodes answered", step.method, maxNodes)
		}
	}
	out := make([]Node, 0, len(order))
	for _, k := range order {
		n := byNode[k]
		if n.Error != "" {
			*n = Node{Address: n.Address, Hostname: n.Hostname, Error: n.Error}
		} else {
			n.Healthy = healthy(n.Services)
		}
		out = append(out, *n)
	}
	slices.SortFunc(out, func(a, b Node) int { return strings.Compare(a.Address, b.Address) })
	return out, nil
}

func healthy(svcs []Service) bool {
	if len(svcs) == 0 {
		return false
	}
	for _, s := range svcs {
		if s.State != "Running" && s.State != "Finished" || s.Health == healthUnhealthy {
			return false
		}
	}
	return true
}

func decodeVersion(n *Node, f field) error {
	switch {
	case f.num == fVersionInfo && f.typ == protowire.BytesType:
		return walk(f.bytes, func(v field) error {
			switch v.num {
			case fVersionTag:
				n.Version = v.str()
			case fVersionArch:
				n.Arch = v.str()
			}
			return nil
		})
	case f.num == fPlatformInfo && f.typ == protowire.BytesType:
		return walk(f.bytes, func(v field) error {
			if v.num == fPlatformName {
				n.Platform = v.str()
			}
			return nil
		})
	}
	return nil
}

func decodeHostname(n *Node, f field) error {
	if f.num == fHostname {
		n.Hostname = f.str()
	}
	return nil
}

func decodeServices(n *Node, f field) error {
	if f.num != fServices || f.typ != protowire.BytesType || len(n.Services) >= maxServices {
		return nil
	}
	s := Service{Health: healthUnknown}
	err := walk(f.bytes, func(v field) error {
		switch v.num {
		case fServiceID:
			s.ID = v.str()
		case fServiceState:
			s.State = v.str()
		case fServiceHealth:
			if v.typ != protowire.BytesType {
				return nil
			}
			var unknown, ok bool
			if err := walk(v.bytes, func(h field) error {
				switch h.num {
				case fHealthUnknown:
					unknown = h.uint() != 0
				case fHealthHealthy:
					ok = h.uint() != 0
				case fHealthMessage:
					s.Message = h.str()
				}
				return nil
			}); err != nil {
				return err
			}
			switch {
			case unknown:
				s.Health = healthUnknown
			case ok:
				s.Health = healthHealthy
			default:
				s.Health = healthUnhealthy
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	n.Services = append(n.Services, s)
	return nil
}

func decodeMemory(n *Node, f field) error {
	if f.num != fMemInfo || f.typ != protowire.BytesType {
		return nil
	}
	// MemInfo carries /proc/meminfo as is, in KiB.
	return walk(f.bytes, func(v field) error {
		switch v.num {
		case fMemTotal:
			n.MemTotal = v.uint() * 1024
		case fMemAvailable:
			n.MemAvailable = v.uint() * 1024
		}
		return nil
	})
}

func decodeLoad(n *Node, f field) error {
	switch f.num {
	case fLoad1:
		n.Load1 = f.double()
	case fLoad5:
		n.Load5 = f.double()
	case fLoad15:
		n.Load15 = f.double()
	}
	return nil
}

func decodeStat(n *Node, f field) error {
	if f.num == fBootTime {
		if s := f.uint(); s > 0 && s < 1<<40 {
			n.BootTime = time.Unix(int64(s), 0).UTC()
		}
	}
	return nil
}
