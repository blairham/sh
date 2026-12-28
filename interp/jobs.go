// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/blairham/sh/internal/opened"
	"github.com/blairham/sh/syntax"
)

// Job is a command running in the background.
type Job struct {
	// PID is the process, or 0 where the job is not one — a background
	// builtin or compound command has no process of its own, which is stated
	// rather than papered over.
	//
	// It is what has to be *signaled* and what has to be *waited for*, so it
	// stays the kernel's answer and nothing else: a number invented here
	// would be handed to `kill` and to the front end's wait hook. What a
	// script reads is Job.Ident, which falls back to an invented number
	// exactly where this is 0.
	PID    int
	Status int
	// heldForTheListing says a `wait` has reported this job and the table
	// is keeping it only for the next listing, in the dialect that does. It
	// holds its number until then, and gives it up to the next job started:
	// see Semantics.WaitLeavesTheJobForTheListing and Runner.addJob.
	heldForTheListing bool
	// collected says a `wait` — bare or naming it — has collected this job,
	// so that had it been a process the kernel would have nothing left by
	// its number. It is what turns the invented number away from `kill`
	// even where the table goes on keeping the job: see Job.goneToKill.
	collected bool
	// forkedAt is when the `&` that started this job ran, which is what
	// stands in for a fork that never happened: see Job.goneToKill. Zero
	// for the jobs made elsewhere than Runner.background, which keep
	// answering as they always did.
	forkedAt time.Time
	// noticedInCommand is the running command that was holding a job slot
	// when this job was noticed as finished, by its serial, or zero. A job
	// dropped later, at the spec that reads it, left the table in the
	// reference when it was noticed — see Runner.forget.
	noticedInCommand uint64

	// reportedToNobody says the job was noticed as finished while the
	// monitor's notice went to nobody, so in the shell being modeled it was
	// already reported and gone. See Runner.reportsFinishedJobsToNobody and
	// Runner.finishedJobCountsAtExit (#6125).
	reportedToNobody bool

	// ident is the number a *script* names this job by: `$!`, `wait <n>`,
	// `kill <n>`, and the id a `jobs -l` or `jobs -p` listing prints. It is
	// the process id where the job has one, and a number this shell invented
	// where it does not — see jobident.go for why a job with no process of
	// its own still has to answer to one, and why the invented numbers start
	// where they do.
	//
	// Assigned when the job is built, before anything can run, so that it is
	// settled before `&` returns whether or not a process ever appears.
	ident int

	// Stopped says the process is still there and waiting to be told to go
	// on — what ^Z leaves behind. A stopped job is not a finished one, and
	// the difference is the whole reason `fg` exists.
	Stopped bool

	// StopSig is what stopped it, and is 0 where nothing did.
	//
	// Kept because one dialect names it: dash lists a stopped job as
	// `Suspended: 18` rather than `Stopped`, so the number has to travel
	// with the job to reach the listing.
	StopSig int

	// EndSig is what *ended* it, and is 0 where the job exited by itself or
	// has not ended at all.
	//
	// Kept for the reason StopSig is, one surface along: one dialect names
	// the signal in the notice a job gets. zsh writes `terminated`,
	// `hangup`, `interrupt` and `killed` where the rest of the panel writes
	// `done`, so the signal has to travel with the job to reach the notice.
	//
	// The signal and not the status, because the status cannot answer it. A
	// dialect that encodes a signal death as 128 plus the number cannot tell
	// `exit 143` from a SIGTERM, and zsh is one of those — see
	// Runner.noticeWaitedSignal, which reads a signal back out of a status
	// and says that it may only because its one dialect encodes with 256.
	EndSig int

	// endSeenByAForegroundReap says the job had already been ended by a
	// signal when a foreground command of the shell's was reaped, so a later
	// `wait` for it is not the first to see the death. Written and read only
	// by the shell's own goroutine, after the job has finished. See
	// Semantics.WaitIsQuietForADeathAForegroundReapSaw.
	endSeenByAForegroundReap bool

	// Command is what was typed, for a `jobs` listing to show. Empty where
	// the shell had nothing to record — a job with no process of its own.
	Command string

	// Dir is the shell's own working directory at the moment this job
	// entered the table, which is the directory `jobs -d` names under the
	// job's row.
	//
	// Kept for the reason StopSig and EndSig are kept: a listing cannot
	// reconstruct it. The **job**'s directory and not the shell's — a `cd`
	// between starting a job and listing it does not move the line, which is
	// the whole discriminating case, and two jobs started in two directories
	// name their own from a third. Reading the shell's directory at print
	// time would agree with this on every listing where nothing moved, and
	// that is most of them, so the fact has to travel with the job.
	//
	// The shell's own directory rather than `$PWD`: measured, a script that
	// assigns `PWD=/bogus` and then lists still names the directory the shell
	// is really in. Written once, in Runner.addJob, so every route into the
	// table records it — a background job, a foreground command that was
	// stopped, and a coprocess alike.
	Dir string

	// polled says nothing is blocked on this job's process, so the shell has
	// to ask after it rather than being told. True of what ^Z leaves behind:
	// the command was in the foreground, so no goroutine is waiting on it the
	// way one waits on a `&` job, and once `bg` has let it go there is nobody
	// left to notice it end. See Runner.reapJobs.
	polled bool

	done chan struct{}
	once sync.Once
	// ready is closed once the PID is settled — a real process, or the
	// decision that this job is answered by none. `$!` has to be answerable
	// on the next line, so starting the job cannot return before this is
	// settled.
	ready chan struct{}
	// pidOnce keeps the PID a job's *first* answer and not its latest, and
	// keeps the field's one write on the near side of closing ready. See
	// settlePID.
	pidOnce sync.Once
	// ownGroup says the process is the leader of a process group of its own,
	// which is what makes it signalable *as a group*. False where the job
	// runs in the shell's own group — a background job started with the
	// monitor off, which is what every shell in the panel does (#1738) — and
	// then a signal aimed at the group would be aimed at the shell.
	//
	// Written inside pidOnce with the PID, for the reason the PID is written
	// there: the two are one fact about one process, and a reader that saw
	// the pid without knowing which kind of target it is would have to guess.
	ownGroup bool
	// startedWithoutMonitor says the monitor was off when the job started.
	// For a job with a process ownGroup says the same thing; a job with none
	// — a builtin or a compound body this shell runs without forking — has
	// no group to ask, and is refused by `fg` all the same in the shell that
	// forks it: `true & set -m; fg` is `job 1 started without job control`
	// in bash 5.3 and 3.2 (#5859). See resume.
	startedWithoutMonitor bool

	// num is the number this job is listed under and named by: `%2` is the
	// job whose num is 2, for as long as the job is in the table. Assigned
	// when the job enters it and never reassigned — see Runner.addJob.
	num int

	// procs is every process the job is made of *now*, which is not the same
	// question as PID and is the one `kill %1` asks. See Job.took.
	// elementsOf is the pipeline this job lists an element at a time, and
	// elements what each element is doing, under elemMu: the elements end
	// on goroutines of their own. Nil for every other job. See
	// jobelements.go.
	elementsOf *syntax.Pipeline
	elemMu     sync.Mutex
	elements   []jobElement
	// fgPipeline says this job is the forked elements of a pipeline whose
	// last element the shell runs itself, and elemsRunning how many of them
	// have not ended. See Runner.pipelineJob.
	fgPipeline   bool
	elemsRunning int
	elemsEnded   chan struct{}
	// leftByItsPipeline says this job is an element a foreground pipeline
	// left running when its last element ended: a row a listing shows and
	// no job spec names. See Runner.listAnElementLeftRunning.
	leftByItsPipeline bool

	// oneProgram says the job's whole body is one simple command, so the
	// program it runs ending is the job ending: once programReaped is closed
	// the goroutine has nothing left to do but finish. depthAtStart is the
	// call depth the job started at, so a program a function in the body
	// runs is not taken for the body's own. See Runner.noticeFinishedJobs.
	oneProgram bool
	// substHolds is what the job holds of the command substitutions it was
	// started inside: their values wait for it. See substholders.go.
	substHolds    *substHolds
	depthAtStart  int
	programReaped chan struct{}
	reapedOnce    sync.Once
	// bodysProgram is the pid of the program that is the whole of the body,
	// once it has started, and 0 before. Atomic because the table is read on
	// the shell's goroutine while the job's own goroutine writes it. See
	// Runner.awaitAReapedProgramsJob.
	bodysProgram atomic.Int64
	// ending says the job's ending has been settled: set inside
	// finishRecording, before the `CHLD` it records and before the close.
	// A `wait` on this job that sees a `CHLD` with this set is seeing the
	// job's own, which the close is a moment behind. See
	// Runner.childConditionEndsThisWait.
	ending atomic.Bool
	// deathSent says this shell's `kill` sent the job's one program a
	// signal that ends it by default, and no fork the shell waited for has
	// been held for that death yet. See
	// Runner.markSignalDeathsSeenByAForegroundReap.
	deathSent atomic.Bool

	procsMu sync.Mutex
	// firstGone says the process the job's PID names has been waited for,
	// under procsMu. See Runner.jobOutlivingItsFirstProcess.
	firstGone bool
	procs     []jobProcess

	// parts counts the pieces of the job that have still to start, and
	// started is closed when the count reaches zero. A backgrounded pipeline
	// is more than one process and `&` must not return before all of them
	// exist — see Job.expectPart.
	partsMu sync.Mutex
	parts   int
	started chan struct{}

	// stopNote is closed by the goroutine waiting on this job's process, the
	// first time that process is seen to have *stopped* rather than ended.
	//
	// A channel and not a field, because the two ends are different
	// goroutines: the job's own runs the command and does the waiting, and
	// the shell carries straight on to the next statement. Closing it is the
	// publication, so stopSig may be written plainly on the near side and
	// read plainly on the far side with nothing else synchronizing them.
	//
	// nil is a job nobody could ever say that about — every one built by
	// [Runner.background] and by `coproc` has one — and it is safe rather
	// than merely unused: a receive on a nil channel is never ready, so a
	// job without one is a job that never stopped, in the poll below and in
	// the select `wait` makes over it alike.
	stopNote chan struct{}
	stopOnce sync.Once
	stopSig  syscall.Signal
	// reportedState is the state this job was in the last time the shell
	// said anything about it. `jobs -n` is the only reader: it lists the
	// jobs whose state has moved since, which is a question about what the
	// shell has *told somebody* rather than about the job.
	//
	// The zero value is the running state and that is the right start rather
	// than a convenience: a job is running when it is made, so a shell that
	// has said nothing about it yet has nothing to correct.
	reportedState jobReportState

	// stopExpected says this shell has sent this job a signal whose default
	// action is to stop it, and has not yet been told that it stopped.
	//
	// Written and read only on the shell's own goroutine — `kill` sets it and
	// the way out of a script reads it — so it needs no synchronization of
	// its own. It exists because `kill(2)` returns when the signal is *sent*:
	// the note is owed and has not arrived. See Runner.awaitExpectedStops.
	// inbox is where a signal aimed at this job reaches the body that is
	// running it, where the job is a body of this shell's rather than a
	// program. See bodyinbox.go.
	inbox *bodyInbox

	// listsItsPipeline is the job's whole command where that is a pipeline of
	// several, in the dialect that lists one its last element's death ended;
	// killedListing is that listing, rendered by the job's goroutine before
	// the job finishes and written by the `wait` that reaps it. See
	// Runner.writeAJobsKilledListing (#7618).
	listsItsPipeline *syntax.Pipeline
	killedListing    *killedListing
	// saidAtARead says the shell has reported the job's death at a read of
	// its program, so a `wait` naming it afterwards says nothing more.
	// Written and read only on the shell's own goroutine. See
	// jobreadnotice.go.
	saidAtARead bool

	stopExpected bool
	// noticedStop says the shell has already taken that note into the job's
	// own Stopped and StopSig. Written only on the shell's own goroutine,
	// which is what keeps `bg` from being undone: a job the script resumed
	// is running again, and a note that fired before it was resumed must not
	// put it back to stopped the next time anything looks.
	noticedStop bool
	// unmarked says this finished job takes neither marker any more: a
	// `wait` reaped another job while it stood finished, in the dialect
	// where that leaves the finished ones out of the choice, or a later job
	// started while it stood finished. See
	// Semantics.AReapLeavesFinishedJobsUnmarked and
	// Semantics.AJobStartingUnmarksTheFinishedOnes.
	unmarked bool
}

// expectPart says one more piece of this job has still to start.
//
// Counted rather than assumed, because the shell that ran `&` blocks until
// every piece is there. `$!` is one pid and [Job.ready] is what answers it,
// but `kill %1` on the very next line means the whole job — and a pipeline
// element that had not reached its fork yet was a process the kill could not
// name and the shell then waited out in full. Measured against bash 5.3.15:
// `sleep 6 | cat & kill %1; wait` returns at once there, and returned at once
// here only when the race fell the right way (#2295).
//
// A part added after the shell has already been released is dropped rather
// than counted. That is not a lost piece: the shell is past the `&`, so there
// is nothing left to hold, and a count raised behind a closed gate would be a
// count nobody ever lowers.
func (j *Job) expectPart(n int) {
	j.partsMu.Lock()
	defer j.partsMu.Unlock()
	if j.started == nil {
		// A job nobody is waiting on this way — one this shell was told about
		// rather than one it started. There is no gate to hold.
		return
	}
	select {
	case <-j.started:
		return
	default:
	}
	j.parts += n
}

// partStarted lowers the count expectPart raised, and opens the gate at zero.
func (j *Job) partStarted() {
	j.partsMu.Lock()
	defer j.partsMu.Unlock()
	if j.started == nil || j.parts == 0 {
		return
	}
	j.parts--
	if j.parts == 0 {
		close(j.started)
	}
}

// jobPart is one piece of a job, and the once that keeps it from being
// counted as started twice: a pipeline element reaches that point either by
// starting a process, by waiting on something outside the shell, or by
// ending, and whichever comes first is the one that counts.
type jobPart struct {
	job  *Job
	once sync.Once
	// elem is the element of a listed pipeline this piece is, counted from
	// one, or zero. See jobelements.go.
	elem int
}

// started says this piece of the job is as started as it is going to get.
func (p *jobPart) started() {
	if p == nil {
		return
	}
	p.once.Do(func() {
		if p.elem != 0 {
			p.job.elementSettled(p.elem - 1)
		}
		p.job.partStarted()
	})
}

// noteStopped records that this job's process stopped, and does it once.
//
// Called on the job's own goroutine — the one blocked on the process — and
// read on the shell's. See Job.stopNote for why closing the channel is the
// whole of the synchronization.
func (j *Job) noteStopped(sig syscall.Signal) {
	j.stopOnce.Do(func() {
		j.stopSig = sig
		close(j.stopNote)
	})
}

// sawStop reports the stop the goroutine waiting on this job's process saw,
// if it saw one. It does not block.
func (j *Job) sawStop() (syscall.Signal, bool) {
	select {
	case <-j.stopNote:
		return j.stopSig, true
	default:
		return 0, false
	}
}

// settlePID records the process this job is answered by, and does it once.
//
// Once is the whole point, and it was a data race before: a job that runs more
// than one external command — `(sleep 0.1; sleep 0.1) &`, a loop, anything
// compound — reached this on each of them, while the shell that started the
// job had already read the field through setLastJob after `<-j.ready` released
// it. The first write is synchronized by that channel and every later one is
// not. `go test -race` finds it; a person finds a `$!` that changed under them.
//
// The first process wins, which is also the better answer. This shell has no
// subshell process to name — a real shell forks and `$!` is the fork — so the
// PID here is an approximation either way, and one that stays put is worth
// more than one that tracks whichever command the job is running now. It is
// what `kill %1` and `jobs -l` are reading.
//
// Writing the field and closing the channel are the *same* Once rather than
// two, which is what makes every reader's `<-j.ready` a real synchronization
// point. They were separate, and the separation was load-bearing in the wrong
// direction: settling a job with no pid could release the shell and leave a
// later process free to write the field behind it. Now a job that has been
// settled without a process stays settled without one — see
// Runner.settleBackgroundJobBeforeABlockingOpen for the case that reaches it,
// and why 0 is the truthful answer there rather than a lost one.
func (j *Job) settlePID(pid int) {
	j.pidOnce.Do(func() {
		j.PID = pid
		close(j.ready)
	})
	// The job body is a piece of the job like a pipeline element is, and this
	// is the point it has started: a pid settled, or the decision that there
	// is none. A pipeline raises the count for its other elements before any
	// of them runs, so the count cannot reach zero in between.
	j.partStarted()
}

// settleStartedPID is settlePID for a process this shell has just started,
// which is the one caller that knows whether it was given a group of its own.
//
// One write of both fields, inside the same Once: whether the pid names a
// group or a process is as much a fact about it as the number, and a reader
// that had the one without the other would have to guess which signal to
// send. See Job.ownGroup.
func (j *Job) settleStartedPID(pid int, ownGroup bool) {
	j.pidOnce.Do(func() {
		j.PID, j.ownGroup = pid, ownGroup
		close(j.ready)
	})
	j.partStarted()
}

// settleNoPID says this job is answered by no process of its own.
//
// A background builtin or compound command, a job that ended without ever
// reaching an external command, and a job stopped where it stands waiting on
// something outside the shell all arrive here.
func (j *Job) settleNoPID() { j.settlePID(0) }

// settleBackgroundJobBeforeABlockingOpen settles a background job's pid when
// the job is about to open something that may never open.
//
// This is what makes `&` return. Starting a background job waits for the pid
// to settle, because `$!` has to be answerable on the next line — and the two
// places that settled it were a process having started and the job having
// ended. A job whose *first* act is to block reaches neither, so `&` waited
// for an answer that was not coming and the shell never reached the next
// command at all: measured, `(read x < fifo; :) & echo NOW` printed nothing
// here and printed `NOW` at once in all six shells in the panel, which fork
// before they open anything. Every shape of the job did it — a subshell, a
// brace group, a function, a bare builtin, and `sleep 1 < fifo &` too, which
// is an external command that never gets as far as being one.
//
// Opening a fifo with no writer is the shape that reaches it first, because
// redirections are opened before the builtin-or-external dispatch. So the
// point where the job is about to wait on something outside the shell is the
// point where its pid is as settled as it is going to get, and the honest
// answer there is that it has none: nothing has started, and while the job
// stands here nothing will.
//
// Only where the open can really block, and that is the whole reason for the
// stat. Settling before *every* redirection would cost a real answer:
// `sleep 0.3 > log & echo $!` prints the sleep's pid today, and a latch that
// fired on the log file would print 0.
//
// A named pipe and nothing else. A character device was in this test for one
// draft and was a regression rather than a completeness: `/dev/null` is a
// character device, so `sleep 1 > /dev/null & echo $!` — which is about as
// ordinary as a background job gets — started reporting 0. The devices whose
// open really does wait are a terminal claimed by another process group and a
// serial line with no carrier, and neither is reachable from here: a
// background job in this shell is a goroutine in the shell's own process
// group, so it opens the shell's terminal as freely as the shell does. A fifo
// with no peer is the one shape whose open waits by construction, and it is
// the one the panel measurement is about.
//
// A pid that arrives later is dropped rather than recorded, and that is
// deliberate: settlePID is one Once, so the field cannot be written after the
// channel that publishes it has been closed. A job the shell has already
// stopped waiting for cannot be handed a different pid behind the shell's
// back. It is the same trade the doc comment on Job.PID states — a job with
// no process of its own is reported as zero rather than papered over.
func (r *Runner) settleBackgroundJobBeforeABlockingOpen(path string) {
	if r.bg == nil && r.part == nil {
		return
	}
	fi, err := opened.AtHeld(path, os.Stat)
	if err != nil {
		// Not there, or not reachable. Either way the open will fail rather
		// than wait, and the job carries on to whatever it does next.
		return
	}
	if fi.Mode()&os.ModeNamedPipe == 0 {
		return
	}
	r.settleWaitingJobPart()
}

// settleBackgroundJobBeforeABlockingRead settles a background job's pid when
// the job is about to read a stream that has nothing waiting on it.
//
// The same reasoning as the blocking open above, reached from the other side
// of the same wait. Starting a background job — `&`, `coproc`, or ksh93's `|&`
// — blocks until the job's pid has settled, and the two events that settle it
// are a process having started and the job having ended. A job whose body is a
// builtin that *reads* reaches neither: nothing external runs, and the read
// does not return while the stream stays open. So the shell that started it
// waited for an answer that was never coming, and the hang was total —
// measured, `coproc read x; echo AFTER` printed nothing here and printed
// `AFTER` at once in zsh 5.9.2, bash 5.3.15 and ksh93u+ 2012-08-01, all of
// which fork before the body runs a thing.
//
// A coprocess reaches it every time rather than by arrangement, which is why
// this is a hang a script cannot avoid: its input is a pipe the *shell* holds
// the write end of, so a `read` in its body waits by construction and no
// amount of input on the shell's own stdin ends it. The `&` route needs the
// stream to be one that waits — `{ read x } &` under `/dev/null` finishes at
// once and only hangs when standard input is a pipe with a writer and no data.
//
// Which the axis below has since narrowed rather than removed: a dialect that
// hands a `&` job an empty stream reaches a read that answers at once, so the
// `&` route only arrives here under the answer that hands the job the shell's
// own descriptor. The coprocess route is untouched — its pipe is the shell's
// and no dialect substitutes for it — and so is `wait` on either. See
// backgroundStdin.
//
// The stream is asked rather than assumed, with the poll a shell already has
// for `read -t 0`: a regular file, a here-document and an exhausted stream all
// answer at once, so the job is left alone and `{ read x < file; sleep 1 } &`
// still reports the sleep's pid. Only a stream with nothing waiting on it
// settles the job, and 0 is the truthful answer there for the reason the open
// case gives — nothing has started, and while the job stands here nothing will.
//
// What it does not reach is a body that neither reads nor ever runs a program:
// `{ while :; do :; done } &` still never settles, because there is no point in
// it where the job is waiting on anything outside the shell. That is #1283, and
// it needs a different contract for `$!` rather than a fifth trigger.
func (r *Runner) settleBackgroundJobBeforeABlockingRead(in io.Reader) {
	if r.bg == nil && r.part == nil {
		return
	}
	if inputWaiting(in) {
		return
	}
	r.settleWaitingJobPart()
}

// settleBackgroundJobAtALoopsBackEdge settles a background job's pid once the
// job has run a whole pass of a loop whose end the shell cannot see.
//
// The fifth and last trigger, and the one the four before it cannot reach.
// Each of those is a point where the job waits on something *outside* the
// shell — a process it started, a fifo with no peer, a stream with nothing on
// it — or where it has ended. A body that only runs builtins in a loop reaches
// none of them, so `&` waited for an answer that was never coming and the
// shell never ran the next command at all: measured 2026-09-07,
// `{ while :; do :; done } & echo AFTER` printed nothing here and printed
// `AFTER` at once in every shell in the panel — dash, bash 5.3.15, that bash
// as `sh`, bash 3.2.57, ksh93u+ and zsh 5.9.2 — all of which fork before the
// body runs a thing. The issue's own repro,
// `{ while :; do :; done } & sleep 0.2; kill %1; echo reached`, never reached.
//
// The back edge and not the start of the body, which is the whole of why this
// costs less than the contract #1283 considered. Settling the moment a job
// begins would make `{ echo hi; sleep 1 } & echo $!` print 0 where it prints
// the sleep's pid today — a real answer lost on the most ordinary shape there
// is. A pass that has *completed* says something narrower and truer: the job
// has already run a whole round of a loop without starting a process, and the
// shell has no way to learn whether it ever will.
//
// Only the loops whose end the shell cannot see, which is what keeps the
// ordinary shapes intact. A `for` over a word list and a `repeat` count know
// how many passes they have before the first one, and a `select` reads on
// every pass and so is already the trigger above; only `while`, `until` and
// `for ((;;))` can run forever on nothing at all. So
// `{ for i in 1 2 3; do :; done; sleep 1 } & echo $!` still prints the sleep's
// pid, and it is `{ i=0; while [ $i -lt 3 ]; do i=$((i+1)); done; sleep 1 } &`
// that now prints 0 — the same trade, paid on the rarer shape.
//
// A pid that arrives later is dropped rather than recorded, exactly as it is
// in the two triggers above: settlePID is one Once, so a job the shell has
// stopped waiting for cannot be handed a different pid behind its back. Which
// is also why a loop whose *first* pass starts a program keeps that program's
// pid — `{ while :; do sleep 1; done } & echo $!` settles on the sleep before
// this is ever reached.
func (r *Runner) settleBackgroundJobAtALoopsBackEdge() {
	if r.bg == nil && r.part == nil {
		return
	}
	r.settleWaitingJobPart()
}

// SettleBeforeAWait settles a background job's pid when a builtin a dialect
// provides is about to wait on something outside the shell: a timeout with
// nothing to watch, or a lock another body holds.
//
// The sixth trigger, and the same reasoning as the blocking read and the
// blocking open, reached from a builtin this package does not own. Measured
// 2026-10-01: `( zselect -t 30; echo bg ) & echo fg` printed `bg` before `fg`
// here, because nothing in the body started a process or ended until the
// timeout had run, and zsh 5.9.2 printed `fg` first, having forked before the
// body ran a thing. The same held for `( zsystem flock f; zselect -t 50 ) &`,
// which is how a script holds a lock in the background, and a foreground that
// then asked for the lock asked after the job had already let it go.
//
// A dialect calls it only where it is about to wait, never on the way in: a
// `zselect` that answers at once still lets the body go on to start the
// process whose pid `$!` would rather report.
func (r *Runner) SettleBeforeAWait() {
	// A wait is where the shell notices what has ended. See
	// Runner.noticeElementEnds.
	r.noticeElementEnds()
	if r.bg == nil && r.part == nil {
		return
	}
	r.settleWaitingJobPart()
}

// settleBackgroundJobBeforeAJobWait settles a background job's pid when the
// job's body is about to wait for a job of its own that has not ended.
//
// The seventh trigger, and the one nested jobs reach. Measured 2026-10-30,
// `( sleep 30 & wait ) & echo next` printed nothing here and printed `next` at
// once in GNU bash 5.3.20, which forks before the body runs a thing. The same
// went for a brace group, a function, `wait $!`, `wait %1`, `wait -n`, a
// `wait` inside a substitution inside the job, and a job that is the first
// element of a backgrounded pipeline. The way it was found was a stress script
// that started its load as `( yes > /dev/null & echo $! >> pids; wait ) &` in
// a loop, which started one hog and then sat there for ten hours (#7061).
//
// None of the six triggers above could see it, because the process the body
// starts belongs to a *different* job. A `&` inside the body is a job of its
// own, with its own pid to settle and no part in the job around it, so the
// `sleep` settled the inner job and left the outer one where it was. The body
// then waited for the inner job, and that wait is the same shape as a read on
// a stream with nothing on it: a wait on something outside the body that
// nothing in the body can end. So the outer job's pid is as settled as it is
// going to get, and the answer is that it has none of its own.
//
// Only where the wait will really block, which is the same rule the open and
// the read follow: a job that has already ended answers the wait at once, and
// the body goes on to whatever it runs next, which may still start the process
// `$!` would rather name.
func (r *Runner) settleBackgroundJobBeforeAJobWait(ends ...<-chan struct{}) {
	if r.bg == nil && r.part == nil {
		return
	}
	for _, end := range ends {
		select {
		case <-end:
			return
		default:
		}
	}
	r.settleWaitingJobPart()
}

// settleWaitingJobPart is what the three triggers above do once they have
// decided the job is about to wait on something outside the shell: the job's
// pid settles at zero where this shell is the one that names it, and either
// way the piece of the job it is has started as far as it ever will.
//
// Both, because a pipeline element reaches these too and only one element
// names the job. An element blocked on a fifo with no peer is a piece the
// shell that ran `&` would otherwise wait for forever.
func (r *Runner) settleWaitingJobPart() {
	if r.bg != nil {
		r.bg.settleNoPID()
	}
	r.part.started()
}

// backgroundStdin is the standard input a job started with `&` reads.
//
// POSIX XCU 2.9.3 says a background command's standard input "shall be
// assigned to an empty file or /dev/null" while job control is disabled, and
// five of the six columns do exactly that: measured 2026-09-07,
// `<shell> -c '/bin/cat & wait; echo ---; /bin/cat' < f` writes `---` and then
// the file's line in dash, bash 5.3.15, bash-as-`sh`, bash 3.2.57 and ksh93u+,
// and `ls -l /dev/fd/0` inside the job names `/dev/null` by its rdev. zsh alone
// hands the job the shell's own descriptor, and there the line comes out
// *before* the marker because the job ate it.
//
// Which is why the empty stream is the fix and not a nicety. The two readers
// share one descriptor, so this is the direction that loses data rather than
// merely disagreeing about it, and the shape a script writes is the loop:
//
//	while read -r line; do process "$line" & done < input.txt
//
// Anything `process` reads is a line the loop never sees, at status 0, with
// nothing said.
//
// An empty io.Reader rather than an opened `/dev/null`, because a file opened
// here has no owner to close it — the job outlives the statement that started
// it — and the two are indistinguishable to a reader: os/exec hands a child
// the read end of a pipe whose writer sees EOF at once, so an external command
// in the job reads end-of-file exactly as it would from the device. It is also
// what a nil Stdin already means in this package, so the job's input is the
// same kind of empty as a runner that was never given one.
//
// A closed descriptor is the sub-answer, and one column keeps it closed:
// `exec 0<&-; /bin/cat & wait` is silent at 0 in dash and bash and
// `cat: stdin: Bad file descriptor` in ksh93u+ and zsh. It is read through the
// same field rather than a second one — it is the same decision asked of an
// input that is not there — and the marker it turns on is the one
// lockedStdin already passes through untouched, so the job is handed the
// closed descriptor rather than a stand-in for it.
//
// Only while job control is off. That is the condition XCU 2.9.3 states, and
// it is measured rather than inherited: on a pty, `bash -i -c '/bin/cat &
// sleep 0.3; jobs'` reports the job `Stopped` and zsh reports it `suspended
// (tty input)`. Both handed it the *terminal* and let the kernel stop it with
// SIGTTIN — which is an answer an empty input can never produce, so a shell
// with someone to tell must not substitute one.
//
// A redirection on the job still wins, because it is opened inside the job's
// own runner after this: `cat < f &` reads `f` in every dialect, and only the
// *inherited* descriptor is the one the shells disagree about.
func (r *Runner) backgroundStdin() io.Reader {
	in := r.lockedStdin()
	if r.JobControl {
		return in
	}
	switch r.sem().BackgroundJobInput {
	case BackgroundJobInputIsTheShells:
		return in
	case BackgroundJobInputEmptyUnlessClosed:
		if _, closed := in.(closedFd); closed {
			return in
		}
	}
	// Asked only where the two answers hand the job **different** streams: the
	// stream is not the shell's own, so one reading would keep it, and it has
	// something in it to keep. A job inheriting an already-empty input gets
	// the same emptiness either way, which is what keeps `&` itself off this
	// question in a runner built with no input at all. See the axis.
	if !r.shellsOwnInput(in) && !inputIsAlreadyEmpty(in) &&
		r.ask(r.sem().BackgroundJobInputIsOnlyTheShellsOwn,
			"a background job's input substitution reaching a stream a script redirected") {
		// A stream a *script* put there is not what the substitution is
		// about — see the axis for the four shapes that part on this.
		return in
	}
	return emptyReader{}
}

// jobReportState is the coarse state a listing reports: running, stopped, or
// ended. Only the transitions between these three are what `jobs -n` calls a
// change — a job that is still running is still running however much it has
// done since.
type jobReportState int

const (
	jobRunningState jobReportState = iota
	jobStoppedState
	jobEndedState
)

// reportState is what a listing would say about this job right now.
func (j *Job) reportState() jobReportState {
	switch {
	case j.Finished():
		return jobEndedState
	case j.Stopped:
		return jobStoppedState
	}
	return jobRunningState
}

// Ident is the number a script names this job by.
//
// The process id where the job has one, and the number this shell invented for
// it where it has none. One reader's question — "which number does `$!` give
// for this job, and which number does `wait` take back" — asked in one place,
// so that a caller cannot answer half of it: `$!`, `wait <n>`, `kill <n>`, the
// `[n] pid` announcement and a `jobs -l` row all read this.
//
// Read after the job's pid has settled, which every caller is: starting a job
// blocks on Job.ready, and the field PID is written inside the same Once that
// closes it.
func (j *Job) Ident() int {
	if j.PID != 0 {
		return j.PID
	}
	return j.ident
}

// Finished reports whether the job has ended, without waiting for it.
//
// Not the same question as Stopped: a stopped job has not ended and is
// waiting to be told to go on, which is why `fg` can still name it.
func (j *Job) Finished() bool {
	select {
	case <-j.done:
		return true
	default:
		return false
	}
}

// Wait blocks until the job finishes and reports its status.
func (j *Job) Wait() int {
	<-j.done
	return j.Status
}

func (j *Job) finish(status int) { j.finishKilled(status, 0) }

// finishKilled is finish for a job a signal ended, which is the same ending
// with one more fact about it — see Job.EndSig.
//
// The field is written inside the once and before the close, which is what
// publishes it: a reader checks Finished before it reads anything else about
// how the job ended, so the close is the barrier both Status and this are
// carried across.
func (j *Job) finishKilled(status int, sig syscall.Signal) {
	j.finishRecording(status, sig, nil)
}

// finishRecording is finishKilled with one more thing published across the
// same barrier: what the shell itself has to record about the ending, done
// after the status and **before the close**.
//
// The close is not only how a reader learns the job ended — it is what
// releases a `wait` for it, and the shell carries straight on from there. So
// anything a script can observe about the ending has to be in place already,
// or the script can get past it first. That is not a narrow window: the `CHLD`
// arrival a trap counts was recorded after the close, and a `wait` released by
// the close ran to the end of the script while the goroutine that had closed
// it was still on its way to the record. See Runner.childReapedByTheShell and
// Runner.jobReaped.
//
// record runs inside the once, so an ending recorded twice is recorded once,
// which is the same guarantee the status already had — and the report says
// whether it ran, because a caller that owes the record whatever happens has
// to know that this call was not the one that finished the job. See
// Runner.jobReaped.
func (j *Job) finishRecording(status int, sig syscall.Signal, record func()) (finished bool) {
	j.settleNoPID()
	j.once.Do(func() {
		finished = true
		j.Status = status
		j.EndSig = int(sig)
		j.ending.Store(true)
		if record != nil {
			record()
		}
		close(j.done)
	})
	return finished
}

// background starts a statement without waiting for it.
//
// An external command gets a real process group, which is what makes it a job
// rather than a goroutine. A builtin or a compound command has no process to
// group: a real shell forks a subshell there, which Go cannot do, so it runs
// on a copy of the state instead and its PID is reported as zero. That is a
// limitation worth stating rather than hiding, because the difference is
// visible the moment anything tries to signal it.
func (r *Runner) background(ctx context.Context, st *syntax.Stmt) error {
	// Starting a job is a moment the shell sees what has ended, without
	// reaping it. See Runner.noticeElementEndsAs.
	r.noticeElementEndsAs(false)
	// And it forks a subshell the shell was running in its own process, in
	// the dialect that waits a death out for one. See unforkeddeath.go.
	r.startsAJob()
	job := &Job{
		done:     make(chan struct{}),
		ready:    make(chan struct{}),
		started:  make(chan struct{}),
		stopNote: make(chan struct{}),
		// The number a script will name it by if no process ever answers for
		// it. Taken here rather than where the pid settles, because that
		// happens on the job's own goroutine and `$!` is read on the shell's
		// — and because a job the shell never gets a process for must still
		// have an answer by the time `&` returns. See jobident.go.
		ident: r.inventJobIdent(),
		// The moment a real shell would have forked, for the `kill` that
		// names the invented number later. See Job.goneToKill.
		forkedAt: time.Now(),
		// The job body itself, released when its pid settles either way. It
		// is raised here rather than inside the goroutine so that nothing can
		// read the count before it is there.
		parts: 1,
		// Whether the monitor was off as it started, which is what decides
		// a later `fg` once `set -m` has turned it on — for a job with no
		// process as much as for one with. See Job.startedWithoutMonitor.
		startedWithoutMonitor: !r.monitor,
		// What was typed. The words are about to be expanded and the
		// process started, and after that nothing else remembers how the
		// command was spelled — which is what a `jobs` listing shows.
		//
		// Kept whatever the dialect will do with it. Two shells never show
		// it for a `&` job, and that is asked where the listing is built:
		// starting the job does not turn on the answer, and refusing to
		// start one over a question about how it would be *printed* would
		// be refusing to work.
		Command: r.jobCommandText(st),
	}
	// And the elements of a pipeline, in the dialect that lists one a row
	// at a time. See jobelements.go.
	r.trackElements(job, st)
	// And the pipeline the job is, in the dialect that lists one its last
	// element's death ended. See killedpipeline.go.
	if p, ok := st.Expr.(*syntax.Pipeline); ok && len(p.Cmds) > 1 && r.diag().KilledPipelineJobRow != "" {
		job.listsItsPipeline = p
	}
	// The DEBUG firing a backgrounded pipeline makes in the shell starting
	// it, before the fork. See debugBackgroundPipeline.
	fired := r.debugBackgroundPipeline(ctx, st)
	if r.ctl != controlNone {
		// The action unwound — an `exit` or a `return` written in it — and
		// the job is not started.
		return nil
	}
	r.registerInventedJob(job)

	// What a job started inside a command substitution's body holds, before
	// the copy that runs it is made, so it is held there too. See
	// Runner.forkInABody.
	r.forkInABody(nil)
	// A job makes the subshell that starts it a process, and the job is a
	// fork of that. See subshellcount.go.
	r.becomeAProcess()
	sub := r.clone()
	sub.countAsAFork(r)
	if fired || r.sublistOperand {
		// The firing has been made for the job's statement, so the copy that
		// runs it makes none of its own even where it carries the trap. The
		// second reason is a job that is the last pipeline of a list, whose
		// firing the list made for it here. See andorbackground.go.
		sub.sublistOperand = true
	}
	if theForkIsTheParentheses(st) {
		// `( … ) &` forks once and the parentheses are that fork, so the
		// clone the parentheses are about to make is not a second boundary.
		// The same reconstruction Runner.forkedForABackgroundJob is, counted
		// rather than copied — see theForkIsTheParentheses for the grid.
		sub.subshellDepth = r.subshellDepth
	}
	// And its statement is the last thing the fork runs. See
	// Runner.handForkTail.
	sub.handForkTail(forkTailOf(st))
	sub.inheritJobs(jobBoundaryBackground)
	// And `( … ) &` numbers a job its body starts from two where `{ … } &`
	// numbers one, measured — the same node test the pipeline makes, and
	// theForkIsTheParentheses is already that test. See
	// Runner.runAsItsOwnJob.
	if theForkIsTheParentheses(st) {
		sub.runAsItsOwnJob(r)
	} else {
		// And any other body is a fork too, with its own reading of the
		// numbers. See Runner.runAsAForkedBody (#5321).
		sub.runAsAForkedBody(r, forkedBodyOf(st))
	}
	// The fork a background job is, which a `( … )` standing as its body does
	// not fork again: measured 2026-09-17, ksh93u+'s `a=(1 2 3); ( unset
	// "a[1]"; echo "[${a[*]}]" ) &` prints `[1 3]` where the same subshell in
	// the foreground prints `[]`, and `{ ( … ); } &` agrees. So the
	// parentheses there are the fork itself and their arrays are its own
	// copy. See Runner.unsetEmptiesAnUnwrittenArray.
	sub.forkedForABackgroundJob = true
	// And a `!` that is the whole of the job's statement, which one panel
	// half leaves out of the job's status. Asked only there: inside a list
	// or a brace group every shell inverts. See
	// Semantics.BackgroundNegationInvertsTheJobsStatus (#7644).
	if p, ok := st.Expr.(*syntax.Pipeline); ok && p.Negated &&
		!r.ask(r.sem().BackgroundNegationInvertsTheJobsStatus,
			"whether a backgrounded `!` reaches the job's status") {
		sub.jobsOwnBang = p
	}
	if r.savesRedirectedStreams() {
		// A fork, so the job's own redirection list saves nothing. See
		// elementEntry: `{ echo <(true); } </dev/null & wait` is 11.
		sub.entering = elementEntry{pending: true, forked: true}
	}
	// A background job outlives the shell that started it, so where that
	// shell is the body of a process substitution the job keeps the
	// substitution's end of the pipe open — the copy of the descriptor a
	// real shell's fork hands it, reconstructed. Released when the job
	// finishes, however it finished. See substEnd for the measurement.
	releasePipeEnd := sub.holdPipeEnd()
	// And its own copy of the descriptor table, for the reason the hold
	// above exists in the other direction: the shell carries straight on
	// while the job runs, so a descriptor the script drops afterwards would
	// otherwise be dropped underneath it. See ownDescriptors.
	releaseFds := sub.ownDescriptors()
	// And the group a fork would have given the job. Its lifetime is the
	// job's, not the statement's: `{ … } &` returns at once and the body goes
	// on running, so the release goes with the two above rather than here.
	// See Runner.anchorForkedBody.
	releaseAnchor := sub.anchorForkedBody()
	// And it is a job, which under the monitor is a process group of its
	// own in every dialect. See jobgroupsignal.go.
	sub.process.job = aJob
	if theForkIsTheParentheses(st) {
		// And `( … ) &` forks once, so the parentheses' own clone is forked
		// under this shell's job control and not under the none a forked
		// body has: `set -m; ( p=$BASHPID; kill -0 -- -$p ) &` is 0 in
		// bash. See Runner.monitorInherited (#7329).
		sub.monitorInherited = r.monitorInherited
	}
	// A background job keeps the parent's trap listing in one shell fewer
	// than a pipeline element does, so it is its own kind of boundary.
	sub.retagTrapBoundary(trapContextBackground)
	// And the two keyboard signals off, for what the job starts, where
	// there is no job control to put it out of the keyboard's reach. See
	// interp/childdispositions.go (#5414).
	if !r.monitor && !r.Interactive {
		sub.asyncIgnoresInterrupts = true
		if r.sem().BackgroundJobListsItsInterruptIgnores == Yes {
			// And in one dialect the two ignores are the job's own trap
			// entries, listed and taken back like any other. See
			// Semantics.BackgroundJobListsItsInterruptIgnores.
			if sub.traps == nil {
				sub.traps = map[string]string{}
			}
			sub.traps["INT"], sub.traps["QUIT"] = "", ""
			sub.ownsItsInterruptIgnores = true
		}
	}
	sub.bg = job
	// And somewhere for a signal aimed at the job to reach the body's own
	// traps, which no process of the job's holds. See bodyinbox.go.
	job.inbox = newBodyInbox(sub.traps)
	job.inbox.tails = r.tailsOfAJobsBody(st.Expr)
	if p, ok := st.Expr.(*syntax.Pipeline); ok && len(p.Cmds) > 1 {
		// A pipeline of programs is its processes from the start, with no
		// shell of its own in front of them: `sleep | cat & kill $!` ends
		// the `sleep`, where `{ sleep | cat } &` leaves it running — the
		// group is a fork that runs the pipeline. Measured 2026-10-02 on
		// zsh 5.9.2, `kill $!` and `kill %1` alike (#5355).
		job.inbox.execd = true
		// And its last element is the job's fork for a program that
		// element runs. See jobbodykilled.go (#7653).
		sub.jobsPipeline = p
	}
	sub.inbox = job.inbox
	sub.jobTails = job.inbox.tails
	sub.inboxGoesToTheParentheses = theForkIsTheParentheses(st)
	job.inbox.parentheses = sub.inboxGoesToTheParentheses
	// Every process this shell and anything it clones starts is a process of
	// this job. Wider than bg on purpose: a pipeline clears bg on all but its
	// last element so that one pid is settled once, and inJob is what keeps
	// the other elements attached to the job they are part of.
	sub.inJob = job
	if bodyIsOneSimpleCommand(st) {
		job.oneProgram, job.depthAtStart = true, sub.depth
		job.programReaped = make(chan struct{})
	}
	// And a job nested inside this one is its own, so it does not answer for
	// a piece of the job around it.
	sub.part = nil
	// A background job runs concurrently with everything after it, so it
	// shares the caller's streams with the foreground. That is the pipeline
	// race again in a second place: a real shell hands each side a file
	// descriptor and the kernel serializes them, and an io.Writer carries no
	// such guarantee. The shell creates the concurrency, so it guards them.
	sub.Stdout = r.lockedStdout()
	sub.Stderr = r.lockedStderr()
	// Both sides, or neither. A lock one party takes and the other does not
	// excludes nothing, and the shell that started the job is the other
	// party: it carries straight on to the next command while the job runs.
	// Guarding only the job left the parent writing the caller's io.Writer
	// raw, which the race detector found on the trap case where a handler
	// runs on the shell while the job that signaled it is still alive —
	// though `sleep 1 & echo hi` is the same shape without any of that.
	//
	// It stays wrapped afterwards rather than being restored the way a
	// pipeline restores it, because there is nothing to restore it at: the
	// job outlives the statement that started it, and the wrapper delegates,
	// so a stream that is still guarded once the job has gone costs a mutex
	// nobody contends.
	r.Stdout, r.Stderr = sub.Stdout, sub.Stderr
	// And its input, which is where the shells part company: five of the six
	// hand a `&` job an empty stream and zsh hands it the shell's own. See
	// backgroundStdin, and Semantics.BackgroundJobInput.
	//
	// Where the shell's input *is* handed over it is guarded, for the same
	// reason in the other direction: a background job and whatever runs next
	// both read the same stream, and os/exec copies from a caller's io.Reader
	// on a goroutine of its own.
	sub.Stdin = r.backgroundStdin()
	// Its descriptors as it starts are what it holds of any substitution
	// it is inside; the value waits for it (#7425).
	job.substHolds = sub.holdSubstOutputs()
	// And the hook the front end wants poking when this job ends, read here
	// on the shell's own goroutine and carried into the finalizer rather than
	// read from it.
	//
	// The field belongs to the front end and the front end *clears* it when
	// its session ends — see repl.Shell.jobNotifying — so a job's goroutine
	// reading it is reading a field another goroutine writes, which is what
	// it is. `go test -race` says so on cmd/zsh's notify cases; it went
	// unreported until now only because the read happened to sit before a
	// mutex the shell took afterwards, and an accident is not an ordering.
	//
	// Nothing is lost by carrying it. What the hook does once its session has
	// gone is the wake's own business, and the wake is built to be poked
	// after it is closed. The *axis* is not asked here and is not asked from
	// the job either: it moves under a running session — `unsetopt notify` —
	// so it is asked by the front end, late, on the goroutine that owns it.
	// See notifyJobEnded and Runner.NotifiesAsAJobEnds (#4576).
	//
	// **Carried as a box rather than as the function**, because the front end
	// may not have written the field yet: a job the startup file started
	// began before there was a session to tell, and carrying the nil it read
	// then meant its ending woke nobody — its notice waited for the next
	// command where zsh writes it at once (#5892). The box is filled from the
	// field here and again each time the front end asks NotifiesAsAJobEnds,
	// both on the shell's own goroutine, and read under its lock on the
	// job's. See jobEndedHook.
	notifyEnded := r.publishJobEndedHook()
	// And this shell's own note, for the same reason and read on the same
	// goroutine: a shell blocked on a foreground command or on a `wait` is
	// not idle, so the front end's wake reaches nobody. Made here rather
	// than lazily on the far side, because the far side is the job's
	// goroutine. See Runner.jobNoticeWake.
	endedNote := r.ownJobEndedNote()
	// The job is finished however the goroutine ended, which is what keeps an
	// interpreter bug on it from costing more than the job. The shell is
	// blocked on <-job.ready below and `wait` blocks on the same job
	// afterwards, so a goroutine that stopped without saying so leaves a
	// shell waiting for something that is never coming — a hang where there
	// was a crash, which is the worse of the two.
	//
	// finish marks it ready as well, and both are idempotent: a job that
	// never started a process — a builtin, a compound command — becomes
	// ready when it finishes, with a PID of zero.
	status := internalErrorStatus
	// And what ended it, where a signal did: the job's own runner is the only
	// place that saw one, and it is gone by the time anything asks the job.
	// See Job.EndSig for why the status cannot be asked instead.
	endSig := syscall.Signal(0)
	// The job's ending, once: from the body's end, or earlier, from a fatal
	// signal the body was sent while it waits on a pipeline or a `( … )` of
	// its own — see abandonOnDeath.
	var endOnce sync.Once
	// Read here, on the shell's own goroutine, and not asked from the job's.
	twoFiftySix := r.sem().SignalDeathStatusIsTwoFiftySix == Yes
	ended := func(status int, sig syscall.Signal) {
		if sig != 0 && status == 128+int(sig) && twoFiftySix {
			// A job with no process of its own died of the signal inside
			// this shell, which wrote the status the way a shell writes its
			// own; a job reports the encoding a waited-for child gets, as one
			// with a process does. Measured 2026-10-03 on ksh93u+, whose
			// `sleep` is a builtin: `sleep 5 & p=$!; kill $p; wait $p` is
			// 271 there, as it is here for `/bin/sleep`, and was 143 (#5684).
			status = 256 + int(sig)
		}
		endOnce.Do(func() {
			r.jobReaped(job, status, sig)
			r.notifyJobEnded(notifyEnded)
			noteJobEnded(endedNote)
		})
	}
	r.abandonOnDeath(job, ended)
	// Whether something was already waiting for this shell, so that what the
	// job raises before its pid settles can be told from it. See
	// waitinabody.go.
	arrivedBefore := r.anArrivalWaits()
	r.spawn(func() {
		// Errors inside a background job are reported where the job runs;
		// there is nowhere to return them to.
		// Through sublistExpr, because this is a whole statement and an
		// `&&`/`||` list fires for itself in the shell that runs it —
		// measured, `print h && print i &` writes one firing in the column
		// that fires once for a list. See Semantics.DebugTrapSublists.
		if err := sub.sublistExpr(ctx, st.Expr); err != nil {
			sub.diagf("%v\n", err)
			status = 1
			return
		}
		// The job is a subshell, and it is over: its own EXIT trap runs
		// here, before the status the shell will report for it is read.
		sub.forkedBodyIsOneSimpleCommand = isOneSimpleCommand(st.Expr)
		_, sub.jobBodyIsAnAndOrList = st.Expr.(*syntax.BinaryExpr)
		// A death the body's last wait was given up for, where no moment
		// between commands came after it to take it — the tail of a bare
		// and-or list: taken here, so the EXIT trap reads what it would
		// have. See Runner.takeTheBodysDeath.
		if sub.inbox != nil && !sub.diedOfItsOwnSignal() {
			sub.takeTheBodysDeath()
		}
		sub.settleAForkedStoreGiveUp(st.Expr)
		sub.endSubshell(ctx)
		status, endSig = sub.status, sub.diedOfSig
		if endSig != 0 && !sub.diedAsTheJob(st) {
			// A command the body ran died, and the body did not: its
			// status is 128+N and nothing more. See Runner.diedAsTheJob.
			endSig = 0
		}
	}, func() {
		// A child of this shell has ended, which is what a `&` starts
		// wherever it is backed by a process and wherever it is not. On the
		// shell's list rather than a subshell's, because this runs on the
		// job's own goroutine — see Runner.childReaped — and recorded inside
		// the finish rather than after it, because the finish is what
		// releases a `wait` for this job and the arrival has to be there
		// before the script gets past that. See Runner.jobReaped.
		// And the shell around this one is poked, so that a dialect which
		// reports a finished job the moment it ends can look again — and the
		// shell itself, where it is blocked rather than idle. Both are inside
		// ended, which a fatal signal can reach before the body is done. See
		// Runner.notifyJobEnded and abandonOnDeath.
		ended(status, endSig)
		job.substHolds.letGo()
		// After the job is finished rather than before it, so nothing can
		// observe a pipe that has ended while the job that was writing to
		// it is still marked as running.
		releasePipeEnd()
		releaseFds()
		releaseAnchor()
	})

	// Wait for the PID to be known before returning, so `$!` on the next line
	// is not racing the goroutine that sets it.
	<-job.ready
	// And for every other piece of the job to have started, so `kill %1` on
	// that same next line is not racing them either. One pipeline element
	// settles the pid and the rest are pieces this gate counts — see
	// Job.expectPart.
	<-job.started
	// What the job raised meanwhile lands, in a shell that forks, once this
	// shell has gone on. See waitinabody.go.
	r.holdWhatTheJobRaised(arrivedBefore)

	// A disowned job — `cmd &!` — is started and then let go of, so it never
	// reaches the table: nothing lists it, `fg` cannot name it, and the next
	// ordinary background job is `[1]` rather than `[2]`, which is measured.
	//
	// Everything else about it is an ordinary background job, and that is
	// measured too: `$!` is still its process, and the shell exits without
	// waiting for it — exactly as it does for `sleep 0.5 &`.
	//
	// It is not announced either, and that one is reasoned rather than
	// measured: an announcement is `[n] pid`, and a job outside the table
	// has no `n` to print. The measurement that would settle it needs an
	// interactive shell with job control, which a script cannot have —
	// `set -m` is `can't change option: -m` in a non-interactive zsh.
	if !st.Disown {
		r.addJob(job)
	}
	// `$!` is the most recent background job, which is how a script waits for
	// a specific one — and a disowned job is still the most recent one:
	// measured, two `$!` readings either side of a `&!` differ.
	r.setLastJob(job)
	if !st.Disown {
		// The markers are the other half, and a disowned job is in neither
		// the table nor this list: `%%` names a job something can still
		// reach.
		r.becomeCurrentJob(job)
		r.announceJob(job)
	}
	// Starting a job succeeds even when the job will not.
	r.status = 0
	return nil
}

// announceJob says a job has started, which only a shell with someone to tell
// does.
//
// The pid is settled by the time this runs: starting a job waits for it, so
// that `$!` on the next line is not racing the goroutine that sets it, and the
// announcement wants the same number.
func (r *Runner) announceJob(job *Job) {
	if !r.canAnnounce() {
		return
	}
	if !r.ask(r.sem().AnnouncesBackgroundJob, "a background job being announced") {
		return
	}
	if !r.monitor &&
		!r.ask(r.sem().AnnouncesBackgroundJobWithoutTheMonitor,
			"a background job being announced with the monitor off") {
		// The monitor is off and this dialect stops announcing with it. Two
		// of the panel carry on and two go quiet, which is why it is asked
		// rather than assumed either way — see the axis (#1738).
		return
	}
	r.noticef("%s\n", Wording(r.diag().JobStarted, "[%[1]d] %[2]d", job.num, job.Ident()))
}

// canAnnounce reports whether this shell has anybody to tell that a job
// started.
//
// A prompt is that somebody in every dialect, and one dialect also counts the
// monitor on its own — see Semantics.MonitorAloneAnnouncesAJob, which is the
// same seam canResume reads one notice over and which the panel divides
// differently. Read and not asked, for the reason the axis gives.
//
// **A subshell has nobody to tell, and that is unanimous.** The prompt belongs
// to the shell that owns the terminal; a body a real shell would have forked
// draws none and announces nothing, however loudly the shell around it would
// have. Measured 2026-09-28 through a pseudo-terminal, `( sleep 2 & )` typed
// at an interactive prompt with no other job running, counting `[n] pid`
// lines:
//
//	bash 5.3.20  0    ksh93  0    zsh 5.9.2  0    ours  1
//	bash 3.2.57  0    dash   0
//
// **BusyBox ash is silent on the question rather than agreeing**, and that
// difference is the whole of why it is named. Run in the pinned digest
// (alpine@sha256:28bd5fe8b56d…) through the same driver it writes no
// announcement for a subshell's job — and none for a plain `sleep 3 &` at the
// prompt either, which is the control. An instrument reading zero on the case
// *and* on the control has measured nothing about the case, so ash is recorded
// as a column that never announces rather than as a sixth zero.
//
// The same four boundaries all answer 0 in the reference where this answered 1
// in every one of them: `( … )`, `$( … )`, `<( … )` and a compound pipeline
// element. Five columns to nothing, with a sixth that never announces at all,
// is not an axis — so this is read off the clone's own flag rather than added
// to the vector.
//
// It is [Runner.inSubshell] and not a shape, because every one of those four
// boundaries is a clone and none of them announced — the noun is *being a
// copy*, not being parentheses. It is also not JobControl: that flag is the
// front end's and a clone inherits it, which is exactly how the second
// announcement got out (#5021).
//
// **This says nothing about the job's number or its markers**, which is the
// other half of #5021 and is a different mechanism — a compound command holds
// a job number while it runs, so `( sleep 2 & )` numbers its job 2 in zsh and
// `( f )` where `f` backgrounds one numbers it 3. That is measured on the
// issue and deliberately not implemented here: it moves job numbering for
// every compound command in the shell, and the pipeline-element row does not
// yet resolve.
func (r *Runner) canAnnounce() bool {
	if r.inSubshell {
		return false
	}
	return r.JobControl || (r.monitor && r.sem().MonitorAloneAnnouncesAJob == Yes)
}

// NotifiesAsAJobEnds reports whether this shell says a background job has
// finished the moment it finishes, rather than holding the notice until it is
// next about to draw a prompt.
//
// For the front end, which is what opens the wake and what writes the line —
// see Semantics.FinishedJobNoticeArrivesAtOnce and Runner.JobEnded. The same
// two gates FinishedJobNotices already applies are applied here, so a shell
// with nobody to tell arms nothing: a notice exists only where there is job
// control, and no shell in the panel says anything about a background job
// with the monitor off.
//
// Read rather than `ask`ed, for the reason the axis gives.
//
// **It must be called on the shell's own goroutine**, and it is the *only*
// place this question is asked. All three of the things it reads belong to
// that goroutine: `JobControl` is the front end's, `monitor` is moved by
// `set -m` and `setopt monitor`, and the semantics vector is moved by
// `setopt notify` — every one of them while background jobs are running.
// notifyJobEnded used to ask the same question from a *job's* goroutine,
// which made all three a read of state another goroutine writes with nothing
// synchronizing the pair (#4576). Deleting that read is the fix; asking twice
// was what made it possible.
//
// Asking it also hands Runner.JobEnded to the jobs already running, which is
// why it is the front end's question and asked where its wait is: a session
// that wired the hook after a job started — the startup file's — is woken by
// that job's ending from the first time round the wait (#5892). See
// jobEndedHook.
func (r *Runner) NotifiesAsAJobEnds() bool {
	r.publishJobEndedHook()
	return r.JobControl && r.monitor && r.sem().FinishedJobNoticeArrivesAtOnce == Yes
}

// jobEndedHook is Runner.JobEnded as the jobs see it: one box per shell, which
// every job carries from its start and reads under the lock when it ends.
//
// A box rather than the function because the function can arrive after the
// job: the startup file runs before the front end has a session to wire, so a
// job started there read a nil and kept it. The front end writes the field on
// its own goroutine and a job ends on another, so the field cannot be read
// from the job either — see where background takes this. The box is the
// handover: filled on the shell's goroutine, read on the job's.
type jobEndedHook struct {
	mu sync.Mutex
	fn func()
}

// publishJobEndedHook puts Runner.JobEnded in the box, making the box the
// first time, and answers the box. On the shell's own goroutine.
func (r *Runner) publishJobEndedHook() *jobEndedHook {
	if r.jobEndedHook == nil {
		// Made even with nothing to put in it, because that is the case the
		// box is for: a job started before the front end wired the hook has
		// to be carrying the box the front end's hook will be put in.
		r.jobEndedHook = &jobEndedHook{}
	}
	h := r.jobEndedHook
	h.mu.Lock()
	h.fn = r.JobEnded
	h.mu.Unlock()
	return h
}

// call pokes the hook the box holds now, from the goroutine the job ended on.
func (h *jobEndedHook) call() {
	if h == nil {
		return
	}
	h.mu.Lock()
	fn := h.fn
	h.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// notifyJobEnded tells the shell around this one that a job has ended, on the
// goroutine the job ended on.
//
// **It asks nothing.** A job's goroutine cannot read the shell's options or
// its semantics vector, so the decision of whether a finished job is announced
// at once is the front end's, taken on its own goroutine with
// NotifiesAsAJobEnds — which is where repl already takes it, each time round
// the wait, so that `unsetopt notify` under a running session still lands.
// This used to ask as well, and the second copy of the question bought
// nothing: a front end that never arms a wake is not woken by a poke, because
// a poke nobody is waiting for is dropped.
//
// The hook itself is *handed in* rather than read off the Runner, because the
// front end writes that field from its own goroutine when the session ends.
// See where background takes it.
func (r *Runner) notifyJobEnded(notify *jobEndedHook) {
	notify.call()
}

// ownJobEndedNote is this shell's inward note, made on the shell's own
// goroutine the first time a job is started.
func (r *Runner) ownJobEndedNote() chan struct{} {
	if r.jobEnded == nil {
		r.jobEnded = make(chan struct{}, 1)
	}
	return r.jobEnded
}

// noteJobEnded pokes it, from the goroutine the job ended on.
//
// Dropped where one is already waiting, which is correct rather than merely
// tolerable: the note says *look again*, and a reader that has not looked yet
// is going to.
func noteJobEnded(note chan struct{}) {
	select {
	case note <- struct{}{}:
	default:
	}
}

// jobNoticeWake is the channel a blocked shell watches for a finished job, or
// nil where this shell holds the notice for the next prompt.
//
// Nil in four dialects of five and in every non-interactive route, and a nil
// channel is never ready — so a `wait` in a script selects over exactly what
// it selected over before this existed, and a foreground command is run
// through exactly the wait it was run through before.
//
// Asked each time round rather than once, for the reason repl's jobWake gives:
// `unsetopt notify` moves the axis under a session that is already running.
func (r *Runner) jobNoticeWake() <-chan struct{} {
	if !r.NotifiesAsAJobEnds() {
		return nil
	}
	return r.jobEnded
}

// writeFinishedJobNotices says what is owed about the jobs that have ended,
// on the shell's own goroutine.
//
// The same lines the next prompt would have written, written now — which is
// what a dialect reporting a finished job *at once* means where the shell is
// busy rather than idle. The front end writes these at a prompt and this
// writes them where there is no prompt to wait for: the two never both write
// a line, because FinishedJobNotices forgets what it reports.
func (r *Runner) writeFinishedJobNotices() {
	for _, line := range r.FinishedJobNotices() {
		r.noticef("%s\n", line)
	}
}

// FinishedJobNotices is what to say about the jobs that have ended since it
// was last asked, and forgets them.
//
// For the shell around it, because *when* is not this package's to decide: a
// notice arrives before the next prompt rather than the moment the job ends,
// which is why every shell in the panel reports it after the running command
// has finished printing. The rendering is here because the wording is.
//
// Taken and forgotten, the same rule a listing follows: a job is reported
// once. Reporting it and then listing it again would be saying it twice.
func (r *Runner) FinishedJobNotices() []string {
	if !r.JobControl {
		return nil
	}
	return r.takeFinishedJobNotices()
}

// reportFinishedJobsAtAJobBuiltin writes what is owed about finished jobs
// where a job builtin is about to look at the table, in the dialect whose
// builtins report them — see Semantics.FinishedJobIsReportedByAJobBuiltin.
// Only with the monitor on and nothing else to report them: a prompt writes
// its own, and a notice written as the job ended has already let it go.
func (r *Runner) reportFinishedJobsAtAJobBuiltin() {
	if !r.finishedJobsAwaitAJobBuiltin() {
		return
	}
	for _, line := range r.takeFinishedJobNotices() {
		r.printf("%s\n", line)
	}
}

// finishedJobsAwaitAJobBuiltin reports whether a finished job stays in the
// table, unreported, until a job builtin or the way out reports it: the
// monitor on, no prompt to write the notice before, NOTIFY off, and a dialect
// whose job builtins report. See reportFinishedJobsAtAJobBuiltin and
// Diagnostics.FinishedJobsReportedAtExit.
//
// A `wait` does not report the job it waited out on this route, so the job
// stays for that report too. Measured 2026-10-05 on zsh 5.9.2 through a
// pseudo-terminal, `zsh -c 'set -m; setopt nonotify; sleep 0.1 & …'` (#6148):
//
//	wait; jobs; echo end          [1]  + done  sleep 0.1, then end
//	wait %1; echo $?; jobs        0, then the done line
//	wait; wait %1                 the done line, then `%1: no such job`, 127
//	wait; echo end; exit          end, then the done line
//
// and with NOTIFY at its default the same `wait; jobs` lists nothing: the
// notice went out, to nobody, when the job was noticed.
func (r *Runner) finishedJobsAwaitAJobBuiltin() bool {
	return r.monitor && !r.JobControl && !r.reportsFinishedJobsToNobody() &&
		r.sem().FinishedJobIsReportedByAJobBuiltin == Yes
}

// takeFinishedJobNotices is FinishedJobNotices with the question of who is
// listening already answered.
func (r *Runner) takeFinishedJobNotices() []string {
	return r.takeFinishedJobNoticesWhere(nil)
}

// takeFinishedJobNoticesWhere is takeFinishedJobNotices for the finished jobs
// owed answers yes to, or for all of them where owed is nil. A finished job
// it answers no for stays where it is.
func (r *Runner) takeFinishedJobNoticesWhere(owed func(*Job) bool) []string {
	if !r.monitor {
		// Shared ground rather than an axis: measured 2026-09-10 on a
		// pseudo-terminal with the monitor off, no shell in the panel says
		// anything when a background job finishes — not even the two that
		// still announce its *start*. dash's late report of one with an empty
		// command is its own oddity, measured and not reproduced (#1738).
		return nil
	}
	// Before the notices are built rather than after: a job `bg` let go of
	// finishes only when the shell asks, and asking afterwards would report it
	// one prompt later than it ended.
	r.reapJobs()
	var lines []string
	withSlot := r.commandSlot != 0
	r.engageMarksByNumber(withSlot)
	var left []int
	kept := r.jobs[:0]
	for _, j := range r.jobs {
		if !j.Finished() || (owed != nil && !owed(j)) {
			kept = append(kept, j)
			continue
		}
		left = append(left, j.num)
		// The command is always shown, even in the two dialects that leave
		// it out of a `jobs` listing: both of them print it here. That is
		// what makes JobsShowBackgroundCommand a question about the listing
		// rather than about the text.
		lines = append(lines, r.jobNoticeLine(j.num, j, true))
	}
	for i := len(kept); i < len(r.jobs); i++ {
		r.jobs[i] = nil
	}
	r.jobs = kept
	for _, n := range left {
		r.marksAfterLeaving(n, withSlot)
	}
	return lines
}

// waitFor blocks for one job, or gives up on it because a trapped signal
// arrived, and reports which of the two happened.
//
// The handler is *not* run here. It runs where every other handler does, at
// the top of the next statement, which is what keeps `wait; echo $?` printing
// the trap's output first and the signal's status second in that order.
func (r *Runner) waitFor(j *Job) (status int, sig syscall.Signal, interrupted, stopped bool) {
	// A job nothing is waiting on has to be waited for here, or this would
	// block on a channel no goroutine is ever going to close. That is what ^Z
	// leaves behind — see reapJobs — and between commands this shell is the
	// only waiter, so blocking on the process is not racing anything.
	r.waitOutPolledJob(j)
	giveUp := r.stoppedJobEndsAWait(j)
	if r.unspecified {
		// The axis went unanswered and this shell has said so. Waiting after
		// that would be picking one of the two answers anyway — and the one
		// that can wait for ever.
		return 0, 0, false, false
	}
	if giveUp != nil && r.noticeStoppedJob(j) {
		// Already standing stopped when the wait was asked for, which is the
		// ordinary shape: a script stops a job and then waits for it.
		return 0, 0, false, true
	}
	// A background body about to wait on a job of its own. See
	// Runner.settleBackgroundJobBeforeAJobWait (#7061).
	r.settleBackgroundJobBeforeAJobWait(j.waitChannel())
	sig, hit, gaveUp := r.awaitOrArrivalFor(j.waitChannel(), giveUp,
		r.pendingTrapForAJobWait(j), r.anArrivalEndsABodysWait)
	if r.unspecified {
		return 0, 0, false, false
	}
	if hit {
		return 0, sig, true, false
	}
	// A wait that returned is the shell noticing what has ended. See
	// Runner.noticeElementEnds.
	r.noticeElementEnds()
	if gaveUp {
		r.noticeStoppedJob(j)
		return 0, 0, false, true
	}
	// And a wait is where the shell notices every other job that has ended
	// too, not only the one it was waiting for. Measured 2026-10-02 on zsh
	// 5.9.2 (#5349): `sleep 0 & sleep 0 & wait $!; wait %%; wait %-` is
	// `no current job` and then `no previous job` — job 1 had gone as well.
	//
	// Except a bare `wait` in the column that leaves its jobs for the next
	// listing. See Semantics.BareWaitLeavesJobsForTheListing.
	if !r.bareWaitLeavesJobs {
		r.noticeFinishedJobs()
	}
	// The job this wait was for has just ended, and the dialect that reports
	// a finished job the moment it ends reports this one **before the wait
	// returns** — measured 2026-09-25 on zsh 5.9.2, `sleep 0.4 & wait; print
	// WAITED` writes the notice and then `WAITED`.
	//
	return j.Status, 0, false, false
}

// stoppedJobEndsAWait is what ends a wait for this job because the job
// stopped, or nil where this shell goes on waiting for it.
//
// nil in three cases and each is a different reason. The dialect may simply
// wait — the base answer, and what four of the five columns do. The monitor
// may be off, which is where the panel is unanimous about waiting and where
// a `&` job does not even have a process group of its own to be stopped as.
// And a job with no process of its own — a background builtin, a compound
// command — has nothing that can stop, so there is nothing to be told.
func (r *Runner) stoppedJobEndsAWait(j *Job) <-chan struct{} {
	if !r.monitor || j.PID == 0 {
		return nil
	}
	if !r.ask(r.sem().WaitGivesUpOnAStoppedJob, "a `wait` given up because the job stopped") {
		return nil
	}
	return j.stopNote
}

// stoppedWaitStatus is what a `wait` that named a job reports when it gave up
// because the job stopped: the status of a command that signal killed, which
// is what bash answers — 145 for the SIGSTOP it was measured with.
func (r *Runner) stoppedWaitStatus(j *Job) int {
	return r.signalDeathStatus(syscall.Signal(j.StopSig))
}

// waitOutPolledJob blocks on the process of a job the shell has been asking
// after, until it is no longer running.
func (r *Runner) waitOutPolledJob(j *Job) {
	if !j.polled || j.PID == 0 || j.Finished() || r.WaitForCommand == nil {
		return
	}
	for {
		w, err := r.WaitForCommand(j.PID)
		if err != nil {
			j.Stopped = false
			j.finish(r.status)
			return
		}
		status, stopped := r.waitResult(w)
		if stopped {
			// Stopped again while being waited for, which is where zsh's
			// `wait %1` sits for good. Recorded and waited on again rather
			// than answered, because the job has not ended.
			j.Stopped, j.StopSig = true, int(w.Signal)
			continue
		}
		j.Stopped = false
		j.finishKilled(status, endingSignal(w))
		return
	}
}

// noticeWaitedSignal says out loud that the child this `wait` reaped was ended
// by a signal, in the one dialect that does.
//
// Only a `wait` that *named* something. A bare `wait` says nothing in every
// column, measured, which is why this is called from the two narrowed routes
// and not from the loop over every job.
//
// The signal is read back out of the status rather than carried on the Job,
// and that is exact rather than a guess in the only dialect that reaches here:
// its encoding is 256 plus the signal (Semantics.SignalDeathStatusIsTwoFiftySix)
// and no `exit` can produce a status above 255, so nothing but a signal death
// lands in that range. A dialect encoding with 128 would be ambiguous — 143 is
// both `exit 143` and a TERM — and none of those has a wording here, so the
// ambiguity is not reachable. If one ever gains one, the signal wants carrying
// on the Job instead.
func (r *Runner) noticeWaitedSignal(j *Job, status int) {
	if j.saidAtARead {
		// Already reported at a read: measured, `K & p=$!; /bin/sleep
		// 0.3⏎wait $p` writes the notice at line 2 and the wait nothing.
		// See jobreadnotice.go.
		return
	}
	if j.endSeenByAForegroundReap && r.sem().WaitIsQuietForADeathAForegroundReapSaw == Yes {
		// A foreground command's reap got to the death first, and this
		// `wait` is not the one to say it. See
		// Semantics.WaitIsQuietForADeathAForegroundReapSaw.
		return
	}
	if r.writeAJobsKilledListing(j) {
		// A pipeline its last element's death ended, which is listed as
		// the job. See killedpipeline.go (#7618).
		return
	}
	r.noticeWaitedSignalIn(j, status, r.diag().WaitSignalNotice)
}

// foregroundReap is what the shell just waited for in the foreground, for
// markSignalDeathsSeenByAForegroundReap.
type foregroundReap uint8

const (
	// reapOfAProgram is an external command's own process.
	reapOfAProgram foregroundReap = iota
	// reapOfAPipeline is a pipeline's forked elements, which ksh93 and dash
	// fork whatever runs in them.
	reapOfAPipeline
	// reapOfASubshell is the copy a `( … )` or a substitution ran in, which
	// is a fork only where Semantics.WaitIsQuietForADeathASubshellsReapSaw
	// says so.
	reapOfASubshell
)

// markSignalDeathsSeenByAForegroundReap records, on each job a signal has
// already ended, that a child the shell waited for in the foreground was
// reaped after it. See Semantics.WaitIsQuietForADeathAForegroundReapSaw.
func (r *Runner) markSignalDeathsSeenByAForegroundReap(of foregroundReap) {
	if r.sem().WaitIsQuietForADeathAForegroundReapSaw != Yes {
		return
	}
	if of == reapOfASubshell && r.sem().WaitIsQuietForADeathASubshellsReapSaw != Yes {
		// Not a fork in this dialect: a `( : )` runs in the shell itself.
		// Where the copy ran a program, that program's own reap marked it.
		return
	}
	if of != reapOfAProgram {
		// A copy that ran only builtins ends in microseconds, before the
		// job's own goroutine has seen a death `kill` has only just sent.
		// A real shell's fork takes longer than a signal takes to land,
		// so its reap finds the program already dead: measured, dash is
		// quiet for `kill -USR1 $!; ( : ); wait $!` with nothing between.
		r.awaitTheDeathsSent()
	}
	for _, j := range r.jobs {
		if j != nil && j.Finished() && j.EndSig != 0 {
			j.endSeenByAForegroundReap = true
		}
	}
}

// deathLandsWithin bounds how long awaitTheDeathsSent holds a fork's reap for
// a death `kill` sent. A signal that ends a program by default lands well
// inside it; the bound is for a program that catches the signal and goes on.
const deathLandsWithin = 100 * time.Millisecond

// noteADeathSent records, on the job whose one program pid is, that `kill`
// sent it a signal that ends it by default. INT and QUIT end a program, though
// not a body; see endsABodyByDefault.
func (r *Runner) noteADeathSent(pid int, name string) {
	if r.sem().WaitIsQuietForADeathAForegroundReapSaw != Yes ||
		(!endsABodyByDefault(name) && name != "INT" && name != "QUIT") {
		return
	}
	for _, j := range r.jobs {
		if j != nil && j.oneProgram && !j.Finished() &&
			(j.PID == pid || int(j.bodysProgram.Load()) == pid) {
			j.deathSent.Store(true)
		}
	}
}

// awaitTheDeathsSent holds the reap of a fork until each death `kill` sent
// has landed, once per signal, and for no longer than deathLandsWithin. See
// markSignalDeathsSeenByAForegroundReap.
func (r *Runner) awaitTheDeathsSent() {
	for _, j := range r.jobs {
		if j == nil || !j.deathSent.CompareAndSwap(true, false) || j.Finished() {
			continue
		}
		t := time.NewTimer(deathLandsWithin)
		select {
		case <-j.done:
		case <-t.C:
		}
		t.Stop()
	}
}

// noticeWaitedSignalIn is noticeWaitedSignal with the dialect's sentence for
// it named, for the route that is not a `wait`. See
// Runner.announceSignalDeathsAtAForegroundReap.
func (r *Runner) noticeWaitedSignalIn(j *Job, status int, notice string) {
	// The signal the job recorded, where it recorded one: exact under every
	// encoding, including the one where 143 is both `exit 143` and a TERM.
	sig := j.EndSig
	if sig == 0 {
		base := r.signalDeathStatus(0)
		if r.unspecified {
			return
		}
		if base < 256 {
			// Under the 128 encoding a status says nothing a job did not
			// record: `exit 158` is that status as well as a USR1.
			return
		}
		sig = status - base
	}
	if sig <= 0 || sig > maxNamedSignal {
		return
	}
	if quietSignal(syscall.Signal(sig)) ||
		(syscall.Signal(sig) == syscall.SIGTERM && r.diag().WaitIsQuietForTerminate) ||
		(r.diag().WaitIsQuietForATrappedSignal && r.trapsTheSignal(syscall.Signal(sig))) {
		// The deaths no column remarks on, and the ones a dialect's `wait`
		// keeps quiet where its foreground route speaks: a TERM, and a
		// signal the shell traps as it waits. See
		// Diagnostics.WaitIsQuietForTerminate and
		// Diagnostics.WaitIsQuietForATrappedSignal.
		return
	}
	said := r.status
	if !r.ask(r.sem().WaitReportsTheSignalThatEndedTheJob, "a `wait` naming the signal that ended the job it reaped") {
		// A refusal to *say* something, so the status stays what the wait
		// reports: the signal already made it, and two of the five columns
		// reach here and write nothing.
		r.status, r.unspecified = said, false
		return
	}
	if w := notice; w != "" {
		r.diagf("%s\n", Wording(w, "wait: %[1]d: %[2]s", j.Ident(), r.signalDescription(syscall.Signal(sig))))
		return
	}
	// No sentence of its own, so the one a signal that ended a foreground
	// command earns — which is what the two columns without a `wait`-flavored
	// wording write here, byte for byte.
	r.killedNotice(syscall.Signal(sig), j.Ident(), j.Command)
}

// maxNamedSignal bounds what a status may be read back as a signal. Higher
// than any signal either supported platform has, and low enough that an
// ordinary status cannot reach it once the 256 base is taken off.
const maxNamedSignal = 64

// collectedBeforeABareWait reports whether a job had been collected before a
// bare `wait` came to it, which is what decides whether that `wait` reaped it
// and so whether it says how the job ended. See
// Semantics.BareWaitReportsASignalDeath.
//
// A job with a process of its own was collected once it finished: the
// process ends when it ends, as the reference's does. A job with none is a
// body on a goroutine, and it finishes far sooner than any fork could die —
// `( kill -USR1 $BASHPID ) & wait` ended before the `wait` began, every run,
// where the reference's fork is still alive when its parent reaches the `wait`
// and is reported by it. So such a job is collected once the shell has noticed
// it at a reap, the moment the reference learns of a child's end — see
// Runner.noticeFinishedJobs. Measured 2026-11-04 on bash 5.3.20: that line
// writes the row, and `( kill -USR1 $BASHPID ) & /bin/sleep 0.2; wait` does
// not (#7387).
func (r *Runner) collectedBeforeABareWait(j *Job) bool {
	if !j.Finished() {
		return false
	}
	return j.PID != 0 || r.noticedJobs[j]
}

// jobABareWaitKeeps is the job a bare `wait`, letting go of the rest of the
// table, keeps for a later listing: the one `$!` names, if it had already
// ended when the wait began. silent says the rest go with no notice held for
// the next read, which is the same answer: `K & sleep 0.3; sleep 0.2 &
// wait⏎echo next` writes no notice in bash 5.3.20 though `$!` was running.
// Nothing is kept and nothing is silent where the dialect keeps none.
//
// Read, not asked: whether a job had ended when the wait began is a matter of
// timing, and a shell with no dialect would complain on some runs of a script
// and not others. Unanswered keeps nothing, as before this axis. See
// Semantics.BareWaitKeepsTheLastJobThatEndedBeforeIt (#7679).
func (r *Runner) jobABareWaitKeeps(endedBeforeTheWait []*Job) (keep *Job, silent bool) {
	if len(endedBeforeTheWait) == 0 || r.sem().BareWaitKeepsTheLastJobThatEndedBeforeIt != Yes {
		return nil, false
	}
	if !r.lastJobPIDSet {
		return nil, true
	}
	i := slices.IndexFunc(endedBeforeTheWait, func(j *Job) bool { return j.Ident() == r.lastJobPID })
	if i < 0 {
		return nil, true
	}
	return endedBeforeTheWait[i], true
}

// biWait waits for background jobs.
//
// With no arguments it waits for all of them and reports 0, which is what
// every shell in the panel does regardless of how the jobs exited — unless a
// trapped signal cuts the wait short, which is the one thing that gives a
// bare `wait` a status of its own.
func biWait(r *Runner, _ context.Context, args []string) int {
	r.forgetANumberNobodyHolds()
	// And a killed program's notice held for the next read is let go of:
	// measured, `shopt -s lastpipe; : | K; wait⏎echo next` writes none, and
	// `wait $!` none either. See lastpipenotice.go (#7617).
	r.letHeldNoticesGo()
	r.reportFinishedJobsAtAJobBuiltin()
	// Whatever this wait is for, the shell is about to reap what it can —
	// which is where a coprocess that ended is noticed. See
	// Runner.retireCoproc for the measurements, and note that a `wait` is one
	// of the ways rather than the way: a subshell or an external command
	// delivers the same notice without any wait being written.
	defer r.retireCoproc()
	// And the notice a finished job is owed, in the dialect that does not
	// hold it for the next prompt: measured 2026-09-25 on zsh 5.9.2, `sleep
	// 0.4 & wait; print WAITED` writes `[1]  + done  sleep 0.4` and *then*
	// `WAITED`. A deferred call, so it is written before this builtin
	// returns whichever of the several ways out it takes (#4531).
	//
	// Here rather than in Runner.waitFor, which is where the notice is owed
	// and is the wrong place to pay it: a notice **forgets** the job it
	// reports, and the walks below hold the job table while they wait. One
	// of them ranged over the live slice and read the nil that forgetting
	// leaves behind.
	defer func() {
		if r.NotifiesAsAJobEnds() {
			r.writeFinishedJobNotices()
		}
	}()
	args, opts, code := r.waitOptions(args)
	if code != 0 {
		return code
	}
	if r.jobsInherited {
		// A subshell holding nothing but its parent's jobs can look at them
		// and cannot wait for them. Measured 2026-09-25 in a zsh 5.9.2
		// started `-fm` with two running jobs: `( wait %2 )` says
		// `can't manipulate jobs in subshell` at 1 where `( jobs %2 )` on
		// the same line writes the row. Ahead of every operand form,
		// including `-n`, because the refusal is about the table and not
		// about which of them was written.
		if slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "%") }) {
			return r.refuseAJobThisShellDidNotStart("wait")
		}
	}
	if opts.next {
		if opts.reading != WaitNextJobFirstToSucceed {
			return r.waitNext(args, opts)
		}
		if len(args) == 0 {
			return r.waitUntilOneSucceeds(opts)
		}
		// With operands the letter changes nothing, measured: `wait -n
		// p1 p2` waits both out and reports the last one's status,
		// exactly as `wait p1 p2` does. So this falls through to the
		// ordinary operand walk below rather than to waitNext.
		opts.next = false
	}
	if len(args) == 0 {
		return r.bareWait(opts)
	}
	return r.waitForOperands(args, opts)
}

// bareWait is `wait` with no operands: every job this shell started.
func (r *Runner) bareWait(opts waitOpts) int {
	// A bare `wait` names no job, so `-p` empties its variable rather
	// than leaving it alone — measured, and the same rule the narrowed
	// form follows when it finds nothing to wait for.
	r.storeWaitedPID(opts, nil)
	// And the elements this shell's pipelines left running, in the
	// dialect that leaves them: they are children of this shell and of
	// no job. See strayelements.go.
	if sig, hit := r.waitForStrayElements(); hit {
		return r.interruptedWaitStatus(sig, false)
	}
	if r.jobsInherited {
		// And it does not wait for them either, which is the half a
		// refusal would not have shown: measured, `( wait )` in that
		// same shell answers 0 at once while both jobs run on. A bare
		// `wait` is for the jobs this shell started, and it started
		// none.
		return 0
	}
	// And it reaches the `( … )` this shell is, in the dialect where the
	// parentheses are a job: measured 2026-10-02 on zsh 5.9.2, `( wait;
	// jobs %1 ); :` is `%1: no such job` where `( jobs %1 ); :` is 0,
	// and the same unforked. See subshellSelfLookup.
	r.subshellSelfWaited = true
	// A copy of the table, because waiting can now write a finished
	// job's notice — a *different* job's, ending while this one is
	// waited out — and a notice forgets what it reports. Ranging over
	// the live slice read the nils that forgetting leaves behind.
	if r.sem().BareWaitLeavesJobsForTheListing == Yes {
		r.bareWaitLeavesJobs = true
		defer func() { r.bareWaitLeavesJobs = false }()
	}
	// The jobs that ended before this wait began, which it does not report
	// and which are still owed a notice at the next read. See
	// jobreadnotice.go.
	var endedBeforeTheWait []*Job
	for _, j := range slices.Clone(r.jobs) {
		if j == nil {
			continue
		}
		endedBefore := r.collectedBeforeABareWait(j)
		if endedBefore {
			endedBeforeTheWait = append(endedBeforeTheWait, j)
		}
		if st, stop := r.bareWaitFor(j, endedBefore); stop {
			return st
		}
	}
	r.letGoOfWhatABareWaitReaped(endedBeforeTheWait)
	return 0
}

// bareWaitFor waits out one job for a bare `wait`, and answers the status
// and whether the wait ends there.
func (r *Runner) bareWaitFor(j *Job, endedBefore bool) (int, bool) {
	st, sig, hit, stopped := r.waitFor(j)
	if r.unspecified {
		return r.status, true
	}
	if hit {
		// The jobs are left alone: the wait did not finish, so a
		// later `wait` still has them to wait for.
		return r.interruptedWaitStatus(sig, false), true
	}
	if stopped {
		// Said and stepped over rather than returned on: a bare
		// `wait` is for every job, and giving up on one of them is
		// not giving up on the rest. Measured — with a stopped job
		// and a running one, bash warns and then waits out the
		// running one before coming back at 0.
		r.reportStoppedWait(j, r.diag().WaitJobStopped, j.Ident())
		return 0, false
	}
	// Collected, wherever the table keeps it: see
	// Job.goneToKill.
	j.collected = true
	if r.bareWaitLeavesJobs && r.sem().WaitLeavesTheJobForTheListing == Yes {
		// Reported by this wait as a named one would have been, so
		// its number goes the same way: `true & wait; false & sleep
		// 0.1; jobs` lists the second job as `[1]` alone there.
		j.heldForTheListing = true
	}
	// Where the dialect's bare `wait` says how a job ended, it
	// says what the named route says. Read, not asked: a shell
	// with no dialect has no row to write. See
	// Semantics.BareWaitReportsASignalDeath.
	switch r.sem().BareWaitReportsASignalDeath {
	case BareWaitReportsASignalDeathItReaps:
		if !endedBefore {
			r.noticeWaitedSignal(j, st)
		}
	case BareWaitReportsASignalDeathUnderTheMonitor:
		if r.monitor {
			r.noticeWaitedSignal(j, st)
		}
	}
	return 0, false
}

// letGoOfWhatABareWaitReaped takes the jobs a bare `wait` waited out from
// the table, where nothing is left to report them.
func (r *Runner) letGoOfWhatABareWaitReaped(endedBeforeTheWait []*Job) {
	// The jobs stay where they are, because a job a bare `wait` reaped
	// is still owed a notice. Measured 2026-09-05 at a prompt on a
	// pseudo-terminal with `sleep 2 &` and then `wait`, so the wait is
	// really what reaps it: bash 5.3.15, bash 3.2.57, bash 3.2 run as
	// `sh`, dash and ksh93u+ all write the `Done` row afterwards, and a
	// `jobs` listing after that writes nothing — so the notice is what
	// forgets them, exactly as it is everywhere else.
	//
	// Unless there is nobody to tell, in which case the notice will
	// never come and this is the only place they can be let go of: a
	// shell with no job control that held them here would start listing
	// finished jobs a shell without this line never listed.
	//
	// And one column keeps them for its next listing even so: measured
	// 2026-10-03 on ksh93u+ from a script, `( exit 3 ) & wait; jobs` lists
	// the job once and a second `jobs` nothing, where every other column
	// lists nothing at all. See Semantics.BareWaitLeavesJobsForTheListing
	// (#5687).
	// Nor where a job builtin or the way out still reports them, which is
	// a notice yet to come. See finishedJobsAwaitAJobBuiltin.
	if !r.JobControl && r.sem().BareWaitLeavesJobsForTheListing != Yes && !r.finishedJobsAwaitAJobBuiltin() {
		// One at a time, so that the markers hear of each: where a
		// command holds a slot, they are numbers that outlive the jobs
		// they were on. See Semantics.ACommandHoldsAJobSlot.
		keep, silent := r.jobABareWaitKeeps(endedBeforeTheWait)
		for _, j := range slices.Clone(r.jobs) {
			if j == nil || j == keep {
				continue
			}
			// A job a signal ended before this `wait` began is still
			// reported at the next read, in the dialect that keeps no
			// job here. See jobreadnotice.go.
			if !silent && slices.Contains(endedBeforeTheWait, j) {
				r.holdAJobForTheRead(j)
			}
			r.Forget(j)
		}
		if keep == nil {
			r.jobs, r.jobOrder = nil, nil
		}
	}
}

// waitForOperands is `wait` with operands: each job or process in turn,
// reporting the last one's status.
func (r *Runner) waitForOperands(args []string, opts waitOpts) int {
	last := 0
	// The last job actually waited out, which is what `-p` names when the
	// operands are several: measured, `wait -p V $b1 $b2` leaves V holding
	// b2 — the last id, and the one whose status is reported.
	var named *Job
	defer func() { r.storeWaitedPID(opts, named) }()
	for _, a := range args {
		if strings.HasPrefix(a, "%") {
			var j *Job
			last, j = r.waitJobSpecNaming(a)
			if j != nil {
				named = j
			}
			if r.unspecified {
				return r.status
			}
			continue
		}
		st, j, stop := r.waitForPID(a, last)
		if j != nil {
			named = j
		}
		if stop {
			return st
		}
		last = st
	}
	return last
}

// waitForPID waits out the operand a, a process id, and answers the status
// so far — last where it waited for nothing it could report — the job it
// waited out last, which `-p` names even where a later one ends the wait,
// and whether the wait ends there.
func (r *Runner) waitForPID(a string, last int) (int, *Job, bool) {
	pid, ok := atoi(a)
	if !ok {
		return r.waitBadJob(a), nil, true
	}
	waitable := r.waitableByIdent(pid)
	if r.unspecified {
		// The axis above went unanswered, so this shell has refused
		// rather than reported. Saying `no such process` on top of that
		// would be answering it after all.
		return r.status, nil, true
	}
	var named *Job
	for _, j := range waitable {
		st, sig, hit, stopped := r.waitFor(j)
		if r.unspecified {
			return r.status, named, true
		}
		if hit {
			return r.interruptedWaitStatus(sig, true), named, true
		}
		if stopped {
			// Nothing said on this route — measured, `wait $!` for a
			// stopped job is 145 in silence where `wait %1` warns —
			// and the job stays in the table, because a job that
			// stopped is not a job that finished.
			return r.stoppedWaitStatus(j), named, true
		}
		last, named = st, j
		r.noticeWaitedSignal(j, st)
		// And the job is finished with, exactly as the `%` spec route
		// finishes with the job it waited out: its number goes back to
		// the table. See Runner.reap.
		r.reap(j)
	}
	if named == nil {
		// A number that is not one of this shell's children. Unanimous
		// on the status — 127, the one a command that is not there
		// reports — and two of the four say so out loud.
		if w := r.diag().WaitNotOurChild; w != "" && !r.jobSpecMissIsSilent() {
			r.diagf("%s\n", Wording(w, "", pid))
		}
		return 127, nil, false
	}
	return last, named, false
}

// waitOptions reads the leading options, in the three dialects that have any.
//
// zsh has none: `wait -x` is a job spec there and comes back as a job that
// was not found, which is what this did for everybody. The other three refuse
// an option they do not know, in the words and with the usage line their bad
// options already use.
//
// Ending them at `--` is unanimous. `-n` — wait for whichever job finishes
// first — is one dialect's and implemented; its remaining letters (-f, -p)
// and ksh93's --version are not, and say so rather than being taken as a job
// and reported as missing.
func (r *Runner) waitOptions(args []string) (rest []string, opts waitOpts, code int) {
	for len(args) > 0 {
		a := args[0]
		if len(a) < 2 || a[0] != '-' {
			return args, opts, 0
		}
		if a == "--" {
			return args[1:], opts, 0
		}
		if a == "-n" {
			// Asked on the exact word: in the shell with no options at all
			// the same word is a job spec, and the axis below decides that.
			if reading := r.waitNextJob(); reading != WaitNextJobAbsent {
				args, opts.next, opts.reading = args[1:], true, reading
				continue
			}
			if r.unspecified {
				return nil, waitOpts{}, 2
			}
		}
		if !r.ask(r.sem().WaitReadsOptions, "`wait -x` read as an option rather than as a job") {
			return args, opts, 0
		}
		if r.unspecified {
			return nil, waitOpts{}, 2
		}
		// Past -n there is one more letter this shell implements, and it
		// takes an argument — so the word has to be walked rather than
		// compared, and a bundle spends the rest of itself on that argument
		// the way every other option word here does: `-np V` and `-npV` are
		// both the pair. Measured 2026-09-13 on bash 5.3.15.
		used, code := r.waitLetters(a, args[1:], &opts)
		if code != 0 {
			return nil, waitOpts{}, code
		}
		args = args[1+used:]
	}
	return args, opts, 0
}

// waitOpts is what the option words asked for: `-n` and `-p var`.
//
// A struct rather than two results because the pair is read together and
// `wait -p V -n %2` is one request — and because the next letter this shell
// grows will be a third thing the same walk collects.
type waitOpts struct {
	// next is `-n`: report the first job to finish rather than waiting the
	// operands out in order.
	next bool
	// reading is which of the two shapes of `-n` this dialect has, carried
	// beside the flag so the waiting code does not ask the axis a second
	// time. See Semantics.WaitNextJob.
	reading WaitNextJobReading
	// pvar is `-p`'s argument, the name the finished job's process id is
	// stored under, and named says the letter was given at all. The two are
	// separate because the store happens even when there is no job to name:
	// measured, a bare `wait -p V` empties V rather than leaving it alone.
	pvar  string
	named bool
}

// waitLetters walks one option word past the leading `-`, and returns how
// many of the words *after* it were consumed as an argument.
//
// A letter this shell does not implement is refused whole-word, which is what
// the panel does: the diagnostic names the word rather than the letter inside
// it, and Diagnostics.UnimplementedOptionLetters is what separates a letter
// the dialect has from one nobody has.
func (r *Runner) waitLetters(word string, rest []string, opts *waitOpts) (used, code int) {
	letters := word[1:]
	for i := 0; i < len(letters); i++ {
		switch letters[i] {
		case 'n':
			reading := r.waitNextJob()
			if reading == WaitNextJobAbsent {
				if r.unspecified {
					return 0, 2
				}
				return 0, r.refuseOption("wait", word, "")
			}
			opts.next, opts.reading = true, reading
		case 'p':
			if !r.ask(r.sem().WaitPNamesTheFinishedJob, "`wait -p var` naming the job the status came from") {
				if r.unspecified {
					return 0, 2
				}
				return 0, r.refuseOption("wait", word, "")
			}
			opts.named = true
			if tail := letters[i+1:]; tail != "" {
				opts.pvar = tail
				return 0, 0
			}
			if len(rest) == 0 {
				// The letter is there and its argument is not. bash's own
				// wording for an option that wants one.
				return 0, r.refuseOption("wait", word, "")
			}
			opts.pvar = rest[0]
			return 1, 0
		default:
			return 0, r.refuseOption("wait", word, "")
		}
	}
	return 0, 0
}

// waitNext is `wait -n`: block until whichever job finishes first and report
// its status, forgetting it the way a plain wait for it would. With nothing
// to wait for the answer is a missing command's 127 and no words at all —
// measured in the one shell with the letter.
//
// The operands narrow which jobs count. `wait -n` with nothing after it takes
// the first of every job the shell holds; `wait -n %2 %3` takes the first of
// those two and lets a job that finishes sooner go on being a job. Measured
// 2026-09-13 on bash 5.3.15 with a one-second job and a two-second one: the
// bare form reports the first and the narrowed form reports the second.
//
// This function used to take no arguments at all, which is the whole of the
// defect: a script that named the jobs it cared about was answered by
// whichever unrelated job happened to end first, seconds too early and with
// another job's status.
// waitNextJob resolves the axis, and only where a `-n` word was really
// written. An unanswered one refuses the way every other axis does.
func (r *Runner) waitNextJob() WaitNextJobReading {
	reading := r.sem().WaitNextJob
	if reading == WaitNextJobUnspecified {
		r.diagf("%s\n", r.unanswered("`wait -n`"))
		r.status = 2
		r.unspecified = true
		return WaitNextJobAbsent
	}
	return reading
}

// waitUntilOneSucceeds is the second reading of `wait -n` with no operands:
// the jobs are waited out in order and the first one that exited 0 ends the
// wait at 0, while running out without one reports 129.
//
// See Semantics.WaitNextJobFirstToSucceed for the four arrangements that tell
// this from the reading next door, from a plain `wait`, and from a refusal.
// The jobs that were not reached are left where they are, exactly as a bare
// `wait` leaves the ones it reaped: a job still owed a notice is still owed
// one.
func (r *Runner) waitUntilOneSucceeds(opts waitOpts) int {
	r.storeWaitedPID(opts, nil)
	// The jobs that were still running when this wait *began*, taken as a
	// snapshot rather than asked per job as the loop goes.
	//
	// A job that had already ended does not count: measured, with `sh -c
	// 'exit 7' &` and a second in between, `wait -n` is 0 there, and 129 for
	// the same job when it is still running. So the 129 is about a job this
	// wait really waited out, which is what makes a shell that has already
	// reaped everything answer 0 rather than "none succeeded".
	//
	// Asked once at the top because the loop takes time: a job that was
	// running when the wait began and finished while an earlier one was
	// being waited out is still one of this wait's jobs, and asking it again
	// halfway through would drop it. That is the second row of the
	// measurement — two jobs, the failing one finishing first — where the
	// answer is the later job's success.
	var live []*Job
	for _, j := range r.jobs {
		if !j.Finished() {
			live = append(live, j)
		}
	}
	waited := false
	for _, j := range live {
		status, sig, hit, stopped := r.waitFor(j)
		if r.unspecified {
			return r.status
		}
		if hit {
			return r.interruptedWaitStatus(sig, false)
		}
		if stopped {
			// Said and stepped over, as a bare `wait` does: giving up on one
			// job is not giving up on the rest.
			r.reportStoppedWait(j, r.diag().WaitJobStopped, j.Ident())
			continue
		}
		if status == 0 {
			return 0
		}
		waited = true
	}
	if !waited {
		// Nothing was waited out, so nothing failed to succeed: measured,
		// `wait -n` over jobs that had all ended is 0 there. The 129 is what
		// a run that *did* wait and found no success reports.
		//
		// But a table with nothing in it at all is 127, as it is in the
		// other reading: re-measured 2026-10-03 in the pinned image, `wait
		// -n` alone is 127 from a script and from `-c`, and `(exit 3) &
		// sleep 0.2; wait -n; wait -n` is 0 twice, the ended job staying in
		// the table until a listing reports it.
		if len(r.jobs) == 0 {
			return 127
		}
		return 0
	}
	return waitNextJobNoneSucceeded
}

func (r *Runner) waitNext(args []string, opts waitOpts) int {
	jobs, code := r.waitNextJobs(args)
	if code != 0 {
		r.storeWaitedPID(opts, nil)
		return code
	}
	if len(jobs) == 0 {
		r.storeWaitedPID(opts, nil)
		return 127
	}
	// The same seventh trigger as a plain wait, asked over every job this one
	// could return from: it blocks only while none of them has ended. See
	// Runner.settleBackgroundJobBeforeAJobWait.
	ends := make([]<-chan struct{}, len(jobs))
	for i, j := range jobs {
		ends[i] = j.done
	}
	r.settleBackgroundJobBeforeAJobWait(ends...)
	first := make(chan *Job, len(jobs))
	for _, j := range jobs {
		go func(j *Job) {
			j.Wait()
			first <- j
		}(j)
	}
	j := <-first
	st := j.Status
	r.storeWaitedPID(opts, j)
	r.reap(j)
	return st
}

// waitNextJobs is the set `wait -n` may return from: every job with no
// operands, and the ones the operands name otherwise.
//
// An operand that names nothing is the same complaint and the same status a
// plain `wait` gives it, which is what keeps one spelling of "no such job"
// in the shell rather than two.
func (r *Runner) waitNextJobs(args []string) ([]*Job, int) {
	if len(args) == 0 {
		return r.jobs, 0
	}
	var jobs []*Job
	for _, a := range args {
		if strings.HasPrefix(a, "%") {
			j, code := r.findJobQuietly(a)
			if code == jobFound {
				jobs = append(jobs, j)
				continue
			}
			if code == jobIsTheSubshell {
				r.subshellSelfWaited = true
				continue
			}
			if code == jobSpecAmbiguous {
				r.diagf("%s\n", Wording(r.diag().AmbiguousJobSpec,
					"%[1]s: %[2]s: ambiguous job spec", "wait", strings.TrimPrefix(a, "%")))
				return nil, orDefault(r.diag().WaitNoSuchJobStatus, 127)
			}
			if code == jobSpecUnanswered {
				return nil, r.status
			}
			if !r.ask(r.sem().WaitReportsAMissingJob, "`wait` reporting a job spec that names nothing") {
				if r.unspecified {
					return nil, r.status
				}
				continue
			}
			r.waitReportsNoSuchJob(a, code)
			return nil, orDefault(r.diag().WaitNoSuchJobStatus, 127)
		}
		pid, ok := atoi(a)
		if !ok {
			return nil, r.waitBadJob(a)
		}
		found := false
		waitable := r.waitableByIdent(pid)
		if r.unspecified {
			return nil, r.status
		}
		for _, j := range waitable {
			jobs = append(jobs, j)
			found = true
		}
		if !found {
			if w := r.diag().WaitNotOurChild; w != "" && !r.jobSpecMissIsSilent() {
				r.diagf("%s\n", Wording(w, "", pid))
			}
			return nil, 127
		}
	}
	return jobs, 0
}

// storeWaitedPID is `-p`'s half: the process id of the job the status came
// from, written through the same store an assignment uses so that
// `wait -p A[$key] -n %2` reaches an associative element.
//
// A nil job empties the name rather than leaving it alone, which is measured:
// `V=preset; wait -p V` with nothing to wait for leaves V empty in bash
// 5.3.15. So the letter always writes once it was given.
func (r *Runner) storeWaitedPID(opts waitOpts, j *Job) {
	if !opts.named || opts.pvar == "" {
		return
	}
	value := ""
	if j != nil {
		value = strconv.Itoa(j.Ident())
	}
	r.storeThroughOperand(opts.pvar, value)
}

// reportStoppedWait says a wait gave up because the job stopped, in whichever
// of the two wordings the caller is. Nothing is said where the dialect has no
// wording, which is every dialect that does not give up at all.
func (r *Runner) reportStoppedWait(j *Job, wording string, extra ...any) {
	if wording == "" {
		return
	}
	args := append([]any{r.jobNumber(j) + 1}, extra...)
	r.diagf("%s\n", Wording(wording, "", args...))
}

// interruptedWaitStatus is what `wait` reports when a trapped signal cut it
// short. named says the wait had an operand rather than being a bare one.
//
// Two questions, and only the second is new. A bare `wait` reports what a
// command killed by that signal reports, which is an encoding this package
// already asks about: 128 plus the signal in most of the panel and 256 plus
// it in one shell, and that shell answers this the same way — 286 for USR1,
// exactly its answer for a command USR1 killed. A `wait` that names a job
// splits differently, and the axis is asked there.
func (r *Runner) interruptedWaitStatus(sig syscall.Signal, named bool) int {
	if named {
		if r.ask(r.sem().WaitForAJobFailsWhenInterrupted,
			"the status of an interrupted `wait` that names a job") {
			return 1
		}
		if r.unspecified {
			return r.status
		}
	}
	st := r.signalDeathStatus(sig)
	if r.unspecified {
		return r.status
	}
	return st
}

// waitJobSpecNaming waits for the job a `%` spec names, and hands the job
// back so that `-p` can name it.
//
// The job is returned only where one was found and waited out: a spec that
// names nothing, or a wait that gave up, leaves `-p` with nothing to write
// but the empty string.
func (r *Runner) waitJobSpecNaming(spec string) (int, *Job) {
	j, code := r.findJobQuietly(spec)
	switch code {
	case jobIsTheSubshell:
		// Returned from at once, and gone once it has been: see
		// subshellSelfLookup.
		r.subshellSelfWaited = true
		return 0, nil
	case jobFound:
		st, sig, hit, stopped := r.waitFor(j)
		if r.unspecified {
			return r.status, nil
		}
		if hit {
			// The wait did not finish, so the job is not finished with
			// either and stays in the table for the next one.
			return r.interruptedWaitStatus(sig, true), nil
		}
		if stopped {
			// Kept for the same reason, and said out loud on this route:
			// the wait gave up, the job is still there stopped, and `fg`
			// and `bg` can still name it.
			r.reportStoppedWait(j, r.diag().WaitForJobStopped)
			return r.stoppedWaitStatus(j), nil
		}
		r.reap(j)
		r.noticeWaitedSignal(j, st)
		return st, j
	case jobSpecAmbiguous:
		r.diagf("%s\n", Wording(r.diag().AmbiguousJobSpec,
			"%[1]s: %[2]s: ambiguous job spec", "wait", strings.TrimPrefix(spec, "%")))
		return orDefault(r.diag().WaitNoSuchJobStatus, 127), nil
	case jobSpecUnanswered:
		return r.status, nil
	}
	// A spec that names nothing: said and failed, or — in one shell —
	// nothing at all and 0.
	if !r.ask(r.sem().WaitReportsAMissingJob, "`wait` reporting a job spec that names nothing") {
		if r.unspecified {
			return r.status, nil
		}
		return 0, nil
	}
	r.waitReportsNoSuchJob(spec, code)
	return orDefault(r.diag().WaitNoSuchJobStatus, 127), nil
}

// waitReportsNoSuchJob is the one sentence both of `wait`'s routes write for a
// spec that names nothing — worded by the spec's shape where the dialect does
// that. See jobSpecMiss.
//
// A spec that named the running command's slot is a miss by its own words,
// whatever its shape: `%%` there is `%%: no such job` and not `no current
// job`. See Semantics.ACommandHoldsAJobSlot.
func (r *Runner) waitReportsNoSuchJob(spec string, code int) {
	if r.jobSpecMissIsSilent() {
		return
	}
	if line, ok := jobSpecMiss(r.diag(), "wait", spec); ok && code != jobOnAnEmptySlot {
		r.diagf("%s\n", line)
		return
	}
	r.diagf("%s\n", Wording(r.diag().WaitNoSuchJob, "wait: %[1]s: no such job", spec))
}

// waitBadJob is an operand that names neither a process nor a job.
//
// Four wordings and three statuses, and none of them is the substrate's old
// one: bash quotes the word and says it is neither a pid nor a job spec,
// dash calls it an illegal number, ksh93 lists what it would have taken, and
// zsh calls it a job that was not found and reports 127 — the status of a
// command that is not there, which is what it takes the operand to have been.
func (r *Runner) waitBadJob(operand string) int {
	d := r.diag()
	r.diagf("%s\n", Wording(d.WaitBadJob, "wait: %[1]s: not a pid", operand))
	return orDefault(d.WaitBadJobStatus, 2)
}

// addStoppedJob records a foreground command that stopped rather than
// finished.
//
// It is a job now: `jobs` lists it, `fg` and `bg` name it, and it holds a
// process that is still there and will stay there until something tells it to
// go on. A shell that forgot it would leave the process stopped forever with
// nothing able to name it.
func (r *Runner) addStoppedJob(pid int, argv []string, sig syscall.Signal) {
	job := &Job{
		Stopped: true,
		StopSig: int(sig),
		Command: strings.Join(argv, " "),
		polled:  true,
		done:    make(chan struct{}),
		ready:   make(chan struct{}),
		// Already stopped and already noticed: this job was built *from* the
		// stop, so there is no note for the shell to take later. Nothing is
		// waiting on its process either — that is what `polled` says — so
		// nothing would ever close the channel.
		stopNote:    make(chan struct{}),
		noticedStop: true,
	}
	// Through settlePID rather than as a field, so that the field's one write
	// is the one the channel publishes. A job stopped in the foreground has
	// its process from the start; there is nothing left to settle later.
	//
	// With a group of its own, which is what a foreground command this shell
	// was watching always has: the group is how it came to be stopped at all
	// — see setProcessGroup's caller, where the foreground half does not ask
	// about the monitor.
	job.settleStartedPID(pid, true)
	r.addJob(job)
	r.setLastJob(job)
	r.becomeCurrentJob(job)
	r.announceStopped(job)
}

// announceStopped says the job in front of the shell stopped.
//
// Immediately rather than before the next prompt, which is what separates it
// from the notice a job that *ended* gets: measured, `sleep 5; echo after`
// stopped with ^Z prints the notice and then `after` in every shell in the
// panel, so the notice belongs where the stop happened and not where the
// prompt is drawn.
//
// Only where there is somebody to tell, the same rule announceJob follows: a
// script is told nothing about its jobs by any shell in the panel.
func (r *Runner) announceStopped(j *Job) {
	// A new stop is something the person has not been shown, whether or not
	// an earlier one was — measured, a `jobs` listing followed by a second ^Z
	// makes bash warn about stopped jobs at the next `exit` all over again.
	r.toldOfJobsAtExit, r.tellingOfJobsAtExit = false, false
	r.exitWaived = false
	if !r.JobControl {
		return
	}
	dg := r.diag()
	if dg.JobStoppedNoticeOnANewLine {
		// The terminal echoed `^Z` where the cursor was and left it there, so
		// two of the four start the notice on a line of its own and the other
		// two write it straight after the echo. The same shape as the newline
		// the prompt writes after a ^C, and measured the same way.
		r.noticef("\n")
	}
	i := r.jobNumber(j)
	if w := dg.JobStoppedNotice; w != "" && !r.namesThePIDInANotice() {
		r.noticef("%s\n", Wording(w, "", i, r.jobMarker(j), r.name(), j.Command))
		return
	}
	// Nothing said otherwise, so the notice is the listing's own row, which is
	// what three of the four print.
	//
	// And what the fourth prints once it has been asked to name the pid: the
	// dialect with a sentence here replaces the sentence rather than widening
	// it, measured 2026-09-25 — `zsh: suspended  sleep 5` with the option off
	// and `[1]  + 98875 suspended  sleep 5` with it on (#4491). A sentence
	// with no job number and no marker has nowhere to put a pid, which is why
	// the option reaches past the wording rather than growing a twin of it.
	r.noticef("%s\n", r.jobNoticeLine(i, j, false))
}

// reapJobs asks after the jobs nothing is waiting on, and is how a job that
// `bg` let go of ever finishes.
//
// A `&` job is waited for by the goroutine that started it, and a job `fg`
// put back in front is waited for by `fg` itself. What ^Z leaves behind has
// neither: the command was in the foreground, the wait for it returned when
// it stopped, and after `bg` there is nobody left to notice it end. Without
// this a resumed job is listed as `Running` for the rest of the session,
// never reports that it finished, and never lets go of its process.
//
// A poll rather than a waiter, because the shell asking is the only arrangement
// with exactly one reaper: this runs between commands, where nothing else in
// this shell is waiting for anything, so there is no race over who collects
// the status.
func (r *Runner) reapJobs() {
	// Before the poll and outside its guard, because it is a different
	// question: this is not asking the kernel anything, only taking what the
	// goroutine waiting on a `&` job's process has already been told. A
	// Runner with no PollCommand still has those goroutines.
	for _, j := range r.jobs {
		r.noticeStoppedJob(j)
	}
	if r.PollCommand == nil {
		return
	}
	for _, j := range r.jobs {
		if !j.polled || j.PID == 0 || j.Finished() {
			continue
		}
		w, changed, err := r.PollCommand(j.PID)
		if err != nil {
			// The process is gone and this shell cannot say with what status —
			// most often because something outside reaped it. Finishing it is
			// the honest answer: keeping it would leave a job in the table
			// that nothing can ever resume or report.
			j.Stopped = false
			j.finish(r.status)
			continue
		}
		if !changed {
			continue
		}
		if w.Stopped {
			j.Stopped, j.StopSig = true, int(w.Signal)
			continue
		}
		status, _ := r.waitResult(w)
		j.Stopped = false
		j.finishKilled(status, endingSignal(w))
	}
}

// endingSignal is the signal that ended a command, from what the wait saw, and
// 0 where it exited by itself.
//
// A function rather than the field, because a Wait carries Signal for a stop
// as well and a job that was stopped and then resumed must not be recorded as
// having *died* of the signal that stopped it.
func endingSignal(w Wait) syscall.Signal {
	if !w.Killed {
		return 0
	}
	return w.Signal
}

// noticeStoppedJob takes into the job what the goroutine waiting on its
// process saw, and reports whether the job is standing stopped now.
//
// The other half of Job.stopNote. The goroutine may only say that it happened;
// recording it is the shell's, on the shell's own thread of control, because
// Stopped and StopSig are read all over this package by a shell that is
// between statements and would otherwise be racing the job.
//
// Once, which is what keeps `bg` from being undone: a job the script resumed
// is running again, and a note that fired before it was resumed must not put
// it back to stopped the next time anything looks.
func (r *Runner) noticeStoppedJob(j *Job) bool {
	if j.noticedStop || j.Finished() {
		return j.Stopped && !j.Finished()
	}
	sig, saw := j.sawStop()
	if !saw {
		return false
	}
	j.noticedStop = true
	j.Stopped, j.StopSig = true, int(sig)
	return true
}

// HoldsExitForJobs reports whether this shell should stay rather than exit,
// because leaving now would abandon a job — and says so when it does.
//
// Exported because both ways out of a session reach it and only one of them is
// in this package: `exit` is a builtin, and the end of input is the front
// end's. Measured, the two are the same warning in the same words.
//
// Two kinds of job, asked in one place because the shells answer them in one
// sentence. A stopped job is the older half and is governed by
// Semantics.StoppedJobsHoldTheExit; a running one is
// Runner.ChecksRunningJobsAtExit, which both shells that hold spell
// `checkjobs`. Measured through a pseudo-terminal on 2026-09-08 against bash
// 5.3.15 and zsh 5.9.2, and every rule below is one of those runs:
//
//   - Stopped wins the sentence. With a job suspended *and* a `sleep 40 &` in
//     the table, bash says `There are stopped jobs.` and zsh says
//     `you have suspended jobs.` — neither mentions the running one, though
//     bash's listing under the sentence shows both.
//   - The running half needs the option and the stopped half does not, in
//     bash. `shopt -u checkjobs` still warns about a suspended job and no
//     longer warns about a running one.
//   - In zsh the option is the master of both, which is
//     Runner.ChecksStoppedJobsAtExit: `unsetopt checkjobs` and a suspended job
//     is an exit that happens.
//   - The status the held `exit` reports is the same for either kind — 1 in
//     bash, 0 in zsh — so Diagnostics.StoppedJobsAtExitStatus answers for
//     both and did not have to grow a twin.
//
// Once, and what "once" means is measured rather than assumed. The warning
// itself counts as having been told, so a second `exit` leaves; so does a
// `jobs` listing, which is the shell showing the same thing on purpose; and a
// job stopping afterwards starts the count again. Any other command in between
// does not — bash and zsh both warn again after an `echo`, and both warn again
// after the `echo $?` that reads the held exit's own status.
func (r *Runner) HoldsExitForJobs() bool { return r.holdsExitForJobs(nil) }

// holdsExitForJobs is HoldsExitForJobs with something to write before the
// sentence when the exit is held: the `exit` builtin's word for leaving, which
// is written before the shell knows it is staying. See biExit.
func (r *Runner) holdsExitForJobs(first func()) bool {
	byCommand := r.sem().HeldExitWaivedForTheNextCommandOnly == Yes
	if !r.JobControl || (!byCommand && r.toldOfJobsAtExit) || (byCommand && r.exitWaived) {
		return false
	}
	// A prompt the dialect does not account to, which is a prompt with the
	// monitor off in one of them: `exit` leaves. See accountsForJobsAtExit.
	if !r.accountsForJobsAtExit() {
		return false
	}
	// A table that is entirely the parent's holds nothing this shell would
	// abandon, so there is nothing to warn about and nothing to stay for.
	// Measured 2026-09-25 at a `-fiV +Z` session of zsh 5.9.2 with a running
	// job: `(exit 42)` answers 42 and says nothing, where `exit` on the line
	// outside says `you have running jobs.` first. Without this line an
	// `(exit N)` inside a session with jobs wrote that sentence from the
	// subshell — found by internal/promptfidelity, whose one pinning line
	// ends in exactly that construct. See Runner.jobsInherited.
	if r.jobsInherited {
		return false
	}
	wording := r.jobsAtExitSentence(r.name())
	if wording == "" {
		return false
	}
	if !r.ask(r.sem().StoppedJobsHoldTheExit, "an exit held back by a job that would be abandoned") {
		// Unspecified is left to the caller: the axis has already complained,
		// and a shell that cannot say whether to stay had better leave than
		// refuse to.
		return false
	}
	// Both, and the second is what carries it to the next chunk: `exit` twice
	// leaves, and the end of input twice leaves without any chunk running
	// between the two.
	r.toldOfJobsAtExit, r.tellingOfJobsAtExit = true, true
	r.exitWaived = true
	if first != nil {
		first()
	}
	// Written plainly rather than through the dialect's location prefix: one
	// of the two shells that says this names itself in the sentence and the
	// other names nobody at all, and neither writes the line number a prompt's
	// diagnostics carry.
	r.errf("%s\n", wording)
	r.listJobsHeldAtExit()
	return true
}

// jobsAtExitSentence is what this shell has to say about the jobs it is about
// to abandon, or "" where it has nothing to say.
//
// Folded out of [Runner.HoldsExitForJobs] rather than written again beside it,
// because there are now two routes to the same sentence and only one of them
// can hold: a session asks through the `exit` builtin and through the end of
// input, and a shell with no prompt accounts for its jobs on the way out (see
// Runner.tellOfJobsLeftBehind). A second copy would be a copy that has to
// acquire each later fix separately, which is how the first one loses them.
//
// The choice between the two wordings, and the options that gate each, are
// the measurements [Runner.HoldsExitForJobs] carries.
func (r *Runner) jobsAtExitSentence(name string) string {
	// The *first* of each kind that this shell would report, because where
	// the two readings part it is a question about position. A job whose
	// kind the shell is not checking is passed over rather than counted:
	// measured 2026-09-26 at a `-fiV +Z` session of zsh 5.9.2 with
	// `unsetopt checkrunningjobs`, a running job in front of a stopped one
	// still draws `you have suspended jobs.`, so the running job is skipped
	// rather than being the first job and answering with silence.
	firstStopped, firstRunning := -1, -1
	checksStopped, checksRunning := r.ChecksStoppedJobsAtExit(), r.ChecksRunningJobsAtExit()
	for i, j := range r.jobs {
		switch {
		case j.Finished():
		case j.Stopped:
			if checksStopped && firstStopped < 0 {
				firstStopped = i
			}
		default:
			if checksRunning && firstRunning < 0 {
				firstRunning = i
			}
		}
	}
	stoppedSentence := func() string {
		return Wording(r.diag().StoppedJobsAtExit, "there are stopped jobs", name)
	}
	switch {
	case firstStopped < 0 && firstRunning < 0:
		return ""
	case firstStopped < 0:
		return Wording(r.diag().RunningJobsAtExit, "there are running jobs", name)
	case firstRunning < 0:
		return stoppedSentence()
	}
	// One of each, and now the noun matters. Asked here and nowhere earlier,
	// because this is the only arrangement the two readings answer
	// differently — and not even all of it: a stopped job in *front* of a
	// running one draws the stopped sentence under both readings, so only a
	// running one in front is a question. See
	// Semantics.JobsAtExitSentenceFollowsTheTableOrder (#4544).
	if firstRunning < firstStopped {
		if r.ask(r.sem().JobsAtExitSentenceFollowsTheTableOrder,
			"which sentence a table holding a running job in front of a stopped one draws") {
			return Wording(r.diag().RunningJobsAtExit, "there are running jobs", name)
		}
		if r.unspecified {
			// The refusal is the whole answer. Saying something as well
			// would be answering the question it has just declined.
			r.unspecified = false
			return ""
		}
	}
	return stoppedSentence()
}

// accountsForJobsAtExit reports whether this shell says anything at all about
// the jobs it is leaving behind — the sentence naming them, and the sentence
// saying they were hung up.
//
// A prompt is that reason in every dialect. One dialect also counts the
// **monitor** on its own, which is Semantics.MonitorAloneAccountsForJobsAtExit
// — the same shape [Runner.canAnnounce] has one surface earlier, and divided
// the same way by the panel.
//
// The monitor and not interactivity, which is the whole of #4542: a shell
// turns the monitor on for a session, so the two agree in every shell a person
// ever sits at and part only where something moves one while holding the other.
// Measured 2026-09-25 against zsh 5.9.2 on a pseudo-terminal, `sleep 3 &` and
// then an exit:
//
//	interactive  monitor   written
//	no           off       nothing              zsh -f script
//	no           **on**    **both sentences**   zsh -fm script
//	yes          **off**   **nothing**          zsh -fiV +Z, unsetopt monitor
//	yes          on        both sentences       zsh -fiV +Z
//
// The answer moves with the monitor in both rows where interactivity is held
// fixed and does not move with interactivity in either row where the monitor
// is, so the monitor is the noun. Read and not `ask`ed, for the reason the
// axis gives.
//
// And a prompt is not always enough. With the monitor off one dialect says
// nothing at all, which is Semantics.MonitorOffSilencesJobsAtExit — the
// third row of the table above, which this read as "both sentences" until
// #6028.
func (r *Runner) accountsForJobsAtExit() bool {
	if r.JobControl {
		return r.monitor || r.sem().MonitorOffSilencesJobsAtExit != Yes
	}
	return r.monitor && r.sem().MonitorAloneAccountsForJobsAtExit == Yes
}

// tellOfJobsLeftBehind writes the sentence about the jobs a shell with **no
// prompt** is abandoning, on its way out.
//
// The same sentence [Runner.HoldsExitForJobs] writes, reached the other way.
// There it is a *hold*: the shell stays, and the person may type `exit` again.
// A script has nobody to ask and nowhere to stay, so the identical sentence is
// an accounting line and nothing waits on it.
//
// Not at a prompt — that route has already asked, through `exit` and through
// the end of input.
//
// The subshell guards mirror hangUpJobsIfAsked's and are **belt-and-braces
// rather than measured**, which is worth saying because the obvious comment
// here would claim more than the code does. Dropping both `r.inSubshell` and
// `r.jobsInherited` changes nothing on any route reachable today — a `( … )`
// and a `( … ) &` in a `-m` script each still write the sentence exactly
// once, checked by mutation against the built binary — so a clone is stopped
// somewhere earlier and these are a second lock on a door that is already
// shut. They are kept because the sibling has them and because the route
// that would need them is one axis away: this shell reads the monitor as
// still *on* inside a clone where the reference reads it off.
//
// Measured 2026-09-25 against zsh 5.9.2 on a pseudo-terminal, `zsh -fm` over a
// script holding `sleep 3 &`: the shell writes `you have running jobs.` and
// then `warning: 1 jobs SIGHUPed`, both on the error stream and both before
// the EXIT trap, and exits 0. With `-f` in place of `-fm` it writes neither.
//
// Two things this shell does not yet do on this route, both measured and both
// left to #4545 rather than guessed at: the reference **locates** each line as
// `<script>:N:` where a session names the shell — the name is already right
// here and only the line is missing — and an explicit `exit N` that is told
// about a job leaves with 1 rather than with N.
//
// And one it does wrong on both routes rather than on this one, which is
// #4544: with a running job and a stopped one in the table, the sentence is
// chosen by whichever comes **first**, where jobsAtExitSentence prefers the
// stopped one wherever it sits. That reading is bash's and is right there;
// this route inherits it rather than introducing it.
//
// The table is not listed under it. Whether a dialect ever lists is
// Semantics.HeldExitListsTheJobs, and the one dialect that reaches here
// answers No — measured at a session and measured again here, where `zsh -fm`
// writes the sentence with no rows beneath it.
func (r *Runner) tellOfJobsLeftBehind(atTheExit bool) bool {
	if r.inSubshell || r.JobControl || r.jobsInherited || r.toldOfJobsAtExit || r.toldOfJobsWithNoPrompt {
		return false
	}
	// A `jobs` listing waives the sentence for the chunk it ran in as well as
	// for the next one, which is the half toldOfJobsAtExit alone missed: a
	// prompt reads its next chunk only after the line that listed, and a
	// shell with no prompt can reach its `exit` in the same chunk. A command
	// string is one chunk, so a listing anywhere in it waives the sentence.
	//
	// Measured 2026-10-05 through a pseudo-terminal on zsh 5.9.2 (#6173):
	// `zsh -c 'set -m; sleep 1 & jobs >/dev/null; exit 7'` writes only the
	// hangup warning and leaves with 7, and so do `jobs -l`, `jobs %1`, `jobs
	// -p`, a `jobs %2` that names nothing, a listing inside a function, in
	// `eval`, as `builtin jobs`, before any job existed, and with another job
	// started after it. A listing in `( … )`, in `$( … )`, in the background,
	// or refused for a bad letter does not count. In a script file the
	// listing waives an `exit` on its own line or the next one and not one
	// two lines on, and running off the end counts as part of the last line.
	if r.tellingOfJobsAtExit {
		return false
	}
	if !r.accountsForJobsAtExit() {
		return false
	}
	// Take the stop notices first, because on this route nothing else has.
	// A session sweeps them in reapJobs between one command and the next, so
	// by the time a prompt asks, every job's Stopped is current; a script's
	// last command is followed by no command at all, and `sleep 30 & kill
	// -STOP %1` reached here with the job still reading as running. It chose
	// the wrong sentence of the two and then hung up a job the reference
	// leaves alone. Measured 2026-09-25, `zsh -fm` over exactly that script:
	// zsh 5.9.2 writes `you have suspended jobs.` and nothing else.
	//
	// The same sweep reapJobs opens with, and for the same reason it is
	// outside that function's PollCommand guard: this asks the kernel
	// nothing, it only takes what the goroutine waiting on the job has
	// already been told. Before the sentence is chosen *and* before the
	// hangup that Finish runs next, which reads Stopped too.
	//
	// And a stop this shell asked for and has not been told about is waited
	// for first, which is the other half of the same sentence: `kill -STOP
	// %1` returns when the signal is *sent*, so where that `kill` is the
	// script's last command the sweep can arrive before the goroutine
	// blocked on the process has been scheduled. See
	// Runner.awaitExpectedStops (#4558).
	r.awaitExpectedStops()
	for _, j := range r.jobs {
		r.noticeStoppedJob(j)
	}
	// After the sweep and not before it: the end of a command string names
	// no job, but the hangup that follows still reads which ones stopped.
	if !atTheExit && r.Route == RouteCommandString && r.diag().JobsAtExitOnACommandString {
		// See Diagnostics.JobsAtExitOnACommandString.
		return false
	}
	wording := r.jobsAtExitSentence(r.jobsAtExitName(atTheExit))
	if wording == "" {
		return false
	}
	r.toldOfJobsAtExit = true
	// And for good, which is the difference from a prompt's: with no person
	// to have seen it at the next line, the sentence is said once. Measured
	// 2026-10-05 on zsh 5.9.2, `set -m⏎sleep 1 &⏎eval exit⏎:⏎exit` writes
	// the sentence for the `eval` and leaves at the `exit` two lines on
	// without a second one (#6078).
	r.toldOfJobsWithNoPrompt = true
	r.errf("%s\n", wording)
	return true
}

// jobsAtExitName is the name the two sentences about abandoned jobs carry.
//
// The shell's own name at a prompt, and on the script route the script's name
// with a line after it — which is what the name a script's other diagnostics
// carry already looks like. See Diagnostics.JobsAtExitLocatedInAScript for the
// rows, and note that `Runner.name()` was already right on both routes: only
// the number was missing (#4545).
//
// atTheExit says the caller is the `exit` builtin rather than the way out. It
// is the whole of the arithmetic: an `exit` writes its sentence on its own
// line, and a shell running off the end of a script is one line past the last
// one it read.
func (r *Runner) jobsAtExitName(atTheExit bool) string {
	if r.Route == RouteCommandString && r.diag().JobsAtExitOnACommandString {
		// Where a diagnostic of the `exit`'s own line is: the function's
		// name and its line inside one. See
		// Diagnostics.JobsAtExitOnACommandString.
		name, line, _ := r.locationNameAndLine(true)
		if line == 0 {
			// A one-line function's line, which a location leaves out as
			// every other diagnostic here does: measured 2026-10-05, `f() {
			// exit; }; f` is `f: you have running jobs.` (#6078).
			return name
		}
		return name + ":" + strconv.Itoa(line)
	}
	if atTheExit && r.diag().JobsAtExitLocatedInAScript && r.Route == RouteScriptFile && r.locationIsInsideEvalText() {
		// An `exit` in `eval` text is located in the text, as it is on the
		// `-c` route: `(eval):1: you have running jobs.` (#6078).
		name, line, _ := r.locationNameAndLine(false)
		return name + ":" + strconv.Itoa(line)
	}
	if !r.diag().JobsAtExitLocatedInAScript || r.Route != RouteScriptFile {
		return r.name()
	}
	line := r.lastStmtLine
	if !atTheExit {
		line++
	}
	return r.name() + ":" + strconv.Itoa(line)
}

// jobsHungUpName is the same name for the hangup warning, which is written
// after the sentence and is a line further down when an `exit` wrote one.
//
// The row that separates the two is `sleep 3 & / setopt no_check_jobs / exit
// 7`: no sentence, and the warning lands on the `exit`'s own line rather than
// one past it. So it is the sentence an `exit` wrote that costs the line and
// not the `exit` itself — and a script that ran off the end writes both at the
// same number whether or not there was a sentence.
func (r *Runner) jobsHungUpName() string {
	if r.Route == RouteCommandString && r.diag().JobsAtExitOnACommandString {
		// The `exit`'s line where an `exit` ran and wrote no sentence, and
		// line 1 otherwise — at the end of the string, and behind a sentence
		// an `exit` wrote. See Diagnostics.JobsAtExitOnACommandString.
		//
		// The line is the outermost one: inside a function the call's own
		// line at the top of the string, however deep, and inside `eval` text
		// at the top the text's own location. Measured 2026-10-05 through a
		// pseudo-terminal on zsh 5.9.2 with `setopt nocheckjobs` (#6078):
		//
		//	f() {⏎:⏎exit⏎}⏎f on line 8         zsh:8: warning …
		//	g calling f, g on line 10           zsh:10:
		//	eval exit at the top                (eval):1:
		//	f() {⏎eval exit⏎}⏎f on line 7      zsh:7:
		//
		// And "wrote no sentence" is this `exit`'s own sentence: one written
		// by an `exit` held inside `eval` before it moves nothing, so a later
		// `exit` on line 3 is `zsh:3:`.
		if r.exitRan && !r.leavingExitTold && r.exitLocation != "" {
			return r.exitLocation
		}
		return r.name() + ":1"
	}
	if !r.diag().JobsAtExitLocatedInAScript || r.Route != RouteScriptFile {
		return r.name()
	}
	line := r.lastStmtLine
	if !r.exitRan || r.leavingExitTold {
		line++
	}
	return r.name() + ":" + strconv.Itoa(line)
}

// outermostLocation is the name and line of the outermost place the shell is
// running: the call's line at the top of the string inside any function, and
// the text's own location inside `eval` text at the top. See jobsHungUpName
// for the rows.
func (r *Runner) outermostLocation() string {
	if len(r.frames) > 0 {
		return r.name() + ":" + strconv.Itoa(r.frames[0].Line)
	}
	if r.locationIsInsideEvalText() {
		name, line, _ := r.locationNameAndLine(false)
		return name + ":" + strconv.Itoa(line)
	}
	return r.name() + ":" + strconv.Itoa(r.lastStmtLine)
}

// listJobsHeldAtExit prints the job table under the sentence, where the shell
// does that.
//
// Two conditions and they are different in kind. Whether this shell ever
// lists is Semantics.HeldExitListsTheJobs — bash does and zsh does not, in
// every case measured. Whether it lists *now* is the option, because bash's
// one `checkjobs` buys both halves of checking the jobs: with it off, the
// stopped-job sentence still appears and the table under it does not.
//
// Not asked through Runner.ask, because it is only ever reached in a shell
// that has already held an exit — the two dialects that never hold have no
// answer to give and are never put the question.
func (r *Runner) listJobsHeldAtExit() {
	if !r.ChecksRunningJobsAtExit() || r.sem().HeldExitListsTheJobs != Yes {
		return
	}
	// The same rows `jobs` writes, current-and-previous markers and all:
	// measured, the table under the sentence is `[1]+  Stopped ...` beside
	// `[2]-  Running ...`, which is the listing's own line and not a second
	// rendering of it.
	for _, j := range r.jobs {
		if j.Finished() {
			continue
		}
		r.noticef("%s\n", r.jobLineAs(j.num, j, true, false))
	}
}

// LastCommandWasInterrupted reports whether the command that just ran ended
// because it was interrupted.
//
// For the shell around it, and for one thing only: the terminal echoed `^C`
// where the cursor was and left it there, so the next prompt has to start on a
// line of its own. That is the same debt a stopped job's notice pays, and the
// two are answered in different places because a stop is something this
// package prints and an interrupt is not.
//
// Asked of the command rather than of the process, and that is the whole
// reason it exists. A shell that hands the terminal to what it runs is no
// longer in the foreground group, so the ^C never reaches it and a handler of
// its own hears nothing — which is exactly the arrangement job control puts it
// in. What ended the command is the fact; hearing the signal was only ever a
// proxy for it, and one that stopped being true the moment `fg` and `bg` could
// work at all.
func (r *Runner) LastCommandWasInterrupted() bool { return r.diedOfSig == syscall.SIGINT }

// UnsettledEnds counts the foreground commands this shell has seen ended by a
// signal and suspended by a stop. A front end compares the counts before and
// after a line to learn whether one of them did.
//
// It is the question a shell asks before it keeps the terminal settings a
// command left behind (#6105). A command that exits keeps them: `stty -ixon`
// typed at the prompt lasts in zsh 5.9.2, bash 5.3, ksh93 and dash. A command
// a stop suspended keeps nothing in zsh, bash or ksh93. A command a signal
// ended keeps nothing in bash or ksh93, which put back what was there before
// it, and zsh keeps its settings. Measured 2026-10-05 through a pty with
// `sh -c 'stty -ixon; kill -TERM $$'` and `kill -STOP $$`.
//
// Counts rather than flags, so that a command that ends normally later on the
// same line does not hide the one before it. They are also per Runner, so a
// subshell's own commands are not counted. That is right: the subshell itself
// exits, and that is what the shell around it sees.
func (r *Runner) UnsettledEnds() (signaled, stopped int) { return r.signalEnds, r.stopEnds }

// countUnsettled records one foreground wait for UnsettledEnds.
func (r *Runner) countUnsettled(killed, stopped bool) {
	if killed {
		r.signalEnds++
	}
	if stopped {
		r.stopEnds++
	}
}

// setLastJob records a job's pid as `$!`.
//
// Only the pid. Which job the markers point at is jobOrder's, and the two are
// read apart because they stop being the same thing the moment the job ends —
// `$!` is never dropped, because no shell in the panel empties it, and a job
// that has left the table must not still answer `%%`. A disowned job is one
// of these and not the other: it is the most recent background job for `$!`
// and is in no table for `%%` to find.
func (r *Runner) setLastJob(j *Job) {
	r.lastJobPID, r.lastJobPIDSet = j.Ident(), true
}

// addJob puts a job in the table under a number of its own.
//
// The number is the job's identity and not its place in the table, which is
// the whole of what this is for. It used to be the place: `%2` meant the
// second element of the slice and a listing printed the index it was walking,
// so forgetting a job that had ended renumbered every job after it — and
// measured against bash 5.3.15, nothing renumbers. Three background jobs, the
// first reported as done and dropped, and bash still calls the third `%3`
// while this called it `%2`; a script that then said `kill %3` was told there
// was no such job and the process it meant ran to the end of its sleep. That
// is #2295 in the bash suite's own `jobs` file, several times over.
//
// Which number that is splits the panel, and it splits it only where the
// table has a *hole* in it — see nextJobNumber.
func (r *Runner) addJob(job *Job) {
	if r.jobsInherited {
		// A subshell that starts a job of its own stops showing the ones it
		// was only looking at. Measured 2026-09-25 in zsh 5.9.2 under `-fm`
		// with two running jobs: `( jobs )` writes both rows and
		// `( /bin/sleep 3 & jobs )` writes the subshell's own row alone. So
		// the inherited table is what a subshell has *instead of* one, and
		// not a table it appends to. See Runner.jobsInherited.
		r.jobs, r.jobOrder, r.jobsInherited = nil, nil, false
	}
	if job.num == 0 {
		// A finished job nothing will report has left the table by now, in
		// the dialect where it leaves — so its number is free for this one.
		// Measured 2026-10-01: `sleep 0.1 & /bin/sleep 0.3; sleep 1 & jobs`
		// is `[1]` in zsh 5.9.2 and ksh93u+, where the lazy drop numbered
		// it 2. See Semantics.FinishedJobLeavesTheTable.
		r.dropFinishedJobsWhereAnswered()
		// And a job a `wait` reported and the table kept for a listing
		// gives its number up here, unlisted. Measured 2026-10-03 on dash
		// 0.5.12 and BusyBox v1.37.0: `/bin/sh -c 'exit 7' & p=$!; wait
		// "$p"; /bin/sh -c 'exit 4' & wait %1` answers 4, and `true &
		// sleep 0.1; false & wait %2; sleep 1 & jobs` lists the new job as
		// `[2]` and the unwaited `[1]` as Done — a finished job no `wait`
		// reached keeps its number. See Semantics.WaitLeavesTheJobForTheListing.
		for _, held := range slices.Clone(r.jobs) {
			if held.heldForTheListing {
				r.Forget(held)
			}
		}
		job.num = r.nextJobNumber()
	}
	// Where the job started, recorded here because here is where "the job
	// entered the table" happens for every route into it. See Job.Dir: the
	// one listing that names a directory names the job's and not the
	// shell's, so it cannot be read back later.
	job.Dir = r.workDir()
	if r.sem().AJobStartingUnmarksTheFinishedOnes == Yes {
		// A job that had already finished when this one started takes
		// neither marker any more. See Semantics.AJobStartingUnmarksTheFinishedOnes.
		for _, other := range r.jobs {
			if other != nil && other.Finished() {
				other.unmarked = true
			}
		}
	}
	r.jobs = append(r.jobs, job)
}

// nextJobNumber is the number the next job entering the table takes: one past
// the highest occupied slot, or the lowest slot nobody holds.
//
// The two rules give the same answer for every table with no hole in it,
// which is nearly every table there has ever been — jobs are numbered from
// one and slots are freed from the top far more often than from the middle —
// and once the table empties both begin again at 1, the highest of nothing
// being zero. So the axis is asked **at the disagreement and nowhere else**:
// a shell whose jobs are 1 and 2 is not made to answer a question about
// holes, and a preset that has not chosen can run every script that never
// makes one.
//
// Where they differ, the answer is Semantics.NextJobNumberRefillsAHole and
// bash is alone in saying no. Measured 2026-09-12 on a script, three jobs
// started and the middle one killed and reaped:
//
//	sleep 5 & sleep 5 & sleep 5 &
//	kill %2; wait %2
//	sleep 5 &
//
// bash 5.3.15 and 3.2.57 leave `%2` empty and put the new job at `%4`; dash,
// ksh93u+, zsh 5.9.2 and BusyBox ash all put it back in `%2` and have no
// `%4`. The reading is discriminating rather than inferred from a listing:
// `jobs %2` is asked *before* the new job as well, so a shell that never
// freed the slot is not counted as one that refilled it.
func (r *Runner) nextJobNumber() int {
	// Asked for every command a shell with a job in its table runs (see
	// Runner.holdACommandsJobSlot), so it allocates nothing: the table and
	// the held slots are a handful of numbers, and a membership scan over
	// them is cheaper than the map it used to build per command (#5873).
	floor := 1
	if r.ownJobsStartAtTwo {
		floor = 2
	}
	if n, ok := r.slotsHeldInOrder(floor); ok {
		return n
	}
	high := 0
	for _, j := range r.jobs {
		high = max(high, j.num)
	}
	high = max(high, r.commandSlot)
	for _, n := range r.outerSlots {
		high = max(high, n)
	}
	taken := func(n int) bool {
		if n == r.commandSlot {
			return true
		}
		for _, j := range r.jobs {
			if j.num == n {
				return true
			}
		}
		return slices.Contains(r.outerSlots, n)
	}
	// Where this table's numbers begin. One ordinarily; two in a `( … )`
	// subshell of the dialect that makes one a job of its own, which holds
	// number one itself. See Semantics.SubshellIsAJobInItsOwnTable.
	lowest := floor
	for taken(lowest) {
		lowest++
	}
	// **The hole test is relative to the floor**, and that is not a detail:
	// with the floor at two and an empty table, `high` is zero and the
	// comparison below would read "there is a hole at one" — which there is
	// not, because one is not a slot this table has. It would then put the
	// question to NextJobNumberRefillsAHole, and the answer that says *no*
	// hands back `high+1`, which is one. A first job in an empty subshell
	// would be numbered one in a shell that does not refill holes and two in
	// one that does, for a table with no hole in it either way.
	//
	// It was written that way first, and against the reference it *agreed* —
	// because the dialect this floor exists for is one that refills holes, so
	// the wrong branch returned the right number. The row that caught it was
	// a unit test with the hole axis left unanswered.
	if high < floor-1 {
		high = floor - 1
	}
	if lowest == high+1 {
		// No hole, so the two rules agree and there is nothing to ask.
		return lowest
	}
	if r.ask(r.sem().NextJobNumberRefillsAHole, "the number a job takes when the table has a hole in it") {
		return lowest
	}
	return high + 1
}

// slotsHeldInOrder answers nextJobNumber for the shape nearly every nested
// command is in: no job in the table, and the slots the enclosing commands
// hold numbered floor, floor+1, … in order, which is what they are when each
// took the lowest free number with no job in the way. Every number up to the
// last held one is then taken and none past it, so there is no hole to ask
// about and the next is one past the last. The general scan below asked
// whether each candidate was held by walking the whole stack, once per
// candidate, at every command of every nested body (#6423).
//
// False where the shape is anything else, and the scan decides.
func (r *Runner) slotsHeldInOrder(floor int) (int, bool) {
	if len(r.jobs) != 0 {
		return 0, false
	}
	n := len(r.outerSlots)
	if n == 0 {
		if r.commandSlot == 0 {
			return floor, true
		}
		return 0, false
	}
	if r.commandSlot != r.outerSlots[n-1] {
		return 0, false
	}
	for i, s := range r.outerSlots {
		if s != floor+i {
			return 0, false
		}
	}
	return floor + n, true
}

// becomeCurrentJob puts a job on top of the order the markers are read from:
// it has just entered the table, or it has just stopped.
//
// Moved rather than appended where it is already there, so that a job which
// stops a second time is newer than one that stopped after it started.
// Measured through a pseudo-terminal, 2026-09-12: two jobs stopped in turn
// and then the *first* brought forward and stopped again reads `[1]+ [2]-` in
// every shell in the panel, where the order they were started in would give
// the opposite.
//
// Jobs the table no longer holds are dropped on the way past, which is the
// only cleanup this list needs: a marker names a job a script can still
// reach, and nothing else keeps these pointers alive.
func (r *Runner) becomeCurrentJob(j *Job) {
	kept := r.jobOrder[:0]
	for _, other := range r.jobOrder {
		if other != j && slices.Contains(r.jobs, other) {
			kept = append(kept, other)
		}
	}
	for i := len(kept); i < len(r.jobOrder); i++ {
		r.jobOrder[i] = nil
	}
	r.jobOrder = append(kept, j) //nolint:gocritic // kept is r.jobOrder filtered in place
	r.marksAfterANewCurrent(j)
}

// markedJobs are the two jobs a listing marks: `+` on the one `fg` would pick
// with no operand — `%%` and `%+` — and `-` on the one that would take its
// place — `%-`.
//
// Both come off jobOrder rather than off the table, and both go through the
// same choice, which is what makes `-` "the runner-up" rather than "the one
// before it in the table".
//
// The choice itself is the axis. Measured 2026-09-12 through a pseudo-terminal
// with a scratch home directory, on a job stopped with ^Z and then a `sleep &`
// started after it:
//
//	bash 5.3.15  [1]+ Stopped   [2]-  Running
//	bash 3.2.57  [1]+ Stopped   [2]-  Running
//	dash         [1]+ Suspended [2]-  Running
//	zsh 5.9.2    [1]+ suspended [2]-  running
//	ksh93u+      [1]- Stopped   [2]+  Running
//
// So in five of the six columns a stopped job keeps the marker and a later
// background job does not take it; in one, the marker is simply on the newest
// job. `%+` and `%-` resolve to match in each — asked directly, they name the
// same two jobs the listing marks — so this is not a cosmetic column: a
// `fg %+` after a ^Z resumes a different job in the two camps.
func (r *Runner) markedJobs() (current, previous *Job) {
	current, previous = r.markedEntries()
	if current == emptyJobSlot {
		current = nil
	}
	if previous == emptyJobSlot {
		previous = nil
	}
	return current, previous
}

// markedEntries is markedJobs with a marker on a number no job holds left in,
// as emptyJobSlot, for the lookup that has to say a marker names it. See
// Semantics.ACommandHoldsAJobSlot.
func (r *Runner) markedEntries() (current, previous *Job) {
	if r.ownJobsStartAtTwo || r.marksFrozen {
		// **This is the only place a subshell's marks are decided**, and
		// deliberately so. An early return in becomeCurrentJob saying the
		// same thing was written first and was dead code — the order it
		// guarded is read by pickMarkedJob and nothing reaches that from
		// here — so it could not fail, and a mutation that deleted it killed
		// nothing. Two places implementing one rule is one place for them to
		// disagree; this branch is the rule.
		//
		// A subshell never moved the marker, so the two are the *numbers*
		// the parent's were on and each is looked up on its own. They are
		// independent here and not below: the `-` is "the runner-up" in a
		// shell that chooses, and an inherited number that names nothing
		// must not take the other one's lookup with it. Measured — a parent
		// of three jobs leaves its `+` on 3 and its `-` on 2, and the
		// subshell's job 2 reads `-` although no job 3 is there to be found.
		return r.jobByNumber(r.inheritedCurrentJob), r.jobByNumber(r.inheritedPreviousJob)
	}
	if r.marksByNumber {
		return r.jobOrEmptySlot(r.markCurrent), r.jobOrEmptySlot(r.markPrevious)
	}
	return r.orderedMarks()
}

// orderedMarks is the markers read off jobOrder, which is how they are read
// everywhere but where a command's job slot has put them on numbers.
func (r *Runner) orderedMarks() (current, previous *Job) {
	current = r.pickMarkedJob(nil)
	if current != nil {
		previous = r.pickMarkedJob(current)
	}
	return current, previous
}

// pickMarkedJob is one step of that choice, skipping a job already marked.
//
// Read rather than `ask`ed, the way the letters of `$-` are: naming the
// default job is not the place to refuse a script over a disagreement, and a
// dialect that answers nothing gets the answer five of the six columns give.
func (r *Runner) pickMarkedJob(skip *Job) *Job {
	stopped := r.sem().StoppedJobTakesTheCurrentJobMarker != No
	var newest *Job
	for i := len(r.jobOrder) - 1; i >= 0; i-- {
		j := r.jobOrder[i]
		if j == skip || !slices.Contains(r.jobs, j) || j.unmarked {
			continue
		}
		if stopped && j.Stopped {
			return j
		}
		if newest == nil {
			newest = j
		}
	}
	return newest
}

// jobByNumber is the job holding a number, or nil where nothing does.
//
// For the inherited marks of a subshell that never moved them: the number is
// a fact about the parent's table and the job it names may simply not be in
// this one, which is the ordinary case rather than an error. See
// Semantics.SubshellIsAJobInItsOwnTable.
func (r *Runner) jobByNumber(num int) *Job {
	if num == 0 {
		return nil
	}
	for _, j := range r.jobs {
		if j.num == num {
			return j
		}
	}
	return nil
}

// currentJob is the job `%%`, `%+` and a bare `fg` name, or nil where this
// shell has none.
func (r *Runner) currentJob() *Job { current, _ := r.markedJobs(); return current }

// Jobs is what this shell is keeping track of, oldest first.
//
// For the shell around it: a `jobs` builtin has to list them and `fg` has to
// find one by number, and the bookkeeping is this package's.
//
// A copy of the header rather than the table itself, and that is the whole of
// what it buys: reporting a finished job compacts the table in place and
// clears the slots past the survivors, so that a job nobody lists is not held
// alive by an array nobody reads. A caller still holding the header it was
// handed before that compaction would be holding those cleared slots, and
// `Wait` on a nil job is a segmentation fault rather than an error. It took
// only a prompt drawn between taking the slice and walking it.
//
// The Job pointers are shared on purpose. A caller that took a job while it
// was running can still wait for it after the table has forgotten it, which is
// the question a caller holding a job is asking.
func (r *Runner) Jobs() []*Job { return slices.Clone(r.jobs) }

// reap is Forget for a job a `wait` has just reported the status of: the job
// leaves the table, and is kept where a later `wait` naming the same id can
// still find it.
//
// **The leaving is the point, and it is unanimous.** `%1` is a slot in the
// table the shell holds *now*, not the first job it ever started, and a job
// that has been waited out is not in it. Measured 2026-09-13 across the seven
// columns — bash 5.3.15, that bash invoked as `sh`, bash 3.2.57, zsh 5.9.2,
// ksh93u+ 2012-08-01, dash and BusyBox ash 1.37.0 — on
//
//	/bin/sh -c 'exit 7' & p=$!
//	wait "$p"
//	/bin/sh -c 'exit 4' &
//	wait %1
//
// every one of them answers 4, and every one of them answers `wait %2` with
// its no-such-job status: the new job took the number the reaped one had. This
// shell answered 7 and numbered the new job `%2`, because waiting by process
// id left the finished job sitting in the table forever (#2651). Waiting by
// `%` spec already dropped it, which is why the same script written `wait %1`
// throughout was right and the ordinary one was wrong.
//
// **The keeping is a second question with a second answer.** A job reaped by
// name is still waitable by id in six of those seven columns — measured on
// `/bin/sh -c 'exit 7' & p=$!; wait %1; wait "$p"`, which answers 7 everywhere
// but ksh93u+, where it is 127. See Semantics.WaitRemembersAReapedJob, and the
// narrower reading two columns hold that is not modeled here.
func (r *Runner) reap(j *Job) {
	// Collected whatever the table does with it next: see Job.goneToKill.
	j.collected = true
	if r.finishedJobsAwaitAJobBuiltin() {
		// Left for the report that is still to come, which is what lets it
		// go. See finishedJobsAwaitAJobBuiltin.
		return
	}
	if !r.JobControl && r.sem().WaitLeavesTheJobForTheListing == Yes {
		// Left where it is for the next listing, which is what reports it
		// in this dialect: see Semantics.WaitLeavesTheJobForTheListing.
		j.heldForTheListing = true
		return
	}
	r.Forget(j)
	if r.sem().AReapLeavesFinishedJobsUnmarked == Yes {
		// The finished jobs left standing are no longer candidates for the
		// markers. See Semantics.AReapLeavesFinishedJobsUnmarked.
		for _, other := range r.jobs {
			if other != nil && other.Finished() {
				other.unmarked = true
			}
		}
	}
	if j == r.answeringDropped {
		// A job the table had dropped, answering the one `wait` by id it
		// gets: it is reported now and remembered nowhere. Measured
		// 2026-10-01, a second `wait $p` is 127 in zsh 5.9.2 and in ksh93u+,
		// though zsh remembers a job `wait %1` reported. See Runner.dropped.
		r.answeringDropped = nil
		return
	}
	if slices.Contains(r.reaped, j) {
		// Already remembered: a second `wait` for the same id reaches this
		// through the memory itself, and a job listed twice would only push
		// an older one out sooner.
		return
	}
	// Ahead of the older ones, so that the bound below drops the oldest.
	r.reaped = append(r.reaped, j)
	if extra := len(r.reaped) - reapedJobsKept; extra > 0 {
		// Cleared as they go, so that a job nobody can name again is not held
		// alive by the slice that has already let go of it.
		for i := range r.reaped[:extra] {
			r.reaped[i] = nil
		}
		r.reaped = append(r.reaped[:0], r.reaped[extra:]...)
	}
}

// dropFinishedJobs takes out of the table every finished job that nothing is
// going to report, in the dialect where such a job does not stay. See
// Semantics.FinishedJobLeavesTheTable.
//
// Called where a job spec is resolved, and never from the goroutine a job
// ends on, which may not touch the table. Reading it lazily is the same
// answer: what the job left behind is only observable through such a read.
// A listing needs no call — whether it shows a finished job is
// JobsListFinishedJobs, which the same dialect already answers No — and
// zsh's `$jobstates` skips finished jobs for the same reason.
//
// The question is asked only where a finished job is there to ask about, so a
// table of running jobs, or none, consults nothing. "Finished" means noticed
// as finished — see noticeFinishedJobs. Each job goes the way a
// waited-for one does, so its process id still answers `wait`.
func (r *Runner) dropFinishedJobs() {
	if r.monitor && !r.reportsFinishedJobsToNobody() {
		// A notice before the next prompt, or a listing, reports it, and
		// that is when every column lets it go. The option and not the
		// terminal: measured 2026-10-01, ksh93u+ `-c 'set -m; (exit 3) &
		// /bin/sleep .3; wait %1'` is 3 with no terminal anywhere, and the
		// same line with a `jobs` before the `wait` lists `Done(3)` and then
		// misses.
		return
	}
	var finished []*Job
	for _, j := range r.jobs {
		if r.noticedJobs[j] {
			finished = append(finished, j)
		}
	}
	if len(finished) == 0 {
		return
	}
	if !r.ask(r.sem().FinishedJobLeavesTheTable, "a finished background job that nothing has reported") {
		return
	}
	r.dropJobs(finished)
}

// dropFinishedJobsWhereAnswered is dropFinishedJobs for the reads that follow
// from the answer rather than decide it — a listing, and a `wait` by process
// id. A vector that has not answered keeps the job, and the question those
// reads put is asked by their own axes: whether a listing shows a finished
// job is JobsListFinishedJobs, and what an id answers is the job's status
// either way the first time.
func (r *Runner) dropFinishedJobsWhereAnswered() {
	if (r.monitor && !r.reportsFinishedJobsToNobody()) || r.sem().FinishedJobLeavesTheTable != Yes {
		return
	}
	var finished []*Job
	for _, j := range r.jobs {
		if r.noticedJobs[j] {
			finished = append(finished, j)
		}
	}
	r.dropJobs(finished)
}

// reportsFinishedJobsToNobody is the monitor's half of "nothing is going to
// report it": the monitor is on and a finished job is reported the moment it
// ends — Semantics.FinishedJobNoticeArrivesAtOnce, zsh's NOTIFY — but there is
// no prompt to report it to, so the report has already happened, unheard, and
// the job goes the way it goes with the monitor off.
//
// Measured 2026-10-05 on zsh 5.9.2 through a pseudo-terminal, `zsh -c` with
// NOTIFY at its default (#6033):
//
//	set -m; sleep 0.1 & /bin/sleep 0.5; fg         fg: no current job, 1
//	set -m; sleep 0.1 & /bin/sleep 0.5; fg %1      fg: %1: no such job, 127
//	set -m; sleep 0.1 & /bin/sleep 0.5; wait %1    wait: %1: no such job, 127
//	set -m; sleep 0.1 & /bin/sleep 0.5; sleep 2 & jobs   [1], the number free
//
// with nothing written about the job's end, where this shell said `job has
// terminated` from a table still holding it. `setopt nonotify` is the
// control, and it is the other reading: the job stays until something
// reports it, and `jobs` then lists `done` before it goes.
//
// A prompt is not this, because the notice is written there. And it is not a
// question of its own: the one dialect whose NOTIFY is a switch is the one
// that answers FinishedJobLeavesTheTable yes, and the others hold the notify
// axis at no — bash 5.3's `set -b` is recorded and not modeled, and measured
// it keeps the job (`fg: job has terminated`) exactly as its answer to that
// axis says.
func (r *Runner) reportsFinishedJobsToNobody() bool {
	return !r.JobControl && r.sem().FinishedJobNoticeArrivesAtOnce == Yes
}

// dropJobs takes jobs out of the table into the memory of dropped ones.
func (r *Runner) dropJobs(finished []*Job) {
	for _, j := range finished {
		r.forget(j, true)
		r.dropped = appendBounded(r.dropped, j)
	}
}

// forgetAListedJob takes a finished job a `jobs` listing has just reported out
// of the table, into the memory of listed ones. See
// Semantics.WaitRemembersAListedJob.
func (r *Runner) forgetAListedJob(j *Job) {
	r.Forget(j)
	r.listed = appendBounded(r.listed, j)
}

// appendBounded appends a job to one of the out-of-table memories, keeping
// the newest reapedJobsKept and clearing the slots it lets go of.
func appendBounded(list []*Job, j *Job) []*Job {
	list = append(list, j)
	if extra := len(list) - reapedJobsKept; extra > 0 {
		for i := range list[:extra] {
			list[i] = nil
		}
		list = append(list[:0], list[extra:]...)
	}
	return list
}

// noticeFinishedJobs marks every job that has finished by now as one the shell
// knows has finished, for dropFinishedJobs.
//
// Called where the shell has just waited for a child in the foreground — the
// sites that call childWaitedFor, each on the goroutine that owns the runner,
// and once after a pipeline rather than per element — which is when the
// reference learns of a background job's end: measured
// 2026-10-01 on zsh 5.9.2, `(exit 5) & :; wait %%` and `(exit 5) & x=1; wait
// %%` are 5, four runs in four, while the same line with `/usr/bin/true`,
// `sleep 0.2` or `$(echo)` in the middle is `no current job`. A job that has
// ended is only *known* to have ended once the shell has reaped a child, and
// a run of builtins reaps nothing.
//
// That is a model of a race, made deterministic: in the reference a long
// enough run of builtins can be interrupted by the child's signal, and here it
// never is. Choosing the reap as the moment is what keeps `cmd & wait %%` —
// a job still running as far as the reference knows — from depending on how
// fast a goroutine ends.
//
// Per runner, because every shell notices for itself: a subshell is a process
// of its own in the reference, with the table it inherited, and it learns of
// a job's end when *it* reaps a child — measured, `{ (exit 7) & /usr/bin/true;
// wait %%; }` run as a `&` job is `no current job` there too. The set is
// replaced rather than written, so a clone that copied the parent's set — or a
// parent whose set a clone copied — never sees the other's notices, and the
// Job, which several goroutines can reach, is never written at all.
func (r *Runner) noticeFinishedJobs() {
	var ended []*Job
	for _, j := range r.jobs {
		r.awaitAReapedProgramsJob(j)
		if j.fgPipeline {
			// Not a job the shell drops when it notices: a listing forgets
			// it once it has shown it ended. See Runner.pipelineJob.
			continue
		}
		if j.Finished() && !r.noticedJobs[j] {
			ended = append(ended, j)
		}
	}
	if len(ended) == 0 {
		return
	}
	noticed := make(map[*Job]bool, len(r.noticedJobs)+len(ended))
	for j := range r.noticedJobs {
		if slices.Contains(r.jobs, j) {
			noticed[j] = true
		}
	}
	unheard := r.monitor && r.reportsFinishedJobsToNobody()
	for _, j := range ended {
		noticed[j] = true
		// Decided now, under the option as it stands when the job is
		// noticed: turning NOTIFY on afterwards reports nothing that was
		// already left unreported (#6125).
		j.reportedToNobody = unheard
		if r.commandSlot != 0 {
			j.noticedInCommand = r.commandSerial
		}
	}
	r.noticedJobs = noticed
}

// reapedJobsKept bounds that memory.
//
// bash does not appear to bound it at all: measured 2026-09-13, `wait "$first"`
// still answers 7 after five thousand further jobs have been started and
// reaped. A bound is taken here anyway, because a session that starts a job a
// second would otherwise grow a list for as long as it runs, and a script that
// waits on an id it reaped a thousand jobs ago is past anything the panel was
// measured doing. dash and BusyBox ash need none of it: their memory is the
// table entry itself, which the next job's number evicts.
const reapedJobsKept = 1024

// waitableByIdent is the jobs a `wait` naming a process id may report: the
// ones the table holds under that number, and the reaped one where the dialect
// still remembers it.
//
// Several rather than one, because a number can name more than one job here
// and used to name many: every job with no process of its own answered to 0,
// so `wait 0` reached all of them at once and reported whichever came last.
// Job.Ident is what closed that, and the shape stays because a caller must not
// have to know it did.
func (r *Runner) waitableByIdent(pid int) []*Job {
	// What the table has let go of is let go of before an id is looked up
	// too, since a `wait` by id is as much a read of the table as a `%` spec
	// is: the first one answers a dropped job and the second finds nothing.
	// See Runner.dropped.
	r.dropFinishedJobsWhereAnswered()
	var jobs []*Job
	// Not the table, where it is the parent's: measured, `p=$!` outside and
	// `( wait "$p" )` inside a `-fm` zsh answers `wait: pid N is not a child
	// of this shell` at 127, which is what a number naming nothing has always
	// answered here. See Runner.jobsInherited.
	if !r.jobsInherited {
		for _, j := range r.jobs {
			if j.Ident() == pid {
				jobs = append(jobs, j)
			}
		}
	}
	if len(jobs) > 0 {
		return jobs
	}
	// A process substitution's body, where `$!` named one. Only by number,
	// which is the only way a script can reach it. See
	// Semantics.ProcessSubstitutionIsTheLastBackgroundJob.
	for _, j := range r.procSubJobs {
		if j.Ident() == pid {
			jobs = append(jobs, j)
		}
	}
	if len(jobs) > 0 {
		return jobs
	}
	// A job the table dropped unreported answers its first `wait` by id
	// unasked, and is reported from then on. See Runner.dropped.
	for i, j := range r.dropped {
		if j.Ident() == pid {
			r.dropped = slices.Delete(r.dropped, i, i+1)
			r.answeringDropped = j
			return []*Job{j}
		}
	}
	// A job a listing reported, asked at the disagreement in the same way. It
	// leaves this memory for the one a reap fills, so a second `wait` is the
	// reaped memory's question. See Semantics.WaitRemembersAListedJob.
	for i, j := range r.listed {
		if j.Ident() != pid {
			continue
		}
		if !r.ask(r.sem().WaitRemembersAListedJob, "`wait` on the id of a job a `jobs` listing reported") {
			return nil
		}
		r.listed = slices.Delete(r.listed, i, i+1)
		return []*Job{j}
	}
	// The memory, and the axis asked *at the disagreement and nowhere else*:
	// only a number this shell has actually reaped a job under is a number
	// the columns answer differently, so a `wait` for a process that was
	// never this shell's is the same complaint it always was rather than a
	// refusal over a question the script never reached.
	var kept []*Job
	for _, j := range r.reaped {
		if j.Ident() == pid {
			kept = append(kept, j)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	if !r.ask(r.sem().WaitRemembersAReapedJob, "`wait` on the id of a job it has already reported") {
		return nil
	}
	return kept
}

// jobByIdent is the job a plain number names, where that number is one this
// shell invented for a job with no process of its own.
//
// Only an invented one. A real process id is not looked up here at all: it may
// be this shell's child and it may be anything else on the machine, and a
// `kill` aimed at it is aimed at the process whatever this shell thinks of it.
// The invented numbers are out above every id a kernel can issue precisely so
// that this test is a test and not a guess — see jobident.go.
//
// The table only. A job that has been reaped has no processes left to signal,
// so finding it would change nothing about what `kill` does.
func (r *Runner) jobByIdent(n int) *Job {
	if n < inventedJobIdentBase {
		return nil
	}
	for _, j := range r.jobs {
		if j.Ident() == n {
			if j.goneToKill() {
				// Handed to the kernel, which finds nothing out above
				// every id it can issue and says so in the dialect's
				// words — the answer a reaped pid gets (#7814).
				return nil
			}
			return j
		}
	}
	// Not in this shell's table, which a background body's never is: the
	// number still reaches the job, as a process id would. See
	// inventedJobRegistry.
	return r.reachInventedJob(n)
}

// jobOutlivingItsFirstProcess is the running job whose `$!` is pid where that
// process has already been waited for: a body that went on past its first
// program, which is what a real shell's fork is.
//
// Measured 2026-10-02 on zsh 5.9.2, `/usr/bin/true && /bin/sleep 1 &
// /bin/sleep 0.2; kill -TERM $!; wait $!; print $?` prints 143: the number
// names the list, and the `sleep` still running in it is what the signal
// reaches. Here it named the `true`, which was gone, so `kill` said `no such
// process` and the wait reported 0. A pid the job is still running is left to
// the kernel, which is the answer for it in every column.
func (r *Runner) jobOutlivingItsFirstProcess(pid int) *Job {
	for _, j := range r.jobs {
		if j.PID != pid || j.Finished() {
			continue
		}
		j.procsMu.Lock()
		gone := j.firstGone
		j.procsMu.Unlock()
		if gone {
			return j
		}
	}
	return nil
}

// Forget drops a job the shell has finished with — one that has been resumed
// into the foreground and ended, or reported as done.
func (r *Runner) Forget(j *Job) { r.forget(j, false) }

// forget is Forget, told whether the job is a finished one being dropped
// lazily. Such a job left the table, in the shell being modeled, when it was
// noticed — so a marker it held falls to the running command's slot only if
// that same command is still the one running. `sleep 0.2 & sleep 0.5; wait %%`
// is `no current job` in zsh 5.9.2: the job went during `sleep 0.5`, whose slot
// went with it. See Semantics.ACommandHoldsAJobSlot.
func (r *Runner) forget(j *Job, dropped bool) {
	// The command holding a slot when this job left: the one running now,
	// or — for a job dropped lazily — the one it was noticed under, if that
	// is still the one running.
	withSlot := r.commandSlot != 0 && (!dropped || j.noticedInCommand == r.commandSerial)
	if withSlot || r.marksByNumber {
		r.engageMarksByNumber(withSlot)
		defer r.marksAfterLeaving(j.num, withSlot)
	}
	for i, other := range r.jobs {
		if other == j {
			r.jobs = append(r.jobs[:i], r.jobs[i+1:]...)
			break
		}
	}
	for i, other := range r.jobOrder {
		if other == j {
			r.jobOrder = append(r.jobOrder[:i], r.jobOrder[i+1:]...)
			break
		}
	}
}

// jobProcess is one of the processes a job is made of: what to signal, and
// whether the number names a process group or a single process.
type jobProcess struct {
	pid      int
	ownGroup bool
}

// took records a process this job is now made of.
//
// A job is not one process. A backgrounded pipeline is several, and `%1` names
// all of them — measured against bash 5.3.15, `sleep 6 | cat & kill %1` ends
// both halves whether the monitor is on or off. Only [Job.PID] is one number,
// because `$!` is one number; what `kill %1` has to reach is this list.
//
// Appended in start order and pruned as each process is waited for, so a
// background loop that starts a thousand commands holds one entry rather than
// a thousand. The pruning is why the readers below fall back to [Job.PID]: a
// job between two commands is made of nothing at that instant, and a `kill`
// that arrived then used to reach the pid the job settled with, so it still
// does.
func (j *Job) took(pid int, ownGroup bool) {
	j.procsMu.Lock()
	defer j.procsMu.Unlock()
	j.procs = append(j.procs, jobProcess{pid: pid, ownGroup: ownGroup})
}

// released drops a process this job was made of, once it has been waited for.
func (j *Job) released(pid int) {
	j.procsMu.Lock()
	defer j.procsMu.Unlock()
	j.procs = slices.DeleteFunc(j.procs, func(p jobProcess) bool { return p.pid == pid })
	// The process `$!` names has been waited for while the job may run on.
	// See Runner.jobOutlivingItsFirstProcess.
	//
	// PID is read only once the settle is seen to have happened: another
	// element of the same pipeline may be settling it at this moment, and
	// the close of ready is what orders that write before this read (#5424).
	// Not settled yet means not this process, since a process is settled
	// before it is waited for.
	select {
	case <-j.ready:
		if pid == j.PID {
			j.firstGone = true
		}
	default:
	}
}

// processes is what signaling this job has to reach, newest last.
//
// The settled pid where the list is empty, which is the pre-pipeline answer
// and stays the answer for a job that has no live process of its own just now.
// Empty means there is nothing to signal at all, and the callers word that as
// the job they cannot find.
func (j *Job) processes() []jobProcess {
	j.procsMu.Lock()
	live := slices.Clone(j.procs)
	j.procsMu.Unlock()
	if len(live) > 0 {
		return live
	}
	// Outside the lock, because this is a wait and the goroutine it is
	// waiting for takes that lock on its way past.
	<-j.ready
	if j.PID == 0 {
		return nil
	}
	return []jobProcess{{pid: j.PID, ownGroup: j.ownGroup}}
}

// tookJobProcess records a process this shell has just started against the
// background job it is part of, and does nothing where it is part of none.
//
// The job rather than the runner, because the two are not the same set: the
// runner that *names* a backgrounded pipeline is its last element, and the
// `sleep` in `sleep 6 | cat &` is a process of the job all the same. It was
// not recorded anywhere before, so `kill %1` reached the `cat` and left the
// `sleep` to run out its six seconds — which is the whole of #2295, multiplied
// by every such pipeline in a suite file.
func (r *Runner) tookJobProcess(pid int, ownGroup bool) {
	if r.inJob != nil {
		r.inJob.took(pid, ownGroup)
		if r.jobElem != 0 {
			// And the element of a listed pipeline it belongs to. See
			// jobelements.go.
			r.inJob.elementStarted(r.jobElem-1, pid)
		}
	}
	// And the pipeline element it belongs to, whose process id a listing of
	// the job writes. See killedpipeline.go.
	r.noteElementProcess(pid)
	// A piece of the job with a process of its own has started, whatever else
	// it goes on to do.
	r.part.started()
}

// releasedJobProcess is tookJobProcess undone, once the process has been
// waited for. See Job.took for why the list is pruned rather than kept.
func (r *Runner) releasedJobProcess(pid int) {
	if r.inJob != nil {
		r.inJob.released(pid)
	}
}

// startAndWait is exec.Cmd.Run with the pid recorded against the job in
// between, which is the one thing Run leaves no room for.
func (r *Runner) startAndWait(cmd *exec.Cmd, ownGroup bool) error {
	if err := r.startMasked(cmd); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	r.tookJobProcess(pid, ownGroup)
	defer r.releasedJobProcess(pid)
	err := cmd.Wait()
	// A child of this shell has been reaped, which is the whole of what the
	// `CHLD` condition counts. See Runner.childReaped.
	r.childWaitedFor()
	// And a finished background job is learned of here. See
	// Runner.noticeFinishedJobs.
	r.noticeFinishedJobs()
	return err
}

// stopNoticeWindow bounds the wait below.
//
// Generous against the thing it is waiting for and short against the thing it
// is protecting from. What it waits for is a goroutine already woken by the
// kernel getting a turn, which is microseconds even on a loaded machine; what
// it protects from is a process that *ignores* the stopping signal, where the
// note is never coming and this is what the shell pays on its way out. SIGSTOP
// cannot be ignored, so that case needs a SIGTSTP aimed at a program that has
// taken the signal for itself.
const stopNoticeWindow = time.Second

// awaitExpectedStops waits for a stop this shell asked for and has not been
// told about, so that the way out of a script sees the same state the kernel
// does.
//
// The window this closes is the end of a script and nothing else. A session
// sweeps the notes between one command and the next, so by the time a prompt
// asks, a stop from any earlier command has long since landed; a script's last
// command is followed by no command at all, and `sleep 30 & kill -STOP %1`
// reached the exit with the job still reading as running — the wrong sentence
// of the two, and then a hangup the reference does not send (#4558).
//
// **Waiting is the only instrument available here.** The obvious fix is to ask
// the kernel, which is what the reference does — it calls `waitpid` itself as
// it leaves — and this shell may not: a `&` job already has a goroutine
// blocked on its process, and two reapers on one child is exactly the race
// Job.polled exists to prevent. So the shell waits for the reaper it already
// has rather than becoming a second one.
//
// Only where a stop was asked for, which is what keeps this off every other
// exit: a script that stopped nothing has no job with the flag and does not
// reach the select at all. One timer for the whole sweep rather than one per
// job, so the bound is on the exit and not on the table's length.
//
// The monitor is the other gate, and it is the pair Runner.stoppedJobEndsAWait
// reads for the same reason: with it off, the goroutine waiting on the job is
// in a plain wait that cannot see a stop, so the note is never coming and
// waiting for it would be waiting for nothing.
func (r *Runner) awaitExpectedStops() {
	if !r.monitor {
		return
	}
	var timeout <-chan time.Time
	for _, j := range r.jobs {
		if j == nil || j.PID == 0 || !j.stopExpected || j.noticedStop || j.Finished() {
			continue
		}
		if timeout == nil {
			t := time.NewTimer(stopNoticeWindow)
			defer t.Stop() //nolint:gocritic // once per call: the branch sets timeout
			timeout = t.C
		}
		select {
		case <-j.stopNote:
		case <-j.done:
			// Ended rather than stopped, which is an answer and not a
			// timeout: there is nothing left to be told about this job.
		case <-timeout:
			// The bound is on the whole sweep, so a job that used it up
			// leaves nothing for the ones behind it either.
			return
		}
	}
}

// expectingAStop records that a `kill` has just asked a job to stop.
//
// By the job where the operand named one — a `%` spec, or the identity this
// shell invents for a job with no process — and by the process id otherwise,
// because `kill -STOP "$!"` is the same request spelled with a number and the
// window it opens is the same window.
func (r *Runner) expectingAStop(named *Job, aims []jobProcess) {
	if named != nil {
		named.stopExpected = true
		return
	}
	for _, aim := range aims {
		for _, j := range r.jobs {
			if j != nil && j.PID != 0 && j.PID == aim.pid {
				j.stopExpected = true
			}
		}
	}
}

// jobCommandText is what a `jobs` listing will write for a `&` statement: the
// text as typed, or the statement reprinted where the dialect reprints it. See
// Semantics.JobCommandIsReprinted.
//
// Read rather than asked, because starting a job is not the place to refuse a
// script over how it would be listed — the reason the text is kept at all is
// recorded beside the field it fills.
func (r *Runner) jobCommandText(st *syntax.Stmt) string {
	if r.sem().JobCommandIsReprinted != Yes || st.Expr == nil {
		return st.Text
	}
	e := st.Expr
	if p, ok := e.(*syntax.Pipeline); ok && p.Negated {
		// The bang is the statement's status and not the job's command:
		// `! /bin/sleep 1 &` lists as `/bin/sleep 1 &`.
		cp := *p
		cp.Negated = false
		e = &cp
	}
	if r.sem().JobCommandIsOneLineOfTheBodyLayout == Yes {
		return r.jobCommandOnOneLine(st, e)
	}
	// The arrangement a script is written back in, whose statements share a
	// line outside a declaration — `{ /bin/sleep 1; }` and `( a; b )` on one
	// line, `if` and `for` across several — which is what a job is listed
	// in. The file-level fields of it reach nothing here, a statement not
	// being a file.
	return syntax.PrintExprWith(e, r.scriptListingLayout)
}

// jobCommandOnOneLine is the job's command in the arrangement the shell
// writes a function body in, with its lines run together: a line break
// becomes `; `, except after the words that open something — a `case`
// header's `in`, a `{` and a `(` — and after an arm's `;;`, where it is a
// blank, and the indentation goes. A function definition is its header and
// `{ ... }`.
//
// Measured 2026-10-01 and 2026-10-02 on zsh 5.9.2, `CMD &` and then `jobs`
// (#5342):
//
//	typed                                  listed
//	x=1   /bin/sleep  1                    x=1 /bin/sleep 1
//	(/bin/sleep 1;:)                       ( /bin/sleep 1; :; )
//	if :; then /bin/sleep 1; else :; fi    if :; then; /bin/sleep 1; else; :; fi
//	for i in a; do /bin/sleep 1; done      for i in a; do; /bin/sleep 1; done
//	case x in x) a;; y|z) b; c;; esac      case x in (x) a ;; (y | z) b; c ;; esac
//	/bin/sleep 1 >/dev/null 2>&1           /bin/sleep 1 > /dev/null 2>&1
//	f() { :; }                             f () { ... }
//	{ /bin/sleep 1 } always { : }          {; /bin/sleep 1; } always {; :; }
//
// A pipeline of several programs and an `&&` list are left as they were
// typed: zsh lists the first a line per element and the second as the
// element running, which are #5322's and not this arrangement's.
func (r *Runner) jobCommandOnOneLine(st *syntax.Stmt, e syntax.Expr) string {
	switch x := e.(type) {
	case *syntax.BinaryExpr:
		return st.Text
	case *syntax.Pipeline:
		if len(x.Cmds) != 1 {
			return st.Text
		}
		if f, ok := x.Cmds[0].(*syntax.FuncDecl); ok {
			header := syntax.PrintExprWith(&syntax.Pipeline{Cmds: []syntax.Command{f}}, r.functionLayout)
			if at := strings.IndexByte(header, '{'); at > 0 {
				return header[:at] + "{ ... }"
			}
		}
	}
	// A brace is followed by a blank, except in an `always` block, whose two
	// braces are followed by `; ` like any other line: `{ /bin/sleep 1 }
	// always { : }` lists as `{; /bin/sleep 1; } always {; :; }`.
	braceBlank := true
	if p, ok := e.(*syntax.Pipeline); ok && len(p.Cmds) == 1 {
		if _, try := p.Cmds[0].(*syntax.TryClause); try {
			braceBlank = false
		}
	}
	text := syntax.PrintExprWith(e, r.functionLayout)
	lines := strings.Split(text, "\n")
	var b strings.Builder
	for i, line := range lines {
		line = strings.TrimLeft(line, "\t")
		if i > 0 {
			prev := strings.TrimLeft(lines[i-1], "\t")
			if strings.HasSuffix(prev, " in") || (braceBlank && strings.HasSuffix(prev, "{")) ||
				prev == "(" || strings.HasSuffix(prev, ";;") {
				b.WriteByte(' ')
			} else {
				b.WriteString("; ")
			}
		}
		b.WriteString(line)
	}
	return b.String()
}

// awaitAReapedProgramsJob waits for a job whose one program has been reaped to
// finish, which it is about to: its goroutine has nothing left to do but
// return. A real shell learns of a child's end by a signal that arrives before
// it next reads its table, so a script that has watched the process go — the
// pid no longer answering `kill -0` — finds the job ended. Here the reaping
// and the job's own record were two steps on another goroutine, and a script
// fast enough to look between them found the job still running (#5611,
// #5602).
//
// Never the job this runner is itself running, which would be waiting on its
// own return. No route reaches that today — a one-program body reads no table
// after its program — so no test can fail without the guard; it stays because
// the failure it prevents would be a shell that never returns.
func (r *Runner) awaitAReapedProgramsJob(j *Job) {
	if j == r.inJob || !j.oneProgram || j.Finished() {
		return
	}
	select {
	case <-j.programReaped:
		<-j.done
		return
	default:
	}
	// The kernel reaps before the goroutine can say so, and `kill -0`
	// answers from the kernel. So a script can see the pid gone before
	// programReaped is closed, and the signal alone left it a window to find
	// the job still running (#5651). The body's own program gone means our
	// waiter has reaped it, because only the parent reaps, and the job is as
	// over as the signal would say. A reused pid answers as alive, which
	// leaves the job to the signal, as before.
	//
	// And one step earlier still: the program has exited and nobody has
	// reaped it yet, because the goroutine whose wait it is has not been
	// scheduled. A real shell's SIGCHLD reaches it then, and a `wait` that
	// returns reaps every child that has ended — so zsh's `sleep 0 & sleep 0
	// & wait $!; wait %%` finds job 1 gone. A zombie answers `kill -0`, so
	// the check above cannot see it, and on a loaded Linux runner `wait %%`
	// found job 1 still running (#5854). Only the reaping is left, and that
	// is our own goroutine's to do.
	if pid := int(j.bodysProgram.Load()); pid > 0 && (childIsGone(pid) || childHasExited(pid)) {
		<-j.done
	}
}

// bodyIsOneSimpleCommand reports whether a backgrounded statement is one simple
// command naming a program — not a pipeline of several, not negated, not a
// list, not a compound — so that the program ending is the job ending.
func bodyIsOneSimpleCommand(st *syntax.Stmt) bool {
	p, ok := st.Expr.(*syntax.Pipeline)
	if !ok || p.Negated || len(p.Cmds) != 1 {
		return false
	}
	c, ok := p.Cmds[0].(*syntax.SimpleCmd)
	return ok && len(c.Args) > 0
}

// afterAJobsProgramIsReaped is nil outside a test. A test sets it to hold the
// job's goroutine open between the reaping and the job's own record, which is
// the window #5611 lived in, so the window can be made as wide as a test needs
// rather than waited for.
var afterAJobsProgramIsReaped atomic.Pointer[func()]

// beforeAJobsProgramIsWaitedFor is the same kind of hook for the window before
// the goroutine waits at all. The program has exited and is a zombie nobody
// has reaped, so `kill -0` still answers and neither signal has come (#5854).
var beforeAJobsProgramIsWaitedFor atomic.Pointer[func()]

// holdIfHooked runs a window hook, on a job's goroutine only. The hooks are
// atomic because a job one test leaves running reaches its wait whenever it
// gets there, which can be while the next test is setting a hook — a race
// `go test -race -count=N` reports.
func (r *Runner) holdIfHooked(hook *atomic.Pointer[func()]) {
	if hold := hook.Load(); hold != nil && r.inJob != nil {
		(*hold)()
	}
}

// beforeAJobsProgramIsSaidReaped is the same kind of hook for the window
// before programReaped is closed. The kernel has reaped the program and the
// goroutine has not said so yet, so the pid is gone while the signal is
// still to come (#5651).
var beforeAJobsProgramIsSaidReaped atomic.Pointer[func()]

// programOfAJobStarted records the pid of the program a one-program job's
// body runs, at the body's own depth, so that a program a function in the
// body starts is never taken for it. See awaitAReapedProgramsJob.
func (r *Runner) programOfAJobStarted(pid int) {
	j := r.inJob
	if j == nil || !j.oneProgram || r.depth != j.depthAtStart {
		return
	}
	j.bodysProgram.Store(int64(pid))
}

// programOfAJobReaped says a program this runner started has been reaped,
// which for the program that was the whole of a background job means the job
// is over bar its goroutine returning. Said where the reaping is, so that the
// shell can learn of it as a real shell learns of a child's end — before it
// next reads its table. See awaitAReapedProgramsJob.
func (r *Runner) programOfAJobReaped() {
	j := r.inJob
	if j == nil || !j.oneProgram || r.depth != j.depthAtStart {
		return
	}
	j.reapedOnce.Do(func() { close(j.programReaped) })
}

// holdTheUnsaidWindowOpen is beforeAJobsProgramIsSaidReaped's door, kept apart
// from the signal above so that a test removing the signal still has its window
// opened, and opened only on a job's goroutine — held anywhere else it would
// give the job the time to finish and close the window it is meant to open.
func (r *Runner) holdTheUnsaidWindowOpen() {
	r.holdIfHooked(&beforeAJobsProgramIsSaidReaped)
}

// holdTheUnreapedWindowOpen is the same door for beforeAJobsProgramIsWaitedFor.
func (r *Runner) holdTheUnreapedWindowOpen() {
	r.holdIfHooked(&beforeAJobsProgramIsWaitedFor)
}

// holdTheReapedWindowOpen is the same door for afterAJobsProgramIsReaped.
func (r *Runner) holdTheReapedWindowOpen() {
	r.holdIfHooked(&afterAJobsProgramIsReaped)
}

// announceSignalDeathsAtAForegroundReap says, for each background job a
// signal has ended, what a foreground command that signal killed would earn,
// and takes it out of the table, in the dialect whose foreground reap does
// so under the monitor. Measured 2026-10-03 on ksh93u+ 2012-08-01, `set -m;
// /bin/sleep 5 & kill -9 %1; /bin/sleep 0.3; jobs`: `ksh: N: Killed` and an
// empty listing, and a `wait %1` after it finds nothing; an INT says
// nothing, a job that exited by itself stays to be listed `Done`, and a
// builtin in the foreground reaps nothing. See
// Semantics.ForegroundReapAnnouncesASignalDeath (#5701).
func (r *Runner) announceSignalDeathsAtAForegroundReap() {
	if !r.monitor || r.sem().ForegroundReapAnnouncesASignalDeath != Yes {
		return
	}
	for _, j := range slices.Clone(r.jobs) {
		if j == nil || !j.Finished() || j.EndSig == 0 || j.fgPipeline {
			continue
		}
		// The sentence a foreground command a signal killed earns, which is
		// what the column writes here: `ksh: N: Killed` from `-c`, `s.sh:
		// line 1: N: Killed` from a script file, measured.
		r.noticeWaitedSignalIn(j, j.Status, "")
		r.Forget(j)
	}
}
