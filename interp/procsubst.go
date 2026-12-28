// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/blairham/sh/syntax"
)

// Process substitution: a command run with one end of a pipe, expanding to a
// path the other end can be opened by.
//
// It is the last of the core language — docs/spec/core.md has named it since
// before there was code to refuse it — and the reason it waited is that it is
// plumbing rather than grammar. A word that expands to text needs nothing from
// the process; a word that expands to a path is a promise that something can
// open that path, and keeping it reaches out of expansion entirely.
//
// The inner command runs concurrently, and that is not an optimization. Its
// output goes into a pipe whose buffer is finite, so running it to completion
// first would deadlock on anything longer than that buffer — which is most
// things worth substituting.
//
// The path is `/dev/fd/N`, which is what every shell in the panel that has the
// construct hands the command. It was a named pipe under `$TMPDIR` until
// #2893, and newProcSubPipe carries both why that was wrong and why the
// reasoning that chose it — close-on-exec, and the leak that clearing it makes
// — did not have to be answered by a FIFO after all.
//
// # The third spelling, which is a file
//
// `=(cmd)` is the same construct with a *regular file* where the other two
// have a pipe, and everything that differs follows from that one change. The
// command runs to completion first, because there is no reader to deadlock
// against and nothing to overlap with: measured 2026-09-11 on zsh 5.9.2,
// `wc -c < =(head -c 200000 /dev/zero)` answers 200000 where the same
// through a pipe would fill it. What the word names is then seekable and
// reopenable, which is the whole reason to have it — `diff =(a) =(b)` seeks,
// `vi =(cmd)` opens — and is why a pipe will not do.
//
// The body's status is discarded: `cat =(false)` and `cat =(exit 7)` are
// both 0 there, and `=(nosuchcmd)` prints the diagnostic and still hands over
// the path of an empty file. So is `=()` itself, which is a valid file of
// zero bytes.
//
// The lifetime is the pipe's lifetime exactly — removeProcSubs, at the end
// of the command that named it. `f==(echo hi); cat $f` is `No such file or
// directory` there, so the file is recorded in the same list the pipes are
// and needs no second mechanism.

// procSub runs the inner command and returns the path the word becomes: a
// pipe for `<(cmd)` and `>(cmd)`, a file already holding the output for
// `=(cmd)`.
func (r *Runner) procSub(ctx context.Context, span syntax.Span) (string, bool) {
	kind := span.Kind
	// A body of its own is a lexing level of its own, exactly as a command
	// substitution's is: what the text around `<( … )` left open is not open
	// inside it, and a refusal in there is quoted from the `<(` and not from
	// whatever the enclosing word had. Pushed before the clone, so the shell
	// that runs the body carries the level it was entered at. See substLevel
	// (#3355).
	defer r.atFreshSubstLevel(span).undo()
	f, ok := r.substBody(span)
	if !ok {
		return "", false
	}
	if kind == syntax.ProcSubstFile {
		return r.procSubToFile(ctx, f, span)
	}
	// Counted before anything can fail, on the box every shell in the tree
	// shares. Nothing in the run reads it — the number is not in the path any
	// more — but it is the only evidence a substitution happened at all where
	// the path is one nobody opens: a `<(:)` in a pattern or a condition
	// expands, is compared against, and never starts its command. See
	// Runner.PipesMadeForTest.
	r.procSubHomeBox().seq.Add(1)
	r.holdForTheFirstSubstitution()
	ends, err := newProcSubPipe(kind == syntax.ProcSubstOut, r.procSubFdDir(),
		r.substEndCandidates(), r.substFdView(), r.writingEndStepsOverTheReadingEnd(kind))
	if err != nil {
		r.diagf("%v\n", err)
		r.expandErr = true
		return "", false
	}
	// The shell's own end of the pipe is an open and is recorded as one. It
	// is not put to the gate, and that is the recognition #941 asked for:
	// this end is the shell's own scaffolding, on the same side of the line
	// as the pipe it is half of. See ownPipe, which carries the argument and
	// which the two other places an open of this path can happen consult.
	action := r.act(Action{Kind: ActionOpen, Path: ends.path, Write: kind != syntax.ProcSubstOut})

	sub, releaseFds := r.substRunner(span)
	// Including this substitution's own end, which is the one the nesting is
	// about and the one substRunner cannot see: procSubs does not hold this
	// pipe until the entry below is made.
	sub.releasedSubstFds = append(sub.releasedSubstFds, int(ends.child.Fd()))
	if kind == syntax.ProcSubstOut {
		// The body's own, on the terms substRunner gives for its stderr: the
		// same lock and the same destination, sealable where the shell's is
		// not. This direction is joined at the command or at the end of the
		// scope that owns the stream, so the seal is never what stops it —
		// it is marked for the reason substRunner prepares all three
		// spellings alike, so that a stream rule does not hold for two of
		// them and read as an accident to whoever arrives next.
		sub.Stdout = bodyWriter(r.Stdout)
	}
	// And held by the body as its own, where it is a descriptor: the body is
	// a process holding its standard output in every shell that forks it,
	// and a stream shared with this shell is closed under the body the
	// moment the command's redirections are undone. See
	// Runner.ownWritingSubstOutput, which carries the measurements (#6526).
	releaseOut, ownsOut := func() {}, false
	if kind == syntax.ProcSubstOut {
		sub.Stdout, releaseOut, ownsOut = sub.ownWritingSubstOutput(sub.Stdout)
	}
	// The end this shell keeps is counted rather than closed on the body's
	// return, and the count starts at one for the body itself. What else can
	// join it, and why the body is not always the last, is in substEnd.
	keep := &substEnd{held: 1, anchor: newProcAnchor(r.ProcessAnchor, r.anchorSpares), done: make(chan struct{})}
	sub.pipeEnd = keep
	// And the same field every other forked body answers from. The anchor
	// lives on the count rather than on the runner because *this* body's
	// group outlives the body — a job it backgrounded holds it — which is
	// the one lifetime of the five that is not the body's own run. See
	// Runner.anchorForkedBody for the other four.
	sub.bodyAnchor = keep.anchor
	// The process is the body's and not the family's: a job the body
	// backgrounds is a process of its own, given one where it is started, so
	// this one ends with the body's run. See Process.
	exitBody := sub.forkProcess()
	// And what a real shell forks it as, which under the monitor is a group
	// of its own in one dialect and not in the others. Read rather than
	// asked: see jobgroupsignal.go (#7306).
	sub.process.job = aProcessSubstitution
	// And it is that process a copy of the body reaches through the group
	// id, not the group's lifetime. See selfkillbody.go.
	sub.process.anchor = keep.anchor

	// And where its *output* goes, for the dialect that does not wait for the
	// body: held rather than written straight through, unless the body holds
	// a descriptor of its own to write into. See procSubPipe.captured.
	var captured *capturedBody
	if kind == syntax.ProcSubstOut && !ownsOut && r.sem().WritingSubstitutionIsWaitedForAtTheCommand != Yes {
		captured = &capturedBody{to: sub.Stdout}
		sub.Stdout = &captured.buf
	}

	// Which stream the shell's end is depends only on the direction, and
	// both are in hand before the body starts. That is the whole of what
	// changed with the FIFO: neither end has to wait for the other to be
	// opened, so neither direction needs a goroutine to open one on and
	// there is no shape where nobody ever arrives. See newProcSubPipe.
	if kind == syntax.ProcSubstOut {
		// `>(cmd)` reads the command's input out of the pipe, and the body
		// is what reads it.
		sub.Stdin = ends.shell
	} else {
		// `<(cmd)` writes the body's output into the pipe.
		sub.Stdout = ends.shell
	}
	keep.opened(ends.shell, ends.shellCopy)

	// The body forked before this one is released here, which is the first of
	// the two points the measured order asks for. Before the signal for *this*
	// body is made, so that a command with one substitution releases nothing.
	// See interp/procsubtracestart.go.
	began := r.newBodyTraceStart(kind != syntax.ProcSubstOut)
	if began != nil {
		r.releasePreviousBodyTrace()
	}
	sub.bodyTraceStart = began

	job := r.procSubJob()
	status := internalErrorStatus
	r.spawn(func() {
		// Held until the parent has reached a point where letting this body
		// run cannot race the order its lines arrive in — and, just as
		// importantly, cannot deadlock: the release is taken before the
		// command's redirections are applied, so nothing has opened or read
		// this pipe yet.
		began.wait()
		// Through the clone, which this goroutine owns: the record of
		// the open that the gate already allowed.
		sub.emit(ctx, Event{Kind: EventAccess, Action: action})
		var err error
		if status, err = sub.Run(ctx, f); err != nil {
			sub.diagf("%v\n", err)
		}
	}, func() {
		// The body's process has ended, however the goroutine did.
		exitBody()
		// A fork of this shell has ended, whether or not it was given a job to
		// be named by: bash forks for a process substitution's body and reaps
		// it like any other child. Measured 2026-09-23, `trap 'echo C' CHLD;
		// cat <(echo x)` fires twice there — once for the `cat` and once for
		// the body — where this fired once. See Runner.childReaped — and
		// Runner.jobReaped, which is what a nil job here means and why the
		// arrival goes on the list inside the finish rather than after it.
		r.jobReaped(job, status, 0)
		// However the goroutine ended: this end closing is the end-of-file
		// the far side is waiting for — the command's, for `<(cmd)`, and the
		// body's own reader for `>(cmd)` — and skipping it would leave
		// somebody waiting for one that is never coming.
		//
		// Through the count rather than straight at the descriptor, because
		// the body is not always the last to want it: a job the body
		// backgrounded holds this same end and outlives the return. See
		// substEnd.
		keep.letGo()
		// A body that traced nothing has still begun and ended, and nobody
		// may be left waiting for a line that is not coming — an empty body
		// is the shape.
		began.mark()
		// And the copies of the table this body was given, on the same
		// terms and released by the same hand — see ownDescriptors — with
		// the copy of its output beside them.
		releaseFds()
		releaseOut()
	})

	// The body travels with the path for `>(cmd)` only, because that is the
	// direction whose body writes into the shell's own output rather than
	// into the pipe — see removeProcSubs for what the command that named it
	// waits for and why.
	var body <-chan struct{}
	if kind == syntax.ProcSubstOut {
		body = keep.finished()
	}
	// What the pipe *is*, taken before anything can close an end of it: a
	// descriptor the script takes onto the same pipe later is recognized by
	// this rather than by the path, because the number in the path is reused.
	// See descriptorsOnto. A stat that will not answer leaves it nil, which
	// reads as "no descriptor of ours is on it" — the answer that waits for
	// the body at the command rather than deferring it to the end of the
	// shell.
	ident, _ := ends.child.Stat()
	r.procSubs = append(r.procSubs, procSubPipe{
		path: ends.path, real: ends.real, fd: ends.fd, ident: ident, hold: ends.child,
		body: body, captured: captured, keep: keep, began: began, claim: ends.claim,
		commandWrites: kind == syntax.ProcSubstOut,
	})
	return ends.path, true
}

// capturedBody holds what a writing substitution's body wrote until the join
// that delivers it. See procSubPipe.captured for why it is held at all.
type capturedBody struct {
	buf bytes.Buffer
	to  io.Writer
}

// substBody parses a substitution's inner source.
//
// One reader for all three spellings, because the body is a program in each
// of them and a parse failure is reported the same way: the word produces
// nothing and the expansion is in error.
func (r *Runner) substBody(span syntax.Span) (*syntax.File, bool) {
	// The text is a substitution's body, already cut out of the script it came
	// from, which is the same thing Runner.readSubstBody tells the read that
	// runs a `$( )` body — and it is what stops a body refused inside *this*
	// text settling the read of it, where what a shell complains about is the
	// construct around it. Told here because this is the other reader of a
	// body and the two must not disagree: without it, `cat <(v=$(for))` lost
	// the complaint about the process substitution and kept only the inner
	// one's. See syntax.Parser.InsideASubstitution.
	sub := syntax.NewParser(r.substSource(span), r.bodyDialect(span))
	sub.InsideASubstitution()
	f, perr := sub.Parse(), sub.Err()
	if perr != nil {
		r.diagf("%s\n", r.diag().ParseFailure(perr))
		r.expandErr = true
		return nil, false
	}
	return f, true
}

// substRunner is the shell a substitution's body runs in, prepared the same
// way for every spelling of the construct.
//
// **One helper rather than one per spelling**, and that is the whole reason
// it exists: each line below was a bug once, and a second copy of this
// preparation is a second place for the next fix to miss. The terminal hook
// is the sharpest of them — #1830 is three weeks old — and a file-writing
// body that had been given its own clone would have taken the terminal again
// with nothing to say so.
func (r *Runner) substRunner(span syntax.Span) (*Runner, func()) {
	kind := span.Kind
	// The body is a fork, which needs a command substitution's output as a
	// descriptor where it is made inside one — and keeps what that
	// substitution holds, which is why the clone below carries it on. See
	// bodyOutput.
	r.needsBodyOutput()
	sub := r.clone()
	// And a process, so its subshells count from none. See subshellcount.go.
	sub.countAsAFork(r)
	// The body is parsed on its own and counts from one, and the script it
	// was written in did not start there: `cat <(echo $LINENO)` on line 3 is
	// 3 in bash 5.3.20, zsh 5.9.2 and ksh93u+, and was 1 here in every
	// dialect. The same offset a command substitution's body carries — see
	// Runner.lineBase.
	//
	// **Here rather than at the two call sites**, which is what #5085 was:
	// the pipe spellings set it and the file spelling did not, so
	// `cat =(print -r -- $LINENO)` on line 2 answered 1 where `<( … )` on
	// the same line answered 2. It is not only `$LINENO` — a diagnostic from
	// the body names the line, and a function *defined* in there records it
	// as its origin, so the one missing assignment moved three readings at
	// once. This helper exists because the spellings must not be fixable
	// apart (#1933) and the offset is the second thing to have been fixed
	// apart in it.
	sub.lineBase = r.spanLineBase(span)
	// And one level of indirection, the same one a command substitution's
	// body is given: the body is text read again, which is what the level
	// counts. Measured on bash 5.3.20, `-c` and from a file, `set -x; :
	// <(true)` traces the body at `++ true`, `: $(: <(true))` at `+++ true`,
	// and `: <(: <(true))` at `+++ true` again, where every one of them was
	// one `+` short here (#6736). See Runner.tracePrefixDepth.
	sub.indirection = r.indirection + 1
	// A redirection target's body renders its trace lines and writes them
	// nowhere, which is the reference's answer and is about the substitution's
	// place rather than its direction. The mark itself does not travel with
	// the body: what travels is the sink, so a substitution nested inside such
	// a body is silent for the same reason rather than by being a target
	// itself. See interp/redirsubsttrace.go.
	if r.bodyTraceIsDiscarded() {
		sub.traceSink = discardedTrace
	}
	sub.redirectTargetWord = false
	// A substitution's body is not handed the enclosing commands' ends,
	// which clone gave it: the body of a second `>(cmd)` holding the first
	// one's writing end in every command it runs is the `tee >(cat)` hang
	// newProcSubPipe exists to rule out.
	sub.enclosingProcSubs = nil
	// And their *numbers* come free with them, which is the same statement
	// made to the allocator rather than to childFiles. bash runs the body in
	// a fork and closes the ends there, so a substitution nested inside one
	// finds the outer's number free and takes it; here the fork is a clone
	// and the descriptor is still open in the one table there is, so the
	// release is recorded. See Runner.releasedSubstFds (#4119).
	sub.releasedSubstFds = r.bodyReleasedFds()
	// And none of the numbers the shell holds for its own plumbing: the fork
	// into a substitution's body closes them all, the pipes' reading ends
	// with the saved copies. See heldnumbers.go. Not a command
	// substitution's, which bodyOutput carries past this.
	sub.heldNumbers = nil
	// And the shell's own input, which is what the zsh base steps over: the
	// fork into the body has closed it, so allocation there starts at 10.
	// See Runner.firstAllocatedDescriptor (#6504).
	sub.shellInputClosed = true
	sub.inheritJobs(jobBoundarySubstitution)
	// A substitution's body is parentheses too as far as job numbering is
	// concerned — measured, `$( … )`, a backquoted substitution and
	// `<( … )` all number a job they start from two. See
	// Runner.runAsItsOwnJob.
	sub.runAsItsOwnJob(r)
	// And one entry on the stack of what the shell is inside, which is a
	// **different** entry for each of the three spellings: the shell being
	// modeled has a word apiece, measured 2026-09-27, so the kind this
	// helper was already given decides it. Pushed onto the clone for the
	// reason a command substitution's is — the body runs there and the
	// entry ends with it. See interp/evalcontext.go.
	switch kind {
	case syntax.ProcSubstIn:
		sub.pushEvalContext(EvalContextProcessSubstitutionRead)
	case syntax.ProcSubstOut:
		sub.pushEvalContext(EvalContextProcessSubstitutionWrite)
	case syntax.ProcSubstFile:
		sub.pushEvalContext(EvalContextTempFileSubstitution)
	}
	// **Which input the body reads is one question, asked once.** `<(cmd)`
	// and `=(cmd)` keep what this chooses; `>(cmd)` replaces it in procSub
	// with the reading end of its own pipe, which is what that spelling *is*
	// and is why it cannot observe the axis. Deciding it here rather than in
	// each branch is the point of this helper — #1933 was filed before the
	// file form landed precisely so the two could not be fixed apart.
	//
	// Before the copy below rather than after, because the copy is what makes
	// the chosen stream the body's own: the input a `<(cmd)` inside a
	// pipeline element inherits is that element's pipe, and the pipeline
	// closes it when the element finishes (#2144). `>(cmd)` inherits nothing
	// to copy — procSub hands it the pipe, whose lifetime substEnd counts —
	// so it is emptied here rather than left pointing at a stream the body
	// will never read.
	if kind == syntax.ProcSubstOut {
		sub.Stdin = nil
	} else {
		sub.Stdin = r.substStdin()
	}
	// The body runs beside the command that named it, so the descriptors it
	// inherited are its own copies rather than the shell's — the half of a
	// fork that a goroutine does not get. Released by whoever spawned it;
	// see ownDescriptors, which carries the measurement (#2116).
	//
	// Here rather than in each branch for this helper's stated reason: the
	// file spelling runs to completion with the shell waiting, so it races
	// with nobody and needs no copy — and a preparation written out per
	// spelling is the next fix one of them misses.
	releaseFds := sub.ownDescriptors()
	// And the record itself does not cross: the body is a shell of its own,
	// whose Stdin is now whatever it is going to read, so nothing inside it
	// is still waiting for a pipe to be installed.
	sub.shellStdin = nil
	// **A substitution's body never takes the terminal.** The shell hands the
	// terminal to a command it is *waiting for*, so that ^C and ^Z reach the
	// command rather than the shell — see runWatched. A substitution's body
	// is not one: it runs beside the command that named it, on a goroutine,
	// and the shell carries on. Leaving the hook in place made it one anyway,
	// and the body then held the terminal for as long as its command lived.
	//
	// What that cost was a session. `exec {fd}< <(sleep 60)` in a startup
	// file put `sleep`'s process group in front, and the shell's own group
	// was a background one from that moment: a shell reading its terminal
	// from a background group is sent SIGTTIN, which a shell ignores, and an
	// ignored SIGTTIN turns the read into EIO. So the first read after the
	// prompt failed with `read /dev/stdin: input/output error` and the
	// session ended — measured through a pseudo-terminal with the shell in a
	// session of its own, where real zsh 5.9.2 answers every line typed. It
	// reproduces with the substitution alone; nothing else in the startup
	// file is needed, which is why #1759 saw it from a watcher that never
	// fired. A body whose command is quick — `<(echo hi)` — hid it, because
	// the terminal came back before the prompt was read.
	//
	// nil rather than a flag on the clone, because the hook *is* the
	// question: a Runner with nowhere to send the terminal is a Runner that
	// does not send it, which is already what a script and a pipeline get.
	// A background job reaches the same place by a different road — `r.bg`
	// takes it down a branch that never asks — and a coprocess with it.
	sub.Foreground = nil
	// The one boundary no shell's `trap` sees across: even the dialect that
	// keeps the parent's listing everywhere else lists nothing in
	// `<(trap)` — measured, `cat <(trap)` prints nothing in all three
	// shells that have the construct.
	sub.trapsModified()
	// A substitution runs beside the command that names it, so it shares the
	// caller's streams the way a background job does — and needs the same
	// guard for the same reason: an io.Writer carries no promise of being
	// safe to write from two places, and the shell is what created the
	// concurrency.
	//
	// Both sides, which is background()'s rule and is here for the reason it
	// gives: a lock one party takes and the other does not excludes nothing,
	// and the shell that named the substitution is the other party. It left
	// the shell writing raw — and a *child* of the shell too, because os/exec
	// copies into a writer that is not a file on a goroutine of its own, with
	// no share of this lock. `cat <(cmd)` raced on exactly that, and
	// bytes.Buffer grows before it reads, so a child that writes nothing at
	// all raced as well. That was #735.
	//
	// It costs nothing to wrap what is already a pipe: lockWriter leaves an
	// *os.File alone, so a shell whose streams are files hands its children
	// the descriptors, and one whose streams are not was giving them pipes
	// either way.
	//
	// Both *streams*, not only the shared one, and that is the same argument
	// again: an embedder may hand one writer to Stdout and Stderr both, so
	// the substitution's diagnostic and the outer command's output are the
	// same object. Guarding only stderr left `cat <(cmd)` racing on the
	// stdout the shell had not wrapped — one mutex covers both streams for
	// exactly this reason; see lockedWriter.
	//
	// The file spelling shares the guard although it runs the body to
	// completion and races with nobody: what it costs is a wrapper the
	// *os.File case does not even take, and a stream rule that held for two
	// of three spellings would be read as an accident by whoever arrives
	// next.
	//
	// The body's writer is a *sibling* of the shell's rather than the same
	// object, which is the one thing here that is not #735's arrangement.
	// They share the lock and the destination, so the exclusion is exactly
	// as it was; what the split buys is that the body's can be sealed when
	// the shell ends and the shell's cannot. See bodyWriter and
	// streamseal.go.
	r.Stderr, r.Stdout = r.lockedStderr(), r.lockedStdout()
	sub.Stderr = bodyWriter(r.Stderr)
	// And the body's hold on the tables it shares with this shell, given
	// back by the same hand once the body has run. See sharedtable.go.
	return sub, func() { releaseFds(); sub.releaseSharedTables() }
}

// substStdin is the stream a substitution's body reads, guarded.
//
// Two questions in one place. **Which stream**: the input of the command the
// word stands in, or the input of the *shell*. They are the same stream
// everywhere but one — inside a pipeline element, whose input is the pipe —
// which is why `cat <(cat)` cannot tell them apart and
// `printf "PIPE\n" | cat <(cat)` can. The panel splits there, so it is an
// axis and not a correction; see
// Semantics.ProcessSubstitutionBodyReadsTheShellsInput for the measurements
// and for what bounds it.
//
// Asked only where the two differ, which is what shellStdin being nil says.
// An axis asked on the common path is an axis every script pays for and that
// no dialect can leave unanswered — and here it would refuse `cat <(cat)` in
// a Runner built without a preset, for a disagreement that snippet is not in.
//
// **Guarded**: the shell and the command it named may read one stream at the
// same time, which is the third stream needing what the other two have — and
// it needs it in both directions, because a lock one party takes and the
// other does not excludes nothing. os/exec copies from a reader that is not a
// file on a goroutine of its own, so `cat <(exec /bin/echo sub)` with a
// caller-supplied reader had two of those copying out of one io.Reader, which
// the race detector reports inside strings.Reader.
//
// The guard is written back where it came from, so that the shell's own reads
// take it too and a second substitution in the same command finds it already
// there rather than wrapping it again — `cat <(cat) <(cat)` is what a second
// wrapper over one mutex would stop on, since a sync.Mutex is not reentrant.
func (r *Runner) substStdin() io.Reader {
	if r.shellStdin != nil && r.ask(r.sem().ProcessSubstitutionBodyReadsTheShellsInput,
		"a process substitution's body reading the shell's input rather than the command's") {
		r.shellStdin = r.lockReader(r.shellStdin)
		return r.shellStdin
	}
	r.Stdin = r.lockedStdin()
	return r.Stdin
}

// procSubToFile runs the body to completion with its output in a regular
// file, and returns that file's path.
//
// No goroutine and no waiting on anybody, which is the difference the
// construct exists for: the reader opens a finished file rather than one end
// of a pipe, so it may seek in it, reopen it, and read it more than once. The
// deadlock the pipe forms cannot arise — measured 2026-09-11, `wc -c < =(head
// -c 200000 /dev/zero)` is 200000 in zsh 5.9.2 — because nothing is waiting
// for the shell while the shell waits for the body.
//
// The body's status is dropped on the floor, which is measured rather than an
// omission: `cat =(false)`, `cat =(exit 7)` and `echo =(nosuchcmd-xyz)` are
// all status 0 there, the last one after printing its diagnostic. A word
// expands to a path or it fails to expand at all, and a command that ran and
// failed still wrote the file it was given.
func (r *Runner) procSubToFile(ctx context.Context, body *syntax.File, span syntax.Span) (string, bool) {
	// This spelling runs its body where it stands, so a reading body forked
	// before it must be let go first or its lines would arrive behind ones
	// written after it. The same release the next *pipe* body's fork takes,
	// and it is a release point for the same reason: something else is about
	// to write trace lines. Measured — `: <(print A) =(print B)` is
	// `print A`, `print B`, then the command's line in the reference. See
	// interp/procsubtracestart.go.
	r.releasePreviousBodyTrace()
	path, f, err := r.newSubstFile()
	if err != nil {
		r.diagf("%v\n", err)
		r.expandErr = true
		return "", false
	}
	// Recorded before anything is written to it, so that the file is removed
	// at the end of the command however the body ends — and so that ownPipe
	// recognizes the path while the command that named it runs. It is the
	// interpreter's own scaffolding on the same argument the pipe is; see
	// ownPipe.
	ident, _ := f.Stat()
	r.procSubs = append(r.procSubs, procSubPipe{path: path, file: true, ident: ident})
	action := r.act(Action{Kind: ActionOpen, Path: path, Write: true})

	sub, releaseFds := r.substRunner(span)
	defer releaseFds()
	sub.Stdout = f
	sub.emit(ctx, Event{Kind: EventAccess, Action: action})
	if _, err := sub.Run(ctx, body); err != nil {
		sub.diagf("%v\n", err)
	}
	// Closed before the path is handed over rather than left to the command
	// that named it: what makes this spelling usable is that the file is
	// *finished*, and a reader that opened it while the shell still held a
	// write end could see a short one.
	_ = f.Close()
	return path, true
}

// newSubstFile makes the regular file a `=(cmd)` writes into.
//
// In the directory the pipes go in, numbered from the same counter and for
// the same reasons — one directory per shell tree, removed by CleanUp,
// distinct names needed only within it. Sharing it is what keeps the file on
// the same side of the boundary the pipe is on: a script writes `=(cmd)` and
// can no more write this path than it can write a pipe's.
//
// 0600 and O_EXCL. The mode is measured — `ls -l =(echo hi)` reports
// `-rw-------` in zsh 5.9.2, which is also why naming one as a command is
// `permission denied` there rather than running it — and the exclusion is
// what makes a name this shell has not used before an error instead of a
// silent overwrite.
func (r *Runner) newSubstFile() (string, *os.File, error) {
	dir, err := r.procSubDir()
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(dir, "file"+strconv.FormatUint(r.procSubHomeBox().seq.Add(1), 10))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", nil, err
	}
	return path, f, nil
}

// procSubDirPrefix names the directory a shell puts a `=(cmd)`'s file in.
//
// A constant rather than a literal at the one place that makes the directory,
// because a second reader depends on it: the guard that fails a test run
// leaving a process holding one of these files finds it by this name in the
// command line, and a prefix that changed in one place and not the other would
// leave the guard quietly finding nothing. See internal/childguard.
//
// The name still says "procsub" although only the file spelling writes here
// now. It is what the guard matches on and what a person sweeping a temporary
// directory by hand would recognize, and the construct is the same one.
const procSubDirPrefix = "sh-procsub"

// ownPipe reports whether path names one of the pipes — or one of the files —
// this shell made for a process substitution in the command it is running.
//
// It is the recognition #941 asked for, and the rule it enforces is
// ActionOpen's own, quoted here because the pipe is the one thing the rule
// reached and stopped one line short of:
//
//	The scaffolding a process substitution stands on — the pipe itself, the
//	directory a `=(cmd)` writes its file in, their removal — is deliberately
//	outside the boundary: those paths are chosen by the interpreter, never by
//	the script, and gating them would let a policy refuse the mechanism while
//	believing it refused an access.
//
// The pipe is chosen by the interpreter too. A script writes `<(cmd)` and
// never writes `/dev/fd/11`; it cannot, because the number is the lowest one
// this shell had free when the word expanded. So a policy that refuses this
// open refuses `<(cmd)` itself, and there is nothing in the policy file that
// says so — an operator reads `default deny write` and gets a shell whose
// process substitutions have stopped working, with a diagnostic naming a path
// they have never seen.
//
// `=(cmd)`'s file is the same class and is in the same set. It is numbered by
// the same counter and removed by the same removeProcSubs at the end of the
// command that named it — so every sentence above is true of it word for word,
// and the only thing that differs is whether the path leads to a descriptor or
// to a finished file the interpreter chose a name for. Two sets would have
// been two answers to one question. Measured: that is 6 of the 1426 corpus cases under the
// containment posture, and every case in `make conformance-gated` that
// differed in more than the wording of a diagnostic.
//
// # What is not exempted, which is everything worth refusing
//
// The inner command is an ActionExec the gate is asked about, in the ordinary
// way and before it runs. It executes in a Runner of its own whose every
// access passes the gate, so `<(cat /etc/secret)` is refused at the read,
// where the rule about /etc can see it and name it. What crosses this pipe is
// that command's output and nothing else — no path is reached through it that
// was not reached, and recorded, on the other side.
//
// Nor does this stop being recorded. The open still reaches the event stream
// as an EventAccess naming the pipe, so an audit trail says the shell made
// one and when. This is the shape ActionInherit already has and is documented
// for: recorded always, asked never, because a veto there would be a promise
// the boundary cannot keep.
//
// # Why the set is the command's and not the shell's
//
// A pipe is in it from the moment the word expands until removeProcSubs takes
// it away, at the end of the command that named it — which is what keeps this
// from being an exemption a script could aim at. `p=$(echo <(true))` prints a
// path and then lets its command end, so the name it captured is in nothing
// and reaches nothing; `> "$p"` afterwards is an ordinary open of an ordinary
// path and the gate is asked about it. And clone() empties the set, so a
// subshell does not inherit its parent's exemptions.
//
// A descriptor number is reused, which the name of a file in a directory never
// was, so a path a script captured from an earlier command can name a *live*
// pipe again later. That is not an exemption widening: it is the same rule
// answering about the pipe that is there now, and it is what bash does with
// the same spelling for the same reason.
//
// Probes are deliberately not included. `[ -f <(cmd) ]` is a stat, refused
// quietly and answered the way a path that is not there is answered, so a
// policy hiding the temporary directory makes it false rather than making the
// construct fail — a wrong answer to a question nobody asks rather than a
// mechanism that stopped working. Widening the suppression to the loudest
// oracle the filesystem has, for that, is a trade this does not make.
// ownPipeDirection is the open flags a command's end of this command's own
// substitution pipe has: write-only for `>(cmd)`, read-only for `<(cmd)`.
// False for a path that is not one of them, and for `=(cmd)`'s regular file,
// which opens like any other file.
func (r *Runner) ownPipeDirection(path string) (int, bool) {
	for _, p := range r.procSubs {
		if p.path == path && !p.file {
			if p.commandWrites {
				return os.O_WRONLY, true
			}
			return os.O_RDONLY, true
		}
	}
	return 0, false
}

func (r *Runner) ownPipe(path string) bool {
	for _, p := range r.procSubs {
		if p.path == path {
			return true
		}
	}
	return false
}

// procSubDirs is the directory each shell makes for its named pipes, and the
// lock that keeps two goroutines from making two.
//
// On the Runner rather than a package variable, because a Runner is a shell
// and two of them in one program each want their own — the same reason the
// working directory is a field.
type procSubDirs struct {
	once sync.Once
	dir  string
	err  error
	// seq numbers the pipes inside dir. Here and not on the Runner because
	// the directory is here: distinct names are only needed within one
	// directory, and one directory is what a whole shell tree has.
	seq atomic.Uint64
}

func (r *Runner) procSubDir() (string, error) {
	home := r.procSubHomeBox()
	// Read out here rather than inside the closure: this runs on the
	// goroutine that is expanding the word, which is where every other read
	// of the variable table happens, and once.Do would otherwise be the one
	// place a second goroutine reads r.Vars.
	parent := r.tempHome()
	home.once.Do(func() {
		// An explicit parent, never MkdirTemp's empty one. Empty means
		// os.TempDir, which is os.Getenv("TMPDIR") wearing a different name
		// — the process's environment, read from inside the library, on the
		// live path of every substitution. It is the os.Getwd fallback the
		// glob path used to have, in a second place.
		//nolint:forbidigo // the parent is the Runner's, computed above; only MkdirTemp's empty-string form asks the process
		home.dir, home.err = os.MkdirTemp(parent, procSubDirPrefix)
	})
	return home.dir, home.err
}

// procSubHomeBox is the box the pipe directory goes in, made if this shell has
// not needed one yet.
//
// One box per shell *tree*, not per Runner, which is why clone asks for it
// too. A subshell copies the pointer, so parent and child name the same
// directory and the second one to want a pipe does not make a second
// directory — that is the property the once is there for.
//
// A clone taken before the box exists is where that broke. `( cat <(echo hi) )`
// cloned a nil pointer, the subshell then made a box of its own, and the
// parent finished knowing nothing about the directory in it: the one route
// that still leaked after Finish learned to clean up, because the shell doing
// the cleaning had never heard of what was left. Making the box on the way
// into clone is what keeps the two halves talking.
func (r *Runner) procSubHomeBox() *procSubDirs {
	if r.procSubHome == nil {
		r.procSubHome = &procSubDirs{}
	}
	return r.procSubHome
}

// tempHome is where this shell puts what it has to write to disk.
//
// TMPDIR through r.getVar, which is the Runner's own answer: its variables
// first and the environment its embedder handed in second. That is the same
// route `~` takes to HOME, and it is the only one that keeps two Runners in
// one program separable — an embedder that seeds Env decides where its
// shell's pipes go, and a script that assigns TMPDIR moves its own and
// nobody else's.
//
// Only `=(cmd)` reaches here now, and no shell in the panel exposes the
// question: zsh — the one shell with that spelling — reads TMPPREFIX and
// ignores TMPDIR. TMPPREFIX is a *process* variable a shell reads once at
// startup and this package may not read one at all, and a Runner an embedder
// gave a TMPDIR to is already saying where its scratch goes, so the spelling
// of the path stays ours and the library rule settles it: the answer belongs
// to the Runner. What is matched is what a script can observe about the file —
// that it is regular, that it is 0600, and that it is gone when the command
// that named it ends.
//
// The pipes used to live here too and no longer do (#2893). They were a named
// pipe because of Go's close-on-exec and nothing else, which made where they
// lived our decision rather than a compatibility question; the path is
// `/dev/fd/N` now, as it is in every shell in the panel, and there is nothing
// on disk to put anywhere.
//
// A relative TMPDIR is resolved against r.Dir rather than left for the
// operating system to resolve, because the directory the *process* happens
// to sit in is exactly the ambient state this is here to stop reading.
func (r *Runner) tempHome() string {
	dir, _ := r.getVar("TMPDIR")
	if dir == "" {
		// POSIX names /tmp as the directory that is there. A Runner built
		// with no Env at all — the zero value, which this package promises
		// is usable — still has to be able to make a pipe.
		return "/tmp"
	}
	if !filepath.IsAbs(dir) {
		return filepath.Join(r.workDir(), dir)
	}
	return dir
}

// procSubPipe is one substitution's path: the name a command was given, and —
// for `>(cmd)` only — the descriptor holding that pipe open until the command
// is done with it. See openFifoReadEnd.
//
// `=(cmd)`'s regular file is one of these too, with no descriptor to hold: it
// is finished before the path is handed over, and what the two forms share is
// the only thing this type is for — a path that the command which named it
// owns, and that goes away with it.
type procSubPipe struct {
	path string
	// commandWrites says the command that names the path writes into it —
	// `>(cmd)` — rather than reading from it. It is the direction a `<>`
	// takes where the dialect hands it the substitution's own end. See
	// Semantics.ReadWriteRedirectionTakesTheSubstitutionsEnd.
	commandWrites bool
	// began is this body's hold and its first command, for the order its
	// trace lines arrive in — nil wherever nothing can observe it. See
	// interp/procsubtracestart.go.
	began *bodyTraceStart
	// fd is the number path is made of: where the end this substitution was
	// handed to finds it, in the table childFiles builds for a command. The
	// same number as hold's own outside a substitution body, and a borrowed
	// one inside — see substFdView and real.
	fd int
	// real is the path that names hold's actual descriptor, where that is not
	// the number path publishes. It is what *this shell* opens for `read <
	// <(cmd)` inside another substitution's body, whose published number is
	// still the enclosing pipe's in the one descriptor table there is. Empty
	// wherever the two agree, which is everywhere else. See
	// Runner.substOpenPath.
	real string
	// file says the path leads to a regular file on disk — `=(cmd)`, the one
	// spelling of the three that writes one — so removeProcSubs has a name to
	// unlink. The other two name a descriptor rather than a place, and
	// unlinking `/dev/fd/N` is not a thing to attempt.
	file bool
	// ident is what this substitution's pipe — or file — *is*, as the
	// filesystem identifies it, taken when it was made. It is how a
	// descriptor the script has since taken onto the same pipe is recognized,
	// and it is an identity rather than the path because a descriptor number
	// is reused: the next substitution takes the number this one gave up, so
	// two different pipes answer to one `/dev/fd/N` within a single script.
	// See descriptorsOnto.
	ident os.FileInfo
	// hold is the end of the pipe the command opens by name, parked on the
	// descriptor number the path is made of. This shell holds it from the
	// moment the word expands until removeProcSubs, which is what keeps the
	// pipe there for a command that has not opened it yet — and closing it is
	// the end-of-file a `>(cmd)`'s body reads until, and the EPIPE that stops
	// a `<(cmd)`'s body writing into a pipe nobody reads any more. Nil for
	// `=(cmd)`, which has no pipe. See newProcSubPipe.
	hold *os.File
	// consumed is the number hold sits on where a redirection has taken the
	// pipe over and the number has been given back — registered as a private
	// copy, so the next substitution may publish it — and zero where neither
	// happened. Released before hold is closed. See
	// Runner.releaseConsumedSubstitution.
	consumed int
	// claim is the stamp of the claim newProcSubPipe made on hold's number,
	// or zero where it made none. See foreignfds_unix.go.
	claim uint64
	// body answers when a `>(cmd)`'s body has finished writing. Nil for the
	// other two forms, which have nothing to wait for: `<(cmd)`'s body
	// writes into the pipe, so the command that named the path has already
	// read it to its end, and `=(cmd)`'s has run to completion before the
	// path was handed over at all.
	body <-chan struct{}
	// shellEnds are this shell's own open files on the pipe, recorded at the
	// moment removeProcSubs found it still holding one. Only a held entry has
	// any — see endHeldProcSubs for why they are remembered rather than
	// looked up again at the end.
	shellEnds []*os.File
	// captured is where a `>(cmd)`'s body wrote, for the dialect whose
	// command does not wait for it — see
	// Semantics.WritingSubstitutionIsWaitedForAtTheCommand. Nil where the
	// command waits, and nil for the other two forms.
	//
	// **A buffer rather than the stream itself**, and that is the part a real
	// shell gets for free. There the body is a process and the stream is a
	// descriptor, so two writers are the kernel's problem; here they are one
	// `io.Writer` and two goroutines, which is a data race in the Runner's
	// own terms — `go test -race` catches it on any embedder holding a
	// bytes.Buffer, which is every test in this package. So the bytes are
	// held and delivered at the join, which is also what makes the ordering
	// a fact rather than a race: the body's output lands in one piece after
	// the command, the way bash's does, instead of interleaving with it.
	captured *capturedBody
	// keep is the count on this shell's end of the pipe, carried here for
	// the one thing the command that named the path decides: when the
	// reading end a `<(cmd)` holds against the kernel's teardown is let go.
	// The descriptor itself cannot be in this struct — it is opened on the
	// body's goroutine, after the entry was made — so the count, which has
	// the lock, is what travels. Nil for `=(cmd)`, which has no pipe.
	keep *substEnd
}

// waitAndFlush waits for this pipe's body and delivers what it wrote.
//
// One helper rather than a `<-p.body` at each join, because a body that was
// captured has to be *delivered* wherever it is joined — and there are two
// joins: the command's own, and the end of whichever scope owns the stream.
// A second copy of the wait that forgot the flush would lose the output
// silently, which is the failure this whole area keeps producing.
func (p procSubPipe) waitAndFlush() {
	if p.body == nil {
		return
	}
	<-p.body
	if p.captured == nil {
		return
	}
	// The body has returned, so nothing is writing into the buffer any more
	// and the channel is the happens-before edge that says so.
	_, _ = io.Copy(p.captured.to, &p.captured.buf)
}

// scopeProcSubs sets apart the substitutions a command is about to make, and
// returns what takes them away when it is done.
//
// Two things in one, because they are two halves of one rule. **A command
// removes its own and no others**: whatever was pending when it started
// belongs to the command it is running inside — the call a function body is
// in, the loop a redirection was written on — and is set aside for the length
// of this one and put back after it, so that the enclosing command still
// holds its pipes for whatever it runs next. And what is set aside is handed
// on as *enclosing*, which is what keeps `f() { cat "$1"; }; f <(echo x)`
// working: the pipe reaches the commands run inside the command that named
// it, by number, through childFiles.
//
// One helper and two callers, rather than the block written out at each. It
// began at the simple command alone, and a compound command's redirections —
// `while read x; do :; done < <(cmd)` — reached the same expansion by a road
// that had no removal on it at all. That leaked one descriptor per execution
// of the loop, which is a leak per *iteration* wherever the loop is itself
// inside one: measured 2026-09-21, `ulimit -n 64` and 300 turns of the idiom
// ran 300 times in bash 5.3.20 and stopped at 59 here with `too many open
// files`. The second road is exactly why this is a helper now — see
// withRedirs, which is the other caller.
func (r *Runner) scopeProcSubs() func() {
	enclosing, enclosingBefore := r.procSubs, r.enclosingProcSubs
	if len(enclosing) > 0 {
		r.enclosingProcSubs = append(slices.Clone(enclosingBefore), enclosing...)
		r.procSubs = nil
	}
	return func() {
		r.removeProcSubs(r.takeProcSubs())
		if len(enclosing) > 0 {
			r.procSubs, r.enclosingProcSubs = enclosing, enclosingBefore
		}
	}
}

// takeProcSubs hands over the paths a command's substitutions made, and
// forgets them.
//
// Taken rather than read, because they belong to one command: the next one has
// its own, and a path left on the runner would be removed after some later
// command that never mentioned it.
func (r *Runner) takeProcSubs() []procSubPipe {
	pipes := r.procSubs
	r.procSubs = nil
	return pipes
}

// removeProcSubs takes away what a command's substitutions left behind.
//
// It is also the whole of `=(cmd)`'s lifetime, and measured to be: `f==(echo
// hi); cat $f` is `No such file or directory` in zsh 5.9.2, so the file lives
// exactly as long as the pipe does and needs no mechanism of its own.
//
// The pipe is removed as soon as the command that named it is done. Whatever
// is still reading or writing it holds an open file and does not care that the
// name is gone, which is the property that makes this safe to do early rather
// than at exit — a long session would otherwise fill its directory.
//
// And it is what ends the two waits a substitution can be in, which is why
// this runs even when the command never touched the path. The placeholder
// closing is the end-of-file a `>(cmd)` is waiting for; the name going away is
// the answer a `<(cmd)`'s writer is waiting for.
//
// # Except while this shell still holds a descriptor onto the pipe
//
// "Whatever is still reading it holds an open file" is true of a *process*
// that was handed the path and false of the one arrangement where the shell
// keeps the descriptor itself and reads it later: `sysopen -r -o nonblock -u
// fd <(cmd)`, or `exec {fd}< <(cmd)`. There the open does not wait for a
// peer, so the command that named the path finishes before the writer's poll
// has seen the reader — and the poll's give-up condition is exactly this
// removal, so the name going away is read as "nobody opened it" and the
// substituted command never runs. Measured 2026-09-11 on the nonblocking
// form: two runs in ten answered end-of-file with the command lost, where
// zsh 5.9.2 answers the command's output every time (#1750).
//
// So the name stays while one of this shell's own descriptors is open on it.
// Nothing else about the lifetime moves: the pipe still goes with the
// directory when the shell stops being one, which is what CleanUp is for, and
// a command whose substitution nobody opened still has its pipe taken away at
// once. The placeholder is closed either way — a `>(cmd)` whose writing end
// the script now holds gets its end-of-file from the script closing that,
// which is where it belongs.
//
// # And a `>(cmd)`'s body is waited for here
//
// A writing substitution's body writes into the shell's *own* output, not
// into the pipe, so nothing downstream reads it to an end and nothing else in
// the shell is waiting for it. Where a real shell forks, that costs nothing:
// the body is a process holding the shell's standard output, so whatever is
// reading that stream reads until the body has closed it too, and the bytes
// cannot be lost however late they are. Here the body is a goroutine and the
// output is the caller's io.Writer, which stops being read the moment the
// shell is done — so the descriptor's lifetime has to be reconstructed as a
// wait, the way AGENTS.md describes for every other place a fork is standing
// in for a process.
//
// **It is not lost anywhere.** Measured 2026-09-12 on Linux,
//
//	printf "PIPE\n" | tee >(read -r v; printf "[%s]" "$v") >/dev/null
//
// is `[PIPE]` in bash 5.2, zsh 5.9 and ksh93 — 200 runs each, idle and again
// with the machine oversubscribed two to one, 1200 answers and not one of
// them empty. This shell answered the empty string in 1 run in 100 of the
// binary and in 4 of 60 of the test that covers it (#2183): a race, not an
// ordering, and it is the shell that loses it.
//
// **When the shell stops is a disagreement, and this takes the zsh side.**
// With a body that outlives its input — `printf x | tee >(sleep 3) >/dev/null`
// — zsh 5.9 takes three seconds and bash and ksh93 take none, and the same
// split holds for `echo >(sleep 3)` and `echo hi > >(sleep 3)`. bash and
// ksh93 can afford it because the body is a process; a goroutine cannot
// outlive the shell that is about to stop reading its output, so the choice
// here is between zsh's timing and losing the bytes. It takes zsh's. The
// ordering that costs — `AFTER[PIPE]` in bash and ksh93 against `[PIPE]AFTER`
// in zsh — is a real axis and is filed as one.
//
// **Except where the shell still holds the pipe**, which is the clause above
// and needs no second test: `exec > >(cat)` is the shape, and zsh does not
// wait for it either — 0 seconds there against 3 for every other spelling.
// It is the same reason in both shells. The body is reading until the write
// end closes, the script is now the one holding that end, and a shell waiting
// for its own descriptor to be closed is a shell that has stopped.
func (r *Runner) removeProcSubs(pipes []procSubPipe) {
	// Every end is closed before any body is waited for, in two loops rather
	// than one — endHeldProcSubs' rule, and missing here for the reason a
	// second copy of a rule usually is. A body started after the command's
	// first redirection was applied is handed that redirection's descriptor,
	// so in `: 3> >(cat) 4> >(cat)` the second `cat` holds the first pipe's
	// writing end as its own 3. Waiting for the first body before closing the
	// second placeholder waits for a reader whose last writer is a process
	// that is itself waiting for this loop: zsh 5.9.2 answers at once, and
	// this shell never returned (#6501).
	var waits []procSubPipe
	for _, p := range pipes {
		// The backstop. A command that never reached its own trace line — an
		// expansion that failed, a prefix that refused — has a body still
		// held, and a held body never ends. Nothing is waited for that was
		// already let go, so the ordinary path costs nothing here.
		p.began.letGoAndAwait()
		if p.consumed != 0 {
			// Before the close, which is the order releasePrivateCopy asks
			// for: the number must not be one the kernel has handed to
			// somebody else by the time it is released.
			releasePrivateCopy(p.consumed)
		}
		if p.hold != nil {
			// And the claim after the close, the opposite of
			// releasePrivateCopy's order. Dropped first, the number read as
			// open and nobody's to a sibling numbering in between, which
			// stepped over it — about one run in a hundred of `cat <(echo
			// <(true)) <(echo <(true))`. Dropped after, a park that lands
			// something of its own there in between replaces the claim,
			// and a later claim on the number is not this one's to drop. See
			// dropFdClaimMade.
			fd := int(p.hold.Fd())
			_ = p.hold.Close()
			dropFdClaimMade(fd, p.claim)
		}
		if r.holdsDescriptorOnto(p) {
			// Kept rather than dropped. The clause above says the *name*
			// stays while this shell holds the pipe; what it left out is
			// that the body and the pipe are then nobody's to finish, so
			// both were forgotten here and `exec > >(cat)` lost its output.
			// The descriptor's lifetime is the shell's, so the join is too —
			// see endHeldProcSubs.
			p.shellEnds = r.descriptorsOnto(p)
			r.heldProcSubs = append(r.heldProcSubs, p)
			continue
		}
		waits = append(waits, p)
	}
	for _, p := range waits {
		if p.body != nil {
			// After the placeholder above, which is what delivers the
			// end-of-file the body is reading until: waiting first would be
			// waiting for a reader this shell has not finished feeding.
			if r.sem().WritingSubstitutionIsWaitedForAtTheCommand == Yes {
				p.waitAndFlush()
			} else {
				// The other answer: the command does not wait, and the join
				// moves out to whichever scope owns the stream the body is
				// writing into. See Runner.deferBody.
				r.deferBody(p)
			}
		}
		if p.file {
			_ = os.Remove(p.path)
		}
	}
}

// endHeldProcSubs closes this shell's own ends of the pipes it was still
// holding, waits for their bodies, and takes the names away.
//
// This is the end of the shell standing in for a process exiting, which is
// what every other shell in the panel gets for free. `exec > >(cat)` puts a
// pipe's writing end on the shell's own standard output: the body reads until
// that end closes, and only the shell can close it — so removeProcSubs cannot
// wait there without waiting for itself, which is the clause it keeps. A real
// shell needs no clause, because its exit closes the descriptor and the body
// is a process that outlives it. Here the body is a goroutine, and the
// process exiting takes it with it before it has written anything.
//
// Measured 2026-09-12: `exec > >(cat); printf hi` is `hi` in bash 5.3, bash
// 3.2 and zsh 5.9.2, and this shell answered the empty string — **not every
// time, which is the part worth writing down**. It is a race between the
// body's goroutine and the process exit, so it wrote `hi` in roughly one run
// in eight, and the same snippet with a second `printf` after it fell the
// other way. A probe run once reports whichever way it fell, and a test with
// a `sleep` in it would be a window rather than a question; the join is what
// makes the answer the same every time. Five shapes were losing it: the plain
// `exec >`, the same inside `( )`, `exec 3> >(cmd)`, a command substitution
// around either, and an `exec >&-` that closed the descriptor by hand — that
// last because the entry had already been dropped here and there was nothing
// left to wait for however the end was closed (#2198).
//
// Every end is closed before any body is waited for, in two loops rather than
// one. A body reads until *its* pipe closes, and one command can name more
// than one substitution — `exec 3> >(cat) 4> >(cat)` — so closing and waiting
// in step would wait for the first body while the second's end is still open.
func (r *Runner) endHeldProcSubs() {
	// The bodies no command waited for come first, and the order is measured
	// rather than tidy: such a body writes into *this shell's* output, and
	// this shell's output can be a held pipe. `exec > >(cat); printf hi >
	// >(tr a-z A-Z)` is the shape — closing the held end first left `tr`
	// writing into a closed descriptor and answering `Bad file descriptor`
	// where bash writes `HI`. Only where this runner is the one holding the
	// list; a subshell and a pipeline element share their caller's, because
	// they write into their caller's stream. See Runner.bodies.
	if r.ownsBodies {
		r.joinBodies()
	}
	held := r.heldProcSubs
	r.heldProcSubs = nil
	for _, p := range held {
		r.closeShellEnds(p)
	}
	for _, p := range held {
		p.waitAndFlush()
		_ = os.Remove(p.path)
	}
}

// closeShellEnds closes this shell's own files on a held pipe: the ones
// recorded when it was held, and anything the table has on it now.
//
// **Both, and the recorded set is the one that matters.** Looking the path up
// again at the end finds only what the table still points at, and a script
// can move a descriptor out from under it without closing anything — `exec 3>
// >(cat); exec 3>&1` leaves the pipe's writing end open and unreachable, so
// the body reads forever and the wait below never comes back. That is a hang
// rather than a lost byte, which is the worse of the two failures and the
// reason this does not trust the table. Measured 2026-09-12, bash 5.3 answers
// that shape `hi` at status 0.
//
// The table is asked as well because a later command can open the pipe again —
// the held clause is what keeps it reachable — and such a file was never in
// the recorded set. By the pipe rather than by the path, for the reason
// descriptorsOnto gives: a descriptor number is reused, so the path alone
// would take a *different* substitution's entry out of the table with this
// one.
//
// A field is left holding the closed file rather than set to nil: a write to
// it answers an error, where a nil stream is a different shape this package's
// readers would have to learn. Nothing writes after this in any case — the
// EXIT trap has run and the shell is on its way out.
func (r *Runner) closeShellEnds(p procSubPipe) {
	for _, f := range p.shellEnds {
		_ = f.Close()
	}
	for _, f := range r.descriptorsOnto(p) {
		_ = f.Close()
	}
	for fd, v := range r.fds {
		f, ok := v.(*os.File)
		if !ok {
			continue
		}
		if fi, err := f.Stat(); err == nil && p.ident != nil && os.SameFile(p.ident, fi) {
			delete(r.fds, fd)
		}
	}
}

// descriptorsOnto is every file of this shell's own that is open on a
// substitution's pipe.
//
// One scanner, and holdsDescriptorOnto is its emptiness — so a stream one of
// them looks at and the other does not cannot happen. That split is exactly
// how the hole this is about was made: `fds` is "the descriptors beyond the
// three named streams" by its own definition, and `exec > >(cat)` puts the
// pipe on a field.
func (r *Runner) descriptorsOnto(p procSubPipe) []*os.File {
	if p.ident == nil {
		return nil
	}
	var out []*os.File
	on := func(v any) {
		f, ok := v.(*os.File)
		if !ok {
			return
		}
		fi, err := f.Stat()
		if err == nil && os.SameFile(p.ident, fi) {
			out = append(out, f)
		}
	}
	for _, v := range r.fds {
		on(v)
	}
	on(r.Stdin)
	on(r.Stdout)
	on(r.Stderr)
	return out
}

// closeOwnPipe closes a stream a script is dropping, where the file behind it
// is a process substitution's pipe **this shell made**.
//
// `>&-` otherwise takes the reference away and leaves the file open, which
// costs nothing while nobody is waiting on it and is a hang the moment
// somebody is: the body of a `>(cmd)` reads until the writing end closes, and
// after `exec > >(cat); exec >&-` the only holder of that end is a shell that
// has forgotten it. Measured 2026-09-12, `exec > >(cat); printf hi; exec >&-`
// is `hi` at status 0 in bash 5.3 and bash 3.2, where the close is a close.
//
// **A pipe this shell made and no other file**, which is half the rule and is
// why it lives here rather than in redirect.go: a script may aim a descriptor
// at a file the *caller* opened and handed to the Runner, and closing one of
// those is closing something that is not ours — the same line InheritedFiles
// draws. The shell's own pipes are the ones it can name, so naming them is
// the test.
//
// **And only where nothing else still names it**, which is the other half and
// is the same question fdAliased was written for: `exec 3> >(cat); exec 4>&3;
// exec 3>&-` leaves the pipe open on 4 in bash 5.3 and `printf hi >&4` is
// `hi`. Closing on the first `>&-` made that `write error: File already
// closed` here — a regression this rule introduced and this clause takes
// back. The caller empties the slot before asking, or the entry on its way
// out would be found and every file would look shared with itself.
func (r *Runner) closeOwnPipe(v any) {
	// A descriptor the *shell* opened for its own plumbing, which today is a
	// coprocess's near end: closing it is what turns the shell's end of the
	// pipe into the end-of-file the coprocess is reading for, so `exec 3>&p;
	// exec 3>&-` is how a script says it has finished writing. Measured on
	// ksh93u+ 2012, 2026-09-16 — `cat |&; print -p a; read -p x; exec 3>&p;
	// exec 3>&-; wait` returns, and without the close there is nothing for
	// the `wait` to return from. The alias check below is what keeps a
	// *duplicate* from ending it: in the dialect that lends the end rather
	// than handing it over, the coprocess's own entry is still a name for
	// the same file.
	if own, ok := v.(shellOwnedFd); ok {
		if !r.fdAliased(v) {
			_ = own.Close()
		}
		return
	}
	f, ok := v.(*os.File)
	if !ok {
		return
	}
	if r.fdAliased(v) {
		return
	}
	// Either name: what this shell opened is the *real* path wherever the
	// published one names an enclosing pipe, so a substitution's own stream
	// inside another body would otherwise go unrecognized here. See
	// Runner.substOpenPath.
	name := f.Name()
	named := func(p procSubPipe) bool { return p.path == name || (p.real != "" && p.real == name) }
	for _, p := range r.procSubs {
		if named(p) {
			_ = f.Close()
			return
		}
	}
	for _, p := range r.heldProcSubs {
		if named(p) {
			_ = f.Close()
			return
		}
	}
}

// holdsDescriptorOnto reports whether one of this shell's own descriptors is
// still open on path.
//
// The table is asked rather than the filesystem, because the question is
// about this shell and not about the machine: a *process* the shell handed
// the path to has its own descriptor and is unaffected by the name going
// away, which is the case the removal above was written for.
//
// **By the pipe rather than by the name**, and that is not fastidiousness. A
// descriptor number is reused: this shell's own end is closed at the top of
// removeProcSubs, and the very next substitution takes the number it gave up,
// so `exec > >(cat); printf hi > >(tr a-z A-Z)` has two different pipes
// answering to one `/dev/fd/N` — the second was then read as held by the
// first's descriptor, never waited for, and its output went nowhere. Two
// descriptors onto one pipe share the pipe's inode, whichever platform reopens
// `/dev/fd/N` and whichever dups it, so os.SameFile answers exactly the
// question the name used to stand in for.
//
// **The three named streams are asked as well as the table**, and leaving
// them out was a hole with two floors. `exec > >(cat)` puts the pipe's
// writing end on the shell's standard output, which is a field rather than a
// numbered entry — `fds` is "the descriptors beyond the three named streams"
// by its own definition — so the shell answered that it was not holding a
// pipe it was in fact about to write everything through. The name going away
// was the harmless half; the wait above is the other, and a shell waiting for
// a body to finish reading a pipe only that shell can close does not come
// back. `exec 3> >(cat)` was answered correctly throughout, which is what
// says the hole is the streams and not the question. fdAliased next door asks
// the same three for the same reason.
func (r *Runner) holdsDescriptorOnto(p procSubPipe) bool {
	// The emptiness of descriptorsOnto rather than a scan of its own: the
	// two questions are the same question, and the answer to this one
	// decides whether the other is asked. Two scans is where the next
	// stream reaches only one of them.
	return len(r.descriptorsOnto(p)) > 0
}

// CleanUp removes what this shell made for itself and hands back what it
// borrowed from the process.
//
// The directory the named pipes went in, the signal dispositions a `trap`
// changed — see restoreDispositions for why those two belong together, and
// why the second is the only process-wide state a script can still reach —
// the descriptor held on the shell's own directory, and the near ends of
// every coprocess it started.
// Finish calls it, so
// a shell that ran to its end — a binary, a Session that was closed, a
// Runner.Run that returned — has already had this done. It stays public for
// the caller that drives a Runner with RunPart and never reaches Finish,
// which is the one shape that would otherwise leave the directory.
//
// It was documented the other way round once: that a binary which exits need
// not bother, since the directory is under the machine's temporary one. That
// was wrong in the way a leak is always wrong — nothing removes /tmp between
// reboots, so every invocation that used a substitution left a directory
// there for good. 10,585 of them accumulated in one working session (#1284).
//
// Not safe to call from a subshell: clone shares the directory with its
// parent rather than making a second one, so a copy removing it would take
// the original's pipes away mid-command. Finish and the `exec` replacement
// both ask cleanUpAtEnd instead, which is this behind that guard.
func (r *Runner) CleanUp() {
	if r.procSubHome != nil && r.procSubHome.dir != "" {
		_ = os.RemoveAll(r.procSubHome.dir)
	}
	r.restoreDispositions()
	// And the descriptor the shell was keeping on its own directory. A Runner
	// is a value an embedder makes and drops, so the one place this can be
	// let go of by hand is here — see interp/helddirectory.go, and
	// TestSubstitutionsWithBackgroundJobsLeaveNoDescriptorsBehind, which
	// counts what is open after twenty-five shells have come and gone and
	// does not wait for a collector.
	r.dropDirectoryHold()
	// And the near ends of every coprocess this shell started, which the
	// table stopped naming when each was let go of and which nothing but a
	// finalizer was closing. See closeCoprocEnds (#4499).
	r.closeCoprocEnds()
	// And the placeholder kept for the next body that asks which process it
	// is, which nothing else would end before the program does. See
	// procanchorspare.go.
	r.anchorSpares.stop()
}

// cleanUpAtEnd is CleanUp for the two places a shell stops being one.
//
// Guarded on the subshell flag, which is the same guard runExitTrap uses and
// for the same reason: a clone is a shell ending, but it is not *the* shell
// ending, and the directory belongs to the whole tree. clone copies the
// procSubDirs pointer rather than the directory, so `( cat <(echo hi) )` in a
// long script would otherwise remove the parent's directory on the way out of
// the parentheses and leave every later substitution making a pipe in a
// directory that is not there.
//
// One helper called from both places rather than the line written twice: the
// two exits are already easy to fix one and forget the other — that is how
// this bug reached a shipped binary in the first place, with CleanUp written
// and nothing calling it.
func (r *Runner) cleanUpAtEnd() {
	if r.inSubshell {
		return
	}
	r.CleanUp()
}

// substEnd is the end of a substitution's pipe that this shell holds, and the
// count of shells still entitled to use it.
//
// # Why a count
//
// A real shell forks for `<(cmd)`, and the descriptor belongs to the *process*
// it forked. A job that process backgrounds is another fork, with a copy of
// the same descriptor, so the pipe stays open until the last of them goes —
// nobody arranges that and nothing in the shell decides it. Here the
// substitution's body is a goroutine and a job it backgrounds is another
// goroutine of the same process, sharing one `*os.File`, so the lifetime that
// a fork gives for free has to be reconstructed: closing on the body's return
// takes the descriptor away from a job that is still writing through it.
//
// That is #1767, and it is a core behavior rather than a dialect's: measured
// 2026-09-10,
//
//	cat <( { for i in 1 2 3; do printf B; sleep 0.2; done } & )
//
// prints `BBB` in zsh 5.9.2, bash 5.3, bash 3.2 and ksh93 alike, in about six
// hundred milliseconds — the reader waits for the job, not for the body. Here
// it printed one `B`, and in one dialect a `write error: File already closed`
// with it, because the second `printf` had a descriptor the body's return had
// closed underneath it. dash has no process substitution, which is an absence
// rather than a disagreement, so there is no axis here and no dialect is
// asked.
//
// # What counts as holding it
//
// A `&` job and nothing else. Every other clone a body makes — a subshell, a
// pipeline element, a function, a nested substitution — is joined before the
// body returns, so the body's own reference already outlives it. A background
// job is the one that does not, which is why the count is taken in
// Runner.background and released when that job finishes.
//
// A redirection does *not* take it away, and that is measured rather than
// assumed: `cat <( { sleep 0.6; printf X; } >/dev/null & )` still makes the
// reader wait the full six hundred milliseconds in all four shells, so a job
// that has pointed its own output somewhere else is still holding the pipe
// open. Reading the redirection here would be a refinement onto the wrong
// side of the measurement.
//
// # The end the command opens is not on the count
//
// That one is the procSubPipe's, released by the command that named the path
// in removeProcSubs and not by the last shell to let go of this one. The two
// are opposite ends of the same pipe and have different lifetimes on purpose:
// this end closing is what the far side reads until, and the other has to
// outlast it so that a command which has not opened the path yet still can.
type substEnd struct {
	mu   sync.Mutex
	held int
	file *os.File
	// copyFd is file's number where it is registered as a private copy, and
	// -1 where it is not: released before the close, so a number the kernel
	// may hand out again is never taken for one. See raiseShellEnd.
	copyFd int
	// anchor is the process group this body leads, if it ever asked for one.
	// It is here rather than beside it because the group's lifetime is the
	// same lifetime this count already reconstructs — see procanchor.go.
	anchor *procAnchor
	// done is closed when the last holder has let go, which is the moment
	// the body — and any job it backgrounded — has finished with this end
	// and so has finished writing. It is what removeProcSubs waits on for a
	// `>(cmd)`; see there for why the command that named the pipe waits at
	// all, and for the one shape that does not.
	done chan struct{}
}

// opened records the descriptor the count is guarding.
//
// Separate from making the substEnd because the two directions learn it at
// different times: `>(cmd)`'s end is opened on the goroutine that expands the
// word, and `<(cmd)`'s is opened on the goroutine that runs the body, after a
// wait that may end in nobody having opened the other side at all. A count
// that never learns a descriptor closes nothing, which is the right answer
// for that case.
func (e *substEnd) opened(f *os.File, copyFd int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.file, e.copyFd = f, copyFd
}

// keep adds a shell to the count.
//
// Called while the body is still running — a job is backgrounded by the body,
// so this happens before the body's own letGo — which is what keeps the count
// from reaching zero and then being raised again.
func (e *substEnd) keep() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.held++
}

// letGo takes a shell off the count, and closes the end when the last one
// goes.
func (e *substEnd) letGo() {
	e.mu.Lock()
	e.held--
	last := e.held == 0
	f, n, a, done := e.file, e.copyFd, e.anchor, e.done
	e.mu.Unlock()
	if !last {
		return
	}
	// The process group goes with the descriptor, because it is the same
	// lifetime — see procanchor.go. Before the descriptor's own early return
	// and not after it: a direction that never opened one still has a group
	// to let go, since `echo <(true)` names a path nothing opens and a body
	// may have asked which process it was all the same.
	a.stop()
	// Whatever else the last letting-go does, it says so: the close below is
	// conditional on there having been a descriptor, and the announcement is
	// not — a body that never opened one has still finished writing.
	defer func() {
		if done != nil {
			close(done)
		}
	}()
	if f == nil {
		return
	}
	if n >= 0 {
		releasePrivateCopy(n)
	}
	_ = f.Close()
}

// finished answers when the last holder has let go, or at once for an end
// nobody is counting.
//
// A nil channel would block forever, which is the one answer this must never
// give: the two directions and the file form do not all make one, and a
// caller waiting on a substitution that never had a body is a shell that
// stops.
func (e *substEnd) finished() <-chan struct{} {
	if e == nil || e.done == nil {
		closed := make(chan struct{})
		close(closed)
		return closed
	}
	return e.done
}

// holdPipeEnd keeps this shell's process-substitution end open for something
// that outlives the shell, and answers with what releases it.
//
// A shell that is not a substitution's body holds no end, and the release is
// then a no-op rather than a condition every caller has to write out.
func (r *Runner) holdPipeEnd() func() {
	if r.pipeEnd == nil {
		return func() {}
	}
	e := r.pipeEnd
	e.keep()
	return e.letGo
}

// pendingBodies is the list of writing-substitution bodies nobody has waited
// for yet, shared between a runner and the subshells and pipeline elements it
// clones.
//
// A mutex because the sharers run concurrently: a `&` job's runner is a clone,
// and it appends from its own goroutine.
type pendingBodies struct {
	mu   sync.Mutex
	list []procSubPipe
}

func (p *pendingBodies) add(pipe procSubPipe) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.list = append(p.list, pipe)
}

// take empties the list and hands back what was in it.
func (p *pendingBodies) take() []procSubPipe {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.list
	p.list = nil
	return out
}

// deferBody records a body this command is not waiting for.
//
// The list is made here rather than at startup so that a shell that never
// writes a `>(cmd)` never has one, and so that a Runner built by hand — which
// is every embedder — needs to fill in nothing.
func (r *Runner) deferBody(pipe procSubPipe) {
	if r.bodies == nil {
		r.bodies, r.ownsBodies = &pendingBodies{}, true
	}
	r.bodies.add(pipe)
}

// collectBodies gives this runner a list of its own and hands back what puts
// the caller's back, for the one scope that is a boundary for a body's output:
// a command substitution, whose value is read the moment it returns.
//
// Measured on bash 5.3.15, 2026-09-15: a writing body inside `$( … )` has its
// bytes in the value, after everything the substitution's own commands wrote —
// `v=$(printf P | tee >(read -r x; sleep .3; printf "[%s]" "$x") >/dev/null;
// printf IN)` leaves `IN[PIPE]` in `v`. So the join is the collection, and it
// is not the subshell: the same body in a plain `( … )` writes after the whole
// script.
func (r *Runner) collectBodies() func() {
	outer, owned := r.bodies, r.ownsBodies
	r.bodies, r.ownsBodies = &pendingBodies{}, true
	return func() {
		r.joinBodies()
		r.bodies, r.ownsBodies = outer, owned
	}
}

// joinBodies waits for every body this runner owns and has not waited for.
//
// Looped rather than drained once, because a body can name a substitution of
// its own: joining the list can add to it.
func (r *Runner) joinBodies() {
	if r.bodies == nil {
		return
	}
	for {
		pending := r.bodies.take()
		if len(pending) == 0 {
			return
		}
		for _, pipe := range pending {
			pipe.waitAndFlush()
		}
	}
}

// procSubJob records a process substitution's body as `$!`, where the dialect
// says a substitution sets it, and returns the job its status is reported
// through. nil everywhere else, which leaves `$!` alone.
//
// Not in the table: bash's `jobs` does not list the body and its bare `wait`
// does not wait for it, so it lives in procSubJobs and a `wait` naming the
// number is the one thing that reaches it. See
// Semantics.ProcessSubstitutionIsTheLastBackgroundJob.
func (r *Runner) procSubJob() *Job {
	if r.sem().ProcessSubstitutionIsTheLastBackgroundJob != Yes {
		return nil
	}
	job := &Job{
		done:     make(chan struct{}),
		ready:    make(chan struct{}),
		started:  make(chan struct{}),
		stopNote: make(chan struct{}),
		ident:    r.inventJobIdent(),
	}
	// Settled here, on the shell's goroutine, because the body will never
	// have a process to settle it with and `wait` reads it the moment `$!`
	// names the job — the same reason `&` waits for its job to be ready
	// before it returns.
	job.settleNoPID()
	r.setLastJob(job)
	r.procSubJobs = append(r.procSubJobs, job)
	if extra := len(r.procSubJobs) - reapedJobsKept; extra > 0 {
		for i := range r.procSubJobs[:extra] {
			r.procSubJobs[i] = nil
		}
		r.procSubJobs = append(r.procSubJobs[:0], r.procSubJobs[extra:]...)
	}
	return job
}

// substEndCandidates is the ordered list of numbers this dialect would like
// the far end of a process substitution parked on, best first.
//
// It is the whole of Semantics.SubstitutionEndPlacement's effect, and that
// field is where the four shells' four rules are measured and written down.
// Here they are four ways of filling one slice:
//
//	where any descriptor goes   up from the dialect's allocation base
//	at the lowest free number   up from the first number above stdio
//	at the top of the table     down from 63, then the lowest free
//	above the top of the table  up from 64, then the lowest free
//
// The two that start high append the low answer behind their own, which is
// not a tidy-up: it is what bash and BusyBox were *measured* doing when the
// open-file limit puts their region out of reach, and for BusyBox it was
// measured happening halfway through a command — at `ulimit -n 65` the first
// substitution takes 64 and the second falls back to 3. A list that runs out
// and continues into the low numbers reproduces that without a second rule.
//
// Numbers the runner's own table holds are skipped rather than offered and
// rejected, because that table is the virtual one: `exec 3>out` is an entry
// in r.fds and need not be a descriptor of this process at all, so the kernel
// would hand this number out happily and childFiles would then have two files
// for one entry. Which of the two survived would depend on map iteration
// order, which is the bug firstProcSubFd was originally set to 10 to avoid.
func (r *Runner) substEndCandidates() []int {
	free := func(fd int) bool { return !r.holdsNumber(fd) }
	up := func(from int, out []int) []int {
		for fd := from; fd < from+substEndSearch && len(out) < substEndSearch; fd++ {
			if free(fd) {
				out = append(out, fd)
			}
		}
		return out
	}
	lowest := func(out []int) []int { return up(firstExtraFd, out) }

	switch r.sem().SubstitutionEndPlacement {
	case SubstitutionEndsAtTheLowestFreeNumber:
		return lowest(nil)
	case SubstitutionEndsAtTheTopOfTheTable:
		if !r.topOfTableIsReachable() {
			return lowest(nil)
		}
		var out []int
		base := r.firstAllocatedDescriptor()
		for fd := topOfTheDescriptorTable; fd >= base; fd-- {
			if free(fd) {
				out = append(out, fd)
			}
		}
		return lowest(out)
	case SubstitutionEndsAboveTheTopOfTheTable:
		if !r.fdWithinOpenFileLimit(topOfTheDescriptorTable + 1) {
			return lowest(nil)
		}
		return lowest(up(topOfTheDescriptorTable+1, nil))
	}
	return up(r.firstAllocatedDescriptor(), nil)
}

// writingEndStepsOverTheReadingEnd is whether a substitution's published
// number is the second one its wish list offers rather than the first: where
// the command writes into it, in the two dialects that allocate upward.
//
// A real shell makes the pipe with both ends on the lowest free numbers, the
// reading one below the writing one, and moves both into the region it
// publishes from before it forks the body. For `<(cmd)` the shell keeps the
// lower, reading end; for `>(cmd)` it keeps the upper, writing one, and the
// reading end it stepped over is closed once the body has it — so the number
// below comes free again for whatever is allocated next. Measured 2026-10-15:
//
//	                                zsh 5.9.2     ksh93u+       BusyBox 1.37
//	echo >(true) >(true)            12 13         4 5           64 65
//	echo <(true) >(true) <(true)    11 13 12      3 5 4         64 65 66
//	: >(true) {v}</dev/null         v=11          —             —
//
// BusyBox counts up from 64 and does not step, and bash counts down from 63,
// where an end below cannot be in the way; both keep the first wish. #6505.
func (r *Runner) writingEndStepsOverTheReadingEnd(kind syntax.SpanKind) bool {
	if kind != syntax.ProcSubstOut {
		return false
	}
	switch r.sem().SubstitutionEndPlacement {
	case SubstitutionEndsWhereAnyDescriptorGoes, SubstitutionEndsAtTheLowestFreeNumber:
		return true
	}
	return false
}

// shellEndFloor is the lowest number the shell's own end of a substitution
// pipe may sit on: one above the highest number this dialect could publish.
//
// Derived from the wish list rather than named as a constant, because "out of
// the way" is a different number in each dialect and a constant would be in
// the way of one of them. bash publishes at or below 63 and its floor is 64;
// BusyBox publishes from 64 up and its floor is above the whole of that
// search; ksh93 and zsh allocate upward from 3 and 11.
func shellEndFloor(want []int) int {
	floor := 0
	for _, n := range want {
		if n >= floor {
			floor = n + 1
		}
	}
	return floor
}

// privateFdFloor is that floor for the descriptors this shell duplicates for
// its own plumbing — a concurrent body's private copies of the table, which
// ownDescriptors takes and dupFile places.
//
// The same number and the same reason as the shell's end of a substitution
// pipe: these are copies no script can name, so the only thing their numbers
// can do is crowd out one that *is* named. Asked through the wish list rather
// than from a constant of its own, so that there is one answer to "what could
// this dialect publish" and not two that can drift apart.
//
// It is where a copy goes only once privateCopyFloor's band inside the
// kernel's first table is full. The floor is 64 or more in every dialect, and
// taking it grew the table on the first pipeline of every run (#6402).
func (r *Runner) privateFdFloor() int {
	return shellEndFloor(r.substEndCandidates())
}

// substFdView is what the allocator has to be told that the kernel cannot
// answer: the numbers a fork would have freed on the way into this body, and
// the ones already published here without a descriptor on them.
//
// Empty in every shell that is not running a substitution's body, which is
// the common path and is why the two lists are slices rather than sets.
func (r *Runner) substFdView() substFdView {
	v := substFdView{released: r.releasedSubstFds, at: r.lineage()}
	// Only the borrowed numbers. A number a live substitution both published
	// *and* holds is already refused by the kernel, so offering it and being
	// told no costs one fcntl and needs no bookkeeping to stay true.
	for _, p := range r.handedProcSubs() {
		if p.hold != nil && p.fd != int(p.hold.Fd()) {
			v.taken = append(v.taken, p.fd)
		}
	}
	return v
}

// bodyReleasedFds is what a fork into a substitution's body would have closed
// before this substitution's own end is added to it: the chain of bodies this
// one is nested inside, and nothing else.
//
// **The chain and not the command.** Measured 2026-09-22 on bash 5.3.20, `cat
// <(true) <(echo <(true))` is `/dev/fd/62` — the second substitution's body
// re-uses *its own* number and steps over the first's, which the fork left
// open. Releasing every end the command had made answered 63 there, and the
// cost of the wrong reading is a number, not a pipe: both are correct
// descriptors, one of them is bash's.
//
// A fresh slice each time, because the body appends its own end to it and a
// shared array would put that number in a sibling's view as well.
func (r *Runner) bodyReleasedFds() []int {
	return slices.Clone(r.releasedSubstFds)
}

// substOpenPath is the path *this shell* opens for a name it published.
//
// The same name in all but one shape. A substitution inside another one's
// body publishes a number the enclosing pipe is still parked on — see
// substFdView — so `/dev/fd/63` in there names the outer pipe to an open done
// by this process, and the inner one to every command, which gets its table
// built at the published number. `cat <(read x < <(echo hi); echo $x)` is the
// shape: the `read`'s redirection is the shell's own open.
//
// The commands are the ones that must see the published number, so the
// mapping goes here rather than the other way about.
func (r *Runner) substOpenPath(path string) string {
	find := func(pipes []procSubPipe) string {
		for _, p := range pipes {
			if p.real != "" && p.path == path {
				return p.real
			}
		}
		return ""
	}
	if realPath := find(r.procSubs); realPath != "" {
		return realPath
	}
	if realPath := find(r.enclosingProcSubs); realPath != "" {
		return realPath
	}
	return path
}

// substEndSearch bounds how far up a wish list looks.
//
// A bound rather than a loop to exhaustion, because the list is built per
// substitution and its only job is to find one free number: past a few dozen
// misses the floor in parkDescriptor is a better answer than a longer list,
// and every shell measured here is answering with its first or second wish.
const substEndSearch = 64
