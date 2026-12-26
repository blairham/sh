// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "context"

// runHandlersAsASubstitutionEnds runs the handlers waiting as a command
// substitution ends, in the dialect that runs them there rather than after the
// command the substitution is in. See Semantics.HandlersRunAsASubstitutionEnds,
// and Semantics.HandlersForASubstitutionsOwnSignalRunAsItEnds for a signal the
// substitution itself sent the shell.
//
// before is `$?` as it stood when the substitution began, which is what zsh
// shows a handler there: the status from before the substitution, where its
// handler between commands sees the one from before the command
// (Semantics.SignalHandlerSeesEarlierStatus). ksh93's sees the substitution's
// own, which is what Runner.status holds by now.
//
// Only the shell itself asks. A subshell's arrivals are the shell's to run
// once that subshell is done (Runner.runPendingTraps), and a substitution
// inside a subshell or inside another substitution ends while the shell is
// still waiting for the one around it.
//
// The common case costs a field read and an atomic load: nothing has arrived.
func (r *Runner) runHandlersAsASubstitutionEnds(ctx context.Context, before int) {
	if r.inSubshell {
		return
	}
	s := r.signals
	if s == nil || s.nothingArrived() {
		return
	}
	switch elsewhere, raised := s.handlersWaitingAsASubstitutionEnds(); {
	case elsewhere:
		if !r.ask(r.sem().HandlersRunAsASubstitutionEnds,
			"when the handler of a signal that lands during a command substitution runs") {
			return
		}
	case raised:
		if !r.ask(r.sem().HandlersForASubstitutionsOwnSignalRunAsItEnds,
			"when the handler of a signal a command substitution sent the shell runs") {
			return
		}
	default:
		return
	}
	r.runTheShellsHandlersShowing(ctx, before)
}

// runTheShellsHandlersInABody runs the shell's handlers for a signal another
// process sent it while the command substitution this runner is the body of
// is running, at the body's next command. Only in the dialect that runs them
// there. See Semantics.HandlersRunWhileASubstitutionsBodyRuns.
//
// The body runs on the goroutine the shell is waiting on it from, so the
// shell is not running anything else; what the handler writes goes where the
// shell's output goes, not into the substitution's value. A copy made inside
// the body has no owner and asks nothing, since a pipeline's stages and a
// background job run beside the shell rather than in its place.
//
// The common case costs a field read: this is not a substitution's body.
func (r *Runner) runTheShellsHandlersInABody(ctx context.Context) {
	owner := r.substOwner
	if owner == nil {
		return
	}
	s := owner.signals
	if s == nil || s.nothingArrived() {
		return
	}
	if elsewhere, _ := s.handlersWaitingAsASubstitutionEnds(); !elsewhere {
		return
	}
	if !owner.ask(owner.sem().HandlersRunWhileASubstitutionsBodyRuns,
		"whether the handler of a signal that lands during a command substitution runs while its body runs") {
		return
	}
	owner.runTheShellsHandlersShowing(ctx, r.substOwnerBefore)
}

// runTheShellsHandlersShowing runs this shell's waiting handlers with before
// as the `$?` they see. See Runner.runHandlersAsASubstitutionEnds.
func (r *Runner) runTheShellsHandlersShowing(ctx context.Context, before int) {
	saved := r.statusBefore
	r.statusBefore = before
	// The handler's commands are not the interrupted command's, and each
	// one clears what that command's assignments recorded: without this,
	// zsh's `x=$(kill -USR1 0)` reported 0 for an assignment whose
	// substitution had run, where zsh 5.9.3 reports 158.
	putBack := r.assignBookkeeping()
	r.runPendingTraps(ctx)
	putBack()
	r.statusBefore = saved
}

// loseAHeldHandlerToASubshell drops the handlers held past an earlier command
// substitution, for a signal that substitution sent the shell, as another
// subshell begins: a `$( … )` with a body, or a `( … )` the shell runs in its
// own process. Only in the dialect that loses them there. See
// Semantics.HandlerHeldPastASubstitutionIsLostToASubshell.
//
// Only the shell itself asks. Inside a substitution's body the arrival that
// body raised has not been held past anything yet: `$(kill -USR1 $$; echo
// "$(:)")` keeps its handler.
func (r *Runner) loseAHeldHandlerToASubshell() {
	if r.inSubshell {
		return
	}
	s := r.signals
	if s == nil || s.nothingArrived() {
		return
	}
	if s.dropRaisedBySubstitutions(true) == 0 {
		return
	}
	if !r.ask(r.sem().HandlerHeldPastASubstitutionIsLostToASubshell,
		"whether a subshell loses the handler held past a substitution for its own signal") {
		return
	}
	s.dropRaisedBySubstitutions(false)
	// And nothing is left for a compound's word to hold for a command. See
	// holdAHeaderHandlerForACommand.
	r.handlerAwaitsACommand = false
}

// dropRaisedBySubstitutions takes off the pending list each arrival of a
// trapped condition that a command substitution raised with `kill`, with its
// origin, and reports how many there were. With dry set it only counts.
//
// The origins are a queue per condition, and runPendingTraps hands them out
// to that condition's arrivals in the order they stand on the list, so an
// arrival is taken where its position in that order meets a substitution's
// origin.
func (s *signalState) dropRaisedBySubstitutions(dry bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drainForwarded()
	dropped := 0
	seen := map[string]int{}
	taken := map[string]map[int]bool{}
	kept := s.pending[:0:0]
	for _, name := range s.pending {
		i := seen[name]
		seen[name] = i + 1
		q := s.origins[name]
		if name != "CHLD" && s.traps[name] != "" && i < len(q) && q[i] == originSubstitution {
			dropped++
			if taken[name] == nil {
				taken[name] = map[int]bool{}
			}
			taken[name][i] = true
			continue
		}
		kept = append(kept, name)
	}
	if dry || dropped == 0 {
		return dropped
	}
	for name, at := range taken {
		q := s.origins[name]
		left := q[:0:0]
		for i, o := range q {
			if !at[i] {
				left = append(left, o)
			}
		}
		s.origins[name] = left
	}
	s.pending = kept
	s.settleQueued()
	return dropped
}

// handlersWaitingAsASubstitutionEnds reports whether a handler is waiting to
// run for an arrival the shell's own command substitution did not raise with
// `kill` — a signal from another process, or from one of the script's
// background jobs, which are other processes in every shell this models — and
// whether one is waiting for an arrival a substitution did raise, by `kill $$`
// or by a `kill 0` that reached the shell as a member of its group.
//
// The two are separate questions because the columns split on the second for
// a reason of their own: zsh's substitution is a process of its own, so the
// signal comes from another process there, and ksh93's runs in the shell's
// own process and holds the handler until after the command. A child's death
// is never either, as for pendingTrap.
//
// The origins are a queue per condition and say nothing about which arrival
// on the list each belongs to, so the count decides: more arrivals of a
// condition waiting than its substitutions raised means one came from
// elsewhere.
func (s *signalState) handlersWaitingAsASubstitutionEnds() (elsewhere, raised bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drainForwarded()
	for _, name := range s.pending {
		if name == "CHLD" || s.traps[name] == "" {
			continue
		}
		waiting, fromASubstitution := 0, 0
		for _, other := range s.pending {
			if other == name {
				waiting++
			}
		}
		for _, o := range s.origins[name] {
			if o == originSubstitution {
				fromASubstitution++
			}
		}
		if waiting > fromASubstitution {
			return true, raised
		}
		if fromASubstitution > 0 {
			raised = true
		}
	}
	return false, raised
}
