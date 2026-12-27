// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "syscall"

// A `sleep` in a `( … )` or `$( … )` the shell runs in its own process, that
// a trapped signal from another process interrupts.
//
// In the dialect that runs both in the shell's own process
// (Semantics.SubshellEndsWhenItSendsTheShellATrappedSignal), the shell and the
// subshell are one process, so a signal sent to the shell lands on the
// subshell's `sleep`. The subshell ends there, as a command killed by the
// signal, exactly as it does when its body sends the shell the signal itself:
// the rest of the body does not run, every unforked subshell around it ends
// too, and the shell's handler runs once the command holding the substitution
// is over. Measured 2026-12-26 under `-c` on ksh93u+ 2012-08-01, three runs
// each and the same every time, `trap 'echo T' USR1; (sleep 0.2; kill -USR1
// $$) &` in front of each row and `; wait; echo after` behind it:
//
//	echo Y "$(sleep 0.6; echo rest)"                    Y, T, after
//	x=$(echo a; sleep 0.6; echo rest >&2); echo "st=$? x=$x"
//	                                                    T, st=286 x=a, after
//	(sleep 0.6; echo rest); echo st=$?                 T, st=286, after
//	echo Y "$( { sleep 0.6; echo rest; }; echo r2)"    Y, T, after; also in a
//	                                                    function, a loop, and
//	                                                    `( … )` inside it
//	echo Y "$(sleep 0.6; echo rest)" "$(echo E)"       Y  E, after: the
//	                                                    handler is lost to the
//	                                                    second subshell
//	echo Y "$(/usr/bin/true; sleep 0.6; echo rest)"    T, Y rest, after
//	echo Y "$(read x <>fifo; echo "rest $?")"          Y rest 1, T, after
//	echo Y "$(i=0; while ((i<400000)); do ((i++)); done; echo rest)"
//	                                                    Y rest, T, after
//	echo Y "$(busy loop; sleep 0.3; echo rest)", the signal landing during
//	  the loop                                          T, Y rest, after
//	sleep 0.6; echo rest                                T, rest, after
//
// So a `sleep` the arrival interrupts decides: a `read` it interrupts, or a
// loop it lands in, runs on, and so does a `sleep` that begins after it has
// landed. A body that has started a child takes it as another process's
// arrival (SubshellThatStartedAChildKeepsOnlyItsLastArrival). bash 5.3.20,
// dash and zsh 5.9.3 write `Y rest` for the first row: none has a builtin
// `sleep`, and each runs the substitution in a child (#7770).
//
// Not modeled: a trap the body set for the signal itself, or an ignore it
// set, makes ksh93 write `Trace/BPT trap` and end the substitution, the same
// shape subshelltrappedsignal.go records for the body's own `kill`.
//
// # The route
//
// The wait listens to the shell's list as well as the body's own. An arrival
// that lands on the shell's list while it waits is taken off it and queued
// again as the body's own `kill $$` would have queued it, and the subshell
// ends at the killed status. From there it is the route of
// subshelltrappedsignal.go: the handler waits as one a substitution raised,
// and a later subshell loses it.

// awaitASleep is a `sleep`'s wait for done: awaitOrTrap, except in a subshell
// the shell runs in its own process, where an arrival for the shell ends the
// subshell in the dialect that says so.
func (r *Runner) awaitASleep(done, giveUp <-chan struct{}) (sig syscall.Signal, trapped, gaveUp bool) {
	s := r.signals
	if s == nil || !r.inSubshell || !r.subshellUnforked || !r.inTheShellsOwnProcess() {
		return r.awaitOrTrap(done, giveUp)
	}
	mark := r.arrivalMark()
	var name string
	arrived := func() (syscall.Signal, bool) {
		if arrivedSig, ok := r.anArrivalEndsABodysWait(); ok {
			return arrivedSig, true
		}
		if n, ok := s.trappedArrivalFrom(mark); ok {
			name = n
			return trapConditionSignal(n), true
		}
		return 0, false
	}
	sig, trapped, gaveUp = r.awaitOnTheShellsList(s, done, giveUp, arrived, r.abandonsForADeath())
	if !trapped || name == "" {
		return sig, trapped, gaveUp
	}
	// A body that has started a child, or been forked, takes it as another
	// process's arrival; and so does every body in the dialects that never
	// end one here. Either way the arrival stays the shell's, and the body
	// sleeps on.
	if r.subshellStartedAChild() ||
		!r.ask(r.sem().SubshellEndsWhereAnArrivalInterruptsItsSleep,
			"whether a subshell ends where an arrival interrupts its `sleep`") {
		return r.awaitOrTrap(done, giveUp)
	}
	s.takeAsTheBodys(name, mark, r.selfSignalOrigin())
	r.endWhereTheSignalLanded(sig)
	return sig, true, false
}

// takeAsTheBodys moves the first arrival of name from mark on to the end of
// the list, with origin, as the body's own `kill $$` would have queued it.
func (s *signalState) takeAsTheBodys(name string, mark int, origin trapOrigin) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := min(mark, len(s.pending)); i < len(s.pending); i++ {
		if s.pending[i] != name {
			continue
		}
		// The origins are a queue per condition, handed out in the order
		// the arrivals stand on the list, so the one this arrival had goes
		// with it: a background job's `kill $$` recorded one.
		k := 0
		for _, earlier := range s.pending[:i] {
			if earlier == name {
				k++
			}
		}
		s.pending = append(s.pending[:i:i], s.pending[i+1:]...)
		if s.origins == nil {
			s.origins = map[string][]trapOrigin{}
		}
		if q := s.origins[name]; k < len(q) {
			s.origins[name] = append(q[:k:k], q[k+1:]...)
		}
		s.origins[name] = append(s.origins[name], origin)
		s.queue(name)
		return
	}
}
