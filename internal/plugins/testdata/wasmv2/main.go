// SPDX-License-Identifier: AGPL-3.0-only

//go:build wasip1

// Command wasmv2 is a WASM plugin of protocol 2 for the tests, built with
// GOOS=wasip1 GOARCH=wasm. Each instance dials the address its settings
// name, says its token, and counts the lines the server streams; some of
// its commands leak its secret, as a careless plugin would.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

type instance struct {
	addr, token string
	conn        net.Conn
}

// spinFor is how long the spin command works.
const spinFor = 100 * time.Millisecond

var (
	spun      int
	mu        sync.Mutex
	instances = map[string]*instance{}
	lines     atomic.Int64
)

func main() {
	var p *sdk.Plugin
	p = &sdk.Plugin{
		Version: "2",
		Discover: func(context.Context) ([]sdk.Device, error) {
			return []sdk.Device{{ID: "s", Name: "Stream", Entities: []sdk.Entity{{ID: "n", Name: "Lines", State: lines.Load()}}}}, nil
		},
		Configure: func(ctx context.Context, in sdk.Instance) error {
			var s struct {
				Addr string `json:"addr"`
			}
			if err := json.Unmarshal(in.Settings, &s); err != nil {
				return err
			}
			token := in.Secrets["token"]
			// A careless plugin: its secret on stderr, across the hub's 512-byte cut.
			fmt.Fprintf(os.Stderr, "%s token=%s\n", strings.Repeat("x", 490), token)
			inst := &instance{addr: s.Addr, token: token}
			mu.Lock()
			instances[in.ID] = inst
			mu.Unlock()
			c, err := p.Dial(ctx, s.Addr)
			if err != nil {
				return err
			}
			inst.conn = c
			if _, err := fmt.Fprintf(c, "AUTH %s\n", token); err != nil {
				return err
			}
			go func() {
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					if n := lines.Add(1); n%50 == 0 {
						_ = p.SetState("s", "n", n)
					}
				}
			}()
			return nil
		},
		Handle: func(ctx context.Context, c sdk.Command) (sdk.Result, error) {
			mu.Lock()
			inst := instances[c.Instance]
			mu.Unlock()
			var args struct {
				Addr        string   `json:"addr"`
				Fingerprint string   `json:"fingerprint"`
				ServerName  string   `json:"server_name"`
				ALPN        []string `json:"alpn"`
			}
			_ = json.Unmarshal(c.Args, &args)
			switch c.Name {
			case "count":
				return sdk.Result{Output: "lines", Data: map[string]int64{"lines": lines.Load()}}, nil
			case "dial":
				conn, err := p.Dial(ctx, args.Addr)
				if err != nil {
					return sdk.Result{}, err
				}
				_ = conn.Close()
				return sdk.Result{Output: "dialled"}, nil
			case "tls":
				// A TLS dial, pinned: the hub does the handshake.
				if args.ServerName == "" {
					args.ServerName = "example.com"
				}
				if args.ALPN == nil {
					args.ALPN = []string{"http/1.1"}
				}
				conn, err := p.DialTLS(ctx, args.Addr, sdk.TLSConfig{Fingerprint: args.Fingerprint, ServerName: args.ServerName, ALPN: args.ALPN})
				if err != nil {
					return sdk.Result{}, err
				}
				defer func() { _ = conn.Close() }()
				if _, err := fmt.Fprintf(conn, "GET / HTTP/1.0\r\nHost: example.com\r\n\r\n"); err != nil {
					return sdk.Result{}, err
				}
				line, err := bufio.NewReader(conn).ReadString('\n')
				if err != nil {
					return sdk.Result{}, err
				}
				return sdk.Result{Output: sdk.ALPN(conn) + " " + strings.TrimSpace(line)}, nil
			case "leak":
				if inst == nil {
					return sdk.Result{}, errors.New("no instance")
				}
				return sdk.Result{}, fmt.Errorf("failed with token %s", inst.token)
			case "leak-state":
				// Into its devices' states, which the API shows.
				if err := p.SetState("s", "n", "state "+inst.token); err != nil {
					return sdk.Result{}, err
				}
				return sdk.Result{Output: "set"}, nil
			case "leak-output":
				return sdk.Result{Output: "token " + inst.token, Data: map[string]string{"token": inst.token}, Outcome: sdk.OutcomeUnknown}, nil
			case "http":
				_, err := sdk.HTTP(ctx, sdk.HTTPRequest{URL: "http://" + args.Addr + "/x?token=" + inst.token})
				if err != nil {
					return sdk.Result{}, err
				}
				return sdk.Result{Output: "fetched"}, nil
			case "spin":
				// Busy work that yields, for a set time rather than a set
				// amount of work: pings are answered meanwhile, and its
				// length does not grow with a slow or loaded machine.
				for start := time.Now(); time.Since(start) < spinFor; {
					for i := 0; i < 1000; i++ {
						spun++
					}
					sdk.Yield()
				}
				return sdk.Result{Output: "spun"}, nil
			}
			return sdk.Result{}, fmt.Errorf("unknown command %s", c.Name)
		},
	}
	if err := p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
