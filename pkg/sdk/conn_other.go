// SPDX-License-Identifier: Apache-2.0

//go:build !wasip1

package sdk

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
)

// An exec plugin dials on its own: the hub holds no connection of it.
func rawRead(int, []byte) int32  { return rawUnknown }
func rawWrite(int, []byte) int32 { return rawUnknown }
func closeHostConn(int) error    { return nil }

// dial is a plain dial, checked as the hub checks a WASM plugin's.
func (p *Plugin) dial(ctx context.Context, addr string, cfg *TLSConfig) (net.Conn, error) {
	d := &net.Dialer{}
	if cfg == nil {
		return d.DialContext(ctx, "tcp", addr)
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("sdk: dial %s: %w", addr, err)
	}
	tc := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: cfg.ServerName, NextProtos: cfg.ALPN}
	if tc.ServerName == "" {
		tc.ServerName = host
	}
	switch {
	case cfg.Fingerprint != "":
		want := strings.ToLower(strings.ReplaceAll(cfg.Fingerprint, ":", ""))
		// VerifyConnection runs on resumed sessions too.
		tc.InsecureSkipVerify = true
		tc.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("tls: no certificate")
			}
			sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
			if hex.EncodeToString(sum[:]) != want {
				return errors.New("tls: the certificate is not the one pinned")
			}
			return nil
		}
	case cfg.CA != "":
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(cfg.CA)) {
			return nil, errors.New("sdk: tls: ca: no PEM certificate")
		}
		tc.RootCAs = pool
	}
	return (&tls.Dialer{NetDialer: d, Config: tc}).DialContext(ctx, "tcp", addr)
}
