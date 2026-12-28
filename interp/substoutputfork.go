// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// A `$( … )` the shell runs in its own process, whose body redirects its own
// standard output.
//
// In the dialect that runs a substitution in the shell's own process
// (Semantics.SubshellEndsWhenItSendsTheShellATrappedSignal), a body that
// redirects descriptor 1 — on a command, a compound, a function call or with
// `exec` — takes a trapped signal from then on as a substitution in a child
// of its own does: its own `kill $$` no longer ends it, a `sleep` a signal
// from another process interrupts runs on (subshellsleep.go), the handler
// runs as the substitution ends, and nothing is lost to a later child or
// arrival. Measured 2026-12-26 under `-c` on ksh93u+ 2012-08-01, three runs
// each and the same every time, `trap 'echo T' USR1; trap 'echo T2' USR2;` in
// front of each row and `echo after` behind it:
//
//	echo Y "$(kill -USR1 $$; echo rest)"                     Y, T, after
//	echo Y "$(echo hi >/dev/null; kill -USR1 $$; echo rest)" T, Y rest, after;
//	                                     also `>>`, `1<file`, `>&-`, `1>&1`,
//	                                     `{ …; } >f`, `f >f`, `if … fi >f`
//	echo Y "$(kill -USR1 $$ >/dev/null; echo rest)"          T, Y rest, after
//	echo Y "$(exec >/dev/null; kill -USR1 $$; echo rest >&2)"
//	                                                         rest, T, Y, after
//	echo Y "$(echo hi 2>/dev/null; kill -USR1 $$; echo rest)"
//	                                                         Y hi, T, after;
//	                                     also `<file`, `exec 3>f`
//	echo Y "$( (echo hi >/dev/null); kill -USR1 $$; echo rest)"
//	                                                         Y, T, after
//	echo Y "$(echo hi >/dev/null; kill -USR1 $$; /usr/bin/true)"
//	                                                         T, Y, after
//	echo Y "$(echo hi >/dev/null; kill -USR1 $$; kill -USR2 $$; :)"
//	                                                         T2, T, Y, after
//	x=$(echo hi >/dev/null; kill -USR1 $$; echo rest); echo "st=$? x=$x"
//	                                                         T, st=0 x=rest
//	(echo hi >/dev/null; kill -USR1 $$; echo in); echo st=$?
//	                                                         T, st=286, after
//
// So the descriptor decides: standard output redirected, by the body itself
// and not by a `( … )` inside it, and in a `$( … )` and not in parentheses.
// A redirection after the arrival loses nothing: `$(/usr/bin/true; kill
// -USR1 $$; echo hi >/dev/null)` writes `T Y`, where a program there loses
// the handler. But a body that started a child before redirecting is not
// forked by it: `$(/usr/bin/true; kill -USR1 $$; echo hi >/dev/null;
// /usr/bin/true)` writes `Y` alone, the later program losing the handler as
// it would with no redirection, where `$(echo hi >/dev/null; /usr/bin/true;
// kill -USR1 $$; /usr/bin/true)` writes `T Y`. bash, dash, zsh and BusyBox
// ash run every substitution in a child, so for them there is nothing to
// fork (#7770).

// redirectsTheOutput reports whether rd points descriptor 1 somewhere.
func redirectsTheOutput(rd *syntax.Redirect) bool {
	if rd.N != nil {
		n, ok := atoi(rd.N.Literal())
		return ok && n == 1
	}
	switch rd.Op {
	case syntax.TokLess, syntax.TokLessAmp, syntax.TokLessGreat, syntax.TokLessGreatSemi,
		syntax.TokDLess, syntax.TokDLessDash, syntax.TokTLess, syntax.TokLessHash:
		return false
	}
	return true
}

// notesARedirectedOutput notes that r, a `$( … )` body, is about to apply rs,
// where one of them redirects its standard output. Nothing is asked here:
// forkedByItsOutput asks, where a signal makes the difference.
func (r *Runner) notesARedirectedOutput(rs []*syntax.Redirect) {
	// After a child it changes nothing: the arrivals since that child are
	// still lost to the next one.
	if !r.isSubstBody || r.redirectedItsOutput || r.startedAChild ||
		!r.subshellUnforked || !r.inTheShellsOwnProcess() {
		return
	}
	for _, rd := range rs {
		if redirectsTheOutput(rd) {
			r.redirectedItsOutput = true
			// The fork that makes is a process, as far as the count of
			// subshells goes too. See subshellcount.go.
			r.becomeAProcess()
			return
		}
	}
}

// forkedByItsOutput reports whether r is a `$( … )` body that redirecting its
// standard output has forked, in the dialect where it does: from then on it
// takes a signal as one a background job forked does, and loses nothing.
func (r *Runner) forkedByItsOutput() bool {
	return r.redirectedItsOutput && r.subshellUnforked && r.inTheShellsOwnProcess() &&
		r.ask(r.sem().SubstitutionForksWhereItsBodyRedirectsItsOutput,
			"whether a command substitution forks where its body redirects its output")
}
