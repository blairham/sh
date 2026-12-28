// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"sort"
	"syscall"

	"github.com/blairham/sh/syntax"
)

// Traps that are local to the function that set them.
//
// The seam is a moment and a store: the moment a `trap` command changes a
// condition, and a place on the running call to keep what it displaced. Which
// dialect asks for it, and on what grounds, is Semantics.FunctionLocalTraps —
// nothing here knows a shell's name or an option's.
//
// # Why the save is here and not at the call
//
// AtEveryFunctionCall gives a dialect the start of every body, which is the
// right moment for an option *table* — a copy of it is small, and the shell
// that scopes options restores one that moved before the line asking for the
// scoping. Traps are the other answer to the same-looking question, measured:
// a trap moved before that line is **not** restored, and a trap moved after
// the scoping is turned back off **is**. So the question is asked once per
// modification, at the modification, and a save taken at the entry would be
// answering a question nobody asked.
//
// That is also why the two options in the shell that has both are two
// mechanisms rather than one lever with two names, which the corpus pins from
// the other side as well: `localoptions` leaves a function's trap installed.
//
// # What a save holds
//
// The disposition, not the listing. A condition with no trap goes back to
// having none — measured, a signal sent after such a return kills the shell
// where the function's handler would have caught it — so "nothing was set" is
// a value here and not an absence, and an ignore (`trap '' INT`) is a third
// state that is neither.

// savedTrapState is one condition as it stood before a function displaced it.
type savedTrapState struct {
	// name is the canonical condition: a signal's name, or a
	// pseudo-condition. EXIT never reaches here — see localizeTrap.
	name string
	// sig is the signal to arrange for again, meaningless for a
	// pseudo-condition.
	sig syscall.Signal
	// action is what was set: nil for nothing at all, and a pointer to the
	// empty string for an ignore.
	action *string
	// pseudo marks a condition the interpreter fires itself, which lives in
	// a slot of its own rather than in the signal table.
	pseudo bool
	// frame is where a pseudo-trap had been set, which decides where it
	// fires; inherited says it arrived across a subshell boundary rather
	// than being set on this side of one. Both travel with the action,
	// because putting the text back without them would restore a trap that
	// fires in the wrong places.
	frame     int
	inherited bool
	// ignoredInherited is the same question for a signal: an ignore this
	// runner inherited is listed differently from one it set itself.
	ignoredInherited bool
	// fname and decl are the function the handler was spelled as, where it
	// was one, and that function's definition: the empty name for a handler
	// written as an action, or for none.
	fname string
	decl  *syntax.FuncDecl
	// keptIn marks the one condition a keyword call's taken table leaves
	// standing: the caller's DEBUG trap. See
	// Runner.debugTrapAtTheReturnOfAKeywordCall.
	keptIn bool
}

// localizeTrap records what a condition holds, just before a `trap` command
// changes it, where the dialect scopes a function's traps to the call.
//
// Called for every condition of every modification, including a `trap -`
// reset — measured, a reset is localized like a set, and the displaced
// handler comes back at the return.
//
// Three things stop it, and each is a measured row rather than a guard:
//
//   - the dialect is not scoping traps, which is every shell's default;
//   - there is no function call to be local to. A trap set at the top level
//     stays set, and so does one a sourced file sets there;
//   - the condition is EXIT, which is scoped to the function in the shell
//     that has this option by a rule of its own — ExitTrapIsFunctionLocal,
//     which that shell spells as a *different* option, `posixtraps`.
//     Measured both ways: with `localtraps` on and with it off, an EXIT trap
//     set in a function fires at the return and the caller's comes back
//     either way, so this option is not what decides it. Leaving it out is
//     also what keeps the two mechanisms from racing — the restore below
//     runs before that one looks at whether this call installed a trap of
//     its own.
func (r *Runner) localizeTrap(name string, sig syscall.Signal) {
	r.localizeTrapHolding(name, sig, nil)
}

// localizeTrapHolding is localizeTrap for a modification that has already
// replaced the definition of the function the condition is spelled as:
// displaced is the body it held, kept in place of the one the table holds
// now. Nil means the table has not moved.
func (r *Runner) localizeTrapHolding(name string, sig syscall.Signal, displaced *syntax.FuncDecl) {
	if r.sem().FunctionLocalTraps != TrapsGoBackAtTheReturn || name == "EXIT" {
		return
	}
	sc := r.ownScope()
	if sc == nil {
		return
	}
	// First save wins: a body that moves the same condition twice goes back
	// to what it found rather than to what it set first. Measured.
	if _, done := sc.savedTraps[name]; done {
		return
	}
	if sc.savedTraps == nil {
		sc.savedTraps = map[string]savedTrapState{}
	}
	s := savedTrapState{name: name, sig: sig}
	// The function the handler is spelled as, where it is one: the two
	// spellings are one slot, so what comes back at the return is the
	// function as well as the call of it. Measured 2026-10-02 on zsh 5.9.2,
	// under `setopt localtraps` in f:
	//
	//	TRAPINT() { print O }; f() { TRAPINT() { print N } }; f; trap
	//	        lists O's body
	//	f() { TRAPINT() { print I } }; f; functions TRAPINT
	//	        finds nothing: the function goes with the trap
	//	TRAPINT() { print O }; f() { trap 'print T' INT }; f; trap
	//	        lists O's body, the function defined again
	if fname := r.trapFuncs[name]; fname != "" {
		s.fname, s.decl = fname, r.funcs[fname]
		if displaced != nil {
			s.decl = displaced
		}
	}
	if slot := r.pseudoTrapSlot(name); slot != nil {
		s.pseudo, s.action = true, *slot
		s.frame, s.inherited = r.pseudoTrapOrigin(name)
	} else if action, ok := r.trapTable()[name]; ok {
		s.action = &action
		s.ignoredInherited = r.inheritedIgnored[name]
	}
	sc.savedTraps[name] = s
}

// ownScope is the innermost function scope *this* runner pushed, or nil.
//
// A subshell is a clone that shares the scope stack it was made inside, so
// asking for the innermost scope alone would hand a `( … )` written in a
// function body the caller's scope to write on. That is not a tidiness
// point: a subshell starts with the parent's handled traps back at their
// defaults, so a save taken there records "nothing was set" for a condition
// the parent is handling, and the parent's return would then clear a trap it
// never touched. Measured, `trap 'echo O' USR1; f() { ( trap 'echo S' USR1 )
// }; f; trap` still lists the outer trap.
func (r *Runner) ownScope() *scope {
	if len(r.scopes) == 0 {
		return nil
	}
	sc := r.scopes[len(r.scopes)-1]
	if sc.owner != r {
		return nil
	}
	return sc
}

// pseudoTrapOrigin is where a pseudo-condition's trap was set and whether it
// arrived from outside a subshell — the two records that travel with the
// action.
func (r *Runner) pseudoTrapOrigin(name string) (frame int, inherited bool) {
	switch name {
	case "ERR":
		return r.errTrapFrame, r.errTrapInherited
	case "DEBUG":
		return r.debugTrapFrame, r.debugTrapInherited
	case "RETURN":
		return r.returnTrapFrame, r.returnTrapInherited
	}
	return 0, false
}

// setPseudoTrapOrigin puts those two records back.
func (r *Runner) setPseudoTrapOrigin(name string, frame int, inherited bool) {
	switch name {
	case "ERR":
		r.errTrapFrame, r.errTrapInherited = frame, inherited
	case "DEBUG":
		r.debugTrapFrame, r.debugTrapInherited = frame, inherited
	case "RETURN":
		r.returnTrapFrame, r.returnTrapInherited = frame, inherited
	}
}

// restoreLocalTraps puts back everything this call displaced.
//
// Unconditional: the question was asked and answered at each modification,
// and nothing is asked again here. Measured, and it is where this parts
// company with the option table the same shell scopes — that one is asked at
// the *return*, so a body that stops asking for the scoping keeps what it
// moved, while a body that stops asking for *this* still has its traps put
// back.
func (r *Runner) restoreLocalTraps(sc *scope) {
	debugNow := r.debugTrap
	if sc.trapTableWasTaken {
		r.emptyTheTrapTable(sc.savedTraps)
	}
	for _, name := range sortedTrapNames(sc.savedTraps) {
		s := sc.savedTraps[name]
		r.restoreTrapFunction(s.name, s.fname, s.decl)
		if s.keptIn {
			r.debugTrapAtTheReturnOfAKeywordCall(s, debugNow)
			continue
		}
		if s.pseudo {
			*r.pseudoTrapSlot(s.name) = s.action
			r.setPseudoTrapOrigin(s.name, s.frame, s.inherited)
			continue
		}
		// Through the same door a `trap` command writes, so an arrangement
		// with the operating system is made and unmade the same way: what
		// comes back is the disposition and not only what a listing shows.
		r.trapSignal(s.name, s.sig, s.action)
		if s.ignoredInherited && r.inheritedIgnored != nil {
			r.inheritedIgnored[s.name] = true
		}
	}
}

// sortedTrapNames orders the restore, so a run that puts several conditions
// back does it the same way twice.
func sortedTrapNames(m map[string]savedTrapState) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Traps that are the *call's* rather than the caller's.
//
// The shell that keys the scoping on the definition form does not save one
// condition as the body moves it: it hands a `function name { … }` call a
// trap table of its own, empty, and gives the caller's back at the return.
// Measured 2026-09-16 on AT&T 93u+ 2012-08-01, a script file under `env -i
// PATH=/usr/bin:/bin LC_ALL=C` with stdin from /dev/null —
//
//	trap 'echo O' USR1; trap 'echo B' EXIT
//	function o { trap -p USR1; trap -p EXIT; trap; echo .; }
//	o; trap
//
// writes nothing but the `.` inside the call and lists both traps after it,
// so neither is *visible* there, let alone installed. The half that says
// "installed" rather than "listed" is the one below it: `trap 'echo O' USR1;
// function q { echo mark1; kill -USR1 $$; echo mark2; }; q; echo mark3`
// writes `mark1` and `mark3` in four runs out of four — the signal found no
// handler, the rest of the body did not run, and the caller's handler was not
// reached either. That the call ends there and the shell does not is the
// shell catching a signal it has ever had a trap for: see keywordcalldeath.go
// (#7156).
//
// That model explains every row the per-modification save explains and two it
// does not, which is why this is where the shell's answer lives.
//
// # An ignore stays
//
// What the call is not given is the caller's *handlers*. An ignore is not one
// of those, and it stays in the call's table: the manual says it is the
// caught traps that are reset in such a function, and measured 2026-11-01 on
// ksh93u+, each shell in a session of its own —
//
//	trap '' TERM; function f { kill -TERM $$; echo inf; }; f; echo "after $?"
//	        inf, after 0, exit 0
//	trap '' TERM; function f { /bin/sleep 3; echo inf; }; f; echo "after $?"
//	        inf, after 0, exit 0, with TERM from another process 0.5 s in
//	trap '' TERM; function f { trap; }; f
//	        trap -- '' TERM
//
// so the signal is still ignored in the call, and listed there. It is still
// the caller's to have back: a body that moves it — `trap - TERM`, or a
// handler — leaves `trap -- '' TERM` standing after the return. This shell
// reset it with the handlers, and died of TERM in the first two (#7157).

// takeTheTrapTable hands a call a trap table of its own, recording what it
// displaced for the return. Signals and pseudo-conditions here; EXIT is taken
// at the same moment in callFunction, where the value it has to put back is
// already on the stack.
func (r *Runner) takeTheTrapTable(sc *scope) {
	if r.sem().FunctionLocalTraps != TrapsGoBackAtTheReturnOfAKeywordFunction || !sc.keyword {
		return
	}
	sc.trapTableWasTaken = true
	if sc.savedTraps == nil {
		sc.savedTraps = map[string]savedTrapState{}
	}
	for _, name := range pseudoTrapNames {
		slot := r.pseudoTrapSlot(name)
		if slot == nil || *slot == nil {
			continue
		}
		s := savedTrapState{name: name, pseudo: true, action: *slot}
		s.frame, s.inherited = r.pseudoTrapOrigin(name)
		if name == "DEBUG" {
			// The caller's DEBUG trap stays with the call. See
			// Runner.debugTrapAtTheReturnOfAKeywordCall.
			s.keptIn = true
			sc.savedTraps[name] = s
			continue
		}
		sc.savedTraps[name] = s
		*slot = nil
	}
	for _, name := range sortedTrapTableNames(r.trapTable()) {
		sig, ok := trappableSignals[name]
		if !ok {
			continue
		}
		action := r.trapTable()[name]
		sc.savedTraps[name] = savedTrapState{
			name: name, sig: sig, action: &action,
			ignoredInherited: r.inheritedIgnored[name],
		}
		if action == "" {
			// An ignore, which the call keeps: saved all the same, so that a
			// body that moves it has it put back at the return.
			continue
		}
		// Through the same door a `trap -` writes, so the arrangement with
		// the operating system is unmade the way the restore makes it again.
		r.trapSignal(name, sig, nil)
	}
}

// emptyTheTrapTable clears whatever the body set, which the restore needs
// before it puts the snapshot back: a condition the call raised that the
// caller never had is not in the snapshot at all, and leaving it would be the
// call's trap outliving the call. Measured — with no outer handler, `function
// g { trap 'echo I' USR1; }; g; kill -USR1 $$` kills the shell.
//
// Except an ignore the call kept and still holds, which the restore would only
// put back: clearing it first would leave the signal at its default for the
// moment between the two.
func (r *Runner) emptyTheTrapTable(saved map[string]savedTrapState) {
	for _, name := range pseudoTrapNames {
		if slot := r.pseudoTrapSlot(name); slot != nil {
			*slot = nil
		}
	}
	table := r.trapTable()
	for _, name := range sortedTrapTableNames(table) {
		sig, ok := trappableSignals[name]
		if !ok {
			continue
		}
		if s, kept := saved[name]; kept && s.action != nil && *s.action == "" && table[name] == "" {
			continue
		}
		r.trapSignal(name, sig, nil)
	}
}

// pseudoTrapNames is the conditions the interpreter fires itself, in one
// place so the two walks above cannot come to disagree about the list.
var pseudoTrapNames = [...]string{"DEBUG", "ERR", "RETURN"}

// sortedTrapTableNames is the table's keys in a settled order, and a copy —
// both walks above write to the table they are reading.
func sortedTrapTableNames(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
