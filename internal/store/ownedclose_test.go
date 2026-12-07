// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestCloseOwned(t *testing.T) {
	ctx := t.Context()
	rec := openRecording(t)
	s := rec.Store
	now := time.UnixMilli(1_700_000_000_000)
	later := toMillis(now.Add(time.Hour))
	apply := func(cmd Command) {
		t.Helper()
		if _, err := s.apply(ctx, cmd); err != nil {
			t.Fatal(err)
		}
	}
	// hub-a's open rows, one of each spent or closed already, one expired,
	// and hub-b's.
	for i := range 3 {
		apply(CreateToken{Hash: []byte{1, byte(i)}, Labels: `{}`, ExpiresAt: later, Owner: "hub-a"})
		apply(CreateJoinToken{Hash: []byte{2, byte(i)}, Roles: "storage", ExpiresAt: later, Owner: "hub-a"})
		apply(CreateApproval{ID: fmt.Sprint("ap", i), ExpiresAt: later, Detail: `{}`, Owner: "hub-a"})
	}
	apply(CreateToken{Hash: []byte{1, 9}, Labels: `{}`, ExpiresAt: toMillis(now), Owner: "hub-a"})
	apply(CreateToken{Hash: []byte{3}, Labels: `{}`, ExpiresAt: later, Owner: "hub-b"})
	apply(ConsumeToken{Hash: []byte{1, 0}, Now: toMillis(now), Master: "hub-a"})
	apply(DecideApproval{ID: "ap0", Status: ApprovalApproved, By: "admin", At: toMillis(now), Master: "hub-a"})
	rec.log = nil

	got, err := s.CloseOwned(ctx, "hub-a", "hub-c", now)
	if err != nil {
		t.Fatal(err)
	}
	if want := (OwnedClosed{Tokens: 2, JoinTokens: 3, Approvals: 2}); got != want {
		t.Fatalf("CloseOwned = %+v, want %+v", got, want)
	}
	if len(rec.log) != 1 {
		t.Fatalf("CloseOwned applied %d commands, want one", len(rec.log))
	}
	open := func(table string, hash []byte) bool {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM `+table+` WHERE hash = ? AND used_at IS NULL`, hash).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	if !open("tokens", []byte{3}) {
		t.Error("hub-b's token was spent")
	}
	for i := range 3 {
		if open("tokens", []byte{1, byte(i)}) || open("join_tokens", []byte{2, byte(i)}) {
			t.Errorf("token %d left open", i)
		}
	}
	for id, want := range map[string]string{"ap0": ApprovalApproved, "ap1": ApprovalExpired, "ap2": ApprovalExpired} {
		a, err := s.Approvals().Get(ctx, id)
		if err != nil || a.Status != want {
			t.Errorf("approval %s = %q, %v; want %s", id, a.Status, err, want)
		}
	}
	// Nothing left: no command at all.
	rec.log = nil
	if got, err := s.CloseOwned(ctx, "hub-a", "hub-c", now); err != nil || got != (OwnedClosed{}) || len(rec.log) != 0 {
		t.Fatalf("second CloseOwned = %+v, %v, %d commands", got, err, len(rec.log))
	}
}

// More rows than one command takes go in several, each within the bounds.
func TestCloseOwnedBatches(t *testing.T) {
	ctx := t.Context()
	rec := openRecording(t)
	s := rec.Store
	now := time.UnixMilli(1_700_000_000_000)
	n := MaxCloseRows + 10
	for i := range n {
		cmd := CreateToken{Hash: []byte{byte(i >> 8), byte(i)}, Labels: `{}`, ExpiresAt: toMillis(now.Add(time.Hour)), Owner: "hub-a"}
		if _, err := s.apply(ctx, cmd); err != nil {
			t.Fatal(err)
		}
	}
	rec.log = nil
	got, err := s.CloseOwned(ctx, "hub-a", "hub-a", now)
	if err != nil || got.Tokens != n {
		t.Fatalf("CloseOwned = %+v, %v; want %d tokens", got, err, n)
	}
	if len(rec.log) != 2 {
		t.Fatalf("CloseOwned applied %d commands, want 2", len(rec.log))
	}
	for _, b := range rec.log {
		cmd, err := DecodeCommand(b)
		if err != nil {
			t.Fatal(err)
		}
		c, ok := cmd.(CloseOwnedRows)
		if !ok || c.rows() > MaxCloseRows || c.keyBytes() > MaxCloseKeyBytes {
			t.Fatalf("command %T of %d rows", cmd, c.rows())
		}
	}
}

func TestCloseOwnedRowsRefused(t *testing.T) {
	ctx := t.Context()
	now := time.UnixMilli(1_700_000_000_000)
	later := toMillis(now.Add(time.Hour))
	over := CloseOwnedRows{Master: "hub-a", Now: toMillis(now)}
	for i := range MaxCloseRows + 1 {
		over.Tokens = append(over.Tokens, []byte{byte(i >> 8), byte(i)})
	}
	bigKeys := CloseOwnedRows{Master: "hub-a", Now: toMillis(now), Approvals: []string{string(bytes.Repeat([]byte("a"), MaxCloseKeyBytes+1))}}
	for _, tc := range []struct {
		name     string
		cmd      CloseOwnedRows
		notOwner bool // else ErrNoRoute, from RouteOf too
	}{
		{"too many rows", over, false},
		{"too many key bytes", bigKeys, false},
		// Another master's token among them: none is closed.
		{"another master's row", CloseOwnedRows{Master: "hub-a", Now: toMillis(now), Tokens: [][]byte{{1}, {3}}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openTest(t)
			for _, cmd := range []Command{
				CreateToken{Hash: []byte{1}, Labels: `{}`, ExpiresAt: later, Owner: "hub-a"},
				CreateToken{Hash: []byte{3}, Labels: `{}`, ExpiresAt: later, Owner: "hub-b"},
			} {
				if _, err := s.ApplyLocal(ctx, cmd); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.notOwner {
				if _, err := RouteOf(tc.cmd); !errors.Is(err, ErrNoRoute) {
					t.Fatalf("RouteOf = %v, want ErrNoRoute", err)
				}
			}
			_, err := s.ApplyLocal(ctx, tc.cmd)
			var notOwner *NotOwnerError
			if tc.notOwner && !errors.As(err, &notOwner) || !tc.notOwner && !errors.Is(err, ErrNoRoute) {
				t.Fatalf("apply = %v, want a refusal (not owner: %v)", err, tc.notOwner)
			}
			var n int
			if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM tokens WHERE used_at IS NOT NULL`).Scan(&n); err != nil || n != 0 {
				t.Fatalf("%d tokens spent (%v), want none", n, err)
			}
		})
	}
}

func TestSplitCloseOwnedRows(t *testing.T) {
	cmd := CloseOwnedRows{Master: "hub-a", Now: 5, By: "hub-b", Tokens: [][]byte{{1}, {2}}, JoinTokens: [][]byte{{3}}, Approvals: []string{"x", "y"}}
	group := map[string]string{"01": "m1", "02": "m2", "03": "m1", "x": "m2", "y": "m2"}
	parts, err := SplitCommand(cmd, func(k string) string { return group[k] })
	if err != nil {
		t.Fatal(err)
	}
	m1, _ := parts["m1"].(CloseOwnedRows)
	m2, _ := parts["m2"].(CloseOwnedRows)
	if len(parts) != 2 || m1.rows() != 2 || len(m1.JoinTokens) != 1 || m2.rows() != 3 || len(m2.Approvals) != 2 ||
		m1.Master != "hub-a" || m2.By != "hub-b" || m2.Now != 5 {
		t.Fatalf("parts = %+v", parts)
	}
	if got := SplitKeys(cmd); len(got) != 5 {
		t.Fatalf("SplitKeys = %v", got)
	}
	r := MergeResults(cmd, []Result{{Closed: []string{"tokens/01"}}, {Closed: []string{"approvals/x"}}})
	if len(r.Closed) != 2 {
		t.Fatalf("merged = %+v", r)
	}
}
