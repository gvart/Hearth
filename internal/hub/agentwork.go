// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync"

	agentv1 "github.com/gvart/hearth/internal/proto/hearth/agent/v1"
)

// streamWork is the store work of one agent stream: its heartbeats and facts.
// Connect's receive loop hands them over and goes on to the next message, so
// log lines and terminal output never wait behind the store (#514). One
// worker, owned by Connect, does them in the order they came.
//
// It holds at most one heartbeat and one facts report not yet started: a
// newer one replaces the one waiting. A heartbeat only says the agent is
// there now, and facts are a whole snapshot, so the newer carries all the
// older did. A backlog under a slow store is that one of each, plus the one
// in hand.
//
// A newer heartbeat takes the waiting one's place; newer facts go to the
// back. So no facts report ever runs before a heartbeat that came before
// it: a heartbeat that ends the stream (a revoked certificate) keeps every
// later report from being written.
type streamWork struct {
	mu      sync.Mutex
	pending []work // at most one of each kind
	closed  bool
	wake    chan struct{} // capacity 1
	done    chan struct{} // closed when the worker returns
	verdict error         // why the worker ended the stream; read after done
}

// work is a heartbeat or a facts report; exactly one is set.
type work struct {
	heartbeat *agentv1.Heartbeat
	facts     *agentv1.Hello
}

func newStreamWork() *streamWork {
	return &streamWork{wake: make(chan struct{}, 1), done: make(chan struct{})}
}

// add hands w to the worker. It never blocks.
func (q *streamWork) add(w work) {
	q.mu.Lock()
	replaced := false
	for i, p := range q.pending {
		if (p.heartbeat != nil) != (w.heartbeat != nil) {
			continue
		}
		if w.heartbeat != nil {
			q.pending[i], replaced = w, true
		} else {
			q.pending = append(q.pending[:i], q.pending[i+1:]...)
		}
		break
	}
	if !replaced {
		q.pending = append(q.pending, w)
	}
	q.mu.Unlock()
	q.signal()
}

// close tells the worker that nothing more comes: it does what is pending
// and returns.
func (q *streamWork) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.signal()
}

func (q *streamWork) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *streamWork) take() ([]work, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	p := q.pending
	q.pending = nil
	return p, q.closed
}

// run does the work as it comes until close, or until do returns an error:
// that is the verdict that ends the stream, and end is called to make the
// receive loop see it. Work left when ctx is done is dropped: the stream is
// gone, and so is the reason to record it.
func (q *streamWork) run(ctx context.Context, do func(work) error, end func()) {
	defer close(q.done)
	for {
		<-q.wake
		jobs, closed := q.take()
		for _, w := range jobs {
			if ctx.Err() != nil {
				break
			}
			if err := doSafely(do, w); err != nil {
				q.verdict = err
				end()
				return
			}
		}
		if closed {
			return
		}
	}
}

// workPanic is the verdict of work that panicked: the stream ends, as the
// HTTP server's recovery ended it when the work ran on the handler's
// goroutine, and the hub goes on serving the others.
type workPanic struct {
	value any
	stack []byte
}

func (p *workPanic) Error() string { return fmt.Sprintf("heartbeat work: panic: %v", p.value) }

// doSafely is do(w), with a panic turned into a workPanic.
func doSafely(do func(work) error, w work) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &workPanic{value: r, stack: debug.Stack()}
		}
	}()
	return do(w)
}

// ended returns the worker's verdict once it has ended the stream, and nil
// while it runs.
func (q *streamWork) ended() error {
	select {
	case <-q.done:
		return q.verdict
	default:
		return nil
	}
}

// finish closes the queue, waits for the worker and returns its verdict.
func (q *streamWork) finish() error {
	q.close()
	<-q.done
	return q.verdict
}
