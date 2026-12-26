// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"errors"
	"os/exec"
	"strconv"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/blairham/sh/syntax"
)

// quietSignal is a death no shell in the panel remarks on.
//
// Two of them, and both for the same reason: they are how a command is
// *supposed* to end. ^C is how a person stops something they started, and a
// broken pipe is how `yes | head` ends the thing writing into it. A shell
// that announced these would be announcing them constantly, and all four
// stay quiet. Every other signal is reported by the three that report at all.
func quietSignal(sig syscall.Signal) bool {
	return sig == syscall.SIGINT || sig == syscall.SIGPIPE
}

// reportKilled says that a signal ended a command, which is the only way a
// script hears about it: the status carries the number but nothing in the
// output says a signal was involved at all.
//
// Found by the run sweep on /usr/bin/wish, which the harness's timeout kills.
// Every shell in the panel but zsh said so and we said nothing, with output
// otherwise identical to the byte — so only a comparison that reads stderr
// could see it.
func (r *Runner) reportKilled(sig syscall.Signal, pid int) {
	// Before any question about saying so: an element's end is a row of the
	// job listing whatever is said about it now, a quiet signal's too. See
	// killedpipeline.go (#7575).
	r.noteElementDeath(sig, pid)
	if sig == syscall.SIGINT {
		// ^C reaching a child is the one death that ends the script in one
		// dialect. Asked before the quiet signals below, because an
		// interrupt is one of them: the shell that stops here says nothing
		// while doing it.
		status := r.status
		if r.ask(r.sem().ChildInterruptEndsTheScript, "an interrupt that ended a child ending the script") {
			// Not an exit with 130: the shell that does this *dies of the
			// interrupt itself*, so a parent sees a process killed by a
			// signal rather than one that exited. The golden record is what
			// said so — it recorded an exit code of -1, which is what
			// os/exec reports for a process a signal ended, where an exit
			// with 130 would have recorded 130.
			//
			// The same road `kill` takes when a script signals its own
			// shell: the status is set here because the driver may not get
			// the chance, and the dying is the driver's to do.
			r.signalDeath("INT", sig)
			return
		}
		if r.unspecified {
			r.status, r.unspecified = status, false
		}
	}
	if quietSignal(sig) {
		return
	}
	status := r.status
	if r.midPipeline && r.reportsTheElementItself() &&
		!r.ask(r.sem().ReportsAnyKilledPipelineElement, "a signal ending a pipeline element that is not the last") {
		// Asked before the question of whether this shell reports at all,
		// because a shell that says nothing never reaches either — and the
		// refusal must not become the status here for the same reason it
		// must not below.
		r.status, r.unspecified = status, false
		return
	}
	if !r.ask(r.sem().ReportsACommandKilledBySignal, "a command killed by a signal being reported") {
		// A refusal here is a refusal to *say* something, and the status is
		// not this question's to touch: `$?` after a killed command is what
		// the signal made it whether or not the shell remarked on it. The
		// axis has already been named on stderr by the asking.
		r.status, r.unspecified = status, false
		return
	}
	if r.inCommandSubst && !r.ask(r.sem().ReportsAKilledCommandInACommandSubstitution,
		"a command killed inside a command substitution being reported") {
		r.status, r.unspecified = status, false
		return
	}
	if r.holdsALastpipeNotice(sig, pid) {
		// A program the last element of a pipeline the shell keeps ran,
		// reported at the shell's next read. See lastpipenotice.go (#7617).
		return
	}
	if dg := r.diag(); dg.KilledCommandNoticeForATrappedSignal != "" && r.diedAsTheLastElement(sig) {
		// The same notice, for a death that is the pipeline's: the shell
		// reaps the element as its job, so its own trap table decides and
		// the whole pipeline is named.
		r.killedExpr = r.lastElementOf
		defer func() { r.killedExpr = nil }()
		r.noticef("%s\n", Wording(dg.KilledCommandNoticeForATrappedSignal, "%-27[1]s%[2]s",
			r.signalDescription(sig), r.killedCommandText()))
		return
	}
	if dg := r.diag(); dg.KilledPipelineJobRow != "" && r.isTheLastElementsOwnDeath() {
		// The same death with no trap for it, which the shell reports by
		// listing the job once it has reaped every element — or, for the one
		// signal that dialect writes bare, by the bare notice naming the
		// pipeline. See killedpipeline.go (#7575).
		if sig == syscall.SIGTERM && dg.KilledCommandNoticeBareForTerminate != "" {
			r.killedExpr = r.lastElementOf
			defer func() { r.killedExpr = nil }()
			r.killedNotice(sig, pid, r.killedCommandText())
			return
		}
		r.holdForTheListing()
		return
	}
	if dg := r.diag(); dg.KilledCommandNoticeForATrappedSignal != "" && r.trapsTheSignal(sig) {
		// A signal this shell has a trap for, which one dialect reports with
		// neither the location nor the process id. Only on this route: a
		// `wait` that reaps a job killed by it is a question of its own,
		// Diagnostics.WaitIsQuietForATrappedSignal.
		r.noticef("%s\n", Wording(dg.KilledCommandNoticeForATrappedSignal, "%-27[1]s%[2]s",
			r.signalDescription(sig), r.killedCommandText()))
		return
	}
	// Located at the mark the construct around the program set, in the
	// dialect that keeps one. See noticeline.go (#7619).
	defer r.atAProgramsNoticeLine()()
	r.killedNotice(sig, pid, r.killedCommandText())
}

// trapsTheSignal reports whether the trap table this runner answers for has
// an entry for sig, a handler or an ignore.
func (r *Runner) trapsTheSignal(sig syscall.Signal) bool {
	key, ok := signalName(sig)
	if !ok {
		return false
	}
	if r.traps != nil {
		_, ok = r.traps[key]
		return ok
	}
	s := r.sigs()
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok = s.traps[key]
	return ok
}

// trappedSignals is the set of signals the trap table this runner answers for
// has an entry for, a handler or an ignore, one bit per signal number.
func (r *Runner) trappedSignals() uint64 {
	table := r.traps
	if table == nil {
		s := r.sigs()
		s.mu.Lock()
		defer s.mu.Unlock()
		table = s.traps
	}
	var mask uint64
	for name := range table {
		sig, ok := trappableSignals[name]
		if !ok {
			n, err := strconv.Atoi(name)
			if err != nil {
				continue
			}
			sig = syscall.Signal(n)
		}
		if sig > 0 && sig < 64 {
			mask |= 1 << uint(sig)
		}
	}
	return mask
}

// diedAsTheLastElement reports whether the death being reported is the last
// pipeline element's own — the element is the program, or parentheses whose
// fork became it — and the shell running the pipeline traps sig. The shell
// reaps that process as the pipeline's job, so its trap table decides the
// notice, and the notice names the whole pipeline. A program a compound
// element ran is the element fork's child, reported there and against the
// fork's own traps, which a subshell resets.
//
// Measured 2026-12-25 under `-c`, each shell in a process group of its own,
// K being `/bin/sh -c 'kill -USR1 $$'`, on GNU bash 5.3.20:
//
//	trap 'echo T' USR1; : | K            User defined signal 1: 30  : | K
//	trap 'echo T' USR1; : | : | K        the same, naming : | : | K
//	trap 'echo T' USR1; : | ( K )        the same, naming : | ( K )
//	trap 'echo T' USR1; : | { K; }       the located notice, naming K
//	trap 'echo T' USR2; : | K            the located job listing
//
// The shell itself need not have received the signal: K kills only itself
// there. Here, the first three wrote the located notice naming K (#7597).
func (r *Runner) diedAsTheLastElement(sig syscall.Signal) bool {
	if r.lastElementOf == nil || r.elementCmd == nil || r.killedExpr != nil || r.killed != r.elementCmd {
		return false
	}
	return sig > 0 && sig < 64 && r.shellTrapsAtTheElement&(1<<uint(sig)) != 0
}

// killedNotice is the sentence itself, once, for both routes that write it.
//
// The foreground route above asks the questions a foreground command raises —
// whether an interrupt ends the script, whether a pipeline element that is not
// the last is remarked on, whether a command substitution hides it — and then
// arrives here. A `wait` that reaped a background job killed by a signal asks
// none of those and arrives here too, which is what
// Semantics.WaitReportsTheSignalThatEndedTheJob is for. The wording is shared
// rather than written twice: a second copy is how a dialect gains a sentence
// on one route and not the other.
func (r *Runner) killedNotice(sig syscall.Signal, pid int, command string) {
	dg := r.diag()
	if sig == syscall.SIGTERM && dg.KilledCommandNoticeBareForTerminate != "" {
		// One signal, in one shell, written with neither the location nor
		// the process id — just the words and the command.
		//
		// Almost certainly a regression rather than a decision: bash 3.2
		// writes the full prefix for SIGTERM as it does for every other
		// signal, and no other shell in the panel treats it apart. It is
		// reproduced because this dialect is bash 5.3 and that is what bash
		// 5.3 does; if it is fixed upstream the drift check is what will
		// say so.
		r.noticef("%s\n", Wording(dg.KilledCommandNoticeBareForTerminate, "%-27[1]s%[2]s",
			r.signalDescription(sig), command))
		return
	}
	// Three verbs, and the dialects use one, two and all three of them.
	notice := Wording(dg.KilledCommandNotice, "%5[1]d %-27[2]s%[3]s",
		pid, r.signalDescription(sig), command)
	if dg.KilledCommandNoticeUnprefixed {
		r.noticef("%s\n", notice)
		return
	}
	r.diagf("%s\n", notice)
}

// recordKilled notes c as the command a killed notice would write back.
//
// The shell at the top records every command, and innermost wins: a command
// inside a function is reported as itself and not as the call.
//
// A copy records what it runs only where it is a fork of its own, because the
// notice names the *job* and a copy that is not a fork is running the one its
// parent recorded on the way in. Two copies are forks:
//
//   - The copy a background job runs in. The shell that started it never
//     recorded the `&` statement, so the copy held whatever that shell ran
//     last, and a body's `( kill -USR1 $BASHPID )` was reported with the
//     prelude's last definition written out (#7387).
//   - The copy `( … )` runs in, which reports a child it starts as that child
//     — except the one command its fork would have exec'd, where the fork
//     *is* the child and the notice names the parentheses (#7310, #7420).
//     That command is the list's tail as forkExecTailOf reads it, with no
//     trap holding an action that would keep the fork standing.
//
// Measured 2026-11-19 under `-c` against GNU bash 5.3.20, with K standing for
// `/bin/sh -c 'kill -USR1 $$'`:
//
//	( K )                              ( K )        the fork became K
//	( true && K )                      ( true && K )
//	( :; true && K )                   K            see forkExecTailOf
//	( K; echo x )                      K            not the tail
//	( if true; then K; fi )            K            the tail is inside an if
//	( { K; } )                         K            or a group
//	( trap 'echo t' USR2; K )          K            a trap keeps the fork
//	( trap 'echo t' EXIT; K )          K
//	( ( K ); echo x )                  ( K )        the inner parentheses
//	( ( kill -USR1 $BASHPID ); echo )  ( kill -USR1 $BASHPID )
//
// where this shell named the outer parentheses on every row the first does
// not (#7310). A `$( … )` and a pipeline element are copies too and are left
// as they were.
func (r *Runner) recordKilled(c syntax.Command) {
	r.killedNoticed = false
	if r.isAnElementsTail(c) {
		r.killed = r.elementCmd
		return
	}
	switch {
	case !r.inSubshell || r.forkedForABackgroundJob:
		r.killed = c
	case r.parensFork != nil:
		if c == r.parensTail && !r.holdsATrapWithAnAction() {
			r.killed = r.parensFork
			return
		}
		r.killed = c
	case r.elementCmd != nil:
		// A pipeline element's copy names the program it ran, as the shell
		// at the top does: measured 2026-12-02 on bash 5.3.20, `: | {
		// /bin/sh -c 'kill -USR1 $$'; echo in1; }` names `/bin/sh -c 'kill
		// -USR1 $$'` where this named the whole element (#7524). An element
		// that is itself the program records itself, which is the element.
		r.killed = c
	}
}

// isAnElementsTail reports whether c is a program the fork running this
// runner's pipeline element would have exec'd, so that the element *is* the
// program and its death the element's: `{ K; } | cat` and `( { K; } ) | cat`
// are ksh93's `K | cat`. Not under an EXIT trap, which keeps the fork
// standing. See Semantics.APipelineElementExecsItsTail (#7534).
func (r *Runner) isAnElementsTail(c syntax.Command) bool {
	if r.elementTails == nil || r.elementCmd == nil || !r.inSubshell || r.forkedForABackgroundJob {
		return false
	}
	s, ok := c.(*syntax.SimpleCmd)
	return ok && r.elementTails[s] && (r.exitTrap == nil || *r.exitTrap == "")
}

// diedAsTheJob reports whether the signal a background job's body last saw a
// command die of is the job's own death: the body died of it itself, or the
// command was the statement's tail, which the job's fork would have exec'd and
// so was. Any other command is a child the fork ran and reported, and the
// fork then exits with its status as an ordinary one (#7417).
//
// Measured 2026-11-19 under `-c`, the shell in a process group of its own,
// against GNU bash 5.3.20, each with `wait $!; echo st=$?` after it:
//
//	( kill -USR1 $BASHPID; echo a ) &            one notice, the job's; st=158
//	{ ( kill -USR1 $BASHPID; echo a ); } &       one notice, the body's; st=158
//	( kill -USR1 $BASHPID; echo a ) && echo b &  the same
//	f() { ( kill -USR1 $BASHPID ); }; f &        the same
//	{ ( kill -USR1 $BASHPID ); echo x; } &       the same, and st=0
//
// where this shell wrote a second, job-level notice on the second to fourth
// rows, naming the whole statement: the job was taken as having died of the
// signal its last command died of. A pipeline of more than one element has no
// single tail, and is left as it was.
//
// Only parentheses. A *program* a job's body ran is a different question in
// bash, which execs one at the tail of a function the job calls (`f() { prog;
// }; f &` dies as the job, its notice naming `f`) and not inside a group
// (`{ prog; } &` is the body's notice, naming the program). Those rows are
// answered as they were.
func (r *Runner) diedAsTheJob(st *syntax.Stmt) bool {
	if r.killedNoticed && r.killedBySig == 0 {
		// A program the body ran as a child, whose own notice is written:
		// see jobbodykilled.go.
		return false
	}
	if _, parens := r.killed.(*syntax.Subshell); !parens || r.killedBySig != 0 {
		return true
	}
	tail, _ := forkTailOf(st)
	return tail == nil || r.killed == tail
}

// killedCommandText is the command written back out.
//
// Printed from the tree rather than quoted from the source, which is what the
// one shell that shows it does: `  cmd   x  >/dev/null  # note` comes back as
// `cmd x > /dev/null`, with the runs of spaces collapsed, the space put in
// after the operator and the comment gone. So this needs no record of the
// text — Stmt.Text is kept only for a background statement, and this is the
// evidence that the narrowness is right rather than an oversight.
//
// **Through the shell's own arrangement, not through a bare tree walk.** An
// external command is one line whichever way it is printed, which is the
// shape this notice carried for as long as it only ever reached one; a
// foreground subshell a signal ended (#4649) put a *compound* command in it
// and the two printers parted. Measured 2026-09-26 on bash 5.3.20 over a
// script file, `( kill $BASHPID` / `echo sender-ran-on )`: the reference
// writes `( kill $BASHPID; echo sender-ran-on )` on one line where a printer
// keeping the source's line structure writes two, and the notice is meant to
// be one line.
//
// It is **not** "the reference writes one line", which is the trap this is
// written down to keep: a compound body keeps newlines and puts them in
// places of its own — `( for i in 1 2;` / `do` / `    echo "$i";` /
// `done; if true; then` / `    kill $BASHPID;` / `fi )`. That is the
// arrangement the same shell writes a *program* back in, byte for byte
// across the probe scripts it was compared on, so this asks for that
// arrangement rather than inventing a second one. A dialect that has no such
// arrangement is unmoved: the zero [syntax.Layout] keeps the source's own
// lines, which is what this printed before (#4725).
func (r *Runner) killedCommandText() string {
	if r.killed == nil && r.killedExpr == nil {
		return ""
	}
	l := r.killedCommandLayout()
	if r.killedExpr != nil {
		// A pipeline a forked element of died in: see reportKilledElements.
		// The job is the pipeline and not its negation, which the shell
		// applies to the status afterwards: measured 2026-12-25 on bash
		// 5.3.20, `trap 'echo T' USR1; ! : | K` names `: | K` (#7597).
		if p, ok := r.killedExpr.(*syntax.Pipeline); ok && p.Negated {
			bare := *p
			bare.Negated = false
			return syntax.PrintExprWith(&bare, l)
		}
		return syntax.PrintExprWith(r.killedExpr, l)
	}
	return syntax.PrintWith(r.killed, l)
}

// killedCommandLayout is the arrangement a killed notice writes a command
// back in. See killedCommandText.
func (r *Runner) killedCommandLayout() syntax.Layout {
	l := r.scriptListingLayout
	// A *command*, and not a body. [syntax.Layout.BodyIsAlwaysBraced] is the
	// one field of that arrangement that is a fact about the caller rather
	// than about the shell — a function body written `f() ( … )` lists with
	// braces around it — and taking it as it stands wrote the notice as
	// `{ ( kill $BASHPID; echo sender-ran-on ); }`, which is not what was
	// measured and not a listing of anything.
	l.BodyIsAlwaysBraced = false
	// And a declaration in it is a nested one, never a script's own: the
	// command that died holds it, so it is spelled the way a definition
	// inside a listed body is, which is the function listing's header and
	// not the script listing's. Measured 2026-11-19 on bash 5.3.20, `( f() {
	// :; }; kill -USR1 $BASHPID )` writes `( function f () …` in its notice,
	// as `declare -f` writes a nested definition, where the whole-script
	// listing writes a declaration at its top `f () ` (#7419).
	l.FunctionHeader = r.functionLayout.FunctionHeader
	return l
}

// signalDescription is the shell's words for the signal.
//
// Two sources, because ksh93 carries its own table and says `Memory fault`
// where the machine says `Segmentation fault`. The other two that report use
// what the host calls it, which is why this is not one table written here.
func (r *Runner) signalDescription(sig syscall.Signal) string {
	if own, ok := r.diag().SignalDescriptions[sig]; ok {
		return own
	}
	return hostSignalDescription(sig)
}

// hostSignalDescription is what this machine calls a signal.
//
// The Go runtime's own table is the machine's: measured against every signal
// this shell could be made to report, its words are the platform's words with
// a small letter at the front — `segmentation fault` where the C library says
// `Segmentation fault`, on all nineteen. So this is that table with the first
// letter raised, rather than a copy of it written out here that would go
// stale against the host it is supposed to describe.
func hostSignalDescription(sig syscall.Signal) string {
	name := sig.String()
	if r, size := utf8.DecodeRuneInString(name); size > 0 {
		name = string(unicode.ToUpper(r)) + name[size:]
	}
	if !signalDescriptionCarriesItsNumber {
		return name
	}
	return name + ": " + strconv.Itoa(int(sig))
}

// killedBy reports the signal that ended a command, from the error a plain
// wait returns.
//
// The other path through here — a shell watching its own children, which is
// what job control needs — is told the signal directly and never sees an
// error at all.
func killedBy(err error) (syscall.Signal, bool) {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return 0, false
	}
	ws, ok := ee.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() {
		return 0, false
	}
	return ws.Signal(), true
}

// reportKilledElements reports the forked elements of a pipeline of n that died of
// a signal they sent themselves — a group kill aimed at the shell's own group,
// which reaches the element as a member of it — as the shell reports such
// parentheses (see compound.go). An element that is not the last is reported
// only where the dialect remarks on one, which reportKilled asks.
//
// Measured 2026-12-01 under `-c`, each shell in a process group of its own,
// with `trap 'echo T' USR1` in front of each line:
//
//	: | { kill -USR1 0; echo in1; }; echo out=$?
//	        bash 5.3.20   User defined signal 1: 30  : | { kill -USR1 0; …; }, T, out=158
//	        dash          User defined signal 1: 30, T, out=158
//	{ kill -USR1 0; echo in1; } | cat; echo out=$?
//	        bash 5.3.20   T, out=0: not the last element, so no notice
//	        dash          User defined signal 1: 30, T, out=0
//
// bash names the pipeline, the job the element was part of, which is handed in
// because the shell recorded nothing for a pipeline it forked; dash writes the
// sentence bare. Here, nothing was written for either (#7311).
func (r *Runner) reportKilledElements(p *syntax.Pipeline, subs []*Runner, n int) {
	for i, sub := range subs {
		if sub == nil || !sub.diedOfItsOwnSignal() || sub.diedAsAJob {
			continue
		}
		pid, asked := sub.anchoredGroup()
		if !asked {
			pid, _ = sub.SubshellProcessGroup()
		}
		mid := r.midPipeline
		r.midPipeline, r.killedExpr = i != n-1, p
		r.reportKilled(sub.diedOfSig, pid)
		r.midPipeline, r.killedExpr = mid, nil
	}
}

// reportAKilledSubstitution reports a command substitution's body that died of
// a signal it sent itself — a group kill aimed at the shell's own group, which
// reaches the body as a member of it — as the shell reports such parentheses,
// where the dialect does. Nothing is said where the shell is dying of the
// signal as well, or where this runner is itself a body the same signal ended
// while it waited — what a copy aimed at it is settled first, as parentheses
// settle it (see compound.go): measured 2026-12-02, dash writes the notice
// once for `x=$(x=$(kill -USR1 0); echo in1)`, from the shell at the top. See
// Semantics.ReportsAKilledCommandSubstitution (#7522).
func (r *Runner) reportAKilledSubstitution(sub *Runner) {
	// A signal no shell remarks on is settled before the question is put,
	// so that a body a write into a closed pipe ended asks nothing.
	if !sub.diedOfItsOwnSignal() || sub.diedAsAJob || quietSignal(sub.diedOfSig) ||
		!r.ask(r.sem().ReportsAKilledCommandSubstitution, "a command substitution killed by a signal being reported") {
		return
	}
	if dying := r.settleCopiesSignals(); dying || r.dyingOfASubshellsSignal() {
		return
	}
	pid, asked := sub.anchoredGroup()
	if !asked {
		pid, _ = sub.SubshellProcessGroup()
	}
	r.reportKilled(sub.diedOfSig, pid)
}

// reportsTheElementItself reports whether a notice a not-last pipeline
// element's runner is about to write is about the element itself — the job
// component the not-last question is about — rather than about a program the
// element ran. A program run inside a compound element is a command of its
// own, reported wherever it stands: measured 2026-12-02 on bash 5.3.20,
// `{ /bin/sh -c 'kill -USR1 $$'; echo in1; } | cat` names the program, and so
// do the `( … )` and three-element spellings, where `/bin/sh -c 'kill -USR1
// $$' | cat` says nothing (#7524).
func (r *Runner) reportsTheElementItself() bool {
	return r.killedExpr != nil || r.elementCmd == nil || r.killed == r.elementCmd
}
