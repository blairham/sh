// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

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
// commands, and its EXIT trap runs with the death set aside. A body the
// death finds anywhere else — in a pipeline, a `( … )` or a substitution of
// its own, whose waits are not given up — is still ended from outside at
// once and runs no trap, where bash and ksh93 run it there too (#7676).

// abandonForTheDeath reports whether a death ends the job from outside the
// body, recording that it did; false where the body ends the job itself after
// its EXIT trap.
func (b *bodyInbox) abandonForTheDeath() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.trapWaits {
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

// waitingWithItsTrap marks the body as waiting for a program of its own with
// an EXIT trap it runs on a death, where it is, and hands back what ends the
// mark. Taken before the program starts, so a death that arrives as soon as
// the program runs already finds it.
func (r *Runner) waitingWithItsTrap() (done func()) {
	b := r.inbox
	if b == nil || r.exitTrap == nil || r.sem().ExitTrapRunsOnSignalDeath != Yes {
		return func() {}
	}
	b.mu.Lock()
	if b.abandoned {
		b.mu.Unlock()
		return func() {}
	}
	b.trapWaits = true
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		// Kept where a death came: the body is ending the job itself now,
		// and the goroutine that would end it from outside may not yet
		// have looked.
		if b.fatal == 0 {
			b.trapWaits = false
		}
		b.mu.Unlock()
	}
}
