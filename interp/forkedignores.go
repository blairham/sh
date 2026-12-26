// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "syscall"

// What a forked boundary does with the ignores it arrives with, in the one
// dialect that treats them as a process does a signal ignored on entry.
//
// A pipeline element and a background job are forks: the ignores they come
// with are dispositions they started under rather than entries anybody set
// on their side. Measured 2026-12-25 on ksh93u+ under `-c`, each shell in a
// process group of its own (#7564), the two halves of that are:
//
//	trap '' TERM; (trap 'echo t' TERM; trap) & wait      trap -- '' TERM
//	trap '' TERM; { trap 'echo t' TERM; trap; } | cat     trap -- '' TERM
//	(trap 'echo y' INT; trap) & wait                      trap -- '' INT
//	trap '' TERM; (trap 'echo t' TERM; trap)              trap -- 'echo t' TERM
//	trap '' TERM; : | { trap 'echo t' TERM; trap; }       trap -- 'echo t' TERM
//
// — a trap set on one stays an ignore, in the forks and not in `( … )`, a
// substitution or the element running in the shell — and
//
//	trap '' USR1; (trap) & wait                           nothing
//	trap '' USR1; (trap 'echo t' TERM; trap) & wait       trap -- 'echo t' TERM
//	trap '' USR1; (trap 'echo t' USR2; trap) & wait       USR2's trap, then USR1's ignore
//	trap '' HUP; (trap 'echo t' TERM; trap) & wait        TERM's trap, then HUP's ignore
//	trap '' HUP; (trap x USR2; trap - USR2; trap) & wait  HUP's ignore
//
// — the listing shows an inherited ignore only for a signal numbered at or
// below the highest one a trap has been set for on this side, reset since
// or not. bash 5.3.20, bash 3.2.57, dash and BusyBox ash list every
// inherited ignore and run the trap set over one; zsh is its own two axes.

// inForkedTrapBoundary reports whether this runner stands behind a pipeline
// element's or a background job's boundary.
func (r *Runner) inForkedTrapBoundary() bool {
	return r.forkedTrapBoundary || r.asyncIgnoresInterrupts
}

// noteTrappedSignal raises the mark the listing of inherited ignores reads.
func (r *Runner) noteTrappedSignal(sig syscall.Signal) {
	if sig > r.highestTrappedSignal {
		r.highestTrappedSignal = sig
	}
}

// keepsTheArrivedIgnore reports whether a handler set for name, behind a
// forked boundary, leaves the signal ignored instead. The ignores it is
// about are the ones the boundary was crossed with: an inherited one, and
// the INT and QUIT ignores of an asynchronous list without job control. See
// Semantics.ForkedTrapKeepsAnArrivedIgnore.
func (r *Runner) keepsTheArrivedIgnore(name string) bool {
	if !r.inForkedTrapBoundary() {
		return false
	}
	arrived := r.inheritedIgnored[name]
	if !arrived && r.asyncIgnoresInterrupts && !r.ownsItsInterruptIgnores {
		_, set := r.traps[name]
		arrived = !set && (name == "INT" || name == "QUIT")
	}
	return arrived && r.ask(r.sem().ForkedTrapKeepsAnArrivedIgnore,
		"a trap set behind a forked boundary over an ignore it arrived with")
}

// listsTheInheritedIgnore reports whether the bare listing shows an ignore
// this runner inherited, in the dialects that do not hide every one of them.
// See Semantics.ForkedListingShowsIgnoresUpToItsHighestTrap.
func (r *Runner) listsTheInheritedIgnore(name string) bool {
	if !r.inForkedTrapBoundary() {
		return true
	}
	if trapConditionSignal(name) <= r.highestTrappedSignal {
		return true
	}
	return !r.ask(r.sem().ForkedListingShowsIgnoresUpToItsHighestTrap,
		"a forked boundary listing an inherited ignore only up to its highest trap")
}
