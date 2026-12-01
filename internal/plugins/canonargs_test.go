// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCanonicalArgs(t *testing.T) {
	audited := []string{"vmid", "name"}
	for _, tc := range []struct {
		name, in, want string
	}{
		{"empty", ``, ``},
		{"empty object", `{}`, `{}`},
		{
			"keys sorted, numbers kept as written", `{ "vmid": 100, "kind": "qemu", "name": "ha", "big": 12345678901234567890 }`,
			`{"big":12345678901234567890,"kind":"qemu","name":"ha","vmid":100}`,
		},
		{"nested", `{"a":{"b":[1,{"c":null}],"B2":true}}`, `{"a":{"B2":true,"b":[1,{"c":null}]}}`},
		{"unaudited key of any case", `{"Note":"x"}`, `{"Note":"x"}`},
	} {
		got, err := canonicalArgs(json.RawMessage(tc.in), audited)
		if err != nil || string(got) != tc.want {
			t.Errorf("%s: canonicalArgs(%s) = %s, %v; want %s", tc.name, tc.in, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		name, in, want string
	}{
		{"keys equal ignoring case", `{"vmid":1,"VMID":2}`, "twice"},
		{"unaudited keys equal ignoring case", `{"note":"a","NOTE":"b"}`, "twice"},
		{"the same key twice", `{"vmid":1,"vmid":2}`, "twice"},
		{"the Kelvin sign folds to k", `{"kind":"qemu","Kind":"lxc"}`, "twice"},
		{"nested keys equal ignoring case", `{"a":{"b":1,"B":2}}`, "twice"},
		{"an audited name in another case", `{"VMID":2}`, `not the argument "vmid"`},
		{"not an object", `[1]`, "not a JSON object"},
		{"two values", `{} {}`, "more than one"},
		{"too deep", strings.Repeat(`{"a":`, 40) + `1` + strings.Repeat(`}`, 40), "deeper"},
		{"malformed", `{"a":`, "read args"},
	} {
		if got, err := canonicalArgs(json.RawMessage(tc.in), audited); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: canonicalArgs(%s) = %s, %v; want an error with %q", tc.name, tc.in, got, err, tc.want)
		}
	}
}
