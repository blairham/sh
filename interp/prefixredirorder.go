// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"io"
	"slices"

	"github.com/blairham/sh/syntax"
)

// When a command's assignment prefix is expanded, against when its
// redirections are opened.
//
// Measured 2026-09-18 from a script file under `env -i PATH=/usr/bin:/bin
// LC_ALL=C` with a scratch HOME, with `f() { :; }`:
//
//	w=$(echo S >&2) f > /nope/x
//
//	bash 5.3.20          S, then the file complaint, 1
//	ksh93u+ 2012-08-01   S, then the file complaint, 1
//	zsh 5.9.2            the file complaint alone, 1
//	dash 0.5.12          the file complaint alone, 2
//	BusyBox ash 1.37.0   the file complaint alone, 1
//
// So two columns work through the prefix before they open anything, and the
// side effect of a substitution in a value is what makes the difference
// visible: where the redirection fails, the substitution runs in the first two
// and never runs in the other three.
//
// **And the walk is in written order**, which the same two columns show with a
// word one of them refuses:
//
//	w=$(echo S1 >&2) a[1]=v f
//
// bash writes `S1` and *then* `` `a[1]': not a valid identifier ``. This
// engine reported every refused subscripted word in a pass of its own, ahead
// of every value — the same set of lines in a different order. So the refusals
// and the values are one walk here rather than two passes, and the order is
// the order the script wrote them in.
//
// The refused word's **own** value is still never expanded, which is the
// measurement that keeps the walk from being "expand everything then refuse":
// `a[1]=$(echo side) f >/nope/x` writes the identifier complaint, then the
// file's, and never runs the substitution.

// prefixExpandedBeforeTheRedirections asks the axis, and only where there is a
// prefix for it to be about.
//
// The second result is whether the dialect answered. A command with no prefix
// asks nothing, which is most commands and every command in a dialect that has
// no answer to give.
func (r *Runner) prefixExpandedBeforeTheRedirections(assigns []*syntax.Assign, argv []string) (bool, bool) {
	if !aPrefixIsWritten(assigns) {
		return false, true
	}
	switch r.sem().PrefixExpandedBeforeTheRedirections {
	case PrefixExpandedBeforeRedirectionsAlways:
		return true, true
	case PrefixExpandedBeforeRedirectionsNever:
		return false, true
	case PrefixExpandedBeforeRedirectionsWhereItPersists:
		// The kind the prefix stands in front of, which is the same lookup
		// the persistence itself is decided by — so the two cannot come to
		// disagree about which commands they are talking about.
		kind := r.prefixCommandOf(argv)
		if kind.kind == prefixBeforeFunction {
			// Except a `function`-form call, whose prefix is the call's own
			// cell and not a store this shell keeps, and is expanded once the
			// redirections are open, as a regular builtin's is. Measured
			// 2026-10-30 on ksh93u+ from a script file, `function g { :; };
			// x=$(echo s >&2) g >/nope/f` writes the file's complaint alone,
			// and `x=$(echo s >&2) g 2>/dev/null` writes nothing — where the
			// POSIX-form `f` writes `s` both times (#6983).
			return !r.prefixIsTheCallsOwn(assigns, argv), true
		}
		return kind.kind == prefixBeforeSpecialBuiltin, true
	}
	r.errf("%s\n", r.diag().Report(r.name(), r.line,
		r.unanswered("a command's assignment prefix against its redirections")))
	r.status, r.unspecified = 2, true
	return false, false
}

// assignmentsExpandedBeforeTheRedirections is the same axis asked of a command
// that has **no command word** — assignments and redirections and nothing else.
//
// The middle answer collapses here, and that is what makes it the same axis
// rather than a second one: `PrefixExpandedBeforeRedirectionsWhereItPersists`
// is keyed on whether the assignment is a real store, and an assignment with
// no command name in front of it always is. So the two columns that work
// through a prefix first do the same with a bare assignment, and the three
// that open the redirections first do that.
//
// Measured 2026-09-26 from a script file with `</dev/null`, writing the two
// sides' order rather than reading it off a status — `X=$(echo A >&2) >
// $(echo B >&2; echo /dev/null)`:
//
//	bash 5.3.20          A B
//	ksh93u+ 2012-08-01   A B
//	dash 0.5.12          B A
//	zsh 5.9.2            B A
//	BusyBox ash 1.37.0   B A
//
// The status follows the order rather than being a rule of its own: a command
// that runs nothing reports its last command substitution (#4589), so
// `false; X=$(exit 2) > $(echo /dev/null; exit 3)` is 3 in the first two and 2
// in the other three. So does a **failed** redirection — `X=$(echo A >&2; echo
// v) > /nope/dir/x` writes `A` and leaves `X` set in the first two, and writes
// nothing and leaves `X` unset in the other three, because there the open has
// already failed and the right-hand side is never reached (#4613).
//
// The second result is whether the dialect answered. Asked only where both an
// assignment and a redirection are written, so a bare `>f` and a bare `x=1`
// ask nothing.
func (r *Runner) assignmentsExpandedBeforeTheRedirections() (bool, bool) {
	switch r.sem().PrefixExpandedBeforeTheRedirections {
	case PrefixExpandedBeforeRedirectionsAlways,
		PrefixExpandedBeforeRedirectionsWhereItPersists:
		return true, true
	case PrefixExpandedBeforeRedirectionsNever:
		return false, true
	}
	r.errf("%s\n", r.diag().Report(r.name(), r.line,
		r.unanswered("a command's assignments against its redirections")))
	r.status, r.unspecified = 2, true
	return false, false
}

// PrefixRedirectionOrder is when a command's assignment prefix is worked
// through against when its redirections are opened — see the note at the top
// of this file for the panel.
type PrefixRedirectionOrder uint8

const (
	// PrefixExpandedBeforeRedirectionsUnspecified is no answer, and is
	// refused like any other.
	PrefixExpandedBeforeRedirectionsUnspecified PrefixRedirectionOrder = iota
	// PrefixExpandedBeforeRedirectionsAlways works through the prefix first
	// whatever the command is: bash, where `w=$(echo S >&2) /usr/bin/true >
	// /nope/x` writes `S` as readily as the same line in front of a function
	// does.
	PrefixExpandedBeforeRedirectionsAlways
	// PrefixExpandedBeforeRedirectionsWhereItPersists works through it first
	// only where the assignment is a real store — a function or a special
	// builtin — and opens the redirections first for a regular builtin and an
	// external: ksh93. Measured 2026-09-18, `w=$(echo S >&2) f > /nope/x` and
	// `w=$(echo E >&2) eval : > /nope/x` write their letter there and
	// `/usr/bin/true`, `true` and `print` write none, which is exactly the
	// set that shell keeps a prefix for. A `function`-form call is not in
	// that set where its prefix is the call's own, and opens first too
	// (#6983) — see Semantics.PrefixToAKeywordFunctionIsScopedToTheCall.
	PrefixExpandedBeforeRedirectionsWhereItPersists
	// PrefixExpandedBeforeRedirectionsNever opens the redirections first, so
	// a substitution in a value never runs when one fails: zsh, dash and
	// BusyBox ash.
	PrefixExpandedBeforeRedirectionsNever
)

func (p PrefixRedirectionOrder) String() string {
	switch p {
	case PrefixExpandedBeforeRedirectionsAlways:
		return "the prefix is expanded before the redirections"
	case PrefixExpandedBeforeRedirectionsWhereItPersists:
		return "the prefix is expanded first where it persists"
	case PrefixExpandedBeforeRedirectionsNever:
		return "the redirections are opened first"
	}
	return "unspecified"
}

// aPrefixIsWritten reports whether any of these assignments is a prefix rather
// than an operand of a declaration builtin.
func aPrefixIsWritten(assigns []*syntax.Assign) bool {
	for _, a := range assigns {
		if !a.Operand {
			return true
		}
	}
	return false
}

// walkThePrefixBeforeTheRedirections is the single ordered pass the two
// columns above make: each entry is refused or expanded where it stands, and
// the values it leaves are the ones the store reads back.
//
// traceEach says the shell is writing a line per prefix entry ahead of the
// command, in which case that line is written here too — otherwise the
// refusal would come out ahead of every one of them, which is the same set of
// lines in the wrong order again. Measured on bash 5.3.20, `set -x; w=1
// a[1]=v q=1 f`: `+ w=1`, the identifier complaint, `+ q=1`, `+ f`.
//
// local is the declaration the prefix becomes a local under, or "" — see
// Runner.prefixLocalDeclaration. argv is the command, which says what export
// attribute each held entry carries — see interp/prefixheldexport.go.
//
// Reports whether it wrote those lines, so the caller writes the command alone.
func (r *Runner) walkThePrefixBeforeTheRedirections(
	assigns []*syntax.Assign,
	argv []string,
	walk prefixWalk,
	traceEach bool,
	local string,
) bool {
	// Whether a subscripted word in this prefix is refused at all, settled
	// once for the command the way the pass it replaces settled it. A `false`
	// here is a prefix with no subscripted word in it as often as it is a
	// dialect that stores the element, so it gates the refusal below and
	// never the walk — which is what row C of the panel above needs, since
	// `w=$(…) f > /nope/x` has nothing subscripted in it at all.
	refuses := r.subscriptedPrefixRefusalAnswered(assigns)
	if r.unspecified {
		return false
	}
	// The command the prefix stands in front of, which says what a refusal
	// costs in POSIX mode. Read only where there is a word to refuse.
	var p prefixCommand
	if refuses {
		p = r.prefixCommandOf(argv)
	}
	d := r.diag()
	// What this walk has expanded so far, visible to the entries behind it
	// and put back before the route below makes the stores for real. The
	// walk is the one place the two columns that take it expand *every*
	// value before any of them has been applied, which is what made
	// `K=v1 A=${K#v} f` hand the body nothing. See interp/prefixsees.go.
	held := heldPrefix{route: r.heldExportRouteOf(argv)}
	defer held.release(r)
	wrote := false
	for _, a := range assigns {
		if r.prefixWalkFailed(walk) {
			// The walk stops at the first value that would not expand, and
			// the entries behind it are not expanded at all — unanimous in
			// the panel, and the caller gives the command up. See
			// interp/prefixexpansionfailed.go.
			break
		}
		if a.Operand {
			continue
		}
		if r.subscriptedPrefixDropped(a) {
			// The refusal, said where the word stands rather than in a pass
			// of its own, and the word's own value is not expanded. Where it
			// stops the command nothing behind it is walked, and the
			// caller's give-up finds the command already unwound.
			if refuses && r.refuseOneSubscriptedPrefix(a, p) {
				break
			}
			continue
		}
		if !r.prefixEntryHasATraceableValue(a) {
			continue
		}
		// An element write's subscript is read where the entry stands, its
		// words ahead of the value where the dialect expands them first and
		// its arithmetic after — traced or not, since the walk is where the
		// shell that takes it reads it. See interp/prefixsubscriptinturn.go.
		//
		// An entry over a nameref cycle warns ahead of both, and its held
		// cell breaks the cycle for the entries behind. See
		// interp/namerefprefix.go.
		cycle := r.outputParameterIsACycle(a.Name)
		// And a chain that reaches a self reference says the same one
		// (#8008, interp/selfrefchain.go).
		if cycle || (a.Index == nil && (r.referenceResolvesOutward(a.Name) || r.chainReachesASelfReference(a.Name))) {
			// A reference resolving outward says the same one, and the
			// entry is held for the command as any other: measured
			// 2026-12-27 on bash 5.3.20, `x=G; g(){ declare -n x=y y=x; x=1
			// env | grep ^x=; }; g` is one circular warning and `x=1`, and
			// the shell's own x is still G afterwards (#7932).
			r.warnAboutACycle(a.Name)
		}
		inTurn, _ := r.readPrefixSubscriptBeforeTheValue(a)
		if r.prefixWalkFailed(walk) {
			break
		}
		value := r.prefixExpansion(a)
		// A local's cell is made after the value and before the join. See
		// interp/prefixdeclarationlocal.go.
		r.prefixEntryBecomesLocal(a, local)
		joined := r.recordPrefixTraceValue(a, value)
		if r.prefixWalkFailed(walk) {
			// The value would not expand, and nothing of it is traced: the
			// trace line expands PS4, which would take the failure off the
			// record, and the shell gives up here. Measured 2026-10-02:
			// `set -x; a=1 b=${x?boom} true; echo after` is `+ a=1` and the
			// complaint, and ends, in bash 5.3.20; here it wrote `+ b=` and
			// ran on to `after` (#5546).
			break
		}
		if inTurn {
			// The walk ahead of the redirections is the persisting prefix's,
			// so the store it reads for is this shell's.
			r.placePrefixSubscript(a, true)
			if r.prefixWalkFailed(walk) {
				break
			}
		}
		r.holdPrefixEntry(&held, a, joined)
		r.holdPrefixEntryOverACycle(a.Name, cycle)
		if r.prefixWalkFailed(walk) {
			// The letters would not take the value the hold folded, and the
			// shell gives up here with nothing of it traced: `set -x;
			// typeset -ia n; n[1]=1+ :` is the complaint alone in ksh93u+
			// (#7017). See Runner.holdPrefixElementFolded.
			break
		}
		if !traceEach {
			continue
		}
		if r.diag().NoParent != "" && r.dottedNameHasNoParent(a.Name) {
			// Its store will be refused for a missing parent, which ends the
			// script before the command runs: the lines stop here and the
			// command's is never written. Measured 2026-10-16 on ksh93u+,
			// `set -x; x=1 a.b=1 :` is `+ x=1` and then `a.b=1: no parent`,
			// and `a.b=$(echo v) :` traces the substitution and nothing else
			// (#6794).
			traceEach = false
			r.prefixTraceStoppedForNoParent = true
			wrote = true
			continue
		}
		if slices.Contains(r.prefixTracedEarly, a) {
			// Written already, ahead of a refusal; it still counts as the
			// prefix's lines being written.
			wrote = true
			continue
		}
		for _, w := range r.prefixTraceWords([]*syntax.Assign{a}, d) {
			r.awaitTraceTurn()
			r.traceLine(w, d)
			r.releaseTraceTurn()
			wrote = true
		}
	}
	return wrote
}

// openTheBareRedirections opens the redirections of a command that has no
// command word, and reports whether the open failed.
//
// `>b` with no command still opens the file, and truncates it if it exists.
// Returning early skipped that, so a redirection that was the whole command
// did nothing at all — which is how `echo hi &>b` in a dialect without `&>`
// came to leave no file behind.
//
// Split out of the caller because it is reached from two places: ahead of the
// assignments in the three columns that open first, and behind them in the two
// that do not — see Runner.assignmentsExpandedBeforeTheRedirections.
// The first result puts them back, and is never nil.
func (r *Runner) openTheBareRedirections(
	ctx context.Context,
	c *syntax.SimpleCmd,
	argv []string,
) (func(), bool, error) {
	if len(c.Redirs) == 0 {
		return func() {}, false, nil
	}
	r.traceCommand(argv)
	// Assignments and a redirection with no command name. There is no other
	// process for a here-document body to expand in — except in the one
	// column that makes a list carrying a `{name}` in a child of its own.
	// See bareRedirectionsOwner.
	owner := r.bareRedirectionsOwner(c.Redirs)
	if r.unspecified {
		r.redirErr = true
		return func() {}, true, nil
	}
	// The shell's own, so a failure among them is located as the shell's.
	// See Runner.builtinIsSpeaking (#6655).
	before := r.redirectWithNoWord
	r.redirectWithNoWord = true
	// Where the trace goes now, for the assignments behind these in the
	// dialect that keeps a prefix's trace there. See
	// interp/prefixtraceahead.go (#8099).
	var traceDest io.Writer
	if len(c.Assigns) > 0 && r.tracing() {
		traceDest = r.traceDestination()
	}
	closers, err := r.applyRedirs(ctx, c.Redirs, false, owner)
	r.redirectWithNoWord = before
	if r.redirErr {
		// Assignments are the shell's own, where redirections alone are the
		// null command's, which zsh runs as a program. See
		// endsTheShellOverABadTarget.
		r.endsTheShellOverABadTarget(len(c.Assigns) > 0)
	}
	var outerAhead io.Writer
	keptAhead := false
	if err == nil && !r.redirErr {
		outerAhead, keptAhead = r.keepThePrefixTraceAhead(c, traceDest)
	}
	put := func() {
		if keptAhead {
			r.traceAheadTo = outerAhead
		}
		for _, cl := range closers {
			_ = cl.Close()
		}
	}
	if err != nil {
		return put, true, err
	}
	return put, r.redirErr, nil
}
