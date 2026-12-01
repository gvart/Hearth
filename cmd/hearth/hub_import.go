// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/gvart/hearth/internal/discovery"
)

// leaseSources returns the lease files the hub imports hosts from; none if
// --dhcp-leases is not set. Discovery-source plugins, such as Pi-hole and
// NetAlertX, are asked at each import instead (hub.PluginHostSources).
func leaseSources(opts hubOptions) ([]discovery.Source, error) {
	var out []discovery.Source
	for _, p := range opts.dhcpLeases {
		if _, err := os.Stat(p); err != nil {
			return nil, fmt.Errorf("--dhcp-leases: %w", err)
		}
		out = append(out, discovery.LeaseFile{Path: p})
	}
	return out, nil
}

// legacyTalosEnv names the environment variables of the built-in Talos
// integration that are set: the hub no longer reads them, as Talos is now
// the official talos plugin.
func legacyTalosEnv(getenv func(string) string) []string {
	var out []string
	for _, k := range []string{"HEARTH_TALOSCONFIG", "HEARTH_TALOS_CONTEXT", "HEARTH_TALOS_NODES"} {
		if getenv(k) != "" {
			out = append(out, k)
		}
	}
	return out
}

// secretFrom returns the secret given in the environment variable env
// (value) or in the file named by flag (path), and fails if both or neither
// is set.
func secretFrom(value, path, env, flag string) (string, error) {
	switch {
	case value != "" && path != "":
		return "", fmt.Errorf("set %s or %s, not both", env, flag)
	case path != "":
		s, err := readSecretFile(path)
		if err != nil {
			return "", fmt.Errorf("%s: %w", flag, err)
		}
		return s, nil
	case value == "":
		return "", fmt.Errorf("set %s or %s", env, flag)
	}
	return value, nil
}

// readSecretFile reads a one-line secret from a file only its owner can
// read (on Windows, any file).
func readSecretFile(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s is readable by others (mode %04o); chmod 600 it", path, info.Mode().Perm())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return "", fmt.Errorf("%s is empty", path)
	}
	return s, nil
}
