// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"bytes"
	"io"
	"sync"
)

// A command substitution's value ends where the last writer of its output
// lets go of it, not where its body's own commands end. A background job the
// body started is a writer for as long as its descriptors reach the output:
// the value waits for it and keeps what it writes. Measured 2026-11-18 and
// 2026-11-30 under `-c`, each shell in a process group of its own, when the
// line holding the value was written. GNU bash 5.3.20, zsh 5.9.2 and /bin/dash
// agree on every row (#7425):
//
//	x=$( (sleep .3; echo late) & echo early )    [early late] at 0.31 s
//	x=$( sleep .3 & echo e )                     0.31 s
//	x=$( ( sleep .3 & ); echo e )                0.31 s
//	x=$( exec 3>&1; sleep .3 >/dev/null & … )    0.31 s: a saved copy holds it
//	x=$( sleep .3 2>&1 >/dev/null & echo e )     0.31 s: so does a joined stderr
//	x=$( sleep .3 >/dev/null & echo e )          0.01 s: nothing reaches it
//	x=$( (sleep .3 &) >/dev/null; echo e )       0.01 s
//	x=$( exec 3>&1; sleep .3 >/dev/null 3>&- & … ) 0.01 s
//
// where this shell read the value the moment the body returned, so `late`
// was lost and every row answered at 0.01 s. The rule is the kernel's: the
// value is read to end-of-file, which comes when no process holds any
// descriptor on the substitution's pipe. Here the jobs are clones in one
// process, so the holding is counted rather than left to a pipe: a job that
// starts with the output anywhere in its table holds it until it ends, or
// until it becomes its last command as a program whose own table does not
// reach the output (`sleep .3 >/dev/null &`, where a fork execs `sleep` with
// the pipe already replaced).
//
// `x=$( { sleep .3 >/dev/null; } & echo e )` is the one row the panel splits
// on: bash keeps the forked group around its last command and so holds the
// pipe for 0.31 s, while zsh, dash and ksh93 exec it and answer at once. That
// is the exec-the-last-command split #7252 is about; here every dialect takes
// the exec reading, which is what each answered before this.
type substOutput struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	holders sync.WaitGroup
}

func (o *substOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(p)
}

// value waits for every job still holding the output, then reads it.
func (o *substOutput) value() string {
	o.holders.Wait()
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

// wrappingWriter is a writer that forwards to one other, so that the output
// a table entry finally reaches can be found through the layers a job's
// streams are wrapped in on the way.
type wrappingWriter interface {
	wrapped() io.Writer
}

func (l *lockedWriter) wrapped() io.Writer { return l.w }

func (h *heldOutput) wrapped() io.Writer { return h.to }

func (d *detachableWriter) wrapped() io.Writer {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.detached {
		return nil
	}
	return d.w
}

// substOutputOf is the substitution output w finally writes into, or nil. A
// wrapper this does not know reads as nil, which is the answer every writer
// had before outputs were counted: a holder missed, never a holder invented.
func substOutputOf(w io.Writer) *substOutput {
	for range 32 {
		switch x := w.(type) {
		case *substOutput:
			return x
		case wrappingWriter:
			w = x.wrapped()
		default:
			return nil
		}
	}
	return nil
}

// substOutputsHeld lists the substitution outputs this runner's descriptor
// table reaches: the two named streams and every numbered descriptor.
func (r *Runner) substOutputsHeld() []*substOutput {
	var outs []*substOutput
	add := func(w io.Writer) {
		if o := substOutputOf(w); o != nil {
			for _, have := range outs {
				if have == o {
					return
				}
			}
			outs = append(outs, o)
		}
	}
	add(r.Stdout)
	add(r.Stderr)
	for _, v := range r.fds {
		if w, ok := v.(io.Writer); ok {
			add(w)
		}
	}
	return outs
}

// substHolds is what one background job holds of the substitutions it was
// started inside. Each output is let go of once.
type substHolds struct {
	mu   sync.Mutex
	held []*substOutput
}

// holdSubstOutputs takes a hold on every substitution output the job's table
// reaches as it starts.
func (r *Runner) holdSubstOutputs() *substHolds {
	outs := r.substOutputsHeld()
	for _, o := range outs {
		o.holders.Add(1)
	}
	return &substHolds{held: outs}
}

// letGoExcept lets go of every output not in keep.
func (h *substHolds) letGoExcept(keep []*substOutput) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	kept := h.held[:0]
	for _, o := range h.held {
		still := false
		for _, k := range keep {
			if k == o {
				still = true
				break
			}
		}
		if still {
			kept = append(kept, o)
		} else {
			o.holders.Done()
		}
	}
	h.held = kept
}

// letGo lets go of everything, as the job ends.
func (h *substHolds) letGo() { h.letGoExcept(nil) }

// becameItsProgram is the job's body becoming its last command as a program
// — a fork would have exec'd it — so from here the job holds only what that
// program's own table reaches.
func (r *Runner) becameItsProgram(wasTheProgram bool) {
	j := r.inJob
	if j == nil || j.substHolds == nil || wasTheProgram || r.inbox == nil || !r.inbox.isTheProgram() {
		return
	}
	j.substHolds.letGoExcept(r.substOutputsHeld())
}
