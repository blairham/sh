// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strings"
	"sync"
	"syscall"

	"github.com/blairham/sh/syntax"
)

// A pipeline whose last element is the program a signal ended is reported, in
// one dialect, as the job it is: every element on a row of its own, each with
// its process id and its state, rather than one notice naming the program.
//
// Measured 2026-12-25 under `-c`, the shell the leader of its own process
// group, on GNU bash 5.3.20, K being `/bin/sh -c 'kill -USR1 $$'` and K2 the
// same with USR2; the rows after the first are indented five columns:
//
//	: | K                 Done / User defined signal 1: 30  | K
//	: | : | K             Done / (blank) | : / User defined signal 1: 30  | K
//	false | K             Exit 1 / …
//	yes | K               Broken pipe: 13 / …
//	K2 | K                User defined signal 2: 31 / …
//	( K2 ) | K            the same: the fork became K2
//	{ K2; } | K           K2's own notice, then Exit 159 / …
//	K | K                 User defined signal 1: 30 / (blank) | K
//	: | ( K )             Done / User defined signal 1: 30  | ( K )
//	! : | K, f() { : | K; }; f, : | K && echo y, ( : | K )
//	                      the same two rows
//	: | { K; }            the located notice naming K: a program the
//	                      element's fork ran, which it reports itself
//	: | /bin/sh -c 'kill $$'
//	                      Terminated: 15             : | /bin/sh -c 'kill $$'
//	                      bare, naming the pipeline, as SIGTERM is everywhere
//
// A state the first row already wrote is left blank, and it is the *first*
// row's that is compared, not the row above. The listing is written once
// every element has been reaped — an earlier element still reading when K
// dies is `Done` by then — so it waits for the pipeline here too. Here, every
// row above wrote the located notice naming K (#7575).

// pipelineElementEnd is what a pipeline element records of its own end,
// shared with every copy of the runner that runs it: the first process it
// started, the signal that ended the element itself where one did, and
// whether the notice for that death was left to the shell's listing.
type pipelineElementEnd struct {
	mu sync.Mutex
	// pid is the first process the element started.
	pid int
	// sig is the signal the element's own process died of, and sigPid that
	// process.
	sig    syscall.Signal
	sigPid int
	// listed says the last element's notice was held back for the listing.
	listed bool
}

// elementEndRecord is a copy of a pipelineElementEnd, read once the element
// is over.
type elementEndRecord struct {
	pid, sigPid int
	sig         syscall.Signal
	listed      bool
}

// record is a copy of e, or the zero record where there is none.
func (e *pipelineElementEnd) record() elementEndRecord {
	if e == nil {
		return elementEndRecord{}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return elementEndRecord{pid: e.pid, sigPid: e.sigPid, sig: e.sig, listed: e.listed}
}

// noteElementProcess records pid as the element's, where it is the first.
func (r *Runner) noteElementProcess(pid int) {
	e := r.elementEnd
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pid == 0 {
		e.pid = pid
	}
}

// noteElementDeath records that sig ended the element's own process, pid:
// the element is the program, or parentheses whose fork became it. A program
// the element's fork ran is not the element's end — the fork exits after it
// with a status of its own — and is not recorded.
func (r *Runner) noteElementDeath(sig syscall.Signal, pid int) {
	e := r.elementEnd
	if e == nil || r.elementCmd == nil || r.killedExpr != nil || r.killed != r.elementCmd {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.sig, e.sigPid = sig, pid
}

// isTheLastElementsOwnDeath reports whether the death being reported is the
// last pipeline element's own, in the dialect that lists the pipeline for it.
func (r *Runner) isTheLastElementsOwnDeath() bool {
	return r.elementEnd != nil && r.lastElementOf != nil && r.elementCmd != nil &&
		r.killedExpr == nil && r.killed == r.elementCmd
}

// holdForTheListing leaves the notice for the last element's death to the
// shell running the pipeline, which lists the job once it has reaped it.
func (r *Runner) holdForTheListing() {
	r.elementEnd.mu.Lock()
	defer r.elementEnd.mu.Unlock()
	r.elementEnd.listed = true
}

// reportAKilledPipeline writes the job listing for a pipeline whose last
// element held its notice back for it, every element having been reaped.
// statuses are the elements' own.
func (r *Runner) reportAKilledPipeline(p *syntax.Pipeline, subs []*Runner, statuses []int) {
	dg := r.diag()
	n := len(subs)
	if dg.KilledPipelineJobRow == "" || n < 2 || len(statuses) < n || len(p.Cmds) != n || subs[n-1] == nil {
		return
	}
	lastEnd := subs[n-1].elementEnd.record()
	if !lastEnd.listed {
		return
	}
	l := r.killedCommandLayout()
	// Located where the pipeline ends, which is where the shell has read to
	// when it reaps the job: measured, `: |` over K on the next line is that
	// line, and `( K )` written over three lines is the line of its `)`.
	defer func(line int) { r.line = line }(r.line)
	r.line = r.lineOf(p.End())
	first := ""
	for i, sub := range subs {
		var end elementEndRecord
		if sub != nil {
			end = sub.elementEnd.record()
		}
		sig, pid := end.sig, end.sigPid
		if sig == 0 && sub != nil && sub.killedBySig != 0 {
			// An element that sent its own process a signal it had no
			// handler for. See Runner.reportKilledElements.
			sig = sub.killedBySig
			pid, _ = sub.anchoredGroup()
		}
		if pid == 0 {
			pid = end.pid
		}
		if pid == 0 {
			// An element that started no process has no number of its own
			// here, where it was a goroutine of this one. It is written with
			// the job's — the process whose death it was reaped for — and
			// never with this shell's own.
			pid = lastEnd.sigPid
		}
		done := make(chan struct{})
		close(done)
		state := r.jobState(&Job{done: done, Status: statuses[i], EndSig: int(sig)}, false)
		text := strings.TrimSpace(syntax.PrintWith(p.Cmds[i], l))
		switch {
		case i == 0:
			first = state
			notice := Wording(dg.KilledCommandNotice, "%5[1]d %-27[2]s%[3]s", pid, state, text)
			if dg.KilledCommandNoticeUnprefixed {
				r.noticef("%s\n", notice)
			} else {
				r.diagf("%s\n", notice)
			}
		case state == first:
			r.noticef("%s\n", Wording(dg.KilledPipelineJobRowUnchanged,
				"     %5[1]d                          | %[2]s", pid, text))
		default:
			r.noticef("%s\n", Wording(dg.KilledPipelineJobRow, "     %5[1]d %-27[2]s| %[3]s", pid, state, text))
		}
	}
}
