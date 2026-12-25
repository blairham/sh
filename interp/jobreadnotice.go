// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "slices"

// With no monitor and no prompt, one dialect reports a background job a
// signal ended when it next reads a line of its program, if nothing has
// reported the job by then: not as the job ends, and not at all where no
// further line is read. This is the moment a lastpipe element's notice is
// written (see lastpipenotice.go), and the notice is the one a `wait` naming
// the job would write.
//
// Measured 2026-12-25 under `-c` on GNU bash 5.3.20, K being `/bin/sh -c
// 'kill -USR1 $$'`. Every row writes the notice before the line that follows
// runs:
//
//	K & /bin/sleep 0.3; echo a⏎echo b   a, bash: line 2: N User defined
//	                                    signal 1: 30  K, then b
//	K & /bin/sleep 0.3; echo a          a, and nothing else: no read
//	K &⏎/bin/sleep 0.3⏎echo b⏎echo c    the notice at line 3
//	K & /bin/sleep 0.3⏎⏎⏎echo b         at line 2, not at line 4
//	f() { K & /bin/sleep 0.3; echo in; }⏎f⏎echo b
//	                                    in, then the notice at line 3
//	: | K & /bin/sleep 0.3⏎echo b       the two-row listing at line 2
//	K & /bin/sleep 0.3; wait⏎echo b     the notice at line 2: a bare `wait`
//	                                    leaves it
//	K & p=$!; /bin/sleep 0.3⏎wait $p    the notice at line 2, and the wait
//	                                    is 158 and writes nothing more
//	K & /bin/sleep 0.3; wait $!⏎echo b  the `wait`'s notice at line 1 only
//	K & /bin/sleep 0.3; jobs⏎echo b     the listing's row only
//	/bin/sh -c 'kill $$' & …⏎echo b     nothing: a TERM, as for a `wait`
//	trap 'echo T' USR1; K & …⏎echo b    nothing: a signal the shell traps
//	( K & /bin/sleep 0.3; echo in )⏎…   nothing: the subshell reads no line
//
// From a script file or standard input the read that finds the end writes it
// too: a script whose last line is `K & /bin/sleep 0.3` writes the notice
// located at line 2. bash 3.2.57 writes the same notice as soon as it learns
// of the death, at the line it is running, and dash, ksh93u+ and zsh 5.9.2
// write nothing on any row. Here, before, nothing was written on any row
// (#7645).
//
// bash learns of the death when its child is reaped, which happens whenever
// the signal arrives. Here a job's end is learned as its goroutine records
// it, so the jobs looked at are the ones finished at the read, after waiting
// for any whose program has already exited. See awaitAReapedProgramsJob.

// owesAReadNotice reports whether j is a background job whose end the shell
// reports at its next read: a signal ended it, the dialect holds the notice,
// and there is no monitor and no prompt.
func (r *Runner) owesAReadNotice(j *Job) bool {
	if j == nil || j.fgPipeline || !j.Finished() || (j.EndSig == 0 && j.killedListing == nil) {
		return false
	}
	return r.diag().KilledJobNoticeWaitsForTheNextRead && !r.monitor && !r.JobControl
}

// holdAJobForTheRead keeps the notice of a job that a bare `wait` is about to
// take out of the table, so that the next read can still report it.
func (r *Runner) holdAJobForTheRead(j *Job) {
	if !r.owesAReadNotice(j) {
		return
	}
	held := r.ownHeldNotices()
	held.mu.Lock()
	defer held.mu.Unlock()
	held.list = append(held.list, heldNotice{job: j})
}

// jobsKilledBeforeTheRead takes the jobs still in the table that owe a
// notice at this read out of it, and returns them as held notices, in the
// table's order.
func (r *Runner) jobsKilledBeforeTheRead() []heldNotice {
	if !r.diag().KilledJobNoticeWaitsForTheNextRead {
		return nil
	}
	var owed []heldNotice
	for _, j := range slices.Clone(r.jobs) {
		if j == nil || j.fgPipeline {
			continue
		}
		r.awaitAReapedProgramsJob(j)
		if !r.owesAReadNotice(j) {
			continue
		}
		owed = append(owed, heldNotice{job: j})
		// Reported now, so it leaves the table as a `wait` naming it would
		// take it out: a `wait $p` after this is 158 and writes nothing.
		r.reap(j)
	}
	return owed
}

// noticeAJobAtTheRead writes the notice a `wait` naming j would write, at the
// line the shell has read to. The quiet rules are a `wait`'s: nothing for a
// TERM, and nothing for a signal the shell traps.
func (r *Runner) noticeAJobAtTheRead(j *Job) {
	if j.saidAtARead {
		return
	}
	j.saidAtARead = true
	if r.writeAJobsKilledListing(j) {
		return
	}
	r.noticeWaitedSignalIn(j, j.Status, "")
}
