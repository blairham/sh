// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"sync/atomic"
	"syscall"

	"github.com/blairham/sh/syntax"
)

// InterruptDeferral is what a shell does with an interrupt — SIGINT, from
// outside, untrapped — that arrives while it is waiting for a program it ran
// in the foreground. See Semantics.InterruptWaitsForTheProgram.
type InterruptDeferral int

const (
	// InterruptDeferralUnspecified is no answer, and is read as the
	// interrupt ending the shell where it lands, which is what this package
	// did before the question was asked.
	InterruptDeferralUnspecified InterruptDeferral = iota
	// InterruptEndsTheShell is zsh, dash and BusyBox ash: the shell dies of
	// it whatever the program it waits for does — but only once that program,
	// or the `( … )`, pipeline or substitution it is part of, is done. A
	// builtin holds nothing, so one in a `read`, a `wait` or a loop of its own
	// dies where the interrupt lands. See Runner.foregroundProgramEnded.
	InterruptEndsTheShell
	// InterruptWaitsForALoneProgram is ksh93: the shell waits for the
	// program, and dies of the interrupt only if the program did — but only
	// for a program the shell itself runs, not one in a pipeline or a
	// subshell.
	InterruptWaitsForALoneProgram
	// InterruptWaitsForAnyProgram is bash: the same wait, for a program
	// anywhere but in a command substitution.
	InterruptWaitsForAnyProgram
)

func (d InterruptDeferral) String() string {
	switch d {
	case InterruptEndsTheShell:
		return "ends the shell"
	case InterruptWaitsForALoneProgram:
		return "waits for a lone program"
	case InterruptWaitsForAnyProgram:
		return "waits for any program"
	}
	return "unspecified"
}

// interruptBox is what the shell and every clone of it share about an
// interrupt being held: how many foreground programs are being waited for,
// and whether one arrived while they were.
type interruptBox struct {
	waits   atomic.Int32
	pending atomic.Bool
	// sticky says the pending interrupt outlived the program it was held
	// for inside parentheses, where it waits for the next program or for the
	// parentheses to end. See Runner.interruptAtParenthesesEnd.
	sticky atomic.Bool
}

// InterruptHeld is the question a front end that owns the process asks when
// an untrapped SIGINT arrives from outside: whether this shell is holding it
// until the program it waits for is done. True records the arrival, which the
// shell then acts on or drops when the program ends; false means the
// interrupt is the front end's to act on now.
//
// Taken on the shell's own goroutine, before anything runs, and safe to call
// from the front end's signal goroutine after that.
func (r *Runner) InterruptHeld() func() bool {
	if r.interrupts == nil {
		r.interrupts = &interruptBox{}
	}
	box := r.interrupts
	return func() bool {
		if box.waits.Load() <= 0 {
			return false
		}
		box.pending.Store(true)
		return true
	}
}

// holdingInterrupts reports whether a foreground program this shell is about
// to wait for holds an interrupt, and counts the wait where it does. The
// matching call is foregroundProgramEnded.
func (r *Runner) holdingInterrupts() bool {
	if r.interrupts == nil || r.HoldInterrupts == nil || r.Interactive || r.bg != nil {
		return false
	}
	if r.pipeEnd != nil {
		// A `<(…)` body, which nothing waits for: the shell is busy with the
		// command that named it, and dies where the interrupt lands if that
		// is a builtin. Measured 2026-10-30, `read x < <(P); echo after`
		// with P sending SIGINT to `$$` and sleeping on: bash 5.3, bash 3.2,
		// ksh93 and zsh die of it at once, where this shell held it for P in
		// the bash dialect and carried on.
		return false
	}
	switch r.sem().InterruptWaitsForTheProgram {
	case InterruptEndsTheShell:
		// Anywhere the shell would be waiting for the program's process, a
		// substitution included: the death is the shell's either way, and
		// only its moment is held.
	case InterruptWaitsForAnyProgram:
		if r.inCommandSubst {
			return false
		}
	case InterruptWaitsForALoneProgram:
		if r.inCommandSubst {
			return false
		}
		if r.inSubshell && (!r.inParensBody || r.midPipeline) {
			// Inside parentheses it is held as at the top: that dialect
			// runs them in its own process. Not in a pipeline element or
			// anything else that forks — parentheses that are an element
			// but the last included, which are that fork. Measured
			// 2026-12-25 on ksh93u+, INT from another process 0.4 s in,
			// `trap 'echo "bye $?"' EXIT; (exit 7);` in front (#7510):
			//
			//	( /bin/sleep 2; echo in ) | /bin/cat; echo after
			//	                        bye 0, killed by INT at 0.4 s
			//	: | ( … ) | /bin/cat, { ( … ); } | /bin/cat,
			//	( ( … ) ) | /bin/cat    the same
			//	: | ( /bin/sleep 2; echo in ); echo after
			//	                        in, bye 258, killed at 2 s
			//
			// The forked element writes `in` at 2 s as an orphan there.
			// Here it is a goroutine and ends with the process, as an
			// element does when no EXIT trap is set. See
			// interruptAtParenthesesEnd.
			//
			// The last element of a pipeline the parentheses run is
			// theirs, though: it is the parentheses' body as far as
			// this goes (see runPipeline), so a program it runs holds the
			// interrupt as a lone one does, and a builtin holds nothing.
			// Measured 2026-12-25 on ksh93u+ the same way, INT to the
			// shell's pid alone, P being `exec /bin/sleep 2` (#7673):
			//
			//	( P | /bin/cat; echo in ); echo after
			//	( : | P; echo in ), ( P | /bin/cat | /bin/cat; echo in )
			//	                        in, killed by INT at 2 s
			//	( P | /bin/cat; echo in; /bin/sleep 0.1; echo in2 )
			//	                        in, in2, after, exit 0
			//	( P | read x; echo in ) killed by INT at 0.4 s
			//	P | /bin/cat; echo after
			//	                        killed by INT at 0.4 s: not in
			//	                        parentheses, nothing holds it
			return false
		}
		if !r.inSubshell && r.lastElementsCommand != nil && r.runningSimple == r.lastElementsCommand {
			// The last element of a pipeline, run here, that is one command
			// in braces with nothing else in them: that dialect reads `{ P;
			// }` as `P`, and a program ending a pipeline holds nothing.
			// What decides is the braces holding the one command and
			// nothing on them. Measured 2026-12-25 on ksh93u+, INT from
			// another process 0.4 s into `/bin/sleep 2` writing to the
			// pipe (#7663):
			//
			//	P | { /bin/cat; }; echo after   killed by INT at 0.4 s
			//	P | { { /bin/cat; }; }, P | { x=1 /bin/cat; },
			//	P | { command /bin/cat; }       the same
			//	P | { /bin/cat; } 2>/dev/null   after, exit 0 at 2 s
			//	P | { :; /bin/cat; }, P | { ! /bin/cat; },
			//	P | { f; } with f running cat   the same
			//
			// Only at the top: inside parentheses, which that dialect runs
			// in a process of its own, the signal never reaches the
			// pipeline at all, and `( P | { /bin/cat; }; echo in )` writes
			// `in` and dies at 2 s there.
			return false
		}
	default:
		return false
	}
	r.HoldInterrupts()
	if r.interrupts.sticky.Swap(false) {
		// A later program clears an interrupt left pending inside
		// parentheses. See interruptAtParenthesesEnd.
		r.interrupts.pending.Store(false)
	}
	r.interrupts.waits.Add(1)
	return true
}

// commandInBraces is the simple command c comes to once braces holding it
// alone, with no redirection on them, are taken off — c itself where it is
// one — and nil where c is anything more: a second statement, a `!`, a
// `time`, a `&`, or a pipeline of more than one element.
func commandInBraces(c syntax.Command) *syntax.SimpleCmd {
	for {
		switch x := c.(type) {
		case *syntax.SimpleCmd:
			return x
		case *syntax.Group:
			if len(x.Redirs) > 0 || len(x.List) != 1 {
				return nil
			}
			st := x.List[0]
			if st.Background || st.Coprocess || st.Disown {
				return nil
			}
			p, ok := st.Expr.(*syntax.Pipeline)
			if !ok || p.Negated || len(p.Cmds) != 1 {
				return nil
			}
			c = p.Cmds[0]
		default:
			return nil
		}
	}
}

// foregroundProgramEnded is the wait over: an interrupt that arrived during
// it ends the shell if the program died of one too, and is dropped once no
// program is left being waited for. Measured 2026-10-02 under `-c`:
//
//	/bin/sh -c "kill -INT \$PPID; sleep 0.2; exit 4"; echo survived $?
//	        bash 5.3.20, bash 3.2.57, ksh93u+: survived 4
//	        zsh 5.9.2, dash, BusyBox ash: die, 130
//	/bin/sh -c "kill -INT \$PPID; sleep 0.2; kill -INT \$\$; sleep 1"; echo …
//	        all six die, 130
//	… & read -t 1 x </dev/zero          a builtin: bash and ksh93 die, 130
//	f() { /bin/sh -c "kill -INT \$PPID; sleep 0.1"; echo inf; }; f
//	        bash, ksh93: inf, survived
//	/bin/sh -c "kill -INT \$PPID; sleep 0.1" | cat; echo survived
//	        bash: survived; ksh93: dies, 130
//	x=$(/bin/sh -c "kill -INT \$PPID; sleep 0.1"); echo survived
//	        bash 5.3.20 and ksh93: die, 130 (bash 3.2.57 survives)
//
// In zsh, dash and BusyBox ash the program decides nothing: the shell dies of
// the interrupt whatever the program did, once it is done. Measured
// 2026-10-30 under `-c`, SIGINT sent to the shell's pid alone from another
// process 0.4 s in, or by the program itself to `$$` before it writes a
// marker file and exits (#7059):
//
//	/bin/sleep 1.5; echo after           killed by INT at 1.5 s, nothing
//	( /bin/sleep 1.5; echo in ); echo …  `in`, then killed at 1.5 s
//	x=$(/bin/sleep 1.5; echo in); …      killed at 1.5 s, nothing
//	f() { /bin/sleep 1.5; echo inf; }; f killed at 1.5 s, nothing
//	/bin/sleep 1.5 | /bin/cat; echo …    killed at 1.5 s, nothing
//	read x; …, a busy loop, `wait`       killed at 0.4 s
//
// in all three, with the marker written before the shell died in every row
// that waits. This shell died at 0.4 s in every row and left the program
// running. The death is recorded for the shell at the top, which takes it at
// its next command: a `( … )` or a pipeline element is a copy that never
// takes one, so it runs to its end first, as the child it stands for would —
// the reference's child was never sent the signal at all.
func (r *Runner) foregroundProgramEnded(diedOfInterrupt bool) {
	box := r.interrupts
	if r.SettleInterrupts != nil && box.waits.Load() <= 1 {
		// The last hold is ending, and an interrupt the program sent as it
		// exited may still be on its way to the front end: the kernel
		// marked it pending before the program's exit, but the front end
		// hears of it on a goroutine. Answered after the count below, it
		// would be taken as one that came after the program and end the
		// shell, which the reference never does — it sees the interrupt
		// while it is still waiting. So let every interrupt received so far
		// be answered first, while it is still held. Measured 2026-12-02
		// under 24 busy loops, `/bin/sh -c "kill -INT $$"; echo after`:
		// bash 5.3.20 survived 60 of 60, this shell died 1 time in 40
		// (#7556).
		r.SettleInterrupts()
	}
	left := box.waits.Add(-1)
	if !box.pending.Load() {
		return
	}
	if diedOfInterrupt || r.sem().InterruptWaitsForTheProgram == InterruptEndsTheShell {
		box.pending.Store(false)
		r.recordSharedDeath("INT", syscall.SIGINT)
		return
	}
	if left <= 0 {
		if r.inParensBody && r.sem().InterruptWaitsForTheProgram == InterruptWaitsForALoneProgram {
			box.sticky.Store(true)
			return
		}
		box.pending.Store(false)
	}
}

// interruptAtParenthesesEnd is the end of a `( … )` body with an interrupt
// still pending from a program inside it, which ends the shell in the dialect
// that holds one for a lone program — and which runs parentheses in its own
// process, so the interrupt was the shell's all along. Measured 2026-10-02 on
// ksh93u+ under `-c`, the program sending SIGINT to the shell (#5541):
//
//	( P; echo in $? ); echo after $?          in 0, then 130
//	( P; echo in $?; /bin/sleep 0.1; echo in2 ); echo after $?
//	                                          in 0, in2, after 0: the next
//	                                          program clears it
//	( ( P; echo inner ); echo outer ); echo after
//	                                          inner, then 130
//	P; echo survived $?                       survived 0: at the top level
//	                                          it is dropped
//
// It reports whether the shell is to die of it.
func (r *Runner) interruptAtParenthesesEnd() bool {
	box := r.interrupts
	if box == nil || !box.sticky.Load() || !box.pending.Load() {
		return false
	}
	box.sticky.Store(false)
	box.pending.Store(false)
	return true
}

// holdInterruptsForParentheses holds an interrupt from outside for the length
// of a `( … )` body the shell at the top runs, in the dialect whose interrupt
// waits for any program, and hands back the end of the hold, told whether the
// body died of an interrupt itself.
//
// The reference runs the body in a child and is waiting for that child, which
// the signal never reached — so it is dropped as the child exits normally,
// whatever the body was doing when it arrived. Measured 2026-12-02 on bash
// 5.3.20 under `-c`, in a session of its own with SIGINT sent to the shell's
// pid alone 0.4 s in (#7458):
//
//	( x=$(/bin/sleep 1.5; echo in >&2); echo sub ); echo after
//	                                    in, sub, after, 0 at 1.5 s
//	( x=$( ( /bin/sleep 1.5 ); echo in >&2); echo sub ); echo after
//	                                    the same
//	( read -t 1.5 y </dev/zero; echo sub ); echo after
//	                                    sub, after, 0 at 1.5 s
//	( /bin/sleep 1.5; echo sub ); echo after     sub, after, 0
//
// where this shell died of the interrupt on the first three: a substitution
// inside the copy held nothing, and neither did a builtin, so the interrupt
// had nobody waiting for it and was taken. The program-by-program count goes
// on inside, so a program the body waits for still answers for itself; the
// hold only keeps the interrupt from being taken between them.
func (r *Runner) holdInterruptsForParentheses() (end func(diedOfInterrupt bool)) {
	if r.interrupts == nil || r.HoldInterrupts == nil || r.Interactive || r.bg != nil ||
		r.pipeEnd != nil || r.inCommandSubst || r.inSubshell ||
		r.sem().InterruptWaitsForTheProgram != InterruptWaitsForAnyProgram {
		return func(bool) {}
	}
	r.HoldInterrupts()
	r.interrupts.waits.Add(1)
	return r.foregroundProgramEnded
}

// holdInterruptsForASubstitution holds an interrupt from outside for the
// length of a `$( … )` the shell at the top is waiting for, in the dialect
// whose interrupt waits for any program, and hands back the end of the hold:
// an interrupt that arrived during it ends the shell there and then, before
// the command the substitution was a word of runs.
//
// The whole body is what is waited for, and not only the programs in it: the
// reference runs the body in a child and is waiting for that child. Measured
// 2026-12-01 on bash 5.3.20 under `-c`, in a session of its own with SIGINT
// sent to the shell's pid alone 0.4 s in (#7090):
//
//	x=$(/bin/sleep 1.5; echo in >&2); echo after     `in`, killed at 1.5 s
//	x=$(/bin/sleep 1.5; /bin/sleep 0.5; echo in >&2) `in`, killed at 2.0 s
//	x=$(read -t 2 y </dev/zero; echo in >&2)         `in`, killed at 2.0 s
//	echo "$(/bin/sleep 1.5; echo in)"; echo after    nothing, killed at 1.5 s
//	/bin/sleep 1.5; echo after                       `after`, 0: not a death
//
// where this shell died at 0.4 s on the first four. bash 3.2.57 and ksh93u+
// die at 0.4 s, and nothing models that answer. Only the outermost
// substitution holds: one inside it is the child's, already held.
func (r *Runner) holdInterruptsForASubstitution() (end func()) {
	if r.interrupts == nil || r.HoldInterrupts == nil || r.Interactive || r.bg != nil ||
		r.pipeEnd != nil || r.inCommandSubst || r.inSubshell ||
		r.sem().InterruptWaitsForTheProgram != InterruptWaitsForAnyProgram {
		return func() {}
	}
	box := r.interrupts
	r.HoldInterrupts()
	box.waits.Add(1)
	return func() {
		box.waits.Add(-1)
		if !box.pending.Load() {
			return
		}
		box.pending.Store(false)
		r.signalDeath("INT", syscall.SIGINT)
	}
}
