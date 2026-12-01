// SPDX-License-Identifier: Apache-2.0

//go:build !wasip1

package sdk

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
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
	if cfg.ClientCert != "" || cfg.ClientKey != "" {
		pair, err := p.clientCert(cfg)
		if err != nil {
			return nil, err
		}
		tc.Certificates = []tls.Certificate{pair}
	}
	return (&tls.Dialer{NetDialer: d, Config: tc}).DialContext(ctx, "tcp", addr)
}

// clientCert is the client certificate cfg names: two secrets of one of
// the plugin's instances. Errors name the fields, never their values.
func (p *Plugin) clientCert(cfg *TLSConfig) (tls.Certificate, error) {
	if cfg.ClientCert == "" || cfg.ClientKey == "" || cfg.Instance == "" {
		return tls.Certificate{}, errors.New("sdk: tls: a client certificate needs instance, client_cert and client_key")
	}
	p.mu.Lock()
	sec := p.secrets[cfg.Instance]
	p.mu.Unlock()
	crt, key := sec[cfg.ClientCert], sec[cfg.ClientKey]
	if crt == "" || key == "" {
		return tls.Certificate{}, fmt.Errorf("sdk: tls: instance %s has no secrets %s and %s set", cfg.Instance, cfg.ClientCert, cfg.ClientKey)
	}
	pair, err := tls.X509KeyPair(pemOrBase64(crt), pemOrBase64(key))
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("sdk: tls: %s and %s are not a certificate and its key", cfg.ClientCert, cfg.ClientKey)
	}
	return pair, nil
}

// pemOrBase64 is s as PEM: s itself, or what it decodes to when it is the
// base64 of PEM.
func pemOrBase64(s string) []byte {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "-----") {
		if b, err := base64.StdEncoding.DecodeString(s); err == nil {
			return b
		}
	}
	return []byte(s)
}
