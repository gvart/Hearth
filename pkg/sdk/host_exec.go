// SPDX-License-Identifier: Apache-2.0

//go:build !wasip1

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// errCallClosed is a call the session ended before it was answered.
var errCallClosed = errors.New("sdk: the session ended before the call was answered")

// execCall calls host function fn over stdio, as an exec plugin of protocol
// 2 does, and decodes its result into out.
func (p *Plugin) execCall(ctx context.Context, fn string, req, out any) error {
	b, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("sdk: %s: %w", fn, err)
	}
	p.mu.Lock()
	if !p.greeted {
		p.mu.Unlock()
		return ErrNotStarted
	}
	if p.proto < 2 {
		p.mu.Unlock()
		return fmt.Errorf("sdk: %s: host functions need protocol 2", fn)
	}
	ch := make(chan message, 1)
	// Unique while the call waits: its channel's address.
	id := fmt.Sprintf("h%p", ch)
	if p.calls == nil {
		p.calls = map[string]chan message{}
	}
	p.calls[id] = ch
	err = p.writeLocked(message{Type: "call", ID: id, Fn: fn, Req: b})
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.calls, id)
		p.mu.Unlock()
	}()
	if err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case r, ok := <-ch:
		switch {
		case !ok:
			return errCallClosed
		case !r.OK:
			return fmt.Errorf("sdk: %s: %s", fn, r.Error)
		case out == nil || len(r.Result) == 0:
			return nil
		}
		return json.Unmarshal(r.Result, out)
	}
}
