// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/gvart/hearth/pkg/sdk"
)

// checkArgs are node_check's arguments: the node, and what it must be.
type checkArgs struct {
	// Node is its address as the instance's nodes name it, or its
	// hostname.
	Node string `json:"node"`
	// Version is the Talos version it must run, with or without the v; ""
	// for any.
	Version string `json:"version"`
	// Healthy asks that every service runs and passes its health check.
	Healthy bool `json:"healthy"`
}

// healthChecked are the Talos services that have a health check. Talos
// reports a service without one as unknown, and one with one as unknown too
// until its first check: right after a reboot, etcd or kubelet may be
// Running before their health is known. A service missing here is only
// checked less strictly.
var healthChecked = map[string]bool{
	"apid": true, "containerd": true, "cri": true, "etcd": true, "kubelet": true, "trustd": true,
}

// nodeCheck is the node_check command, which a runbook's plugin_check runs
// until it passes: it reads the cluster now, never from the last read, and
// fails unless the node answers, runs the version asked, and, with
// healthy, has every service healthy. Its error says why, for the step.
func (x *talos) nodeCheck(ctx context.Context, in *instance, raw json.RawMessage) (sdk.Result, error) {
	var a checkArgs
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) == 0 || dec.Decode(&a) != nil {
		return sdk.Result{}, errors.New(`the arguments must be {"node": <its address or hostname>, "version": <optional>, "healthy": <optional, true or false>}`)
	}
	switch {
	case a.Node == "" || strings.ContainsAny(a.Node, " \t\r\n") || len(a.Node) > 253:
		return sdk.Result{}, errors.New("node is required: the node's address as the cluster's nodes name it, or its hostname")
	case strings.ContainsAny(a.Version, " \t\r\n") || len(a.Version) > 64:
		return sdk.Result{}, errors.New("version must be a Talos version, such as v1.12.8")
	}
	nodes, err := x.refresh(ctx, in)
	_ = x.p.SetDevices(x.devices())
	if err != nil {
		return sdk.Result{}, fmt.Errorf("read the Talos nodes through %s: %w", in.c.target(), err)
	}
	var read []string
	for _, n := range nodes {
		if n.Address != a.Node && (n.Hostname == "" || n.Hostname != a.Node) {
			read = append(read, n.Address)
			continue
		}
		data := map[string]any{"node": a.Node, "address": n.Address, "hostname": n.Hostname, "version": n.Version, "healthy": false}
		if err := a.verify(n); err != nil {
			return sdk.Result{Data: data}, err
		}
		data["healthy"] = strictlyHealthy(n) == nil
		what := "answers"
		switch {
		case a.Version != "" && a.Healthy:
			what = "runs " + n.Version + " and is healthy"
		case a.Version != "":
			what = "runs " + n.Version
		case a.Healthy:
			what = "is healthy"
		}
		return sdk.Result{Output: fmt.Sprintf("Talos node %s %s", a.Node, what), Data: data}, nil
	}
	return sdk.Result{}, fmt.Errorf("node %s is not among the nodes read through %s (%s): name it as the instance's nodes do",
		a.Node, in.c.target(), strings.Join(read, ", "))
}

// verify checks the node n that was read.
func (a checkArgs) verify(n Node) error {
	if n.Error != "" {
		return fmt.Errorf("node %s cannot be read: %s", a.Node, n.Error)
	}
	if a.Version != "" && strings.TrimPrefix(n.Version, "v") != strings.TrimPrefix(a.Version, "v") {
		return fmt.Errorf("node %s runs %s, not %s", a.Node, n.Version, a.Version)
	}
	if !a.Healthy {
		return nil
	}
	if err := strictlyHealthy(n); err != nil {
		return fmt.Errorf("node %s (%s) is not healthy: %w", a.Node, n.Version, err)
	}
	return nil
}

// strictlyHealthy fails unless every service of n runs and none fails its
// health check, and the services with a health check passed it: stricter
// than n.Healthy, which the devices show.
func strictlyHealthy(n Node) error {
	var bad []string
	for _, s := range n.Services {
		if s.State != "Running" && s.State != "Finished" || s.Health == healthUnhealthy ||
			s.Health != healthHealthy && healthChecked[s.ID] {
			msg := s.ID + " " + s.State + " " + s.Health
			if s.Message != "" {
				msg += ": " + s.Message
			}
			bad = append(bad, msg)
		}
	}
	if len(bad) == 0 && !n.Healthy {
		bad = append(bad, "no services reported")
	}
	if len(bad) > 0 {
		return errors.New(strings.Join(bad, "; "))
	}
	return nil
}
