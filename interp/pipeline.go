// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"cmp"
	"context"
	"io"
	"os"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/blairham/sh/syntax"
)

// lockedWriter serializes writes to a stream the shell was handed.
//
// A real shell hands each element a file descriptor and the kernel serializes
// them. An io.Writer supplied by a caller carries no such guarantee — a
// bytes.Buffer shared by two elements is a data race, which the race detector
// found here rather than in anything exotic. The shell creates the
// concurrency, so the shell owns the synchronization; requiring callers to
// pass thread-safe writers would be a surprising thing to demand of an
// interface that says io.Writer.
//
// The lock is a pointer to one held by the shell, and not a field of its own.
// Three things write concurrently to these streams — a pipeline's elements, a
// background job, a process substitution — and a lock per writer would give
// each of them a *different* lock over the *same* io.Writer, which excludes
// nothing. The lock has to belong to the stream.
//
// And to *both* output streams together, which is the same argument carried
// one step further. `Stdout` and `Stderr` are two fields and need not be two
// writers: an embedder that wants what `2>&1` gives hands the same buffer to
// both, and a lock per field is then two locks over one writer — the very
// thing the paragraph above rules out, arrived at from the other side. The
// shell cannot tell whether two io.Writers are one object without comparing
// interface values, which panics for a writer whose type is not comparable,
// so it assumes they are. Serializing stderr behind stdout costs a mutex on
// streams a shell writes a line at a time.
// The lock is reached through the streamLocks it belongs to rather than held
// as a bare *sync.Mutex, because the *seal* below belongs to the stream on
// exactly the same argument the lock does, and a writer that could see one
// without the other would take the lock and then miss the answer it is there
// to read.
type lockedWriter struct {
	locks *streamLocks
	w     io.Writer
	// body marks a writer handed to a *substitution's body*, which is the
	// one thing writing to a caller's stream that the caller has no way to
	// join. It is what the seal is over; see streamseal.go, and bodyWriter
	// below for how one is made.
	body bool
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.locks.write.Lock()
	defer l.locks.write.Unlock()
	if l.body && l.locks.bodiesSealed {
		// The shell that named this substitution has finished and the caller
		// has its stream back. See streamseal.go for why the bytes are
		// dropped here rather than written, and why the answer is a success.
		return len(p), nil
	}
	return l.w.Write(p)
}

// bodyWriter is a guarded stream again, marked as a substitution body's.
//
// A **sibling** of the guard rather than a layer over it, sharing its lock
// and its destination: the body and the shell that named it must still
// exclude each other, and only one of the two may be sealed. Taking them
// apart is what the seal needs, and what it costs is the identity
// substRunner used to rely on — the shell's writer and the body's were one
// object so the guard would be recognized rather than taken twice. guardedBy
// answers that by the lock rather than by the object, so the two can differ.
//
// A stream that is not guarded is handed back as it is. An *os.File is the
// case that matters: the kernel already serializes it, so lockWriter never
// wrapped it, and a body writing to a descriptor after the shell has gone is
// exactly what the panel does. Anything else unguarded is a stream nothing
// here wrapped either, and wrapping it only to seal it would put a lock on a
// stream the shell had decided not to guard.
func bodyWriter(w io.Writer) io.Writer {
	l, ok := w.(*lockedWriter)
	if !ok || l.body {
		return w
	}
	return &lockedWriter{locks: l.locks, w: l.w, body: true}
}

// streamLocks is the locks over the streams the shell was handed, shared by a
// runner and every subshell cloned from it — which is exactly the set of
// runners that can be reading or writing those streams at once.
//
// One for writing rather than one each for stdout and stderr: see
// lockedWriter, where the reason is the whole point of the type.
type streamLocks struct {
	write, in sync.Mutex
	// bodiesSealed says the shell has handed these streams back to whoever
	// gave them to it, so a substitution's body may no longer write to one.
	// Read and written under write. See streamseal.go.
	bodiesSealed bool
}

// lockedReader serializes reads from a stream the shell was handed, for the
// same reason lockedWriter serializes writes.
//
// A real shell's standard input is a file descriptor, and two children
// reading it race for bytes in the kernel, which is arbitrary and safe. An
// io.Reader from a caller has no such guarantee — os/exec copies from it on a
// goroutine per child — so two children reading it is a data race in this
// process rather than a scramble in the kernel. The shell made the
// concurrency, so the shell guards it.
type lockedReader struct {
	mu *sync.Mutex
	r  io.Reader
}

func (l *lockedReader) Read(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.r.Read(p)
}

// streamLocks returns the shell's locks, making them on first use.
//
// Lazily, because a Runner is a struct literal its caller fills in and there
// is no constructor to do it. Safe to be lazy, and clone() needs no line of
// its own for it, because the lock is always taken from the runner that
// *creates* the concurrency — the one running the pipeline, starting the
// background job, or naming the substitution — and that runner is the one
// holding the stream. A subshell that starts its own carries the parent's
// pointer with the struct copy, and one that does not is writing through the
// parent's guarded writer already.
func (r *Runner) streamLocks() *streamLocks {
	if r.streams == nil {
		r.streams = &streamLocks{}
	}
	return r.streams
}

// lockedStdout and lockedStderr are the shell's streams, guarded.
func (r *Runner) lockedStdout() io.Writer {
	return lockWriter(r.streamLocks(), r.stdout())
}

func (r *Runner) lockedStderr() io.Writer {
	return lockWriter(r.streamLocks(), r.stderr())
}

// lockWriter guards a stream, and hands back a guard that is already there.
//
// Wrapping unconditionally would be a `Write` that takes one mutex twice, and
// a sync.Mutex is not reentrant, so the second call would wait for a lock its
// own goroutine holds and never come back. It is reachable as soon as a
// stream stays guarded past the construct that guarded it — a background job
// leaves the shell's own streams wrapped for as long as the job can write to
// them, and a pipeline in the same shell afterwards would wrap them again.
//
// A *os.File is left alone, which lockedStdin has always done for reads and
// this had to learn for writes. Two goroutines writing one os.File are
// serialized by the descriptor's own lock, and two *processes* writing it are
// serialized by the kernel — which is the arrangement a real shell has, and
// the one lockedWriter exists to imitate where a caller's writer cannot
// provide it. So there is nothing there to guard against.
//
// And wrapping one costs something a shell should not spend. os/exec connects
// a child directly to an *os.File and builds a pipe for anything else, so a
// wrapped stream means every later command is handed a pipe — and a child
// asking whether its output is a terminal gets a different answer for the rest
// of the session. Measured before this: after `sleep 0.05 &`, `test -t 1` in a
// child said no, where it said yes on the line before and says yes in all five
// shells of the panel. That was the price #735 recorded for guarding both
// sides of a construct, and it is not one that has to be paid.
func lockWriter(locks *streamLocks, w io.Writer) io.Writer {
	if !needsLockWrapper(locks, w) {
		return w
	}
	return &lockedWriter{locks: locks, w: w}
}

// needsLockWrapper is lockWriter's question: whether w goes under the lock as
// a lockedWriter, or is handed back as it is.
func needsLockWrapper(locks *streamLocks, w io.Writer) bool {
	// A builtin's held output guards itself, and its destination is guarded
	// by this same lock: wrapped again, a flush would take the lock twice.
	// Unwrapped, it would be let go of at the builtin's first write. See
	// heldOutput.
	if _, ok := w.(*heldOutput); ok {
		return false
	}
	if _, ok := w.(*os.File); ok {
		return false
	}
	// A closed descriptor is left alone for the first of those reasons and
	// for one of its own. There is no state behind closedFd to serialize —
	// every write to it fails with the same errno whoever is writing — and
	// the value is also the marker childOut reads to tell a child the number
	// is closed. Wrapped, it is a writer like any other, and `exec 1>&-;
	// /bin/echo hi &` handed the child an ordinary pipe again (#1260).
	if _, ok := w.(closedFd); ok {
		return false
	}
	return !guardedBy(locks, w)
}

// WriterUnder is a stream wrapper that can say what it wraps.
//
// A shell builds its output out of layers — a capture that keeps a copy of
// what a command printed, a line discipline that is handed back at the first
// byte, and the guard below — and each of them is an io.Writer around the next
// one. The layers are the point; what they must not do is hide each other,
// because two of the questions this package asks about a stream are questions
// about the *chain* and not about whatever happens to be outermost.
//
// Implemented by anything outside this package that wraps one of the Runner's
// streams and leaves it on the Runner. A wrapper that does not implement it is
// not wrong, it is opaque: the chain stops being readable at that layer, and
// whatever is underneath is invisible to the question below.
type WriterUnder interface{ Unwrap() io.Writer }

// Unwrap is the stream this guard is over, so that a later layer can see the
// guard through whatever was put on top of it. See guardedBy.
func (l *lockedWriter) Unwrap() io.Writer { return l.w }

// guardedBy reports whether this lock is already taken somewhere down a
// stream's chain of wrappers, so that it is not taken a second time.
//
// This is the question lockWriter's doc comment above says it is asking, and
// asking it of the outermost layer alone is what it used to do. That was
// enough for as long as a guard was always outermost, and it stopped being
// true the moment something else wrapped a stream and left the wrapper there:
// the editor's line discipline puts a layer over the Runner's streams for the
// duration of a descriptor handler, and a background job started *inside* one
// of those handlers then wrapped the layer rather than recognizing the guard
// beneath it. One more handler and one more job stacked a second pair, and the
// first write through the result took one mutex twice on one goroutine and
// never came back — an interactive session that reached its first prompt,
// deadlocked writing a diagnostic, and read nothing anybody typed (#2069).
//
// The answer is the chain and not the layer. A guard found anywhere under here
// already serializes every write that reaches it, so the outer layers run
// unserialized and the bytes are still ordered where it matters — which is the
// same bargain lockWriter makes for an *os.File, where the kernel is the guard
// and the layers above it are nobody's to serialize.
func guardedBy(locks *streamLocks, w io.Writer) bool {
	for w != nil {
		if l, ok := w.(*lockedWriter); ok && l.locks == locks {
			return true
		}
		u, ok := w.(WriterUnder)
		if !ok {
			return false
		}
		w = u.Unwrap()
	}
	return false
}

// lockedStdin is the shell's input, guarded.
//
// A *os.File is left alone: os/exec hands a file to the child directly and
// copies nothing, so there is no goroutine to race and wrapping it would
// *create* the copying it is meant to make safe.
func (r *Runner) lockedStdin() io.Reader { return r.lockReader(r.In()) }

// lockReader is the same guard over a named stream rather than over the
// shell's current one. It exists because a process substitution's body may be
// handed the input the shell had *before* a pipeline's pipe replaced it, which
// is a different stream from r.In() and needs the guard just as much — two
// readers of one io.Reader is what the guard is for, whichever of the shell's
// inputs they happen to share. See Runner.shellStdin.
func (r *Runner) lockReader(in io.Reader) io.Reader {
	if _, ok := in.(*os.File); ok {
		return in
	}
	// And a closed descriptor is left alone for the reasons lockWriter gives
	// on the other side: nothing to serialize, and a marker childIn has to
	// still be able to see.
	if _, ok := in.(closedFd); ok {
		return in
	}
	mu := &r.streamLocks().in
	// A stream already guarded by *this* lock is handed back as it is, which
	// is lockWriter's rule arriving on the reading side and mattering more
	// here: a lockedReader wrapped in a second lockedReader over the same
	// mutex takes it twice on one goroutine, and a sync.Mutex is not
	// reentrant. It becomes reachable the moment a construct guards both
	// sides of a shared input rather than only the concurrent one — two
	// substitutions in one command wrap what the first of them left, and
	// `cat <(cat) <(cat)` would stop on the first read.
	if l, ok := in.(*lockedReader); ok && l.mu == mu {
		return l
	}
	return &lockedReader{mu: mu, r: in}
}

// runPipeline runs several commands with their streams joined.
//
// The pipes are real OS pipes rather than in-process ones, so an external
// command is handed a file descriptor instead of having its output copied
// through this process. That matters for more than speed: a program that asks
// whether its output is a terminal, or that seeks, gets a truthful answer.
//
// Every element but the last runs on a copy of the shell's state. Whether the
// *last* one does is the LastPipelineElementInCurrentShell axis: dash and bash
// give it a subshell, ksh93 and zsh run it in the current shell so
// `echo x | read v` sets v. A session can move that answer where its dialect
// has a name for the move — see Runner.lastElementRunsHere.
//
// The axis is asked only when the answer could be observed — when the last
// element is a builtin, a function, or a brace group, all of which can touch
// the shell. An external command cannot, so `echo x | cat` needs no answer
// from anyone and the core does not refuse it. That is the same rule the
// `[^…]` axis uses: ask about the construct in front of you, not about every
// construct that shares a code path.
// timing, when non-nil, collects each element's wall time and external CPU
// for a `time` clause whose layout reports per element. One slot per element,
// already sized by the caller, so the goroutines write disjoint slots.
// timed says the pipeline is a `time` clause's own, whatever its layout.
// quiet says the pipeline is an operand of an `&&`/`||` list that has
// already fired for the whole list, so neither the pipeline nor its elements
// fire anything of their own — see Semantics.DebugTrapSublists.
func (r *Runner) runPipeline(ctx context.Context, p *syntax.Pipeline, timing *pipelineTiming, timed, quiet bool) error {
	r.pipeLast = pipelineLast{}
	n := len(p.Cmds)
	// A pipeline is a child the subshell starts. See subshellchild.go.
	if n > 1 {
		r.aChildStarts(false)
	}
	readers := make([]*os.File, n)
	writers := make([]*os.File, n)
	// The number each end is registered under as a private copy, or -1. See
	// raiseShellEnd, and closePipelineEnd, which is the only way an end is
	// closed.
	readerCopies, writerCopies := unregisteredPipelineEnds(n), unregisteredPipelineEnds(n)

	// Element i reads from readers[i] and writes to writers[i]; the ends the
	// shell itself uses are left nil and fall back to the runner's streams.
	//
	// **Both ends are moved out of the region the dialect publishes from**,
	// and registered as private copies, because they are plumbing no fork
	// would hold. In a real shell each element is a process of its own that
	// holds only its own end, on 0 or 1. Here the elements are goroutines in
	// one process, so every end sits in this process's table while they run —
	// and `os.Pipe` takes the two lowest free numbers, which are the ones an
	// upward-counting dialect publishes next. A substitution inside an element
	// stepped over them, and over the upstream element's write end only until
	// that element finished: `echo x | { echo <(true) <(true) <(true); }`
	// answered `6 7 5`, `6 5 7` or `6 7 8` by which goroutine won, where ksh93
	// answers what it answers without the pipeline (#6409). It is the move
	// raiseShellEnd makes for a substitution's own end, so it is that function
	// — one walk, one band, one registration.
	//
	// The blocking mode it puts back is the mode these ends end up in anyway:
	// os/exec puts a pipe Go made into blocking mode the first time an
	// external command is handed it, and that is the description's mode, not
	// the file's.
	var want []int
	if n > 1 {
		want = r.substEndCandidates()
	}
	//
	// Made and moved inside transientFds, because between the two the ends
	// are on the lowest free numbers — and a pipeline nested in one element
	// is made while a sibling element may be choosing a number (#6454).
	if err := makePipelineEnds(want, readers, writers, readerCopies, writerCopies); err != nil {
		return err
	}

	// The streams the shell itself supplied are shared by every element that
	// does not have a pipe in their place, so they are guarded for the
	// duration of the pipeline.
	sharedOut := r.lockedStdout()
	sharedErr := r.lockedStderr()

	statuses := make([]int, n)
	// Beside each status, what ended that element — zero unless a signal
	// did. A status alone cannot say: 143 is `exit 143` as readily as it is
	// SIGTERM, and one shell reports the signal where pipefail substitutes.
	signals := make([]syscall.Signal, n)
	errs := make([]error, n)

	// Decided before anything starts, because asking from inside a goroutine
	// would interleave the diagnostic with the pipeline's output.
	inCurrent := r.lastElementIsObservable(p.Cmds[n-1]) && r.lastElementRunsHere()
	if r.unspecified {
		// No dialect answered, so the pipeline does not run at all. Running
		// it and reporting afterwards would pick a side and say it had not.
		closeEveryPipelineEnd(readers, writers, readerCopies, writerCopies)
		r.status = 2
		return nil
	}
	last := n
	if inCurrent {
		last = n - 1
	}

	// Whatever a pipeline itself fires, fired here: before any element
	// starts, so the action's output reaches the shell's own stream rather
	// than the pipe, what it assigns is what every element then sees, and an
	// action that stops the script stops it before anything has run. See
	// Semantics.DebugTrapPipelines for the panel.
	skip, fired := r.debugPipeline(ctx, p, quiet)
	if r.ctl != controlNone {
		// An `exit` or a `return` written in the action. The pipes opened
		// above are closed here rather than left to element goroutines
		// that will never start — every element would inherit the control
		// state and decline on its own, but a pipeline that spawns three
		// copies to have each of them decline is not the same shape as one
		// that never started.
		closeEveryPipelineEnd(readers, writers, readerCopies, writerCopies)
		return nil
	}

	// The sub-runners are built here, on this goroutine, rather than inside
	// each one. clone() reads the runner's fields, and the last element —
	// when it runs in the current shell — writes them; doing both at once is
	// a race the detector catches and a corrupted stream in production.
	// One gate per element, so element i prints after i-1 has. Only the
	// trace point is ordered; the commands still run at the same time.
	gates := r.pipelineTraceGates(n)
	// The job that lists this pipeline a row per element, if it is one.
	var tracked *Job
	if r.bg.tracksPipeline(p) {
		tracked = r.bg
	}
	// And the job its forked elements make, where the shell runs the last
	// one itself. See Runner.pipelineJob.
	var fgJob *Job
	if inCurrent && n > 1 {
		fgJob = r.pipelineJob(p)
	}
	// And whether the pipeline may end with its last element and leave the
	// ones before it running, which one dialect does — unless the monitor or
	// pipefail asks for every element, the pipeline is timed or backgrounded,
	// something above lists or refuses its elements one at a time, or what
	// the elements would go on writing into is not a descriptor. See
	// Semantics.PipelineEndsWithItsLastElement and strayelements.go. Read,
	// not asked, and nil in every other dialect, which then waits as it
	// always has.
	//
	// A backgrounded pipeline that is its job's whole body ends the same way,
	// and its job is then its last element alone: what `wait`, `$!`, `jobs`
	// and `kill %1` reach. See jobOfItsLastElement (#7235).
	var tail *pipelineTail
	bgTail := r.bg != nil && p == r.jobsPipeline
	if skip == nil && timing == nil && !timed && tracked == nil && fgJob == nil {
		tail = r.aPipelineThatMayEndWithItsLastElement(n, inCurrent, bgTail)
	}
	bgTail = bgTail && tail != nil
	// The reading end of every pipe, as the shell being imitated numbers it:
	// held from here to the end of the pipeline, in the order the pipes are
	// made. See heldnumbers.go — `true | true | echo <(true)` is 13 in zsh
	// 5.9.2, both ends still held while the last element's words expand.
	var reads []int
	// A pipe needs a command substitution's output as a descriptor, before
	// anything the pipeline holds. See bodyOutput.
	if n > 1 {
		r.needsBodyOutput()
	}
	heldBefore := r.heldNumbers
	// And the one number the other dialect that counts holds for the last
	// element's input. Decided here, while the shell's own input is still
	// the one the element replaces. See holdsTheLastElementsInput.
	holdLast := n > 1 && r.holdsTheLastElementsInput(p.Cmds[n-1])
	if n > 1 && r.countsOwnDescriptors() {
		for range n - 1 {
			reads = append(reads, r.holdNumber(true))
		}
		defer func() { r.heldNumbers, r.entering = heldBefore, elementEntry{} }()
	}
	subs := make([]*Runner, last)
	releaseFds := make([]func(), last)
	// A backgrounded pipeline is one job made of several processes, and the
	// shell that ran `&` must not move on before they exist: `kill %1` on the
	// next line means all of them. One element settles the job's pid and
	// releases the body's own share of the count, so raising the count for
	// every element here — before any of them runs — is what keeps it from
	// reaching zero in between. See Job.expectPart.
	if r.bg != nil {
		r.bg.expectPart(aPipelinesPartsOfItsJob(last, n, bgTail))
	}
	pl := &pipelineRun{
		p: p, n: n,
		readers: readers, writers: writers, readerCopies: readerCopies, writerCopies: writerCopies,
		sharedOut: sharedOut, sharedErr: sharedErr,
		skip: skip, fired: fired, timing: timing, gates: gates,
		tracked: tracked, fgJob: fgJob, tail: tail, bgTail: bgTail,
		reads: reads, heldBefore: heldBefore, holdLast: holdLast,
		subs: subs, releaseFds: releaseFds,
		statuses: statuses, signals: signals, errs: errs,
	}
	for i := 0; i < last; i++ {
		r.setUpAPipelineElement(pl, i)
	}

	for i, cmd := range p.Cmds[:last] {
		if listed := cmp.Or(tracked, fgJob); listed != nil && i > 0 {
			// Starting an element is a moment the shell notices which of
			// the ones before it have ended. See Runner.noticeElementEnds.
			listed.noticeElementsBefore(i)
		}
		pl.wg.Add(1)
		// A failing status until this element has one of its own, so an
		// element that stops without finishing is not read as having
		// succeeded. It is the pipeline's whole answer when it is the last
		// element, and pipefail's when it is any of them, and the zero value
		// of the slice is 0 — so an interpreter bug caught outside this
		// package would otherwise be reported to the script as a pipeline
		// that worked.
		statuses[i] = internalErrorStatus
		// The arrays this element writes its answer into, bound here and not
		// read through the shell's own names: a pipeline that may end with its
		// last element replaces those with a snapshot once it has left an
		// element running (pipelineTail.leave), and an element still running
		// must go on writing where that snapshot was read from — never into the
		// snapshot, and never through a name the shell is reassigning.
		elemStatuses, elemSignals, elemErrs := statuses, signals, errs
		r.spawn(func() {
			r.runAPipelineElement(ctx, pl, i, cmd, elemStatuses, elemSignals, elemErrs)
		}, func() {
			handOverAPipelineElement(pl, i, elemErrs)
		})
	}
	if inCurrent {
		// The last element runs here, on the shell itself, so what it
		// assigns survives the pipeline.
		i := n - 1
		// And it is a pipeline's last element while it runs, which one
		// answer about a held interrupt reads. See unforkeddeath.go.
		r.runningAPipelinesLastElement = true
		r.lastElementsCommand = commandInBraces(p.Cmds[i])
		defer func() { r.runningAPipelinesLastElement, r.lastElementsCommand = false, nil }()
		// And a program it runs holds its notice for the shell's next read,
		// in the dialect that does. See lastpipenotice.go (#7617).
		if r.keepsTheLastElementForNotices() {
			savedHeld, savedDepth := r.lastpipeHeld, r.lastpipeDepth
			defer func() {
				r.lastpipeHeld, r.lastpipeDepth = savedHeld, savedDepth
			}()
			r.lastpipeHeld, r.lastpipeDepth = r.ownHeldNotices(), r.subshellDepth
		}
		// And it reads a zero `$?`, in the dialect whose later elements do,
		// the status the pipeline ends with being what it leaves. See
		// Semantics.LaterPipelineElementsReadAZeroStatus.
		if r.sem().LaterPipelineElementsReadAZeroStatus == Yes {
			r.status = 0
		}
		if gates != nil {
			r.traceWait, r.traceDone, r.traceOnce = gates[i-1], gates[i], &sync.Once{}
			defer func() { r.traceWait, r.traceDone, r.traceOnce = nil, nil, nil }()
		}
		// In a function of its own so its defer runs *here* and not at the end
		// of the pipeline. What it puts back is the shell's own — this
		// element runs on the shell rather than on a copy — and it has to be
		// put back before the wait below: the element upstream may be
		// blocked writing into the pipe this one was reading, and closing
		// that reader is what releases it. A cleanup deferred to the end of
		// the function would sit behind the wait for the goroutine it is
		// what releases.
		//
		// Deferred rather than written straight through for the reason
		// everything else in this file is: a bug in the element leaves a
		// session with a standard output that is a closed pipe, and the
		// element upstream writing into one nothing will ever read.
		r.runTheLastPipelineElementHere(ctx, pl)
	}
	left := false
	if tail != nil {
		if tail.lastEnded != nil {
			<-tail.lastEnded
		}
		// In the foreground each element left running is a job row; a
		// backgrounded pipeline's job is its last element. See
		// Runner.listAnElementLeftRunning.
		if st, sigs, es, ok := tail.leave(r, statuses, signals, errs, !bgTail); ok {
			// The pipeline ends here, and what it reports is read from what
			// had ended by now rather than from the slices the elements left
			// running still write.
			statuses, signals, errs, left = st, sigs, es, true
			r.leaveElementsBehind(tail.done)
		}
	}
	if !left {
		pl.wg.Wait()
	}
	r.noticeWhatAPipelineLeft(pl, last, left, statuses)

	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	if skip != nil {
		// An element a DEBUG action refused leaves no entry at all, so the
		// record is shorter than the pipeline and the status the pipeline
		// reports is the last element that actually ran. Measured under
		// `shopt -s extdebug` on bash 5.3.15: `false | /bin/sh -c 'echo B;
		// exit 7'` with the second element refused answers `st=1 ps=1`, and
		// with the first refused answers `st=7 ps=7`.
		ran, sigs := whatTheElementsThatRanLeft(skip, statuses, signals)
		if len(ran) == 0 {
			// Every element refused. Nothing ran, and a refused command
			// leaves 0 behind everywhere else this rule reaches.
			r.recordPipeStatus(nil)
			r.status = 0
			return nil
		}
		statuses, signals, n = ran, sigs, len(ran)
	}
	// A pipeline reports its *last* command, not its first failure — which
	// is exactly why the others are worth keeping.
	r.recordPipeStatus(statuses)
	r.status = statuses[n-1]
	if !inCurrent && skip == nil {
		// Parentheses ending the shell's last pipeline end the shell as
		// they would alone. See adoptATailElementsSignalStatus.
		r.adoptATailElementsSignalStatus(p, subs[len(p.Cmds)-1])
		// And they end it there inside a `function name { … }` call's own
		// table. See keywordcalltail.go.
		r.endTheShellAtATailCopy(r.aPipelinesLastElementIsATailCopy(p))
	}
	r.pipeLast = pipelineLast{
		cmd:     p.Cmds[len(p.Cmds)-1],
		ranHere: r.lastElementsRunHere(),
		bodyRan: inCurrent && pl.hereBodyRan && commandReportsItsBody(p.Cmds[len(p.Cmds)-1]),
		onPath:  !inCurrent || r.lastSimpleRanOnPath,
		status:  r.status,
	}
	r.judgeLastElement(ctx)
	if r.pipefail && r.status == 0 {
		// Recorded before the status changes, because "only pipefail saw it"
		// means exactly that the last element did not.
		for _, st := range statuses {
			if st != 0 {
				r.pipefailRaised = true
				break
			}
		}
	}
	if r.pipefail {
		r.settleAPipefailStatus(statuses, signals)
	}
	return nil
}

// settleAPipefailStatus is the status a pipeline reports under pipefail: the
// last failure rather than the first. `false | false | true` is 1 either way,
// but where two elements fail with different statuses it is the rightmost one
// that is reported. Measured against bash, ksh93 and zsh, which agree.
func (r *Runner) settleAPipefailStatus(statuses []int, signals []syscall.Signal) {
	chosen := -1
	for i, st := range statuses {
		if st != 0 {
			r.status, chosen = st, i
		}
	}
	if chosen >= 0 && chosen != len(statuses)-1 {
		// An element pipefail went looking for, rather than the one the
		// pipeline reports anyway. Where it died of a signal, one shell
		// gives the number alone.
		r.status = r.substitutedSignalStatus(r.status, signals[chosen])
	}
}

// makePipelineEnds makes the pipes between a pipeline's elements: element i
// writes to writers[i] and element i+1 reads from readers[i+1]. Each pair is
// made and moved inside transientFds, because between the two the ends are on
// the lowest free numbers — and a pipeline nested in one element is made
// while a sibling element may be choosing a number (#6454). On a failure the
// ends already made are closed.
func makePipelineEnds(want []int, readers, writers []*os.File, readerCopies, writerCopies []int) error {
	for i := 0; i < len(readers)-1; i++ {
		err := withTransientFds(func() error {
			pr, pw, err := os.Pipe()
			if err != nil {
				return err
			}
			writers[i], writerCopies[i] = raiseShellEnd(pw, want)
			readers[i+1], readerCopies[i+1] = raiseShellEnd(pr, want)
			return nil
		})
		if err != nil {
			for j := range i {
				closePipelineEnd(writers[j], &writerCopies[j])
				closePipelineEnd(readers[j+1], &readerCopies[j+1])
			}
			return err
		}
	}
	return nil
}

// aPipelinesPartsOfItsJob is how many pieces of a backgrounded pipeline's job
// its copies are: every element a copy runs, or where the job is its last
// element alone, only that one and only where a copy runs it. See
// jobOfItsLastElement.
func aPipelinesPartsOfItsJob(last, n int, bgTail bool) int {
	if bgTail {
		return last - (n - 1)
	}
	return last
}

// pipelineTraceGates is one gate per element when the shell is tracing, so
// element i prints after i-1 has. Only the trace point is ordered; the
// commands still run at the same time.
func (r *Runner) pipelineTraceGates(n int) []chan struct{} {
	var gates []chan struct{}
	if r.tracing() {
		gates = make([]chan struct{}, n)
		for i := range gates {
			gates[i] = make(chan struct{})
		}
	}
	return gates
}

// aPipelineThatMayEndWithItsLastElement is the tail of a pipeline that may end
// with its last element, or nil where the pipeline waits for every element:
// the rest of the question, asked once nothing above lists, refuses or times
// the elements one at a time. See runPipeline.
func (r *Runner) aPipelineThatMayEndWithItsLastElement(n int, inCurrent, bgTail bool) *pipelineTail {
	if (r.bg == nil || bgTail) &&
		!r.monitor && !r.pipefail && r.sem().PipelineEndsWithItsLastElement == Yes && r.streamsAreDescriptors() {
		return newPipelineTail(n, !inCurrent)
	}
	return nil
}

// noticeWhatAPipelineLeft is what the shell notices once a pipeline's
// elements have been waited for, or left running: what else has ended, the
// job the forked elements made, a coprocess, a finished background job, and
// an element a signal ended. statuses is what the pipeline reports, which is
// a snapshot when it left elements running.
func (r *Runner) noticeWhatAPipelineLeft(pl *pipelineRun, last int, left bool, statuses []int) {
	p, n, fgJob, subs := pl.p, pl.n, pl.fgJob, pl.subs
	// The forked elements have been reaped, which is a moment the shell
	// notices what else has ended. See Runner.noticeElementEnds.
	if last > 0 {
		r.noticeElementEnds()
	}
	if fgJob != nil && slices.Contains(r.jobs, fgJob) {
		// The pipeline is over, and the job its forked elements made goes
		// with it. See Runner.pipelineJob.
		r.forget(fgJob, false)
	}
	// Every element has been waited for, which is where a coprocess that
	// ended is noticed. See Runner.retireCoproc for the measurements.
	r.retireCoproc()
	// And a finished background job. Here, on the shell's own goroutine,
	// rather than where each element is reaped: those run on the elements'
	// goroutines and the set is the shell's. See Runner.noticeFinishedJobs.
	r.noticeFinishedJobs()
	// And a job a signal has already ended is one the elements' reaps saw.
	// See Semantics.WaitIsQuietForADeathAForegroundReapSaw.
	if last > 0 {
		r.markSignalDeathsSeenByAForegroundReap(reapOfAPipeline)
	}
	// And a forked element that died of a signal it sent itself, which the
	// shell reports as it reports such parentheses. See reportKilledElements.
	if !left {
		// And a last element that was the program a signal ended, which one
		// dialect reports by listing the whole job. See killedpipeline.go.
		if last == n {
			r.reportAKilledPipeline(p, subs, statuses)
		}
		r.reportKilledElements(p, subs[:last], n)
	}
}

// whatTheElementsThatRanLeft is the statuses and signals of the elements a
// DEBUG action did not refuse, in order. A refused element leaves no entry.
func whatTheElementsThatRanLeft(skip []bool, statuses []int, signals []syscall.Signal) ([]int, []syscall.Signal) {
	ran, sigs := statuses[:0:0], signals[:0:0]
	for i := range statuses {
		if !skip[i] {
			ran, sigs = append(ran, statuses[i]), append(sigs, signals[i])
		}
	}
	return ran, sigs
}

// closeEveryPipelineEnd closes every end of a pipeline that will not run.
func closeEveryPipelineEnd(readers, writers []*os.File, readerCopies, writerCopies []int) {
	for i := range readers {
		closePipelineEnd(readers[i], &readerCopies[i])
		closePipelineEnd(writers[i], &writerCopies[i])
	}
}

// runTheLastPipelineElementHere runs a pipeline's last element on the shell
// itself, so what it assigns survives the pipeline. Everything it borrows is
// put back by its own defers, which run when it returns and so before the
// pipeline waits for the elements upstream: one of them may be blocked
// writing into the pipe this element was reading.
func (r *Runner) runTheLastPipelineElementHere(ctx context.Context, pl *pipelineRun) {
	i := pl.n - 1
	readers, readerCopies, sharedOut, sharedErr := pl.readers, pl.readerCopies, pl.sharedOut, pl.sharedErr
	timing, skip, statuses, signals, errs := pl.timing, pl.skip, pl.statuses, pl.signals, pl.errs
	fired, reads, holdLast, tracked, fgJob, p := pl.fired, pl.reads, pl.holdLast, pl.tracked, pl.fgJob, pl.p
	savedIn, savedOut, savedErr := r.Stdin, r.Stdout, r.Stderr
	savedCPU, savedElem := r.elemCPU, r.timedElem
	savedShellIn := r.shellStdin
	defer func() {
		r.Stdin, r.Stdout, r.Stderr = savedIn, savedOut, savedErr
		// Cleared whether or not the element took it: an element
		// that ran no redirection list at all would otherwise leave
		// the reading end for whatever the shell does next.
		r.pipeMultio = pipeAsAMultioTarget{}
		r.elemCPU, r.timedElem = savedCPU, savedElem
		// Put back with the streams, and for a sharper reason than
		// tidiness: this element runs on the shell itself, so a
		// record left behind would outlive the pipeline and tell
		// every later substitution to read a pipe that is closed.
		r.shellStdin = savedShellIn
		closePipelineEnd(readers[i], &readerCopies[i])
	}()
	if readers[i] != nil {
		r.shellStdin = r.stdin()
		r.Stdin = readers[i]
		// The last element's standard *output* is the pipeline's
		// own rather than a pipe, so only the reading end is a
		// target here. Put back with the streams by the defer
		// above, which is why it is set after them.
		r.pipeMultio.in = readers[i]
	}
	r.Stdout, r.Stderr = sharedOut, sharedErr
	if timing != nil {
		r.elemCPU, r.timedElem = &timing.elems[i].cpu, &timing.elems[i]
	}
	if i < len(skip) && skip[i] {
		// Refused by a DEBUG action, like any other element — and
		// this is the one that would otherwise run on the shell
		// itself, so a refusal that was not honored here would be
		// the only one a script could not see.
		statuses[i] = 0
		return
	}
	// No naming needed here: this element runs on the shell itself
	// rather than on a copy, so the dispatch records it the way it
	// records any other command. Verified by mutation, not assumed.
	//
	// Its own DEBUG firing is the exception, because it is the shell
	// and not a copy: the pipeline has already fired for it, so the
	// dispatch must not fire again.
	r.elementFired = fired
	if reads != nil {
		// The shell itself, entered as the last element: its own
		// first list installs the last pipe. See elementEntry.
		r.entering = elementEntry{pending: true, input: reads[i-1]}
	}
	if holdLast {
		defer r.letGoOfNumber(r.holdNumber(true))
	}
	start := time.Now()
	serialBefore := r.stmtSerial
	popOpen := r.openRuntime("|")
	if tracked != nil {
		outerElem := r.jobElem
		r.jobElem = i + 1
		defer func() { r.jobElem = outerElem }()
	}
	if fgJob != nil {
		outerPending := r.pendingPipeJob
		r.pendingPipeJob = fgJob
		defer func() { r.pendingPipeJob = outerPending }()
	}
	if r.tailPipelinePutsNothingBack(p) {
		// The last element of the shell's last pipeline is its last
		// command, as far as putting streams back goes. See
		// tailPutsNothingBack.
		defer r.handTailToPutNothingBack(p.Cmds[i], nil)()
	}
	errs[i] = r.command(ctx, p.Cmds[i])
	popOpen.undo()
	pl.hereBodyRan = r.stmtSerial != serialBefore
	if timing != nil {
		timing.elems[i].wall = time.Since(start)
	}
	statuses[i] = r.status
	signals[i] = r.diedOfSig
	if r.bg != nil {
		// The same for the last element run here, in the job's own
		// runner (#5530): measured 2026-10-02, `/bin/sleep 1 | true &`
		// returns at once in zsh 5.9.2 and bash 5.3.20, and took the
		// whole second here.
		r.bg.settleNoPID()
	}
	if tracked != nil {
		tracked.elementEnded(i, statuses[i], signals[i])
	}
}

// runAPipelineElement runs element i of a pipeline on the copy made for it,
// on the element's own goroutine, and records how it ended into the slices
// it was handed: the ones the element writes into, which a pipeline that
// leaves it running no longer reads through pl.
func (r *Runner) runAPipelineElement(
	ctx context.Context, pl *pipelineRun, i int, cmd syntax.Command,
	elemStatuses []int, elemSignals []syscall.Signal, elemErrs []error,
) {
	skip, subs, n, tail, timing, tracked, fgJob := pl.skip, pl.subs, pl.n, pl.tail, pl.timing, pl.tracked, pl.fgJob
	if i < len(skip) && skip[i] {
		// A DEBUG action refused this element. The pipe is still
		// plumbed and still closed below, so the element upstream
		// of it sees an output nobody reads and the one downstream
		// sees an input that ends, as they do for an element that
		// ran and wrote nothing.
		//
		// One measured departure, and it is deliberate: bash keeps
		// the refused element's read end open for as long as the
		// pipeline lasts, so an upstream that fills the pipe blocks
		// there **forever** — `yes | head -1` with the `head`
		// refused never returns in bash 5.3.15. Closing it instead
		// costs the writer 141 for a write nobody could ever have
		// read, which is the answer this shell gives a broken pipe
		// everywhere else. A hang is not a behavior worth copying.
		elemStatuses[i] = 0
		return
	}
	start := time.Now()
	// An element opens on its own line and not the pipeline's:
	// measured 2026-10-27 on zsh 5.9.2, `: |` on line 2 over `(` on
	// line 3 counts the element's EXIT trap from 3 (#6899). See
	// Runner.subshellOpenLine.
	subs[i].subshellOpenLine = subs[i].commandLine(cmd)
	elemErrs[i] = subs[i].command(ctx, cmd)
	if i == n-1 && subs[i].subshellElementJudgesItself(cmd) {
		// One column judges a subshell written as the last element
		// of a pipeline *inside* the element's own process, where
		// the trap is still set, and then judges the pipeline in the
		// shell — see
		// Semantics.ASubshellAsTheLastPipelineElementJudgesItself.
		// On the clone, because that is the process the firing
		// belongs to; the parent's own flag is untouched and the
		// pipeline is judged again for itself.
		subs[i].judgeAsTheLastPipelineElement(ctx)
	}
	// A pipeline element is a subshell, so it ends like one — here,
	// while its end of the pipe is still open, because that is where
	// the handler writes. See Runner.endSubshell.
	subs[i].forkedBodyIsOneSimpleCommand = isOneSimpleCommand(cmd)
	// A give-up over a refused store in an expansion settles
	// first, as it does at the end of parentheses.
	subs[i].settleAForkedStoreGiveUp(cmd)
	subs[i].endSubshell(ctx)
	// Every element is a fork of its own, and the shell reaps every
	// one of them — a pipeline of two counts two. See
	// Runner.childReaped. An earlier element of a pipeline that may
	// end without it asks first whether the pipeline has gone.
	if tail != nil && i < n-1 {
		tail.reaped(r)
	} else {
		r.childReapedWithoutNoticing()
	}
	if timing != nil {
		timing.elems[i].wall = time.Since(start)
	}
	elemStatuses[i] = subs[i].status
	elemSignals[i] = subs[i].diedOfSig
	if subs[i].bg != nil {
		// The element that names a backgrounded pipeline has ended
		// without settling its pid — it started no program — so it
		// settles at none now, rather than when every element has.
		// See the in-current element below (#5530).
		subs[i].bg.settleNoPID()
	}
	if tracked != nil {
		tracked.elementEnded(i, elemStatuses[i], elemSignals[i])
	}
	if fgJob != nil {
		fgJob.pipelineElementEnded(i, elemStatuses[i], elemSignals[i])
	}
}

// handOverAPipelineElement is what runs once element i of a pipeline has
// ended, however it ended: its pipe ends are closed, its copies released, and
// the shell told. elemErrs is the slice the element wrote into, which a
// pipeline that left it running no longer reads through pl.
func handOverAPipelineElement(pl *pipelineRun, i int, elemErrs []error) {
	subs, n, tail, releaseFds := pl.subs, pl.n, pl.tail, pl.releaseFds
	readers, writers, readerCopies, writerCopies := pl.readers, pl.writers, pl.readerCopies, pl.writerCopies
	// Done last, because it is what releases the shell to read
	// everything above.
	defer pl.wg.Done()
	// An element that ended without ever starting a process is as
	// started as it is going to get, and the shell that ran `&` is
	// waiting on exactly that.
	subs[i].part.started()
	// An element that never reached a trace point must still let the
	// next one print, or the pipeline deadlocks on its own logging.
	subs[i].releaseTraceTurn()

	// Closing the write end is what tells the next element its input
	// has finished. Without it the pipeline deadlocks, which is the
	// classic way to get this wrong — and however this element
	// ended, because the element downstream is reading and the shell
	// is waiting for both.
	closePipelineEnd(writers[i], &writerCopies[i])
	closePipelineEnd(readers[i], &readerCopies[i])
	// And this element's copies of the table, which nothing after
	// the element is entitled to.
	releaseFds[i]()
	if tail != nil {
		// Last, so that an element is not counted as ended before
		// its pipe and its copies are gone.
		if i == n-1 {
			close(tail.lastEnded)
		} else {
			tail.handedOver(i, subs[i], elemErrs[i])
		}
	}
}

// unregisteredPipelineEnds is n ends' registrations as private copies, each
// -1 until an end is registered.
func unregisteredPipelineEnds(n int) []int {
	copies := make([]int, n)
	for i := range copies {
		copies[i] = -1
	}
	return copies
}

// closePipelineEnd closes one end of a pipeline's pipe, releasing its
// registration first — the order releasePrivateCopy asks for — and only once,
// so that a number the kernel has since handed to somebody else is never
// released on their behalf.
func closePipelineEnd(f *os.File, copyFd *int) {
	if f == nil {
		return
	}
	if *copyFd >= 0 {
		releasePrivateCopy(*copyFd)
		*copyFd = -1
	}
	_ = f.Close()
}

// pipelineRun is what runPipeline shares with the pieces it was split into
// for #7907: the pipeline, the ends of its pipes, the copies that run its
// elements, and the slices each element reports into. Built once the ends
// are made and the elements' shape is decided, and read by the pieces; only
// the slices' elements and hereBodyRan are written after that.
type pipelineRun struct {
	p    *syntax.Pipeline
	n    int
	subs []*Runner
	// The ends of the pipes, and the number each is registered under as a
	// private copy, or -1. See closePipelineEnd.
	readers, writers           []*os.File
	readerCopies, writerCopies []int
	sharedOut, sharedErr       io.Writer
	releaseFds                 []func()
	// What each element reports. A pipeline that leaves an element running
	// reads a snapshot in runPipeline; these stay the slices the elements
	// write into.
	statuses []int
	signals  []syscall.Signal
	errs     []error
	skip     []bool
	fired    bool
	timing   *pipelineTiming
	gates    []chan struct{}
	tracked  *Job
	fgJob    *Job
	tail     *pipelineTail
	bgTail   bool
	// The numbers held for the pipeline, in the dialects that count their
	// own descriptors. See heldnumbers.go.
	reads      []int
	heldBefore []heldNumber
	holdLast   bool
	// Whether the last element, run on the shell itself, ran a body.
	hereBodyRan bool
	wg          sync.WaitGroup
}

// setUpAPipelineElement makes the copy that runs element i of a pipeline
// and gives it everything a fork of that element would have: its place in
// the job, its streams, its traps and its tables.
func (r *Runner) setUpAPipelineElement(pl *pipelineRun, i int) {
	n, p, reads, heldBefore, holdLast := pl.n, pl.p, pl.reads, pl.heldBefore, pl.holdLast
	bgTail, fgJob, fired, gates := pl.bgTail, pl.fgJob, pl.fired, pl.gates
	sharedOut, sharedErr, readers, writers := pl.sharedOut, pl.sharedErr, pl.readers, pl.writers
	tail, timing, releaseFds, subs := pl.tail, pl.timing, pl.releaseFds, pl.subs
	sub := r.clone()
	// A stage is a process of its own, except the last where the shell
	// runs that itself. Read, not asked, as the stage is a copy either
	// way. See subshellcount.go.
	if i == n-1 && r.sem().LastPipelineElementInCurrentShell == Yes {
		sub.countAsTheSameShell(r)
	} else {
		sub.countAsAFork(r)
	}
	if reads != nil {
		sub.enterAsAnElement(heldBefore, reads, i, p.Cmds[i])
	} else if r.savesRedirectedStreams() {
		// A fork with no pipes to account for, whose own list saves
		// nothing all the same: `{ … } </dev/null | cat` is 10 in bash
		// 5.3.20, as it is outside the pipeline with no redirection.
		sub.entering = elementEntry{pending: true, forked: true}
	}
	if holdLast && i == n-1 {
		// The last element as a fork of its own — a `( … )`, an
		// external command — holds it as the shell would have.
		sub.holdNumber(true)
	}
	// The last element, in the dialect that holds a number for its input,
	// is the shell's own and not a fork, though it runs on a copy here:
	// `echo x | ( exec {v}</dev/null; echo $v ); :` is 12 in ksh93u+,
	// the input on 10 and the parentheses' own hold on 11.
	standsForTheShell := holdLast && i == n-1
	if commandIsParenthesized(p.Cmds[i]) {
		// A stage is a fork and a `( … )` standing as one is that fork,
		// so the parentheses' own clone is not a second boundary — the
		// same rule `( … ) &` follows, and measured on the same grid.
		// See theForkIsTheParentheses.
		sub.subshellDepth = r.subshellDepth
	}
	if !standsForTheShell || r.tailPipelinePutsNothingBack(p) {
		// And the element is the last thing its fork runs — or, standing
		// for the shell, the last thing the shell runs where the pipeline
		// is. See Runner.handForkTail and Runner.tailPutsNothingBack.
		sub.handForkTail(p.Cmds[i], nil)
	}
	if r.bg != nil {
		sub.part = &jobPart{job: r.bg}
	}
	if bgTail && i < n-1 {
		sub.jobOfItsLastElement()
	}
	if r.bg.tracksPipeline(p) {
		// The element of a pipeline the job lists a row at a time.
		// See jobelements.go.
		sub.jobElem = i + 1
		sub.part.elem = i + 1
	}
	if fgJob != nil {
		sub.inJob, sub.jobElem = fgJob, i+1
		sub.part = &jobPart{job: fgJob, elem: i + 1}
	}
	// Every element runs at once, so each one's descriptors are its own
	// copies rather than one table's. An element that closes a parked
	// descriptor — `{ exec {a}<&-; } | { read v <&$a; }` — is a real
	// shell closing its own process's name for the file and nobody
	// else's. See ownDescriptors (#2116).
	// And what a fork inside a command substitution's body holds in the
	// dialect that holds one. See Runner.forkInABody.
	r.forkInABody(sub)
	releaseFds[i] = sub.ownDescriptors()
	// And the group a fork would have given this element. Released with
	// the descriptors below, because it has the same lifetime they do:
	// the element's own run. Only the elements that are *cloned* get one,
	// which is what leaves the last element of a zsh pipeline answering
	// the shell's own number — measured, that is what real zsh answers
	// there, because that element really is the shell.
	releaseAnchor := sub.anchorForkedBody()
	// And what a real shell forks it as: an element of the pipeline's
	// job, the first one leading the job's group, where the dialect gives
	// the pipeline one under the monitor. Read rather than asked: see
	// jobgroupsignal.go (#7318).
	sub.process.job = aPipelineElement
	if i == 0 {
		sub.process.job = aPipelineLeader
	}
	if commandIsParenthesized(p.Cmds[i]) {
		// And a `( … )` standing as the element is this fork, so its own
		// clone is forked under this shell's job control and not under
		// the none a forked body has. See Runner.monitorInherited
		// (#7329).
		sub.monitorInherited = r.monitorInherited
		// And it is that fork for the group it is in, too: see
		// Process.isTheElement (#7332).
		sub.elementIsTheParentheses = true
	}
	release := releaseFds[i]
	// And its hold on the tables it shares with this shell, which the
	// element is done reading by then. See sharedtable.go.
	releaseFds[i] = func() { release(); releaseAnchor(); sub.releaseSharedTables() }
	// A pipeline element is a subshell whose trap listing survives in a
	// different pair of shells than `( … )` does, so the boundary says
	// what kind it is.
	sub.retagTrapBoundary(loneTrapBoundary(trapContextPipeline, loneCommandIn(p.Cmds[i], "trap")))
	// And in the dialect whose element keeps the parent's traps working
	// rather than only listed, the handlers come back (#7327).
	sub.keepTheParentsTraps(r, p.Cmds[i])
	// And a different question again for the job table, which one
	// dialect answers by the *shape* of the element: `jobs -p | cat`
	// lists the parent's jobs there and `{ jobs -p; } | cat` does not.
	sub.inheritJobsFor(pipelineJobBoundary(p.Cmds[i]), loneCommandIn(p.Cmds[i], "jobs"))
	// And whether the element is parentheses, which is a different
	// question again from the two above: `( … ) | cat` numbers a job it
	// starts from two and `{ … } | cat` from one, so this is keyed on
	// the node and not on the element being a subshell at all. See
	// Runner.runAsItsOwnJob.
	if _, paren := p.Cmds[i].(*syntax.Subshell); paren {
		sub.runAsItsOwnJob(r)
	} else {
		// Any other element is a fork with its own reading of the
		// numbers. See Runner.runAsAForkedBody (#5321).
		sub.runAsAForkedBody(r, p.Cmds[i])
	}
	// Each element is its own job component, so the copy running it
	// names it rather than inheriting whatever the shell last ran.
	sub.killed, sub.elementCmd = p.Cmds[i], p.Cmds[i]
	// And, where its fork would exec the program it ends on, which
	// programs those are. Read directly rather than asked, because it is
	// read for every pipeline; see Semantics.APipelineElementExecsItsTail.
	sub.elementTails = nil
	if i != n-1 && r.sem().APipelineElementExecsItsTail == Yes {
		sub.elementTails = tailsOfABody(p.Cmds[i])
	}
	// And, where the pipeline is a job's whole body, the last element's
	// fork is the job's: a program it would exec is the job, and any
	// other it runs is a child it reports. See jobbodykilled.go (#7653).
	sub.jobsLastElement = i == n-1 && p == r.jobsPipeline
	if sub.jobsLastElement {
		sub.jobTails = r.tailsOfAJobsCommand(p.Cmds[i])
	}
	// And the last one is a pipeline's last element, which one answer
	// about a held interrupt reads. See unforkeddeath.go.
	sub.runningAPipelinesLastElement = i == n-1
	// And whether `set -e` stands live around the last, for what a
	// death a `( … )` there sends the shell shows. See
	// Runner.copysSelfAimedDeathShows.
	if !r.inSubshell {
		sub.copyUnderErrexit = i == n-1 && r.errexit && r.tested == 0
	}
	// And the last element of a pipeline a `( … )` body runs is that
	// body still, as far as an interrupt it holds goes. See
	// holdingInterrupts (#7673).
	sub.inParensBody = i == n-1 && r.inParensBody && !r.midPipeline
	// And which pipeline that is, with the signals this shell traps,
	// for the dialect whose notice for the element's own death reads
	// them. See Runner.diedAsTheLastElement (#7597).
	sub.lastElementOf, sub.shellTrapsAtTheElement = nil, 0
	if dg := r.diag(); i == n-1 && (dg.KilledCommandNoticeForATrappedSignal != "" || dg.KilledPipelineJobRow != "") {
		sub.lastElementOf, sub.shellTrapsAtTheElement = p, r.trappedSignals()
	}
	// And a record of how the element itself ends, for the dialect that
	// lists the whole pipeline when its last element's death ends it.
	// See killedpipeline.go (#7575).
	sub.elementEnd = nil
	if r.diag().KilledPipelineJobRow != "" {
		sub.elementEnd = &pipelineElementEnd{}
	}
	// And, where the shell keeps the last element, the list a program
	// that element runs holds its notice on — the shell's own, which this
	// copy stands in for. See lastpipenotice.go (#7617).
	sub.lastpipeHeld = nil
	if i == n-1 && r.keepsTheLastElementForNotices() {
		sub.lastpipeHeld, sub.lastpipeDepth = r.ownHeldNotices(), sub.subshellDepth
	}
	// Every element but the first is drawn as inside the pipe. See
	// openruntime.go.
	if i > 0 {
		sub.openRun = r.openRunWith("|")
		// And reads a zero `$?`, in the dialect whose later elements do.
		// See Semantics.LaterPipelineElementsReadAZeroStatus.
		if r.sem().LaterPipelineElementsReadAZeroStatus == Yes {
			sub.status = 0
		}
	}
	// And the element fires no DEBUG trap of its own where the pipeline
	// has already fired for it, which is the half of that rule a dialect
	// carrying the trap into a subshell would otherwise double.
	sub.elementFired = fired
	if gates != nil {
		if i > 0 {
			sub.traceWait = gates[i-1]
		}
		sub.traceDone, sub.traceOnce = gates[i], &sync.Once{}
	}
	sub.Stderr = sharedErr
	sub.Stdout = sharedOut
	if i != n-1 {
		// Not the element whose status the pipeline reports, which is
		// what decides whether a signal that ends it is remarked on.
		sub.midPipeline = true
		// Only the last element is the job. A backgrounded pipeline is
		// one job with one pid, and bash and zsh both report the *last*
		// element's — `sleep 1 | cat &` sets `$!` to the `cat`. Every
		// element carrying the job meant every element writing the same
		// Job.PID from its own goroutine: a data race, and wrong for all
		// but one of them.
		sub.bg = nil
	}
	if readers[i] != nil {
		// What the pipe replaced is kept, because one dialect's process
		// substitutions read it rather than the pipe. See
		// Runner.shellStdin for the whole of why, and procSub for the
		// axis that decides whether anything looks.
		sub.shellStdin = r.stdin()
		sub.Stdin = readers[i]
	}
	if writers[i] != nil {
		// A pipe end is this element's alone, so it needs no guard.
		sub.Stdout = writers[i]
		sub.pipeMultio.out = writers[i]
	}
	if readers[i] != nil {
		sub.pipeMultio.in = readers[i]
	}
	if tail != nil && i < n-1 {
		// The process ksh93 forks for it is one a signal sent to the
		// shell never reaches. See Runner.leftByItsPipeline.
		sub.leftByItsPipeline = true
		// An element the pipeline may leave running holds its own copy
		// of its error stream, as the process ksh93 forks for it does.
		// What it writes after it has been left then still reaches a
		// file a redirection around the pipeline has closed since, and
		// a reader waiting for that stream to end waits for it: `{ {
		// sleep 0.3; echo first >&2; } | :; echo after; } 2>&1 | cat`
		// is `after`, `first` in ksh93u+. Its input and the rest of its
		// table are already copies; see ownDescriptors. A copy that
		// could not be made leaves the element sharing the shell's, and
		// the pipeline then waits for it.
		if out, release, ok := sub.ownWritingSubstOutput(sharedErr); ok {
			sub.Stderr = out
			held := releaseFds[i]
			releaseFds[i] = func() { held(); release() }
		} else if _, discard := sharedErr.(closedFd); !discard && sharedErr != io.Discard {
			tail.shared = true
		}
	}
	if timing != nil {
		// The element's externals bill its own slot, wherever inside
		// it they run — the clone hands the pointer down.
		sub.elemCPU = &timing.elems[i].cpu
		// A copy of the shell is a process of its own in the shell
		// this layout was measured from, whatever it runs.
		timing.elems[i].forked = true
	}
	subs[i] = sub
}

// lastElementRunsHere answers where the last element of a pipeline goes: the
// dialect's standing answer, unless this session asked for the other one.
//
// The switch is checked first and short-circuits the question, so a shell
// whose dialect keeps the last element in a subshell — which is the only shell
// in the panel that has a name for asking — does not report an unanswered axis
// for a pipeline it is about to run in line. See
// Runner.KeepsLastPipelineElement for what the name is and what it measures.
//
// The monitor is read here rather than at the setter because the two arrive in
// either order. Measured in bash 5.3.15: `shopt -s lastpipe; set -m` answers
// `[]` and `shopt -s lastpipe; set -m; set +m` answers `[hi]`, so it is the
// monitor's state at the pipeline that decides and not its state when the
// option was written.
func (r *Runner) lastElementRunsHere() bool {
	if r.keepsLastPipelineElement && !r.monitor {
		return true
	}
	return r.ask(r.sem().LastPipelineElementInCurrentShell,
		"the last pipeline element running in the current shell")
}

// lastElementIsObservable reports whether running a command in the current
// shell rather than in a subshell could be seen from outside the pipeline.
//
// An external command has its own process either way, so the axis makes no
// difference to it and nothing is asked. A builtin, a function or a brace
// group can assign a variable or change the directory, and there the answer
// shows.
func (r *Runner) lastElementIsObservable(c syntax.Command) bool {
	switch x := c.(type) {
	case *syntax.SimpleCmd:
		args := r.afterPrecommands(x.Args)
		if len(args) == 0 {
			// Assignments with no command name, which persist by definition.
			return len(x.Assigns) > 0
		}
		name := literalName(args[0])
		if name == "" {
			// Not a plain literal, so it could expand to anything; assume it
			// matters rather than quietly picking a side.
			return true
		}
		if _, ok := r.funcs[name]; ok {
			return true
		}
		_, isBuiltin := r.lookupBuiltin(name)
		return isBuiltin
	case *syntax.Subshell:
		// Explicitly a subshell already, so the axis changes nothing.
		return false
	case nil:
		return false
	}
	// A group, loop, conditional or case: all of them can assign.
	return true
}

// literalName reports a word's text when it is a single unquoted literal, and
// "" when it is anything an expansion could change.
func literalName(w *syntax.Word) string {
	if w == nil || len(w.Spans) != 1 {
		return ""
	}
	s := w.Spans[0]
	if s.Kind != syntax.Literal || s.Quoting != syntax.Unquoted {
		return ""
	}
	return s.Value
}

// substitutedSignalStatus is what a pipeline reports for an element pipefail
// chose over its last one, where that element died of a signal.
//
// The status a signal death produces is the shell's own — 128 or 256 plus the
// number, see signalDeathStatus — and one shell in the panel does not use it
// here. Measured, its `set -o pipefail` reports 13 for SIGPIPE and 15 for
// SIGTERM where the same death anywhere else in that shell reports 269 and
// 271: a foreground command, a subshell, a command substitution, a `wait` and
// the pipeline's *last* element all keep the ordinary encoding.
//
// So this is about the substitution and not about pipelines or about signals
// in general, which is why it is its own axis rather than a second reading of
// the one that chooses the base. An ordinary non-zero exit is substituted
// unchanged everywhere, so a signal is the whole of the difference.
func (r *Runner) substitutedSignalStatus(st int, sig syscall.Signal) int {
	if sig == 0 {
		return st
	}
	if r.ask(r.sem().PipefailSubstitutesTheBareSignal,
		"the status pipefail substitutes for an element a signal killed") {
		return int(sig)
	}
	if r.sem().PipefailSubstitutesTheBareSignal == Unspecified {
		// The refusal is the answer, and ask has already chosen the status
		// that goes with it. Reporting the element's own here would let a
		// core with no dialect quietly pick one of the two conventions.
		return r.status
	}
	return st
}
