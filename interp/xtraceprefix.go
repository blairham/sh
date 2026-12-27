// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"slices"
	"strings"

	"github.com/blairham/sh/syntax"
)

// TracePrefixAssignment is where `set -x` writes an assignment that stands in
// front of a command.
//
// `A=3 f zz` is one command, and the assignment is part of it. Every shell in
// the panel says so in its trace and none of them says it the same way; this
// shell said nothing at all, so a traced script showed the command and not the
// one thing that changed how it ran (#3133). `PATH=/opt/bin make`, `LC_ALL=C
// sort` and `DEBUG=1 run` are the construct a person reaches for `set -x`
// *about*, and the line that was missing is the only place the value appears.
//
// Measured 2026-09-16, `env -i PATH=/usr/bin:/bin LC_ALL=C <shell> x.sh` over
// a script file, with `f() { :; }` and `set -x` above:
//
//	shell                     	A=3 f zz             	B=4 /usr/bin/env true
//	bash 5.3.20, as-sh, 3.2.57	`+ A=3` / `+ f zz`   	`+ B=4` / `+ /usr/bin/env true`
//	ksh93u+ 2012-08-01        	`+ A=3` / `+ f zz`   	`+ /usr/bin/env true` / `+ B=4`
//	zsh 5.9.2                 	`+p> A=3 +p> f zz`   	`+p> B=4 /usr/bin/env true`
//	dash 0.5.12               	`+ A=3 f zz`         	`+ B=4 /usr/bin/env true`
//	BusyBox ash 1.37.0        	`+ A=3 f zz`         	`+ B=4 /usr/bin/env true`
//
// Three shapes, and the two columns that look alike in the left-hand cell are
// not alike: ksh93 writes the command word *first* and the assignment once its
// value has expanded, which the right-hand cell is what shows. A bare `C=5` on
// a line of its own is traced correctly in every column here already, which is
// what says the gap was the prefix position and not assignments.
//
// Decoration, so it is on Diagnostics beside TraceStyle, TraceQuoting and
// TraceArrayLiteral rather than on Semantics: it decides what is *written* and
// not what happens. #3133 proposed Semantics; every other field that answers
// "how does this shell spell a trace" is here, and splitting the answer across
// two vectors would make the next such question ask which one it belonged to.
type TracePrefixAssignment int

const (
	// TracePrefixOwnLineBefore writes one line per assignment, ahead of the
	// command's own line: `+ A=3` then `+ f zz`, and `+ D=6` `+ E=7` `+ :`
	// for a run of them. All three bash columns, and the substrate's own —
	// it is the shape three of the seven columns keep and the only one that
	// makes the assignment findable by reading down the left margin.
	TracePrefixOwnLineBefore TracePrefixAssignment = iota

	// TracePrefixOwnLineAfter writes one line per assignment *after* the
	// command's, which is ksh93 — with an exception that is not an
	// exception to this field but a consequence of what the prefix does.
	// See Runner.tracePrefixFollowsTheCommand.
	TracePrefixOwnLineAfter

	// TracePrefixOnTheCommandLine writes the assignments in front of the
	// command's words on one line, exactly as the script spells it:
	// `+ A=3 f zz`. dash and BusyBox ash.
	TracePrefixOnTheCommandLine

	// TracePrefixOnTheCommandLineRepeatingThePrefix is zsh, which puts the
	// assignments and the command on one line and writes the trace prefix a
	// second time between them — `+x.sh:3> A=3 +x.sh:3> f zz` — but only
	// when the command is one it runs itself. Measured 2026-09-16 on zsh
	// 5.9.2, with `g(){ :; }` and the same script file:
	//
	//	A=1 echo a          	two prefixes	a builtin
	//	D=4 builtin echo d  	two prefixes
	//	E=5 g               	two prefixes	a function
	//	C=3 /bin/echo c     	one prefix  	an external
	//	F=6 nosuchcmd_zz    	one prefix  	nothing to run
	//	B=2 command echo b  	one prefix  	and the `command` word is dropped
	//
	// So the second prefix stands where this shell is about to do the work,
	// and the single-prefix line is what it hands to a process. `command`
	// counts as handing it over even when what it names is a builtin, which
	// is the one row a "does this run in this shell" reading gets wrong and
	// why tracePrefixRepeatsBeforeTheCommand asks separately.
	TracePrefixOnTheCommandLineRepeatingThePrefix
)

// TracePrefixAppendIsTheJoinedValue writes an **appending** prefix as the
// value it came to, with no operator: `v=14; v+=5 cmd` traces `+ v=145`.
//
// bash alone, and only in the prefix position — measured 2026-09-16 over a
// script file with `PS4='+ '`:
//
//	                	`v+=5 true`	a bare `w+=2`
//	bash 5.3.20     	`+ v=145`  	`+ w+=2`
//	ksh93u+ 2012-08-01	`+ v+=5`   	`+ w+=2`
//	zsh 5.9.2       	`+ v+=5`   	`+ w+=2`
//
// So it is not that bash spells an append differently: the same shell keeps
// the operator for the statement and drops it for the prefix, which is the
// contrast that makes this a fact about the position. dash and BusyBox ash
// have no `+=` at all and answer nothing.
//
// A bool rather than an enum because the panel splits two ways and the
// majority answer — the assignment as written — is the zero value.
//
// tracesItsPrefix reports whether this command has an assignment prefix that
// `set -x` has anything to write for.
//
// Read once per command and kept in a local, because it is asked twice — once
// where the command word would have been traced and once where the values are
// known — and the answer must not move between them. `x=1 set +x` is the
// command that would move it.
func (r *Runner) tracesItsPrefix(assigns []*syntax.Assign, argv []string) bool {
	if !r.tracing() || len(argv) == 0 {
		return false
	}
	for _, a := range assigns {
		if a.Operand {
			// An argument to a declaration builtin, not a prefix to it:
			// `typeset x=1` is traced as the command it is.
			continue
		}
		if _, ok := positionalAssignIndex(a.Name); ok && a.IsArray {
			// `1=(p q)`, which splices the parameter list rather than
			// writing one parameter. The splice reads the words for itself
			// and there is no single value to render, so the line this
			// dialect would write for it is unmeasured and none is written.
			continue
		}
		return true
	}
	return false
}

// tracePrefixFollowsTheCommand reports whether this command's prefix is
// written after the command's own line rather than before or on it.
//
// The field says "after" and this says *when* after applies, because ksh93 —
// the only column with that shape — divides its own commands in two, and the
// line it divides them on is whether the assignment survives the command:
//
//	A=1 echo a          	`+ echo a` then `+ A=1`   	regular builtin
//	A=1 read -r v       	`+ read -r v` then `+ A=1`	regular builtin
//	A=1 builtin echo d  	the command then `+ A=1`  	forced regular
//	A=1 command echo b  	the command then `+ A=1`  	through `command`
//	A=1 /bin/echo c     	the command then `+ A=1`  	an external
//	A=1 :               	`+ A=1` then `+ :`        	special builtin
//	A=1 eval :          	`+ A=1` then `+ eval :`   	special builtin
//	A=1 export Z=3      	`+ A=1` then the export   	special builtin
//	A=1 g               	`+ A=1` then `+ g`        	a POSIX-form function
//
// Measured 2026-09-16, ksh93u+ 2012-08-01, script file under `env -i`. The
// two that come first are exactly the two positions where a prefix in this
// dialect is an ordinary assignment that stays assigned — see
// Semantics.AssignmentPrefixPersistsOnSpecialBuiltin and
// AssignmentPrefixPersistsAfterAFunction — so the shell is writing it where a
// bare assignment would be written, and writing the *environment* of a
// command that is about to get one after the command it belongs to.
//
// **So it is where the prefix lands that decides, and the first word alone
// does not say it.** Two readings of the word were wrong. Measured 2026-10-30
// the same way:
//
//	A=1 command :            `+ A=1` then `+ command :`   kept (#3448)
//	A=1 command eval :       `+ A=1`, the command, `+ :`
//	A=1 command typeset y=2  `+ A=1`, `+ y=2`, the command
//	A=1 command echo b       the command then `+ A=1`     the control
//	function kf { :; }
//	A=1 kf                   `+ kf` then `+ A=1`          the call's own
//	b[i++]=Q kf              `+ kf` then `+ b[1]=Q`
//	b[1/0]=v kf              `+ kf` then the division
//
// `command` is not special itself, so reading the word wrote a prefix that the
// shell keeps behind the command (#6984). And every function wrote its prefix
// first, where a `function`-form call makes the prefix a cell of the call's
// own, the way a regular builtin's is the command's environment, and writes it
// after (#6983). That call's prefix is expanded after the redirections too —
// see Runner.prefixExpandedBeforeTheRedirections. So the two questions here
// are Semantics.CommandKeepsASpecialBuiltinsPrefix and
// Semantics.PrefixToAKeywordFunctionIsScopedToTheCall, asked of the kinds that
// were measured, and a dialect with another column's shape asks neither.
func (r *Runner) tracePrefixFollowsTheCommand(assigns []*syntax.Assign, argv []string) bool {
	if r.diag().TracePrefixAssignment != TracePrefixOwnLineAfter || len(argv) == 0 {
		return false
	}
	if r.IsSpecialBuiltinHere(argv[0]) {
		return false
	}
	if _, ok := r.funcs[argv[0]]; ok {
		return r.prefixIsTheCallsOwn(assigns, argv)
	}
	if p := r.prefixCommandOf(argv); p.kind == prefixBeforeSpecialBuiltin {
		return !r.prefixPersistsAtThisBuiltin(argv[0], p)
	}
	return true
}

// prefixIsTheCallsOwn reports whether argv calls a `function`-form function
// whose prefix is a cell of the call's own rather than a store this shell
// keeps — see Semantics.PrefixToAKeywordFunctionIsScopedToTheCall — which is
// traced behind the call and expanded once the redirections are open.
//
// **Not where the function is traced**, in the dialect that works such a
// call's prefix through twice. A function marked with `typeset -ft` has its
// prefix worked through ahead of the call, as a persisting prefix is, and
// then again as the call's own: measured 2026-10-30 on ksh93u+, `function g {
// echo in; }; typeset -ft g; set -x; x=$(echo s >&2) g` runs the substitution
// and writes `+ x=”` on both sides of `+ g`, and runs it twice without `set
// -x` too. This is the front half's question; the second pass is made where
// the call is. See interp/tracedcallprefix.go (#7092).
func (r *Runner) prefixIsTheCallsOwn(assigns []*syntax.Assign, argv []string) bool {
	fn, ok := r.funcs[argv[0]]
	if !ok || !r.prefixScopedToTheCall(fn, assigns) {
		return false
	}
	return !r.tracedCallWorksItsPrefixTwice(fn, argv[0])
}

// tracePrefixRepeatsBeforeTheCommand is zsh's second trace prefix: whether
// this command gets one between the assignments and its words. See
// TracePrefixOnTheCommandLineRepeatingThePrefix for the measurement.
func (r *Runner) tracePrefixRepeatsBeforeTheCommand(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	if argv[0] == "command" {
		// Measured: `B=2 command echo b` is one prefix even though `echo` is
		// a builtin this shell would run. The precommand word is what the
		// shell is answering, and it drops the word itself from the line as
		// well.
		return false
	}
	if t := r.precommandTraceScan(argv); t.out > 0 && t.out < len(argv) {
		// And it is asked of the command the scan left, not of a modifier
		// in front: `x=1 exec /usr/bin/true` is one prompt, `x=1 exec true`
		// two, and `x=1 builtin command true` one, as `command` alone is.
		// See interp/xtraceprecommand.go. A modifier with nothing behind it
		// writes no command and is not asked about here (#7097).
		if t.throughCommand {
			return false
		}
		argv = argv[t.out:]
	}
	if _, ok := r.funcs[argv[0]]; ok {
		return true
	}
	if _, ok := r.lookupBuiltin(argv[0]); ok {
		return true
	}
	return r.reservedBuiltin(argv[0])
}

// expandPrefixTraceValues expands this command's prefix values once, for the
// trace, and keeps them for the route that applies them.
//
// Once is the whole of it: the three routes a prefixed command takes — a
// function, a builtin, an external — each call Runner.prefixValue for
// themselves, and a trace that expanded a second time would run `x=$(date)
// cmd`'s substitution twice. So the values are computed here and read back
// through Runner.prefixValue, which finds them by the assignment's own
// pointer.
//
// Only when the command is being traced. Without that guard this would move
// every prefixed command's expansion earlier, past the redirections, for the
// overwhelming majority of runs that have no `set -x` on at all.
//
// argv is the command, which says whose store an element write's subscript is
// read for — see Runner.prefixSubscriptsReadHere.
func (r *Runner) expandPrefixTraceValues(assigns []*syntax.Assign, argv []string) {
	// What this pass has expanded so far, visible to the entries behind it
	// and put back before the route below stores any of them for real. Same
	// rule and same helper as the ordered walk — see interp/prefixsees.go —
	// and needed here for the same reason: this pass expands every value
	// before the route has applied one, so without it `set -x` alone would
	// make `K=v1 A=${K#v} f` hand the body nothing in the dialects whose
	// routes expand as they store. With the export attribute the route
	// gives each entry — see interp/prefixheldexport.go.
	held := heldPrefix{route: r.heldExportRouteOf(argv)}
	defer held.release(r)
	r.expandPrefixTraceValuesHolding(assigns, &held, "", r.prefixSubscriptsReadHere(assigns, argv, held.route))
}

// expandPrefixTraceValuesHolding is expandPrefixTraceValues for a caller that
// walks the prefix an entry at a time and so owns what is held: the two
// columns that write a trace word as each value expands called the pass once
// per entry, and each call put its entry back before the next one expanded.
// Measured 2026-10-15 from `-c` under `env -i PATH=/usr/bin:/bin`, `set -x;
// x=1 y=$x true` writes `y=1` in ksh93u+ and zsh 5.9.2, where this shell
// wrote `y=”` and handed the command an empty `y` (#6547).
//
// local is the declaration the prefix becomes a local under, or "" — see
// Runner.prefixLocalDeclaration.
//
// subscripts is whether an element write's subscript is read in turn, and for
// whose store: its words ahead of the value where the dialect expands them
// first, its arithmetic after, so the element can be held for the entries
// behind it and the store takes what was read rather than reading it again.
// A subscript that will not read ends the walk, which has said so. See
// interp/prefixsubscriptinturn.go.
func (r *Runner) expandPrefixTraceValuesHolding(
	assigns []*syntax.Assign,
	held *heldPrefix,
	local string,
	subscripts prefixSubscriptTurn,
) {
	for _, a := range assigns {
		if a.Operand {
			continue
		}
		if _, held := r.prefixTraceValue(a); held {
			// Already expanded, by the ordered walk one dialect makes before
			// it opens the command's redirections — see
			// interp/prefixredirorder.go. Expanding again would run a
			// substitution in the value twice.
			continue
		}
		if _, ok := positionalAssignIndex(a.Name); ok && a.IsArray {
			// The splice form, which has no one value to expand. See
			// Runner.tracesItsPrefix.
			continue
		}
		if r.attrHas(a.Name, attrReadonly) && !r.prefixMakesAFreshCell {
			// A frozen name is refused, and no column in the panel writes a
			// trace line for a prefix that did not happen. Measured
			// 2026-09-16 with `readonly x=1; set -x; x=2 /usr/bin/env true`:
			// bash complains and traces the command alone, ksh93 traces the
			// command and then complains, and zsh and dash give the command
			// up — and not one of the four writes `x=2`.
			//
			// It also keeps the one column that checks the prefix *before*
			// it evaluates anything from evaluating it here to print it, so
			// `x=$((1/0)) cmd` still says nothing about the division there.
			// See Runner.refusePrefixesEarly.
			continue
		}
		if r.subscriptedPrefixDropped(a) {
			// A subscripted name the dialect refuses, which is refused
			// before this runs and gets no trace line: bash writes the
			// identifier complaint and then `+ f`, with the word it refused
			// nowhere in the line. Measured 2026-09-16 on `set -x; a[1]=w f`
			// and on `set -x; w=1 a[2]=z f`, where `w=1` is still written.
			continue
		}
		// An element write's subscript, its words ahead of the value where
		// the dialect reads them first and its arithmetic once the value is
		// in, so the element is held below. See
		// interp/prefixsubscriptinturn.go.
		inTurn, expanded := false, true
		fresh := subscripts == subscriptsIntoAFreshArray
		if subscripts != subscriptsLeftToTheStore {
			inTurn, expanded = r.readPrefixSubscriptBeforeTheValueFor(a, fresh)
		}
		if !expanded {
			return
		}
		// The value first and the two slices afterwards, in that order: the
		// lookup reads them as a pair, and an assignment recorded before its
		// value would be found with nothing beside it. A local's cell is made
		// between the two, after the value and before the join. See
		// interp/prefixdeclarationlocal.go.
		value := r.prefixExpansion(a)
		r.prefixEntryBecomesLocal(a, local)
		joined := r.recordPrefixTraceValue(a, value)
		if inTurn && !r.assignmentGaveUp() {
			r.prefixEntryValueIsIn(a)
		}
		if inTurn && fresh && !r.assignmentGaveUp() {
			// The words and the value were read from the name as the shell
			// holds it; the element is placed in the command's own array.
			// See interp/prefixfresharray.go.
			held.holdTheCommandsOwnArray(r, a.Name)
		}
		if inTurn && !r.assignmentGaveUp() && !r.placePrefixSubscript(a, subscripts != subscriptsForTheChild) {
			return
		}
		r.holdPrefixEntry(held, a, joined)
	}
}

// recordPrefixTraceValue keeps this entry's expansion for the trace and for
// the route that applies it, and hands back the value the name comes to.
//
// The join is taken **here**, before the caller holds it under the name for
// the entries behind it — see interp/prefixsees.go. Taking it again later
// would read the held value and append the word to it a second time, which is
// what the ordered walk did: it writes each entry's trace line inside the same
// loop that does the holding (#4431).
func (r *Runner) recordPrefixTraceValue(a *syntax.Assign, value string) string {
	joined := r.prefixJoined(a, value)
	r.prefixTraceAssigns = append(r.prefixTraceAssigns, a)
	r.prefixTraceValues = append(r.prefixTraceValues, value)
	r.prefixTraceJoins = append(r.prefixTraceJoins, joined)
	return joined
}

// prefixTraceValue is the value expanded for this assignment's trace, and
// whether there is one. A scan rather than a lookup: a prefix is one, two or
// three assignments.
func (r *Runner) prefixTraceValue(a *syntax.Assign) (string, bool) {
	for i, held := range r.prefixTraceAssigns {
		if held == a {
			return r.prefixTraceValues[i], true
		}
	}
	return "", false
}

// prefixTraceJoin is what an appending entry came to, as recorded when it
// expanded. False for an assignment nothing has expanded for this command.
func (r *Runner) prefixTraceJoin(a *syntax.Assign) (string, bool) {
	for i, held := range r.prefixTraceAssigns {
		if held == a {
			return r.prefixTraceJoins[i], true
		}
	}
	return "", false
}

// prefixTraceWords renders the assignments that have a value, in order.
func (r *Runner) prefixTraceWords(assigns []*syntax.Assign, d *Diagnostics) []string {
	return r.prefixTraceWordsReaching(assigns, d, true)
}

// prefixTraceWordsReaching is prefixTraceWords, and says whether a store
// through a name reference reaches the reference's variable here or is a cell
// of the command's own, which no reference reaches. See
// interp/xtracenameref.go.
func (r *Runner) prefixTraceWordsReaching(assigns []*syntax.Assign, d *Diagnostics, throughReferences bool) []string {
	words := make([]string, 0, len(assigns))
	for _, a := range assigns {
		value, ok := r.prefixTraceValue(a)
		if !ok || slices.Contains(r.prefixTracedEarly, a) {
			// Nothing expanded for it, or its line is written already, ahead
			// of a refusal or of a declaration's operand. See
			// Runner.expandThePrefixUpToTheFrozenName and
			// Runner.writeThePrefixAheadOfTheOperand.
			continue
		}
		orig := a
		if throughReferences {
			a = r.tracedThroughTheReference(a, nil)
		}
		e := r.prefixGlobTraced(orig)
		if sub, ok := r.prefixSubscriptTraced(orig); ok {
			// The subscript as the walk read it, in the column whose line
			// waits for that. See interp/prefixsubscriptinturn.go.
			if e == nil {
				e = &expandedAssign{assign: orig}
			}
			e.subscript, e.subscriptSet = sub, true
		}
		if _, isArray := r.prefixArrayLiteral(a); !isArray && a.IsArray && a.Index == nil && len(a.Members) == 0 {
			// An array literal read as its text is a scalar, and is written
			// as one: measured 2026-10-15 on bash 5.3.20, `set -x; x=(a
			// $(echo b)) true` is `+ x='(a b)'` (#6547).
			plain := *a
			plain.IsArray, plain.Elems = false, nil
			a = &plain
		}
		if a.Append && d.TracePrefixAppendIsTheJoinedValue {
			// One column writes an appending prefix as the assignment it
			// came to rather than as the assignment it was — see the field.
			// The joined value as it was recorded, never joined again: by
			// the time the ordered walk writes this line the name already
			// holds the join (#4431).
			joined, ok := r.prefixTraceJoin(orig)
			if !ok {
				joined = r.prefixJoined(orig, value)
			}
			plain := *a
			plain.Append = false
			words = append(words, r.traceAssign(&plain, joined, e, d))
			continue
		}
		words = append(words, r.traceAssign(a, value, e, d))
	}
	return words
}

// tracePrefixAndCommand writes a prefixed command's trace in the two shapes
// that put the assignment ahead of the command: bash's own lines, and the one
// line dash, BusyBox ash and zsh write.
func (r *Runner) tracePrefixAndCommand(c *syntax.SimpleCmd, argv []string) {
	d := r.diag()
	if d.TracePrefixAssignment == TracePrefixOnTheCommandLine && len(r.frozenPrefixNames(c.Assigns)) > 0 {
		// The column that writes one line for the prefix and the command
		// writes it once the prefix is in place, and a frozen name means it
		// never is: `readonly r; set -x; a=1 r=2 true` is the refusal and no
		// line at all in dash 0.5.12, and so is the same prefix in front of
		// a redirection that will not open — the refusal is not written
		// there either, and neither is the line. A value is still expanded,
		// so `x=$(echo s >&2) true` traces the substitution's own command.
		// Measured 2026-10-02 (#5509). BusyBox ash refuses the name before
		// it gets this far; see Semantics.PrefixToAFrozenNameIsCheckedFirst.
		return
	}
	words := r.prefixTraceWords(c.Assigns, d)
	if len(words) == 0 {
		// Every assignment was refused or is one this shell does not write a
		// line for. The command is traced as it would be with no prefix at
		// all, which is what the panel shows for `readonly x=1; x=2 cmd`.
		r.traceCommand(argv)
		return
	}
	if d.TracePrefixAssignment == TracePrefixOwnLineBefore ||
		d.TracePrefixAssignment == TracePrefixOwnLineAfter {
		// The "after" column reaches here for the commands it writes the
		// assignment *first* for — a special builtin or a function — and it
		// writes them the way the "before" column does, one line each. See
		// Runner.tracePrefixFollowsTheCommand.
		r.awaitTraceTurn()
		for _, w := range words {
			r.traceLine(w, d)
		}
		r.releaseTraceTurn()
		r.traceCommand(argv)
		return
	}
	line := strings.Join(words, " ") + " "
	// The part of this line already written ahead of a nested command's
	// trace, where the prefix was written a word at a time. The rest goes
	// on from there, and the prompt is written again before the command's
	// words whatever the command is — measured 2026-10-27 on zsh 5.9.2,
	// `set -x; x=( [ab](e:"print -u2 code":) ) /usr/bin/true` ends `( a b )
	// +zsh:1> /usr/bin/true`, and `command true` the same way, where the
	// whole line written at once carries the second prompt only for a
	// command this shell runs (#6752). See Runner.writeOpenTraceLineAhead.
	flushed, lead := "", ""
	if open := r.openTrace; open != nil && open.owner == r && open.prefixOf == c {
		// And what the line was handed and nothing has written, ahead of
		// it. See openTraceLine.lead.
		flushed, lead = open.flushed, open.lead
		open.lead = ""
	}
	if t := r.precommandTraceScan(argv); t.runsNothing {
		// A modifier that leaves nothing to run has no line of its own, in
		// the dialect that writes the command the scan left. One that
		// refuses what is behind it writes no prefix either; one with no
		// command behind it writes the prefix with no newline, and the next
		// line finishes it: `x=1 exec 3>/dev/null; echo ok` is `+zsh:1> x=1
		// +zsh:1> echo ok`. What a substitution's child was handed goes out
		// either way, ahead of a refusal: `x=$( a=1 builtin nosuch )` is
		// `+zsh:1> x=` and then the complaint. See interp/xtraceprecommand.go
		// (#7097).
		text := lead
		if !t.refused {
			text += strings.TrimPrefix(r.tracePrefix()+line, flushed)
		}
		if text != "" {
			r.awaitTraceTurn()
			defer r.releaseTraceTurn()
			r.tracef("%s", text)
		}
		return
	}
	if flushed != "" || d.TracePrefixAssignment == TracePrefixOnTheCommandLineRepeatingThePrefix &&
		r.tracePrefixRepeatsBeforeTheCommand(argv) {
		line += r.tracePrefix()
	}
	line += strings.Join(r.traceCommandWords(argv, d), " ")
	r.awaitTraceTurn()
	defer r.releaseTraceTurn()
	defer r.tracingAChildsCommand(argv)()
	r.tracef("%s\n", lead+strings.TrimPrefix(r.tracePrefix()+line, flushed))
}

// tracePrefixAfterTheCommand writes the assignment lines ksh93 puts behind
// the command it already traced. throughReferences says a store through a
// name reference reaches the reference's variable, which is so for a program
// and not for a regular builtin or a `function`-form call, whose prefix is a
// cell of its own. See interp/xtracenameref.go.
func (r *Runner) tracePrefixAfterTheCommand(assigns []*syntax.Assign, throughReferences bool) {
	d := r.diag()
	words := r.prefixTraceWordsReaching(assigns, d, throughReferences)
	if len(words) == 0 {
		return
	}
	r.awaitTraceTurn()
	defer r.releaseTraceTurn()
	for _, w := range words {
		r.traceLine(w, d)
	}
}

// prefixEntryHasATraceableValue reports whether this prefix entry is one a
// value is expanded and recorded for at all — the three skips
// expandPrefixTraceValues makes, said once so that the ordered walk in
// interp/prefixredirorder.go makes the same three.
//
// The splice form has no one value; a frozen name is refused and no column
// writes a line for a prefix that did not happen; and a subscripted word the
// dialect refuses is refused rather than expanded.
func (r *Runner) prefixEntryHasATraceableValue(a *syntax.Assign) bool {
	if _, ok := positionalAssignIndex(a.Name); ok && a.IsArray {
		return false
	}
	return !r.attrHas(a.Name, attrReadonly) && !r.subscriptedPrefixDropped(a)
}

// tracesEachPrefixEntryOnItsOwnLine reports whether this dialect writes one
// trace line per prefix entry ahead of the command, which is the only shape
// the ordered walk can interleave a refusal into.
//
// The other two shapes put the whole prefix on the command's own line, where
// there is no "between two entries" for a complaint to land in.
func (r *Runner) tracesEachPrefixEntryOnItsOwnLine() bool {
	switch r.diag().TracePrefixAssignment {
	case TracePrefixOwnLineBefore, TracePrefixOwnLineAfter:
		return true
	}
	return false
}

// assignmentGaveUp reports whether an assignment's value or its store has
// ended the command: the shell is on its way out, or a value would not
// expand and the command does not run. Either way nothing more of the
// assignment list is stored and nothing more of it is traced (#5509).
func (r *Runner) assignmentGaveUp() bool {
	return r.expandErr || r.givingUpAlready()
}
