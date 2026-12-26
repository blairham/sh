// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// A `( … )` or `$( … )` the shell runs in its own process, once its body has
// started a child.
//
// In the dialect that runs both in the shell's own process
// (Semantics.SubshellEndsWhenItSendsTheShellATrappedSignal), the body's first
// child changes how it takes a trapped signal. A child is a program, a
// pipeline or a background job; a `( … )` or a `$( … )` inside it is not one,
// and neither is anything a subshell inside it starts. From then on:
//
//   - its own `kill $$` no longer ends it. The body runs on, and the handler
//     waits as it would for a signal from another process: as the
//     substitution ends, or as the parentheses do;
//   - an arrival that lands after that first child is lost when the body
//     begins another child or another subshell before it ends, and when a
//     later arrival follows it before it ends. The trap stays set;
//   - unless the child was a background job, after which nothing is lost.
//
// Measured 2026-12-26 under `-c` on ksh93u+ 2012-08-01, five runs each and
// the same every time, `trap 'echo T' USR1; trap 'echo T2' USR2; false;` in
// front of each row and `echo after` behind it:
//
//	echo Y "$(kill -USR1 $$; echo hi)"                  Y T after
//	echo Y "$(/usr/bin/true; kill -USR1 $$; echo hi)"   T Y hi after
//	echo Y "$(kill -USR1 $$; /usr/bin/true)"            Y T after
//	echo Y "$(/usr/bin/true; kill -USR1 $$; /usr/bin/true)"
//	                                                    Y after
//	… "$(/usr/bin/true; kill -USR1 $$; (:))"           Y after; also `: &`,
//	                                                    `: | :`, `$(:)`
//	… "$(/usr/bin/true; kill -USR1 $$; { :; })"        T Y after; also
//	                                                    `$((1))`, `echo`
//	… "$(/bin/kill -USR1 $$; /usr/bin/true)"           Y after
//	… "$(: | :; kill -USR1 $$; /usr/bin/true)"         Y after
//	… "$((/usr/bin/true); kill -USR1 $$; /usr/bin/true)"
//	                                                    Y T after
//	… "$(/usr/bin/true & wait; /usr/bin/true; kill -USR1 $$; /usr/bin/true)"
//	                                                    T Y after
//	… "$(/usr/bin/true; kill -USR1 $$; kill -USR2 $$; :)"
//	                                                    T2 Y after
//	(/usr/bin/true; kill -USR1 $$; echo in); echo "after $?"
//	                                                    in T after 0
//	(/usr/bin/true; /bin/kill -USR1 $$; echo in; (:); echo in2)
//	                                                    in in2 after
//
// So whether the body started a child before the arrival decides, and the
// pair that holds everything else fixed is the fourth row against the third.
// bash 5.3.20, bash 3.2.57, dash and zsh 5.9.3 keep every handler, since each
// runs the subshell in a child of its own (#7225).
//
// A signal from another process that landed before the first child is not
// lost to a later one: `echo >q; read z <p; /usr/bin/true`, with the
// script's own background job sending USR1 between the two fifos, keeps it.

// subshellStartedAChild reports whether r is a subshell the shell runs in its
// own process whose body has started a child, in the dialect where that
// changes how it takes a signal. Asked only where it has.
func (r *Runner) subshellStartedAChild() bool {
	if !r.subshellUnforked || !r.inTheShellsOwnProcess() {
		return false
	}
	if r.startedAChild && r.ask(r.sem().SubshellThatStartedAChildKeepsOnlyItsLastArrival,
		"how a subshell that has started a child takes a signal") {
		return true
	}
	// And a substitution forked by redirecting its output, which takes a
	// signal as one forked by a background job does. See
	// substoutputfork.go.
	return r.forkedByItsOutput()
}

// aChildStarts notes that r is about to start a child: a program, a pipeline,
// or a background job when job is set. It loses what arrived since the body's
// first child, and makes this one the first if it is.
func (r *Runner) aChildStarts(job bool) {
	if !r.subshellUnforked || !r.inTheShellsOwnProcess() || r.forkedByAJob {
		return
	}
	r.loseArrivalsSinceTheFirstChild(false)
	if job {
		r.forkedByAJob = true
	}
	if r.startedAChild {
		return
	}
	r.startedAChild = true
	if s := r.signals; s != nil {
		s.mu.Lock()
		s.drainForwarded()
		r.childArrivalMark = s.queuedEver
		s.mu.Unlock()
	}
}

// aSubshellStarts notes that r is about to begin a subshell of its own, a
// `( … )` or a `$( … )` with a body, which loses what arrived since the body's
// first child as a child does.
func (r *Runner) aSubshellStarts() {
	if !r.subshellUnforked || !r.inTheShellsOwnProcess() {
		return
	}
	r.loseArrivalsSinceTheFirstChild(false)
}

// loseArrivalsSinceTheFirstChild drops the trapped arrivals that landed since
// the body's first child, or all of them but the last when keepLast is set,
// as r's body ends. See subshellchild.go.
func (r *Runner) loseArrivalsSinceTheFirstChild(keepLast bool) {
	if !r.startedAChild || r.forkedByAJob {
		return
	}
	s := r.signals
	if s == nil || s.nothingArrived() {
		return
	}
	if s.dropArrivalsSince(r.childArrivalMark, keepLast, true) == 0 {
		return
	}
	// Nothing is lost once redirecting its output forked it, as after a
	// background job. See substoutputfork.go.
	if r.forkedByItsOutput() {
		return
	}
	if !r.subshellStartedAChild() {
		return
	}
	s.dropArrivalsSince(r.childArrivalMark, keepLast, false)
}

// dropArrivalsSince takes off the pending list each trapped arrival queued
// after mark, with its origin, and reports how many there were; with keepLast
// set the last of them stays. With dry set it only counts.
func (s *signalState) dropArrivalsSince(mark uint64, keepLast, dry bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drainForwarded()
	since := len(s.pending)
	if n := s.queuedEver - mark; n < uint64(since) {
		since = int(n)
	}
	first := len(s.pending) - since
	var at []int
	for i := first; i < len(s.pending); i++ {
		if name := s.pending[i]; name != "CHLD" && s.traps[name] != "" {
			at = append(at, i)
		}
	}
	if keepLast && len(at) > 0 {
		at = at[:len(at)-1]
	}
	if dry || len(at) == 0 {
		return len(at)
	}
	drop := map[int]bool{}
	for _, i := range at {
		drop[i] = true
	}
	seen := map[string]int{}
	taken := map[string]map[int]bool{}
	kept := s.pending[:0:0]
	for i, name := range s.pending {
		k := seen[name]
		seen[name] = k + 1
		if !drop[i] {
			kept = append(kept, name)
			continue
		}
		if taken[name] == nil {
			taken[name] = map[int]bool{}
		}
		taken[name][k] = true
	}
	for name, ks := range taken {
		q := s.origins[name]
		if len(q) == 0 {
			// A signal from another process records no origin.
			continue
		}
		left := q[:0:0]
		for k, o := range q {
			if !ks[k] {
				left = append(left, o)
			}
		}
		s.origins[name] = left
	}
	s.pending = kept
	s.settleQueued()
	return len(at)
}
