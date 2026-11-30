// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
)

const (
	// maxResources caps the entries of one read: a body within maxAnswer
	// can hold many thousands of tiny ones.
	maxResources = 20000
	// maxFieldLength caps a name or other text the server reports: Proxmox
	// VE keeps its own names far shorter.
	maxFieldLength = 255
)

// Guest kinds, as the API paths name them.
const (
	kindVM  = "qemu"
	kindLXC = "lxc"
)

var (
	errBadJSON = errors.New("the server's answer is not valid JSON")
	errBadForm = errors.New("the server's answer has an unexpected form")
)

// Node is a Proxmox VE host.
type Node struct {
	Name string `json:"name"`
	// Status is online, offline or unknown.
	Status  string  `json:"status"`
	CPU     float64 `json:"cpu"`
	MaxCPU  int     `json:"max_cpu"`
	Mem     int64   `json:"mem"`
	MaxMem  int64   `json:"max_mem"`
	Disk    int64   `json:"disk"`
	MaxDisk int64   `json:"max_disk"`
	Uptime  int64   `json:"uptime"`
}

// Guest is a VM or an LXC container. Templates are left out: they cannot
// run.
type Guest struct {
	VMID int `json:"vmid"`
	// Kind is qemu or lxc.
	Kind string `json:"kind"`
	Name string `json:"name"`
	Node string `json:"node"`
	// Status is running, stopped, paused or unknown.
	Status string  `json:"status"`
	CPU    float64 `json:"cpu"`
	MaxCPU int     `json:"max_cpu"`
	Mem    int64   `json:"mem"`
	MaxMem int64   `json:"max_mem"`
	Uptime int64   `json:"uptime"`
}

// Storage is one storage as one node sees it.
type Storage struct {
	Name string `json:"name"`
	Node string `json:"node"`
	// Type is the storage plugin: dir, lvmthin, nfs, zfspool, ...
	Type    string `json:"type"`
	Status  string `json:"status"`
	Content string `json:"content"`
	Shared  bool   `json:"shared"`
	Used    int64  `json:"used"`
	Total   int64  `json:"total"`
}

// reading is what one read of a server found.
type reading struct {
	nodes   []Node
	guests  []Guest
	storage []Storage
}

// num reads a number the API may send as a number, a quoted number or a
// boolean: its schema and its wire format do not always agree (a "boolean"
// is 0 or 1 on the wire).
type num float64

// UnmarshalJSON implements json.Unmarshaler. What is no finite number
// counts as 0: JSON cannot carry NaN or an infinity on to the UI.
func (n *num) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	switch s {
	case "true":
		*n = 1
		return nil
	case "false", "null", "":
		*n = 0
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		*n = 0
		return nil //nolint:nilerr // one odd field must not fail the whole read
	}
	*n = num(f)
	return nil
}

// resource is one entry of GET /cluster/resources.
type resource struct {
	Type       string `json:"type"`
	Node       string `json:"node"`
	Status     string `json:"status"`
	Name       string `json:"name"`
	VMID       num    `json:"vmid"`
	Template   num    `json:"template"`
	CPU        num    `json:"cpu"`
	MaxCPU     num    `json:"maxcpu"`
	Mem        num    `json:"mem"`
	MaxMem     num    `json:"maxmem"`
	Disk       num    `json:"disk"`
	MaxDisk    num    `json:"maxdisk"`
	Uptime     num    `json:"uptime"`
	Storage    string `json:"storage"`
	PluginType string `json:"plugintype"`
	Content    string `json:"content"`
	Shared     num    `json:"shared"`
}

// decodeResources reads the entries of an answer one at a time and stops
// at maxResources: decoded whole, a body of tiny entries takes far more
// memory than its size.
func decodeResources(body []byte) ([]resource, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errBadJSON
	}
	var out []resource
	found := false
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, errBadJSON
		}
		if key != "data" {
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return nil, errBadJSON
			}
			continue
		}
		found = true
		if out, err = decodeEntries(dec); err != nil {
			return nil, err
		}
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') {
		return nil, errBadJSON
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errBadJSON
	}
	if !found {
		return nil, errBadForm
	}
	return out, nil
}

// decodeEntries reads the value of the data field: a list, or null.
func decodeEntries(dec *json.Decoder) ([]resource, error) {
	t, err := dec.Token()
	if err != nil {
		return nil, errBadJSON
	}
	if t == nil {
		return nil, nil
	}
	if t != json.Delim('[') {
		return nil, errBadForm
	}
	var out []resource
	for dec.More() {
		if len(out) == maxResources {
			return nil, fmt.Errorf("the server listed more than %d resources", maxResources)
		}
		var e resource
		if err := dec.Decode(&e); err != nil {
			return nil, errBadForm
		}
		out = append(out, e)
	}
	if _, err := dec.Token(); err != nil {
		return nil, errBadJSON
	}
	return out, nil
}

// convert sorts the API's resources into nodes, guests and storage,
// leaving out templates, entries with overlong text and the kinds Hearth
// does not show (pools, SDN zones, ...).
func convert(res []resource) reading {
	r := reading{nodes: []Node{}, guests: []Guest{}, storage: []Storage{}}
	for _, e := range res {
		// Text this long is no real entry, and would end up in audit rows.
		if !fieldsFit(e.Node, e.Status, e.Name, e.Storage, e.PluginType, e.Content) {
			continue
		}
		switch e.Type {
		case "node":
			if e.Node == "" {
				continue
			}
			r.nodes = append(r.nodes, Node{
				Name: e.Node, Status: e.Status, CPU: float64(e.CPU), MaxCPU: int(e.MaxCPU),
				Mem: int64(e.Mem), MaxMem: int64(e.MaxMem), Disk: int64(e.Disk), MaxDisk: int64(e.MaxDisk),
				Uptime: int64(e.Uptime),
			})
		case kindVM, kindLXC:
			if e.Template != 0 || e.VMID < 1 || e.VMID > math.MaxInt32 || e.VMID != num(math.Trunc(float64(e.VMID))) {
				continue
			}
			r.guests = append(r.guests, Guest{
				VMID: int(e.VMID), Kind: e.Type, Name: e.Name, Node: e.Node, Status: e.Status,
				CPU: float64(e.CPU), MaxCPU: int(e.MaxCPU), Mem: int64(e.Mem), MaxMem: int64(e.MaxMem),
				Uptime: int64(e.Uptime),
			})
		case "storage":
			r.storage = append(r.storage, Storage{
				Name: e.Storage, Node: e.Node, Type: e.PluginType, Status: e.Status, Content: e.Content,
				Shared: e.Shared != 0, Used: int64(e.Disk), Total: int64(e.MaxDisk),
			})
		}
	}
	slices.SortFunc(r.nodes, func(a, b Node) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(r.guests, func(a, b Guest) int { return cmp.Compare(a.VMID, b.VMID) })
	slices.SortFunc(r.storage, func(a, b Storage) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Node, b.Node))
	})
	return r
}

// fieldsFit reports whether every field is within maxFieldLength.
func fieldsFit(fields ...string) bool {
	for _, f := range fields {
		if len(f) > maxFieldLength {
			return false
		}
	}
	return true
}

// guest finds guest vmid in r.
func (r reading) guest(vmid int) (Guest, bool) {
	i := slices.IndexFunc(r.guests, func(g Guest) bool { return g.VMID == vmid })
	if i < 0 {
		return Guest{}, false
	}
	return r.guests[i], true
}
