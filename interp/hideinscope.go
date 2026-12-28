// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "strings"

// The hide-in-scope attribute: `typeset -h` and `typeset +h`.
//
// A shell that ties `PATH` to `path` — see tiedscalar.go — has to answer what
// a *local* declaration of one of those names means. Two readings are
// available and both are wanted by real scripts: the local is still the
// special parameter, so writing it moves the search path for the duration of
// the call, or the local is an ordinary parameter that merely happens to be
// spelled `PATH` and the tie goes on operating on the outer cell. `-h` is the
// letter that picks the second reading and `+h` picks the first back.
//
// Measured 2026-09-09 against zsh 5.9.2 with `-f` and a two-entry `PATH`,
// which is the shell in the panel with the letter. Six rows, and the last two
// are the ones that make `+h` more than a letter taken and dropped:
//
//	f(){ local    PATH=/x; print ${path[*]} }   → /x            (tied)
//	f(){ local +h PATH=/x; print ${path[*]} }   → /x            (tied)
//	f(){ local -h PATH=/x; print ${path[*]} }   → /bin /usr/bin (detached)
//	typeset -h PATH; PATH=/x; print ${path[*]}  → /x            (tied)
//	typeset -h PATH; f(){ local    PATH=/x; … } → /bin /usr/bin (detached)
//	typeset -h PATH; f(){ local +h PATH=/x; … } → /x            (tied)
//
// Three facts are in those rows.
//
//   - **It is an attribute of a binding, and what it governs is the binding
//     in front of it.** Row four sets it at the top level and rows five and
//     six are a *later* function reading it: a plain `local` with no `h` of
//     its own is detached because the binding it displaced carried the
//     letter. So it lives in a map on the runner beside the other attributes
//     of a name, and not in declareFlags alone.
//
//     The shadow's own binding is a fresh one and carries nothing, which is
//     measured rather than reasoned from and is where this file used to say
//     "an attribute of the name". zsh 5.9.2, 2026-09-13:
//
//	typeset -h v=1;  ${(t)v}                     scalar-hide
//	f(){ local    v=2; print ${(t)v} }; f        scalar-local
//	f(){ local -h v=2; print ${(t)v} }; f        scalar-local-hide
//
//     Row two is the one that says so: the behavior is inherited and the
//     *word* is not, so a shadow that kept the attribute described itself
//     with a letter the shell never writes there. What the scope records at
//     the shadow is therefore the answer and not the attribute — see
//     shadowIsHidden, which every consumer of the letter goes through.
//
//   - **It detaches only where a local stands.** Row four is the control that
//     says so: the attribute is set and the global `PATH` goes on driving
//     `path` regardless. What the letter suppresses is the *specialness of a
//     shadow*, which is why tieDetached asks both questions and not one.
//
//   - **`+h` is not the absence of `-h`.** Rows two and six are the same
//     command and only the second changes an answer, because only there was
//     there an inherited attribute to take off. A `+h` that merely parsed and
//     did nothing would pass row two and fail row six.
//
// **`unset` does not forget it.** This file used to say the opposite —
// "`typeset -h PATH; unset PATH; PATH=/y` leaves a later `local PATH` tied
// again" — and the reading could not have come from the shell: the letter is
// visible only over one of the shell's *own* ties (see tielocal.go), and this
// engine's `unset` of such a name forgot the tie as well, so the name that
// came back was untied whether or not it had kept the letter and both answers
// looked identical. Fixing the tie (#1631) made the row measurable, and zsh
// 5.9.2 keeps the letter: after that very line a `local PATH=/z` still leaves
// `path` holding `/y`, and only `typeset +h PATH` puts the tie back in a
// local's reach. clearAttributes says so, with the four rows.
//
// **It detaches a produced parameter as well as a tie**, and that is the
// second thing it means rather than a second letter. A name the shell
// *produces* — `ARGC`, or any of the thirty parameters a zsh module
// registers, all of which carry `hide` from the module — reads back the
// shell's own value through a plain shadow, and a hidden shadow is an
// ordinary parameter holding whatever the declaration wrote. Measured
// 2026-09-13, zsh 5.9.2, `env -i PATH=/usr/bin:/bin` with a scratch `HOME`,
// `ZDOTDIR` and `HISTFILE`, over a script file with the modules loaded:
//
//	f(){ local    ARGC;   print $ARGC }          0    the produced value
//	f(){ local    ARGC=5; … }                    f: read-only variable: ARGC
//	f(){ local -h ARGC=5; print $ARGC }          5
//	f(){ local -h ARGC=5; print ${(t)ARGC} }     scalar-local-hide
//	f(){ local parameters; print "$parameters" } (an empty line)
//	f(){ local parameters; print ${(t)parameters} }  scalar-local
//	f(){ local EPOCHSECONDS=5; print $EPOCHSECONDS } 5
//	f(){ local +h EPOCHSECONDS=5; … }            f: read-only variable: …
//
// Rows four and six are what says the *producer* is gone and not merely the
// freeze: the kind and the `special` word are both read off the produced
// tables, so a shadow that lifted the freeze alone would still describe as
// `integer-…-special` and still answer the shell's value. Row eight is the
// control on the other side, since `EPOCHSECONDS` carries `hide` from its
// module and `+h` is the only thing asking for the second view back.
//
// This half was described and not wired for as long as the word was right
// (#2552, #2586): `hideInScope` reached a tie and nothing else, so
// `local parameters` read the whole table and `local EPOCHSECONDS=5` read the
// clock. suspendProducer is the wiring, and it is per-scope for the reason
// the freeze is — the name is the shell's own again the moment the call
// returns.
//
// No listing shows it. `typeset -h v=1; typeset -p v` is `typeset v=1` there,
// and `typeset -p PATH` after `typeset -h PATH` still writes the tie — so
// declareprint asks nothing about this and the letter is invisible except
// through the behavior above.
//
// One shell in the panel spells the letter with this meaning, so it is a
// letter rather than an axis, the way `-H`, `-U` and `-T` are: bash 5.3 and
// bash 3.2 answer `+h: invalid option` under `local`, `typeset` and
// `declare` alike, dash has no `typeset` and reads `local +h` as a bad
// variable name, and ksh93's `-h` is a wholly different attribute that does
// not detach anything. The dialect that has it says so in
// Semantics.DeclareOptions, LocalOptions and IntegerOptions; every other
// dialect goes on refusing the letter by name.

// setHideInScope records or forgets the attribute for a name. It is a
// separate step from applyAttributes because it has to run *after* the
// declaration takes its shadow: the scope saves the outer state at that
// moment, and applying the letter first would leave the scope saving the
// attribute this very declaration had just added and putting it back forever.
//
// And it runs *before* the value, which is what makes the `+h` row below a
// refusal rather than an assignment — see the caller in declarebuiltin.go.
func (r *Runner) setHideInScope(name string, f *declareFlags) {
	if !f.hideNamed {
		// Nothing written, so the name keeps whatever it carries — which is
		// what makes the inheritance in rows five and six of the table above
		// happen by itself rather than by copying anything.
		return
	}
	if !f.hide {
		r.attrClear(name, attrHideInScope)
		r.shadowStopsHiding(name)
		return
	}
	r.attrSet(name, attrHideInScope)
	r.shadowStartsHiding(name)
}

// dropHideInScope takes the letter off a name without a declaration having
// written a plus, which is what a construct that *starts a name over* needs.
//
// Its own name rather than a `setHideInScope` with a made-up `declareFlags`,
// because the two say different things: that one is "this line wrote `+h`"
// and this is "whatever this name carried is not this binding's any more".
// `typeset -T` is the caller — see [Runner.declareTie], where a tie drops
// every attribute either half was carrying — and the seam is shared so that
// the shadow's record is corrected the one way rather than two.
func (r *Runner) dropHideInScope(name string) {
	if hidden := r.attrHas(name, attrHideInScope); !hidden {
		return
	}
	r.attrClear(name, attrHideInScope)
	r.shadowStopsHiding(name)
}

// watchHiddenKinds is watchDeclarationKinds for a bare assignment, which can
// retype a name only by storing to it: it records the kind a hidden name held
// when the assignment started, at the moment the first store to that name is
// announced, and endHiddenWatch, handed what this returns, forgets the
// attribute of every name whose kind the assignment changed. It reports
// false, and watches nothing, where nothing is hidden or where the line writes
// the letter itself.
//
// The same answer taking the kind of every hidden name gives, from the names
// the line actually wrote rather than from every name carrying the attribute
// — and that difference is the whole of why it exists. The rule was written for a shell
// where the attribute is rare, and one dialect registers some forty of its own
// parameters with it before a script runs, so every assignment in a session
// of it took the kind of all forty twice: about four microseconds an
// assignment, and roughly 70ms of an interactive start on the maintainer's
// real configuration (2026-10-05). A name the line never wrote has the kind
// it started with, so leaving it out changes no answer.
//
// The claim this rests on is that a bare assignment retypes a name only by
// storing to it, and every store says which name before it moves anything —
// setVarAs, storeArray, markIndexed, markAssoc and setAssocElemAs, the stores
// compoundVariableRetyped hangs off, each call noteHiddenWrite on entry. The
// target is recorded up front as well, through any reference it names, since
// the value is expanded first. A value can write other names — `${v::=x}`, an
// arithmetic `y = 1` — and those arrive through the same stores. A
// declaration is not covered, because its letters retype a name without
// storing to it (`typeset -i v`); it has watchDeclarationKinds.
//
// Nested, the inner watch hands the outer one what it saw: a name the outer
// had not seen yet was unwritten until the inner started, so the kind the
// inner recorded is the kind it held when the outer did.
func (r *Runner) watchHiddenKinds(target string) (hiddenWatch, bool) {
	if r.hideLetterWritten || r.attrLen(attrHideInScope) == 0 {
		return hiddenWatch{}, false
	}
	w := hiddenWatch{outer: r.hideKindsWatched, outerOn: r.hideWatching}
	r.hideKindsWatched, r.hideWatching = nil, true
	if target != "" {
		// The name the assignment is written to, through whatever reference
		// it names, before anything is expanded: the store for it is the
		// last thing the line does, and the value's expansion comes first.
		resolved, _, _ := r.namerefWalk(target)
		r.noteHiddenWrite(resolved)
	}
	return w, true
}

// watchDeclarationKinds starts the watch a declaration line's kind changes are
// read from, for the rule kindChangeForgetsTheHide states: the kind a hidden
// name held when the line started, for every name the line can retype.
//
// The names come from attrHideInScope and not from shadowIsHidden, and that is
// the whole of what keeps this about the binding in front of the line: a
// shadow deletes the entry and records the answer in the scope instead, so a
// deeper function's declaration of the same name finds nothing here to
// forget. Measured 2026-09-27 on zsh 5.9.2, and the rows are the reason:
//
//	f(){ typeset -h v; g }; g(){ typeset -a v }   f's `v` is still hidden
//	typeset -h v; f(){ typeset -a v }             the global is still hidden
//
// A line that writes `-h` itself is exempt and watches nothing, for the reason
// kindLetterReplacesWhatTheNameWas gives for its own rule: what a kind change
// forgets is what the name was carrying *before* the line, never what the
// line writes. `f(){ typeset -h v; typeset -h v=(a b) }` is
// `array-local-hide` in the reference, and so is the `-h -a` spelling.
//
// The names a declaration can retype without storing to them are its
// operands, so those are what the watch is seeded with, and the stores the
// line makes are noted as they are for a bare assignment. This used to take
// the kind of every hidden name instead, and one dialect registers some forty
// of its own parameters with the attribute, so every `local` and `typeset`
// line in it asked for eighty kinds to find out about the one or two names it
// declared — about a sixth of what a declaration cost there (#6373). A name
// the line neither names nor stores to keeps the kind it had, so leaving it
// out changes no answer.
//
// Both halves of an operand's tie are noted as well, because the reference
// can move the other half's kind: measured 2026-10-11 on zsh 5.9.2,
// `typeset -T FOO foo; typeset -i FOO` unties the pair and leaves `foo`
// unset, so a declaration of one half is a declaration that retypes the
// other. This shell keeps the tie there today (#6387), and a special half
// refuses the letter outright (`can't change type of a special parameter`)
// in both, so the partner is noted for the day the untie lands rather than
// for anything it changes now.
//
// A line whose operands are not names — a pattern, a function, a tie being
// made — falls back to every hidden name, which is the old answer and costs
// what it did; and so does any line while
// a reference stands anywhere, since a letter on a reference retypes the
// name it is aimed at rather than the operand. No dialect has both the
// attribute and references today, so that branch keeps the old answer
// rather than guessing at an unmeasured one.
func (r *Runner) watchDeclarationKinds(args []string, f declareFlags) (hiddenWatch, bool) {
	if r.hideLetterWritten || r.attrLen(attrHideInScope) == 0 {
		return hiddenWatch{}, false
	}
	w, _ := r.watchHiddenKinds("")
	if f.matching || f.matchNames || f.mapping || f.function || f.funcNames || f.tie || len(r.nameref) > 0 {
		for name := range r.attrNames(attrHideInScope) {
			r.noteHiddenWrite(name)
		}
		return w, true
	}
	for _, a := range args {
		name := r.operandName(a)
		name = strings.TrimSuffix(name, "+")
		if base, _, ok := strings.Cut(name, "["); ok {
			name = base
		}
		r.noteHiddenWrite(name)
		if t, ok := r.tieOf(name); ok {
			r.noteHiddenWrite(t.scalar)
			r.noteHiddenWrite(t.array)
		}
	}
	return w, true
}

// storeForgetsARetypedHide starts the watch kindChangeForgetsTheHide reads
// around one store a builtin or an expansion makes into name, and returns
// what ends it — a bare assignment's rule, at the routes that store without
// being one. Measured 2026-10-15 on zsh 5.9.2, `-f`, `env -i
// PATH=/usr/bin:/bin`, `-c` and a script file alike (#6649):
//
//	f(){ local -h v; set -A v x; ${(t)v} }          array-local
//	f(){ local -h v; set +A v x; … }                array-local
//	f(){ local -h v; read -A v <<< x; … }           array-local
//	f(){ local -h v; zparseopts -a v a; … }         array-local
//	f(){ local -h v; zparseopts -A v a; … }         association-local
//	f(){ local -h v; : ${(A)v::=x}; … }             array-local
//	f(){ local -h -a v; read v <<< x; … }           scalar-local
//	f(){ local -h -a v; printf -v v %s x; … }       scalar-local, and so for
//	                                                `print -v` and `getopts`
//	f(){ local -h -a v; : ${v::=x}; … }             scalar-local
//	f(){ local -h -a v; for v in x; do :; done; … } scalar-local
//
// and the controls keep the word, because the kind stands: `local -h -a v;
// set -A v x` and `local -h v=(a b); set +A v x` are `array-local-hide`,
// `local -h -A v; zparseopts -A v a` is `association-local-hide`, and `local
// -h -i v; read v <<< x` is `integer-local-hide`. Every one of these kept the
// word here until each route asked, since only a bare assignment and a
// declaration did.
//
// The returned func is a shared no-op where nothing is hidden, so a store in a
// dialect without the letter allocates nothing for the question.
func (r *Runner) storeForgetsARetypedHide(name string) func() {
	w, on := r.watchHiddenKinds(name)
	if !on {
		return noHiddenWatch
	}
	return func() { r.endHiddenWatch(w) }
}

func noHiddenWatch() {}

// hiddenWatch is what a watch started by watchHiddenKinds puts back when it
// ends: the enclosing watch, if there was one. A value rather than a closure
// so that ending it allocates nothing.
type hiddenWatch struct {
	outer   map[string]ParameterKind
	outerOn bool
}

// endHiddenWatch ends a watch, forgetting the attribute of every name whose
// kind the watched line changed, and hands what it saw to the enclosing one.
func (r *Runner) endHiddenWatch(w hiddenWatch) {
	was := r.hideKindsWatched
	r.hideKindsWatched, r.hideWatching = w.outer, w.outerOn
	if w.outerOn {
		for name, kind := range was {
			if _, seen := r.hideKindsWatched[name]; seen {
				continue
			}
			if r.hideKindsWatched == nil {
				r.hideKindsWatched = map[string]ParameterKind{}
			}
			r.hideKindsWatched[name] = kind
		}
	}
	r.kindChangeForgetsTheHide(was)
}

// noteHiddenWrite is the store's half of watchHiddenKinds: the kind a hidden
// name holds just before the first store to it in the watched line.
func (r *Runner) noteHiddenWrite(name string) {
	if !r.hideWatching || !r.attrHas(name, attrHideInScope) {
		return
	}
	if _, seen := r.hideKindsWatched[name]; seen {
		return
	}
	if r.hideKindsWatched == nil {
		r.hideKindsWatched = map[string]ParameterKind{}
	}
	r.hideKindsWatched[name] = r.parameterKind(name)
}

// kindChangeForgetsTheHide takes the hide attribute off every name whose kind
// the line just run changed.
//
// The attribute belongs to the *kind* the name had when it was written, and a
// name that becomes something else is not carrying it any more. Measured
// 2026-09-27 on zsh 5.9.2 under `-f` from a script file with `env -i
// PATH=/usr/bin:/bin`, one run per row:
//
//	f(){ typeset -h v; v=(p q);       ${(t)v} }   array-local
//	f(){ typeset -h v; typeset v=(p q); …    }   array-local
//	f(){ typeset -h v; typeset -a v;  ${(t)v} }   array-local
//	f(){ typeset -h v; typeset -i v;  ${(t)v} }   integer-local
//	f(){ typeset -h -i v; typeset +i v; …    }   scalar-local
//	f(){ typeset -h -a v; typeset -i v; …    }   integer-local
//	f(){ typeset -h -a v; v=str;      ${(t)v} }   scalar-local
//
// **The kind, not the array**, and rows five and six are what say so: the
// word goes when the name becomes a *scalar* again and when one non-container
// kind replaces another, neither of which "it became an array" reaches. The
// issue this closes was written around the array rows alone (#4901).
//
// The controls are the other half and they are every letter that is not a
// kind: `typeset -h v; typeset -x v` is `scalar-local-export-hide`, and so
// are the `-U`, `-r` and `-l` spellings — the attribute stands wherever the
// kind does. `typeset -h -F v; typeset -E v` keeps it too, both letters
// naming the one float kind.
//
// Only the attribute, and never the shadow's own answer: a hidden shadow of
// one of the shell's own names stays an ordinary parameter after the kind
// moves under it. Measured, and it is what rules shadowStopsHiding out as the
// body here — `f(){ local -h ARGC=5; typeset -a ARGC; ${(t)ARGC} }` is
// `array-local` in the reference and not `array-local-special`, so the
// producer the letter suspended does not come back with the word.
func (r *Runner) kindChangeForgetsTheHide(was map[string]ParameterKind) {
	for name, kind := range was {
		if r.parameterKind(name) != kind {
			r.attrClear(name, attrHideInScope)
		}
	}
}

// unsetForgetsTheHide takes the hide word off a binding `unset` has just
// removed, unless the binding is the shell's own parameter.
//
// Measured 2026-10-16 on zsh 5.9.2, `-f`, under `env -i PATH=/usr/bin:/bin`,
// each name stored to again after the `unset` (#6741):
//
//	f(){ local -h v; unset v; v=x; ${(t)v} }          scalar-local
//	f(){ local -h -a v; unset v; v=x; ${(t)v} }       scalar-local
//	f(){ local -h HOME=3; unset HOME; HOME=4; … }     scalar-local
//	typeset -h v; unset v; v=x                        scalar
//	typeset -h WORDCHARS; unset WORDCHARS; WORDCHARS=x
//	                                                  scalar-hide-special
//	typeset -h PATH; unset PATH; PATH=/y              …-hide-special
//
// So the letter goes with any binding a script made — a hidden local of one
// of the shell's own names included — and stays on the shell's own. Only the
// attribute: the shadow's own record that it hides is the scope's, and it is
// what keeps the local an ordinary parameter afterwards — `f(){ local -h
// PATH=/q; unset PATH; PATH=/y; print $path }` writes the global `path`
// there. The same split kindChangeForgetsTheHide makes.
func (r *Runner) unsetForgetsTheHide(name string) {
	if !r.attrHas(name, attrHideInScope) {
		return
	}
	if r.shellOwnsTheName(name) && !r.localDescribesTheBinding(name) {
		return
	}
	r.attrClear(name, attrHideInScope)
}

// shellOwnsTheName is whether a name is the shell's own parameter, a half of
// one of the shell's own ties counted — `PATH` is both.
func (r *Runner) shellOwnsTheName(name string) bool {
	if r.wasTheShellsOwnParameter(name) {
		return true
	}
	t, tied := r.tieOf(name)
	return tied && t.special
}

// noteTheHideLetter records that the declaration being run writes `-h`, which
// is the exemption watchDeclarationKinds and watchHiddenKinds read.
//
// A mark on the runner rather than an argument, because a declaration's array
// value is stored by [Runner.assignOperands] *after* the builtin has returned:
// `typeset -h v=(a b)` retypes the name from outside the call that read the
// letter, and that store has no letters of its own to be exempted by. Set and
// not restored here for the same reason [Runner.privateDeclarationRan] is —
// the command that dispatched the builtin clears it beforehand and puts the
// enclosing answer back once the operands are written.
func (r *Runner) noteTheHideLetter(f declareFlags) {
	if f.hideNamed && f.hide {
		r.hideLetterWritten = true
	}
}

// shadowStartsHiding makes the shadow standing over a name a hidden one:
// an ordinary parameter that merely happens to be spelled like one of the
// shell's own.
//
// Two things come off, and they are the two halves of what the letter means.
//
//   - **The freeze**, where the shadow kept a produced parameter's. Measured:
//     `f(){ local -h ARGC=5; print $ARGC }` is `5` in zsh 5.9.2, against
//     `read-only variable: ARGC` for the same line without the letter.
//
//   - **The producer**, which is the half this used to leave standing. With
//     it in place the cell the declaration wrote was never read: the value
//     came from the shell, so `local EPOCHSECONDS=5` read the clock and
//     `local parameters` read the whole table where zsh reads `5` and an
//     empty line (#2586). Suspending it for the scope is what makes the
//     shadow an ordinary parameter rather than a second view — and it is why
//     `${(t)}` inside the shadow is `scalar-local` there and not
//     `association-local-hide-special`, since the kind and the `special`
//     word are both read off the produced tables.
//
// Only where a shadow was taken, which is the control on the other side:
// `typeset -h ARGC; ARGC=5` at the top level is `read-only variable: ARGC` in
// the same shell and `${(t)ARGC}` is still `integer-readonly-hide-special`,
// so the letter alone thaws nothing and suspends nothing. The scope has
// already recorded what to put back — see shadow, which writes recSavedReadonly
// before this runs.
func (r *Runner) shadowStartsHiding(name string) {
	if !r.localInTheInnermostScope(name) {
		return
	}
	sc := r.scopes[len(r.scopes)-1]
	sc.putRecord(recHiddenShadow, name, true)
	r.attrClear(name, attrReadonly)
	r.suspendProducer(sc, name)
}

// shadowStopsHiding is `+h` reaching a shadow that was already a hidden one,
// and it is not the absence of the line above: it puts the producer back and
// the freeze with it.
//
// Measured 2026-09-13, zsh 5.9.2, `env -i PATH=/usr/bin:/bin` with a scratch
// `HOME`, `ZDOTDIR` and `HISTFILE`, over a script file with `zsh/datetime`
// loaded — `EPOCHSECONDS` carries `hide` from its module, so a plain shadow
// of it is ordinary and `+h` is what asks for the second view back:
//
//	f(){ local    EPOCHSECONDS=5; print $EPOCHSECONDS }   5
//	f(){ local +h EPOCHSECONDS=5; print $EPOCHSECONDS }   f: read-only
//	                                                      variable: …
//	f(){ local +h parameters; print "$parameters" }       the whole table
//
// The second row is the one that says the freeze comes back: without it the
// declaration would take its value and print it, which is what this engine
// did. The third says the producer does — a `+h` that only re-froze would
// leave the name empty.
func (r *Runner) shadowStopsHiding(name string) {
	if !r.localInTheInnermostScope(name) {
		return
	}
	sc := r.scopes[len(r.scopes)-1]
	sc.putRecord(recHiddenShadow, name, false)
	r.resumeProducer(sc, name)
	// And the freeze the shadow displaced, on the terms freezeSurvivesAShadow
	// states: a produced parameter's survives its shadow and a script's does
	// not, so only the first comes back here.
	if sc.recordBit(recSavedReadonly, name) && r.DynamicParameter(name) {
		r.attrSet(name, attrReadonly)
	}
}

// shadowIsHidden reports whether the declaration standing over a name took a
// hidden shadow, which is the question every consumer of the letter actually
// asks.
//
// Not `r.attrHas(name, attrHideInScope)`, and the difference is the whole of why this
// exists: the attribute describes a *binding*, and the shadow's binding is a
// fresh one that carries the letter only if the declaration wrote it.
// Measured on zsh 5.9.2 — `typeset -h v=1` is `scalar-hide` and a plain
// `local v=2` inside a function is `scalar-local`, with no `hide` in the
// word, while `local -h v=2` is `scalar-local-hide`. So what governs the
// shadow is the attribute the *outer* binding carried, which the scope
// records at the shadow and this reads back.
//
// The innermost scope that shadowed the name answers, which is what lets a
// `+h` deeper in take the hiding off a name an outer scope hid; a name no
// scope has shadowed falls back to the binding's own attribute, so nothing
// changes at the top level.
func (r *Runner) shadowIsHidden(name string) bool {
	for i := len(r.scopes) - 1; i >= 0; i-- {
		if hidden, ok := r.scopes[i].boolRecord(recHiddenShadow, name); ok {
			return hidden
		}
	}
	return r.attrHas(name, attrHideInScope)
}

// tieDescribesTheBinding reports whether the tie a name carries is the
// *binding* a read reaches, which is what a type query writes `tied` for.
//
// The tie is kept per **name** — see Runner.tied — and that is right for the
// shell's own `PATH`/`path`, which is the name and the binding at once. It is
// wrong for a local that a hide-in-scope declaration stood in front of: that
// declaration makes an ordinary parameter which merely happens to be spelled
// like the shell's, and the pair it was spelled after is not its. Measured on
// zsh 5.9.2, 2026-09-27, under `-f` from a script file:
//
//	f(){ typeset -h path; print ${(t)path} }    scalar-local-hide
//	f(){ local   -h path; print ${(t)path} }    scalar-local-hide
//	f(){ private -h path; print ${(t)path} }    scalar-local-hide-special
//	f(){ private -h HOME; print ${(t)HOME} }    scalar-local-hide-special
//	f(){ private -h v;    print ${(t)v}    }    scalar-local-hide-special
//	typeset -h path;      print ${(t)path}      array-tied-hide-special
//
// The last row is the one that shapes this rather than the first three. At
// the top level the letter is an attribute and there is no shadow for it to
// detach, so the tie is still the binding's and the word still says so — the
// same "only where a shadow stands" the freeze half records in
// freezeSurvivesAShadow, and the reason this asks whether the half is
// shadowed at all first. Rows four and five are the controls that make this a
// statement about the *tie*: the shell's own untied name and an ordinary name
// are already right and stay right.
//
// The value either side of the word was already right and is untouched: the
// hidden local starts empty and the shell's own `path` is back at the return.
//
// ## And a script's tie is not inherited by a local at all
//
// The rows above are the *shell's* pairs, where it takes the `-h` letter to
// detach one. A tie a **script** made with `typeset -T` is detached by an
// ordinary local with no letter on it, and that is the second half of the
// same question rather than a rule of its own — measured 2026-09-27 on zsh
// 5.9.2 under `-f` from a script file:
//
//	typeset -T TT tt; f(){ typeset tt }        scalar-local
//	typeset -T TT tt; f(){ local   tt }        scalar-local
//	typeset -T TT tt; f(){ typeset -i tt }     integer-local
//	typeset -T TT tt; f(){ typeset -a tt }     array-local
//	f(){ typeset path }                        array-local-tied-special
//	f(){ typeset PATH }                        scalar-local-tied-special
//
// So the shell treats the eight pairs it hardwires differently from one a
// script makes, and a rule keyed on "a local over a tie is not tied" would
// get rows five and six wrong (#4854).
//
// **The question is asked of the half, not of the pair**, and that is
// measured rather than assumed — it is the row that decides how this is
// written:
//
//	typeset -T TT tt; f(){ typeset TT; print ${(t)tt} }    array-tied
//	typeset -T TT tt; f(){ typeset tt; print ${(t)tt} }    scalar-local
//
// The partner nothing shadowed is still tied, in the same call, under the
// same detached pair. So this cannot be [Runner.tieDetached], which answers
// for the tie as a whole and is right to: that predicate decides what an
// assignment *moves*, and moving is a property of the pair — `TT=q:r` inside
// that function leaves the caller's `tt` alone whichever half was shadowed.
// One predicate for both would have had to answer the narrower question with
// the wider one.
//
// The depth is what keeps a tie's own declaration from turning it off, and it
// is the same depth tieShadowedInItsScope reads for the same reason:
// `typeset -T` shadows both halves before recording the tie, so "is this half
// shadowed anywhere" answers yes for every function-local tie there is.
// Measured: `f(){ typeset -T TT tt; print ${(t)tt} }` is `array-local-tied`.
func (r *Runner) tieDescribesTheBinding(name string) bool {
	t, tied := r.tieOf(name)
	if !tied {
		return false
	}
	if t.wordless {
		// A join the shell maintains between two of its own specials, which
		// mirrors exactly as a tie does and carries none of the word:
		// `${(t)WATCH}` is `scalar-special` in zsh 5.9.2 where `${(t)PATH}`
		// is `scalar-tied-export-special`, measured in one run. See the
		// `wordless` field in interp/tiedscalar.go (#4907).
		return false
	}
	if !r.tieHalfShadowedInItsScope(t, name) {
		// Nothing of this half is displaced, so the tie is the binding's
		// whatever has happened to the other name.
		return true
	}
	if !t.special {
		// A script's pair, with a local standing over this half: an ordinary
		// parameter that merely happens to be spelled like one of the two.
		return false
	}
	// The shell's own, which a plain local still inherits — only the letter
	// that detaches the shadow takes the word off it.
	return !r.shadowIsHidden(name)
}

// tieHalfShadowedInItsScope is tieShadowedInItsScope asked of one half.
//
// Two functions rather than a parameter on one, because they answer different
// questions and the difference is measured: what an assignment *moves* is a
// property of the pair, and what a type query writes is a property of the
// half — see tieDescribesTheBinding for the row that splits them.
//
// The depth is the sibling's reading and is kept for that reason rather than
// for one of its own, which is worth saying plainly: no row separates it from
// a scan of every live scope here. A tie's own `typeset -T` leaves nothing
// saved under either name by the time a word is asked of it — measured
// 2026-09-27, `f(){ typeset -T TT tt; typeset -h TT; print ${(t)tt} }` and
// `f(){ typeset -T TT tt; typeset tt; print ${(t)tt} }` are both
// `array-local-tied` in zsh 5.9.2 and in this shell with either reading. It
// also keeps the slice in range where a tie outlives the scope it was made
// in, which is the half that is not a judgement.
func (r *Runner) tieHalfShadowedInItsScope(t tie, name string) bool {
	if t.depth >= len(r.scopes) {
		return false
	}
	for _, sc := range r.scopes[t.depth:] {
		if sc.shadowsValue(name) {
			return true
		}
	}
	return false
}

// hidesItsTie reports whether either half of a tie stands under a hidden
// shadow.
//
// Either half answers for both, and that is a choice worth naming. The shell
// with the letter keeps the *other* half tied to the outer cell — inside
// `local -h PATH=/x`, writing `path=(/q)` leaves the local `PATH` at `/x` and
// moves the caller's. This engine has one variable table and a stack of saved
// values, so "the outer cell" is not a thing an assignment can name; what it
// can do is decline to mirror at all, which agrees with that measurement on
// what the function sees and differs on what the caller is left holding. The
// narrower rule — suspending only the hidden half — would have disagreed on
// both, since `path=(/q)` would then have written the local `PATH` the
// declaration had just gone out of its way to detach.
//
// The *shadow* is the other half of the question and is asked in tielocal.go,
// where the scope a tie belongs to is worked out: the attribute alone
// detaches nothing, which is the second fact in the comment above.
func (r *Runner) hidesItsTie(t tie) bool {
	return r.shadowIsHidden(t.scalar) || r.shadowIsHidden(t.array)
}

// suspendedProducer is everything a hidden shadow took out of the produced
// tables, kept whole so that the scope's exit needs nothing to have been
// remembered elsewhere.
//
// The same shape [withdrawnParameter] keeps and for the same reason, and
// deliberately not the same type: a withdrawal is a *module selection*, it is
// per-runner and takes the readonly and hidden marks with it, where this is
// per-scope and leaves both to the scope's own records. Sharing one struct
// would have tied a scope's exit to what a `zmodload -F` had done.
type suspendedProducer struct {
	scalar      func(*Runner) string
	array       func(*Runner) []string
	assoc       func(*Runner) AssocArray
	element     func(*Runner, string) (string, bool)
	writeScalar func(*Runner, string)
	writeArray  func(*Runner, []string)
	writeAssoc  func(*Runner, string, string, bool)

	declaration ProducedDeclaration
	declared    bool
	// shellOwn is the mark a dialect puts on one of its *stored* parameters
	// — see Runner.MarkShellOwnParameter. It suspends with the producers
	// because the hide letter means the same thing for it: a local
	// declaration of the name is an ordinary parameter, and the word a type
	// query writes must say so. Measured 2026-09-26 on zsh 5.9.2 under `-f`,
	// `f(){ local dirstack; print ${(t)dirstack} }` is `scalar-local` there
	// and was `scalar-local-special` here (#4615).
	shellOwn bool
	// pipeStatus is set when the name was the pipeline record's — see
	// Runner.SetPipelineStatus. That record is not in the produced tables, so
	// it suspends here as well, or a plain local of the name is read through
	// the live record. Measured on bash 5.3 and 3.2, `f(){ local
	// PIPESTATUS=7; false; echo $PIPESTATUS; }` prints 7.
	pipeStatus bool
}

// suspendProducer takes a name out of the produced tables for as long as one
// scope's hidden shadow stands over it.
//
// Nothing happens for a name the shell does not produce, which is most of
// them: `typeset -h v=1` is an ordinary scalar with a letter on it, and the
// letter is visible there only through a tie.
func (r *Runner) suspendProducer(sc *scope, name string) {
	if sc.holds(recProducer, name) {
		return
	}
	if !r.DynamicParameter(name) && !r.shellOwn[name] {
		return
	}
	sc.saveSuspendedProducer(name, r.takeProducerAside(name))
}

// takeProducerAside takes a name out of the produced tables and hands back
// what it took, for whoever is going to put it back: a scope's hidden shadow
// above, or a call's own cell over a produced parameter — see
// Runner.restoreVar and savedVar.producer.
func (r *Runner) takeProducerAside(name string) suspendedProducer {
	own := r.shellOwn[name]
	p := suspendedProducer{
		shellOwn:    own,
		scalar:      r.producersAt(name),
		array:       r.arrayProducersAt(name),
		assoc:       r.assocProducersAt(name),
		element:     r.dynamicAssocElements[name],
		writeScalar: r.dynamicWriters[name],
		writeArray:  r.dynamicArrayWriters[name],
		writeAssoc:  r.dynamicAssocWriters[name],
	}
	p.declaration, p.declared = r.dynamicDeclarations[name]
	if name != "" && r.pipeStatusName == name {
		p.pipeStatus = true
		r.pipeStatusName = ""
		if p.declared && p.declaration.LocalArrayTakesTheRecord {
			r.pipeStatusLocal = name
		}
	}
	delete(r.shellOwn, name)
	r.producersDel(name)
	r.arrayProducersDel(name)
	r.assocProducersDel(name)
	delete(r.dynamicAssocElements, name)
	delete(r.dynamicWriters, name)
	delete(r.dynamicArrayWriters, name)
	delete(r.dynamicAssocWriters, name)
	delete(r.dynamicDeclarations, name)
	return p
}

// resumeProducer puts a suspended name back into every table it came out of.
func (r *Runner) resumeProducer(sc *scope, name string) {
	p, ok := sc.suspendedProducerOf(name)
	if !ok {
		return
	}
	r.putProducerBack(name, p)
	sc.dropRecord(recProducer, name)
}

// putProducerBack is the half of resumeProducer that touches the tables.
//
// The nil checks are the caller's half of the trap [putBack] records: a
// function read out of a map that has no such key is a *typed* nil, and
// registering one is a producer nothing can call.
func (r *Runner) putProducerBack(name string, p suspendedProducer) {
	if p.scalar != nil {
		r.producersPut(name, p.scalar)
	}
	if p.array != nil {
		r.arrayProducersPut(name, p.array)
	}
	if p.assoc != nil {
		r.assocProducersPut(name, p.assoc)
	}
	if p.element != nil {
		putBack(&r.dynamicAssocElements, name, p.element)
	}
	if p.writeScalar != nil {
		putBack(&r.dynamicWriters, name, p.writeScalar)
	}
	if p.writeArray != nil {
		putBack(&r.dynamicArrayWriters, name, p.writeArray)
	}
	if p.writeAssoc != nil {
		putBack(&r.dynamicAssocWriters, name, p.writeAssoc)
	}
	if p.declared {
		putBack(&r.dynamicDeclarations, name, p.declaration)
	}
	if p.shellOwn {
		r.MarkShellOwnParameter(name)
	}
	if p.pipeStatus {
		r.pipeStatusName = name
		r.pipeStatusLocal = ""
	}
}

// MarkHideInScope gives a name the hide-in-scope attribute from outside the
// package, which is how a dialect says that one of its *module* parameters is
// spelled the way the shell it models spells them.
//
// Distinct from [Runner.MarkHidden], and the pair is measured rather than
// assumed — see [ParameterAttributes.Hidden]. A module parameter in the shell
// this models carries both: `${(t)mapfile}` is
// `association-hide-hideval-special`, where `hideval` keeps the value out of a
// listing and `hide` is what makes `local mapfile` inside a function an
// ordinary parameter rather than a second view of the filesystem. A name given
// only one of them describes with only that word, so a dialect that set one
// and meant both would be telling a script switching on `${(t)…}` about the
// wrong letter (#2042).
//
// A dialect calls this while registering, which is the top level and has no
// scope — but it goes through the same seam the letter does rather than
// setting the map and stopping, because a second helper that does nearly the
// same thing is where the next fix lands in only one of them.
func (r *Runner) MarkHideInScope(name string) {
	r.attrSet(name, attrHideInScope)
	r.shadowStartsHiding(name)
}

// freezeSurvivesAShadow reports whether a declaration standing in front of a
// frozen name leaves it frozen.
//
// Ordinarily it does not: a local is a fresh binding, the freeze is displaced
// with the value, and `readonly z=1; f(){ local z=5; print $z }` is `5` in
// the shell that allows the shadow at all. That is the answer for a name a
// *script* froze, and it is the wrong answer for one the shell produces.
//
// Measured 2026-09-12, zsh 5.9.2, `env -i PATH=/usr/bin:/bin` with a scratch
// `HOME`, `ZDOTDIR` and `HISTFILE`, over a script file, with `ARGC` — a
// produced parameter this engine has marked readonly since the name was
// added:
//
//	f(){ local ARGC=5; print $ARGC }     f: read-only variable: ARGC, fatal
//	f(){ typeset ARGC=5; … }             the same, and `declare` too
//	f(){ local ARGC=""; … }              the same: an empty value is a value
//	f(){ local ARGC; print $ARGC }       0, and the outer value is intact
//	f(){ local ARGC; ARGC=5 }            0, then read-only variable: ARGC
//	f(){ local -i ARGC; print $ARGC }    0 — a letter is not a value either
//	readonly z=1; f(){ local z=5; … }    5 — the control, and it goes the
//	                                     other way
//
// Row five is the one that decides the shape. A refusal aimed at the
// *declaration* would pass rows one to four and fail it: there the
// declaration is taken, the shadow happens, and the assignment on the next
// line is what the shell refuses. So the freeze is not displaced — the local
// cell is still the special parameter — and every refusal above is the
// ordinary one an assignment to a frozen name already makes.
//
// Restricted to a *produced* parameter, which is what the control row asks
// for: an ordinary readonly is thawed by the shadow in the same shell in the
// same run. Not an axis, because no other column in the panel has such a name
// to ask about — a produced parameter is marked readonly only by the dialect
// modeling the shell above, and bash's `SECONDS` and `EPOCHSECONDS` carry no
// mark by measurement (see dialect/bash/epoch.go).
//
// The hide-in-scope letter is the exemption, and it is measured rather than
// reasoned from: `f(){ local -h ARGC=5; print $ARGC }` is `5` there, and so
// is a local of a module parameter, which carries the letter from
// registration — `f(){ local parameters=1; print $parameters }` is `1`. That
// is the whole of what `-h` means, applied to the freeze instead of to a tie:
// the shadow is an ordinary parameter that merely happens to be spelled like
// the shell's own. A letter written on *this* declaration is applied after
// the shadow, so the freeze is lifted there rather than here — see
// setHideInScope.
//
// **Only where a shadow stands.** The letter detaches a *shadow* — that is
// the second fact in this file's opening table, and `typeset -h ARGC` at the
// top level is the row that says so: the freeze is untouched there and
// `ARGC=5` on the next line is still `read-only variable: ARGC`. Reading the
// attribute without asking whether there was a shadow at all made the letter
// lift a freeze nothing had displaced, and the lift went the wrong way: the
// empty a valueless declaration writes met the ordinary refusal, so
// `typeset -h ARGC` was `read-only variable: ARGC` where zsh 5.9.2 answers 0
// and goes on to describe the name as `integer-readonly-hide-special` — the
// attribute added and the freeze intact. `typeset -g -h ARGC` inside a
// function is the same case for the same reason, since `-g` is the other way
// to take no shadow (#2734).
func (r *Runner) freezeSurvivesAShadow(name string) bool {
	if !r.attrHas(name, attrReadonly) || !r.DynamicParameter(name) {
		return false
	}
	if !r.localInTheInnermostScope(name) {
		return true
	}
	return !r.attrHas(name, attrHideInScope)
}
