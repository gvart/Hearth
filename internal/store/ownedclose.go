// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// OwnedClosed counts what CloseOwned closed.
type OwnedClosed struct {
	Tokens     int `json:"tokens"`
	JoinTokens int `json:"join_tokens"`
	Approvals  int `json:"approvals"`
}

// The bounds of one CloseOwnedRows: CloseOwned sends more rows in several,
// and a member refuses a larger one. Each row it writes is a token or an
// approval without its plan, a few KB at most, so the rows it sends to a
// replica stay far below a frame of the cluster's transport.
const (
	MaxCloseRows     = 256
	MaxCloseKeyBytes = 64 << 10
)

// CloseOwned closes the open rows master owner owns, as when it stops being
// a master of an AP cluster: its unused enrollment and join tokens are
// spent, and its pending approvals expire, decided by by. Run it on owner
// itself, which alone may spend its tokens. A row closed meanwhile is
// skipped.
//
// The rows go in CloseOwnedRows commands of at most MaxCloseRows rows and
// MaxCloseKeyBytes of keys: in a cluster each is one write per member that
// coordinates some of its rows, and one copy to each other replica, not one
// per row (#454).
func (s *Store) CloseOwned(ctx context.Context, owner, by string, now time.Time) (OwnedClosed, error) {
	var out OwnedClosed
	if ok, err := atSchema(ctx, s.db, mastersSchema); err != nil || !ok {
		return out, err
	}
	at := toMillis(now)
	open := func(table string) ([][]byte, error) {
		hashes, err := listCol[[]byte](ctx, s, table, `SELECT hash`,
			` FROM `+table+` WHERE owner = ? AND used_at IS NULL AND expires_at > ? AND _deleted = 0`, owner, at)
		if err != nil {
			return nil, fmt.Errorf("close %s of %s: %w", table, owner, err)
		}
		return hashes, nil
	}
	tokens, err := open("tokens")
	if err != nil {
		return out, err
	}
	joinTokens, err := open("join_tokens")
	if err != nil {
		return out, err
	}
	approvals, err := listCol[string](ctx, s, "approvals", `SELECT id`,
		` FROM approvals WHERE owner = ? AND status = ? AND _deleted = 0`, owner, ApprovalPending)
	if err != nil {
		return out, fmt.Errorf("close approvals of %s: %w", owner, err)
	}
	cur := CloseOwnedRows{Master: owner, Now: at, By: by}
	flush := func() error {
		if cur.rows() == 0 {
			return nil
		}
		res, err := s.apply(ctx, cur)
		if err != nil {
			return fmt.Errorf("close the rows of %s: %w", owner, err)
		}
		for _, k := range res.Closed {
			switch {
			case strings.HasPrefix(k, "tokens/"):
				out.Tokens++
			case strings.HasPrefix(k, "join_tokens/"):
				out.JoinTokens++
			case strings.HasPrefix(k, "approvals/"):
				out.Approvals++
			}
		}
		cur = CloseOwnedRows{Master: owner, Now: at, By: by}
		return nil
	}
	add := func(size int, put func()) error {
		if cur.rows()+1 > MaxCloseRows || cur.keyBytes()+size > MaxCloseKeyBytes {
			if err := flush(); err != nil {
				return err
			}
		}
		put()
		return nil
	}
	for _, h := range tokens {
		if err := add(len(h), func() { cur.Tokens = append(cur.Tokens, h) }); err != nil {
			return out, err
		}
	}
	for _, h := range joinTokens {
		if err := add(len(h), func() { cur.JoinTokens = append(cur.JoinTokens, h) }); err != nil {
			return out, err
		}
	}
	for _, id := range approvals {
		if err := add(len(id), func() { cur.Approvals = append(cur.Approvals, id) }); err != nil {
			return out, err
		}
	}
	return out, flush()
}

// CloseOwnedRows closes rows master Master owns at Now (CloseOwned): it
// spends the unused enrollment and join tokens listed, and expires the
// pending approvals listed, decided by By. A row used, expired, closed or
// gone already is skipped; any other refusal of a row (another master's
// token) refuses the command, and nothing is written. Result: Closed, the
// rows it closed, as "table/key" (OwnedUse's keys).
type CloseOwnedRows struct {
	Stamp
	Master     string   `json:"master"`
	Now        int64    `json:"now"`
	By         string   `json:"by"`
	Tokens     [][]byte `json:"tokens,omitempty"`
	JoinTokens [][]byte `json:"join_tokens,omitempty"`
	Approvals  []string `json:"approvals,omitempty"`
}

// Op implements Command.
func (CloseOwnedRows) Op() string { return "close_owned_rows" }

func (c CloseOwnedRows) minSchema() int64 { return ownedSchema(c.Master, joinTokenRolesSchema) }

func (c CloseOwnedRows) rows() int { return len(c.Tokens) + len(c.JoinTokens) + len(c.Approvals) }

func (c CloseOwnedRows) keyBytes() int {
	n := 0
	for _, h := range c.Tokens {
		n += len(h)
	}
	for _, h := range c.JoinTokens {
		n += len(h)
	}
	for _, id := range c.Approvals {
		n += len(id)
	}
	return n
}

// checkSize refuses a command over the bounds.
func (c CloseOwnedRows) checkSize() error {
	if c.rows() > MaxCloseRows || c.keyBytes() > MaxCloseKeyBytes {
		return fmt.Errorf("%w: %s of %d rows and %d bytes of keys, at most %d and %d", ErrNoRoute, c.Op(),
			c.rows(), c.keyBytes(), MaxCloseRows, MaxCloseKeyBytes)
	}
	return nil
}

func (c CloseOwnedRows) apply(ctx context.Context, w *writer) (Result, error) {
	if err := c.checkSize(); err != nil {
		return Result{}, err
	}
	var out Result
	spent := func(err error) bool {
		return errors.Is(err, ErrTokenUsed) || errors.Is(err, ErrTokenExpired) || errors.Is(err, ErrNotFound)
	}
	for _, h := range c.Tokens {
		_, err := ConsumeToken{Hash: h, Now: c.Now, Master: c.Master}.apply(ctx, w)
		switch {
		case err == nil:
			out.Closed = append(out.Closed, "tokens/"+keyString(h))
		case !spent(err):
			return Result{}, fmt.Errorf("close a token: %w", err)
		}
	}
	for _, h := range c.JoinTokens {
		_, err := ConsumeJoinToken{Hash: h, Now: c.Now, Master: c.Master}.apply(ctx, w)
		switch {
		case err == nil:
			out.Closed = append(out.Closed, "join_tokens/"+keyString(h))
		case !spent(err):
			return Result{}, fmt.Errorf("close a join token: %w", err)
		}
	}
	for _, id := range c.Approvals {
		_, err := DecideApproval{ID: id, Status: ApprovalExpired, By: c.By, At: c.Now}.apply(ctx, w)
		switch {
		case err == nil:
			out.Closed = append(out.Closed, "approvals/"+id)
		case !errors.Is(err, ErrApprovalClosed) && !errors.Is(err, ErrNotFound):
			return Result{}, fmt.Errorf("close approval %s: %w", id, err)
		}
	}
	return out, nil
}

// listCol returns the one column sel selects from table's rows matching
// rest, on every member.
func listCol[T any](ctx context.Context, s *Store, table, sel, rest string, args ...any) ([]T, error) {
	rows, err := s.list(ctx, "", gather{table: table}, sel, rest, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		var v T
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
