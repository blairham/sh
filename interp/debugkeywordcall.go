// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// debugTrapAtTheReturnOfAKeywordCall puts the DEBUG trap right as a
// `function`-form call returns, in the dialect that hands such a call a trap
// table of its own. The caller's DEBUG trap is the one condition that table
// does not take: the call fires it and lists it. now is the trap as the body
// left it.
//
// **Whether the body moved the trap decides what the caller gets back.**
// Measured 2026-12-28 on ksh93u+ 2012-08-01, `-c`, five runs a row, every run
// identical (#8001):
//
//	trap "echo T" DEBUG; function f { echo in; }; f; echo out
//	        T T in T out: fired inside, and still set after
//	trap "echo T" DEBUG; function f { trap -p DEBUG; }; f
//	        T T 'echo T': listed inside
//	trap "echo T" DEBUG; function f { trap "echo U" DEBUG; echo in; }; f; echo out
//	        T T U in out, and `trap -p DEBUG` then lists ''
//	function f { trap "echo T" DEBUG; echo in; }; f; echo out; trap -p DEBUG
//	        T in out, and nothing listed
//
// So a body that leaves the trap alone hands the caller's back, and one that
// sets it leaves the caller an empty action, or no trap where it had none. The
// POSIX-form call is not a scope for traps and is not asked: `f() { trap
// "echo U" DEBUG; }` replaces the shell's trap for good.
func (r *Runner) debugTrapAtTheReturnOfAKeywordCall(s savedTrapState, now *string) {
	switch {
	case now == s.action:
		r.debugTrap = s.action
		r.setPseudoTrapOrigin(s.name, s.frame, s.inherited)
	case s.action != nil:
		empty := ""
		r.debugTrap = &empty
	default:
		r.debugTrap = nil
	}
}
