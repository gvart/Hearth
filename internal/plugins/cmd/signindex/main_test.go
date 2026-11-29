// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/plugins"
)

func TestSignIndex(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	seed := base64.StdEncoding.EncodeToString(priv.Seed())
	want := base64.StdEncoding.EncodeToString(pub)
	file := filepath.Join(t.TempDir(), "official-index.json")
	index := []byte(`{"format":2}` + "\n")
	if err := os.WriteFile(file, index, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name, seed, want string
		args             []string
		err              string
	}{
		{"no key", "", want, nil, "is empty"},
		{"bad key", "not base64!", want, nil, "not the base64"},
		{"no want-key", seed, "", nil, "usage"},
		{"bad want-key", seed, "AAAA", nil, "-want-key is not"},
		{"another key", seed, base64.StdEncoding.EncodeToString(otherPub), nil, "not the key"},
		{"no file", seed, want, []string{filepath.Join(t.TempDir(), "none.json")}, "no such file"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			args := []string{"-want-key", tt.want}
			if tt.want == "" {
				args = nil
			}
			if tt.args == nil {
				tt.args = []string{file}
			}
			err := run(append(args, tt.args...), tt.seed)
			if err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Fatalf("err = %v, want %q", err, tt.err)
			}
			if strings.Contains(err.Error(), seed) {
				t.Fatal("the error quotes the key")
			}
		})
	}
	if _, err := os.Stat(file + ".sig"); !os.IsNotExist(err) {
		t.Fatalf("a refused signing wrote a signature: %v", err)
	}

	if err := run([]string{"-want-key", want, file}, seed); err != nil {
		t.Fatal(err)
	}
	sig, err := os.ReadFile(file + ".sig")
	if err != nil {
		t.Fatal(err)
	}
	// A hub reads it as it reads any index signature.
	if _, err := plugins.VerifyIndex([]ed25519.PublicKey{pub}, index, sig); err != nil {
		t.Fatal(err)
	}
}
