// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"errors"
	"syscall"
)

// A background body killed by a signal runs its own EXIT trap, in the
// dialect that runs one on a death, before the job ends. Measured 2026-12-25
// under `-c`, each shell in a process group of its own, TERM sent to `$!` once
// the program had opened a fifo, `P` being a program that sleeps a second and
// writes `woke`:
//
//	{ trap 'echo h' EXIT; P; } & …; kill -TERM $!; wait $!; echo st=$?
//	        bash 5.3.20, bash 3.2.57: h, st=143, woke
//	        ksh93u+: h, the Terminated notice, st=271, woke
//	        zsh 5.9.3, dash: no h
//	{ trap 'echo h' EXIT; P; echo after; } &, ( trap 'echo h' EXIT; P ) &
//	        the same
//
// so it is ExitTrapRunsOnSignalDeath that decides, read for the body as it is
// for the shell, and the trap runs before `wait` answers. This shell ran none:
// the job was ended from outside the body the moment the signal arrived (see
// abandonOnDeath), and the body's trap, when it came to run, met the death
// again at its first command and stopped there.
//
// So a body waiting for a program with such a trap standing is left to end
// the job itself: its wait is given up for the death on the spot (see
// Runner.waitForBackgroundProcess), it dies at its next moment between
// commands, and its EXIT trap runs with the death set aside.
//
// **And a body waiting for a copy of its own**: a pipeline, a `( … )` or a
// substitution. Measured 2026-12-25 the same way, `P` writing `woke` to
// standard error after its second, the brace body being `{ trap 'echo h'
// EXIT; B; echo after; } &`:
//
//	B                     bash 5.3.20   bash 3.2.57   ksh93u+
//	P | cat, : | P        h at once     h at once     h at once
//	x=$(P), x=$(P | cat)  h at once     woke, h       woke, h
//	( P ), ( P; : )       h at once     h at once     woke, h
//
// with no `after` anywhere, and zsh and dash writing no h at all, as for a
// lone program. A death the body takes in a pipeline ends its wait at once
// and leaves the elements running; ksh93 holds one landing in a `( … )` or
// `$( … )` to the end of it, which is SignalDeathWaitsForAnUnforkedSubshell
// read for a body as it is read for the shell at the top. bash 3.2 holds it
// for the substitution alone, as that axis already records, unmodeled.
// This shell ran no h in any row: the job was ended from outside at once,
// since the copies' waits were not given up (#7676).
//
// So a copy made inside such a body carries the body's inbox (bodyDeath):
// its waits for a program count as the body's, so the job is not abandoned
// while they stand, and they are given up for the death as the body's own
// are, with the copy stopping at its next command as a copy of the shell at
// the top stops for a death from outside (see outsidedeath.go) — so the
// body gets its turn, dies, and runs the trap. Inside a `( … )` or `$( … )`
// in the dialect that holds the death there (bodyDeathHeld), the waits still
// count and are not given up, and the body dies once the subshell is over.

// abandonForTheDeath reports whether a death ends the job from outside the
// body, recording that it did; false where the body ends the job itself after
// its EXIT trap.
func (b *bodyInbox) abandonForTheDeath() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.trapWaits > 0 {
		return false
	}
	b.abandoned = true
	return true
}

// wasAbandoned reports whether a death already ended the job from outside.
func (b *bodyInbox) wasAbandoned() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.abandoned
}

// setAside sets the death aside for the body's EXIT trap, or takes it back.
func (b *bodyInbox) setAside(aside bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.aside = aside
}

// dying is what a wait in the body gives up for: the death, unless it is
// set aside for the body's EXIT trap.
func (b *bodyInbox) dying() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.aside {
		return nil
	}
	return b.died
}

// holdTheBodysDeathIn marks sub, a `( … )` or `$( … )` r is about to run, as
// one that waits a body's death out, in the dialect that holds a death to the
// end of such a subshell. Not one that is a pipeline element but the last,
// which is a fork of its own the body does not wait for.
func (r *Runner) holdTheBodysDeathIn(sub *Runner) {
	if sub.bodyDeath != nil && !r.midPipeline && r.sem().SignalDeathWaitsForAnUnforkedSubshell == Yes {
		sub.bodyDeathHeld = true
	}
}

// trapWaitsOn is the inbox a wait for a program of r's counts on, and the
// one a copy r makes carries: the body's own where it has an EXIT trap it
// runs on a death, or the one a copy carries.
func (r *Runner) trapWaitsOn() *bodyInbox {
	if r.inbox == nil {
		return r.bodyDeath
	}
	if r.exitTrap == nil || r.sem().ExitTrapRunsOnSignalDeath != Yes {
		return nil
	}
	return r.inbox
}

// bodysDying is what a wait for a program of r's gives up for on a body's
// death: the body's own inbox, or the one a copy carries where it is not
// held. Nil where there is nothing to give up for.
func (r *Runner) bodysDying() <-chan struct{} {
	if r.inbox != nil {
		return r.inbox.dying()
	}
	if r.bodyDeath == nil || r.bodyDeathHeld {
		return nil
	}
	return r.bodyDeath.dying()
}

// errAbandonedForTheBodysDeath is a copy's wait for a foreground program
// given up for the death of the background body the copy is in.
var errAbandonedForTheBodysDeath = errors.New("abandoned for the body's death")

// giveUpForTheBodysDeath records that a wait bodysDying selected on was given
// up for the body's death, and is the signal of that death.
func (r *Runner) giveUpForTheBodysDeath() syscall.Signal {
	b := r.inbox
	if b == nil {
		b = r.bodyDeath
	}
	if b == nil {
		return 0
	}
	b.mu.Lock()
	b.givenUp = true
	b.mu.Unlock()
	_, sig := b.death()
	return sig
}

// takeTheBodysDeath stops the body for the death it was handed, and reports
// whether there was one: the shell at the top taking a death from outside,
// read for the body. The EXIT trap reads the status the interrupted command
// began with where a wait was given up for the death — the body's own or a
// copy's — as the shell at the top's does (see Runner.actOnOutsideDeath), and
// otherwise what the body holds. Measured 2026-12-25 under `-c`, each shell in
// a process group of its own, TERM sent to `$!` once the program had opened a
// fifo, `P` a program that sleeps a second:
//
//	{ trap 'echo h $?' EXIT; B; echo after; } & …; kill -TERM $!
//	B                        bash 5.3.20   bash 3.2.57   ksh93u+
//	(exit 7); P              h 7           h 7           h 7
//	(exit 3); P, true; P     h 3, h 0      h 3, h 0      h 3, h 0
//	(exit 3); true && P      h 0           h 0           h 0
//	(exit 3); ( P )          h 3           h 3           woke, h 0
//	(exit 3); x=$(P)         h 3           woke, h 3     woke, h 0
//	(exit 3); P | cat        h 3           h 0           h 0
//	f() { (exit 3); P; }; f  h 3           h 3           h 271
//
// the same with HUP, USR1 and ALRM. This shell read 128+N in every row (#7694):
// the given-up wait's status. So the status before the command decides, not
// the signal. ksh93's `( … )` and `$( … )` hold the death to their end, and
// read the 0 the program left (bodyDeathHeld); a pipeline reads what
// Semantics.DeathDuringAPipelineShowsTheStatusBeforeIt says, as at the top
// (see Runner.aPipelineGaveUpForADeath); and a function call what
// Semantics.DeathInAFunctionEndsTheCallAsKilled says (see
// Runner.showTheExitTrapOf). bash 3.2's `$( … )` and pipeline rows are
// unmodeled, as at the top.
func (r *Runner) takeTheBodysDeath() bool {
	name, sig := r.inbox.death()
	if sig == 0 {
		return false
	}
	shown := r.status
	r.inbox.mu.Lock()
	gaveUp := r.inbox.givenUp
	r.inbox.mu.Unlock()
	if gaveUp {
		shown = r.statusWhenTheCommandBegan
	}
	r.diedAsAJob = true
	r.signalDeath(name, sig)
	r.showTheExitTrapOf(shown, name, sig, deathLanded{fromOutside: true, gaveUpAWait: gaveUp})
	return true
}

// stopForTheBodysDeath stops a copy carrying a body's death at its next
// command once the body is dying, as `exit` stops it, so the body gets its
// turn; false anywhere else.
func (r *Runner) stopForTheBodysDeath() bool {
	if r.inbox != nil || r.bodyDeath == nil || r.bodyDeathHeld {
		return false
	}
	if _, sig := r.bodyDeath.death(); sig == 0 {
		return false
	}
	r.ctl, r.abandon, r.errexitStopped = controlExit, abandonRequested, false
	return true
}

// waitingWithItsTrap marks the body as waiting for a program — its own or a
// copy's — with an EXIT trap it runs on a death, where it is, and hands back
// what ends the mark. Taken before the program starts, so a death that
// arrives as soon as the program runs already finds it.
func (r *Runner) waitingWithItsTrap() (done func()) {
	b := r.trapWaitsOn()
	if b == nil {
		return func() {}
	}
	b.mu.Lock()
	if b.abandoned {
		b.mu.Unlock()
		return func() {}
	}
	b.trapWaits++
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		// Kept where a death came: the body is ending the job itself now,
		// and the goroutine that would end it from outside may not yet
		// have looked.
		if b.fatal == 0 {
			b.trapWaits--
		}
		b.mu.Unlock()
	}
}
