// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxArgsDepth caps how deeply a command's args nest.
const maxArgsDepth = 32

// canonicalArgs decodes args, a JSON object, once and encodes it again with
// its keys sorted: the bytes the plugin runs are the bytes the audit and the
// approval were read from. A plugin decodes its args into a struct, where
// encoding/json matches a key to a field case-insensitively and the last
// match wins, so args with two keys that are equal ignoring case (or the
// same key twice), at any depth, are refused: the audit would show one and
// the plugin run the other. So is a key that is one of audited ignoring
// case but not exactly. Empty args stay empty.
func canonicalArgs(args json.RawMessage, audited []string) (json.RawMessage, error) {
	if len(args) == 0 {
		return args, nil
	}
	d := json.NewDecoder(bytes.NewReader(args))
	d.UseNumber()
	v, err := readArg(d, 0)
	if err != nil {
		return nil, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("args hold more than one JSON value")
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("args are not a JSON object")
	}
	for k := range obj {
		for _, a := range audited {
			if k != a && strings.EqualFold(k, a) {
				return nil, fmt.Errorf("args key %q is not the argument %q", clipUTF8(k, 64), a)
			}
		}
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return nil, fmt.Errorf("encode args: %w", err)
	}
	return out, nil
}

// readArg reads the next JSON value of d, refusing an object with two keys
// equal ignoring case.
func readArg(d *json.Decoder, depth int) (any, error) {
	if depth > maxArgsDepth {
		return nil, fmt.Errorf("args nest deeper than %d", maxArgsDepth)
	}
	t, err := d.Token()
	if err != nil {
		return nil, fmt.Errorf("read args: %w", err)
	}
	delim, ok := t.(json.Delim)
	if !ok {
		return t, nil // a string, a json.Number, a bool or nil
	}
	switch delim {
	case '{':
		obj := map[string]any{}
		seen := map[string]bool{}
		for d.More() {
			kt, err := d.Token()
			if err != nil {
				return nil, fmt.Errorf("read args: %w", err)
			}
			k, _ := kt.(string)
			f := foldKey(k)
			if seen[f] {
				return nil, fmt.Errorf("args name %q twice, or ignoring case", clipUTF8(k, 64))
			}
			seen[f] = true
			if obj[k], err = readArg(d, depth+1); err != nil {
				return nil, err
			}
		}
		_, err = d.Token() // '}'
		return obj, err
	case '[':
		arr := []any{}
		for d.More() {
			v, err := readArg(d, depth+1)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		_, err = d.Token() // ']'
		return arr, err
	}
	return nil, fmt.Errorf("read args: unexpected %v", delim)
}

// foldKey is k with each rune replaced by the smallest of its simple case
// folds: two keys have the same foldKey when strings.EqualFold says they are
// equal.
func foldKey(k string) string {
	var b strings.Builder
	for _, r := range k {
		if r == utf8.RuneError {
			b.WriteRune(r)
			continue
		}
		low := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < low {
				low = f
			}
		}
		b.WriteRune(low)
	}
	return b.String()
}
