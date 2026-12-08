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

// TestOutputOfDropsCutLine checks an output cut at its start loses the
// partial line it begins with, and an output that fits is kept whole.
func TestOutputOfDropsCutLine(t *testing.T) {
	short := newTail(outputTail + 4)
	_, _ = short.Write([]byte("one\ntwo\n"))
	if got := outputOf(short); got != "one\ntwo" {
		t.Errorf("short output = %q", got)
	}
	long := newTail(outputTail + 4)
	_, _ = long.Write([]byte("password=hunter2\n" + strings.Repeat("x", outputTail-8) + "\nlast line\n"))
	got := outputOf(long)
	if strings.Contains(got, "hunter2") || strings.Contains(got, "ssword") || got != "last line" {
		t.Errorf("cut output = %q, want only the whole lines after the cut", got)
	}
	oneLine := newTail(outputTail + 4)
	_, _ = oneLine.Write([]byte(strings.Repeat("y", 3*outputTail)))
	if got := outputOf(oneLine); len(got) != outputTail {
		t.Errorf("one long line = %d bytes, want the last %d", len(got), outputTail)
	}
}
