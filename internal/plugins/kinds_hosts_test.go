// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The hub reads a hosts answer page after page, while each page names a next
// one; a plugin that does not page (an older SDK, or none) answers its whole
// list without a next, and is read as before. The pages are bounded in
// number and in hosts.
func TestPagedHosts(t *testing.T) {
	page := func(from, n int, next string) json.RawMessage {
		hosts := make([]DiscoveredHost, n)
		for i := range hosts {
			hosts[i] = DiscoveredHost{IP: fmt.Sprintf("10.0.%d.%d", (from+i)/250, (from+i)%250+1)}
		}
		b, _ := json.Marshal(map[string]any{"hosts": hosts, "next": next})
		return b
	}
	ctx := t.Context()

	t.Run("a plugin that does not page", func(t *testing.T) {
		var asked []HostsRequest
		hosts, err := pagedHosts(ctx, time.Minute, func(_ context.Context, req HostsRequest) (json.RawMessage, error) {
			asked = append(asked, req)
			return json.RawMessage(`{"hosts":[{"ip":"10.0.0.9"}]}`), nil
		})
		if err != nil || len(hosts) != 1 || len(asked) != 1 || !asked[0].Paged || asked[0].Cursor != "" {
			t.Errorf("hosts %+v, %v; asked %+v", hosts, err, asked)
		}
	})
	t.Run("pages", func(t *testing.T) {
		var cursors []string
		hosts, err := pagedHosts(ctx, time.Minute, func(_ context.Context, req HostsRequest) (json.RawMessage, error) {
			cursors = append(cursors, req.Cursor)
			switch req.Cursor {
			case "":
				return page(0, 1000, "1.1000"), nil
			case "1.1000":
				return page(1000, 1000, "1.2000"), nil
			}
			return page(2000, 300, ""), nil
		})
		if err != nil || len(hosts) != 2300 || hosts[2299].IP != "10.0.9.50" || strings.Join(cursors, ",") != ",1.1000,1.2000" {
			t.Errorf("%d hosts, %v; cursors %q", len(hosts), err, cursors)
		}
	})
	t.Run("a page's error", func(t *testing.T) {
		boom := errors.New("boom")
		_, err := pagedHosts(ctx, time.Minute, func(_ context.Context, req HostsRequest) (json.RawMessage, error) {
			if req.Cursor != "" {
				return nil, boom
			}
			return page(0, 10, "1.10"), nil
		})
		if !errors.Is(err, boom) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("bounds", func(t *testing.T) {
		for name, tc := range map[string]struct {
			answer func(HostsRequest) json.RawMessage
			want   string
		}{
			"endless pages": {func(r HostsRequest) json.RawMessage { return page(0, 1, r.Cursor+"x") }, "pages"},
			"the same page": {func(HostsRequest) json.RawMessage { return page(0, 1, "1.1") }, "no next page"},
			"too many hosts": {func(r HostsRequest) json.RawMessage {
				return page(0, maxHosts/4+1, r.Cursor+"x")
			}, fmt.Sprintf("more than %d", maxHosts)},
			"not JSON":           {func(HostsRequest) json.RawMessage { return json.RawMessage(`[`) }, "hosts"},
			"a page of no hosts": {func(r HostsRequest) json.RawMessage { return page(0, 0, r.Cursor+"x") }, "no hosts"},
			"pages in a loop": {func(r HostsRequest) json.RawMessage {
				next := map[string]string{"": "a", "a": "b", "b": "a"}[r.Cursor]
				return page(0, 1, next)
			}, "no next page"},
			"a long cursor": {func(HostsRequest) json.RawMessage {
				return page(0, 1, strings.Repeat("c", maxHostsCursor+1))
			}, "no next page"},
		} {
			t.Run(name, func(t *testing.T) {
				calls := 0
				_, err := pagedHosts(ctx, time.Minute, func(_ context.Context, req HostsRequest) (json.RawMessage, error) {
					calls++
					return tc.answer(req), nil
				})
				if !errors.Is(err, ErrCommandFailed) || !strings.Contains(err.Error(), tc.want) || calls > maxHostsPages {
					t.Errorf("err = %v after %d calls, want %q", err, calls, tc.want)
				}
			})
		}
	})
	// One deadline holds the whole read, however promptly each page answers:
	// a slow plugin cannot hold the import for pages × the command timeout.
	t.Run("one deadline for all the pages", func(t *testing.T) {
		calls := 0
		start := time.Now()
		_, err := pagedHosts(ctx, 200*time.Millisecond, func(ctx context.Context, _ HostsRequest) (json.RawMessage, error) {
			calls++
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(50 * time.Millisecond):
				return page(calls, 1, fmt.Sprintf("p%d", calls)), nil
			}
		})
		if !errors.Is(err, ErrCommandFailed) || !strings.Contains(err.Error(), "within") || time.Since(start) > 10*time.Second {
			t.Errorf("err = %v after %d pages in %s", err, calls, time.Since(start))
		}
	})
}
