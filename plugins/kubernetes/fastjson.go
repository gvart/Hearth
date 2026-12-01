// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/gvart/hearth/pkg/sdk"
)

// A hand-written JSON reader for the objects a cluster has most of: pods.
// encoding/json's reflection is most of what a first list costs, and on a
// 32-bit hub, where the module runs in wazero's interpreter, many times
// over. This reader goes through an object once, keeps the fields the
// plugin uses and skips the rest (managedFields, the spec's volumes and
// env, ...) byte by byte, without reflection. It fills the same structs
// encoding/json does, with the same results for what an API server sends
// (a test compares the two): a value of the wrong type is left out and
// reported as a *json.UnmarshalTypeError once the object is read, which
// the caller counts as malformed, as before. Keys are matched exactly, as
// the API server writes them (encoding/json also takes them in another
// case), and the bytes of a value that is skipped are not checked.

// jr reads JSON from b, and from src as it needs more: a list's or a
// watch's body is read as it comes, an item at a time.
type jr struct {
	b []byte
	i int
	// src is read into b as the reader needs more; nil when b is all.
	src io.Reader
	eof bool
	// mark is where the item being read starts in b: one longer than max
	// bytes fails, as maxObject bounds one.
	mark, max int
	// err is the first syntax or read error: reading stops there.
	err error
	// typeErr is the first value of the wrong type: reading goes on.
	typeErr *json.UnmarshalTypeError
}

func (r *jr) fail(format string, args ...any) {
	if r.err == nil {
		r.err = fmt.Errorf("invalid JSON at offset %d: %s", r.i, fmt.Sprintf(format, args...))
	}
	r.i = len(r.b)
}

// failEnd fails at the end of the input: io.ErrUnexpectedEOF, which a
// watch the server ended mid-event takes as its end.
func (r *jr) failEnd() {
	if r.err == nil {
		r.err = fmt.Errorf("JSON cut short at offset %d: %w", r.i, io.ErrUnexpectedEOF)
	}
	r.i = len(r.b)
}

// more reads more of src into b, and reports whether it did.
func (r *jr) more() bool {
	if r.src == nil || r.eof || r.err != nil {
		return false
	}
	if r.max > 0 && len(r.b)-r.mark > r.max {
		r.err = errTooLarge
		return false
	}
	if len(r.b) == cap(r.b) {
		b := make([]byte, len(r.b), max(2*cap(r.b), 32<<10))
		copy(b, r.b)
		r.b = b
	}
	for {
		n, err := r.src.Read(r.b[len(r.b):cap(r.b)])
		r.b = r.b[:len(r.b)+n]
		switch {
		case errors.Is(err, io.EOF):
			r.eof = true
			return n > 0
		case err != nil:
			r.err = err
			return n > 0
		case n > 0:
			return true
		}
	}
}

// avail reports whether n bytes are there from r.i, reading more if need be.
func (r *jr) avail(n int) bool {
	for len(r.b)-r.i < n {
		if !r.more() {
			return false
		}
	}
	return true
}

// discard drops what was read, before an item: the bytes of the items
// before it are not kept.
func (r *jr) discard() {
	n := copy(r.b, r.b[r.i:])
	r.b, r.i, r.mark = r.b[:n], 0, 0
}

func (r *jr) ws() {
	for {
		for r.i < len(r.b) {
			switch r.b[r.i] {
			case ' ', '\t', '\n', '\r':
				r.i++
			default:
				return
			}
		}
		if !r.more() {
			return
		}
	}
}

// peek is the next byte after white space; 0 at the end, which fails.
func (r *jr) peek() byte {
	r.ws()
	if r.i >= len(r.b) {
		r.failEnd()
		return 0
	}
	return r.b[r.i]
}

// literal reads lit, if that is what comes next.
func (r *jr) literal(lit string) bool {
	if r.peek() == lit[0] && r.avail(len(lit)) && string(r.b[r.i:r.i+len(lit)]) == lit {
		r.i += len(lit)
		return true
	}
	return false
}

// null reads a null, if that is what comes next.
func (r *jr) null() bool { return r.literal("null") }

// wrongType records that the value next is not of type t, and skips it.
func (r *jr) wrongType(t reflect.Type) {
	kind := "number"
	switch r.peek() {
	case '"':
		kind = "string"
	case '{':
		kind = "object"
	case '[':
		kind = "array"
	case 't', 'f':
		kind = "bool"
	}
	if r.typeErr == nil {
		r.typeErr = &json.UnmarshalTypeError{Value: kind, Type: t, Offset: int64(r.i)}
	}
	r.skip()
}

// stringEnd is the index of the quote that ends the string whose opening
// quote is at r.i, or -1.
func (r *jr) stringEnd() int {
	from := r.i + 1
	for {
		j := bytes.IndexByte(r.b[from:], '"')
		if j < 0 {
			from = len(r.b)
			if !r.more() {
				return -1
			}
			continue
		}
		end := from + j
		n := 0
		for end-1-n > r.i && r.b[end-1-n] == '\\' {
			n++
		}
		if n%2 == 0 {
			return end
		}
		from = end + 1
	}
}

// rawString reads a string and returns it, quotes included: valid until
// the next discard.
func (r *jr) rawString() []byte {
	if r.peek() != '"' {
		r.fail("want a string")
		return nil
	}
	end := r.stringEnd()
	if end < 0 {
		r.failEnd()
		return nil
	}
	raw := r.b[r.i : end+1]
	r.i = end + 1
	return raw
}

// unquote is the string raw (quotes included) holds.
func (r *jr) unquote(raw []byte) string {
	if len(raw) < 2 {
		return "" // rawString failed
	}
	inner := raw[1 : len(raw)-1]
	if bytes.IndexByte(inner, '\\') < 0 && utf8.Valid(inner) && !hasControl(inner) {
		return string(inner)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		r.fail("%v", err)
	}
	return s
}

func hasControl(b []byte) bool {
	for _, c := range b {
		if c < 0x20 {
			return true
		}
	}
	return false
}

// skip reads any value, without checking what it holds.
func (r *jr) skip() {
	switch c := r.peek(); c {
	case 0:
	case '"':
		r.rawString()
	case '{', '[':
		depth := 0
		for {
			for r.i < len(r.b) {
				switch r.b[r.i] {
				case '"':
					end := r.stringEnd()
					if end < 0 {
						r.failEnd()
						return
					}
					r.i = end + 1
					continue
				case '{', '[':
					depth++
				case '}', ']':
					depth--
					if depth == 0 {
						r.i++
						return
					}
				}
				r.i++
			}
			if !r.more() {
				r.failEnd()
				return
			}
		}
	default:
		start := r.i
		for {
			for r.i < len(r.b) {
				switch r.b[r.i] {
				case ',', '}', ']', ' ', '\t', '\n', '\r', ':':
					if r.i == start {
						r.fail("unexpected %q", c)
					}
					return
				}
				r.i++
			}
			if !r.more() {
				return
			}
		}
	}
}

// key reads an object's key: valid until the next discard.
func (r *jr) key() []byte {
	raw := r.rawString()
	if len(raw) < 2 {
		return nil // rawString failed
	}
	if inner := raw[1 : len(raw)-1]; bytes.IndexByte(inner, '\\') < 0 {
		return inner
	}
	return []byte(r.unquote(raw))
}

// object reads an object, calling field with each key, which must read
// the key's value. A null reads nothing; another value is of the wrong
// type t.
func (r *jr) object(t reflect.Type, field func(key []byte)) {
	if r.null() {
		return
	}
	if r.peek() != '{' {
		r.wrongType(t)
		return
	}
	r.i++
	if r.peek() == '}' {
		r.i++
		return
	}
	for r.err == nil {
		key := r.key()
		if r.peek() != ':' {
			r.fail("want a colon")
			return
		}
		r.i++
		field(key)
		switch r.peek() {
		case ',':
			r.i++
		case '}':
			r.i++
			return
		default:
			r.fail("want a comma or a closing brace")
		}
	}
}

// array reads an array, calling elem for each element, which must read
// it. A null reads nothing; another value is of the wrong type t. It
// reports whether there was an array, to make a slice non-nil as
// encoding/json does for an empty one.
func (r *jr) array(t reflect.Type, elem func()) bool {
	if r.null() {
		return false
	}
	if r.peek() != '[' {
		r.wrongType(t)
		return false
	}
	r.i++
	if r.peek() == ']' {
		r.i++
		return true
	}
	for r.err == nil {
		elem()
		switch r.peek() {
		case ',':
			r.i++
		case ']':
			r.i++
			return true
		default:
			r.fail("want a comma or a closing bracket")
		}
	}
	return true
}

var (
	typeString = reflect.TypeFor[string]()
	typeBool   = reflect.TypeFor[bool]()
	typeInt32  = reflect.TypeFor[int32]()
)

func (r *jr) str(dst *string) {
	switch r.peek() {
	case '"':
		*dst = r.unquote(r.rawString())
	case 'n':
		r.null()
	default:
		r.wrongType(typeString)
	}
}

func (r *jr) boolean(dst *bool) {
	switch {
	case r.literal("true"):
		*dst = true
	case r.literal("false"):
		*dst = false
	case r.null():
	default:
		r.wrongType(typeBool)
	}
}

func (r *jr) int32(dst *int32) {
	c := r.peek()
	if c == 'n' {
		r.null()
		return
	}
	if c != '-' && (c < '0' || c > '9') {
		r.wrongType(typeInt32)
		return
	}
	start := r.i
	r.skip()
	n, err := strconv.ParseInt(string(r.b[start:r.i]), 10, 32)
	if err != nil {
		// A fraction, an exponent or past int32: as encoding/json, of the
		// wrong type.
		if r.typeErr == nil {
			r.typeErr = &json.UnmarshalTypeError{Value: "number " + string(r.b[start:r.i]), Type: typeInt32, Offset: int64(start)}
		}
		return
	}
	*dst = int32(n)
}

// time reads a time as time.Time's UnmarshalJSON does; null leaves it.
func (r *jr) time(dst *time.Time) {
	if r.null() {
		return
	}
	start := r.i
	r.skip()
	if err := dst.UnmarshalJSON(r.b[start:r.i]); err != nil {
		r.fail("%v", err)
	}
}

func (r *jr) timePtr(dst **time.Time) {
	if r.null() {
		*dst = nil
		return
	}
	if *dst == nil {
		*dst = new(time.Time)
	}
	r.time(*dst)
}

func (r *jr) strMap(dst *map[string]string) {
	if r.null() {
		*dst = nil
		return
	}
	if r.peek() == '{' && *dst == nil {
		*dst = map[string]string{}
	}
	r.object(reflect.TypeFor[map[string]string](), func(k []byte) {
		key := validString(k)
		var v string
		r.str(&v)
		(*dst)[key] = v
	})
}

// validString is b with each byte of invalid UTF-8 replaced by U+FFFD, as
// encoding/json reads a string.
func validString(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	s := make([]byte, 0, len(b)+8)
	for len(b) > 0 {
		c, n := utf8.DecodeRune(b)
		s = utf8.AppendRune(s, c)
		b = b[n:]
	}
	return string(s)
}

func (r *jr) meta(m *objectMeta) {
	r.object(reflect.TypeFor[objectMeta](), func(k []byte) {
		switch string(k) {
		case "name":
			r.str(&m.Name)
		case "namespace":
			r.str(&m.Namespace)
		case "uid":
			r.str(&m.UID)
		case "resourceVersion":
			r.str(&m.ResourceVersion)
		case "creationTimestamp":
			r.time(&m.CreationTimestamp)
		case "deletionTimestamp":
			r.timePtr(&m.DeletionTimestamp)
		case "labels":
			r.strMap(&m.Labels)
		case "ownerReferences":
			if r.null() {
				m.OwnerReferences = nil
				return
			}
			refs := m.OwnerReferences[:0]
			if r.array(reflect.TypeFor[[]ownerReference](), func() {
				o := reused(refs)
				r.object(reflect.TypeFor[ownerReference](), func(k []byte) {
					switch string(k) {
					case "kind":
						r.str(&o.Kind)
					case "name":
						r.str(&o.Name)
					case "controller":
						if r.null() {
							o.Controller = nil
							return
						}
						if o.Controller == nil {
							o.Controller = new(bool)
						}
						r.boolean(o.Controller)
					default:
						r.skip()
					}
				})
				refs = append(refs, o)
			}) {
				m.OwnerReferences = nonNilSlice(refs)
			}
		default:
			r.skip()
		}
	})
}

// reused is the element after s's in its array, which encoding/json
// decodes into as it is: an earlier value of the same key left it.
func reused[T any](s []T) T {
	if len(s) < cap(s) {
		return s[:len(s)+1][len(s)]
	}
	var zero T
	return zero
}

func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func (r *jr) containers(dst *[]container) {
	if r.null() {
		*dst = nil
		return
	}
	out := (*dst)[:0]
	if r.array(reflect.TypeFor[[]container](), func() {
		c := reused(out)
		r.object(reflect.TypeFor[container](), func(k []byte) {
			if string(k) == "name" {
				r.str(&c.Name)
				return
			}
			r.skip()
		})
		out = append(out, c)
	}) {
		*dst = nonNilSlice(out)
	}
}

func (r *jr) containerStatuses(dst *[]containerStatus) {
	if r.null() {
		*dst = nil
		return
	}
	out := (*dst)[:0]
	if r.array(reflect.TypeFor[[]containerStatus](), func() {
		cs := reused(out)
		r.object(reflect.TypeFor[containerStatus](), func(k []byte) {
			switch string(k) {
			case "name":
				r.str(&cs.Name)
			case "ready":
				r.boolean(&cs.Ready)
			case "restartCount":
				r.int32(&cs.RestartCount)
			case "state":
				r.containerState(&cs.State)
			default:
				r.skip()
			}
		})
		out = append(out, cs)
	}) {
		*dst = nonNilSlice(out)
	}
}

func (r *jr) containerState(st *containerState) {
	r.object(reflect.TypeFor[containerState](), func(k []byte) {
		switch string(k) {
		case "waiting":
			if r.null() {
				st.Waiting = nil
				return
			}
			if st.Waiting == nil {
				st.Waiting = &stateWaiting{}
			}
			r.object(reflect.TypeFor[stateWaiting](), func(k []byte) {
				if string(k) == "reason" {
					r.str(&st.Waiting.Reason)
					return
				}
				r.skip()
			})
		case "running":
			if r.null() {
				st.Running = nil
				return
			}
			if st.Running == nil {
				st.Running = &stateRunning{}
			}
			r.object(reflect.TypeFor[stateRunning](), func(k []byte) {
				if string(k) == "startedAt" {
					r.time(&st.Running.StartedAt)
					return
				}
				r.skip()
			})
		case "terminated":
			if r.null() {
				st.Terminated = nil
				return
			}
			if st.Terminated == nil {
				st.Terminated = &stateTerminated{}
			}
			r.object(reflect.TypeFor[stateTerminated](), func(k []byte) {
				switch string(k) {
				case "reason":
					r.str(&st.Terminated.Reason)
				case "exitCode":
					r.int32(&st.Terminated.ExitCode)
				default:
					r.skip()
				}
			})
		default:
			r.skip()
		}
	})
}

// decodePod decodes a pod from raw as json.Unmarshal would.
func decodePod(raw []byte, p *pod) error {
	r := &jr{b: raw}
	err := readPod(r, p)
	if r.err == nil {
		if r.ws(); r.i != len(r.b) {
			r.fail("data after the object")
		}
	}
	if r.err != nil {
		return r.err
	}
	return err
}

// readPod reads a pod from r, where it is next. It returns the first value
// of the wrong type, or the error that stopped r.
func readPod(r *jr, p *pod) error {
	r.object(reflect.TypeFor[pod](), func(k []byte) {
		switch string(k) {
		case "metadata":
			r.meta(&p.Metadata)
		case "spec":
			r.object(reflect.TypeOf(p.Spec), func(k []byte) {
				switch string(k) {
				case "nodeName":
					r.str(&p.Spec.NodeName)
				case "containers":
					r.containers(&p.Spec.Containers)
				case "initContainers":
					r.containers(&p.Spec.InitContainers)
				default:
					r.skip()
				}
			})
		case "status":
			r.object(reflect.TypeOf(p.Status), func(k []byte) {
				switch string(k) {
				case "phase":
					r.str(&p.Status.Phase)
				case "reason":
					r.str(&p.Status.Reason)
				case "podIP":
					r.str(&p.Status.PodIP)
				case "containerStatuses":
					r.containerStatuses(&p.Status.ContainerStatuses)
				case "initContainerStatuses":
					r.containerStatuses(&p.Status.InitContainerStatuses)
				default:
					r.skip()
				}
			})
		default:
			r.skip()
		}
	})
	if r.err != nil {
		return r.err
	}
	if r.typeErr != nil {
		return r.typeErr
	}
	return nil
}

// newStream reads JSON from body as it comes, an object at a time of at
// most maxObject bytes.
func newStream(body io.Reader) *jr {
	return &jr{b: make([]byte, 0, 32<<10), src: body, max: maxObject}
}

// item reads the value next, an item of a list or the object of a watch
// event, and returns its bytes: valid until the next item.
func (r *jr) item() []byte {
	r.discard()
	r.skip()
	if r.err != nil {
		return nil
	}
	return r.b[:r.i]
}

// readItem reads the value next with read, which must read all of it, as
// one object of at most maxObject bytes. A value of the wrong type in it
// is read's to return: it is not kept for the reading around it.
func (r *jr) readItem(read func(r *jr) error) error {
	r.discard()
	outer := r.typeErr
	r.typeErr = nil
	err := read(r)
	r.typeErr = outer
	switch {
	case r.err != nil:
		return r.err
	case r.i > maxObject:
		r.err, r.i = errTooLarge, len(r.b)
		return r.err
	}
	return err
}

// decodeList reads a list's body as it comes: its metadata into meta, and
// each item with each. A *json.UnmarshalTypeError from each counts the
// item as skipped, and the list goes on; it returns how many were. Items
// are read one at a time, yielding, so that the hub's pings are answered
// during a long list.
func decodeList(body io.Reader, meta *listMeta, each itemFunc) (int, error) {
	r := newStream(body)
	if r.peek() != '{' {
		return 0, fmt.Errorf("not a list: %w", cmp.Or(r.err, errors.New("unexpected JSON")))
	}
	skipped := 0
	r.object(nil, func(k []byte) {
		switch string(k) {
		case "metadata":
			r.object(reflect.TypeFor[listMeta](), func(k []byte) {
				switch string(k) {
				case "resourceVersion":
					r.str(&meta.ResourceVersion)
				case "continue":
					r.str(&meta.Continue)
				default:
					r.skip()
				}
			})
		case "items":
			r.array(reflect.TypeFor[[]any](), func() {
				if err := r.readItem(each); err != nil && r.err == nil {
					var te *json.UnmarshalTypeError
					if !errors.As(err, &te) {
						r.err, r.i = err, len(r.b)
						return
					}
					skipped++
				}
				sdk.Yield()
			})
		default:
			r.skip()
		}
	})
	if r.err == nil && r.typeErr != nil {
		return skipped, fmt.Errorf("not a list: %w", r.typeErr)
	}
	return skipped, r.err
}

// watchItem is one event of a watch.
type watchItem struct {
	typ string
	// key, rv, v and err are its object decoded, when decoded is set.
	decoded bool
	key, rv string
	v       any
	err     error
	// object is its object's bytes otherwise: valid until the next event.
	object []byte
}

// nextEvent reads a watch's next event. The object of an ADDED, MODIFIED
// or DELETED event is decoded with decode as it is read, when the event's
// type comes first, as the API server writes it; any other is kept as
// bytes.
func (r *jr) nextEvent(decode decoder) (watchItem, error) {
	var ev watchItem
	err := r.readItem(func(r *jr) error {
		r.object(reflect.TypeFor[watchEvent](), func(k []byte) {
			switch string(k) {
			case "type":
				r.str(&ev.typ)
			case "object":
				if ev.typ == "ADDED" || ev.typ == "MODIFIED" || ev.typ == "DELETED" {
					typeErr := r.typeErr
					r.typeErr = nil
					ev.key, ev.rv, ev.v, ev.err = decode(r)
					ev.decoded, r.typeErr = true, typeErr
					return
				}
				r.ws()
				start := r.i
				r.skip()
				ev.object = r.b[start:r.i]
			default:
				r.skip()
			}
		})
		if r.typeErr != nil {
			return r.typeErr
		}
		return nil
	})
	return ev, err
}
