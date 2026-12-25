// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"sync"
	"syscall"
)

// Under `shopt -s lastpipe`, with no job control, one dialect runs the last
// element of a pipeline in the shell itself — and a program that element runs
// and a signal kills is reported the way a background job's death is: not as
// it happens, but when the shell next reads a line of its program, and
// located at the line after the one the pipeline was read from.
//
// Measured 2026-12-25 on GNU bash 5.3.20, K being `/bin/sh -c 'kill -USR1
// $$'`, each script preceded by `shopt -s lastpipe` on its line:
//
//	: | K; echo out=$?           under -c: out=158 and nothing else
//	: | K⏎echo next              bash: line 2: N User defined signal 1: 30  K
//	                             before next — K alone, never the listing
//	: | K; echo a⏎echo b         a, then the notice at line 2, then b
//	: | K⏎⏎⏎echo next            the notice at line 2, not at line 4
//	for …; do⏎: | K⏎done⏎echo n  both notices at line 4, after the loop
//	: | f, : | { K; echo x; }    the same: K is a program the shell ran
//	: | ( K )                    the same, naming ( K ): the fork became K
//	: | ( K; echo x )            nothing at all: the subshell reaped K
//	( : | K ), x=$(: | K)        nothing at all: the subshell reads no line
//	: | K; wait                  nothing at all: the wait let it go
//	trap … USR1; : | K⏎echo n    `User defined signal 1: 30  K`, bare
//	: | K (script file, last)    the notice at the line after, at the end
//
// Without `shopt -s lastpipe` every row is the listing #7575 measured,
// written as the pipeline ends; and a program after the pipeline on the same
// line, `: | { K; }; K`, is reported as it ends, ahead of the held one. So
// whether the program ran inside the last element of a pipeline the shell
// kept is what decides. Under `-c` the notice is written only where a further
// command is read; from a script file or standard input the read that finds
// the end writes it too. Here, every row wrote the job listing, or K's
// located notice, as the program ended (#7617).
//
// A notice a subshell inside the element holds is owed at that subshell's
// next read, which never comes, so it is written nowhere: only the shell's
// own deaths, and a `( … )` whose fork became the program, reach the list the
// driver reads from.

// heldNotice is one killed-command notice the shell owes at its next read.
type heldNotice struct {
	sig     syscall.Signal
	pid     int
	command string
	trapped bool
	// job, where set, is a background job a signal ended that a bare `wait`
	// took out of the table before the read that reports it. The rest of
	// the fields are unused then. See jobreadnotice.go.
	job *Job
}

// heldNotices is the shell's list of them, shared with the copies that run
// the last element of a pipeline on its behalf.
type heldNotices struct {
	mu   sync.Mutex
	list []heldNotice
}

// ownHeldNotices is this runner's list, made on first use. A copy starts with
// none of its own: see Runner.clone.
func (r *Runner) ownHeldNotices() *heldNotices {
	if r.heldNotices == nil {
		r.heldNotices = &heldNotices{}
	}
	return r.heldNotices
}

// keepsTheLastElementForNotices reports whether this runner runs the last
// element of a pipeline as the shell, in the dialect that holds the notice
// for a program that element runs. Not inside a background job, whose fork
// reports what it reaps as it reaps it: measured, `shopt -s lastpipe; : | {
// K; } & wait` writes K's notice at once.
func (r *Runner) keepsTheLastElementForNotices() bool {
	return r.keepsLastPipelineElement && !r.monitor && r.bg == nil && r.inJob == nil &&
		r.diag().KilledNoticeUnderLastpipeWaitsForTheNextRead
}

// holdsALastpipeNotice reports whether the death being reported is one the
// shell holds for its next read, and holds it — or lets it go, where it is a
// subshell's inside the element. See the measurements above.
func (r *Runner) holdsALastpipeNotice(sig syscall.Signal, pid int) bool {
	held := r.lastpipeHeld
	if held == nil {
		return false
	}
	switch depth := r.subshellDepth - r.lastpipeDepth; {
	case depth == 0:
	case depth == 1 && r.parensFork != nil && r.killed == r.parensFork:
		// Parentheses whose fork became the program: the shell reaps it.
	default:
		// A program a subshell inside the element reaped, which that
		// subshell would report at a read it never makes.
		return true
	}
	trapped := r.trapsTheSignal(sig)
	if r.lastElementOf != nil && sig > 0 && sig < 64 {
		// A copy standing in for the shell, whose own table a pipeline
		// element's copy does not carry: the shell's, read as it started.
		trapped = r.shellTrapsAtTheElement&(1<<uint(sig)) != 0
	}
	n := heldNotice{sig: sig, pid: pid, command: r.killedCommandText(), trapped: trapped}
	held.mu.Lock()
	defer held.mu.Unlock()
	held.list = append(held.list, n)
	return true
}

// letHeldNoticesGo forgets the notices the shell holds, which a `wait` does.
// Not a job's: measured, `K & /bin/sleep 0.3; wait; wait⏎echo b` still
// writes K's notice at line 2. See jobreadnotice.go.
func (r *Runner) letHeldNoticesGo() {
	if r.heldNotices == nil {
		return
	}
	r.heldNotices.mu.Lock()
	defer r.heldNotices.mu.Unlock()
	kept := r.heldNotices.list[:0]
	for _, n := range r.heldNotices.list {
		if n.job != nil {
			kept = append(kept, n)
		}
	}
	r.heldNotices.list = kept
}

// WriteHeldNotices writes the killed-command notices the shell has held for
// its next read, and forgets them: the front end calls it as it reads the
// next unit of the program, and at the end of a program not given by `-c`.
// Each is located at the line after the last one the shell ran, which is
// where it has read to.
func (r *Runner) WriteHeldNotices() {
	var list []heldNotice
	if r.heldNotices != nil {
		r.heldNotices.mu.Lock()
		list = r.heldNotices.list
		r.heldNotices.list = nil
		r.heldNotices.mu.Unlock()
	}
	// And the background jobs a signal ended that are still in the table.
	list = append(list, r.jobsKilledBeforeTheRead()...)
	if len(list) == 0 {
		return
	}
	defer func(line int) { r.line = line }(r.line)
	r.line = r.programEnd
	dg := r.diag()
	for _, n := range list {
		if n.job != nil {
			r.noticeAJobAtTheRead(n.job)
			continue
		}
		if n.trapped && dg.KilledCommandNoticeForATrappedSignal != "" {
			r.noticef("%s\n", Wording(dg.KilledCommandNoticeForATrappedSignal, "%-27[1]s%[2]s",
				r.signalDescription(n.sig), n.command))
			continue
		}
		r.killedNotice(n.sig, n.pid, n.command)
	}
}
