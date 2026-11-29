// SPDX-License-Identifier: AGPL-3.0-only

// Command go-wasm-stream is an example Hearth plugin of protocol 2, written
// with the plugin SDK (pkg/sdk). Each of its instances holds a TCP
// connection to the server its settings name, sends AUTH and its token as the first
// line, and counts the lines the server streams back: one device per
// instance, whose entity is that count.
//
// In a WASM plugin the hub dials for it: the manifest's net grant lets an
// instance reach the address its own settings name, every dial is decided
// and audited, and a read of the connection waits for the hub without
// holding up the plugin's answers to it. The most lines an instance ever
// read is kept in its key/value store (the manifest's kv grant), so that it
// outlives a restart, and a move to another master.
//
//	GOOS=wasip1 GOARCH=wasm go build -o stream.wasm . # then a drop-in: see docs/plugins.md, Run a plugin
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

func main() {
	s := &streams{byID: map[string]*stream{}}
	s.p = &sdk.Plugin{
		Version:   "0.1.0",
		Configure: s.configure,
		Discover:  s.discover,
		Handle:    s.handle,
	}
	// The connections live as long as the plugin: the hub closes them when
	// it stops or restarts it.
	s.ctx = context.Background()
	if err := s.p.Run(s.ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type streams struct {
	p   *sdk.Plugin
	ctx context.Context

	mu   sync.Mutex
	byID map[string]*stream
}

// stream is one instance.
type stream struct {
	id, addr, token string

	mu    sync.Mutex
	conn  net.Conn
	lines int64
}

func (s *streams) configure(_ context.Context, in sdk.Instance) error {
	var set struct {
		Addr string `json:"addr"`
	}
	if err := json.Unmarshal(in.Settings, &set); err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	st := &stream{id: in.ID, addr: set.Addr, token: in.Secrets["token"]}
	s.mu.Lock()
	s.byID[in.ID] = st
	s.mu.Unlock()
	go s.follow(st)
	return nil
}

// follow keeps st's connection up, dialling again after a pause when it
// ends.
func (s *streams) follow(st *stream) {
	for {
		if err := s.read(st); err != nil {
			fmt.Fprintf(os.Stderr, "instance %s: %v\n", st.id, err)
		}
		time.Sleep(5 * time.Second)
	}
}

func (s *streams) read(st *stream) error {
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
	c, err := s.p.Dial(ctx, st.addr)
	cancel()
	if err != nil {
		return err
	}
	st.mu.Lock()
	st.conn = c
	st.mu.Unlock()
	defer func() { _ = c.Close() }()
	if st.token != "" {
		if _, err := fmt.Fprintf(c, "AUTH %s\n", st.token); err != nil {
			return err
		}
	}
	sc := bufio.NewScanner(c)
	for sc.Scan() {
		st.mu.Lock()
		st.lines++
		n := st.lines
		st.mu.Unlock()
		// Not each line: the hub takes so many messages a second.
		if n%100 == 1 {
			_ = s.p.SetState(st.id, "lines", n)
		}
	}
	return sc.Err()
}

func (s *streams) discover(context.Context) ([]sdk.Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.byID))
	for id := range s.byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	devs := make([]sdk.Device, 0, len(ids))
	for _, id := range ids {
		st := s.byID[id]
		st.mu.Lock()
		n := st.lines
		st.mu.Unlock()
		devs = append(devs, sdk.Device{ID: id, Name: st.addr, Entities: []sdk.Entity{{ID: "lines", Name: "Lines", State: n}}})
	}
	return devs, nil
}

func (s *streams) handle(ctx context.Context, c sdk.Command) (sdk.Result, error) {
	s.mu.Lock()
	st := s.byID[c.Instance]
	s.mu.Unlock()
	if st == nil {
		return sdk.Result{}, fmt.Errorf("no instance %q", c.Instance)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	switch c.Name {
	case "lines":
		data := map[string]any{"lines": st.lines, "most": s.most(ctx, c.Instance, st.lines)}
		return sdk.Result{Output: fmt.Sprintf("%d lines", st.lines), Data: data}, nil
	case "reconnect":
		if c.DryRun {
			return sdk.Result{Output: "would drop the connection to " + st.addr}, nil
		}
		if st.conn != nil {
			_ = st.conn.Close()
		}
		return sdk.Result{Output: "reconnecting to " + st.addr}, nil
	}
	return sdk.Result{}, fmt.Errorf("unknown command %s", c.Name)
}

// most is the most lines the instance read, kept in its key/value store:
// lines if that is more. A store the hub cannot reach keeps lines only.
func (s *streams) most(ctx context.Context, instance string, lines int64) int64 {
	most := lines
	if v, ok, err := s.p.KVGet(ctx, instance, "most"); err == nil && ok {
		if n, err := strconv.ParseInt(string(v), 10, 64); err == nil && n > most {
			most = n
		}
	}
	if most == lines {
		_ = s.p.KVPut(ctx, instance, "most", []byte(strconv.FormatInt(most, 10)))
	}
	return most
}
