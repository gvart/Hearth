// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"strings"
	"testing"
)

func TestTailBuffer(t *testing.T) {
	tests := []struct {
		name   string
		size   int
		writes []string
		want   string
	}{
		{name: "empty", size: 4, want: ""},
		{name: "fits", size: 8, writes: []string{"ab", "cd"}, want: "abcd"},
		{name: "exactly full", size: 4, writes: []string{"ab", "cd"}, want: "abcd"},
		{name: "wraps", size: 4, writes: []string{"abc", "def"}, want: "cdef"},
		{name: "wraps twice", size: 4, writes: []string{"abc", "def", "gh", "i"}, want: "fghi"},
		{name: "one write longer than the buffer", size: 4, writes: []string{"x", "abcdefgh"}, want: "efgh"},
		{name: "long write then short", size: 4, writes: []string{"abcdefgh", "ij"}, want: "ghij"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newTail(tt.size)
			for _, w := range tt.writes {
				if n, err := b.Write([]byte(w)); n != len(w) || err != nil {
					t.Fatalf("Write(%q) = %d, %v", w, n, err)
				}
			}
			if got := string(b.bytes()); got != tt.want {
				t.Errorf("bytes = %q, want %q", got, tt.want)
			}
			if len(b.buf) != tt.size {
				t.Errorf("buffer grew to %d bytes, want %d", len(b.buf), tt.size)
			}
		})
	}
}

// TestTailOutputCutsOnRune checks a tail that starts inside a multi-byte
// rune comes out as whole runes, as lastBytes cuts it.
func TestTailOutputCutsOnRune(t *testing.T) {
	b := newTail(outputTail + 3)
	_, _ = b.Write([]byte(strings.Repeat("é", outputTail)))
	got := lastBytes(b.bytes(), outputTail)
	if len(got) > outputTail || !strings.HasPrefix(got, "é") || !strings.HasSuffix(got, "é") {
		t.Errorf("tail = %d bytes, starting %q; want at most %d bytes of whole runes", len(got), got[:2], outputTail)
	}
}
