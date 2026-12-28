// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/blairham/sh/internal/histexpand"
	"github.com/blairham/sh/syntax"
)

// Runner executes a syntax tree.
//
// This is a first slice, and the honest boundary is stated rather than
// discovered: it runs simple commands, assignments, and-or lists, and file
// redirections. Pipelines, subshells, compound commands and builtins are not
// here yet. Everything it does not implement is refused with a message saying
// so, never silently skipped — a shell that quietly does nothing is worse than
// one that says it cannot.
type Runner struct {
	// cellSlab and cellIndex are the variable store: one record per name,
	// holding whichever of a stored scalar, an indexed array, an associative
	// array and the three kinds of producer the name has, and the position of
	// each name's record. The index is shared with a clone until one side
	// adds a name (cellIndexShare). See interp/varstore.go, which is the only
	// file that touches any of these.
	cellSlab       []varCell
	cellIndex      map[string]int32
	cellIndexShare *tableShare
	// specialNames says which names may have an entry in one of the tables
	// the shell registers names in for a store to consult. See specialnames.go.
	specialNames nameFilter
	// cellCount is how many names hold each slot and liveCells how many hold
	// any, so a count is not a walk; cellsRanging is how many walks of the
	// slab are running, during which it is not compacted.
	cellCount    [cellSlotCount]int
	liveCells    int
	cellsRanging int
	// attrCount is how many names carry each boolean attribute — see
	// cellAttrs — and attrTotal the sum, so an attribute nobody carries is
	// answered without a lookup.
	attrCount [cellAttrCount]int
	attrTotal int
	// firstUseSeeds and firstUsePending are the values a front end asked to
	// be stored the first time anything touches a name, and how many cells
	// are still waiting for theirs. See interp/firstuse.go.
	firstUseSeeds   map[string]*firstUseSeed
	firstUsePending int
	// lastCellName is the name Runner.cell found last and lastCell its
	// position in the slab plus one; zero is none. prevCellName and prevCell
	// are the one found before it.
	lastCellName string
	lastCell     int32
	prevCellName string
	prevCell     int32
	// cellProbes counts the lookups Runner.cell made in the index, so a test
	// can say how many a construct costs.
	cellProbes int
	// cellsMade counts the names Runner.cellFor added to the index, which is
	// the only way a name enters it, so a name found absent stays absent
	// while the count stands.
	cellsMade uint64
	// paramNames is the sorted superset ParameterNames narrows on each read.
	// See Runner.parameterNameCandidates.
	paramNames parameterNames
	// Params holds the positional parameters, $1 first. `$0` is not one of
	// them and is kept separate, because `shift` moves these and never
	// touches that.
	Params []string
	// Name is `$0`.
	Name string
	// Dir is the working directory. Empty means relative: paths stay as
	// written and the operating system resolves each use against wherever
	// the process happens to be, and `pwd` and $PWD report `.`. The Runner
	// never asks os.Getwd — the process has one answer and a program may
	// hold many Runners, so borrowing it here is how two embedded shells
	// come to share a cwd. A caller that wants absolute answers sets this;
	// driver does, at construction, because a shell binary is the one place
	// the process-wide question is the right one to ask.
	Dir string
	// held is this Runner's open descriptor on the directory Dir names, and
	// is how a directory that has been renamed out from under the shell is
	// still found. Unexported, lazily opened, never shared with a clone
	// without both sides knowing — see interp/helddirectory.go, which is the
	// whole of the reasoning.
	held *heldDirectory
	// Env is the environment: what commands inherit, and what `$name` falls
	// back to when no variable answers. Nil means empty, not the process's
	// own — the Runner never reads os.Environ, for the reason Dir never
	// falls back to os.Getwd: a script's view of the environment is whatever
	// its embedder handed in, and process state is everyone's. driver seeds
	// this from the process at construction, which is what makes the shell
	// binaries inherit normally.
	Env []string
	// LocaleDatabase is where this shell reads a locale's numeric data from.
	// Empty means the host's own, which is the only answer a shell binary
	// wants; a test points it at a fixture so that what it asserts does not
	// depend on which locales somebody has installed. See
	// interp/localeradix.go, which is the whole of what is read from it.
	LocaleDatabase string
	// Dialect is what nested input — a command substitution, an `eval` — is
	// parsed with. Nil means the core, not the zero value: the zero Dialect
	// is posix and would refuse constructs the outer parse had accepted.
	Dialect *syntax.Dialect

	// Diagnostics is how failure is reported and which status it carries.
	// Nil means the substrate's own.
	Diagnostics *Diagnostics

	// promptDiagnostics is Diagnostics as a line typed at a prompt reads
	// it, made from promptDiagnosticsOf and kept while that is still the
	// vector. See Runner.diag.
	promptDiagnostics   *Diagnostics
	promptDiagnosticsOf *Diagnostics
	// stdinScriptDiagnostics is Diagnostics as a line standard input's route
	// does not shape reads it, made from stdinScriptDiagnosticsOf the same
	// way. See Runner.stdinTextLocatedAsAScript.
	stdinScriptDiagnostics   *Diagnostics
	stdinScriptDiagnosticsOf *Diagnostics

	// Semantics is where the shells disagree about what identical syntax
	// means, as distinct from which syntax they accept. Nil means bash's.
	//
	// A vector the runner made for itself with EditSemantics is written in
	// place by the next option change, so a caller that holds on to the
	// pointer — to put it back later, or to hand it to another runner — takes
	// it with KeepSemantics. See semanticsowned.go.
	Semantics *Semantics
	// semOwned is the vector EditSemantics made that nothing else has been
	// handed, and semSpare one it may fill instead of allocating. See
	// semanticsowned.go.
	semOwned, semSpare *Semantics
	// DialectOptions is the part of a dialect's option namespace that only
	// the dialect reads, held by value so that a copy of it is a snapshot.
	// See DialectOptions.
	DialectOptions DialectOptions
	// optionGen counts option writes and optionCache holds what a dialect
	// last read of its table at one count. See optiongeneration.go.
	optionGen   uint64
	optionCache optionCache

	// Stdin, Stdout and Stderr are the shell's three streams, and nil means
	// *empty* — a reader with nothing in it and a writer that discards —
	// rather than the process's own.
	//
	// The same answer Env gives, for the same reason, and the reason is the
	// whole of this package's contract: a Runner is embedded in other
	// programs, and the process's streams belong to the program rather than
	// to any shell inside it. A borrowed stdout is worse than a borrowed
	// environment, because it is not read but *written*: an embedder that
	// wired two of the three would find a script's output interleaved into
	// its own terminal, with nothing to say where it came from.
	//
	// Silence is the safe failure here and noise is not, which is what makes
	// this the answer rather than a convenience. A shell binary wires all
	// three explicitly — driver does, at construction, exactly as it seeds
	// Env and Dir — so nothing that is a shell is affected by what nil means.
	//
	// Where a stream is handed to a child process, nil goes across as nil,
	// which os/exec spells /dev/null: the same emptiness, said the way a
	// process says it.
	Stdin          io.Reader
	Stdout, Stderr io.Writer

	// ChildStdin is what an external command this shell starts inherits in
	// place of the shell's own standard input. Nil — the default — is
	// inheritance, which is what a shell means: `cat` with nothing in front
	// of it reads what the shell reads.
	//
	// It exists because **a shell's standard input is inherited by every
	// command it runs, and os/exec reads a non-file one on the child's
	// behalf whether or not the child ever reads it.** A child is connected
	// straight to an *os.File and handed a pipe for anything else, filled by
	// a copying goroutine that starts when the command does — so
	// `/bin/echo hi`, which reads nothing, causes one Read.
	// driver's TestAReaderIsReadOnAChildsBehalfWhetherOrNotTheChildReads is
	// the tripwire for that, and this field is what it is a tripwire *for*.
	//
	// The caller that needs it is a front end whose standard input is a
	// *question* rather than a stream: an Agent Client Protocol session can
	// put a `read` to a person over the connection, and a reader that
	// performs that round trip would be asked once per external command
	// rather than once per `read` — a form for `echo`. With this, the
	// eliciting reader is the shell's own input and a child keeps the empty
	// stream every child in such a session gets today. See
	// docs/design/acp.md and internal/acp (#934).
	//
	// **The cost is that "the shell's input" then means two things**, which
	// is a change to what a shell *is* rather than to its wiring, and it is
	// accepted rather than hidden. What keeps it from meaning three is that
	// this replaces the shell's own input and nothing else: a redirection, a
	// pipeline's pipe, a here-document, a process substitution's end — every
	// stream a *script* put there — reaches a child untouched, because the
	// script asked for it by name. `cat < f` reads `f` in a session whose
	// shell elicits, and so does `echo x | cat`.
	//
	// It is deliberately not a way to give children a *different* stream in
	// general. The one question it answers is whether a child inherits, and
	// the shells have no disagreement to record about that — so this is a
	// field on the Runner rather than an axis on Semantics.
	ChildStdin io.Reader

	// AxisRemedy is what a caller wants said to a person who has just run
	// into an axis no dialect answered: the words that turn "the shells
	// disagree here and no dialect was chosen" from a statement of the
	// problem into a statement of the fix. Empty — the default — says
	// nothing extra, which is the honest answer for a Runner embedded in a
	// program that has no dialect flag to point at.
	//
	// Supplied rather than composed here, and for the reason this package
	// takes every other decision from its caller: the remedy is a sentence
	// about the *front end*, naming its flag and the shells it will accept,
	// and nothing under interp may name a shell — see the structure rule in
	// AGENTS.md. A remedy written here would also be wrong for every
	// embedder that is not this repository's own binary, which is most of
	// them. cmd/sh sets it, via driver.Shell.AxisRemedy; a dialect binary
	// leaves it empty, because a dialect that reaches an unanswered axis has
	// a gap in its vector rather than a flag its user forgot.
	//
	// It crosses into a subshell unchanged, like every other fact about the
	// invocation: the refusal reads the same wherever the script hit it.
	AxisRemedy string

	// Gate is consulted before every action that leaves this process. Nil
	// allows everything, so the zero value is usable.
	Gate Gate
	// Events receives what happened. Nil discards.
	Events Sink

	// Session identifies this shell to whatever is recording it, and is
	// carried on every Event this Runner emits.
	//
	// Supplied rather than invented: a run's identity is the front end's to
	// choose, because the front end is what has more than one record of the
	// run to line up — an audit stream and whatever it keeps of what it ran.
	// A Runner that generated its own would be a Runner whose identity nothing
	// else could know, which is the opposite of what an identity is for, and
	// it would put a source of randomness in a library that is meant to be
	// reproducible. Empty is a run with no identity, which is honest.
	//
	// A subshell shares it. A cloned Runner is the same session by every
	// meaning a consumer has for the word — one invocation, one policy, one
	// audit stream — so this crosses clone unchanged, and so does the numbering
	// behind Action.ID.
	Session string

	// ReplaceProcess makes `exec cmd` actually replace this process, and nil
	// — the default — makes it run the command as a child and then stop the
	// script with its status.
	//
	// It is opt-in because this package is a library. A real shell calls
	// execve and becomes the command; a Runner embedded in some other program
	// doing that would replace *that* program with whatever a script named,
	// which is not a shell feature but a way to lose a program. The core's
	// `cd` declines to call os.Chdir for the same reason and much smaller
	// stakes.
	//
	// A program that *is* a shell says so by setting this, and interp does
	// not provide the implementation: reaching for syscall.Exec is the
	// caller's decision to make, in the caller's own code, where it is
	// visible. cmd/sh and the dialect binaries set it via driver.
	//
	// It returns only on failure — a successful replacement does not come
	// back — and the error it returns is reported as the exec having failed.
	//
	// files is the descriptor table the replacement is to be given: entry i is
	// descriptor i, and a nil entry is a number that must not be open there.
	// It is a separate argument rather than something the hook can work out
	// for itself, because the numbers are the *script's* — a Runner's
	// descriptor 3 is some other number in the process, and which descriptors
	// are the script's to hand out is a question only this package can answer.
	//
	// It starts at 0 rather than at 3, which is where InheritedFiles is read
	// from and where os/exec's ExtraFiles begins. A child is handed its named
	// streams separately, by a package that will copy bytes through a pipe for
	// a stream that is not a file; a replacement is this process, so 0, 1 and
	// 2 have to say the right thing before the execve like every other number,
	// or `exec >log; exec cmd` writes to the terminal. Entries 0 to 2 are nil
	// wherever the stream is not a file, and the nil closes the number there
	// as it does anywhere else in the table.
	//
	// dir is the directory the replacement is to start in, which is this
	// Runner's and not the process's: `cd /tmp; exec pwd` prints /tmp in
	// every shell in the panel, and a Runner's `cd` never moved the process.
	// The hook moves the process there just before the execve.
	ReplaceProcess func(dir, path string, argv, env []string, files []*os.File) error

	// UnplaceableDescriptor reports a descriptor number ReplaceProcess cannot
	// hand the replacement, and nil — the default — means every number can
	// be.
	//
	// A process that is a shell written in Go shares its descriptor table with
	// the runtime, and the runtime's own descriptors cannot be written over:
	// the poller finding a script's file on its number is a fatal error. So
	// the hook leaves those numbers alone, and this is how the script hears
	// about it. bash says `59: Bad file descriptor` for a number it cannot
	// hold, and that sentence is what an explicit `exec cmd` writes before
	// replacing the shell without the descriptor. A last command the shell
	// would have become rather than forked is forked instead, which is a
	// choice the script cannot see and keeps the descriptor.
	UnplaceableDescriptor func(fd int) bool

	// DieBySignal ends this process with the signal a script sent it and had
	// no handler for, and nil — the default — stops the script with 128 plus
	// the number instead.
	//
	// Opt-in for the reason ReplaceProcess is. `kill -INT $$` in a real shell
	// kills the shell; the same line in a Runner embedded in some other
	// program would kill *that* program, and a library that can be talked
	// into killing its host by the text it was asked to interpret is not a
	// library. So interp decides *when* — after the script has stopped and
	// the EXIT trap has had its turn, which is the order a shell uses — and
	// the caller decides whether, in the caller's own code.
	//
	// It does not return on success. The status matters even so: a process
	// killed by a signal and one exiting with 128 plus the number are the
	// same number to `$?` and different to `wait`, which is a difference the
	// corpus records.
	DieBySignal func(sig syscall.Signal) error

	// EditLine hands a command this shell's own line editor: a prompt, text
	// already on the line, and back whatever the person accepted.
	//
	// Nil — the default — is a shell with no editor to re-enter, which is a
	// script, a `-c` line, a hook and every embedder. Opt-in for
	// ReplaceProcess's reason: a Runner in another program has no terminal to
	// take raw, and deciding to take one is the front end's to make in its own
	// code. See editline.go for what the request and the endings mean.
	//
	// It is the one seam here that runs from the shell *to* the editor. Every
	// other one — running a widget, drawing a prompt, coloring a line — runs
	// the other way, and this exists because a builtin that hands a person a
	// line to edit cannot be written any other way round.
	EditLine func(req LineEdit) (string, LineEditEnd)

	// GuardConcurrent runs work this shell put on a goroutine of its own — a
	// background job, either half of a pipeline, a coprocess, a process
	// substitution — and is where a panic in that work is dealt with.
	//
	// Opt-in for the reason ReplaceProcess and DieBySignal are, and for the
	// reason this package panics at all. interp panics when an invariant of
	// its own breaks, because a library that swallows a broken invariant
	// hands its caller a wrong answer where it could have handed back
	// nothing; a front end that has decided the process *is* a shell may
	// decide otherwise, and internal/panicguard is that decision. Nil leaves
	// the work bare, so a panic on it ends the process — which is the honest
	// answer and the one a library owes.
	//
	// `recover` reaches only the goroutine that panicked, which is why this
	// exists as a hook rather than as something a caller can wrap from
	// outside: the guard a front end already puts around a run is on the
	// calling goroutine, and every goroutine named above is out of its reach.
	//
	// It is called *on* the new goroutine, with the work as its argument;
	// starting the goroutine stays here. A hook that decided where the work
	// ran could run it on the calling one, and the shell waits for a
	// background job to report its process before it goes on — so a hook
	// meaning well would deadlock the shell it was protecting.
	//
	// The second argument is where a report about the panic goes: the
	// shell's own error stream, with the lock this package puts over a
	// caller's io.Writer already on it. Handed over rather than left to be
	// assumed, because a front end writing to the stream it supplied would
	// be a second writer with a lock of its own, and two locks over one
	// writer exclude nothing — which is the argument lockedWriter is built
	// on, arriving here from the other side.
	//
	// What it may not do is skip the work, and it is not asked to clean up
	// after it. Everything a goroutine of ours owes the rest of the shell —
	// a job's status, a pipe's end, an element's place in a pipeline — is
	// handed over once this returns, whether the work returned or panicked,
	// so what a recover here reports is a broken shell rather than a hung
	// one. That it happens *after* this returns is also the guarantee that a
	// report is written before whatever was waiting carries on.
	GuardConcurrent func(work func(), errs io.Writer)

	// ParseCache keeps the trees of the files this shell sources and the
	// startup files it reads, between one run and the next. Nil — the
	// default — parses every file every time; see ParseCache.
	ParseCache ParseCache

	// aliasGen counts changes to the alias tables, and aliasSums holds a
	// fingerprint of each table as of one count: what the parse cache keys
	// a read's alias answers on. See parseAsker.AliasTable.
	aliasGen  uint64
	aliasSums [3]aliasSum

	// SetUmask sets this process's file-creation mask and returns the one it
	// replaced. Nil — the default — means this shell has no umask to offer
	// and the builtin is refused.
	//
	// Opt-in for the reason ReplaceProcess and DieBySignal are. A umask is
	// *process* state: a Runner embedded in some other program would be
	// changing that program's mask for every file it writes afterwards, on
	// the say-so of the text it was asked to interpret. So interp decides
	// when, and the caller decides whether, in the caller's own code.
	//
	// One hook rather than a reader and a writer, because the system call is
	// one: it always sets, and returns what was there. Reading without
	// changing is setting the old value straight back, and the read that
	// learns this shell's starting mask is the same call that empties the
	// process's — which is what a caller is agreeing to here. Offering it
	// hands the mask over: the shell keeps it in a field of its own, masks
	// the modes it creates with by hand, and puts it back on the process
	// only for the length of a fork, so that a child inherits it. See
	// umaskscope.go, and #2949 for why a mask held in the process could not
	// be a body's own.
	SetUmask func(mask int) (old int, err error)

	// ChangeIdentity makes this process become another user or group id, the
	// way assigning zsh's `UID`, `EUID`, `GID` or `EGID` does. Nil — the
	// default — means this Runner may not change who the process is, and the
	// dialect answers the assignment without asking the system. See
	// interp/identity.go.
	//
	// Opt-in for the reason SetUmask is, and with more at stake: an identity
	// is the process's, so a Runner embedded in some other program that took
	// it from the text it was handed would be changing who its *host* is.
	ChangeIdentity func(which Identity, id int) error

	// LocaleCharset answers whether the C library would load a locale name,
	// and the codeset of its character type where it would. whole asks for
	// every category, which is what LC_ALL and LANG ask for. Nil — the
	// default — reads the encoding off the name as written. See
	// interp/localeloaded.go.
	LocaleCharset func(name string, whole bool) (codeset string, ok bool)
	// ctype is what LocaleCharset last settled. See ctypeInForce.
	ctype ctypeState

	// StartWithDispositions runs start — a process start, or the replacement
	// of this process by `exec` — with every signal in ignore ignored and
	// every signal in reset back at its default for its length, so that what
	// start makes inherits them, and puts the process's own handling back
	// afterwards. Nil — the default — means this Runner may not touch the
	// process's dispositions, and a command it starts begins with the
	// signals the process has. See interp/childdispositions.go.
	//
	// It is how a shell with no fork of its own gives a child what a fork
	// would have: a subshell's `trap ''`, an asynchronous list's INT and
	// QUIT, and the default back for a signal the shell ignores and a
	// subshell does not. Only an ignore crosses exec, and an ignore is the
	// process's, so the window is as short as the start.
	//
	// The hook may decline a signal it cannot hand over, and leave it as it
	// is. Whatever it ignores, signal.Ignore takes every subscription the
	// process had for it away; interp puts back its own Runners' and this
	// module's other subscribers' once the hook returns, and the hook puts
	// back anything of its own. HUP and INT need a subscriber afterwards:
	// a signal the runtime finds ignored when it starts is one it leaves
	// ignored when the last subscription goes, and after the window that is
	// these two.
	StartWithDispositions func(ignore, reset []syscall.Signal, start func() error) error

	// SetSignalDisposition is the process's half of a top-level `trap`: with
	// ignore true it makes this process ignore sig, for `trap '' SIG`, and
	// with ignore false it hands sig back to the process's default, for
	// `trap - SIG`. Nil — the default — means this Runner may not touch the
	// process's dispositions: an ignore is kept in its own trap table and an
	// arrival it hears is dropped there, a reset takes away only its own
	// subscription, and a command it starts begins with the dispositions the
	// process has. See interp/signals.go.
	//
	// Opt-in for the reason SetUmask is, and it is the same trade. An ignore
	// is the one disposition exec carries into a child — `nohup` is nothing
	// else — so a shell that is the process sets it on the process, and what
	// it starts inherits it. But a disposition is the process's one answer
	// for the signal: os/signal's Ignore and Reset take every subscription the
	// process has for it away, so a Runner embedded in another program that
	// set one would deafen that program's own handlers and every other
	// Runner's, in an order nothing a script does can see (#7044).
	SetSignalDisposition func(sig syscall.Signal, ignore bool)

	// IgnoredOnEntry reports whether the process was ignoring sig when it
	// started, before anything in it changed a disposition. Nil — the
	// default — means nobody knows, which a library Runner never does: the
	// disposition a process was born with is the process's, not the
	// Runner's. A front end that is the process answers it for the signals
	// it can learn it for. See interp/ignoreonentry.go.
	IgnoredOnEntry func(sig syscall.Signal) bool

	// ControllingTerminal names the controlling terminal of the process, and
	// reports false where it has none. Nil — the default — means none, which
	// a library Runner cannot know: the controlling terminal is the
	// process's, and finding out means opening it. A front end answers it.
	// Asked only where a shell holds no terminal on standard input or
	// output; see Runner.TerminalName and interp/terminalname.go.
	ControllingTerminal func() (string, bool)

	// HandleSignal is the process's half of a top-level `trap` with a body,
	// called before the shell subscribes to sig: a front end that answers a
	// signal at the kernel rather than through os/signal — by leaving it at
	// its default action while nothing is arranged for it — puts back what
	// lets the shell survive it. Nil — the default — means this Runner may
	// not touch the process's dispositions, and a subscription is all a trap
	// needs. See driver/signalobserver_linux.go.
	HandleSignal func(sig syscall.Signal)

	// HoldInterrupts arranges for an untrapped SIGINT from outside to be
	// asked about — see InterruptHeld — rather than ending the process
	// outright, for the dialect that holds one while a foreground program
	// runs. Nil — the default — means this Runner may not touch the
	// process's dispositions, and holds nothing. See
	// interp/foregroundinterrupt.go.
	HoldInterrupts func()

	// SettleInterrupts returns once the front end has answered every SIGINT
	// the process had received when it was called. It is called as the
	// last hold HoldInterrupts arranged is about to end, so an interrupt a
	// program sent as it exited is answered as one held for that program
	// and not as one that came after it. Nil holds nothing up. See
	// Runner.foregroundProgramEnded.
	SettleInterrupts func()

	// SettleDeaths returns once the front end has answered every fatal
	// signal from outside the process had received when it was called —
	// handed it over through TakesAFatalSignal, where the shell takes one.
	// It is called as a wait that a death could give up returns, so a
	// signal the program sent before it exited is taken as one that landed
	// during the wait. Nil holds nothing up. See
	// Runner.deathSentAsTheProgramEnded.
	SettleDeaths func()

	// ListenForFatalSignals arranges for the untrapped fatal signals the
	// process would otherwise end on where they land — TERM and INT — to be
	// asked about first, through TakesAFatalSignal, so that a shell with an
	// EXIT trap runs it before it dies of one. Called the first time the
	// shell at the top has such a trap, in a dialect that runs one on a
	// death. Nil — the default — means this Runner may not touch the
	// process's dispositions, and a signal from outside is the embedder's
	// business. See interp/outsidedeath.go.
	ListenForFatalSignals func()

	// StopThisProcess stops this process with sig, one of SIGSTOP, SIGTSTP,
	// SIGTTIN and SIGTTOU: it does not return until something sends
	// SIGCONT. Nil — the default — means this shell is not the process and
	// cannot stop it: `suspend` refuses, and `kill -TSTP $$` carries on as
	// though continued at once.
	//
	// Two callers, and the signal is theirs to choose. `suspend` asks for
	// SIGSTOP, because the keyboard's SIGTSTP can be caught or ignored and is
	// discarded outright for an orphaned process group — the shape a shell
	// run from a script or a harness has — and a `suspend` that came back 0
	// without stopping would be wrong in the direction that matters. `kill`
	// aimed at the shell asks for the signal the script named, because there
	// the kernel's own answer is the one every reference gives: measured
	// 2026-10-29, `kill -TSTP $$` in an orphaned group carries on in bash,
	// ksh93, zsh and dash, where `kill -STOP $$` stops (#7040). So a hook
	// raises what it is handed and decides nothing.
	//
	// Opt-in for the reason ReplaceProcess and DieBySignal are, and the
	// stakes are the same read a third time. A Runner is embedded in other
	// programs; a line of script that could stop the *host* process until
	// somebody found it and sent it a signal is a library that can be talked
	// into hanging its caller by the text it was asked to interpret. So
	// interp decides *when* — after the builtin has checked everything a
	// shell checks before stopping — and the caller decides *whether*, in
	// the caller's own code, where the system call is visible.
	//
	// It returns only on failure, and returning nil means the process was
	// stopped and has since been continued — or that the kernel declined to
	// stop it for one of its own reasons, which is the reference's answer
	// too: `suspend` is 0 in a real shell after a SIGCONT rather than at the
	// moment of the stop, so a hook that came back immediately would report a
	// success the process never had.
	StopThisProcess func(sig syscall.Signal) error

	// WaitForCommand, when set, waits for a command this shell started and
	// reports how it ended — including that it *stopped* rather than
	// finished, which is what ^Z does and what an ordinary wait cannot say.
	//
	// Opt-in for the reason the other process hooks are, and for one more:
	// waiting is the caller's to own because reaping is. A Runner embedded in
	// a program that has its own child-handling must not race it, and a
	// library that called wait4 behind the embedder's back would.
	//
	// Nil means the ordinary wait, which cannot see a stopped command — so a
	// shell without this hook hangs on ^Z rather than returning to a prompt.
	WaitForCommand func(pid int) (Wait, error)

	// PollCommand is WaitForCommand without the waiting: it reports whether a
	// command this shell started has changed state since it was last asked,
	// and `changed` is false when it has not.
	//
	// It is what a job `bg` resumed is finished by. Nothing is blocked on such
	// a job — ^Z left it behind a wait that already returned — so the shell
	// has to ask, and it asks between commands, where it is the only waiter
	// and there is no race over who reaps the child.
	//
	// Nil means this shell cannot ask, and a resumed job then stays listed as
	// running until something waits for it by name.
	PollCommand func(pid int) (w Wait, changed bool, err error)

	// JobEnded, when set, is called the moment a background job finishes, so
	// that the shell around this one can say so without waiting for the next
	// prompt. It is how Semantics.FinishedJobNoticeArrivesAtOnce is served.
	//
	// **It is poked for every background job, and answering it is the front
	// end's decision.** Whether this dialect announces a finished job at once
	// is Runner.NotifiesAsAJobEnds, and that has to be asked on the front
	// end's own goroutine, because the option and the semantics vector it
	// reads are moved — by `set -m`, by `setopt notify` — while jobs are
	// running. A front end that holds the notice for the next prompt arms
	// nothing, and a poke nobody is waiting for is dropped; see
	// repl/jobnotify.go, which asks the question each time round the wait so
	// that an option moved at the prompt still lands. Asking it here as well
	// was #4576.
	//
	// **It carries nothing and renders nothing.** The job table, the job
	// numbers and the `+`/`-` markers are the shell's goroutine's, and this
	// is called from the job's own — so a notice built here would be reading
	// state another goroutine writes. What it says is *look again*, and the
	// front end answers by calling Runner.FinishedJobNotices where it always
	// did, on the goroutine that owns them.
	//
	// Which means it has to be safe to call from any goroutine, and cheap: a
	// front end waiting on a descriptor pokes a pipe and returns. Nil is a
	// shell with nobody to wake, which is every non-interactive route and
	// every dialect but one.
	JobEnded func()

	// TerminalFrozen says the terminal's settings are frozen: a change a
	// command makes to them is undone when it ends, rather than kept for the
	// next one. zsh's `ttyctl -f` sets it and `ttyctl -u` clears it; the front
	// end reads it each time it takes the terminal back (#6105).
	//
	// A field and not a question to the dialect, because it is a fact a
	// script moves at the prompt, and only the front end acts on it. A
	// subshell's copy is its own, which is right: `(ttyctl -f)` freezes
	// nothing in the shell around it.
	TerminalFrozen bool

	// TakeInterrupt, when set, reports whether the person at the keyboard has
	// interrupted the shell since it was last asked, and forgets it.
	//
	// The front end's to answer because only the front end can hear it. interp
	// installs no signal handlers — a library that did would be taking them
	// from the program around it — so a ^C aimed at *this process*, which is
	// what one is whenever the shell is running something of its own rather
	// than an external command, is invisible here. Without it a loop of
	// builtins typed at a prompt cannot be stopped by anything short of
	// closing the terminal.
	//
	// Consulted at the top of every command, and only in an interactive
	// shell: what a *script* does with an interrupt is a different question,
	// answered by the signal itself rather than by somebody typing.
	TakeInterrupt func() bool

	// Foreground, when set, hands the terminal to a process group for as long
	// as it runs, and takes it back afterwards. A pgid of 0 means the shell
	// itself.
	//
	// It is what makes ^C and ^Z reach the command rather than the shell: the
	// kernel sends them to the terminal's *foreground* group, so a command in
	// a group of its own that was never given the terminal cannot be
	// interrupted or stopped at all. Setting WaitForCommand without this is
	// worse than setting neither — the command runs unreachable and the wait
	// has nothing to report.
	Foreground func(pgid int) error

	// SignalGroup, when set, sends a signal to a process group — the pid
	// given is the group's leader. Nil means this shell cannot resume a
	// stopped job, and `fg` and `bg` say so rather than pretending.
	//
	// A group rather than a process because a job is a pipeline as often as a
	// command: resuming only the first of three would leave the rest stopped.
	SignalGroup func(pgid int, sig syscall.Signal) error

	// GetRlimit and SetRlimit read and change this process's resource limits.
	// Nil — the default — means this shell has none to offer and `ulimit` is
	// refused.
	//
	// Opt-in for the reason SetUmask is, and more so: a limit outlives the
	// command that set it and binds everything the process does afterwards,
	// so a Runner embedded in another program must not be able to cap its
	// host's memory or its open files on the say-so of a script.
	//
	// Two hooks rather than one, because these are two system calls — unlike
	// the umask, which only ever swaps.
	GetRlimit func(res Resource) (soft, hard int64, err error)
	SetRlimit func(res Resource, soft, hard int64) error

	// HasRlimit reports whether this build's kernel has a given limit at
	// all. Nil — the default — means every resource this shell names, which
	// is what a test double wants and what the ten shared ones are.
	//
	// It exists because `ulimit -a` is a *table*, and a resource the kernel
	// does not have is not a row that reads zero: it is a row that is not
	// there. Measured across three shells on macOS, which has no
	// RLIMIT_NICE, RLIMIT_SIGPENDING, RLIMIT_MSGQUEUE, RLIMIT_RTPRIO or
	// RLIMIT_LOCKS — bash 5.3, zsh and dash each print their Linux table
	// without those rows, every surviving row byte-identical, including its
	// padding. So the row is dropped and nothing else moves.
	//
	// Separate from GetRlimit returning an error because the two mean
	// different things: "this kernel has no such limit" is a fact about the
	// build and is the table's business, where a failing getrlimit is a
	// fault and should still be reported.
	HasRlimit func(res Resource) bool

	// RlimitOrder is the limits this kernel has, in the order it numbers
	// them, one entry per number. Nil — the default — means no order was
	// supplied and a table that asks for one is printed as the dialect
	// wrote it.
	//
	// It is an order and not a set, which is what separates it from
	// HasRlimit: one shell lists its table in the kernel's own numbering
	// rather than in a layout of its own, so the rows it prints and the
	// sequence it prints them in are both the platform's. Measured
	// 2026-09-18, zsh 5.9.2 on macOS arm64 and 5.9 in the panel's Alpine
	// image: nine rows there in the order the BSD header numbers them and
	// sixteen here in the order asm-generic/resource.h does, each exactly.
	//
	// One entry per *number* is the load-bearing part. Where a kernel spells
	// two limits with one number — macOS numbers RLIMIT_RSS and RLIMIT_AS
	// alike — that shell prints one row, which is why it has no `-m` there
	// and bash, listing its own table, keeps one.
	RlimitOrder []Resource

	// localUnderCommandPrefix is `local` running with a `command` in front of
	// it, which two dialects answer by declaring nothing — see
	// Semantics.LocalThroughCommandDeclaresNothing. Held here rather than
	// passed, because the builtin is reached through the dispatcher like any
	// other and the prefix is two frames up by then.
	localUnderCommandPrefix bool

	// ranNoCommand says the builtin that just returned is a *prefix* builtin
	// that reached nothing — `builtin` with no operand or with a name it has
	// not got, `command` with no operand, `exec` with none. Read by
	// Runner.execThroughThisShell and by nothing else: an `exec` in front of
	// such a word leaves this shell standing, where every other row on that
	// road ends it.
	ranNoCommand bool

	// dashPrecommand is the `-` modifier this command was written with: a
	// dash on the front of an external command's argv[0], and no option scan
	// for the modifiers standing behind it. See PrecommandDash.
	dashPrecommand bool

	// execName is the name an `exec -a` gives every program this shell
	// starts while that `exec`'s words expand and its command runs, in the
	// dialect that reads it that way. See interp/execnameinforce.go.
	execName execNameInForce

	// procSubs are the named pipes this command's process substitutions made,
	// waiting to be removed once it is done with them.
	procSubs []procSubPipe
	// bodyTraceStart is set on a *substitution body's* runner and on every
	// clone it makes: the hold it waits on before its first command, and the
	// mark its first trace line sets. Nil on the shell's own runner, which is
	// what keeps the shell's own tracing from answering for a body. See
	// interp/procsubtracestart.go.
	bodyTraceStart *bodyTraceStart
	// enclosingProcSubs are the substitutions of the commands this one runs
	// inside — a function call's `f <(cmd)`, or the command a subshell,
	// pipeline element or command substitution was cloned from. Handed to a
	// child by number and never closed here: they belong to the command that
	// made them, and a command inside a function finishing is not that
	// command finishing. `f() { local p=$1; cat "$p"; }; f <(echo x)` is `x`
	// in bash 5.3.20 and was a bad file descriptor here, because the `local`
	// took the call's pipes with it on its way out.
	enclosingProcSubs []procSubPipe
	// releasedSubstFds are the descriptors a *fork* would have closed on the
	// way into a process substitution's body: the parked ends of the
	// substitutions this shell is running inside. A substitution nested in
	// another one's body takes the outer's number in bash, because the fork
	// that runs the body closes it there; a body here is a clone in the one
	// process there is, so the number has to be released by bookkeeping. See
	// substFdView, which is what this becomes at the park.
	releasedSubstFds []int
	// heldNumbers are the descriptor numbers the shell being imitated holds
	// for its own plumbing at this point and this one does not: saved copies
	// of the streams a redirection list replaced, and a pipeline's reading
	// ends. Empty outside the dialect that counts them. See heldnumbers.go
	// and Semantics.OwnDescriptors.
	heldNumbers []heldNumber
	// bodyOutput is the output of the command substitution this runner is
	// inside, as the dialect that numbers it holds it, or nil. See
	// heldnumbers.go.
	bodyOutput *bodyOutput
	// entering is what the next redirection list this runner applies owes
	// for the runner having been entered as a pipeline element or a
	// background job. See elementEntry.
	entering elementEntry
	// madeFirst are the process substitutions of the redirection list being
	// applied, made before any of its redirections and waiting for the
	// expansion of their word to take them. See redirHolds.makeFirst.
	madeFirst []madeFirstSubst
	// heldProcSubs are the ones removeProcSubs could not finish with, because
	// one of this shell's *own* descriptors was still open on the pipe —
	// `exec > >(cmd)` is the shape. They keep until the shell itself ends,
	// which is the descriptor's real lifetime; see endHeldProcSubs.
	heldProcSubs []procSubPipe

	// bodies holds the writing substitutions' bodies no command waited for,
	// in the dialect that does not wait at the command that named one — see
	// Semantics.WritingSubstitutionIsWaitedForAtTheCommand. Their pipes and
	// names are already gone; what is left is a goroutine still writing into
	// a stream, and the join has to happen before whoever is reading that
	// stream stops reading it.
	//
	// **Shared with a clone rather than copied, and that is the measurement.**
	// A body writes into the stream it was given, and the question is which
	// scope owns that stream. Measured 2026-09-15 on bash 5.3.15 and ksh93,
	// with a body that outlives its input:
	//
	//	( printf P | tee >(read -r x; sleep .3; printf "[%s]" "$x") >/dev/null )
	//	printf AFTER
	//
	// writes `AFTER` and then `[PIPE]`, so a subshell and a pipeline element
	// are *not* the boundary: the bytes arrive after the whole script. The
	// same body inside a command substitution is a different answer — bash
	// captures it into the value, after everything the substitution's own
	// commands wrote — so that one *is* a boundary, and ownsBodies is what
	// says which runner is holding a list of its own.
	//
	// ksh93 loses those bytes instead of capturing them, which is a third
	// answer and not one worth reproducing: it is a dropped write.
	bodies      *pendingBodies
	ownsBodies  bool
	procSubHome *procSubDirs
	// strays holds the earlier elements of each pipeline that ended with its
	// last element and left them running, in the dialect that does. Shared
	// with every clone, like bodies, and joined by the runner that owns it
	// when it ends. See strayelements.go.
	strays     *strayElements
	ownsStrays bool
	// pipeEnd is set on the runner that is a process substitution's *body*,
	// and is the end of that substitution's pipe the shell holds. It is
	// there so a job the body backgrounds can keep the pipe open past the
	// body's return, which is what a fork gives a real shell for nothing.
	// See substEnd.
	pipeEnd *substEnd
	// bodyAnchor is the process group a body a real shell would have *forked*
	// leads here: a subshell, a command substitution, a pipeline element, a
	// background job or a process substitution's body. Nil on the shell
	// itself, which has a process and needs no stand-in for one.
	//
	// One field for all five, deliberately. Each of them reconstructs the
	// body's lifetime differently — a subshell's is its own run, a job's is
	// the job's, a substitution's is the family's — and the *question* a
	// script asks inside them is the same one, so the answer is the same
	// mechanism with five different releases rather than five mechanisms.
	// See procanchor.go, and Runner.anchorForkedBody for where it is set.
	//
	// Copied by clone, which is what a body nested in another body wants
	// until it overwrites it: a `( … )` inside a `<(…)` whose own body never
	// asked still names the substitution's group, which contains it.
	bodyAnchor *procAnchor
	// process is the process a real shell would be running this body in, set
	// beside bodyAnchor at the same five places and nil on the shell itself.
	// Copied by clone, because a clone that is not a fork — a function, an
	// eval — is still the same process. See Process.
	process *Process
	// noticedJobs is the jobs this shell has learned have finished, which
	// is what the one dialect that drops such a job drops. Replaced rather
	// than written, so a clone may share it. See Runner.noticeFinishedJobs.
	noticedJobs map[*Job]bool
	// substRan records that a command substitution reported a status while
	// the command now running was being expanded — its words and then its
	// assignments alike, which is why it is cleared at the top of simple()
	// and not beside either of them. A command that runs nothing answers
	// with the last of those; see the len(argv) == 0 block there.
	substRan bool
	// expanded carries the right-hand side an assignment's caller has
	// already expanded, so assign() does not expand the same word a second
	// time — see Runner.assignValue.
	expanded *expandedAssign
	// streams holds one lock per stream the caller supplied, shared with
	// every subshell — see lockedWriter.
	streams *streamLocks

	// frames is the call stack: a function entered or a file sourced, and
	// nothing else. The script itself is not one of them — it is the floor
	// under them, which CallStack adds.
	frames []Frame
	// scriptFile is the file the shell was given, which only the front end
	// knows. Empty for `-c` and for a Runner nobody told.
	scriptFile string
	// scriptAbsFile is scriptFile made absolute when it was set. See
	// Runner.CurrentFilePath.
	scriptAbsFile string
	// callerLine is the line the last call left behind. See
	// interp/callerline.go.
	callerLine int
	// lastErrno is the number the last system call this shell made on a
	// script's behalf failed with. See interp/errno.go.
	lastErrno int

	// funcOrigins is where each function's body came from. Two facts, in one
	// table because they are recorded at one moment and a route that wrote
	// half of one would be a route with no origin at all.
	funcOrigins map[string]funcOrigin
	// funcOriginsShare, cmdHashShare and assocShare count the runners
	// holding those tables while a clone and its parent share them. See
	// sharedtable.go.
	funcOriginsShare, cmdHashShare, assocShare *tableShare
	// exportedFuncs are the functions written into a command's environment,
	// and funcExportPrefix/Suffix are what the entry is called. Only one
	// dialect carries functions that way, so the naming comes from it.
	// functionLayout and exportedFunctionLayout are how this shell arranges
	// a function it has to say back — see SetFunctionLayout.
	functionLayout syntax.Layout
	// bodyTexts are function bodies functionBodyText has printed under
	// functionLayout, by declaration. See bodytext.go.
	bodyTexts map[*syntax.FuncDecl]string
	// scriptListingLayout is how this shell writes a whole script back when
	// the invocation asked for the program rather than a run of it — see
	// SetScriptListingLayout and Semantics.ScriptListingOption.
	scriptListingLayout    syntax.Layout
	exportedFunctionLayout syntax.Layout
	exportedFuncs          map[string]bool
	// withdrawnFuncs are the script's functions switched off — see
	// withdrawnfunction.go. Cloned into a subshell with funcs.
	withdrawnFuncs map[string]withdrawnFunction
	// openRun is what the running command is inside, for a prompt's
	// open-state field, and openRunBody the body of the function being
	// called, whose braces are not drawn. See openruntime.go.
	openRun     []string
	openRunBody syntax.Command
	// readonlyFuncs are the functions a script has frozen, in the one dialect
	// with the notion — see Semantics.FunctionAttributeLetters. A name in here
	// cannot be redefined and cannot be unset, and both refusals are the
	// function table's rather than the variable table's: `readonly f` and
	// `readonly -f f` freeze two different things under one word.
	readonlyFuncs map[string]bool
	// tracedFuncs are the functions a `-ft` line has marked, in the one
	// dialect that spells the trace that way — see
	// Semantics.FunctionAttributeLetters. The mark is recorded and listed
	// back; whether a marked function then runs with the trace on is
	// Runner.SetTracedFunctions' answer and that dialect has not filled it
	// in, so this is the listing's record alone (#3051).
	tracedFuncs map[string]bool
	// caseFuncs is the case letter — `l`, `u` or `c` — a function line has
	// put on each function, in the one dialect where those are attributes
	// of a function; one letter per function, since each takes the others
	// off. Recorded and listed back and read by nothing else. See
	// interp/functionattribute.go.
	caseFuncs map[string]rune
	// funcTraceMarks are the letters each function holds of
	// Semantics.FunctionTraceLetters — the *other* trace mark, the one that
	// turns the `xtrace` option on for a call rather than deciding which
	// traps it inherits. Deliberately not tracedFuncs above: the two letters
	// look alike and mean different shells' different things. See
	// interp/functiontrace.go.
	funcTraceMarks map[string]string
	// warnNestedFuncs are the functions `functions -W` has marked. See
	// Runner.warnsInThisBody.
	warnNestedFuncs map[string]bool
	// xtraceBoundToTheBody is set for the length of a call whose mark says
	// the trace stops at this body, so that entering a function it calls
	// turns the option back off. See
	// Semantics.FunctionTraceLettersBoundToTheBody.
	xtraceBoundToTheBody               bool
	importedFuncs                      bool
	funcExportPrefix, funcExportSuffix string
	// undefinedFunctionFiles is the dialect's answer to "which file will
	// this undefined function be read from", where it already knows. See
	// SetUndefinedFunctionFiles.
	undefinedFunctionFiles func(name string) (string, bool)
	// undefinedFunctions is the dialect's answer to "has this function's body
	// been read yet, and what does a listing write where it has not" — see
	// SetUndefinedFunctions. Nil in a shell with no such thing, which is two
	// of the four.
	undefinedFunctions func(name string) (string, bool)
	// tracedFunctions is the dialect's answer to whether a function runs with
	// the trace on — see [Runner.SetTracedFunctions].
	tracedFunctions func(r *Runner, name string, keyword bool) bool
	// xtraceByMark is the trace a *function's own mark* turned on, which is
	// not the `set -x` option and does not behave like it: it lasts for one
	// body and does not reach a function that body calls. See
	// Runner.tracing, which is what every reader asks instead of reading the
	// option directly.
	xtraceByMark bool
	// loadUndefined is how the dialect reads the body of a name the shell is
	// still waiting for — see [Runner.SetUndefinedFunctionLoader].
	loadUndefined func(r *Runner, name string) bool
	// markUndefinedFunctions is the write half of the same seam: how this
	// shell marks a name to be defined later. Nil in a shell with no such
	// thing — see SetFunctionMarkedUndefined.
	markUndefinedFunctions func(r *Runner, names []string, letters string, remove bool) int
	// infixConditionLoaded and regexOperatorLoads are the dialect's module
	// load state for an infix condition, asked and moved. See
	// SetInfixConditionLoaded.
	infixConditionLoaded func(r *Runner, op string) bool
	regexOperatorLoads   func(r *Runner)
	// markedFunctions is the third of the same seam: which names hold the
	// marks a set of letters spells, which is what narrows a listing that
	// carried them and no operands. Nil in a shell with no such thing — see
	// SetMarkedFunctions.
	markedFunctions func(r *Runner, letters string) []string
	// reservedWords is the dialect's own answer to which words this shell
	// classes as reserved, for a shell whose table is not its parser's. Nil
	// in the four where the two are the same thing, and the grammar answers
	// then — see [Runner.SetReservedWords].
	reservedWords func(name string) bool

	// SetUp is what a front end does to a Runner beyond filling in its
	// exported fields — a dialect's own adjustment to the builtins, the ties
	// it installs, the prompt table — so that a shell *this* package has to
	// build for itself is built the same way.
	//
	// There is one such shell and it is not a subshell: the fresh one a file
	// the kernel would not start is run in, which must not inherit the
	// caller's functions or unexported variables and so cannot be a clone.
	// See noexecscript.go. Building it from the exported fields alone got
	// everything a field carries and nothing else, so a shebang-less script
	// found `$RANDOM`, `$SECONDS` and `$BASH_VERSION` empty and had none of
	// the builtins a dialect registers — a fresh shell in a sense no real
	// shell is fresh, since an execve of the same binary would have run all
	// of that on the way up.
	//
	// A field rather than a call, for the reason ReplaceProcess and
	// InheritedFiles are fields: composing a shell is the front end's job,
	// and interp may not reach for a dialect package — the import runs the
	// other way. Nil is a Runner nobody composed, which is every embedder
	// that builds one by hand and is the behavior this had before.
	SetUp func(*Runner)

	// InheritedFiles are the descriptors this shell was *started* with beyond
	// the three named streams — what `sh 3<&0 script` puts on 3 — laid out
	// the way childFiles hands them back: entry i is descriptor 3+i, and a
	// nil entry is a number nothing was inherited on.
	//
	// A fact the front end hands in, never one this package discovers, and
	// that is the whole of why it is a field. Finding them means reading the
	// *process's* open descriptors and asking which of them would survive an
	// exec, and a Runner embedded in another program would then publish that
	// program's own descriptors to a script it was asked to interpret — a
	// database handle or a listening socket reachable as `<&3` because the
	// embedder happened to hold one. So interp takes what it is given: driver
	// looks, because a binary that *is* the shell is the one place the
	// process-wide question is the right one to ask, and an embedder decides
	// for itself by filling this in or leaving it empty.
	//
	// The files are the shell's own. driver duplicates each inherited
	// descriptor rather than adopting it by number, so that closing one here
	// is closing a copy: a caller's descriptor is the caller's to close, and
	// a table entry that went out from under this process would leave every
	// later child built on a descriptor that is no longer there.
	InheritedFiles []*os.File

	// ProcessAnchor names a program that does nothing and exits when its
	// standard input reaches end of file. It is what lets a process
	// substitution's body have a **process group of its own** — see
	// procanchor.go for why a group is the answer to a question that looks
	// like it is about a process, and for which scripts ask it.
	//
	// A field for the same reason InheritedFiles above is one, and the same
	// split. Starting a copy of the shell is a fact about *this process* —
	// where its own program lives on disk — and a library may not reach for
	// it: a Runner embedded in some other program would be starting copies of
	// that program, which is not a placeholder but a second instance of
	// whatever the embedder is. So driver looks, because a binary that is the
	// shell is the one place the question is the right one to ask, and an
	// embedder decides by filling this in or leaving it empty.
	//
	// Empty is a shell whose substitution bodies have no group, which is what
	// every body had before this existed: the parameter that would report one
	// answers as it did, and nothing else changes.
	ProcessAnchor []string

	// JobControl says this shell reports its jobs to a person: it announces
	// one when it is backgrounded and says so when it ends.
	//
	// The front end's to set, and only for a prompt. A script is told
	// nothing by any shell in the panel — `sh -c 'sleep 1 &'` announces
	// nothing anywhere — and a Runner embedded in another program has no
	// person to tell.
	JobControl bool

	// Interactive says this shell is an interactive one, which `$-` reports
	// as `i` and which a script reads to tell a session from a batch run.
	//
	// The front end's to set, and it is a fact carried *in* rather than one
	// interp discovers: a library Runner has no standing to ask the process
	// whether anybody is watching, and the answer would be wrong anyway —
	// the embedder's standard input is not this shell's invocation. `-i`,
	// or nothing to run and a terminal, is the whole of the question and
	// `driver` is where it is asked.
	//
	// Not the same as JobControl, though a prompt sets both. This one says
	// what the shell *is*; that one says there is somebody to announce a job
	// to. Measured, ksh93 is the only shell in the panel that turns the
	// monitor on for `-i script.sh`, so the two do not move together.
	Interactive bool

	// AtPrompt says the text this runner is running was **typed at a
	// prompt**, which is a question about where the input came from rather
	// than about which shell is reading it — the third route beside a script
	// file and a program on standard input.
	//
	// It decides how a run-time diagnostic is located, through
	// Diagnostics.ForPrompt: measured 2026-09-11, no shell in the panel
	// writes a line number for one. `nosuchcmd` at a prompt is
	// `bash: nosuchcmd: command not found`, `zsh: command not found:
	// nosuchcmd` and `ksh: nosuchcmd: not found`, where the same failure in a
	// script names a line in all three. Every line typed at a prompt is line
	// 1, so a number there says nothing whatever it is (#2024, the run-time
	// half of #1892).
	//
	// The front end's to set, for the reason Interactive is: a library Runner
	// has no standing to ask the process where its program came from. Not the
	// same question as Interactive either — that one says what the shell *is*
	// and this one says what it is reading — and they part company inside a
	// **sourced file**, which is a file however it was reached. See
	// Runner.diag, which stops applying the prompt's wording there.
	AtPrompt bool

	// LeavingWord is the word this shell writes as `exit` ends it, where the
	// front end has decided it says one — an interactive session, on a route
	// whose dialect speaks it. The front end writes it itself as the session
	// ends; the runner needs it only for an `exit` that does *not* end the
	// session, which a job held back. See Runner.HoldsExitForJobs (#6058).
	LeavingWord string

	// NotFoundHint is a second line to write after a bare name was not
	// found, and nothing where it returns the empty string or is nil.
	//
	// A seam and not a wording, because the only useful thing to say here is
	// a thing this package may not know. `whence` is a real builtin one
	// keystroke away in two of the presets, and to the core it is
	// indistinguishable from a typo — but `syntax` and `interp` may not
	// import a dialect or name a shell, which is what TestNothingHereIsAShell
	// enforces, so the core can never learn that. The binary that maps a name
	// to a preset can, and it is the only one that may: a binary claiming to
	// *be* bash must print what bash prints and nothing after it.
	//
	// Written after the diagnostic and never instead of it. The first line is
	// what a script parses, and it is byte-identical with or without this.
	NotFoundHint func(name string) string

	// BeforeDiagnostic, where it is set, is called with the stream a
	// diagnostic is about to be written to, before a word of it is — the one
	// moment a front end drawing something on the terminal can get out of the
	// way of it (#6085).
	//
	// zsh's line editor needs exactly this: a widget's function that hits an
	// error has the editor end the row the line is on before the message, so
	// the message gets a row of its own and the prompt is drawn afresh under
	// it. Measured 2026-10-05 through a pseudo-terminal against zsh 5.9.2,
	// and **the deciding variable is who writes, not whether the error is
	// fatal**: `typeset -Q x`, `cd /nx` and `kill -9 999999` carry on and
	// still get the fresh row, while `command not found` and a command that
	// would not start — which zsh's forked child writes — never do, nor
	// does anything a subshell writes. So it is called from errf, the door
	// diagf and every hand-spelled diagnostic already go through, and from
	// nowhere else: a second door is how a message comes to be written at
	// the cursor because its site went round the first. What goes to the
	// same stream and is *not* a diagnostic — the trace, a job's notices, a
	// prompt — says so by going through noticef.
	//
	// The stream is passed so the caller can tell where the words are going:
	// `cd /nx 2>/dev/null` writes nothing to the terminal, and zsh leaves the
	// row alone there too. Not inherited by a subshell — see clone — and not
	// called for what cannotRun writes, which is the child's in zsh.
	BeforeDiagnostic func(to io.Writer)

	// diagnosingForTheChild is true while cannotRun writes, which is a message
	// the shells this one is measured against write from the forked child —
	// so it is not one a line editor gets out of the way of. See
	// Runner.BeforeDiagnostic.
	diagnosingForTheChild bool

	// UserHomeDir answers `~user`: the home directory of the user so named,
	// and false where the system has no such user.
	//
	// A hook rather than an `os/user` call down here, for the reason lookPath
	// reads this Runner's PATH rather than the process's — the core may not
	// ask the *process* a question the Runner should hold. A Runner with no
	// hook leaves `~user` exactly as it was written, which is the right
	// default for a library embedded in a program that has no business
	// reading a password file, and which is what this package did
	// unconditionally before (#2191).
	//
	// It answers for `~user` alone. A **named directory** — `hash -d
	// name=dir` and then `~name` — is a table this shell owns and is asked
	// first: measured on zsh 5.9.2, `hash -d root=/tmp; print -r -- ~root`
	// is `/tmp` where the same line without the assignment is `/var/root`.
	//
	// **An empty name asks for the user the process runs as**, which is the
	// one question about the database that has no name in the script to
	// carry it: a bare `~` on a column that reads a password entry when
	// `HOME` is unset. No user is called the empty string, so the name space
	// is free to mean it, and a hook that does not expect the convention
	// answers false and leaves the word as written — the same as no hook.
	// See Semantics.TildeWithNoHome.
	//
	// The binaries wire it to `os/user` in driver, where process-wide
	// questions belong. A test must not: `internal/testenv` exists because
	// a test that reads the real user database passes on a laptop and fails
	// on a runner with no such user.
	UserHomeDir func(name string) (string, bool)

	// DynamicDirectoryFunctions names the functions a `~[name]` tilde and a
	// prompt's `%~` ask about a dynamic named directory, in the order they
	// are asked. Nil means the bracketed tilde is not a construct of this
	// dialect. See dynamicdir.go.
	DynamicDirectoryFunctions func(r *Runner) []string

	// NumberedTildeSwapsItsSigns says whether `~+N` counts from the bottom of
	// the directory stack and `~-N` from the top, where the dialect has an
	// option that swaps them — zsh's `pushdminus`, measured 2026-10-03 on
	// zsh 5.9.2 over a stack of four: `~+1` is the entry above the bottom and
	// `~-1` the one below the top, and a bare `~1` still counts from the top.
	// Nil is never.
	NumberedTildeSwapsItsSigns func(r *Runner) bool

	// Terminal says this shell has a terminal, which is the fact job control
	// turns on: the kernel hands SIGINT and SIGTSTP to whatever process group
	// owns one, so a shell with none has nothing to hand a job and nothing to
	// take back.
	//
	// The front end's to set, and carried *in* for the reason Interactive is:
	// a library Runner has no standing to ask the process what descriptors it
	// was handed, and the embedder's terminal is not this shell's.
	//
	// Not the same question as JobControl, and the difference is measured
	// rather than tidy. That one says there is a *person* to announce a job
	// to, which is a prompt and nothing else; this one is true of any route
	// started from a terminal, and it is the one `set -m` turns on: on a
	// pseudo-terminal, `set -m` inside plain `zsh -c` is granted and puts `m`
	// in `$-`, and the same string on a pipe is `can't change option: -m` at
	// 1. All five of the panel grant it with a terminal. Asking JobControl
	// there answered the person question with the terminal's name and refused
	// every script that had one (#1720).
	Terminal bool

	// TerminalSpeed is the output speed in bits per second of the terminal an
	// interactive shell set up at startup, or 0 where it set none up. A
	// dialect that pads a description's `$<n>` delays reads it — see
	// dialect/zsh's padded. The front end's to set, for the reason Terminal
	// is.
	TerminalSpeed int

	// LoginShell says this shell was started as a login shell — a dashed
	// `argv[0]`, which is what `login` and a terminal emulator's "run as a
	// login shell" does, or an explicit `-l` / `--login`.
	//
	// The front end's to set, and carried *in* for exactly the reason
	// Interactive is: which word started the process and what it looked
	// like is an invocation fact, and a library Runner reached through Run
	// never saw an argument vector. `driver` decides it — see
	// driver.LoginShell and source.loginShell, which take either route —
	// and hands it over here.
	//
	// What reads it is `$-`, through Semantics.LoginShowsLInDollarDash,
	// where the panel splits 4-2. Nothing else in this package does: which
	// startup files a login shell reads is `driver`'s, and it has the fact
	// first-hand there (#1034).
	LoginShell bool

	// StartupFilesSuppressed says the invocation asked this shell to read
	// none of its startup files — the escape hatch a person reaches for when
	// the file that breaks the shell is the one it reads to start.
	//
	// The front end's to set, for the reason LoginShell above is: which
	// options an argument vector carried is an invocation fact, and a
	// library Runner reached through Run never saw one. `driver` decides it
	// from Semantics.StartupFileOptions.SuppressAll — zsh's `-f` and
	// `--no-rcs` — and hands it over here.
	//
	// It is what the invocation *asked for* rather than a tally of the files
	// that were read, which is measured: `zsh -c cmd` reads `.zshenv` and
	// still answers `rcs` on, and `zsh -f -c cmd` reads nothing and answers
	// it off. Nothing in this package reads it; the one shell whose option
	// namespace publishes the fact is zsh, whose `rcs` is the name for it,
	// and which startup files are actually read is `driver`'s own question
	// with the fact first-hand there (#1864).
	StartupFilesSuppressed bool

	// SystemStartupFilesSuppressed says the invocation asked this shell to
	// skip the files in the machine's own directory and read the person's
	// own — the narrower escape hatch, for a `/etc` file that is wrong on a
	// shell whose `~` files are not.
	//
	// The front end's to set, for the reason StartupFilesSuppressed above is,
	// and from the option beside it: Semantics.StartupFileOptions.
	// SuppressSystem — zsh's `-d` and `--no-globalrcs`.
	//
	// A second field rather than a reading of the first, because the two
	// suppress different files and a shell may be told both: `zsh -f -d`
	// answers `rcs` off and `globalrcs` off, and `zsh -d` alone answers
	// `rcs` on. Nothing in this package reads it; the one shell whose option
	// namespace publishes the fact is zsh, whose `globalrcs` is the name for
	// it, and which files are actually read is `driver`'s own question with
	// the invocation first-hand there (#4733).
	SystemStartupFilesSuppressed bool

	// withdrawnParams holds what a dialect's module selection took out of the
	// parameter tables, keyed by name, so the name reads as an ordinary unset
	// one until the selection puts it back. See withdrawnparameter.go.
	withdrawnParams map[string]withdrawnParameter

	// dynamicAssocElements is the *one-key* reading of a produced
	// association, where DynamicAssocs is the whole-table one. Both are
	// answers to the same question and the pair exists because producing
	// every key to hand back one is the difference between a lookup and a
	// walk: `$functions` holds a body per name and rendering all of them to
	// answer `${functions[precmd]}` was measured at thirty milliseconds a
	// read. Unexported for the reason dynamicAssocWriters is — nothing reads
	// this table back — and optional, since a producer cheap enough to run
	// whole needs no second entry point. See SetDynamicAssocElement.
	dynamicAssocElements map[string]func(*Runner, string) (string, bool)
	// dynamicAssocElementsPure names the one-key readings above that do
	// nothing but answer, so a read of one may be made more than once. See
	// MarkDynamicAssocElementPure.
	dynamicAssocElementsPure map[string]bool

	// dynamicAssocKeys is the *keys-only* reading of a produced association:
	// the third of the pair above, for the reads that substitute the names
	// and never look at what they hold. `${(k)functions}` is the case that
	// earned it — the whole-table producer renders a body per function, and
	// a plugin manager that snapshots the function names around every plugin
	// it loads asks for that list dozens of times a startup. Unexported and
	// optional for the reasons dynamicAssocElements is. See
	// SetDynamicAssocKeys.
	dynamicAssocKeys map[string]func(*Runner) []string

	// dynamicArrayWriters is what an assignment to a produced *array* does.
	// Unexported for the reason dynamicAssocWriters is — nothing reads this
	// table back — and the same failure is what makes it necessary: the
	// producer answers ahead of the stored array, so a write with nowhere to
	// go is accepted in silence and read back as whatever the producer says.
	// See SetDynamicArrayWriter.
	dynamicArrayWriters map[string]func(*Runner, []string)

	// dynamicAssocWriters is what an assignment to one element of a produced
	// association does. Unexported because it is not a table anything reads
	// back — see SetDynamicAssocWriter for why a produced association a
	// script can write to must have one.
	dynamicAssocWriters map[string]func(*Runner, string, string, bool)

	// dynamicAssocEmptied names the produced associations whose table a
	// *replacing* whole-table assignment empties before the literal's keys go
	// in. The names not in it merge, which is what most of them measure as.
	// See SetDynamicAssocEmptiedByReplacement.
	dynamicAssocEmptied map[string]bool

	// dynamicAssocSetUnbuilt names the produced associations whose `${+name}`
	// is answered without running the producer, because building the table
	// has no effect a script can see. See SetDynamicAssocSetWithoutBuilding.
	dynamicAssocSetUnbuilt map[string]bool

	// dynamicArraySlicedFromZero names the produced arrays a slice counts
	// over with `$0` on the front, as it does `$@`. See
	// SetDynamicArraySlicedFromZero.
	dynamicArraySlicedFromZero map[string]bool

	// dynamicAssocKeyOrder is the order a produced association's keys are
	// read in, where sorted is what every other table answers. See
	// SetDynamicAssocKeyOrder.
	dynamicAssocKeyOrder map[string]func([]string) []string

	// dynamicWriters is the same for a produced *scalar*, and it exists for
	// the same reason: a parameter a script both reads and writes cannot have
	// its writes land in the stored table, because the producer answers ahead
	// of that table and the write would go somewhere nothing reads. See
	// SetDynamicWriter.
	dynamicWriters map[string]func(*Runner, string)

	// assignmentActions is the same seam for an **ordinary** variable whose
	// assignment does something outside the variable table. The value is
	// stored the way any other name's is; this is the message that it
	// happened. See SetAssignmentAction.
	assignmentActions map[string]func(*Runner, string)
	// assignmentGuards are the names whose assignment can be refused by what
	// it would change outside the shell. See SetAssignmentGuard.
	assignmentGuards map[string]func(*Runner, string) (string, bool)
	// valueRefusals are the names whose stores refuse some values, the way
	// a freeze refuses every value. See RefuseValues.
	valueRefusals map[string]func(string) (string, bool)
	// optindKeptThroughDeclarations says a declaration of OPTIND keeps the
	// cell the shell gave it. See KeepOptindThroughDeclarations.
	optindKeptThroughDeclarations bool
	// optindCursorMadeHere says the declaration operand now being handled is
	// the one that made the running call's OPTIND local. See
	// Runner.optindDeclaredAsTheCursor.
	optindCursorMadeHere bool
	// declarationKeeps is the shell's own integer names a declaration at the
	// top leaves their attributes on. See KeepThroughDeclarations.
	declarationKeeps map[string]bool
	// typedValueCatch, where set, takes the failure of a typed name's value
	// instead of ending the shell. See catchingATypedValueFailure.
	typedValueCatch *typedValueCatch
	// builtinSpokenAs replaces the running builtin's name at the front of
	// its complaint, leaving its location alone. See
	// getoptsSpeaksAsTheScript.
	builtinSpokenAs string
	// declaringWithoutAValue says the store under way is a declaration's own
	// empty value rather than an assignment. See declareEmpty.
	declaringWithoutAValue bool
	// inheritedParameterActions is the same seam for the one route a store
	// cannot reach: the value this shell was *launched* holding. See
	// SetInheritedParameterAction.
	inheritedParameterActions map[string]func(*Runner, string)

	// unsetActions is the other half of that message, for a name whose state
	// outside the variable table outlives the name itself. See
	// SetUnsetAction.
	unsetActions map[string]func(*Runner)

	// arithNumbers are the names arithmetic reads as a number other than
	// their text, until an unset. See SetArithmeticNumber.
	arithNumbers map[string]int

	// optionTies is the same message from the other side: a `set -o` name
	// that is a second spelling of a parameter writes it here when it moves.
	// See TieOptionToParameter and interp/tiedoption.go.
	optionTies map[string]func(*Runner, bool)

	// inOptionTie stops a tie's write to its other half from arriving back
	// where it started. One flag serves every tie, because a tie has two
	// halves and neither write reaches anything but the other.
	inOptionTie bool

	// dynamicPresence answers whether a produced parameter is *there* at
	// all, for the handful that are not from the start. A producer returns a
	// string and has no way to say "unset"; this is the seam beside it, and
	// a name with no entry is present whenever it is registered.
	//
	// It travels with Dynamic for dynamicWriters' reason: a clone owning the
	// producer while sharing the predicate is a split nothing wants.
	dynamicPresence map[string]func(*Runner) bool

	// enteredAFunction records that this shell has been inside a function
	// call at some point, which is not the same question as being inside one
	// now. One dialect's call-depth parameter is *unset* until the first
	// call has been made and reads `0` ever afterwards, so the depth alone
	// cannot answer it. See Runner.HasEnteredAFunction.
	enteredAFunction bool

	// assigned holds what a script assigned to a *produced* parameter, which
	// is a message to whatever produces it rather than a value of its own.
	assigned map[string]string

	// randomSeed and randomDrawn are the seeded half of Runner.Randoms: the
	// number a script last assigned to `RANDOM`, and how many have been drawn
	// since. Zero values are an unseeded shell, which draws from the process
	// generator and is not reproducible — the state a shell is in until a
	// script asks for otherwise.
	//
	// Two plain integers rather than a generator, and that is what makes a
	// subshell right: clone copies the Runner by value, so a `( )` carries on
	// from where its parent had got to and its own draws leave the parent
	// where it was. A shared generator would have the subshell's reads
	// advancing the sequence a later read in the parent gets.
	// restrictedFrozen are the names restricted mode froze, and
	// restrictedFreezes the extra names this dialect's mode freezes beyond the
	// substrate's. See interp/restricted.go.
	restrictedFrozen map[string]bool
	// restrictedRefusedOperand is the frozen name a declaration builtin's
	// operand was just refused over, fatally. See
	// Runner.restrictedRefusalStatus.
	restrictedRefusedOperand string
	restrictedFreezes        []string

	randomSeed   uint64
	randomDrawn  uint64
	randomSeeded bool
	// seededRandoms is the dialect's own sequence, and nil for a shell that has
	// not claimed one — which then draws from the substrate's generator, a
	// sequence nobody has measured and nobody has a row against. See
	// SetSeededRandoms.
	seededRandoms func(seed, drawn uint64) int

	// dynamicDeclarations is how each produced parameter lists back, as the
	// dialect that registered it states it — see SetDynamicDeclaration.
	dynamicDeclarations map[string]ProducedDeclaration
	// rejoinedOperands are the command words whose `name=( … )` operand is
	// handed on as a word rather than performed as a declaration, and
	// operandWasRejoined says this command was one of them. See
	// interp/rejoinedoperand.go.
	rejoinedOperands   map[string]bool
	operandWasRejoined bool

	// listingDrawsNoReading is set while a whole-shell listing is building a
	// produced parameter's row under an answer that writes no drawn value —
	// see listedDeclarationOf. Not cloned: it is live only inside one
	// builtin's own call.
	listingDrawsNoReading bool
	// listingWalksTheWholeTable is set while a listing with **no operand** is
	// building its rows, which is the one shape that answers differently
	// about the running command's own assignment prefix — see
	// interp/prefixlisting.go. Not cloned, for the reason above it: it is
	// live only inside one listing.
	listingWalksTheWholeTable bool
	// listingIsALocalsOwn is set while the listing the `local` word asked
	// for is building its rows, which is the one shape that answers
	// differently about a name the running call did not declare — see
	// interp/localbuiltin.go. Not cloned, for the reason above it: it is
	// live only inside one listing.
	listingIsALocalsOwn bool
	// listingWithoutValues is set while a `-p` listing whose first option
	// word was plus-signed writes its rows, in the dialect that writes them
	// without values. See Semantics.PlusSignedPrintListsNoValues. Not cloned,
	// for the reason above it: it is live only inside one listing.
	listingWithoutValues bool

	// declaringPrivate is set while a declaration word that makes **private**
	// bindings is running, and is read in Runner.shadow — the one place a
	// declaration makes its binding, whatever word, letters or kind it
	// carries. See interp/privatescope.go and Runner.DeclaringPrivateName.
	declaringPrivate bool
	// privateDeclarationRan says a `private` declaration — the word, or
	// `local -P` — has run on the command line now being finished, and is
	// what tells the operand store that the literal it is about to write is
	// the declaration's **own**.
	//
	// A second field rather than declaringPrivate itself, because the two
	// spans are genuinely different: declaringPrivate is the builtin's, and
	// a declaration's `name=( … )` operand is stored by Runner.simple
	// *after* the builtin has returned, so the builtin's flag is already
	// back to what it was. Cleared before the call and put back after the
	// operand store, so the window is one command line and a private
	// declaration inside some other command's expansion cannot reach it.
	// Read by Runner.privateKindWouldChange.
	privateDeclarationRan bool
	// refusedLineKeptItsLiterals says the declaration builtin on the command
	// line now being finished refused one of its letters and still declared
	// its array-literal operands, so the operand store that runs after it
	// must store them although its status is not 0. Cleared before the call
	// and put back after it, the way privateDeclarationRan is. See
	// interp/refusedlineliterals.go.
	refusedLineKeptItsLiterals bool
	// badLocalNamePending says the running call has already put a bad
	// `local` name aside for its return. See
	// Runner.badLocalNameWaitsForTheReturn.
	badLocalNamePending bool
	// landedPastARefusal records that the values behind a fatal bad name
	// were landed at the refusal site, so namesAfterARefusal hands back
	// nothing behind it. See interp/assignednotdeclared.go.
	landedPastARefusal bool
	// fatalStatusSettled says a fatal refusal inside the builtin now running
	// chose the status the shell ends with, so the builtin's own return must
	// not be written over it. Cleared where it is read.
	fatalStatusSettled bool
	// badLocalNameAtReturn is the name that refusal will give.
	badLocalNameAtReturn string
	// privateDeclared says this shell has taken a private shadow at least
	// once, and it is the whole of what a shell without the word pays: one
	// bool compared against false at each function call, and nothing at all
	// on any path that reads or writes a name. See sealPrivateNames.
	privateDeclared bool
	// privateShield is the names a frame may read the absence of and may not
	// write — one enclosing call declared each of them private over nothing,
	// so the seal left this frame with no such parameter and an assignment
	// there is a refusal rather than the creation of a global it looks like.
	//
	// A count per name rather than a bool, because seals nest. Nil until the
	// first such seal, which is what keeps the question off the assignment
	// path in every other dialect — see Runner.refusePrivateWrite.
	privateShield map[string]int

	// producedReading is the value a produced parameter last gave a *script*,
	// kept for the one listing form that writes the reading rather than
	// taking a new one — see ProducedListingLastReading.
	//
	// Written where an expansion reads the producer and nowhere else, which
	// is the whole of what makes it the right thing to write: a listing that
	// filled it would be recording its own output, and two listings a line
	// apart would then differ from each other in the shell whose listing is
	// supposed to be the thing that cannot.
	producedReading map[string]string

	// endedProducers are the produced parameters an `unset` and an assignment
	// have between them turned into ordinary names — see
	// Semantics.AssignmentRestoresAnUnsetProducedParameter and
	// producerEndedByUnset.
	//
	// A record rather than only a deletion from Dynamic, because the shell's
	// own parameters are registered lazily and *repeatedly*: ensureSpecials
	// runs at the head of every chunk a front end hands to RunPart, and this
	// parser reads a script incrementally, so a `LINENO` deleted by one line
	// was back before the next one ran. Deleting the producer alone was
	// measured doing exactly that — the RANDOM row moved and the LINENO row
	// did not, which is what a second probe is for (#2450).
	endedProducers map[string]bool

	// absentParams are the parameters a dialect's module *names* and this
	// shell has not got, to the sentence a read of one is refused with.
	//
	// The fourth of the produced-parameter seams and the only one that
	// produces nothing: the three above answer a read, and this one refuses
	// it by name so that an absent parameter cannot read as empty. A
	// dialect fills it in through SetAbsentParameter — see absentparam.go.
	absentParams map[string]string

	// editorBufferPop is the dialect's way of taking one entry off the
	// editor buffer stack, which is what `read -z` reads instead of the
	// shell's input. Nil for a dialect with no such stack, which is every
	// one of them but zsh. See interp/editorbuffer.go.
	editorBufferPop func(*Runner) (string, bool)

	// deferredParams are the registered parameters the shell brings into
	// being on the script's first reference to one, to the fact that nothing
	// has referred to it yet.
	//
	// Beside absentParams above because it is the same kind of statement — a
	// dialect's roster rather than a question every preset answers — and the
	// opposite kind of name: an absent parameter is one this shell has not
	// got, and a deferred one is one it has and has not been asked for. A
	// dialect fills it in through SetDeferredParameter; see
	// interp/deferredparam.go.
	deferredParams map[string]bool

	// onParameterArrival is what a dialect wants run the first time one of
	// those names is referred to. See SetParameterArrival.
	onParameterArrival map[string]func(*Runner)

	// readonlyByDeclaration are the deferred names a **script** froze, as
	// against the ones this shell registered frozen.
	//
	// Every module table is registered readonly, so attrReadonly cannot tell
	// the two apart, and one listing needs them apart: a bare `typeset`
	// writes `undefined funcstack` for a name nothing has touched and
	// `undefined readonly funcstack` after a `readonly funcstack` that left
	// it just as undefined. Written where a declaration freezes a name that
	// is deferred at that moment — the dialect's own registrations all run
	// before the roster is installed, so none of them reaches this. See
	// interp/deferredparam.go.
	readonlyByDeclaration map[string]bool

	// removedShellOwn are the parameters of the shell's own that an `unset`
	// has taken away, in the dialect whose listing still knows the name.
	//
	// Written by the removal and never derived afterwards, because every
	// source of the fact is something the removal takes away — see
	// interp/removedshellown.go.
	removedShellOwn map[string]bool

	// absentElements are the produced associations that answer only the keys
	// their producer holds, to the sentence a read of any other key is
	// refused with.
	//
	// absentParams one level down, and needed for the same reason: a table
	// that answers a handful of the keys its name is asked for has no way to
	// say so through a value, because the value it would give — the empty
	// string — is also the true answer for a key the thing being viewed
	// genuinely has nothing under. A dialect fills it in through
	// SetAbsentElements; see absentparam.go.
	absentElements map[string]string

	// started is when this runner was made, which is what `SECONDS` counts
	// from in the dialects that have it.
	started time.Time

	// Clock is what this shell calls now. Nil is the wall clock.
	//
	// A hook rather than a call to time.Now() at each site, for the reason
	// RANDOM has one: a value the shell *produces* has to be sayable from
	// outside, or nothing that depends on it can be tested twice with the
	// same answer. `printf '%(%Y)T' -1` is the first thing that needed it,
	// and a corpus case cannot ask it — which is why the case pins a fixed
	// epoch and this hook pins the rest.
	//
	// It is not the process-wide state the library rule is about: reading a
	// clock changes nothing and two Runners cannot fight over it. What it is
	// about is a Runner answering from ambient state that its embedder
	// cannot see or set.
	Clock func() time.Time

	// optChar is how far into a clustered option `getopts` has read — `-ab`
	// is two options in one word, and OPTIND cannot say which of them is
	// next because it counts words. lastOptind is what this builtin last set
	// OPTIND to, so a script moving it itself is noticed and the position
	// inside the cluster dropped.
	optChar int
	// optWord is the word the scan is at, where that has parted company with
	// OPTIND: a positive value overrides the parameter, and 0 says the
	// parameter is the position.
	//
	// The two part only across a shell function call, and only in the dialect
	// that gives a call a scan of its own while leaving OPTIND the shell's —
	// see Semantics.GetoptsFunctionPosition, where dash and BusyBox ash
	// re-read a helper's arguments on a second call and every `$OPTIND` a
	// script reads is still the shell's number. Nothing else ever sets it,
	// and a shell that never calls a function never has one.
	optWord int
	// optindAssigned records that a script wrote OPTIND since the last
	// `getopts` wrote it. The value cannot say so on its own: resetting it to
	// 1 while a cluster is half read is an assignment of the value it already
	// had, and three of the four restart the word on the strength of the
	// assignment rather than the number.
	optindAssigned bool
	// optScanInDoubt records that `set` or `shift` replaced the positional
	// parameters under a cursor that was not fresh, in a vector that has not
	// answered whether that restarts the scan — so the next `getopts` is the
	// one place that has to ask. See getoptsParametersReplaced.
	optScanInDoubt bool
	// optRanOut records that the `getopts` write in flight is the name
	// operand on the run that reports "no more options", which is the one
	// write whose freeze a dialect answers apart from every other write the
	// builtin makes — see Semantics.GetoptsFrozenNameAtTheEndOfTheOptionsIsFatal.
	//
	// Set around that one call rather than for the builtin, because the
	// question is which path inside `getopts` reached the freeze and nothing
	// in the value being written says so.
	optRanOut bool
	// optOnAnError records that the `getopts` write in flight is the name
	// operand on a path that reports a bad option or a missing argument —
	// set around those writes for the reason optRanOut is: which path wrote
	// the name is what GetoptsOptargOrder is answered by, and nothing in the
	// value being written says so.
	optOnAnError bool
	// optargLast is the store this `getopts` call made to OPTARG as its own
	// parameter — a value, or the unset — kept so that the dialects that
	// write OPTARG *after* the name operand can make it again over an operand
	// spelled OPTARG. See Runner.getoptsOptargAfterTheName. Reset at the top
	// of every scan, so it never carries one call's store into the next.
	optargLast *getoptsOptargStore
	// optargBefore is OPTARG as this `getopts` call found it, taken only in
	// the dialects that write OPTARG after the name operand (and in a vector
	// that has not said), so that a name the freeze refuses can leave OPTARG
	// unwritten, as the builtin there never reaches its OPTARG store. See
	// Runner.getoptsOptargUnwritten.
	optargBefore getoptsOptargSnapshot

	// unitRanACommand says whether a command has completed in this execution
	// unit — the shell, or the subshell, command substitution, function
	// call, `eval` or sourced file that started one. It is what an
	// operand-less `exit` or `return` reports in the column that reports
	// something other than `$?`; see interp/unitstatus.go for the rows and
	// for the two controls that say a brace group starts no unit.
	unitRanACommand bool

	// caseListing is the case letters a name's **listing** writes, as bits
	// (caseListsLower, caseListsUpper, and caseListingRecorded to say a
	// record is there at all), in the dialect where the listing and the fold
	// are two pieces of state. The fold stays in lowered and uppered. See
	// Runner.caseLettersKeptApart and Semantics.CaseListingAndFoldAreSeparate.
	caseListing map[string]byte
	// caseFoldHeld is the one name whose case fold this declaration operand
	// holds back from the value, and caseFoldMayBeHeld says a declaration's
	// operands are being read at all; caseFoldOperandValued is whether the
	// operand carries a value. See Runner.caseLettersKeptApart.
	caseFoldHeld          string
	caseFoldMayBeHeld     bool
	caseFoldOperandValued bool

	// compoundVariable is the set of names that are ksh93 compound
	// variables — `c=(a=1 b=2)` and `typeset -C c`, the fourth kind of thing
	// a name can be beside a scalar, an indexed array and a table.
	//
	// A set rather than a table of members, and that is the load-bearing
	// choice: a compound's members are *ordinary names spelled with a dot*,
	// stored in Vars, Arrays and AssocArrays like any other, so `${c.a}` is
	// the lookup it looks like and a member keeps its own attributes for
	// free. Measured, and it is the shell's own model rather than a
	// convenience — `a=1; a.b=2` is accepted there and `${!a.@}` answers
	// `a.b`, so a name has children whether or not it is a compound, and what
	// `typeset -C` adds is how the *parent* reads and lists.
	//
	// A second table holding the members would be that rule with two homes:
	// every write through `c.a=9`, `unset c.a`, `typeset -i c.n` and `read
	// c.x` would have to keep it in step, and the one that forgot would make
	// a member that reads back and does not list. See compoundvariable.go.
	compoundVariable map[string]bool

	// namespaces is the set of names a `namespace NAME { … }` block has
	// declared, and namespace is the region in force while one's body runs —
	// empty for every other line of every script.
	//
	// The set exists for the read half of the region and nothing else: a read
	// of `${.ns.gv}` that the namespace holds nothing for falls through to the
	// plain `gv`, and only this table can tell `.ns.gv` from an ordinary
	// dotted name nobody has assigned. The *members* are not in here — they
	// are ordinary names spelled with a dot, exactly as a compound variable's
	// are. See interp/namespace.go.
	namespaces map[string]bool
	namespace  string
	// namespaceMade holds the member keys a namespace body has written, which
	// is what a namespace's own name lists. See interp/namespacelisting.go.
	namespaceMade map[string]bool

	// aliases is the table `alias` and `unalias` keep. Substitution happens
	// when a line is parsed, which is the other half of the feature and lives
	// in the parser rather than here; the two meet at [Runner.ExpandingAlias].
	//
	// Regular and *global* aliases share it, because the shell that has the
	// second kind shares one table for them: `alias -g dup=…` replaces a
	// regular `dup` rather than standing beside it, and the plain listing
	// shows both. See aliasDef.
	aliases map[string]aliasDef

	// suffixAliases is the second namespace, keyed on a command word's
	// extension rather than on the whole word — `alias -s txt=cat` makes
	// `./x.txt` run `cat ./x.txt`.
	//
	// A table of its own rather than a third flag on the one above, because
	// the shell it models keeps them apart everywhere it can be seen: the
	// two sets are never listed together, `unalias -a` empties one and
	// leaves the other, and a name may be in both at once.
	suffixAliases map[string]string

	// namedAliases is every name `alias` has named, defined or not, in a
	// dialect that remembers them — see
	// [Semantics.AliasRemembersTheNamesItNames], which is the only thing
	// that reads this.
	//
	// Not a third state inside [aliasDef], because a remembered name is not
	// a degenerate alias: `alias e1=` defines one with an *empty value*,
	// which lists as `e1=''` and is found by a lookup, and a remembered name
	// is in no listing and is found by nothing. A flag on the entry would
	// have every reader of the table — the two listings, the lookup, the
	// parser's expansion hook, `whence`, `type`, `command -v` — remember to
	// skip it, and the one that forgot would list an alias that stands for
	// nothing. A set beside the table is read by `unalias` alone.
	namedAliases map[string]bool

	// markedAliases is every name `alias -x` marked while the table held no
	// entry for it — a mark with no value behind it, which is a state the
	// dialect with the letter really keeps. Beside the table for the reason
	// namedAliases is: the prefixed listing is its only reader, where a
	// third state inside [aliasDef] would be something every listing, every
	// lookup and the parser's expansion hook had to remember to skip. See
	// [Runner.markedAliasNames].
	markedAliases map[string]bool

	// unreportedAliases is every name the `type` family declines to speak
	// for while the table holds an alias under it — see
	// [Runner.SetAliasNotReported], which has the rows.
	//
	// A set beside the table rather than a field on the entry, because the
	// dialect that has these installs them before its prelude defines the
	// aliases themselves: a mark on an entry that does not exist yet has
	// nowhere to live, and a mark applied on *creation* would come back the
	// moment a removed name was defined again, which the panel says it does
	// not. Removing the alias takes the name out of here, and redefining it
	// leaves the set alone — which is exactly the pair that was measured.
	unreportedAliases map[string]bool

	// cmdHash is the command hash: a bare name PATH resolved, and where it
	// resolved to. cmdHashOrder is the same names in the order they were
	// first put there, which is the order a listing walks unless the dialect
	// sorts — see hashedCommandNames for why insertion order is the one we
	// can defend.
	//
	// A table of the shell's rather than a cache of the process's, for the
	// reason lookPath reads this Runner's PATH rather than the process's: two
	// Runners in one program must not share one. A subshell gets a copy, which
	// is measured — `(ls >/dev/null); hash` leaves the parent's table empty in
	// bash, zsh and dash. ksh93 alone carries it back out, which its virtual
	// subshells explain and which no field here claims yet.
	cmdHash      map[string]hashedCommand
	cmdHashOrder []string
	// cmdHashHits is the lookups counted on a command hash still shared with
	// another runner, kept here rather than written into it. See
	// countSharedHit.
	cmdHashHits map[string]int
	// cmdHashFilled says the table has been filled from PATH since it was
	// last emptied. See Runner.FillCommandHashFromPath.
	cmdHashFilled bool
	// pathListings is what each PATH directory held when the table was last
	// filled, so a refill after PATH moves reads only what changed. Shared
	// with this runner's subshells. See interp/pathlisting.go.
	pathListings *pathListings

	// namedDirs is the table behind `~name` — a directory this shell was
	// *told* about, written by `hash -d` in the one dialect that has the
	// construct and read by tildeSplit. See interp/nameddir.go, including
	// why it is not the user database and why it wins over one.
	namedDirs map[string]string

	// checksHashedCommand is `shopt -s checkhash`: look at the remembered
	// path before running it, and fall back to a fresh PATH search when it
	// has gone. It is the one dialect switch over
	// Semantics.CommandHashIsTrusted, and it only ever *lowers* trust — in
	// the three shells that never trusted the entry it changes nothing,
	// which is why there is one field and not an option per dialect.
	checksHashedCommand bool

	// aliasExpansion is whether a word being parsed *right now* is replaced
	// by what the table holds for it, and aliasExpansionBase is the answer
	// this shell started with.
	//
	// Two fields rather than one because the pair is what a mode needs. The
	// dialect decides the base — syntax.Dialect.AliasesExpandUnlessTold,
	// which the front end reads and hands here — and two things move the live
	// one off it: `shopt -s expand_aliases`
	// in the one dialect with the name, and POSIX mode, which turns it on for
	// as long as the mode lasts. Measured, and the reason leaving the mode
	// restores the *base* rather than what was set before entering it: `shopt
	// -s expand_aliases; set -o posix; set +o posix; shopt expand_aliases`
	// answers `off` in bash 5.3.
	//
	// **This is the option and nothing else** — not the option modulated by
	// the route the program arrived by, which is what it was until #2109.
	// Measured 2026-09-12: the route governs the shell's own program text and
	// nothing nested inside it, so an `eval`, a command substitution, a
	// sourced file and a trap body under a zsh `-c` string all expand while
	// the string itself does not. A runner that had been handed the route's
	// answer turned the table off for all four.
	//
	// Plain bools, so a subshell clone carries its own copy: `(shopt -s
	// expand_aliases)` is the subshell's business, the same as every other
	// option here.
	aliasExpansion     bool
	aliasExpansionBase bool

	// arithPrecedence is the order the binary arithmetic operators bind in,
	// where a dialect's option has moved it away from the one this shell
	// parses its own program text with. arithPrecedenceMoved is whether
	// anything has moved it at all, which cannot be read off the value:
	// the zero value is a real answer — C's order — and not an absence.
	//
	// It is here rather than only on syntax.Dialect because the option that
	// moves it is a *run-time* one. Measured 2026-09-15 on zsh 5.9.2:
	// `setopt c_precedences` changes what `$(( 1 << 2 + 1 ))` answers on a
	// line already read, and changes it inside a function whose body was
	// parsed before the option was touched. So the expression's tree is not
	// fixed at the time the file is read, and this is what tells the
	// evaluator to build it again — see Runner.arithTreeOver.
	//
	// Plain values, so a subshell clone carries its own copy, the same as
	// every other option here.
	arithPrecedence      syntax.ArithPrecedencePolicy
	arithPrecedenceMoved bool
	// arithReadInAnotherOrder is whether this runner has built a dialect
	// for a parse while the order stood away from the dialect's own, so that
	// some tree it holds may have been read that way. It is never cleared:
	// a function body read under `c_precedences` keeps that reading for as
	// long as the function exists. See arithPrecedenceOptionInCharge.
	arithReadInAnotherOrder bool

	// dialectMoves is the dialect pointers moveDialect made, by what they
	// were made from, so that the same move from the same dialect is the same
	// pointer. Not shared with a clone — see dialectmove.go.
	dialectMoves map[dialectMoveKey]*syntax.Dialect

	// pipeCounts is whether each compound this runner has finished writes
	// the pipeline-status record, read under pipeCountsUnder. Not shared with
	// a clone, for dialectMoves' reason. See countsKeptForACompound.
	pipeCounts      map[syntax.Command]bool
	pipeCountsUnder pipeCountsAnswers

	// killedBy is the signal this shell sent itself and had no handler for,
	// with the number kept beside it so the death does not have to look the
	// name up again.
	//
	// The *number* is what says there was a death — see diedOfItsOwnSignal.
	// A platform can deliver a signal this shell has no name for, so the name
	// can be empty where a death is real.
	killedBy    string
	killedBySig syscall.Signal

	// stoppedBySignal records that an untrapped signal ended the script,
	// which is a wider fact than killedBy and deliberately a separate one:
	// where HangupIsAnOrderlyExit is taken, the script stops and there is no
	// death to re-raise afterwards. Anything asking "is this shell still
	// running its script" wants this; only the re-raise wants killedBy.
	stoppedBySignal bool

	// diedOfSig is the signal that ended the command whose status `status`
	// now holds, and zero where that status came from an ordinary exit.
	//
	// It is narrower than killedBy, which is only about a signal *this shell*
	// took and has to re-raise; an external command killed by SIGTERM sets
	// this and not that. It exists because a status is a lossy record of a
	// signal death — 143 could as easily be `exit 143` — and one shell
	// reports the signal itself where a pipeline substitutes the status.
	//
	// Cleared at the top of every command, so it can only ever describe the
	// command the status describes.
	diedOfSig syscall.Signal
	// expandingCondOperand says a `[[ ]]` operand is being expanded. See
	// Runner.unsetOperandFinishesTheCondition.
	expandingCondOperand bool
	// exitStatusDeath is the signal an `exit` given 256 + N leaves the shell
	// by. See Runner.recordExitStatusDeath.
	exitStatusDeath syscall.Signal

	// signalEnds and stopEnds count the foreground commands a signal ended
	// and a stop suspended, which are the ones whose terminal settings a
	// shell may not keep. See Runner.UnsettledEnds.
	signalEnds, stopEnds int

	// status is the exit status of the last command run.
	status int
	// ctl carries break, continue and return out of a construct. They are
	// control flow rather than errors, so they are not returned as ones.
	ctl      control
	ctlDepth int
	// abandon says whether the controlExit being carried is an error the
	// shell reported or a request to stop, for the boundaries that give up
	// one file and catch only the first. See fileabandon.go.
	abandon abandonKind
	// errexitStopped says the controlExit being carried is `set -e` firing
	// rather than anything a script asked for, which is a question only a
	// try-always block asks — see Runner.transferEndsTheShell.
	//
	// A field of its own rather than a fourth abandonKind, because the two
	// are different questions: abandonKind is whether the stop was an *error
	// the shell reported*, and both of these are stops it was asked to make.
	// A fourth value there would have changed what fileabandon.go and
	// source.go do with it, which is a boundary neither of these crosses
	// differently (#1238).
	//
	// It qualifies the controlExit in hand and nothing more, so it is
	// cleared wherever one is raised for another reason, and saved and put
	// back with the rest of the transfer where a try-always block sets that
	// aside. The zero value is the safe one: an ordinary exit runs the
	// cleanup halves it unwinds through, which is what a site that has not
	// thought about it should get.
	errexitStopped bool
	// exitHookWithheld records that `set -e` is what is ending the shell,
	// read before the EXIT trap runs and clears it, so the exit hook that
	// runs after the trap still knows to run nothing. See
	// Runner.withholdTheExitHook.
	exitHookWithheld bool

	// exitFoundStatus is the status the last `exit` found, and logoutByExit
	// says the logout file being read is read from inside one. See
	// Runner.ExitFoundStatus and Runner.ReadingLogoutAfterExit.
	exitFoundStatus int

	// startupFileName is the startup file being read, in the dialect that
	// names one where the shell's name goes. See Runner.name.
	startupFileName string
	logoutByExit    bool
	// leavingContexts is what the shell was inside as an `exit` or a hangup
	// stopped it, and leavingCaptured says one did. See
	// Runner.captureLeavingContexts.
	leavingContexts []EvalContext
	leavingCaptured bool
	// exitRanOutsideAFile says the controlExit being carried came from
	// `exit` running somewhere other than in a file this shell was reading,
	// which is the question a front end asks on its way out — see
	// Runner.ExitRanOutsideAFile for what is measured on it.
	//
	// Recorded where the request is made rather than read afterwards,
	// because by the time anyone asks, every file the shell was reading has
	// been unwound and the answer would always be "not in a file".
	exitRanOutsideAFile bool

	// leavingWithheld is WithholdLeavingWord's mark.
	leavingWithheld bool
	// exitRan says the controlExit being carried came from the `exit` builtin
	// at all, wherever it ran. The neighboring question to the one above and
	// a different one: a login shell reads its logout file for an `exit` in a
	// sourced file too, and reads nothing when the input simply ran out or
	// `set -e` fired — both of which raise the same controlExit. See
	// Runner.ExitRan.
	exitRan bool
	// loopDepth is how many loops execution is inside right now, which is
	// what a ^Z has to break out of — see breakLoopsForAStop. Dynamic rather
	// than lexical: a loop that calls a function that loops is two, because
	// what the stop is inside is what matters.
	loopDepth int

	// andLeftOperand counts the `&&` lists whose **left** operand is running,
	// which is one of the three places a refusal's 0 is raised back to 1 —
	// see Runner.refusalZeroIsRaisedBackToOne, where the rows are. Not
	// r.tested, which counts the non-final operand of an `||` list too and
	// those leave the 0 standing: measured, `( T || echo no )` is 0 where
	// `( T && echo yes )` is 1.
	andLeftOperand int
	// callLoopFloor and subshellLoopFloor are the loop depths at the
	// innermost function call and the innermost `( )`, which is how far a
	// `break` written inside one can still see if that boundary stops it.
	//
	// Recorded on the way in and asked about at the `break`, because whether
	// either is a boundary is the dialect's and the answer is only visible
	// when the word is used — see Runner.loopControlReach. Kept apart
	// because the panel does not group them: one column makes both a
	// boundary and another makes neither.
	callLoopFloor     int
	subshellLoopFloor int
	// ctx is the context of the current Run, so expansion can reach it. A
	// command substitution runs commands, and threading a context through
	// every expander signature to reach one place would be worse.
	ctx context.Context
	// inBuiltin is the builtin currently speaking, for the one dialect that
	// names it in a diagnostic's location. Empty at every other moment, and
	// deliberately cleared by `.` and `eval` while they run borrowed text:
	// what a sourced script reports is the script's, not the builtin's.
	inBuiltin string
	// locatedUnderACall says inBuiltin is holding the name of the enclosing
	// **call** rather than of a builtin, which one operand store arranges
	// for the dialect that words it that way. It is what keeps the refusal
	// from stripping the name back off again: the table that decides whether
	// a builtin names itself is about builtins, and a function is not in it.
	// See Runner.operandLocatedUnderTheCall.
	locatedUnderACall bool
	// commandWordWasWritten says the word that reached the builtin now
	// running was written out rather than produced by an expansion. Quoting
	// does not take the writing away — `"command"` and `\command` are
	// written words — so this is "no substitution span", which is what the
	// one dialect that asks it measures. Read by `command` alone; see
	// Semantics.ExpandedCommandOnlyReports.
	commandWordWasWritten bool
	// dotCurrentDirectoryFirst makes the next `.` resolve a bare operand
	// against the current directory before PATH. Set by
	// DotLooksInCurrentDirectoryFirst for the length of one call, and taken
	// by that call rather than left standing — see source.go.
	dotCurrentDirectoryFirst bool
	// speaker is the prelude function the script called, whose name and
	// whose caller's line every diagnostic raised inside it carries. Empty
	// while a script's own text runs, which is every other moment. See
	// prelude.go for the rule and for why the *outermost* such call owns it.
	speaker string
	// promptEngine is what the prelude's `prompt` function runs, or nil in a
	// library. A front end fills it in; nothing here does. See
	// promptengine.go, and Runner.ReplaceProcess for the shape.
	promptEngine Builtin
	// preludeCommands are the commands a dialect gave its own prelude and
	// nobody else. Written while the dialect is applied and read-only after,
	// so a subshell shares the map. See preludecommand.go.
	preludeCommands map[string]Builtin
	// speakerLine is where the script called that function — a builtin has
	// no lines of its own, so the location names the call rather than the
	// body.
	speakerLine int
	// speakerDepth is how many frames stood once that function's own frame
	// was pushed, which is where a report it makes steps out to. See
	// biDiagnose.
	speakerDepth int
	// speakerAtTheCall says a report the speaking function makes has been
	// stepped out to its call, so a function the caller is in counts again.
	speakerAtTheCall bool
	// sourcingPrelude is on while the dialect's own shell text is being read,
	// which is what tells a function it defines from one a script does.
	sourcingPrelude bool
	// preludeFuncs are the declarations the prelude made, by name. Compared
	// by declaration rather than by name alone, so a script redefining one
	// takes the shell's voice away with it.
	preludeFuncs map[string]*syntax.FuncDecl
	// withdrawnBuiltins are the names a dialect's module selection has taken
	// out of the table — see withdrawnbuiltin.go. Separate from
	// disabledBuiltins because the two are not the same state: a disabled
	// builtin is still listed and can be enabled again, and a withdrawn one
	// is not there at all.
	withdrawnBuiltins map[string]bool
	// disabledBuiltins are the names `enable -n` has switched off. Kept
	// apart from custom so that switching one on again gets back whatever
	// was registered rather than the core's.
	disabledBuiltins map[string]bool
	// builtinTablesGen counts writes to the tables lookupBuiltin reads, and
	// builtinMemo is its last two answers, the newer first, each valid while
	// the count is unchanged. A clone copies both along with the tables they
	// describe. See builtinMemo.
	builtinTablesGen uint64
	builtinMemo      [2]builtinMemo
	// shellStdin is the standard input the shell had before this command's
	// redirections were applied, where that differs from Stdin. Nil is the
	// common case and means the two are the same stream.
	//
	// It exists for one reader: a process substitution's body, which one
	// dialect hands the shell's own input rather than the input of the
	// command the word stands in. The only place the two part is a pipeline
	// element, whose input is the pipe — and a pipe is a redirection of that
	// element, applied after its words are expanded. So runPipeline records
	// what the pipe replaced here, `command` carries it across exactly one
	// simple command, and applyRedirs clears it because that is the moment
	// the pipe is, in the reading this implements, installed.
	//
	// See Semantics.ProcessSubstitutionBodyReadsTheShellsInput, which is
	// where the panel split is written down, and procSub, which reads it.
	shellStdin io.Reader
	// ownStdin is what Stdin held when this shell started running, which is
	// how ChildStdin is applied to the shell's own input and to nothing
	// else. Every stream a script installs — a redirection, a pipeline's
	// pipe, a here-document, a substitution's end — is a different value, so
	// the comparison is the whole of the rule and there is no second flag to
	// keep in step with the half-dozen places that assign Stdin.
	//
	// Recorded once, and only where the value can be compared at all: an
	// io.Reader whose dynamic type is not comparable would panic on `==`, so
	// an uncomparable one is simply never matched and a child inherits, which
	// is the answer a Runner without this field gives. A clone copies it, so
	// a subshell's own input is still the shell's.
	ownStdin io.Reader
	// storingSelfNameref is the name a write through a self-aimed reference
	// is landing on **right now**, and it exists to break one cycle: the
	// borrowed compound rule calls storeArray, storeArray keeps the scalar
	// copy in step by calling setVarAs, and setVarAs would divert through
	// the very reference whose write is already in progress. See
	// Runner.selfNamerefStoreOverACompound, where the borrowing is.
	storingSelfNameref string
	ownStdinSet        bool
	// execStdin is what an `exec` redirection last installed as the shell's
	// standard input, which is a different question from ownStdin and has a
	// different reader. See Runner.noteExecReplacedStdin.
	execStdin io.Reader
	// builtinStdin is the standard input a running builtin's own
	// redirection opened, nil where none did; openedStdin is what the
	// redirection list being applied opened there, which simpleCommand
	// hands on. See Runner.holdBuiltinStdin.
	builtinStdin, openedStdin io.Reader
	// midPipeline says this runner is an element of a pipeline whose status
	// it does not decide — everything but the last. Kept because a signal
	// that ends such an element is announced by one dialect and passed over
	// by the rest.
	midPipeline bool
	// leftByItsPipeline says this runner is, or is inside, an element but
	// the last of a pipeline that may end with its last element and leave
	// it running. It is a process of its own in the dialect that does that,
	// out of reach of a fatal signal sent to the shell: none of its waits is
	// given up for a death handed over from outside and it never stops for
	// one, and the shell dies without waiting for it. Measured 2026-12-25
	// on ksh93u+, `trap 'echo "bye $?"' EXIT; ( /bin/sleep 2; echo in ) |
	// /bin/cat; echo after` with TERM, HUP or INT from another process
	// 0.4 s in: `bye 0` and the death at 0.4 s, and `in` written by the
	// orphaned element at 2 s. Here the element is a goroutine and goes
	// with the process, as it does where no EXIT trap is set (#7510).
	leftByItsPipeline bool
	// elementCmd is the pipeline element this runner is the copy for, nil
	// in any other runner. A program the element runs is a command of its
	// own and is reported as one, naming the program; only the element
	// itself is the job component the not-last question is about. See
	// Runner.recordKilled and Runner.reportKilled (#7524).
	elementCmd syntax.Command
	// elementTails are the commands the fork running this not-last pipeline
	// element would exec, in the dialect whose fork execs them; nil anywhere
	// else. See Semantics.APipelineElementExecsItsTail.
	elementTails map[*syntax.SimpleCmd]bool
	// lastElementOf is the pipeline this runner runs the last element of,
	// in the dialect that words a trapped signal's notice apart, and
	// shellTrapsAtTheElement the signals the shell running that pipeline
	// had a trap for when it started the element, one bit per number. A
	// death that is the element's own is the pipeline's, which the shell
	// reaps and reports against its own trap table. See
	// Runner.diedAsTheLastElement (#7597).
	lastElementOf          *syntax.Pipeline
	shellTrapsAtTheElement uint64
	// elementEnd is what the pipeline element this runner runs, or a copy of
	// it, records of the element's own end, in the dialect that lists a
	// pipeline its last element's death ended; shared with every copy, nil
	// anywhere else. See killedpipeline.go (#7575).
	elementEnd *pipelineElementEnd
	// heldNotices is the killed-command notices this runner owes at its next
	// read of the program, its own and never a copy's; lastpipeHeld is the
	// list a program run inside the last element of a pipeline the shell
	// keeps reports to, and lastpipeDepth the subshell depth that element
	// runs at. See lastpipenotice.go (#7617).
	heldNotices   *heldNotices
	lastpipeHeld  *heldNotices
	lastpipeDepth int
	// jobsOwnBang is the negated pipeline a background job's statement is,
	// in the dialect whose `!` there does not reach the job's status; nil
	// anywhere else. Set on the job's own copy only. See
	// Semantics.BackgroundNegationInvertsTheJobsStatus (#7644).
	jobsOwnBang *syntax.Pipeline
	// timedPipeline is set by a `time` clause whose layout reports per
	// pipeline element, and consumed by the next pipeline dispatched — the
	// clause's own body and nothing nested inside it.
	timedPipeline *pipelineTiming
	// timedClause is set by every `time` clause, whatever its layout, and
	// consumed the same way: a timed pipeline waits for all its elements.
	// See Semantics.PipelineEndsWithItsLastElement.
	timedClause bool
	// elemCPU is where this runner's external commands add the CPU their
	// processes used, while a per-element `time` report is collecting. Nil
	// almost always; a clone inherits it, so a subshell inside a timed
	// element still bills that element.
	elemCPU *cpuAccum
	// timedElem is the timed pipeline element running on this runner, and
	// timedElemDirect says the simple command running now is that element
	// itself rather than one inside it — which is what a trip to the
	// filesystem needs to know to mark the element forked. See
	// elemTiming.forked.
	timedElem       *elemTiming
	timedElemDirect bool
	// Route is where the program came from: a command string, a script
	// file, or standard input.
	//
	// Set by the front end, because that is what reads the invocation — the
	// same fact Interactive is, and carried in for the same reason. Three
	// things read it and each reads a different pair of the three: one
	// dialect answers a failed expansion with a different status under `-c`
	// than from a file, one answers a readonly reassignment differently the
	// same way, and `$-` shows `c` and `s` for two of the routes in some
	// shells and not others.
	//
	// One field rather than a bool per route, because they are answers to
	// one question and a second name for it is the one that would drift.
	Route Route

	// LastPart says the chunk the front end is about to hand RunPart is the
	// last of its input: nothing follows it, so the chunk's last statement is
	// the last thing this shell runs. Set by the front end, which is the one
	// holding the input, and only on the route where the dialect it was
	// measured in runs that statement differently. See unforkedtail.go.
	LastPart bool

	// InvocationEmulation is the emulation the shell was *started* in — an
	// `--emulate` option, or the name it was invoked by — and empty where it
	// was started as itself.
	//
	// The front end's to say, for Route's reason, and read by a dialect as it
	// registers: one shell creates fewer of its own parameters when it starts
	// as another, which is a fact about startup and not about any `emulate`
	// a script runs later. See the zsh dialect's hiddenUnderAnEmulation.
	InvocationEmulation string

	// continuePastFatal is one shell's switch for a fatal error costing the
	// statement rather than the shell. See Runner.SetContinuesPastAFatalError.
	continuePastFatal bool

	// InputName is what the front end calls where the program came from —
	// `-c`, and empty for a script file or standard input.
	//
	// The front end's to say, for the reason Diagnostics.NamesTheInputInLocation
	// gives: nothing here knows a shell has a `-c` at all. It is the same
	// string that front end passes to Diagnostics.ParseDiagnostic, held on
	// the runner so a refusal raised at *run* time — a substitution body
	// parsed when the word is expanded — can name the route the front end
	// named for a failure it saw itself.
	InputName string

	// Invocation is the name the shell's own process was started under —
	// argv[0], not `$0`.
	//
	// The two are different facts and only one of them is here already:
	// Name is `$0`, which the front end may take from an operand, while
	// this is the word the process was executed as. Measured on both the
	// `-c` and the script route, the startup `$_` follows *this* one, so a
	// shell handed `-c 'echo "$_"' zeroname` reports the binary and not
	// `zeroname`, and the same binary reached through a symlink named `sh`
	// reports `sh` rather than where the symlink points.
	//
	// Carried in rather than read here for the reason Route and Interactive
	// are: os.Args answers for the process, a program may hold several
	// Runners, and a library that reaches past what it was handed cannot be
	// embedded. Empty is the honest answer for an embedded Runner that was
	// never told, and the shells that write it at startup then write
	// nothing.
	Invocation string

	// StandardInputOption says the invocation wrote `-s`.
	//
	// Nearly the same fact as Route being RouteStandardInput, and separate
	// for the one invocation where it is not: `sh -s -c cmd` runs the
	// command string in all four shells and still puts `s` in `$-` in all
	// four. So the letter follows either the route or the spelling, and the
	// spelling has to survive a route that overrode it.
	StandardInputOption bool

	// inFunc is the name of the function being run, for `$0`.
	inFunc string
	// gaveUpOverAnUnsetParameter says the error the shell last gave up
	// over was a parameter `set -u` refused, which one dialect's trap
	// handlers do not catch. Cleared as a handler starts, which is the only
	// place it is read. See Runner.handlerTakesItsError.
	gaveUpOverAnUnsetParameter bool
	// arithForcesFloat makes every operand arithmetic reads a float, which is
	// zsh's `force_float`. See Runner.forcedFloat.
	arithForcesFloat bool
	// operandsKeepTheirAssignments is zsh's `ksh_typeset`: an operand of a
	// declaration *builtin* that looks like an assignment is not split. See
	// interp/kshtypeset.go.
	operandsKeepTheirAssignments bool
	// arithStoreRefusal, where it is set, is where failedSubscript leaves the
	// sentence of an element store arithmetic is making, rather than writing
	// it and giving up. See Runner.storePlace.
	arithStoreRefusal *string
	// elementRangeRefusal, where it is set, is where setArrayElem leaves the
	// sentence of an element store whose subscript landed out of range,
	// rather than writing it and giving up: a builtin that stores through
	// an operand decides the cost itself. See
	// Semantics.OutOfRangeElementToAnOutputOperand.
	elementRangeRefusal *string
	// callEndedOnAReturn says the function call that last unwound ended on
	// a `return` written in it rather than by running off its end. See
	// Runner.forcedByATrapFunction.
	callEndedOnAReturn bool
	// trapInterrupt says the shell is unwinding because a `TRAP<signal>`
	// function returned a status other than zero. See trapinterrupt.go.
	trapInterrupt bool
	// interrupts is the box the shell and its clones share about an
	// interrupt held while a foreground program runs. See
	// foregroundinterrupt.go.
	interrupts *interruptBox
	// inParensBody says this runner is the body of a `( … )`, and not any
	// other clone. See interruptAtParenthesesEnd.
	inParensBody bool
	// heldInterruptDeath says this runner died of an interrupt held inside
	// parentheses, which its parent dies of too.
	heldInterruptDeath bool
	// endedWhereItsSignalLanded says this runner is a subshell that a signal
	// it sent the shell ended where it landed, trapped or fatal: it runs no
	// EXIT trap of its own, and the unforked subshell around it ends over it
	// too. See subshelltrappedsignal.go.
	endedWhereItsSignalLanded bool
	// locatesFunctions is whether a names-only function listing says where
	// each function was defined — see Runner.LocatesFunctions.
	locatesFunctions bool

	// recordsCallArgs and callArgs are the arguments of each call the shell
	// is inside, kept only while something asks for them. See
	// interp/callarguments.go.
	recordsCallArgs bool
	callArgs        []callArgs
	// debugActionDecides is whether a DEBUG action's *status* decides what
	// runs next — see Runner.DebugActionDecides.
	debugActionDecides bool
	// debugSkip is the answer one firing left behind: the command that
	// firing preceded must not run. Cleared where it is read, so an earlier
	// command's answer cannot skip a later one.
	debugSkip bool
	// funcLine is the line the function being run was written on, which one
	// dialect counts a message's line from instead of from the top of the
	// file.
	funcLine int
	// outsideCall is how many innermost frames the location has stepped out
	// of, which is nonzero only while [Runner.LocatedAtTheCall] runs. A count
	// rather than a flag because a nested use must put back what it found.
	outsideCall int
	// sourceDepth is how many sourced files are running, which is the other
	// place a `return` has something to return from. A count rather than a
	// flag because a sourced file may source another.
	sourceDepth int

	// currentShellSubstDepth is how many `${ …; }` bodies are running. Their
	// body is a frame a `return` leaves, which is what keeps `v=${ echo hi;
	// return 42; }` from being a `return` with nothing to return from. See
	// Runner.hasSomethingToReturnFrom and Runner.currentShellSubst.
	currentShellSubstDepth int
	// inSubstBody says that what is running was read out of a substitution's
	// body rather than out of the shell's own input. One line counter behaves
	// differently in there — see Runner.commandLine, which is the only reader.
	// A flag rather than a count because the question is which text this is,
	// not how deep it is, and a clone carries it over the boundary.
	inSubstBody bool
	// substOuterLineBase is the line offset in force where the command
	// substitution being run was written, which a trap body numbered from its
	// own lines goes back to. See Runner.enterTrapBody.
	substOuterLineBase int
	// shellInputClosed says this shell runs in the fork a process
	// substitution's body is, which has closed the descriptor the shell reads
	// its program from. Only the zsh allocation base reads it — see
	// Runner.firstAllocatedDescriptor — and a clone carries it, since
	// whatever the body forks has lost it too.
	shellInputClosed bool
	// fdNode is this runner's place in the tree of forks it stands in for,
	// which says whose descriptor table a claimed descriptor is in. Made
	// lazily for the runner a script started in and by clone for every
	// other. See fdlineage.go (#6543).
	fdNode *fdLineage
	// emptyNameIsASelfReference says the declaration being read carries the
	// reference letter under its on sign, where an empty name is refused as a
	// reference to itself rather than as a bad name. See
	// Runner.badBuiltinName.
	emptyNameIsASelfReference bool
	// expandErr records that an expansion failed — a division by zero, a
	// number that is not one. The command does not run, which is what every
	// shell in the panel does and what the exit status has to say.
	expandErr bool
	// badSubscript records that the expansion which failed was a **subscript**
	// that would not evaluate, rather than any other unreadable expression.
	//
	// A second flag beside expandErr rather than a reading of it, because the
	// give-up they lead to differs by exactly this much: a bracketed
	// expression gives a `-c` string up whole and the same arithmetic outside
	// brackets resumes at the next command. Measured at seven bracketed sites
	// and four bare ones — see Runner.giveUpForABadSubscript, which is the
	// door this routes to (#3502). Cleared with expandErr, everywhere
	// expandErr is cleared.
	badSubscript bool
	// literalPlacementRefused records that an array literal's element was
	// refused where it would have been placed — a position before the first,
	// or a subscript that expanded to nothing where that is refused — rather
	// than that its subscript failed to evaluate. Set by
	// Runner.literalElemPos and read by the one store that streams, which
	// saves and clears it around its own placement. See
	// Semantics.RefusedPlacementKeepsWhatTheLiteralPlaced.
	literalPlacementRefused bool
	// badRange records that the expansion which failed was a **substring
	// range** — the offset or the length of `${v:off:len}` or of
	// `${a[@]:off:len}` — rather than any other unreadable expression.
	//
	// A third flag beside expandErr and badSubscript, and it exists for one
	// of the two reasons that one does and not the other. What it shares:
	// POSIX mode does not sharpen a give-up over it, exactly as it does not
	// over a bracketed subscript. What it does not: a range gives up the
	// *line* and nothing more, where a subscript gives a `-c` string up
	// whole — so the two cannot be one flag, and a reading that made them
	// one would give `echo ${v:1+}` a subscript's unwinding.
	//
	// Keyed on the range's own reader and not on "an expression inside a
	// parameter expansion", which is the near-rule the measurement rules
	// out: `${v:$((1/0))}` is an arithmetic expansion written inside the
	// range, and the mode sharpens *that* on both routes (#4804). Cleared
	// with expandErr, everywhere expandErr is cleared.
	badRange bool
	// arithNounsetNamedTheParameter records that the expression which failed
	// was stopped by `set -u` reaching a name it read, in a dialect that
	// calls that refusal the shell's own rather than the expression's — see
	// Runner.arithNounsetRefusal and Semantics.ArithNounsetRefusalIsFatal.
	//
	// A third flag beside the two above and for the same reason the second
	// one is there: what it changes is who the failure belongs to. The
	// sentence is written bare instead of being worded as the construct's —
	// `set -u; (( b ))` is `b: unbound variable` in bash and not `((: b:
	// unbound variable`, which is what that shell writes for `(( 1+ ))` — and
	// the shell is already stopping with a status of its own, so nothing
	// downstream decides either again. Cleared with expandErr, everywhere
	// expandErr is cleared.
	arithNounsetNamedTheParameter bool

	// refusalSpokenAs is the name a refusal this declaration reaches through
	// a name reference should say, which is the operand as written rather
	// than the cell the redirect led to. Empty everywhere else. See
	// Runner.declarationRefusalNamesTheOperand.
	refusalSpokenAs string
	// readWritesAsked counts the names a `read` has asked the freeze about,
	// so the first can be told from the rest; readRefusesTheArray says the
	// name refused is the array `read -A` fills. See Runner.readMayWriteAs.
	readWritesAsked     int
	readRefusesTheArray bool
	// declarationSpeaker is the builtin whose operand a declaration's element
	// store is running for, kept while the store has that builtin's name out
	// of the location. The one complaint in that region which is the
	// *language's* rather than the store's still names it in one column —
	// see Runner.badSubscriptToADeclaration.
	declarationSpeaker string
	// commandRecords is what the running simple command keeps about itself:
	// its prefix values and what its walks read, keyed by its own nodes.
	// Embedded so the fields read as the Runner's, and one struct so that
	// Runner.simple sets the whole of it aside as a command starts and puts
	// it back as it ends. See interp/commandrecords.go (#6989).
	commandRecords
	// traceLineForAChild says the trace line being written is a command's
	// that runs in a child, so an open line written ahead of it stays
	// pending. See openTraceLine.keptForAChild.
	traceLineForAChild bool
	// prefixValueSpeaker is the running command's prefixSpeaker armed for
	// the length of one prefix value's expansion. See
	// interp/prefixfailurelocation.go.
	prefixValueSpeaker prefixValueSpeaker
	// prefixHeldNames are the names the running builtin's own assignment
	// prefix is holding, and prefixKeptNames those of them a declaration
	// inside it has taken for the shell rather than for the command — see
	// Runner.keepThePrefixEntry and Semantics.DeclarationPromotesThePrefixEntry.
	//
	// Slices and not maps, for the reason the two above are: a prefix is one,
	// two or three assignments, so the scan is shorter than hashing, and a
	// map here would be a *table* on the Runner that every clone has to own
	// or be excused from sharing. Both are per-command scratch, saved and put
	// back around the builtin because a builtin can run another one.
	prefixHeldNames []string
	prefixKeptNames []string
	// prefixShadowed are the names a declaration inside the running builtin
	// has taken a *fresh* scope for while a prefix was holding them, so the
	// entry has moved into the cell the declaration made and the outer name
	// is no longer this command's to keep. See Runner.prefixEntryShadowed.
	prefixShadowed []string
	// prefixHeldUndo is what those names held before the running builtin's
	// prefix was applied, so a declaration that takes one into a scope of its
	// own can hand the take-back over to that scope. See
	// Runner.scopeTakesOverThePrefixEntry.
	prefixHeldUndo []savedVar
	// prefixHeldAssigns is the running builtin's prefix whose names
	// prefixHeldNames are, for `exec` to ask which of them its replacement is
	// handed. See Runner.prefixNamesNoReplacementIsHanded (#7682).
	prefixHeldAssigns []*syntax.Assign
	// globalUnderItsOwnPrefix are the names a `-g` declaration has lifted
	// that prefix off, for the length of the declaration. The promotion
	// question is not put for one of them: a declaration writing the cell
	// *underneath* the prefix is not keeping the prefix's value, and the two
	// answers are measurably different — see
	// interp/globalunderitsownprefix.go.
	//
	// A slice for the reason the three above it are: a prefix is one, two or
	// three assignments.
	globalUnderItsOwnPrefix []string
	// functionPrefixNames are the names the running function call's own
	// assignment prefix is holding — a second live prefix, one frame out from
	// the one above, and the one `f(){ local c; }` called as `c=2 f` meets.
	// Saved and put back around each call, so an inner call written without a
	// prefix of its own is holding nothing.
	functionPrefixNames []string
	// callPrefixes is one frame per *enclosing* call that was written with an
	// assignment prefix, outermost first: the names it is holding and what
	// they held before it. functionPrefixNames above is the innermost frame's
	// names and answers "does this call have a prefix"; this answers "is any
	// call I am inside holding this name", which is a different question and
	// the one `unset` asks. See interp/unsetenclosinglocal.go.
	callPrefixes []callPrefixFrame

	// inATrapAction says a trap action is running anywhere below here, and
	// trapActionOwnBody narrows that to the action's *own* commands — the
	// second is cleared for the body of a function the action calls and the
	// first is not. trapEntryStatus is what `$?` was when the action began.
	//
	// Two flags because the readings disagree about how far the answer
	// reaches, which is measured rather than tidy. With
	// `inner() { false; return; }` called from the action, bash, dash and
	// zsh answer 1 — the function's own last command, the ordinary reading —
	// and ksh93 answers 0, the same zero it gives in the action itself. So
	// ksh93's reading covers the whole extent and the other two stop at the
	// action's body. Outside a trap entirely all four answer 1, which is
	// what says this is the trap's question and not `return`'s.
	//
	// See Semantics.TrapReturnStatus, Runner.runTrapHandler where both are
	// written, and Runner.callFuncAs where the narrower one is cleared.
	inATrapAction     bool
	trapActionOwnBody bool
	trapEntryStatus   int

	// homeWasSet says this shell has had a home directory, which is what
	// lets `cd` tell "there is no home" from "the home has been removed".
	// See interp/shellhome.go and Semantics.CdRemembersAHomeThatWasUnset.
	homeWasSet bool
	// expandingWord is the word being expanded and expandingSpan which of
	// its spans, so a diagnostic about an expansion can name the text around
	// it: two dialects blame the word rather than the `${…}`, and by the
	// time anything has failed the word is a list of spans. Nil where an
	// expansion was reached from something that is not a word.
	expandingWord *syntax.Word
	// storingForPrint marks a `printf -v` that zsh's `print -v` stores
	// through. See StoreAsPrint.
	storingForPrint bool
	// emptyKeyDeclaredBy is the expansion whose operator has just made the
	// empty key of a table, so the read of the same element that follows in
	// that one expansion finds the key present without warning a second time.
	// See operatorReachesAPresentEmptyKey.
	emptyKeyDeclaredBy *syntax.ParamExpr
	// prefixMakesAFreshCell says the prefix being refused is one a
	// `function`-form call scopes to itself, in a cell of its own that a
	// readonly name outside it does not freeze (#6969).
	prefixMakesAFreshCell bool
	expandingSpan         int
	// expandingOuterWord is the *outermost* word of that nesting: the word
	// the command line holds, before any operand of an expansion inside it
	// took over expandingWord.
	//
	// The two are a pair because the two word-naming dialects disagree about
	// which one their sentence means, measured 2026-09-12 on an operand that
	// holds an expansion the grammar could not read:
	//
	//	                              ksh93                  bash 5.3
	//	"${v#${BAD}}"                 "${v#${BAD}}"          ${BAD}
	//	"pre${v#${BAD}}post"          "pre${v#${BAD}}post"   ${BAD}
	//	"${u:-${BAD}}"                "${u:-${BAD}}"         ${BAD}
	//
	// So the whole-word subject is the outermost word and the quoting-run
	// subject is the innermost — see badSubstitutionSubject. Reading both
	// from one field made each dialect right on whichever route the other
	// was not.
	expandingOuterWord *syntax.Word
	// expandingArith is the text of the arithmetic expansion whose
	// parameters are being substituted, and empty outside one — cleared by
	// every word entered inside it, so it names only an expansion standing
	// directly in the expression. See
	// Diagnostics.BadSubstitutionInArithmeticNamesTheExpression.
	expandingArith string

	// substLevel is what is still open, lexically, around the substitution
	// being expanded — at *this* level of substitution nesting and no other.
	//
	// It is the whole of what the second message after a refused body needs
	// from one dialect, and it is not derivable from the failing span: the
	// quote of `"${x:-$(for)}"` is on the *enclosing expansion's* span and
	// the brace is on no span at all, so a message read off `span.Quoting`
	// alone answers neither. See substecho.go for the measurement and for
	// why a level is the unit (#3355).
	substLevel substLevel

	// substLevelsOut are the levels outside it, outermost first. A level
	// with nothing open writes no line and the level outside it still
	// writes its own, so the answer is the innermost level that holds
	// something rather than the innermost level.
	substLevelsOut []substLevel

	// substFragmentLine is how far into the script the text being expanded
	// begins, for a text that was lexed **again at run time** and so numbers
	// its spans from one: an arithmetic expansion's expression is such a
	// text, because an expression holding an expansion is not read until it
	// has one. Nought where the spans being expanded are the script's own.
	//
	// Read by Runner.spanLineBase, which is where a substitution's body is
	// placed in the file. Without it a body refused inside a `$(( … ))` was
	// located at line 1 wherever the expansion stood, in every dialect
	// (#3810) — the same fact the operand route had, one read earlier.
	//
	// Accumulated rather than set, so a `$(( … ))` inside a `$(( … ))` is
	// still placed in the file, and cleared at the door of a substitution
	// body, whose own lines are counted by Runner.lineBase instead. See
	// inArithText and atFreshSubstLevel.
	substFragmentLine int

	// commandFirstWord is the word of the *first token* of the simple command
	// being run — the earliest of its assignments, its words and its
	// redirections as they were written — or nil outside one.
	//
	// One message reads it, and only by pointer identity against
	// expandingOuterWord: one dialect's refusal for a backquoted body counts
	// the body's newlines a second time exactly where the substitution stands
	// in the command's first token, so `` v=`…` `` and `` v=1 w=`…` `` are
	// two different answers about the same body. See
	// Diagnostics.BackquotedSubstitutionFailureAddsItsBodysNewlines for the
	// sweep and for the two controls that say it is the token's position
	// rather than whether the command has a name.
	//
	// A word pointer rather than a position, because an assignment's value is
	// the word that expands and it does not begin where the assignment does.
	// Stale values are harmless for the same reason: a word read by some
	// other construct is a different pointer.
	commandFirstWord *syntax.Word

	// scriptText is the source of the program the front end is running, and
	// runText the text some other route is running in its place. Read by one
	// diagnostic and written by the routes that run text; see runningText.
	scriptText string
	runText    runningText

	// expandingNestedInner marks the expansion of the *inner* of a nested
	// `${${…}}`, whose fields are read by the operator around them rather
	// than by the command line.
	//
	// It decides one thing: whether an empty field survives. On the command
	// line an unquoted empty element is no field at all, which is unanimous
	// and has nothing to do with splitting — `a=(one "" two); printf "[%s]"
	// ${a[@]}` is `[one][two]` in every column. As the inner of a nesting it
	// is a value the outer operator is about to read, and it survives *in
	// quotes*: measured on zsh 5.9.2, `"${(j:,:)${(@)${a[@]}}}"` on the same
	// array is `one,,two`. Unquoted, a list's empty element is gone before the
	// outer half reads it — `${(j:,:)${(@)${a[@]}}}` and
	// `${(j:,:)${${a[@]}}}` are both `one,two`, re-measured 2026-10-02 — and
	// what keeps an empty field there is an `=` split's, which stays either
	// way. See unquotedInnerDropsItsEmpties (#5412).
	//
	// Dropping it made an *alternation pattern* one alternative short and
	// still a valid pattern, so nothing failed and it matched the wrong
	// things (#1596).
	expandingNestedInner bool

	// substitutedWordSplit is the `${=…}` node whose operator word was split
	// as it expanded, so that the fields it came to are not split again.
	// Set by substitutedWordFields and taken by the list path that called it.
	substitutedWordSplit *syntax.ParamExpr
	// arrayAssignSplit is the same for an `(A)` assignment's operand, split
	// as it was stored; flaggedWords takes it. See assignThroughFlags.
	arrayAssignSplit *syntax.ParamExpr

	// readingARangeEnd counts the ends of a subscript pair being evaluated,
	// which a subscript of 0 does not move. See Runner.rangeEndValue.
	readingARangeEnd int

	// flagWordBare is which of the words a flag group handed back are bare —
	// empty fields a split or a nested list made, rather than empty values —
	// passed from flaggedWords to expandFlagged and cleared there.
	flagWordBare []bool
	// flagKeepsBare says those bare words are kept unquoted, which a nested
	// `=` split's are. See Runner.nestedElementsAreBare.
	flagKeepsBare bool
	// builtinRenamedFrom is the builtin a RunBuiltinAs is running under
	// another name, whose name its messages open with.
	builtinRenamedFrom string
	// charDevFile and charDev remember whether standard output was a
	// character device, for holdBuiltinOutput.
	charDevFile *os.File
	charDev     bool
	// terminalCapability is the reader SetTerminalCapabilityReader installs.
	terminalCapability func(r *Runner, termcap string) string
	// nearestColors is the predicate SetNearestColors installs.
	nearestColors func(r *Runner) int
	// listNulls is, per field the unquoted list path last produced, whether
	// that field is one of the empty *elements* the list held rather than
	// anything the splitter made. It is handed from elementFields to
	// expandAt, which is its whole lifetime: set at the one place that knows
	// which fields the elements were, cleared at the entry to the call that
	// reads it, and never seen by anything in between. See
	// interp/emptynullfield.go for what the mark is for.
	listNulls []bool

	// listEdges is the boundary that same split left at either end of the
	// list, with the same lifetime — the two travel together as a listMarks
	// out of expandAt. See interp/splitawayedge.go.
	//
	// Stored beside listNulls rather than inside one struct with it, which
	// is not tidiness lost for nothing: TestACloneOwnsEveryStack enumerates
	// the *slices* declared on Runner, so a slice moved inside a struct
	// leaves sharedStacks without being noticed — which is the hole that
	// test's own comment describes `scopes []*scope` falling through.
	listEdges listEdges

	// splitWordLiterals arms the literal text of one word for field
	// splitting: the word a `-` or `+` substitutes is part of an unquoted
	// expansion's result, so the blanks written in it separate fields. It is
	// consumed by the loop that walks that word and cleared for everything
	// inside it. See splittingTheSubstitutedWord.
	splitWordLiterals splitLiterals
	// nestedHeld is one nested expansion's fields, handed from the list half
	// of a span's expansion to the scalar half so the inner runs once. See
	// nestedHold.
	nestedHeld nestedHold
	// subscriptBeforeTheFirst says the subscript read last named the place
	// before an array's first element — a `[0]` where the first is `[1]`, or a
	// backward search that found nothing — rather than a place past its end.
	// Both name no element; only the first is *no field* under a quoted
	// expansion that keeps its fields, measured on zsh 5.9.2: with `q=(a)`,
	// `"${(@)q[0]}"` and `"${(@)q[(R)zz]}"` are no word where `"${(@)q[5]}"`
	// is one empty one (#5992). Reset by every read, and carried by the
	// subscript hold so a second reader of the same span sees it too.
	subscriptBeforeTheFirst bool
	// countOnlyRead names the array a counting `${#a}` is reading, for the
	// one read of the name that needs only to know it is set. Cleared by
	// that read. See Runner.lengthCountsTheArray.
	countOnlyRead string
	// nestedShape is whether the nested expansion expanded last came to a
	// list, kept past the hold so the expansion one level out can ask it.
	// See nestedShapeOf.
	nestedShape nestedShapeMemo
	// sourceHeld is one parameter's source, kept for the other readers of
	// the same node in the same span so that an expansion reads its
	// parameter once — see sourceHold, where the three things a second read
	// costs are written down.
	sourceHeld sourceHold
	// subscriptHeld is the same for one node's subscript, which is
	// arithmetic and may move — see subscriptHold.
	subscriptHeld subscriptHold
	// subscriptCameTo is the number the last subscript evaluated came to,
	// which arraySubscript keeps beside the elements it holds — see
	// subscriptIndexRecord.
	subscriptCameTo subscriptIndexRecord
	// subscriptSubsts is one subscript's substitutions, run once and kept
	// for every reader of the same brackets in the same expansion — see
	// subscriptSubstHold, which is why a subscript's `$( … )` runs once
	// rather than once per road to it.
	subscriptSubsts subscriptSubstHold

	// cycleWarns counts the name-reference cycle warnings one expansion has
	// said. See cyclewarnings.go.
	cycleWarns cycleWarnHold
	// pairOverACycleOwed is the pair a local reference made over the shell's
	// own cycle owes once its own self reference pair is said. See
	// Runner.localOverACycle.
	pairOverACycleOwed bool
	// cyclePairOpensWith is the operand a declaration was written through,
	// where it lands on the self reference at the end of the operand's
	// chain: the next circular warning names it rather than the self
	// reference. See Runner.declarationLandsOnASelfReference.
	cyclePairOpensWith string
	// arithOutward is the arithmetic element accesses through a reference
	// that resolves outward that are under way. See arithoutward.go.
	arithOutward arithOutwardState
	// braceFan is the work one word's expansions did, kept for the other
	// names its braces made — see braceFanHold, which is why `{a,b}$(f)`
	// runs `f` once in the columns that say so rather than once per name.
	braceFan braceFanHold
	// unspecified records that a script depended on an axis no dialect had
	// answered, so a caller can tell that from an ordinary failure.
	unspecified bool
	// paramsReplacedBySet records that `set` replaced the positional
	// parameters of the list in effect right here, which is what one
	// dialect reads when a sourced file ends — see
	// Semantics.DotSetCancelsTheRestore and runDotText.
	//
	// It is about *this* list and not about the shell, so every place that
	// swaps the list swaps this with it: a function call saves and clears it
	// around the body, and a subshell takes its own copy, which is why a
	// `set` inside either leaves the caller's restore alone exactly as the
	// shells were measured to. `shift` does not set it, which is the control
	// the axis was measured against.
	paramsReplacedBySet bool
	// globMissed records that a pattern matched nothing, so the no-match
	// axis can report it once the whole field is known.
	globMissed bool
	// globCodeStatusBefore is `$?` as the pattern whose qualifier code is
	// running began, which decides the files that code never reaches once an
	// earlier file's code has asked to leave. See runGlobCode.
	globCodeStatusBefore int
	// keepRedirs records that this command's redirections outlive it, which
	// is `exec > log` and nothing else. The dispatcher clears it after acting
	// on it, so it cannot leak into the next command.
	keepRedirs bool
	// completions are the specs `complete` registered, kept verbatim so a
	// bash_completion.d file run in a non-interactive shell registers, lists
	// and removes them the way it would in bash — nothing here completes.
	completions map[string]completionSpec

	// verbose is `set -v`: each line is written back as it is read, which
	// the front end does — it is the one holding the raw text.
	verbose bool
	// errtrace is `set -E`: the ERR trap carries into functions the dialect
	// would otherwise bound it out of.
	errtrace bool
	// functrace is `set -T`: the same carriage for DEBUG and RETURN.
	functrace bool
	// lastArg is the previous simple command's last expanded argument, kept
	// for the `$_` the dialects that move it answer with.
	lastArg    string
	lastArgSet bool
	// inputLastArg is the same record kept under ksh93's rule: only a simple
	// command standing alone on a line at the top level of the input writes
	// it. atInputLevel is the gate, set for each such statement and cleared
	// the moment a command uses it, so everything a call or an `eval` goes on
	// to run is below the level. See interp/underscoreframe.go.
	inputLastArg    string
	inputLastArgSet bool
	// underscoreWritten says a script has assigned to `$_` since the last
	// time the shell stamped it. The value is in Runner.assigned like any
	// other message to a producer; this is what says it is newer than the
	// stamp, which is the whole of what makes it readable in the one dialect
	// that stamps between the commands it *reads* rather than before every
	// command. See interp/underscoreframe.go.
	underscoreWritten bool
	atInputLevel      bool
	pendingInputArg   underscorePending
	// noexecUnread counts the commands `set -n` reaches and reads nothing
	// of. One shape: a `time` clause's body, measured silent where a
	// negation's is not.
	noexecUnread int
	// noexec is `set -n`: read, never run, never unset — even the `set +n`
	// that would clear it is a command.
	noexec bool
	// onecmd is `set -t`, and unlike noexec it is *not* one-way: the front
	// end reads it once the line it was set on has finished, so a `set +t`
	// later on that same line is seen and cancels the stop — measured, `set
	// -o onecmd; set +o onecmd; echo B` on one line of a script runs the
	// line after it too.
	//
	// The shell it stops is the one *reading*, which is why the state lives
	// here and the stopping lives in the front end: this package runs what
	// it is handed and has no say in whether there is more.
	onecmd bool
	// restricted is `set -r`, and it is the one option in this table that
	// can never be turned back off: a shell that has entered restricted mode
	// stays in it for the rest of its life, and the `+r` that would undo it
	// is refused as an option the shell has not got. See restricted.go for
	// what the state costs a script and for why the refusal is worded that
	// way rather than as a request declined.
	//
	// Inherited by a subshell because a clone copies it, which is the
	// measured answer: a restricted shell's subshell is restricted too, so
	// `( cd / )` is refused exactly as a bare `cd /` is.
	restricted bool
	// keywordAssignments is `set -k`: with it on, a `name=value` word
	// standing *after* the command name is a prefix assignment rather than a
	// positional argument. See keywordassign.go, which carries the panel and
	// the two shapes recorded there rather than modeled.
	keywordAssignments bool
	// monitor is `set -m`. Background jobs already run in process groups of
	// their own here (see setProcessGroup), so in a non-interactive shell
	// what the option adds is the state itself: the listings and `$-`
	// answer with it, and nothing is announced — measured, no shell in the
	// panel tells a script about its jobs even with the option on. Whether
	// a shell with no terminal grants the request at all is the dialect's
	// (Semantics.MonitorNeedsATerminal). Distinct from JobControl, which is
	// the front end saying there is a *person* to report jobs to.
	monitor bool
	// monitorInherited says the monitor this runner holds is the one the
	// body it runs was forked with, and has not been set since. A real
	// shell's fork keeps the option and runs no job control under it, so
	// what such a body forks leads no process group of its own, until the
	// body runs `set -m` itself (#7329). Set at each fork, by forkProcess,
	// and cleared by `set -m` and `set +m`; the shell's own is never set.
	// Read only there, for Process.monitored.
	monitorInherited bool
	// elementIsTheParentheses says this runner is a pipeline element whose
	// whole command is a `( … )`, which the parentheses' clone reads to stand
	// for the element. Cleared on that clone. See Process.isTheElement.
	elementIsTheParentheses bool
	// tracksCommands is command tracking — the option bash lists as hashall
	// and ksh93 as trackall, `set -h` in both. It is permission to remember
	// where commands were found, and since #2554 there is a table behind it:
	// where the dialect reads the option as a stop rather than a preference,
	// turning it off empties nothing and fills nothing, and every spelling of
	// `hash` says so. See Semantics.HashObeysCommandTracking.
	//
	// Read through Runner.commandTracking and written through
	// Runner.setCommandTracking, never directly. Two of the panel start it
	// *on* and say so in `$-`, so the zero value is not their answer, and
	// one of those two turns it back off when it is interactive — a default
	// that moves with the invocation, which a field initialized once cannot
	// hold. tracksCommandsMoved is what parts "the script said so" from
	// "nobody has said anything yet"; until it is set the answer comes from
	// the startup letters, which is where the dialect already declared it
	// (#1951).
	tracksCommands      bool
	tracksCommandsMoved bool
	// stdinOptionMoved and stdinOption are `set -o stdin`, one dialect's name
	// for the route the program arrived by. The route is a fact the front
	// end carried in, so the option *reads* it until a script writes it —
	// which that shell allows, measured: `set +o stdin` on the standard-input
	// route takes the `s` out of `$-`, and `set -o stdin` under `-c` puts one
	// there. Two fields rather than one because "not moved" and "moved to
	// off" are different answers and the route decides only the first.
	stdinOptionMoved bool
	stdinOption      bool
	// debugOption is the same dialect's `debug`, which its own shipped build
	// acts on no more than this one does: the name is listed, remembered and
	// reported, and it earns no letter in `$-`. Measured — `set -o debug`
	// there is `debug on` in the listing and an unchanged `$-`.
	debugOption bool
	// histIgnoreDups is zsh's histignoredups, which its `set -h`
	// abbreviates. A script cannot see what it does, because a script has no
	// history — but an interactive session does: repl reads it through the
	// dialect's option namespace before it records a line, and a line
	// repeating the one before it is then left out of the list and out of the
	// file. So the state was kept truthfully here before anything read it,
	// and is now read.
	histIgnoreDups bool
	// histExpand is whether `!!` and its family are rewritten before a line
	// is parsed — bash and ksh93 spell it `histexpand` and `set -H`, and zsh
	// spells it `banghist`.
	//
	// Kept here and read by the front end for the reason histIgnoreDups is:
	// this package holds no list. It is *not* the same switch as histRecord
	// below — the two names are listed separately in `set -o` because they
	// are separate states, and `set -H` alone expands nothing.
	//
	// Separate states, and an **AND** wherever a front end reads them: this
	// comment used to say `set +o history` left the expander on over what
	// was already in the list, and that was reasoning rather than a
	// measurement. Measured 2026-09-16 in a script, `set +o history` stops
	// the expansion too, and a later `set -o history` starts it again over
	// the entries the list still holds. Which of the two switches a given
	// route reads is the front end's, and driver's history gate reads both.
	//
	// The default is the dialect's, applied by the front end: measured
	// 2026-09-15 through a pty with a two-row prompt, bash 5.3, bash 3.2,
	// bash-as-sh and zsh 5.9.2 all start an interactive session with it on
	// and a script with it off, and ksh93u+ starts with it off everywhere.
	// See Semantics.HistoryExpansion and HistoryExpansionAtAPrompt.
	histExpand bool
	// histExpandMoved says a script has written histExpand itself, so the
	// front end's default must not overwrite it. `set +H` in an rc file is
	// the whole reason: the file runs before the session's first prompt, and
	// a default applied afterwards would put back the thing it turned off.
	histExpandMoved bool
	// histVerify is whether an expansion that changed the line goes back on
	// the editing line instead of running — bash's `shopt histverify` and
	// zsh's `HIST_VERIFY`. Off in both, and it changes nothing about the
	// expansion itself: the same call gives the same answer and only what is
	// done with it moves. See HistoryExpansionVerifies.
	histVerify bool
	// histJoinLines is whether a command typed over several physical lines
	// becomes one joined entry rather than an entry holding the newlines it
	// was typed with — bash's `shopt lithist` read the other way round. See
	// HistoryJoinsATypedCommand, where the measurement is.
	histJoinLines bool
	// histSplitLines is whether a command typed over several physical lines
	// becomes one history entry per line rather than one entry. Held as the
	// negative so that the zero value is this core's own state — one entry —
	// the way histJoinLines beside it is. One dialect names the positive, as
	// `shopt -u cmdhist`. See HistoryKeepsATypedCommandWhole.
	histSplitLines bool
	// histReedit hands a *failed* history expansion back to the person to
	// edit rather than throwing the line away. Off with nothing said; one
	// dialect names it, as `shopt -s histreedit`. See
	// HistoryExpansionReedits.
	histReedit bool
	// dialectCompgen are the `compgen -A` actions a dialect generates and
	// this package cannot, and dialectCompgenAfter is where each one sits in
	// the order — the core action it follows. Nil in a shell whose dialect
	// added none. Installed through SetCompgenAction; see
	// interp/compgendialect.go.
	dialectCompgen      map[string]func(*Runner, string) []string
	dialectCompgenAfter [][2]string
	// histRewrite is whether the history file is written from the session's
	// list rather than appended to, where the two differ — bash's
	// `shopt histappend` read the other way round. See
	// RewritesTheHistoryFile, where the measurement is.
	histRewrite bool
	// histMemory is the last substitution and search history expansion made,
	// which the next line's `:&` and `%` read. See histexpand.Memory.
	histMemory *histexpand.Memory
	// histRecord is bash's `set -o history`: whether accepted lines are added
	// to the list at all. On for an interactive session and off for a script,
	// measured the same way.
	histRecord bool
	// histEntries and histAdd reach the list itself, which a dialect owns.
	// See SetHistoryStore for why they take a runner rather than close over
	// one.
	histEntries func(*Runner) []string
	histAdd     func(*Runner, string)
	// histStart and histFinish are what the dialect does with its history
	// file when a script first turns the list on and when the shell ends,
	// and histStarted says the first of them has happened. See
	// SetHistoryFile. histSeed is the same list reached from the other
	// side — a front end handing over what a previous session left, which
	// is the one route an interactive shell has into it. See
	// SetHistorySeed.
	histFirst   func(*Runner) int
	histSeed    func(*Runner, []string)
	histStart   func(*Runner)
	histFinish  func(*Runner)
	histStarted bool
	// histFromReader says the front end is putting the program's own
	// commands into that list, which is what makes a builtin's own line the
	// last entry. See SetHistoryListFilledByTheReader.
	histFromReader bool
	// histOwnIgnored says the line now running was kept out of that list by
	// one of the reader's rules, so the last entry is not this command's.
	// See SetHistoryOwnLineIgnored.
	histOwnIgnored bool
	// histHasOwn and histDropOwn are the dialect's answer to whether that
	// line is in the list and how to take it off. See SetHistoryOwnLine.
	histHasOwn  func(*Runner) bool
	histDropOwn func(*Runner)
	// histPromptNumber is the number the history-number prompt escape draws,
	// which is the dialect's arithmetic over the same list rather than this
	// package's. Nil in a runner nobody told, where the escape is refused by
	// name with the rest of the session's own facts. See
	// SetPromptHistoryNumber.
	histPromptNumber func(*Runner) int
	// fcLayout is how `fc -l` writes one entry, which differs by dialect
	// where the list itself does not. See Runner.SetHistoryListingLayout.
	fcLayout fcListingLayout
	// tracksWindowSize is permission to keep $LINES and $COLUMNS abreast of
	// the terminal. bash spells it `checkwinsize` and zsh has no name for it
	// at all because it never stops doing it; the *capability* is neither
	// shell's, which is why the switch is here and the spelling is not.
	//
	// A script cannot see it — a script has no window — so like
	// histIgnoreDups the state is kept here and read by the front end, which
	// is the only thing holding a terminal to ask. Off by default because the
	// panel is split: bash 3.2 starts with it off, dash never assigns either
	// variable, and a core that assigned them anyway would be answering a
	// question three of the six columns do not ask. Each dialect turns it on
	// in Apply where its shell does.
	tracksWindowSize bool
	// windowTerminal is the terminal this shell found, remembered so that a
	// read after the script has redirected itself still has one to ask. See
	// Runner.terminal, which is where the remembering is and where the
	// measurement that says to remember it is; terminalSize named it, and
	// `read -k` now asks the same question about the same file.
	windowTerminal *os.File
	// windowRows and windowCols are how big that terminal was when $LINES and
	// $COLUMNS last answered, and windowSettled says the pair has been read at
	// least once. Together they are the memory the rule needs: a window that
	// *changed* supersedes what a script assigned, and "changed" cannot be
	// asked without a number to compare against. See windowSizeValue.
	windowRows, windowCols int
	windowSettled          bool
	// alwaysErrName and alwaysInterruptName are what the dialect spells the
	// two try-always parameters, empty where it has none. alwaysDepth is how
	// many always halves execution is inside, and the two values are what
	// those parameters read there. See alwaysstatus.go.
	alwaysErrName        string
	alwaysInterruptName  string
	alwaysDepth          int
	alwaysErrValue       int
	alwaysInterruptValue int
	// providesWindowSize says this shell has $COLUMNS and $LINES as
	// parameters of its own rather than as variables something assigns. See
	// ProvideWindowSize, and Runner.TracksWindowSize for the other reading.
	providesWindowSize bool
	// autoCd is permission to read a bare directory name as a `cd`. bash
	// spells it `autocd` and zsh spells it `autocd` too — the same name in
	// two option namespaces, which is exactly why the behavior cannot live in
	// either dialect: two copies of it would be two chances to fix one and
	// not the other.
	//
	// It is consulted only where command lookup has already failed and only
	// in an interactive shell, both measured — a directory named `echo` does
	// not shadow the builtin in bash 5.3 with the option on, and
	// `bash -c 'shopt -s autocd; subdir'` says `command not found`.
	autoCd bool
	// emptyCommandWordOffersNothing is the deviation behind bash's
	// `no_empty_cmd_completion`, and it is stored as the deviation on
	// purpose: this shell completes an empty command word against everything
	// that could run, so the zero value is what it already does and the field
	// records only a session that has asked it to stop.
	//
	// The name in the table is a negative and the switch here is not, which
	// is the whole reason the two are separate: `shopt -s
	// no_empty_cmd_completion` is a request to turn this capability *off*,
	// and a table that stored the option's own bit would have granted it by
	// storing a `true` that meant "on".
	emptyCommandWordOffersNothing bool
	// dotSearchesPathOff withholds the PATH search `.` makes for an operand
	// with no slash in it — bash's `sourcepath`, which is on by default and
	// is the only name any shell in the panel has for the question.
	//
	// Stored as the *negative* so the zero value is the default the option
	// has, which is on. A Runner that was never told about the switch
	// searches PATH, which is what every shell here does.
	dotSearchesPathOff bool
	// shiftPastEndQuiet withholds the complaint `shift` makes for a count
	// above `$#` — bash's `shift_verbose`, which is **off** by default there
	// and is the only name any shell in the panel has for the question.
	//
	// Stored as the negative so the zero value reports, which is what every
	// other column does: a dialect with nothing to say about the count says
	// it through an empty Diagnostics.ShiftTooMany, and this field is for the
	// one shell that has the sentence and withholds it. The other end of the
	// range is not governed by it — bash names a negative count with the
	// option off as well as on, measured.
	shiftPastEndQuiet bool
	// loopControlQuiet withholds the sentence a `break` or `continue` with no
	// loop around it draws, which is what POSIX mode does to it in the one
	// column whose mode does. Stored as the negative for the reason above: two
	// columns are silent here because their Diagnostics holds no wording, and
	// this field is for the shell that has the sentence and takes it away. See
	// Runner.ReportsLoopControlOutsideALoop.
	loopControlQuiet bool
	// locationNamesInstead puts a name where the location's own would have
	// gone, for a message about a construct the shell is *about* to enter
	// rather than one it is in. Empty for every other message, which is all
	// but one of them, and set only around the write it belongs to — see
	// Runner.refuseFunctionNesting, which is the only site.
	//
	// The narrower sibling of Runner.dotFailureFile: that one names a file
	// where the script's name would have gone and this one names a function
	// where the *frame*'s name would have, so it wins over the function rule
	// and over the current-file rule alike.
	locationNamesInstead string
	// funcNest is what the dialect says about the bound on function
	// nesting: the parameter a script moves it with, whether a stored zero
	// is a bound, and whether the refusal ends the script. The zero value
	// is a shell whose bound is its own. See Runner.SetFunctionNesting.
	funcNest FunctionNesting
	// fdVarClosedWithTheCommand takes back a `{name}` descriptor when the
	// command carrying the redirection ends — bash's `varredir_close`, which
	// is **off** by default there and is the only name any shell in the panel
	// has for the question.
	//
	// Stored as the negative so the zero value leaves the descriptor open
	// wherever the dialect's axis says it outlives its command, which is what
	// a Runner that was never told about the option already did. It is a
	// permission and not a behavior: it can only turn
	// Semantics.FdVariableOutlivesTheCommand down.
	//
	// `exec` is outside it, measured 2026-09-22 on bash 5.3.20 with the
	// option on: `exec {e}</dev/null` then `cat <&$e` still reads, while
	// `echo hi {a}>/dev/null` then `cat <&$a` is `$a: Bad file descriptor`
	// and the next allocation takes that number back. There is no command
	// for the descriptor to outlive there, which is why nothing here has to
	// say so — `exec` skips every closer this redirection list builds.
	fdVarClosedWithTheCommand bool
	// operandSubscriptExpandedOnce withholds the second round of expansion a
	// subscript that reached a builtin as **text** gets — bash's
	// `assoc_expand_once` and its synonym `array_expand_once`, the only
	// names in the panel for asking a shell to stop rounding.
	//
	// Stored as the negative so the zero value rounds wherever the dialect's
	// axis says it does, which is what a Runner that was never told about
	// the option already did. The option names the *suppression*, so the
	// bit a dialect's table holds and the bit here have opposite senses and
	// the accessor is where that is decided once.
	//
	// It reaches the three axes that carry it — UnsetExpandsAFlatSubscript,
	// OutputOperandExpandsAFlatSubscript and TestIsSetExpandsAFlatSubscript
	// — and nothing else. A declaration's operand and `[[ -v ]]` round under
	// their own axes whatever this says, measured: see
	// Semantics.DeclarationOperandExpandsItsSubscript.
	operandSubscriptExpandedOnce bool
	// echoExpandsEscapes makes `echo` interpret its backslash escapes with no
	// `-e` in front of them — bash's `xpg_echo`, and the only name in the
	// panel for asking a shell to move to the other side of
	// Semantics.EchoInterpretsEscapes while it runs.
	//
	// The positive direction, because it names a capability the shell turns
	// *on*: a Runner that was never told follows its dialect's axis, which is
	// what the zero value already did.
	echoExpandsEscapes bool
	// localInherits makes a valueless local declaration take the value and
	// attributes of the name at the enclosing scope instead of starting
	// empty — bash's `localvar_inherit`, and the only name any shell in the
	// panel has for the question.
	//
	// The positive direction, because the fresh binding every shell with a
	// local scope makes is what the zero value already does. The letter that
	// asks for the same thing one declaration at a time is declareFlags'
	// `inherit`. See localinherit.go.
	localInherits bool
	// cdCorrectsSpelling is permission for `cd` to correct a misspelled
	// operand rather than refuse it — bash's `cdspell`, and the only shell in
	// the panel with a name for it. The correction itself is in
	// spellcorrect.go, where the completer's `dirspell` will reach the same
	// one rather than growing a second.
	//
	// Interactive only, like the two names beside it, and measured that way:
	// `bash -c 'shopt -s cdspell; cd subdri'` refuses exactly as a shell
	// without the option does.
	cdCorrectsSpelling bool
	// completionCorrectsSpelling is the same permission for the *completer*
	// — bash's `dirspell` — and it is a second field rather than a second
	// reader of cdCorrectsSpelling because bash has two names and a session
	// may hold either one alone.
	//
	// The correction it reaches is the one in spellcorrect.go, and what it
	// asks for is spelled differently there: `cd` shows a person the operand
	// in the shape it was typed, and the completer puts an absolute path in
	// the line. See Runner.CorrectedDirectory.
	completionCorrectsSpelling bool
	// completionExpandsDirectory is permission for the completer to write the
	// directory it actually *read* back into the line, rather than the text
	// that was typed — bash's `direxpand`.
	//
	// It is the other half of the pair, and the pair is not a convention:
	// measured through a pseudo-terminal against bash 5.3.15, `dirspell`
	// alone rings the bell and leaves the line as typed, because a correction
	// nothing may write back is a correction nobody sees. See
	// shellCompleter.paths, which is the only reader.
	completionExpandsDirectory bool
	// checksRunningJobsAtExit is permission to hold the exit for a job that
	// is still running, and to follow the sentence with the job table. Both
	// shells that hold an exit call it `checkjobs`; see
	// Runner.ChecksRunningJobsAtExit for the measurements and for why one
	// bit carries both halves.
	//
	// Off by default because bash starts it off, and turned on by the zsh
	// dialect in Apply, where that shell starts it on.
	checksRunningJobsAtExit bool
	// stoppedJobExitCheckOff is the deviation behind the *stopped* half of
	// the same question, stored as the deviation for the reason
	// emptyCommandWordOffersNothing is: the zero value has to be the shell
	// Semantics.StoppedJobsHoldTheExit already describes, and only a session
	// that has said `unsetopt checkjobs` is departing from it.
	stoppedJobExitCheckOff bool
	// keepsLastPipelineElement is a session asking for the last element of a
	// pipeline to run in this shell rather than in a subshell, overriding
	// Semantics.LastPipelineElementInCurrentShell for as long as it is set.
	//
	// A switch as well as an axis, for the reason stoppedJobExitCheckOff is:
	// one shell in the panel lets a script move the answer and the rest hold
	// it fixed. The zero value is "nobody has asked", so a Runner that has
	// never seen the option follows the axis — which is what keeps the two
	// shells that run the last element there anyway from needing it.
	//
	// See Runner.KeepsLastPipelineElement for the measurements, including the
	// monitor's part in it.
	keepsLastPipelineElement bool
	// editingMode is which of the two `set -o` editing modes is selected,
	// and it is one field because the two names are one state: `set -o vi`
	// in bash 5.3 and in ksh93 turns `emacs` off in the same breath.
	//
	// Three values and not a bool, which is the measurement rather than a
	// generalization: `set +o vi` and `set +o emacs` both leave *both* names
	// off in bash 5.3 and ksh93, so "neither" is a state a script can ask
	// for and a bool could not hold. Turning one on is the only way back.
	//
	// What it selects is which keymap a dialect's binding builtin acts on and
	// nothing more, because this editor has no command mode — the same
	// documented partial the zsh dialect's keymaps keep. The mode is here
	// rather than in repl because `set -o vi` is answerable in a script that
	// has no editor at all, and it is in the core rather than a dialect
	// because both names are the standard's and every shell in the panel has
	// them.
	editingMode EditingMode
	// editingSwitches are `emacs` and `vi` held apart, in the dialect that
	// holds them so. See Semantics.EditingModesAreTwoSwitches.
	emacsSwitch, viSwitch bool
	// posixMode is `set -o posix`, and the posixSaved fields are the answers
	// the axes it moves held before it was turned on, so turning it off
	// restores the dialect's rather than asserting the standard's opposite.
	// Named fields rather than a saved vector: an option changed *while*
	// posix mode is on is not part of the mode and must survive leaving it.
	//
	// One per axis, and they cannot be collapsed into one: the dialects do
	// not agree across them, so a single remembered answer would put the
	// wrong one back for whichever shell disagrees with the rest. zsh carries
	// on past a failed redirection on a special builtin and stops on `unset`
	// of a readonly name; ksh93 is the reverse. The listings below make the
	// same point in the other direction — zsh writes `export V='a b'` for
	// one and `typeset -r R=2` for the next.
	// rereadingAQuotedLiteral is on while a declaration builtin is storing
	// the elements of a value whose parentheses quoting had hidden — see
	// arrayLiteralHiddenByQuoting. It is read by one thing: a refusal made
	// inside that store names the builtin, where the same word's ordinary
	// store may not.
	rereadingAQuotedLiteral bool
	posixMode               bool
	posixSaved              Answer
	posixSavedUnsetReadonly Answer
	// posixSavedReassignReadonly is ReadonlyReassignmentFatal's, for the
	// same reason.
	posixSavedReassignReadonly Answer
	posixSavedSpecialReadonly  Answer
	// arithCommand counts the `(( ))` commands being evaluated, and
	// refusedInACommand says a readonly refusal was made inside one or inside
	// a builtin — see Runner.refuseReadonlyInACommand.
	arithCommand int
	// arithStoringAnElement says the keyed store in flight is an arithmetic
	// expression's. See Runner.refuseAFrozenTableStore.
	arithStoringAnElement bool
	// arithStoreInFlight counts the stores arithmetic expressions are making,
	// so a freeze's refusal can tell an expression's store from every other
	// writer's. See Semantics.ArithStoreRefusedByAFreezeSetsTheArray.
	arithStoreInFlight int
	// prefixTraceStoppedForNoParent says the prefix walk met an entry whose
	// store a missing parent will refuse, so the command's line is not
	// written. See Runner.walkThePrefixBeforeTheRedirections.
	prefixTraceStoppedForNoParent bool
	// arithKeyReadCreating says the keyed store in flight is the key an
	// expression's read leaves behind, which no freeze refuses. See
	// Semantics.ArithKeyReadCreatesTheElement.
	arithKeyReadCreating bool
	refusedInACommand    bool
	// arithConstruct is the spelling of the arithmetic *command* whose
	// expression is being evaluated — `((` for both `(( ))` and the C-style
	// `for` header — and empty everywhere else, which includes every
	// expansion route.
	//
	// It exists for the one math complaint that is *written where it is
	// raised* rather than returned for the construct to word: the empty
	// subscript of a write, which the reporting column carries on from. Every
	// other failure travels back up as an error and is named at the
	// construct's own site through Diagnostics.arithConstructFailure, so
	// nothing else needs to ask. See Runner.mathReportf (#3901).
	//
	// Set around the *evaluation* and not around the expansion that produces
	// the text, which is what keeps `(( z = $(( m[] = 4 )) ))` naming no
	// construct — measured, and bash's answer.
	arithConstruct string
	// Whether a pattern written into a redirection's target is matched.
	// Saved like the rest: POSIX forbids it and both columns that do it were
	// measured to stop in the mode, so the mode asserts the standard's answer
	// on the way in — and has to put the dialect's own back on the way out,
	// since zsh matches one and would otherwise leave `set +o posix` having
	// quietly turned its own reading off (#3207).
	posixSavedTargetPattern Answer
	posixSavedForName       ForNameRunForm
	posixSavedFuncName      FuncNameRunForm
	posixSavedBadOption     Answer
	// And what a bare `.` costs, which the mode moves in bash and in nobody
	// else: saved rather than asserted, because `set +o posix` has to put
	// ksh93's own Yes back and not the standard's answer. See
	// Semantics.DotWithNoOperandIsFatalInPosixMode.
	posixSavedDotNoOperand Answer
	// And the two the mode asserts the standard's own answer to: `.` looking
	// in the current directory once PATH has missed, which POSIX does not
	// have and only bash does, and a file it could not find being fatal,
	// which POSIX requires of a non-interactive shell and which every column
	// was measured to do under the `sh` name. Saved all the same, because
	// leaving the mode has to reach the dialect's answer and not the
	// standard's opposite — the same reason posixSavedTargetPattern is saved.
	posixSavedDotFallback     Answer
	posixSavedDotMissingFatal Answer
	// posixDotSearchOnly says the mode is what took the current-directory
	// fallback away, so what is left for a bare operand is a **search** and a
	// miss is a search miss rather than a file that would not open.
	//
	// It is a flag rather than a third saved axis because it is not a second
	// question: bash words the two misses differently — `.: f: file not
	// found` where the operand was searched for, `f: No such file or
	// directory` where a named file would not open — and `. -p list f`
	// already reaches the first sentence for exactly this reason. A shell
	// that never had a fallback never sets this, so its own wording for a
	// PATH miss is untouched. See Runner.resolveDotPath.
	posixDotSearchOnly bool
	// And whether a special builtin's name may be a function's, which the
	// mode moves at the definition rather than at the parse — so a script
	// may enter the mode, define nothing, and leave it, and the dialect's
	// own answer has to be the one that comes back.
	posixSavedFuncSpecial Answer
	// And the *order* between a special builtin and a function of the same
	// name, which is the second half of the same state and a separate
	// question: there the definition is refused, here it stands and the word
	// does not find it. Saved for the reason above — a script may define the
	// function, enter the mode, and leave it again.
	posixSavedFuncOutranked Answer
	// And whether the mode took the loop-control sentence away, saved for the
	// same reason: the withholding is the runner's capability rather than an
	// axis, so leaving the mode has to put back what the route gave.
	posixSavedLoopControlQuiet bool
	// posixSavedTypeSpecial is TypeDistinguishesSpecialBuiltins', for the
	// reason every field here is one: the mode moves it in bash and the
	// shells that are always in it answer it already, so leaving the mode has
	// to reach the dialect's own answer rather than the standard's.
	posixSavedTypeSpecial Answer
	// The two `set` refusals, saved separately from each other and from the
	// bad-option axis above because the panel does not answer them alike:
	// BusyBox ash is fatal on the letter and not on the name, so one
	// remembered answer would put the wrong one back for it.
	posixSavedBadSetName   Answer
	posixSavedBadSetLetter Answer
	// Whether an assignment written in front of a special builtin is still
	// set on the next line. Saved like the rest, and for a reason the others
	// only half share: the two dialects that answer `No` are the two with a
	// POSIX mode, so this is the field that would be *most* wrong to assert
	// the standard's answer to on the way out.
	posixSavedAssignPrefix Answer
	// The three listing axes the mode moves, saved for the same reason and
	// separately for the same reason: no shell in the panel answers all
	// three alike, so one remembered form could not put three back. The
	// fourth listing axis, DeclareListing, is deliberately absent — `declare
	// -p` does not move, which is what makes this three fields and not a
	// single "listings" one.
	posixSavedExportListing   DeclarationListingForm
	posixSavedReadonlyListing DeclarationListingForm
	posixSavedBareListing     DeclarationListingForm
	// And the one axis the mode moves that is not on the semantics vector at
	// all: whether an alias may stand in for a word the grammar reserves is
	// a question about how a line is *read*, so it lives on the dialect and
	// the mode reaches it the way SetMatchOption reaches the grammar — by
	// replacing the Dialect rather than writing through it. Saved here for
	// the reason the others are: bash takes the alias and zsh takes it too,
	// so leaving the mode has to put the shell's own answer back rather than
	// assert the standard's opposite.
	posixSavedAliasReserved bool
	// And the second dialect field the mode moves, saved for the same reason
	// and separately because the two do not agree: bash expands a reserved
	// word's alias and moves the brace scan, zsh expands the alias and leaves
	// the brace scan alone, so one remembered value could not put both back.
	// See syntax.Dialect.QuoteProtectsTheClosingBraceInPosixMode.
	posixSavedQuoteProtects syntax.BraceQuotePolicy
	// A bad *name* to `export`, `readonly` and `unset -v`, which POSIX makes
	// fatal for a special builtin and bash alone does not. Two fields rather
	// than one for the reason the two axes are two: ksh93 answers them
	// differently, so a single remembered answer could not put both back.
	posixSavedBadDeclarationName Answer
	posixSavedBadUnsetName       Answer
	// And whether a failed expansion gives up the line or the shell, which
	// is the same POSIX rule reaching the expansion phase. Saved rather than
	// asserted on the way out for the reason the rest are, and with one
	// difference worth naming: the core leaves this axis unanswered on
	// purpose, so the mode has to leave an unanswered axis unanswered — see
	// the listings above, which keep the same rule.
	posixSavedFailedExpansion Answer
	// And a `shift` past the end saying so, which is not on the semantics
	// vector either: the withholding is a capability the runner holds and
	// bash's `shopt shift_verbose` is the script's spelling of it. The mode
	// turns it on — measured, `shopt shift_verbose` reports `on` under `set
	// -o posix` and under the `sh` name, and `off` outside both.
	posixSavedShiftVerbose bool

	// histSkipsFile is the dialect's answer to whether an interactive
	// session reads its history file at all. See SetHistorySkipsTheFile.
	histSkipsFile func(*Runner) bool
	// histUnwritten is the dialect's account of what a session still has to
	// write. See SetHistoryUnwritten.
	histUnwritten func(*Runner) (entries, times []string)

	// fds are the descriptors beyond the three named streams — what
	// `exec 6>&1` saves and `>&6` finds again. Values are the io.Reader or
	// io.Writer the descriptor stood for when it was made, which is what
	// "copied as it is now" means. The table is the shell's own bookkeeping:
	// a child process sees the stream a redirection resolved to, not the
	// number, so a script that hands a bare descriptor number to a child for
	// the child's own use is not served by this.
	fds map[int]any
	// coprocOwnEnds are the near ends of every coprocess this shell has
	// started, by the number each was published at and the entry that was
	// put there. Kept because the *table* entry is dropped when the
	// coprocess is let go of and the file deliberately is not — see
	// forgetCoprocFd — which leaves the only reference to an end nothing
	// else names in the garbage collector's hands. CleanUp is where a
	// Runner's life ends and is where they are closed; see
	// closeCoprocEnds (#4499).
	coprocOwnEnds []coprocNearEnd
	// coproc is the pair of descriptors in that table that the running
	// coprocess is reached by. Kept apart from the array a dialect may also
	// publish them in, because one of the two shells with a coprocess
	// publishes no array and reaches them by a letter — see coproc.go.
	coproc *coprocEnds
	// concurrent are the commands this shell has started *beside* itself
	// under a name, through [Runner.StartConcurrent]. Not the job table:
	// measured, a command started this way is not a job — see
	// concurrentcommand.go, which also has the subshell rows the cloning of
	// this table is arrived at from.
	concurrent map[string]*Concurrent
	// execFds are the numbers in that table that `exec`'s own redirection
	// list opened, which one dialect keeps to itself when it runs anything.
	// A per-command redirection on the same number takes the mark off for
	// that command — see ExecOpenedFdReachesACommand, which is the only
	// reader.
	execFds map[int]bool
	// dupFds are the numbers in that table whose entry a duplication made —
	// a second name for a stream another number already held. See
	// Runner.duplicated, which says who reads it.
	dupFds map[int]bool
	// readMarks are the numbers a `read` left a mark on for the next one,
	// each with the stream it read there: a `-n` read that found its end, in
	// the dialect where that sticks, and what a `-N` read a trapped signal
	// gave up had taken, in the dialect that keeps it. See readMark, and
	// Semantics.ReadCountAtTheEndSticksTheDescriptor and
	// ReadExactCountGivenUpKeepsWhatItTook.
	readMarks map[int]readMark
	// readBuffers is what this shell keeps of the blocks ksh93 reads a
	// regular file in, shared with every clone, in the dialect where a
	// counted read's stop turns the next newline into a NUL. See
	// countedreadnul.go.
	readBuffers *readBuffers
	// cloexecFds are the numbers in that table a builtin has marked as not
	// reaching what this shell runs — `sysopen -o cloexec` and nothing else
	// so far. See Runner.KeepDescriptorFromChildren, which is the only
	// writer, and childFiles, which is the only reader.
	cloexecFds map[int]bool
	// outputClosedByThisCommand says the redirection list now in effect for
	// this command **put fd 1 where it is** — `echo hi >&-` and not `exec
	// 1>&-; echo hi`.
	//
	// A close is not the only way a command's own redirection can leave the
	// stream unwritable, which is why this is every assignment rather than
	// the close alone: `print foo 1<file` and `print foo 1>&3` with 3 opened
	// for reading are both silent in the reference and both reach a failed
	// write. Read with the errno at the reporting site — only EBADF is
	// silenced, so a command that redirected its output to a file and then
	// failed to write it for some other reason still says so.
	//
	// One dialect needs the distinction to word a failed write: it says
	// `write error: bad file descriptor` for a write to a stream something
	// *else* closed and says nothing when the writing command closed it
	// itself, and both routes keep the same status. Measured — a close
	// restated on the command silences it even after `exec` parked one, and
	// a close on a group or a function call does not silence the commands
	// inside, so the question is neither `exec` nor the value at the stream
	// but who wrote the redirection. See
	// Diagnostics.InheritedClosedStreamWriteError, which is the only reader.
	//
	// Cleared at the top of every applyRedirs, which is what scopes it to one
	// command: a group's close does not travel to the commands in its body,
	// because each of those reaches applyRedirs of its own.
	outputClosedByThisCommand bool
	// runningAPipelinesLastElement says the shell is running the last
	// element of a pipeline itself. See unforkeddeath.go.
	runningAPipelinesLastElement bool
	// lastElementsCommand is the simple command the last element this
	// shell is running itself comes to once braces that hold nothing else
	// are taken off, nil where it is anything more. See holdingInterrupts.
	lastElementsCommand *syntax.SimpleCmd
	// writeFailedOnItsOwnDescriptor says the running builtin writes to a
	// descriptor it was given by number, so a failed write of its draws no
	// stream sentence. Cleared when builtinWriteStatus reads it. See
	// Runner.BuiltinWritesToItsOwnDescriptor.
	writeFailedOnItsOwnDescriptor bool
	// openedName is the name the redirection just applied opened, as the
	// script named it rather than as the filesystem was asked for it — the
	// join with the working directory is not what a shell prints. Written by
	// applyRedirs on every open and read by readFileSubst, which is the only
	// reader: `$(<dir)` words a read that failed *after* a successful open,
	// and by then the word has been expanded and nothing else remembers what
	// it came to.
	openedName string
	// redirFds are the numbers beyond the named streams that the command
	// being set up has just written, in the order it wrote them. The caller
	// reads it once, to learn what to mark when a command's redirections
	// turn out to outlive it.
	redirFds []int
	// inheritedPublished says InheritedFiles has already been put into the
	// table. Copied by clone with the rest of the struct, which is what keeps
	// a subshell from publishing over the table it was cloned with.
	inheritedPublished bool
	// custom holds builtins registered by a shell built on this package. A
	// nil value is an explicit removal.
	custom map[string]Builtin
	// jobs are the background commands started by this shell.
	jobs []*Job
	// jobsInherited says the table above is the *parent's* and holds nothing
	// this shell started — which one dialect gives a subshell and the rest
	// do not. See SubshellJobsKeptUnderTheMonitor for the measurement and
	// Runner.refuseAJobThisShellDidNotStart for what it costs the verbs that
	// would act on one.
	//
	// It is never true and non-empty at the same time as a job of this
	// shell's own: addJob drops the inherited rows before taking a slot, so
	// "inherited" is a property of the whole table and no row has to carry
	// one.
	jobsInherited bool
	// ownJobsStartAtTwo says this shell is a `( … )` subshell in the one
	// dialect that makes one a job of its own, so the jobs it starts are
	// numbered from two rather than from one, and
	// inheritedCurrentJob/inheritedPreviousJob are the numbers the parent's
	// `+` and `-` were on at the fork.
	//
	// **The marks are carried as numbers and never moved**, which is the
	// whole of the measurement: a subshell does not make its own job the
	// current one, so a mark shows up only where a number coincides. Zero in
	// the two number fields is "the parent had none".
	//
	// Set at the clone rather than in inheritJobs, because it holds for a
	// subshell whose parent had no job at all — where inheritJobs has
	// nothing to decide and returns before the axis. See
	// Runner.runAsItsOwnJob and Semantics.SubshellIsAJobInItsOwnTable.
	ownJobsStartAtTwo                         bool
	inheritedCurrentJob, inheritedPreviousJob int
	// marksFrozen is the same inherited, unmoving marks without the
	// numbering: a forked body that is not parentheses, whose parent holds a
	// job numbered one. See Runner.runAsAForkedBody.
	marksFrozen bool
	// slotOneIsTheBody says number one, while a command holds it, is the
	// forked body itself. See Runner.bodySlotLookup.
	slotOneIsTheBody bool
	// subshellSelfWaited says a `wait` has reached the `( … )` this shell is,
	// which no spec names after. See Runner.subshellSelfLookup.
	subshellSelfWaited bool
	// unforkedSelf says this shell is a `( … )` the dialect did not fork,
	// because nothing in the program follows it: its markers move as the
	// shell's own do, and the slot it holds, one, is the parentheses
	// themselves. See unforkedtail.go.
	unforkedSelf bool
	// tailSubshell says this shell is a `( … )` that is the last thing its
	// parent runs, in the dialect whose last program in it replaces the
	// shell. See Runner.subshellBecomesTheTail.
	tailSubshell bool
	// prefixExpandedInTheChild says this shell is the copy an external
	// command's prefix is expanded in. See Runner.prefixExpansionShell.
	prefixExpandedInTheChild bool
	// tailCmd is the command that is the last thing this shell runs, where the
	// front end has said nothing follows — see LastPart and unforkedtail.go.
	// A node rather than a flag, so that a stale value matches nothing: it is
	// compared by identity at the one command it names.
	tailCmd syntax.Command
	// plainTail is the lone simple command the input ends on, where that is
	// the whole of its statement. See TailExecPlainTopLevel.
	plainTail *syntax.SimpleCmd
	// tailPipe is the pipeline tailCmd stands in, or the pipeline of several
	// the shell's last statement is, where tailCmd is nil. See handTail.
	tailPipe *syntax.Pipeline
	// tailPutsNothingBackOnly says tailCmd was handed on somewhere a shell
	// does not become its last program and does not leave its last
	// parentheses unforked, but does still skip putting back what its last
	// command's redirections replace: the last element of a pipeline, the
	// text of an `eval`, a `( … )`. Only the save rule reads such a tail. See
	// Runner.tailPutsNothingBack.
	tailPutsNothingBackOnly bool
	// listOnTheTail says the command most recently entered is the tail, read
	// as it is entered: by the time its redirection list is applied, a
	// compound command has handed the tail on to its body. See
	// Runner.tailPutsNothingBack.
	listOnTheTail bool
	// nothingBackListsStanding is how many of the redirection lists standing
	// are ones the dialect never puts back, so the EXIT trap runs under them
	// only while nothing standing would be put back over them. See
	// Runner.runExitTrapUnderTheLastCommandsRedirections.
	nothingBackListsStanding int
	// exitTrapUnderTheLastList says the EXIT trap is being run under the last
	// command's redirections, where it reads the status the command failed
	// with rather than the earlier one a give-up shows.
	exitTrapUnderTheLastList bool
	// lastWordEdges is what the last word built into fields left at its two
	// ends, read straight after the build by the one caller that asks. See
	// keepAnExpansionsEdges.
	lastWordEdges wordEdges
	// liveMarksFor is the expansion the word loop is expanding, whose `:s`
	// replacement may mark the pattern characters it wrote. See liveMark.
	liveMarksFor *syntax.ParamExpr
	// deferredInThisWord says a `:s` replacement in the word being expanded
	// wrote pendingMark or headTokenMark, so the word's values are read for
	// them. A value only ever holds one the interpreter wrote while this is
	// set; see Runner.resolvePending (#7602).
	deferredInThisWord bool
	// liveMarkedInThisWord says the word being expanded, or an operand in
	// it, wrote liveMark, so its values are read for live pattern characters
	// and an `=cmd` head. Anywhere else liveMark and equalsMark are a value's
	// own characters; see Runner.liveMarksRead (#7602).
	liveMarkedInThisWord bool
	// liveMarkedAt is the word, and the span of it, whose expansion wrote the
	// live marks liveMarkedInThisWord says were written. See
	// Runner.markLiveWritten.
	liveMarkedAt wordSpan
	// marksWrittenFor is the expansion an earlier step of which wrote marks,
	// so a later step's subject holds marks of ours. See
	// Runner.subjectHoldsForeignMarks.
	marksWrittenFor *syntax.ParamExpr
	// quoteStandInsOut says the subscript being rendered will have its quote
	// stand-ins put back, so a value's own are escaped. See
	// Runner.renderWithStandIns.
	quoteStandInsOut bool
	// subscriptValuesHeld is what each subscript expression came to while one
	// subscript is being read, so its readers share one evaluation. See
	// Runner.holdSubscriptValues.
	subscriptValuesHeld map[string]heldSubscriptValue
	// failedExpansionStatus is what a failed expansion leaves in `$?` while
	// the words being expanded are a declaration's or a `case`'s. See
	// Semantics.FailedExpansionInADeclarationOrCaseSetsNoStatus.
	failedExpansionStatus failedExpansionStatus
	// declarationEvaluatesItsValue says the value being stored is evaluated
	// because the declaration storing it writes a numeric letter. See
	// Runner.typedValueFatal.
	declarationEvaluatesItsValue bool
	// fatalSetNoStatus records that a fatal error left `$?` alone under
	// failedExpansionStatus, for an `always` half to read: the error still
	// ends the construct with the fatal status. See tryClause.
	fatalSetNoStatus bool
	// fatalTurnedZero says the fatal status in `$?` stands for a 0 the
	// failure left, turned into a failure early because the shell is going
	// to end on it. An `always` half reads the 0. See Runner.setFatalStatus.
	fatalTurnedZero bool
	// fatalStatusOwed says the fatal error unwinding left `$?` at something
	// other than the fatal status, which a loop it unwinds out of sets. See
	// Runner.leavingALoopOnAnError.
	fatalStatusOwed bool
	// inABareAssignment says the assignments being stored are a command of
	// their own, with no command word behind them. See
	// Runner.paramErrorInABareAssignment.
	inABareAssignment bool
	// liveMarksAtHead says that expansion opens its word. See headTokenMark.
	liveMarksAtHead bool
	// expandingRawText says the expansion running is part of a text read as
	// a double-quoted string is: a here-document body, an arithmetic
	// expression. See expandRawSpansWith.
	expandingRawText bool
	// unboundByIndirection is the text a `(P)` resolved to, while the
	// nounset check of that expansion runs, so its refusal names the
	// parameter that is unset. See unboundSubject.
	unboundByIndirection *string
	// tailInALoop says the tail was handed on through the last pass of a
	// loop. See TailExecWhereverLastOutsideALoop.
	tailInALoop bool
	// tailReached says this shell came to the program it becomes, whether or
	// not it could become it. See Runner.TailReached.
	tailReached bool
	// jobOrder is the order jobs became *notable*, oldest first: a job is
	// appended when it enters the table and again, moved to the end, every
	// time it stops. It is not the table's order, which is slot order, and
	// the two part company the moment a job stops after a later one started.
	//
	// A slice rather than a `lastJob` pointer because two markers are read
	// off it — the `+` of `%%` and the `-` of `%-` — and the second is not
	// "the job before this one in the table". Measured 2026-09-12 through a
	// pseudo-terminal, with two jobs stopped and a third backgrounded after
	// them: bash 5.3.15 marks the second `+`, the *first* `-`, and the third
	// not at all, which no reading of the table's order produces. See
	// markedJobs.
	jobOrder []*Job
	// commandSlot is the job number the running command holds, in the
	// dialect where one does — zero where it holds none or holds one with no
	// number — and commandSlotHeld says some command is holding it, so that
	// one called from it takes nothing more. See
	// Semantics.ACommandHoldsAJobSlot and Runner.holdACommandsJobSlot.
	commandSlot     int
	commandSlotHeld bool
	// outerSlots are the numbers held by the commands this one runs inside,
	// outermost first, where a holder nests — see Runner.holdACommandsJobSlot.
	// They are taken as commandSlot is, and a marker can land on any of them.
	outerSlots []int
	// listsOneElementPerLine is `typeset -p1`, for the length of the command
	// that wrote it. See Runner.readOptionNumber.
	listsOneElementPerLine bool
	// silentToPrint are the names a `-p` listing writes nothing for, named or
	// whole. See Runner.SetSilentToPrint.
	silentToPrint map[string]bool
	// callsHoldNoSlot says a function called from here holds no job slot:
	// the shell is between commands, calling a function on the line
	// editor's or the prompt loop's account. Cleared for the body the call
	// runs. See Runner.BetweenCommands.
	callsHoldNoSlot bool
	// callsNestASlot says a function called from here takes a job slot of
	// its own even inside a command that holds one: the shell is calling it
	// while a command runs, as `cd` calls `chpwd`. Cleared for the body the
	// call runs. See Runner.whileACommandRuns.
	callsNestASlot bool
	// bodyHoldsNoSlot is the body of the nameless function being entered,
	// which runs as that function and not as the brace group it is written
	// as. See holdsAJobSlot.
	bodyHoldsNoSlot syntax.Command
	// marksByNumber says the `+` and `-` are markCurrent and markPrevious,
	// job numbers, rather than read off jobOrder: a slot has been in play,
	// and a number can then name no job and still be marked. Zero is no
	// marker. See Runner.engageMarksByNumber.
	marksByNumber             bool
	markCurrent, markPrevious int
	// lapsedPrevious is a `-` an inner command's number took as the
	// command let go of it, which names nothing while no command holds that
	// number again. See Runner.holdACommandsJobSlot (#5349).
	lapsedPrevious int
	// commandSerial counts the commands that have held a slot, so that a
	// job noticed under one is told from a job noticed under the next — see
	// Job.noticedInCommand.
	commandSerial uint64
	// commandSerials hands out commandSerial's values, which a nested holder
	// puts back on the way out rather than counting on from.
	commandSerials uint64
	// jobIdents hands out the numbers a job with no process of its own
	// answers to — see Runner.inventJobIdent, which is where the whole of it
	// is. A pointer because it is shared down the clone chain rather than
	// copied with the struct: a subshell must not invent a number one of the
	// jobs it inherited already holds.
	jobIdents *atomic.Uint32
	// inventedJobs is every running job that answers to an invented number,
	// shared down the clone chain the way the kernel's process ids are shared
	// by every process: see Runner.reachInventedJob.
	inventedJobs *inventedJobRegistry
	// anchorSpares is the placeholder kept started for the next body that
	// asks which process it is, shared down the clone chain so that every
	// body takes from and refills the one. See procanchorspare.go.
	anchorSpares *anchorSpares
	// tildeWarnTail is the rest of the word a tilde prefix stands in front
	// of, for the one warning that quotes it. See warnTruncatedTildeNumber.
	tildeWarnTail string
	// keptSubstBodies are the substitution bodies read with their line, in
	// the dialect that runs those trees. See keptsubstbody.go.
	keptSubstBodies map[substBodyKey]keptSubstBody
	// bareWaitLeavesJobs is set while a bare `wait` runs in the column whose
	// jobs it reaps stay for the next listing. See
	// Semantics.BareWaitLeavesJobsForTheListing.
	bareWaitLeavesJobs bool
	// reaped are the jobs a `wait` has already reported the status of, newest
	// last and bounded by reapedJobsKept.
	//
	// They are out of the table: nothing lists them, `%1` does not name them,
	// and the number they held is free for the next job — which is the whole
	// of #2651. They are kept only so that a `wait` naming the same process id
	// a second time can still answer, which six of the seven measured columns
	// do. See Runner.reap and Semantics.WaitRemembersAReapedJob.
	reaped []*Job
	// dropped are the finished jobs the table let go of with nothing having
	// reported them — Semantics.FinishedJobLeavesTheTable — newest last and
	// bounded as reaped is. Like reaped they are out of the table; unlike
	// reaped nothing has told the script their status yet, so the first
	// `wait` naming one's process id answers it whatever the dialect says
	// about remembering, and is then forgotten. Measured 2026-10-01 in
	// ksh93u+, which remembers nothing a `wait` reported and still answers
	// `(exit 4) & p=$!; /bin/sleep .3; wait $p` with 4, and 127 the second
	// time; zsh 5.9.2 answers the same two.
	dropped []*Job
	// listed are the finished jobs a `jobs` listing reported and so let go
	// of, newest last and bounded as reaped is. Out of the table like the two
	// above; a `wait` naming one's process id answers it where the dialect
	// says so. See Semantics.WaitRemembersAListedJob.
	listed []*Job
	// listingEnded is set only while a `jobs` listing is written. It holds
	// the jobs that had ended when the listing began, and every row of that
	// listing reads it instead of asking the job again. See
	// Runner.endedForTheListing.
	listingEnded map[*Job]bool
	// answeringDropped is the dropped job a `wait` by id has just taken out
	// of dropped, which reap then lets go of rather than remembering.
	answeringDropped *Job
	// procSubJobs is the process substitution bodies `$!` has named, where
	// the dialect says a substitution does. Beside the table and never in it:
	// `jobs` does not list them and a bare `wait` does not wait for them, and
	// only a `wait` naming the number reaches one. Bounded as reaped is. See
	// Semantics.ProcessSubstitutionIsTheLastBackgroundJob.
	procSubJobs []*Job
	// lastJobPID is `$!`, which is a *value* and not a reference to a job.
	//
	// Separate from jobOrder because the two stop being the same thing the
	// moment the job ends. The current job — what `%%` names and what a bare
	// `fg` picks — has to go when the job leaves the table, or those two
	// would name something that is not there. `$!` does not:
	// measured unanimous 2026-09-05, `sleep 0 & wait; echo "[$!]"` reports the
	// pid in bash 5.3.15, bash 3.2.57, bash 3.2 as `sh`, dash, ksh93u+ and
	// zsh 5.9.2, and so does the same script under `-i` on a pseudo-terminal
	// where the `Done` notice has already been printed and the job forgotten.
	//
	// It was one field, and the notice forgetting the job emptied `$!` with
	// it. That only showed on a route where something asks for the notices
	// between commands, which until now was the prompt alone.
	// Zero is a real answer here and not an absence — a background builtin
	// runs in this process and its job carries no pid of its own — so whether
	// one has ever been started is a fact of its own rather than a value the
	// number can carry.
	lastJobPID    int
	lastJobPIDSet bool
	// toldOfJobsAtExit says the chunk *before* this one showed the person the
	// jobs that would be abandoned, so the shell will not hold its exit for
	// them again; tellingOfJobsAtExit is this chunk saying so, and becomes
	// the other at the next one.
	//
	// Two fields because what suppresses the warning is the thing immediately
	// before it and not anything that has ever happened. Measured through a
	// pseudo-terminal: ^Z then `exit` warns and a second `exit` leaves; ^Z
	// then `jobs` then `exit` leaves, because the listing is the shell showing
	// the same thing on purpose; and ^Z, `jobs`, any other command, `exit`
	// warns again. One sticky flag gets the first three right and the fourth
	// wrong.
	toldOfJobsAtExit    bool
	tellingOfJobsAtExit bool
	// toldOfJobsWithNoPrompt is the same fact where there is no prompt,
	// which does not wear off from one chunk to the next — see
	// Runner.tellOfJobsLeftBehind.
	toldOfJobsWithNoPrompt bool
	// exitWaived says the last named command this shell ran was a held
	// `exit` (or a `jobs` listing), in the dialect where only that waives the
	// next one — see Semantics.HeldExitWaivedForTheNextCommandOnly.
	exitWaived bool
	// oldpwdSettled says the inherited OLDPWD has already been read and
	// judged, which happens once however many chunks a session runs.
	//
	// A flag rather than the presence of the name, because two of the three
	// answers leave nothing behind to look at: a value that is kept stays in
	// the environment where it arrived, and re-deciding per chunk would stat
	// it again on every line a person types. See settleInheritedOldpwd.
	oldpwdSettled bool

	// leftDirectory is the directory the last successful `cd` left, which one
	// dialect's `cd -` reads instead of OLDPWD. See
	// Semantics.CdDashFollowsTheShellsOwnRecord.
	leftDirectory string
	// bg is set on the runner *inside* a background job, so the process it
	// starts can be recorded against the job.
	bg *Job
	// inJob is the background job whose processes this shell is starting,
	// which is a wider set of shells than bg is set on: every element of a
	// backgrounded pipeline is part of the job, and only the last of them
	// names it. Keeping the two apart is what lets `$!` stay one pid while
	// `kill %1` reaches the whole pipeline — see Job.took, and the comment
	// beside `sub.bg = nil` in pipeline.go for why only one element may
	// settle the number.
	inJob *Job
	// jobElem is which element of inJob's listed pipeline this shell is
	// running, counted from one, or zero. See jobelements.go.
	jobElem int
	// pendingPipeJob is the job a pipeline's forked elements make, waiting
	// for its last element's command to take a slot it can be listed under.
	// See Runner.pipelineJob.
	pendingPipeJob *Job
	// part is this shell's share of the job's start: `&` does not return
	// until every element of a backgrounded pipeline has one. Nil where this
	// shell is not one of several — see Job.expectPart.
	part *jobPart
	// scopes is the stack `local` unwinds. Shell scoping is dynamic, so
	// there is one set of variables and this records what to put back.
	scopes []*scope
	// spares is the closed scopes' record tables, kept for the next scope to
	// write into. Never shared with a clone — see scopespares.go.
	spares scopeSpares
	// memberNamesInUse is whether this shell has ever held a name with a
	// member separator in it, or a compound variable to hold one. It gates
	// the namespace half of a shadow, which is dead weight in the four
	// dialects with no spelling that could set it. See compoundlocal.go.
	memberNamesInUse bool
	// redirErr records that a redirection failed to open. The command must
	// not run: a redirect that could not be applied would otherwise send its
	// output to the terminal, which is the loudest possible wrong answer.
	redirErr bool
	// redirFailureStatusOfItsOwn is the number this command's failed
	// redirection carries when the failure came with one of its own. Zero
	// where it did not, which is every redirection failure but the one: a
	// here-document body holding a substitution that would not parse, in a
	// dialect that took the refusal's stop back and left the refusal's
	// status behind.
	//
	// One writer, Runner.giveUpTheCommand, and one reader, the branch below
	// where a failed redirection on a **special builtin** ends the shell —
	// which puts a stop back that the axis had just taken away, and would
	// otherwise write the generic fatal number over the refusal's. ksh93 is
	// the column: `: <<END` with such a body ends it at **3** where the same
	// builtin's unopenable file ends it at 1 and where the same body's
	// failed *expansion* ends it at 1. See heredocbodyparsefailure.go.
	//
	// Cleared with redirErr, in applyRedirs, so it is only ever read by the
	// command it belongs to.
	redirFailureStatusOfItsOwn int

	// badDupTarget records that the redirection which failed was `<&word` or
	// `>&word` naming something that is not a descriptor, or a process
	// substitution target the dialect refuses, rather than an open that did
	// not work. One dialect ends the shell over the first two and not the
	// third, and only on a command that runs in the shell, so the distinction
	// has to reach the place that knows which command it was. See
	// Runner.endsTheShellOverABadTarget.
	badDupTarget bool
	// pipeMultio is the pipe end this command is a pipeline element on, for
	// the dialect that joins a redirection to a stream rather than replacing
	// it. Taken by the first redirection list the element runs and cleared
	// there, so only the element's own list joins. See
	// interp/pipemultio.go.
	pipeMultio pipeAsAMultioTarget

	// pipeMultioOwn is the same ends once the dispatcher has decided which
	// command they belong to. See Runner.ownPipeMultio.
	pipeMultioOwn pipeAsAMultioTarget

	// writeFailed records a builtin's output write that failed — into a
	// descriptor closed with `>&-`, most plainly. The write already
	// happened and went nowhere, so there is nothing to retry; the question
	// left is whether the command is said to have worked, and that is the
	// dispatcher's to fold in once the builtin returns. Cleared before each
	// builtin runs, so a failure is only ever read by the builtin it
	// belongs to.
	writeFailed error
	// writePipeCopies counts the SIGPIPEs the running builtin's failed writes
	// may have had the kernel raise: every failed write's, where writeFailed
	// keeps one error. See Runner.writeFailedAfter.
	writePipeCopies int

	// writeStream is the pieces the running builtin's held output was
	// handed and how much of them went out, set as the hold ends. See
	// Semantics.BuiltinOutputGoesThroughAStdioBuffer, which reads it.
	writeStream streamPieces

	// forkedBodyIsOneSimpleCommand is set on a pipeline element's or a
	// background job's copy when the body it runs is one simple command. See
	// Semantics.ForkedSimpleCommandSkipsItsExitTrap.
	forkedBodyIsOneSimpleCommand bool
	// jobBodyIsAnAndOrList is set on a background job's copy when its body
	// is a bare and-or list. See Semantics.BackgroundAndOrListSkipsItsExitTrap.
	jobBodyIsAnAndOrList bool
	// printfOut is the writer of the `printf` pass that is running, or nil
	// when none is. It is here because two things outside that loop need to
	// reach it: a diagnostic written while a conversion is being formatted
	// waits for that conversion to resolve, so that a dialect writing
	// through keeps its output ahead of the message and a refusal can still
	// take the pass back; and the star reader is what takes it back (#2664).
	printfOut *printfWriter
	// arithValueSurvivesTheDivision turns on the reading in which a division
	// by zero leaves a value behind and the evaluation carries on with it.
	//
	// A mode rather than a plain dialect answer because the value can only be
	// *seen* in one place. Every other site an expression is written in
	// abandons the command over the failure — `echo $(( 1/0 ))`, `x=$((1/0))`
	// and `${a[1/0]}` all end the line in ksh93 as they do everywhere else —
	// so a rule applied there would change nothing observable and would risk
	// letting a failure through. A `printf` operand is the exception: the
	// complaint goes out, the conversion still runs, and the number it writes
	// is the one the evaluator was holding. See
	// Semantics.ArithDivisionByZeroYieldsAValue for the rows.
	arithValueSurvivesTheDivision bool

	// arithDivisionFailure is the first such failure held while that mode is
	// on, for the caller to raise once the expression has been read to the
	// end. Nil when none has happened.
	arithDivisionFailure error

	// printfConversionName is the conversion character being formatted, or
	// `.` where what is being read is a `*` operand. One column's `printf`
	// names it in a second complaint line about an operand its arithmetic
	// could not read — see Diagnostics.PrintfArithArgumentType — and the
	// number reader is several calls below the place that knows which
	// conversion asked.
	printfConversionName string
	// printfLostStars is how many `*` the prefix just scanned wrote that a
	// later run in the same field replaced. Their operands are still taken;
	// see printfLostStars, and printfSpecPrefix for why the count travels
	// here rather than out of the scan.
	printfLostStars printfLostStars
	// printfLongModifier says the conversion just scanned carried an `l`
	// among its length modifiers, which one column reads as "count this
	// field in characters" — see Semantics.PrintfLongModifierCountsCharacters.
	// Carried here for the reason printfLostStars is.
	printfLongModifier bool
	// locatedDespiteTheShellAlone lets one complaint from a builtin in
	// Diagnostics.BuiltinNamesTheShellAlone carry the ordinary location. Set
	// for the length of that complaint and no longer.
	locatedDespiteTheShellAlone bool
	// printfFormatRest is the format from the `%` of the conversion being
	// formatted to its end, as written, for the one refusal that is raised
	// past the point the scan knew the position: a `%q` the dialect does not
	// have. See Diagnostics.PrintfBadVerbNamesTheRestOfTheFormat.
	printfFormatRest string
	// printfOutputBase is the output base the conversion just scanned wrote
	// after a second `.` — its digits, `*` for an operand, or empty for none.
	// Carried here for the reason printfLostStars is. See
	// Semantics.PrintfOutputBase.
	printfOutputBase string
	// line is where execution currently is, for diagnostics that name it.
	// Real shells report the line of the command that failed, so this is
	// updated per statement rather than per token.
	line int
	// prevLine is where the line stood before the command now running set
	// it: the line of the last command that actually ran, and 0 before
	// anything has.
	//
	// One construct reads it rather than its own line — a `case` subject
	// there is expanded before the line advances, so `$LINENO` in it is the
	// line of the command in front of the `case` and so is the location of
	// any complaint the subject makes. See
	// Semantics.CaseSubjectKeepsThePreviousLine.
	prevLine int
	// enteredLine is the line of the last statement this shell *entered*, as
	// against the line of the command now running. The two are the same for
	// every ordinary command and part where a construct is entered without
	// being a statement of its own: a grouping's head — `(` or `{` — does not
	// advance it, and neither does a coprocess statement, which is refused
	// before it is entered at all. A compound's *keyword* head does, and so
	// does everything inside a brace group, which is at this level.
	//
	// A subshell's body advances the clone's copy and is thrown away with it,
	// which is what makes `( … )` look like a grouping that never ran: the
	// field is a plain int on a Runner a subshell copies, so that falls out
	// rather than being written.
	//
	// Zero means nothing has been entered yet, which reads as the first line
	// of the input — see Runner.lastStatementLine. One diagnostic names it:
	// see Diagnostics.CoprocessAlreadyRunningNamesTheLastStatementEntered.
	enteredLine int
	// reachedLine is the line of the last command this shell ran, as the one
	// dialect that names it after a failure to read on counts it: what a
	// loop ran inside it does not count once the loop is done, and a call
	// counts as its own line. See
	// Diagnostics.ParseFailureIsLocatedWhereTheProgramGotTo and
	// Runner.LineReached.
	reachedLine int
	// jobEnded is poked, from the goroutine a background job ended on, so
	// that a shell **blocked** on something else can notice.
	//
	// It carries nothing and renders nothing, exactly as Runner.JobEnded
	// does and for the same reason: the job table is the shell goroutine's,
	// so the far end says only *look again*. It is the inward-facing half of
	// that pair — JobEnded wakes a front end that is idle with a descriptor
	// in its hand, and this wakes the shell itself while it is waiting for a
	// foreground command or for a `wait`. See Runner.jobNoticeWake (#4531).
	//
	// Buffered at one and poked without blocking: a second job ending before
	// the first note is taken is the same news, and the reader asks the job
	// table rather than reading anything out of the channel.
	//
	// A channel value, so Runner.clone shares it rather than copying a
	// pointer to it — a subshell's jobs are its own, but a note it sends
	// reaches the shell that is waiting.
	jobEnded chan struct{}
	// jobEndedHook is JobEnded as the jobs carry it, so that a hook the front
	// end wires after a job started still reaches that job. See
	// jobEndedHook.
	jobEndedHook *jobEndedHook
	// lastStmtLine is the line of the last statement this shell started,
	// background jobs included — see where it is written for why that is not
	// Runner.line. Read only by the two sentences about abandoned jobs.
	lastStmtLine int
	// heldExitSkipsTheExitTrap says the shell is leaving behind an `exit`
	// that wrote the jobs-at-exit sentence on a route where that ends the
	// shell without its EXIT trap. See Diagnostics.JobsAtExitOnACommandString.
	heldExitSkipsTheExitTrap bool
	// leavingExitTold says the `exit` the shell is leaving by is the one
	// that wrote the jobs-at-exit sentence, rather than one before it that
	// was held. Where the hangup warning is located turns on it — see
	// Runner.jobsHungUpName (#6078).
	leavingExitTold bool
	// exitLocation is where the `exit` the shell is leaving by is located
	// for the hangup warning, taken when it ran. See Runner.outermostLocation.
	exitLocation string
	// caseSubjectPrev is that line while a `case` subject is being expanded,
	// and zero everywhere else. Runner.lineNow is where it is taken up; it
	// is held here rather than written into line so that a subject reading
	// nothing about the line never raises the axis at all.
	caseSubjectPrev int
	// rangeRefused says the offset of the substring range being evaluated
	// was refused, so its length is not evaluated at all. One complaint per
	// range is unanimous — `${x:&&:&&}` is one line in bash 5.3 and one in
	// ksh93u+ — and we wrote the offset's and then the length's (#2818).
	rangeRefused bool
	// viewIsAlreadyFolded says the scalar view of an array is being written
	// from an element this name's attributes have already folded, so the
	// store does not fold it a second time. Set by storeArray around that
	// one call; see setVarAs.
	viewIsAlreadyFolded bool
	// setOptionStatus is what the last refused `set -o` name reports, which
	// is one of the four dialects' answers rather than a constant.
	setOptionStatus int
	// setRefusalOwed records that `set` has reported at least one bad option
	// and still owes the fatality that follows them, and setUsageOwed that
	// one of those refusals wanted a usage block under it.
	//
	// They exist because one dialect reports **every** bad option word before
	// either — see Semantics.SetReportsEveryBadOption — so the report and
	// what comes after it are no longer one step.
	//
	// Two flags and not one, because the usage block is not owed by every
	// refusal: a bad *letter* draws one where the dialect prints one at all,
	// and a bad `-o` name draws one only where SetInvalidOptionNameUsage
	// says so. Printing it because *something* was refused would give a
	// dialect that prints none under a name one anyway, which is a wrong
	// answer that the one shell answering this axis happens to hide.
	//
	// Nothing else may read either: both are set and consumed inside one
	// call of the builtin.
	setRefusalOwed bool
	// setListedAfterARefusal says a `set -o` listing was written after the
	// refusal above. See Semantics.SetListingAfterARefusalLeavesZero.
	setListedAfterARefusal bool

	// setSortsOperands is `set -s` in the dialect whose letter sorts: the
	// letter is read before the operands are, so what it asks for has to
	// wait for them. Set and consumed inside one call of the builtin; see
	// Semantics.SetSLetterSortsTheOperands.
	setSortsOperands bool

	// pendingOptionListing is the `set -o` listing a deferred parse still
	// owes, and which form it is in. One dialect writes one listing after
	// the whole option parse rather than at each `-o`, so the form has to
	// survive the words between; see Semantics.SetListsOptionsOnceAtTheEnd.
	//
	// Cleared at the top of every `set`, and read only by the one function
	// that wraps the parse: it is a value passed between two halves of one
	// call rather than shell state, and nothing outside that call may see
	// it.
	pendingOptionListing pendingListingForm
	setUsageOwed         bool
	// setUsageOwedBlock is which block that debt is for, recorded at the
	// refusal because the spelling that chooses it — a letter, an `-o` name,
	// a `--name` — is known there and nowhere later.
	setUsageOwedBlock string

	// setLettersWelded records that the letters being read are the ones that
	// were welded behind an `-o` in the same word, which the pass that
	// validates every letter before applying any cannot see. See
	// setWeldedLetters and Semantics.SetValidatesOptionLettersFirst.
	setLettersWelded bool
	// setRefusalSpelling is which of `set`'s two refusals owes the fatality
	// above — the long `-o` name or the option letter — because the two have
	// their own status and their own axis and one dialect answers them
	// differently. Recorded at the *first* refusal; see setRefusalStatus.
	setRefusalSpelling setRefusalSpelling
	// atInvocation marks a `set` option applied by the front end from the
	// words the shell was started with, rather than by the builtin from a
	// line of script. The panel words the two refusals differently — nobody
	// names `set` at an invocation, and the two shells that print a usage
	// block print the *shell's* there and the builtin's here — so the same
	// refusal has to know which it is. Set for the length of one call in
	// SetOptionLetters and SetNamedOption, which are the front end's only
	// way in.
	atInvocation bool
	// longSetOptionSpelling marks an option word written as `--name` rather
	// than as a letter or as an `-o` name. It changes nothing about which
	// option is moved and everything about the usage block under a refusal:
	// the one shell with this spelling prints a *different* usage for it,
	// the one naming its long options, so the block cannot be chosen from
	// the route alone. Set for the length of one call in SetLongOption and
	// around the builtin's own reading of the word.
	longSetOptionSpelling bool
	// fromEnvironment is the third of those: an option name that arrived in
	// the environment rather than in an argument vector or a script. It is
	// the plainest refusal of the three — the location and the sentence, with
	// nothing standing where `set` would and no usage block — and it is set
	// for the length of one call in ApplyInheritedShellOptions.
	fromEnvironment bool
	// outsideSetBuiltin marks an option request that did not come from
	// `set`: a dialect's own option builtin, or the environment's list. It
	// is what keeps a refusal from ending the script in the dialects where a
	// refused `set` option ends one — the fatality is the special builtin's
	// and not the option's. Set for the length of one call in
	// ApplyNamedOption; see endOnSetRefusal for the measurement.
	outsideSetBuiltin bool
	// throughCommandWord marks the builtin `command` is running right now,
	// whose specialness that word takes away. POSIX names this as the whole
	// reason `command` exists — a special builtin's failure is survivable in
	// front of it — and Runner.takeSpecialBuiltinFailure is the one place it
	// is read.
	//
	// Cleared by Runner.stmt, so it covers the builtin `command` named and
	// nothing that builtin goes on to run. See takeSpecialBuiltinFailure for
	// the measurement that draws the line there.
	throughCommandWord bool
	// frozenOperandOutlivesTheWord marks the fatal error unwinding as a
	// declaration's **value** refused by a freeze, raised by the builtin
	// `command` named while it was storing — the one refusal of a
	// declaration that is the assignment's rather than the builtin's, so the
	// word may not reach it. See
	// Semantics.FrozenOperandRefusalOutlivesTheCommandWord.
	//
	// Set at the refusal only while throughCommandWord is, so nothing but
	// the builtin's own store can raise it; read by takeSpecialBuiltinFailure
	// and let go in runWithoutFunctions at the first `command` that did not
	// name the one inside it directly. It cannot outlive the error it marks.
	frozenOperandOutlivesTheWord bool
	// writeGiveUpOutlivesTheWord marks the fatal error unwinding as a failed
	// write the shell gave up over once the builtin `command` named had
	// returned, which the word does not reach: `command set > f` past
	// `ulimit -f` ends ksh93 as `set > f` does. Set and let go exactly where
	// frozenOperandOutlivesTheWord is. See
	// Semantics.UnlistedBuiltinWriteFailureIsAFatalError.
	writeGiveUpOutlivesTheWord bool
	// defaultPathSearch is `command -p`: the lookup walks the standard
	// utility path rather than this shell's PATH, so a script that cannot
	// trust PATH can still reach a standard utility. Set around the lookup
	// and the exec alone — never around a builtin `command` ran, because the
	// script that builtin runs is the caller's. See interp/defaultpath.go.
	defaultPathSearch bool
	// allexport marks every assignment for the environment: `set -a`.
	allexport bool
	// extraOptions are the `set -o` names this dialect has beyond the ones
	// every shell has. Declared through AddSetOptions; see setoptions.go.
	extraOptions map[string]bool
	// negatedOptions are the names this dialect lists as the *opposite* of a
	// state the substrate holds — `clobber` for `noclobber` — mapped to the
	// substrate name. Declared through AddNegatedSetOptions.
	negatedOptions map[string]string
	// immovableOptions are the names this dialect lists and `set` will not
	// take, whatever the substrate could do with them. Declared through
	// AddImmovableSetOptions.
	immovableOptions map[string]bool
	// inertOptions are the names this dialect lists and takes in both
	// directions without the state ever moving. Declared through
	// AddInertSetOptions; `privileged` in ksh93 is the one. Not the same as
	// immovableOptions, which refuse the request out loud.
	inertOptions map[string]bool
	// saveRoster is the `set -o` listing resolved, cached for the option
	// save a `function`-word call takes. Dropped by every declaration above;
	// see localsetoptions.go.
	saveRoster *optionSaveRoster
	// defaultOnOptions are the `set -o` rows this shell's compiled default
	// has on, which is what `set --default` puts back and is not the same
	// thing as the state the shell starts in. Declared through
	// AddDefaultOnSetOptions; ksh93's four movers are the panel's only ones.
	defaultOnOptions map[string]bool

	// recordedOptions are the `set -o` names a script has moved that this
	// shell remembers and does not act on — see recordedOption in
	// setoptions.go. Absent means the name is still at the state the table
	// says a shell that has moved nothing is in, which is why this holds
	// what was asked for rather than a bit per name.
	recordedOptions map[string]bool
	// promptUser answers the login name the `%n` prompt escape reports,
	// brought in by whoever is allowed to ask the system for it. Nil in a
	// runner nobody told, where the escape is refused rather than guessed
	// at; a function that answers empty is a runner that was told and has
	// no answer, which is refused the same way.
	//
	// A function rather than a string because the asking is what costs.
	// Measured on darwin, `user.Current` is 0.83-1.10 ms — Directory
	// Services, with or without cgo — and it was paid by every `sh -c`
	// and every subshell to fill an escape that only a prompt can draw
	// (#1403). The rule it exists for is untouched: this package still
	// does not go asking, it calls back what the binary handed it, and it
	// does so when the prompt asks rather than when the shell starts.
	// Installed through SetPromptUser or SetPromptUserFunc; see extend.go.
	promptUser func() string
	// promptHost answers the machine's name the `%m` and `%M` prompt
	// escapes report, carried in the same way and for the same reason: a
	// Runner embedded in another program does not go asking the operating
	// system what host it is on. Nil in a runner nobody told, where both
	// escapes are refused rather than guessed at. Installed through
	// SetPromptHost or SetPromptHostFunc.
	promptHost func() string
	// promptHostParam is the parameter those same two escapes read instead,
	// where the dialect says the machine's name is a variable a script can
	// assign. Empty in a dialect that has no such parameter, which is bash:
	// measured, `\h` draws the system's name however `$HOSTNAME` is set.
	//
	// It wins over promptHost outright rather than serving as a fallback for
	// it. zsh's `$HOST` is assignable and `%m` follows the assignment on the
	// same line, so an answer kept from the first draw would be the one thing
	// this must not do. Installed through SetPromptHostParameter.
	promptHostParam string
	// promptStyle is the prompt-escape table this shell's dialect supplies —
	// the same table the prompt drawer reads, which is the whole of #1090.
	// The zero value has no escape character and so no escape language, which
	// is what a runner nobody told gets. Installed through SetPromptStyle;
	// see interp/prompt.go.
	promptStyle PromptStyle
	// promptVisual is what the renderings this shell has already done left
	// the terminal set to, so that a restoring code writes back a color an
	// *earlier* rendering chose. The shell's, not one walk's — see
	// promptVisualState in interp/prompt.go for the measurement.
	promptVisual promptVisualState
	// flagArgEscapes decodes the argument of an expansion flag the way the
	// `(p)` flag in front of it asks for — `${(pj:\n:)a}` joining on a real
	// newline rather than on a backslash and an `n`.
	//
	// A function the dialect supplies rather than a table here, because the
	// escape set is measured per shell and this package holds nobody's: the
	// same shell's `echo` and `print` disagree on `\c` and on whether octal
	// needs a leading zero, so "the escapes" is not one answer. Nil in a
	// runner nobody told, where `(p)` is refused by name rather than read as
	// a no-op — a `(p)` that quietly did nothing would join on the two
	// characters and answer at status 0. Installed through
	// SetFlagArgumentEscapes; see interp/expandflags.go.
	flagArgEscapes func(r *Runner, text string) string
	// expansionEscapes reads the escapes in a *value* the way the `(g)`
	// expansion flag asks for, with the flag's option letters saying which
	// parts of the set are live — `${(g::)v}` reading them one way and
	// `${(g:oe:)v}` another.
	//
	// A function the dialect supplies for the reason flagArgEscapes is one,
	// and the same one: the set is a measurement about a shell and this
	// package holds nobody's. Nil in a runner nobody told, where `(g)` is
	// refused by name rather than read as a no-op — the flag's commonest
	// argument is the empty one, and a value with no escape in it comes back
	// unchanged either way, so a no-op would pass the first thing anyone
	// tried and answer the rest at status 0. Installed through
	// SetExpansionEscapes; see interp/escapeflag.go.
	expansionEscapes func(r *Runner, text, opts string) string
	// parameterTypeWord words what a name *is* — `${(t)v}`'s answer — the
	// way this shell says it. A function the dialect supplies for the reason
	// flagArgEscapes is one: the vocabulary is a shell's and this package
	// holds nobody's, so a runner nobody told refuses the letter by name
	// rather than inventing a word for it. See SetParameterTypeWord.
	parameterTypeWord func(ParameterAttributes) string
	// reevalDepth bounds the `(e)` expansion flag's re-reading, because a
	// value that names itself would otherwise recur forever: `v='${(e)v}'`
	// re-reads text that asks for the same expansion again. It is the same
	// bound arithValueOf keeps for `x=x`, and for the same reason — a stack
	// overflow is not a diagnostic anyone can act on, and in a library it
	// takes the embedder down with it. See interp/reevalflag.go.
	reevalDepth int
	// beforeDebugTrap runs just before a DEBUG action does, for a dialect
	// that writes a parameter naming the command it fired for. Installed
	// through SetBeforeDebugTrap; see extend.go.
	beforeDebugTrap func(*Runner)

	// dollarZeroSwitch is a dialect's run-time override of
	// Semantics.DollarZeroNames — the reading a script has moved the shell
	// to. Installed through SetDollarZeroScopeSwitch; see extend.go.
	dollarZeroSwitch func(r *Runner) (DollarZeroScope, bool)

	// optionNamespace is the wider set of names `[[ -o name ]]` reads, for a
	// dialect that has one. Nil in a shell whose option names are its
	// `set -o` names and nothing more, which is where `[[ -o ]]` falls back
	// to those. Installed through SetOptionNamespace; see extend.go.
	//
	// Each of the three is handed the *running* runner, exactly as a builtin
	// is, and for the same reason: a subshell is a cloned runner and these
	// fields are copied into it, so one that closed over the runner it was
	// installed on would go on reading and writing that one from inside every
	// subshell. Measured before it did (#1855): `( setopt autocd; ... )` read
	// the parent's options through `[[ -o ]]`, and a `set -o` inside a
	// subshell moved the *parent's* option and left the subshell's alone.
	optionNamespace func(r *Runner, name string) (on, known bool)
	// optionListing and optionMover are the same namespace reached by
	// `set -o`: the rows a listing writes, and what moving one name does.
	// Nil in a shell whose `set -o` names are the substrate's own, which is
	// three of the four presets. Installed together through SetOptionTable;
	// see extend.go.
	optionListing func(r *Runner) []ListedOption
	optionMover   func(r *Runner, name string, on bool) OptionMove
	// shellOptionMover and shellOptionListing are a *second* option
	// namespace, the one a dialect keeps beside `set -o` rather than inside
	// it: bash's `shopt` names, which overlap `set -o`'s in nothing. Nil in
	// the four shells that have no such table, where the invocation letter
	// that reaches it is not named either. Installed together through
	// SetShellOptionNamespace; see extend.go.
	//
	// Here rather than only in the builtin because an *invocation* reaches
	// this namespace before any builtin can: `bash -O checkhash -c …` moves
	// one of these names from the command line, and the front end has no
	// dialect to ask. Handed the running runner for the reason the three
	// fields above are (#1855).
	shellOptionMover   func(r *Runner, name string, on bool) int
	shellOptionListing func(r *Runner, reissuable bool)
	// shellOptionReader answers one name out of that second namespace. The
	// front end needs it and `[[ -o ]]` must not have it: measured on bash
	// 5.3.15, `[[ -o interactive_comments ]]` is **1** where
	// `shopt -q interactive_comments` is 0, so the two namespaces are not one
	// table read twice. Installed beside the two above; see extend.go.
	shellOptionReader func(r *Runner, name string) (on, known bool)
	// execFailureIsSurvivable makes an `exec` that could not happen an
	// ordinary failed command rather than the end of the script. Off with
	// nothing said; one dialect names it, as `shopt -s execfail`. See
	// ExecFailureLeavesTheShellRunning in sessionswitches.go.
	execFailureIsSurvivable bool
	// cdOperandCanNameAVariable lets a `cd` operand that named no directory
	// be looked up as a variable holding one. Off with nothing said; one
	// dialect names it, as `shopt -s cdable_vars`. See
	// BareCdOperandCanNameAVariable in sessionswitches.go.
	cdOperandCanNameAVariable bool
	// cdResolvesSymlinks makes a `cd` that named neither `-L` nor `-P`
	// physical, and a bare `pwd` print the resolved directory. Off with
	// nothing said; one dialect names it, as `setopt chaselinks`. See
	// CdResolvesSymlinks in sessionswitches.go.
	cdResolvesSymlinks bool
	// cdResolvesDotDot makes a `cd` whose destination holds a `..`
	// component physical, leaving one without any alone. Off with nothing
	// said; one dialect names it, as `setopt chasedots`. See
	// CdResolvesDotDot in sessionswitches.go.
	cdResolvesDotDot bool
	// badPatternGlobIsTheWordItself stores the *deviation*: a field whose
	// pattern this dialect will not compile is handed back unchanged rather
	// than refused, and only when generating filenames. Refusing is what a
	// Runner does with nothing said, so the zero value is the shell this has
	// always been. One dialect names the switch, as `unsetopt badpattern`.
	// See RefusesABadPatternWhenGlobbing in sessionswitches.go.
	badPatternGlobIsTheWordItself bool
	// hangUpJobsAtExit sends SIGHUP to the jobs this shell still has when it
	// ends. Off with nothing said; one dialect names it, as
	// `shopt -s huponexit`. See SendsHangupToJobsAtExit in
	// sessionswitches.go.
	hangUpJobsAtExit bool
	// warnsGlobalCreatedInAFunction writes a sentence when an assignment
	// inside a function creates a parameter nothing else had. Off with
	// nothing said; one dialect names it, as `setopt warncreateglobal`. See
	// WarnsAboutAGlobalCreatedInAFunction in sessionswitches.go.
	warnsGlobalCreatedInAFunction bool
	// warnsEnclosingScopeSet writes a sentence when an assignment inside a
	// function reaches a parameter that belongs to a scope outside it. Off
	// with nothing said; one dialect names it, as `setopt warnnestedvar`.
	// See WarnsAboutAnEnclosingScopeSet in sessionswitches.go.
	warnsEnclosingScopeSet bool
	// writingADeclarationsOperand marks the one route a declaration utility's
	// `name=( … )` operand takes into the assignment machinery, which is the
	// only thing that can tell it from the bare spelling: the array store is
	// shared and carries no assignForm of its own. Read by the scope
	// warnings, which a declaration is exempt from — see
	// interp/scopewarnings.go.
	writingADeclarationsOperand bool
	// globSortsNumerically reads a run of digits in a match's name as the
	// number it spells when the matches of a pathname expansion are put in
	// order. Off with nothing said; one dialect names it, as
	// `setopt numericglobsort`. See SortsGlobMatchesNumerically in
	// sessionswitches.go.
	globSortsNumerically bool
	// tracesEachSourcedFile writes one trace line as the shell enters a file
	// it is sourcing. Off with nothing said; one dialect names it, as
	// `setopt sourcetrace`. See TracesEachSourcedFile in sessionswitches.go.
	tracesEachSourcedFile bool
	// evalTextKeepsTheCallersLocation stores the *deviation*: text handed to
	// `eval` is not a place of its own, so the line and the name the shell
	// reports through it stay the caller's. Having a location of its own is
	// what a Runner does with nothing said, so the zero value is the shell
	// this has always been. One dialect names the switch, as `unsetopt
	// evallineno`. See EvalTextHasALocationOfItsOwn in sessionswitches.go.
	evalTextKeepsTheCallersLocation bool
	// optionLetterNames are the `set` option letters this dialect spells its
	// own way, mapped to the names in its namespace. Nil where every letter
	// the shell has is one the panel shares. Installed through
	// SetOptionLetterNames; see extend.go.
	optionLetterNames map[rune]string
	// refusedOptionLetters are the letters this shell has no meaning for,
	// however the shared table would read them. Empty in every dialect but
	// the one whose letter set can be re-pointed while it runs. Installed
	// through SetRefusedOptionLetters; see extend.go.
	refusedOptionLetters string
	// aroundFunctionCalls is what a dialect saves and restores around every
	// function call, whatever that call turns out to do. Each entry is
	// handed the running runner as the body is entered and hands back the
	// restore, which the call's scope runs as it unwinds; a nil restore asks
	// for nothing.
	//
	// The moment is the point, and it is one AtFunctionReturn cannot give:
	// the shell whose options are function-scoped saves its whole option
	// table when the body *starts*, so an option moved before the line that
	// asks for the scoping is restored too — measured. A save that waited
	// for that line would put back the wrong table.
	//
	// The runner is a parameter rather than something the closure caught,
	// because a subshell is a clone: a save that wrote through a captured
	// pointer would snapshot and restore the shell it was registered in
	// rather than the one running the call.
	aroundFunctionCalls []func(*Runner) func()
	// atFunctionDefinition is what a dialect wants told whenever a function
	// is defined, whatever route the definition took. Installed through
	// AtFunctionDefinition; see extend.go, and dialect/zsh's sticky
	// emulation for the one reader there is.
	atFunctionDefinition []func(*Runner, string)
	// readerStoodAt is the line the reader had reached when it handed over the
	// chunk now running: the line after the one the chunk ended on when a
	// newline ended it, and that line itself at the end of the input. Zero
	// where no chunk set it. Read by the one diagnostic one dialect places
	// there — see Diagnostics.BadSubstitutionIsLocatedAtTheReader.
	readerStoodAt int
	// lineBase is how far into the script the input being run starts.
	//
	// A command substitution's body is parsed on its own, so its positions
	// count from one — the body is what was parsed, and a parser that
	// claimed otherwise would be lying about the string it was handed. The
	// script the body was *written* in did not start there, and every shell
	// in the panel reports a command inside `$( … )` at its line in the
	// file. So the offset is carried by whatever is running the body, which
	// is the thing that knows where it came from.
	lineBase int
	// lineOrigin is what the route calls its *first* line, less one: nought
	// where the first line is line 1, and -1 where it is line 0.
	//
	// Separate from lineBase and applied on top of it, because the two are
	// different facts about the same number. lineBase is how far into a
	// script the text being run starts, and borrowed text resets it — an
	// `eval`'s program is line 1 of itself. This is the whole route's
	// numbering and nothing inside the route resets it, which is what the
	// measurement says: BusyBox ash under `-c` writes `line 0` for its first
	// line *and* `eval: line 0:` for the first line of an `eval`'s text, so
	// the offset survives into the borrowed text that reset the other one.
	//
	// See Diagnostics.CommandStringLinesFromZero, which is where the value
	// comes from and which carries the panel's table.
	lineOrigin int
	// dotStoppedAt is the line a `.` file's last command ran on, and the
	// line of the `.` itself, kept from the moment the `.` returns until the
	// next command starts. BusyBox ash counts an EXIT trap as having fired
	// where the script stopped, and when the last thing the script ran was a
	// `.`, that is inside the file: `trap "cd /nxT" EXIT; . ./b.inc`, with a
	// three-line b.inc, is `cd: line 3:` by `-c` and from a script file,
	// where this said the `.`'s own line (#6715). See Runner.firedAt.
	dotStoppedAt dotStop
	// killed is the command being run, for the notice that a signal ended
	// it — the only message that has to render a command rather than name
	// one. Innermost wins, which is what the shell prints: a command inside
	// a function is reported as itself and not as the call.
	killed syntax.Command
	// parensFork is the `( … )` this runner is the copy of, and parensTail
	// the command its list ends on — the one a fork would have exec'd. Set
	// only on a parentheses' own copy, and cleared in every copy made from
	// it, since a pipeline element or a substitution inside is not the
	// parentheses. See Runner.recordKilled.
	parensFork *syntax.Subshell
	parensTail syntax.Command
	// signals is the signal-trap machinery, behind a pointer because clone
	// copies a Runner by value and a mutex cannot be copied — the race
	// detector says so, and it is right: handlers belong to the process, not
	// to one runner among several sharing it.
	signals *signalState
	// statusBefore is `$?` as it was before the current statement, which one
	// dialect shows to a signal handler instead of the current one.
	statusBefore int
	// waitedForAChild says the pipeline now running has waited for a child
	// of this shell to end: an external command, a `( … )`, a substitution,
	// or an element of a pipeline of several. One dialect's handler for a
	// signal from another process sees the status that child left rather
	// than an earlier one. See Runner.answerArrivalsAsThePipelineEnds.
	waitedForAChild bool
	// statusWhenTheCommandBegan is `$?` as it stood when the command now
	// running was dispatched — per command rather than per statement, so
	// the second command of a `&&` list reads the first's. One dialect
	// shows it to an EXIT trap that runs because that command's error ended
	// the shell or the scope — see Semantics.ExitTrapAfterAGiveUpSeesEarlierStatus.
	statusWhenTheCommandBegan int
	// statusHeldPastASubstitution is `$?` as it stood before the first
	// command substitution of the command now running, kept from that
	// substitution until a command finishes. One dialect's `$?` reads it in
	// place of what the substitution left. See
	// Semantics.StatusSkipsTheCommandsOwnSubstitutions.
	statusHeldPastASubstitution    int
	statusHeldPastASubstitutionSet bool
	// statusPastASignalEnd is `$?` as it stood before a command
	// substitution that a trapped signal ended where it landed, kept from
	// that substitution until another one finishes or a command does. One
	// dialect's `$?` reads it in place of the killed status, which the
	// command itself still reports. See
	// Semantics.StatusSkipsASubstitutionItsSignalEnded.
	statusPastASignalEnd    int
	statusPastASignalEndSet bool
	// inExitTrap says the EXIT trap's body is running, and
	// exitTrapEntryStatus is the status the shell had when it began. A bare
	// `exit` in the body reports that rather than the body's own last
	// command, in every dialect but one — see
	// ExitInTrapReportsEarlierStatus.
	inExitTrap bool
	// runningExitTrap is the body of the EXIT trap while it runs, which the
	// slot no longer holds — see Semantics.ExitTrapListedWhileItRuns.
	runningExitTrap     *string
	exitTrapEntryStatus int
	// exitTrapDeath is the death the EXIT trap is running ahead of, set
	// aside while the body runs and put back once it is done, and
	// exitTrapEndedBySignal says a fatal signal ended the body in the
	// dialect where that ends the trap rather than the shell. See
	// Runner.setTheDeathAside.
	exitTrapDeath         setAsideDeath
	exitTrapEndedBySignal bool

	// redirectForBuiltin is the builtin whose redirections are being opened,
	// which is not the same as the builtin speaking: one dialect names where
	// a builtin's own complaint happened one way and everything else
	// another, and counts a redirection opened *for* a builtin as the
	// builtin's — while the dialect that writes the builtin's name into the
	// location does not name it for that message.
	redirectForBuiltin string
	// redirectWithNoWord says the redirections being opened belong to a
	// command with no command word — `>f`, `x=1 <f` — which nothing but the
	// shell itself can open, so a failure among them is the shell's own and
	// located as a builtin's would be. See Runner.builtinIsSpeaking.
	redirectWithNoWord bool

	// redirForCommandWord is the command word whose redirections are being
	// opened, builtin or not. A `{name}>f` whose store is refused names it —
	// `exec: `10': not a valid identifier`, `read: …`, `/bin/echo: …` — and
	// a compound command, which has no word, names nothing. Measured
	// 2026-09-17 on bash 5.3.20; see Runner.setFdVar.
	redirForCommandWord string

	// fdVarsForTheProgram is the hold a program's own `{name}` stores were
	// taken under, from the moment its redirections store a name until the
	// program's environment is built from it — see Runner.fdVarEnviron. Nil
	// everywhere else, and in every clone.
	fdVarsForTheProgram *fdVarsInTheCommand

	// fdVarSpeaker is the command word lent to a `{name}>` store's own
	// refusal while that store runs, since the store is reached from a
	// redirection rather than from inside a builtin and r.inBuiltin is empty
	// there. See Runner.setFdVar and Runner.refuseNamerefAim.
	fdVarSpeaker string

	// fdVarStores is what the `{name}` redirections of the simple command
	// being set up stored in this shell, for its prefix to be weighed
	// against. See interp/fdvarprefix.go.
	fdVarStores []fdVarStore

	// redirOwner says whose process the redirections being opened belong
	// to, which is where a real shell has already forked and so where a
	// here-document body's or a target's expansion happens somewhere the
	// shell cannot see. Owned by applyRedirs, which saves and restores it.
	// See heredocprocess.go and redirtarget.go.
	redirOwner redirOwner

	// canceledChunk records that the chunk that just finished stopped
	// because the caller canceled it, which releaseCancellation has already
	// put the shell back on its feet after. Read by Run, to keep the EXIT
	// trap out of a run that was asked to stop.
	canceledChunk bool

	// cancelWatch is what a caller's cancellation is watched for, set once
	// per chunk in RunPart and shared with every clone of this Runner. Nil
	// unless the caller supplied a cancelable context, which is what keeps
	// the per-command check to a comparison; see cancel.go.
	cancelWatch *cancelWatch

	// abandonLine is the input line the statement that gave up was on, so the
	// rest of that *line* is given up with it. Measured: `r=2; echo one` on
	// one line prints nothing, and `r=2` with `echo one` on the line after it
	// runs the echo.
	//
	// Written from Runner.giveUpLine and never from r.line, which is the line
	// of whatever failed rather than the line the shell is running: inside a
	// function body the two are different numbers and it is the caller's that
	// is given up (#3503).
	abandonLine int
	// abandonPassesBorrowedText says the give-up in hand is one that an
	// `eval` or a `.` does not stop at: it takes the caller's line with it.
	// Set by the two give-ups measured doing so, and cleared by every other.
	// See Runner.giveUpPastBorrowedText.
	abandonPassesBorrowedText bool

	// storingThroughExpansion is set while `${name=word}` or `${name:=word}`
	// stores its word, and storeRefusalGaveUp records that the give-up now
	// unwinding is a refusal that store met. See expansionstoregiveup.go.
	storingThroughExpansion, storeRefusalGaveUp bool

	// storeRefusalPending is a refusal met by such a store, waiting for the
	// give-up it costs: storeRefusalGaveUp takes it when the give-up is
	// raised, and every other give-up finds it clear.
	storeRefusalPending bool

	// storingTheLoopName is set while a `for` loop stores its name, and
	// loopNameRefused records that a non-fatal refusal met it. See
	// Runner.setLoopNameOrStop.
	storingTheLoopName, loopNameRefused bool

	// storingTheSelectName is set while a `select` loop stores the item a
	// reply chose. See Runner.storeTheSelectName.
	storingTheSelectName bool

	// selectStoreKeptTheStatus records that a `select` loop's refused store
	// ended the shell on the status the loop found, so the loop's own
	// boundary does not set the fatal one over it. See
	// Runner.leavingTheSelectLoop.
	selectStoreKeptTheStatus bool

	// storeGiveUpReader says what the reader of the text being run makes of
	// such a give-up ending a forked simple command. See
	// Runner.readerSettlesAStoreGiveUp.
	storeGiveUpReader storeGiveUpReader

	// inputLine is the last line of the top-level statement being run — the
	// line a give-up anywhere inside it takes with it. Set by the two
	// statement loops that read a shell's input, RunPart and the borrowed
	// text in interp/source.go; zero when neither is on the stack.
	//
	// A function body is deliberately *not* one of those loops, which is the
	// whole point of the field: it runs in this runner with no loop of its
	// own, so a give-up inside it has to reach the caller's line to find out
	// how much to give up. See Runner.giveUpLine for the rows.
	inputLine int

	// readersLine is where this dialect's *reader* stands, which is a
	// different number from the line of the command being run and is read by
	// exactly one diagnostic — see Diagnostics.SelectNameIsLocatedAtTheReader
	// for the shapes it was measured on.
	//
	// Zero means nothing has moved it and the reader is at the end of the
	// top-level statement, which is inputLine above. A function call and a
	// `for` clause each move it for the duration of what they run, and both
	// put it back.
	readersLine int

	// constructLine is the first line of the innermost `for`, `case` or
	// `select` this frame is executing, or zero where it is executing none.
	//
	// A cousin of readersLine above and not the same field, because the two
	// were measured to have different setters and different fallbacks: a
	// function call moves the reader to the body's first line and leaves this
	// one alone, and `case` and `select` move this one and not the reader. It
	// is read by the refusals a function **definition** raises — see
	// Runner.functionDefinitionRefusalLine, which carries the table.
	//
	// Frame-scoped, which is measured rather than tidy: a definition inside a
	// function called from a `for` reports the definition and not the loop, so
	// the register does not cross a call — and a subshell is a shell of its
	// own here for the same reason funcFloor is, since a definition inside
	// `( )` inside a `for` reports the whole statement.
	constructLine int

	// inputUnitLine is the last line of the input **unit** being run — every
	// statement the reader took in one go, which is a `;`-separated list up to
	// the newline that ended it rather than one statement of it.
	//
	// A second field beside inputLine above and not a change to it, because
	// the two answer different questions and only one of them is measured
	// here: inputLine is how much of the input a give-up takes with it, and
	// this is where the reader had got to. They differ exactly where a line
	// holds two statements and the second one spans lines — `break() { :; };
	// continue() { ⏎ : ⏎ }` gives up the first statement and reports at the
	// third line. Read by Runner.functionDefinitionRefusalLine and by nothing
	// else, so no give-up moves.
	inputUnitLine int

	// subshellLine is the last line of the `( )` this runner **is**, or zero
	// in a runner that is not a subshell's.
	//
	// Set on the clone rather than in clone(), for the reason
	// subshellLoopFloor is: a command substitution and a pipeline element are
	// copies too and neither is a `( )` a script can see the end of. Read by
	// Runner.functionDefinitionRefusalLine, where a definition refused inside
	// parentheses is reported at the closing one and not at the statement the
	// parentheses sit in.
	subshellLine int

	// assignFailed marks an assignment that was refused rather than made,
	// so the status it left is not zeroed by the assignment that follows
	// it. `readonly x=1; x=2` reports and carries on in one dialect, and
	// carrying on with a status of 0 said the refusal had not happened.
	assignFailed bool

	// lettersRefusedTheOperand marks a declaration whose **letters** refused
	// the operand while its value still lands — today one shape: the `n`
	// letter beside a parenthesized value, which bash reports at 1 and then
	// assigns anyway. It cannot be carried on assignFailed, which is read
	// before the value is expanded and would stop the assignment this is
	// about, and it cannot be the builtin's own status either, since a
	// builtin answering anything but 0 is what keeps assignOperands from
	// running at all. See Runner.namerefRefusesACompoundLiteral.
	lettersRefusedTheOperand bool

	// linePin overrides the line a node reports, for the dialect that names
	// where a trap fired rather than where in its body a failure was.
	linePin int
	// linePinEndsAtACall says that pin is a fact about one body's *text*
	// rather than about everything that text sets going, so a function
	// called from it counts from its own lines again.
	//
	// Two things set a pin and they are pinning different amounts. A trap
	// body is a body of its own whose lines are reported as the firing
	// line, and a function it calls is a body of its own in turn: measured
	// 2026-09-26 on zsh 5.9.2 under `-f`, `myfunc(){\n print F $LINENO\n}`
	// with `trap 'myfunc' DEBUG` reads `F 1` at every firing, and the same
	// function's `command not found` is located `myfunc:1:` (#4478). Text
	// `eval` is running under a dialect that says it is *not a place* pins
	// the other amount: the caller's location stands for everything under
	// it, and a function called from that text reports the `eval`'s own
	// line — measured the same day with `unsetopt evallineno`.
	linePinEndsAtACall bool
	// linePinFuncLine is the line the function in force stood on when the
	// pin was taken, for the dialect that counts a function's lines from
	// where the function was written.
	//
	// A pin is a location that has already been resolved, so a later reader
	// must not measure it against an origin from a *different* text. Under
	// the option that says evaluated text is not a place of its own, a
	// function called from that text reports the caller's pinned line — and
	// subtracting the callee's own definition line from it measured two
	// texts against each other. Measured 2026-09-26 on zsh 5.9.2 under `-f`
	// over a script file, `unsetopt evallineno` with `myfunc` written on
	// line 2 and `eval "myfunc"` on line 7: the reference reads 7 and this
	// read 5, and the diagnostic from the same body was `myfunc:7:` against
	// `myfunc:5:` (#4758).
	//
	// Carried beside the pin rather than derived at the reader, because by
	// then the frame that took the pin is gone. Where the `eval` is itself
	// inside a function the number is that function's definition line, and
	// the subtraction comes out at the line the pin was taken at: the same
	// reference reads 2 for an `eval "myfunc"` on line 7 of a function
	// written on line 5.
	linePinFuncLine int
	// pinnedSourceOffset is the offset the lines of a file sourced from
	// pinned text are read at, and nothing outside one. See the note in
	// interp/source.go for the measurement and for why it is in force
	// rather than applied per file (#4757).
	pinnedSourceOffset int
	// startupDepth is how many startup files are being read. See
	// Semantics.SourcedFileContinuesTheStartupLineCount.
	startupDepth int

	// locatedByNameAlone drops the line from the one message it is set
	// around, for a refusal the dialect locates by the shell's name and
	// nothing else. See Runner.substFailureLocatedByNameAlone and
	// Diagnostics.MissingFuncBodyCountsFromItsParens.
	//
	// A flag around one write rather than an answer read at the prefix,
	// because the message *after* it keeps a line — zsh writes
	// `s.sh: parse error near `)'` and then `s.sh:1: …`, so a rule applied
	// to the whole refusal would take the second one's line away too.
	locatedByNameAlone bool

	// interpRetry is the start being made a second time with the interpreter
	// a `#!` line named — set around that one retry, which is what keeps it
	// to one level and what the second failure is reported against. See
	// Runner.startViaNamedInterpreter.
	interpRetry *interpreterRetry

	// suppressedHead says the next command dispatched is a function's body
	// and fires no compound head of its own. Set by callFuncAs and cleared
	// by the dispatch it was set for, so nothing deeper inherits it.
	suppressedHead bool

	// elementFired says the next command dispatched is a pipeline element
	// whose DEBUG firing the pipeline itself has already made — one per
	// simple element in the shell, or one for the whole pipeline — so the
	// element fires nothing of its own, head or simple. Set by runPipeline
	// for each element and cleared by the dispatch it was set for, so
	// commands *inside* the element go on firing normally, which is what the
	// panel does. See Semantics.DebugTrapPipelines.
	elementFired bool

	// inCommandTrap marks a DEBUG, ERR or RETURN body as running, which is
	// the one thing enterTrapBody needs that the name of the condition would
	// tell it: one dialect numbers those three bodies differently from every
	// other trap body — Semantics.CommandTrapBodyLine. Set by the site that
	// runs a pseudo-trap and put back there, so a body that fires another
	// trap leaves this as it found it.
	inCommandTrap bool

	// inTrapBody marks any trap body as running — a signal's, EXIT's, or one
	// of the three pseudo-conditions'. Where inCommandTrap says *which*
	// condition this body belongs to, this one says only that the shell is
	// inside one, which is the question the running-command record asks. Set
	// by enterTrapBody and put back by the restore it hands out, so a nesting
	// leaves it as it found it.
	inTrapBody bool

	// trapBodyCond is the condition that body belongs to — `EXIT`, `ERR`, a
	// signal's name — which one dialect writes into the location of a parse
	// failure read out of the body. `inCommandTrap` cannot answer it: that
	// field names a *group* of three conditions, and this needs each of them
	// apart. Set and put back beside inTrapBody, by enterTrapBody.
	trapBodyCond string

	// inBodyReadAtExpansion says the text the shell is running was read at
	// expansion time rather than with the script's line — a backquoted
	// substitution's body, or a here-document body being expanded. One
	// dialect names those two in the location of a refusal inside them and
	// names nothing for a `$( … )` written on the script's line, which is
	// what this tells apart. See Runner.substFailureRoute.
	inBodyReadAtExpansion bool

	// inHeredocBody says the text the shell is expanding is a
	// here-document body in particular, which is a narrower thing than the
	// field above: that one is true of a backquoted substitution's body too,
	// and the two are graded by different axes when what is in them will not
	// parse. Read by Runner.substParseErrorEscapesASubshell, and set and put
	// back by Runner.heredocBody, which is also where a here-**string** is
	// excluded — its word is read with the script's line.
	//
	// A field of its own although a mutant reading inBodyReadAtExpansion in
	// its place survives interp/ and dialect/, and the survival is measured
	// rather than assumed: at the one site that reads this the two are the
	// same answer today, because a backquoted body's *own* refusal is raised
	// on the shell that holds the word — before Runner.subst makes the copy
	// that carries the wider flag — and a `$( … )` nested inside one is
	// caught by Semantics.SubstitutionParseErrorIsFatal further up. Kept
	// because the narrow question is the one being asked: the day the wider
	// field reaches this site it brings a backquoted body with it, and a
	// body read at expansion time is not a here-document body.
	inHeredocBody bool

	// locatedWithoutALine says the location of whatever is reported next has
	// no line to name, so the dialect writes the name alone.
	//
	// One route reaches it: [Diagnostics.LineBeforeRedirect], the dialect
	// that reports a compound command's failed redirection one line *below*
	// the redirect's own. On the first line of a file that count is nought,
	// and nought is not a line — the shell writes `f.sh: ` where a line
	// below would have been `f.sh: line 1: `. Set and put back by
	// [Runner.applyRedirs], beside the line it belongs to, and read by
	// [Runner.locationPrefixNamed].
	//
	// A flag rather than a nought in [Runner.line], because a nought there
	// is already a measured *number* elsewhere: bash writes `bash: line 0: `
	// for a bad option name at startup, so a rule that left every zero line
	// out would take that away (see cmd/bash's shopt-invocation rows).
	locatedWithoutALine bool

	// heredocBodyText is that body's own text, for the second message a
	// refused substitution in it is followed by.
	//
	// The body is a program the shell reads on its own, and the line that
	// message quotes is a line of *that* program. Indexing the script for it
	// works only while the here-document is written in the script — inside a
	// `$( … )` the body's lines are lines of that substitution's body, and a
	// quote taken from the file lands past the end of it. Measured
	// 2026-09-26 over a script file, bash 5.3.20, lines 1 to 4 holding
	// `v=$(cat <<END`, `$(echo hi; for)`, `END` and `)`:
	//
	//	bash 5.3.20  d1.sh: command substitution: line 5: syntax error …
	//	             d1.sh: command substitution: line 5: `echo hi; for)'
	//	before       the first line alone
	//
	// Empty where there is no body, and set and put back by
	// Runner.heredocBody beside Runner.expansionBodyLine, which is where the
	// text is numbered from. Read by Runner.substFailureEcho (#4713).
	heredocBodyText string

	// bracketedCompoundRedirs says the redirections about to be applied
	// belong to a compound command spelled with **brackets** rather than
	// with a reserved word — `[[ … ]]`, `(( … ))` or an anonymous function.
	//
	// The redirection code is handed a list and an owner and never the
	// command, and one column locates a here-document body's failure by
	// which of the two spellings it is. Set by
	// [Runner.withRedirsOfABracketedCommand] and **consumed** at the door by
	// [Runner.applyRedirs] rather than restored, so that a command written
	// inside one of those bodies does not inherit it: an anonymous function
	// has a body, and a group in it is spelled with a reserved word. A
	// `( … )` is the fourth bracketed spelling and says so already, through
	// redirOwnerASubshell.
	bracketedCompoundRedirs bool

	// heredocBodyLineShift is how far past the line the command began on a
	// here-document **body** of that command is reported, which is nought
	// in four columns and in the fifth for every command but one spelling.
	// Set per redirection by [Runner.applyRedirs] and applied by
	// [Runner.heredocBody]; see heredoccommandend.go for the grid.
	heredocBodyLineShift int

	// expansionBodyLine is the file line such a body begins on, or nought
	// where the body has no line of its own — the older spelling's, which is
	// numbered by the span the parser already placed in the file.
	//
	// A here-document body is lexed again from its own text, so a span in it
	// carries the body's numbering and not the file's. Read where a refusal
	// is *located* and deliberately not added to Runner.lineBase, because
	// the two are different questions with different answers: measured
	// 2026-09-17 on bash 5.3.20, a command that is not found inside such a
	// substitution is reported at the line the *redirection* is on where the
	// refusal is reported at the line the body holds it on. Shifting the
	// base moved both and made the first one wrong.
	expansionBodyLine int

	// carriedHeredocs is the file being run's list of here-document bodies
	// its lexer read for substitutions whose own text could not feed them.
	// Empty in every dialect but the two that read a body that way; see
	// syntax.File.CarriedHeredocs and Runner.substSource (#3711).
	carriedHeredocs []syntax.CarriedHeredoc
	// substEnds is the file being run's list of ends of input inside its
	// substitutions, set and put back beside carriedHeredocs and for the same
	// reason. See syntax.File.EndsOfInput and Runner.readSubstBody (#6309).
	substEnds []syntax.SubstitutionEnds

	// running is the command the shell is running, for a dialect with a
	// parameter naming it — see RunningCommand.
	running RunningCommand

	// negatedSole is a negated pipeline of exactly one element, held while
	// that element is dispatched so that the record names the statement and
	// not the element.
	//
	// A pipeline of one is not run as a pipeline — the element goes straight
	// through Runner.command — so the `!` belongs to no node the
	// command-level record can see, and `! true` recorded `true`. Every other
	// statement shape either records itself at its own firing or is a command
	// in its own right; this is the one that needs carrying. Measured on zsh
	// 5.9.2: `! true` reads back `! true`, and `! { print x }` keeps its `!`.
	negatedSole *syntax.Pipeline
	// selfHandlersAfterTheNegation says the negated `kill` left what it sent
	// the shell for after the `!`. See Runner.killIsTheNegatedCommand.
	selfHandlersAfterTheNegation bool
	// handlerAwaitsACommand says a handler for a signal a compound's word sent
	// the shell is held until the next command ends. See headerhandler.go.
	handlerAwaitsACommand bool
	// killQueuedAHandler says the running `kill` queued a handler for a
	// signal it aimed at this shell. See Runner.killIsTheNegatedCommand.
	killQueuedAHandler bool

	// scriptParamsUnderCalls is the script's own positional parameters while
	// a function call stands, taken as the outermost call is entered. See
	// Semantics.ExitTrapInsideACallSeesTheScriptsParameters.
	scriptParamsUnderCalls []string
	// negatedSoleCalled says that sole element was a function call or an
	// `eval`. See Runner.judgeANegatedCall.
	negatedSoleCalled bool
	// readAbandonedBy is the trapped signal that gave up the `read` now
	// finishing, or 0. See Runner.trapInterruptibleByteSource.
	readAbandonedBy syscall.Signal

	// programEnd is the line after the script's last, which is where the
	// shell has got to once the script has run — what one dialect calls the
	// EXIT trap's line.
	programEnd int

	// exitTrapFiredInTheTail is the line of the construct the EXIT trap is
	// running inside, where the dialect runs it as the last list of a `-c`
	// string ends, or 0. See Runner.runExitTrapInsideTheLastCommand.
	exitTrapFiredInTheTail int

	// exitTrap is the body of `trap … EXIT`, or nil when none is set. Only
	// EXIT is stored: the other signals need delivery, which is a separate
	// piece, and `trap` refuses them rather than accepting one and never
	// firing it.
	exitTrap *string
	// trapDepth is the function nesting the EXIT trap was set at, which zsh
	// alone needs: there a trap set inside a function fires when the
	// function returns rather than when the script ends.
	trapDepth int
	// exitTrapLocal is what Semantics.ExitTrapIsFunctionLocal answered at
	// the moment the trap standing in exitTrap was set, and it is the answer
	// the return reads rather than asking the axis again there.
	//
	// The moment is the measurement. zsh spells the axis `posixtraps` and a
	// script can move it mid-body, so the two moments are separable and they
	// disagree: measured on zsh 5.9.2 (`-f`, 2026-09-25), `f() { trap
	// 'print T' EXIT; unsetopt posixtraps }` under `setopt posixtraps` defers
	// to the shell's exit, and `f() { trap 'print T' EXIT; setopt posixtraps
	// }` under `unsetopt posixtraps` fires at the return. Both hold the state
	// at the *return* fixed at the other one's value, so it is the state when
	// the `trap` command ran that decides and nothing else.
	exitTrapLocal Answer
	// lostExitTrap is the EXIT trap a function call held and did not put
	// back, because a stop that ends the shell from inside the call is what
	// left it — nil when there is none. It is never run: it goes back only
	// where something catches the stop after all. See heldexittrap.go.
	lostExitTrap *heldExitTrap
	// execDroppedTheExitTrap says an `exec` that could not run has dropped
	// the EXIT trap on its way out, which reaches a trap a call is holding
	// as well as the one standing. See Runner.heldExitTrapIsLost.
	execDroppedTheExitTrap bool
	// hungUp says the shell is stopping for an untrapped HUP that it ends on
	// as an exit — Semantics.HangupIsAnOrderlyExit — which is a stop that
	// ends the shell where it stands, and so one more that loses a held trap.
	// Set where signalDeath stops for it and never cleared: nothing catches
	// that stop. See Runner.heldExitTrapIsLost.
	hungUp bool

	// errTrap, debugTrap and returnTrap are the pseudo-conditions: not
	// signals, so nothing about them touches os/signal, and not EXIT, so
	// none of them waits for the script to end. nil is "not set" and a
	// pointer to "" is "ignored", the same three states a signal trap has.
	// See pseudotrap.go for when each fires.
	errTrap    *string
	debugTrap  *string
	returnTrap *string
	// errTrapSpelling is the word the ERR trap was last named by, which one
	// dialect echoes back in its listing rather than canonicalizing: there
	// the condition answers to both `ERR` and `ZERR`, and `trap … ZERR;
	// trap` writes ZERR where `trap … ERR; trap` writes ERR. Empty until
	// something names it, and the canonical name is what a listing prints
	// then. See Semantics.TrapErrConditionIsAlsoZERR.
	errTrapSpelling string
	// trapFuncs is the condition each `TRAP…` function stands for, keyed by
	// the canonical condition and holding the function's name. Only the
	// dialect that reads a function name as a trap ever puts anything here
	// — see trapfunction.go — and the entry is what makes the listing print
	// the function rather than the action text the firing runs.
	trapFuncs map[string]string
	// errTrapFrame and debugTrapFrame are the function frame each trap was
	// set in, zero for the top level. The dialect that does not carry
	// these traps into functions suppresses them only inside a function
	// frame that is not the one that set them — measured: a trap set
	// inside a function fires there and at the top level afterwards, and
	// not inside a sibling's body, though the sibling's *call* still
	// fires DEBUG, because the call is a command outside it.
	errTrapFrame   int
	debugTrapFrame int
	// returnTrapFrame is the serial of the call frame the RETURN trap was
	// set in, zero for the top level. A function fires the trap only when
	// its own body set it — a sibling called afterwards does not, which is
	// what the serial distinguishes that a depth cannot.
	returnTrapFrame int
	// frameSerial numbers every frame ever pushed, so two frames at the
	// same depth are still two frames.
	frameSerial int
	// zeroName and zeroNameHeld are the script's own level's `$0`, where a
	// builtin's output operand has named position 0 there. The per-call
	// halves live on Frame, which the script's own level does not have —
	// it is the shell and not a call — so this is where that one goes. A
	// plain pair rather than a stack: it is written and read through
	// Runner.storeDollarZero and Runner.heldDollarZero, and a subshell gets
	// its own copy from the shallow copy every clone starts as.
	zeroName     string
	zeroNameHeld bool

	// getoptsRefusedName is the name operand `getopts` refused while its
	// scan runs for the cursor alone — the dialects whose refused name
	// still moves OPTIND. See Semantics.GetoptsRefusedNameStillScans.
	//
	// The *name* and not a bool, because getoptsWrite is the one door for
	// all three of the parameters this builtin fills in: suppressing it
	// wholesale suppressed OPTIND and OPTARG too, and the cursor then did
	// not move at all — which is the failure this field was added to fix
	// and is indistinguishable, from the outside, from not scanning.
	getoptsRefusedName string

	// zeroNameOverride is a name a *parameter* gave the shell, which `$0`
	// reads ahead of Name and a diagnostic does not read at all. See
	// Runner.shellNameForZero for the measurement that keeps the two apart,
	// and Runner.SetDollarZeroName, which is how a dialect writes one.
	//
	// Not frame-scoped, which is measured rather than convenient: bash's
	// `BASH_ARGV0` assigned inside a function is still in force after the
	// call returns — `f(){ BASH_ARGV0=inner; }; f; echo $0` is `inner` —
	// so this is the runner's and a clone's copy is the subshell's own,
	// which is what confines it to a subshell the way bash confines it.
	zeroNameOverride string
	// inErrTrap, inDebugTrap and inReturnTrap guard each trap against
	// running itself: a failing command inside the ERR action fires
	// nothing, which is measured, and a DEBUG action that fired DEBUG
	// would never finish.
	inErrTrap    bool
	inDebugTrap  bool
	inReturnTrap bool
	// sublistFired says the `&&`/`||` list now running has already made the
	// one DEBUG firing that stands for the whole of it, so its operands make
	// none — see Semantics.DebugTrapSublists. It is the list's own state and
	// not the shell's: a list nested inside an operand saves it, sets it for
	// itself, and puts back what it found.
	sublistFired bool
	// sublistOperand arms the next pipeline reached to withhold its firing,
	// which is what carries sublistFired across to one operand without
	// reaching the commands inside it. Consumed by Runner.pipeline, exactly
	// as Runner.elementFired is consumed by the command dispatcher.
	sublistOperand bool
	// sublistLine is the line the last operand the list armed begins on,
	// which is what a firing the list is *holding* names once the list has
	// run. Zero where nothing has been armed. See Runner.armSublistOperand.
	sublistLine int
	// debugHeld are the DEBUG firings this command has put off until it has
	// finished, for the dialect that fires behind the command rather than
	// ahead of it — see Semantics.DebugTrapRunsBeforeTheCommand. Held rather
	// than fired late in place, because what the action reads about the
	// command has moved on by then: each entry carries the line and the
	// running-command record the firing would have had, and the flush puts
	// both back around the body.
	//
	// The slot is swapped for an empty one at every command and every
	// pipeline and put back as each ends, so a firing held by an enclosing
	// compound is not flushed by something in its body. See
	// Runner.debugAfterScope.
	debugHeld []debugHeld
	// errTrapFired says the ERR trap has already fired for the failure the
	// status now reports. A group, a loop, an `if` and a `case` report the
	// status their last command left, and judging that status again is how
	// one failure two compounds deep ran a handler three times (#2793).
	//
	// Cleared at the head of every statement, which is what makes it mean
	// *this* failure rather than the last one: the enclosing compound's own
	// statement cleared it before its body ran, so what the body sets is
	// still there when the compound is judged. A second iteration of a loop
	// clears it again and fires again, which is measured — `for i in 1 2;
	// do false; done` writes two E lines in every column that has the
	// condition, and one per failure is the rule rather than one per loop.
	//
	// A subshell needs nothing here for the same reason: the child is a
	// copy, so its firing is recorded on the copy and the parent judges the
	// failing subshell command with its own flag still clear — which is
	// what keeps zsh's two E lines for `(false)`.
	errTrapFired bool

	// errTookTheFailure says an ERR trap was in force where the failure the
	// status now reports was judged, so the failure has been handed to a
	// handler and an enclosing level is not to take it again.
	//
	// Only [Semantics.FailureTakesAnImplicitReturn] reads it, and what it
	// buys is the difference between one implicit return and a whole stack
	// of them. Measured on zsh 5.9.2, 2026-09-25, with
	// `h(){ false; }; g(){ h; print g; }; f(){ g; print f; }; f; print top`:
	// with no ERR trap the shell writes nothing and leaves 1, because every
	// level in turn judges a failing statement and returns; with
	// `trap 'print E' ERR` ahead of it the shell writes `E`, `g`, `f` and
	// `top` and leaves 0, because `h` returned and nothing above it did.
	//
	// Set wherever an ERR trap is *installed* rather than only where one
	// ran, which is a distinction with a case behind it: `trap "" ERR` has
	// no body to run and still stops the propagation after one return,
	// measured the same day. Runner.errTrapFired cannot carry this for that
	// reason — it records a firing, and an ignored trap never fires.
	//
	// Cleared at the head of every statement, beside errTrapFired and for
	// the same reason: the enclosing statement clears it before its body
	// runs, so what the body sets is still there when the statement is
	// judged.
	errTookTheFailure bool

	// unjudged marks the statement that has just finished as one `set -e`
	// and the ERR trap do not judge, whatever it left in the status.
	//
	// Runner.tested is the mechanism for a context that is *running*, and it
	// is a counter because such a context nests and is inherited. This is the
	// other half: a construct that has already returned, whose failure is
	// nobody's to judge. The counter is back to zero by then, so the two
	// cannot be one field. Cleared at the head of every statement, beside
	// errTrapFired, so a mark nothing consumed cannot reach the next one.
	//
	// See unjudged.go for the two answers that set it.
	unjudged bool
	// arithZeroLeft says the command that just finished was an `(( ))` whose
	// value was zero, which one dialect does not count as a failure. Cleared
	// on the way into every command and on the way out of a simple one, so a
	// call whose body ended in one reports a failure of its own. See
	// Semantics.ArithCommandZeroIsAFailure.
	arithZeroLeft bool
	// stmtSerial counts statements begun, so a compound can tell whether its
	// body ran one — see reportsItsBody for why that decides whether the
	// compound is judged at all.
	stmtSerial uint64
	// execSerial is stmtSerial as it stood when a command last reached the
	// exec path, and lastSimpleRanOnPath is whether the last simple command
	// dispatched was that command rather than one the shell ran itself — a
	// builtin, a function, an `eval`. One dialect judges a pipeline's last
	// element twice for the second kind and once for the first; see
	// PipelineJudgedAsItsLastElement.
	execSerial          uint64
	lastSimpleRanOnPath bool
	// pipeLast is what the last multi-element pipeline left for its own
	// statement to judge. See judgePipeline.
	pipeLast pipelineLast
	// returnSeenStatus is `$?` as it was when `return` began. The RETURN
	// trap's body sees this rather than the argument the `return` carried
	// — measured: `f(){ trap 'echo R=$?' RETURN; return 3; }; f` prints
	// R=0 and then reports 3.
	returnSeenStatus int
	// traps is this runner's own signal-trap table when it stands for a
	// subshell, nil at the top level, where the table is the process's and
	// lives on signalState. A subshell begins with only the parent's
	// ignored signals — see inheritTraps in trapsubshell.go.
	traps map[string]string
	// selfPending is what a subshell raised on *itself* and has not handled
	// yet — today, the SIGPIPE of its own failed write. It is this runner's
	// own list rather than the shared one because the two are different
	// events: a signal aimed at `$$` from inside a subshell is the shell at
	// the top's to handle, and one the subshell caused by writing into a
	// broken pipe never left the subshell at all. Sharing the list would
	// make the parent run its own handler for a signal it never had.
	//
	// No lock: a subshell's runner is a copy owned by the goroutine running
	// it, which is also the only thing that records or takes from this.
	selfPending []string
	// inbox is where the shell that started this body as a background job
	// leaves a signal it aimed at the job, for the body's own traps. Nil
	// everywhere else, a subshell of the body included. See bodyinbox.go.
	inbox *bodyInbox
	// bodyDeath is, in a copy made inside a background body that has an
	// EXIT trap it runs on a death, that body's inbox: the copy's waits for
	// a program are given up for the body's death and it stops at its next
	// command, so the body gets to run the trap. bodyDeathHeld says the
	// copy is inside a `( … )` or `$( … )` that waits the death out instead.
	// Kept by clone. See exittrapinabody.go.
	bodyDeath     *bodyInbox
	bodyDeathHeld bool
	// goesBehind is the `&` statement whose and-or list runs in this shell up
	// to its last pipeline, which alone becomes the job, in the dialect that
	// binds an `&` so. See andorbackground.go.
	goesBehind *syntax.Stmt
	// arrivalsHeldPastTheNextMoment says what arrived while a `&` waited for
	// its job's pid waits past the next moment between commands. See
	// waitinabody.go.
	arrivalsHeldPastTheNextMoment bool
	// diedAsAJob says the signal this runner died of was aimed at it as a
	// background job, which the job's own notice reports rather than the
	// parentheses that hold it. See bodyinbox.go.
	diedAsAJob bool
	// exitTrapShownStatus is the status the EXIT trap is shown for a death
	// from outside, and exitTrapPublished what the shell at the top last
	// told the front end about its EXIT trap. See outsidedeath.go.
	exitTrapShownStatus *int
	exitTrapPublished   int32
	// caughtByAnExitTrap says an EXIT trap has been set in this shell at
	// some point, which is what has it catching the fatal signals from then
	// on; keywordCalls counts the `function name { … }` calls standing; and
	// deathTaken is where the death now unwinding was taken and what the
	// shell held there. See keywordcalldeath.go.
	caughtByAnExitTrap bool
	keywordCalls       int
	// exitTrapsHeldByCalls counts the standing `function name { … }` calls
	// holding the shell's EXIT trap in their caller's table. The trap is not
	// on the runner while one stands, and it is still the shell's: a death
	// from outside that goes on past the call runs it at the end, so the
	// watch is armed for a death and not only for the call (#7513).
	exitTrapsHeldByCalls int
	// endedInsideACallsTable says the shell ended at a `( … )` that was its
	// last command, inside a `function name { … }` call's own trap table,
	// so the caller's EXIT trap is not put back. See keywordcalltail.go.
	endedInsideACallsTable bool
	deathTaken             takenDeath
	// caughtSignals is the signals this shell has had a trap for at some
	// point, an ignore included, which it goes on catching; and
	// callSignalsPublished what the shell at the top last told the front end
	// a `function name { … }` call would end on. See keywordcalldeath.go.
	caughtSignals        signalSet
	callSignalsPublished signalSet
	// exitHookList is the name of the dialect's exit hook's list, spelled
	// once rather than between every two statements. See
	// Runner.exitHookStandsForAHangup.
	exitHookList string
	// exitHookAbsent is the last time that question found neither the hook
	// nor its list, and what it was asked under. See exitHookAbsence.
	exitHookAbsent exitHookAbsence
	// selfAimedDeath is a fatal signal the shell at the top sent itself with
	// an EXIT trap standing to run for it, held until the shell takes it, and
	// statusAtTheCopy is `$?` as the shell at the top held it when it made
	// the copy this runner is, or the copy above it. See selfaimeddeath.go.
	selfAimedDeath  heldDeath
	statusAtTheCopy int
	// copyUnderErrexit says this runner is a `( … )` the shell at the top
	// ran in its own process with `set -e` live and not suppressed around
	// it, or a copy inside one. See Runner.copysSelfAimedDeathShows.
	copyUnderErrexit bool
	// trapAction is the innermost trap action other than EXIT's that is
	// running, for the status the EXIT trap reads after a death inside it.
	// See Runner.deathInATrapActionShows.
	trapAction trapActionFrame
	// reservedOff is the declaration reserved words switched off, and
	// reservedCommand the one the running simple command is, if any. See
	// reservedoff.go.
	reservedOff     map[string]bool
	reservedCommand string
	// runningSimple is the simple command this runner is running, for a
	// background body that has to know whether it is one a fork would have
	// exec'd (see bodyInbox.reachedATail), and for a shell that may become
	// its last command (see tailexec.go).
	runningSimple *syntax.SimpleCmd
	// expandingSimple is the simple command whose words are being expanded,
	// in the dialect that numbers a substitution's body without the
	// command's line continuations. See
	// Runner.continuationsBeforeASubstitution.
	expandingSimple *syntax.SimpleCmd
	// jobTails are the commands the fork running this job's body would
	// exec, at the call depth this runner is at, or nil outside a job's
	// body. killedNoticed says the last command was a program the body ran
	// as a child, killed by a signal, whose own notice is written. See
	// jobbodykilled.go.
	jobTails      map[*syntax.SimpleCmd]bool
	killedNoticed bool
	// jobsPipeline is the pipeline of more than one element that is the
	// whole of this job's body, and jobsLastElement says this runner is the
	// copy running its last element, whose fork reports a program it runs and
	// does not exec. See jobbodykilled.go (#7653).
	jobsPipeline    *syntax.Pipeline
	jobsLastElement bool
	// noticeLine is the line a killed notice is located at in the dialect
	// that keeps a mark for it, and noticeNested counts the compound
	// commands this runner is inside, since the top of the text it reads.
	// See noticeline.go (#7619).
	noticeLine   int
	noticeNested int
	// parensNoticeLine is the mark of the runner this one is the `( … )`
	// copy of, where the parentheses' own death is located. See
	// markAForksOwnLine.
	parensNoticeLine int
	// killedExpr is a pipeline a killed notice names in place of killed,
	// set only while the notice for one of its forked elements is written.
	// See reportKilledElements.
	killedExpr syntax.Expr
	// inboxGoesToTheParentheses says this body's statement is a `( … )` that
	// is the fork itself, so the inbox belongs to the subshell the
	// parentheses make rather than to this runner. See
	// theForkIsTheParentheses.
	inboxGoesToTheParentheses bool
	// selfHeldForInput is selfPending's other half: what this body aimed at
	// itself and is holding until the shell reads more input or finishes
	// waiting for a child. See Runner.signalIsHeldUntilInputOrAChild.
	//
	// Discarded with the body, which is measured rather than incidental: a
	// forked body that signals itself this way and then ends without waiting
	// for anything runs nothing at all.
	selfHeldForInput []string
	// inheritedIgnored marks the entries in traps that arrived across the
	// subshell boundary rather than being set inside it, because one
	// dialect lists an ignore it set and not one it inherited.
	inheritedIgnored map[string]bool
	// ownsItsInterruptIgnores says this runner is a background job's body
	// whose INT and QUIT ignores are trap entries of its own. See
	// Semantics.BackgroundJobListsItsInterruptIgnores.
	ownsItsInterruptIgnores bool
	// forkedTrapBoundary says this runner stands behind a pipeline element's
	// or a background job's boundary, and highestTrappedSignal is the
	// highest signal number a trap was set for on this side of the last
	// boundary. See forkedignores.go.
	forkedTrapBoundary   bool
	highestTrappedSignal syscall.Signal
	// subshellDeathStatus is the 256 + N status a `( … )` that was the last
	// thing the shell ran ended on, in the dialect where that is the
	// subshell's death by N. The shell's own end reads a status equal to it
	// as a killed child's. See tailParensEndOnTheirSignal.
	subshellDeathStatus int
	// asyncIgnoresInterrupts says this runner is an asynchronous list of a
	// shell without job control, whose children start with SIGINT and
	// SIGQUIT ignored. See interp/childdispositions.go.
	asyncIgnoresInterrupts bool
	// cshNullGlob is one dialect's `cshnullglob`, and globUnit the word list
	// it is judged over. See interp/cshnullglob.go.
	cshNullGlob bool
	globUnit    *globUnit
	// progGlob holds a refusal of a pattern in a program's words for the
	// program. See interp/programglobrefusal.go.
	progGlob programGlob
	// histSubstPattern is one dialect's `histsubstpattern`. See
	// Runner.substitutePattern.
	histSubstPattern bool
	// modifierTextEscaped says the modifier being applied came from a glob
	// qualifier, whose text is the field's escaped form.
	modifierTextEscaped bool
	// markDirs is one dialect's `markdirs`. See Runner.SetMarkDirs.
	markDirs bool
	// pathDirs is one dialect's `pathdirs`. See Runner.SetPathDirs.
	pathDirs bool
	// printExitValue is one dialect's `printexitvalue`. See
	// Runner.reportExitValue.
	printExitValue bool
	// shFileExpansion is one dialect's `shfileexpansion`. See
	// Runner.SetShFileExpansion.
	shFileExpansion bool
	// arithStoring is the route an arithmetic store is being made by, for
	// the length of that one store, and arithNotStoring everywhere else. See
	// scopeWarningNumeric.
	arithStoring arithStoreRoute
	// localLoops is one dialect's `localloops`. See Runner.endLocalLoops.
	localLoops bool
	// rmStarSilent is one dialect's `rmstarsilent`, and rmStarAsks says the
	// dialect has the question at all. See interp/rmstar.go.
	rmStarSilent, rmStarAsks bool
	// numericRangesOff turns off the matching of `<n-m>` while leaving the
	// word's grammar alone. See Runner.SetNumericRangesMatch.
	numericRangesOff bool
	// commandRanAWord records that `command` ran the words behind it rather
	// than describing them, which takes its own `printexitvalue` report
	// away: what ran reports for itself, or — an external command — not at
	// all. See Runner.reportExitValue.
	commandRanAWord bool
	// promptBang is one dialect's `promptbang`. See promptBangText.
	promptBang bool
	// promptPercentOff is one dialect's `promptpercent` turned off — the
	// zero value is the option on, which is that dialect's default. See
	// Runner.SetPromptPercent.
	promptPercentOff bool
	// restrictedFreezesExact is the whole frozen list where a dialect names
	// it. See Runner.FreezeOnlyInRestrictedMode.
	restrictedFreezesExact []string
	// trapSnapshot is the listing the parent shell would have shown when
	// this subshell began, kept for the dialects whose `trap` still shows
	// it there, and dropped the moment this runner modifies any trap.
	// trapContexts is the kind of each boundary the snapshot has crossed,
	// innermost last, so the axes that decide whether it survived are asked
	// when something lists rather than at every clone.
	trapSnapshot []savedTrap
	trapContexts []trapContext
	// errTrapInherited, debugTrapInherited and returnTrapInherited say the
	// pseudo-trap crossed a subshell boundary rather than being set on this
	// side of it. Whether an inherited one still fires is the dialect's
	// answer; one set inside the subshell fires everywhere, which is why
	// the flag exists rather than asking inSubshell.
	errTrapInherited    bool
	debugTrapInherited  bool
	returnTrapInherited bool
	// inSubshell marks a runner that stands for a subshell or a command
	// substitution. Measured: the EXIT trap fires once, at the end of the
	// main script, and not in either of those — so the copy must know it is
	// a copy.
	inSubshell bool
	// copyMoved marks a copy that has done a `cd` of its own, or a copy of
	// one. It is the only kind of copy that opens a hold on its directory:
	// one that has not moved is where its shell is, and answers as its shell
	// does. See holdDirectory (#6560).
	copyMoved bool
	// subshellDepth is how many of those boundaries are between this runner
	// and the shell that was started, which is a *count* where inSubshell is
	// a flag. A dialect has a parameter for it — see [Runner.SubshellDepth],
	// where the difference between the two is measured rather than argued.
	subshellDepth int
	// subshellsInPlace and subshellCountShown are the other count of the
	// same boundaries: the subshells run without a fork since the nearest
	// process, and what a read of that count answers. See subshellcount.go.
	subshellsInPlace   int
	subshellCountShown int

	// dotFailureFile is the file `.` could not open, for the dialect that
	// writes it where the script's own name goes. Set around the one message
	// and empty everywhere else — see
	// Diagnostics.DotFailureNamesTheFileItCouldNotOpen.
	dotFailureFile string

	// subshellWroteArrays names the arrays this shell has written to since it
	// began — nil until one is written, and cleared by clone so a subshell
	// starts having written nothing. Recorded at storeArray, which is the one
	// chokepoint every array write reaches.
	//
	// It exists for one measured question, and only one column asks it: see
	// Semantics.UnsetElementEmptiesAnUnwrittenArrayInASubshell.
	subshellWroteArrays map[string]bool

	// arraysAreAView marks the two contexts whose arrays that question is
	// about: an explicit `( … )` and a `$( … )`. Cleared by clone and set by
	// those two alone, because the panel splits there and not on "a subshell"
	// — measured 2026-09-17, ksh93u+ empties the array for both and leaves it
	// alone for a background job, either end of a pipeline and a process
	// substitution, which are the contexts that shell forks.
	arraysAreAView bool

	// subshellUnforked marks a `( … )` or a `$( … )` that ksh93 runs in its
	// own process: not a background job's body and not a pipeline element
	// other than the last, which it forks. Its EXIT trap is counted from the
	// last line it ran there, and a fork's from 1 as a shell's own is —
	// measured 2026-10-16, `(trap 'echo L=$LINENO' EXIT; :⏎:)` on line 2 is
	// L=3 alone, after `: |`, nested in another `( )` and as `$( … )`, and
	// L=1 before `| cat` and with `&` (#6720). See
	// Semantics.SubshellExitTrapFiresWhereItStopped. Set where the subshell
	// is made, and cleared by clone so it reaches no further.
	subshellUnforked bool
	// startedAChild says such a subshell's body has started a child — a
	// program, a pipeline or a background job — and childArrivalMark is the
	// arrival count as it did; forkedByAJob says one of them was a
	// background job. Cleared by clone, so a subshell inside starts with
	// none. See subshellchild.go.
	startedAChild, forkedByAJob bool
	childArrivalMark            uint64
	// isSubstBody says this runner is a `$( … )` body itself, and not a
	// subshell inside one, and redirectedItsOutput that such a body has
	// redirected its standard output. Cleared by clone. See
	// substoutputfork.go.
	isSubstBody, redirectedItsOutput bool
	// unforked is the innermost such subshell this runner is in, in the
	// dialect where one waits a fatal signal from outside out — kept by
	// clone, so a copy inside one knows it is. See unforkeddeath.go.
	unforked *unforkedSubshell
	// subshellOpenLine is the line the shell was on when it made this
	// subshell: the `(`, the command holding a substitution, or a pipeline
	// element's own first line. Set by clone, so every subshell has one,
	// and a pipeline element's is moved to the element itself. It is where
	// one dialect counts a subshell's EXIT trap as having fired when the
	// body ran off its end — see Semantics.SubshellExitTrapFiresAtItsOpeningLine.
	subshellOpenLine int
	// stoppedByAnExitRequest says an `exit`, errexit firing, a `${x?word}` or
	// a `return` at the top is what ended this shell, as against the script
	// running out or an error the shell gave up over. Read off the control
	// flag by runExitTrap as the trap is about to run, because the body
	// clears the flag and a substitution's shell ends through Finish rather
	// than endSubshell. One dialect locates the EXIT trap by it — see
	// Runner.firedAt.
	stoppedByAnExitRequest bool

	// forkedForABackgroundJob marks the shell a background job runs in, so
	// that a `( … )` standing as that job's body does not take the view above
	// — it is the fork, in the column this is measured on. Cleared by clone
	// along with the flag it governs, so it reaches the job's own body and no
	// further.
	forkedForABackgroundJob bool
	// inCommandSubst narrows that to a command substitution, which one
	// dialect treats differently from a subshell written out: bash says
	// nothing about a command killed inside `$(…)` and does report one
	// killed inside `( … )`.
	inCommandSubst bool
	// substOwner is the runner whose command substitution this body is, and
	// substOwnerBefore is `$?` as that substitution found it. A copy made
	// inside the body keeps both. See Runner.runTheShellsHandlersInABody.
	substOwner       *Runner
	substOwnerBefore int
	// scriptStop is the box a shell and every clone of it share, holding a
	// substitution parse failure that ends the script rather than the
	// subshell it was written in. See substitutionstop.go, and
	// Semantics.SubstitutionParseErrorEscapesASubshell for the panel.
	scriptStop *scriptStop
	// umask is the file-creation mask this shell holds, and maskKnown says
	// it holds one. A mask is process state and a body of this shell is not
	// a process, so it is kept here instead and applied by hand at the two
	// points the kernel reads one — the mode an open asks for, and the mask
	// a child inherits at the fork. Copied by clone like any other field,
	// which is what makes a body's mask the body's own. See umaskscope.go.
	umask     int
	maskKnown bool
	// traceWait and traceDone order the trace lines of a pipeline without
	// ordering the pipeline itself: an element waits for the one before it
	// to have printed, then prints, then releases the next. Only the
	// printing is serialized.
	traceWait <-chan struct{}
	traceDone chan struct{}
	traceOnce *sync.Once
	// xtrace is `set -x`: every simple command is printed before it runs.
	xtrace bool
	// redirectTargetWord says the expansion running now is a redirection's
	// target, which is the one thing that decides whether a process
	// substitution's body is traced. See interp/redirsubsttrace.go.
	redirectTargetWord bool
	// traceSink is where a trace line goes when it is not standard error,
	// and nil — the default — is standard error. One shell in the panel lets
	// a script move the whole stream with a parameter, and which parameter
	// and what a bad value costs are that shell's; where the stream *is* is
	// the core's, because every trace this package writes goes through it.
	// See Runner.SetTraceSink.
	traceSink func(*Runner) io.Writer
	// traceTo, where it is set, is where a trace line goes whatever the
	// sink or the streams say: the destination a command's trace had before
	// its redirections were opened, for the line written after them. See
	// Semantics.TraceLineFollowsTheRedirections.
	traceTo io.Writer
	// stderrBeforeRedirs is standard error as it stood when the command now
	// running was reached, before that command applied redirections of its
	// own.
	//
	// One question needs it: a shell in the panel keeps `xtrace` out of a
	// redirection applied to the construct running *borrowed text*, and this
	// is the stream it writes to instead. See
	// Semantics.TraceFromBorrowedTextFollowsItsRedirection and
	// Runner.borrowedTextTraceStream.
	//
	// Set for **every** command, including one with no redirections at all,
	// which is what makes it this command's answer rather than whatever was
	// last true — the discipline Runner.shellStdin is set above the same
	// early return for. Written only by applyRedirs, and not restored,
	// because the next command sets it and the only reader consults it
	// during the command that set it. Saving and restoring it instead left
	// it holding an *enclosing* command's stream: with a `set -x; eval …`
	// pair inside a group redirected to a file, the trace of the eval's own
	// text leaked to the real standard error, where the measured shell puts
	// it in that file.
	stderrBeforeRedirs io.Writer
	// tracingWhenReached is whether `xtrace` was on when the command now
	// running was reached, held by a builtin that moves options before it
	// runs borrowed text and consumed by the first borrowed text entered.
	// Nil is "nobody held it", which is every command but that one. See
	// Runner.HoldTracingForBorrowedText.
	tracingWhenReached *bool
	// condTrace is the `[[ … ]]` being traced, or nil. See condTrace.
	condTrace *condTrace
	// condFiring is the `[[ … ]]` whose primaries each fire the DEBUG trap,
	// or nil. See condFiring.
	condFiring *condFiring
	// nounset is `set -u`: expanding an unset parameter is an error.
	nounset bool
	// errexit is `set -e`: a command that fails ends the script.
	errexit bool
	// tested counts the contexts where a command's status is being *used*
	// rather than checked for failure — an `if` condition, a non-final
	// operand of `&&`, the operand of `!`. `set -e` does not fire while it
	// is above zero.
	//
	// A counter on the runner rather than a parameter, because the
	// exemption is inherited: a function called from an `if` condition has
	// it suppressed inside its body too, all the way down. That is measured,
	// unanimous across the panel, and the part of `set -e` most
	// implementations get wrong.
	tested int
	// callTested is what Runner.tested was when the call now running was
	// made, which is the floor the same counter is read against for
	// [Semantics.FailureTakesAnImplicitReturn].
	//
	// `set -e` and the ERR trap inherit a tested context all the way down —
	// a function called from an `if` condition has the exemption inside its
	// body too, which is the paragraph on Runner.tested. zsh's `ERR_RETURN`
	// does not, measured 2026-09-25 on zsh 5.9.2: `f(){ false; print x; };
	// if f; then print t; else print e; fi` writes `x` and `t` under
	// `setopt errexit` and writes `e` alone under `setopt errreturn`. So the
	// implicit return asks whether a tested context was opened *since the
	// call*, which is `tested == callTested`, and the plain exemption asks
	// whether one is open at all.
	//
	// A call is the only boundary that moves it. A subshell, a sourced file
	// and a command substitution all keep the caller's floor, measured the
	// same day: `if ( false; print s ); then` writes `s`, and so does
	// `if source f; then` over a file whose first line fails.
	callTested int
	// noclobber is `set -C`: a plain `>` will not truncate an existing file.
	noclobber bool
	// clobberEmpty narrows that: an existing regular file with nothing in it
	// may be truncated. See Runner.SetClobbersAnEmptyFile.
	clobberEmpty bool
	// noglob is `set -f`: pathname expansion does not happen. Only pathname
	// expansion — a `case` pattern still matches, because that is matching
	// and not expansion.
	noglob bool
	// noBraceExpand is the `braceexpand` option turned *off* — `set +B` in
	// the two shells that have the letter, `setopt ignorebraces` in the one
	// that spells it the other way round. `{a,b}` is then the word it was
	// written as, everywhere a brace would otherwise be read: a command's
	// arguments and a redirection's target alike.
	//
	// Stored as the negative so that the zero value is a shell that expands
	// braces, which is what every shell that has them does at startup. It is
	// a run-time switch and Semantics.BraceExpansion is the dialect's answer
	// to whether this shell has braces at all; a shell whose braces do not
	// expand never reads this, and a dialect that does not declare the option
	// has no way to move it (#1856).
	noBraceExpand bool
	// braceName arms the word about to be expanded as one of the names a
	// brace fan made, for the one question whose answer depends on that: an
	// alternative that came to nothing is a field in two of the four columns
	// that have braces. It is spent by the expansion it arms, so an operand
	// word nested inside the name is not read as a name of its own. See
	// interp/braceemptyalt.go.
	braceName bool
	// braceFieldRoute says the word being brace-expanded is a *field* the
	// word already came to, rebuilt as spans, rather than the word the parse
	// cut. The brace machinery is the same either way; what changes is which
	// runs of it are syntax, since there is nothing left to expand. See
	// interp/bracefields.go.
	braceFieldRoute bool
	// braceStopsGlob says the span being expanded stands behind a `{` the
	// script wrote unquoted, in the one column where that takes the match
	// away from a `*` or a `[` the expansion produces. Per span rather than
	// per word, because what stands in *front* of the brace still matches,
	// and saved and restored around each word so that a substitution's own
	// words are read on their own terms. See interp/braceglobstop.go.
	braceStopsGlob bool
	// tildeGlobClassWord says the word being expanded into fields carries a
	// `~(K)` group, which is what makes a written `\d` in it a class escape
	// rather than the letter. Per word rather than per span, for the reason
	// tildeGlobClasses gives: *where* the group stands is the matcher's
	// question, and all this decides is which words keep the backslash at
	// all. Saved and restored around each word, like braceStopsGlob beside
	// it. See interp/kshclassescape.go.
	tildeGlobClassWord bool

	// globSuspended is pathname expansion switched off for one nested
	// expansion, from the inside: the contexts where a word substitutes as
	// *text* rather than as a pattern — an arithmetic operand, and a `:-`
	// word in a position that has no matching.
	//
	// Separate from noglob rather than borrowing it, because that one is
	// observable: `$-` reports the option, and a runner that flipped it for
	// the length of an expansion answered for it while it was flipped.
	globSuspended bool
	// globUnsorted says the expansion running right now asked for the order
	// the directory itself gave, which is one value of the dialect's sort
	// parameter — see Semantics.SortOrderVariable. It reaches the listing
	// rather than the result because a sort destroys that order and nothing
	// can recover it: a walk that sorted each level and then "unsorted" the
	// answer would be inventing one.
	//
	// Held on the Runner for the length of one glob, the way globSuspended
	// is, because the listing is several calls below the walk and threading
	// a flag through every one of them would put the question to callers
	// that have nothing to do with it.
	globUnsorted bool
	// globNumeric is the `n` qualifier of the expansion running right now,
	// held for the length of one glob as globUnsorted is. It is the
	// pattern's and not the option's: globSortsNumerically is left alone
	// so that code a qualifier runs reads, sets and globs by the shell's
	// own option. See Runner.globMatchOrder.
	globNumeric globNumeric

	// matchOptions is the run-time pattern behaviors a dialect's builtin has
	// switched on, one bit per MatchOption. A plain value so a subshell's
	// clone carries the state and its changes stay its own.
	//
	// Its width is matchOptionBits, which is checked where the options are
	// declared: it was a uint8 holding exactly eight of them, so the ninth
	// shifted off the end and read as off however it was set. Nothing failed
	// — the dialect turned it on, `shopt -p` reported it off, and the
	// behavior behind it never ran (#1862).
	matchOptions matchOptionSet

	// ignoredNamesLive says something has *assigned* the parameter named by
	// Semantics.IgnoredNamesVariable, which is what makes its patterns reach
	// a pathname expansion at all.
	//
	// A state rather than a lookup, because the parameter's own value does
	// not say it: a value arriving from the environment is carried, is
	// readable, and is not read — measured, `env GLOBIGNORE='*.txt' bash -c
	// 'echo *'` lists the `.txt` files. Assigning the parameter its own
	// value is what starts it, and unsetting it is what stops it. A plain
	// value, so a subshell carries the state its parent had and its own
	// assignments stay its own.
	ignoredNamesLive bool

	// pipefail is `set -o pipefail`: a pipeline reports its last *failing*
	// element instead of its last one. Not every dialect has the option, so
	// the field is only ever set through an axis.
	pipefail bool

	// pipefailRaised says the statement just run reported a failure that only
	// pipefail produced — its last element succeeded and an earlier one did
	// not. Kept because one shell's `set -e` does not count that as a failure
	// worth stopping for, which is a question only askable about this exact
	// case.
	//
	// Set for every pipeline, not only failing ones, so a stale yes cannot
	// outlive the statement that earned it.
	pipefailRaised bool
	// declaring names commands whose `name=value` arguments are assignments,
	// beyond the ones the core already knows. A dialect adds its own.
	declaring map[string]bool
	// precommands names the words that may stand in front of a command and
	// are read before its words are matched against the filesystem. A
	// dialect adds its own and the core has none — see precommand.go.
	precommands map[string]PrecommandModifier
	// commandWordModifiers names the words behind which the *next* written
	// word is still the one naming the command. A dialect adds its own and
	// the core has none — see interp/equalscontextposition.go.
	commandWordModifiers map[string]bool
	// outsideTheEqualsContext is armed by the caller of a word that stands
	// where an assignment's value's tildes do not reach, and is spent by the
	// word pipeline. See interp/equalscontextposition.go.
	outsideTheEqualsContext bool
	// equalsTildeBuiltins names the builtins whose arguments' first `=`
	// opens a tilde context, and equalsTildeContext is armed for one such
	// argument. See interp/equalstildebuiltins.go.
	equalsTildeBuiltins map[string]bool
	// equalsTildeMemoName and equalsTildeMemo are the table's answer for
	// the name it was last asked about; see equalsOpensATildeContextFor.
	equalsTildeMemoName string
	equalsTildeMemo     bool
	equalsTildeMemoSet  bool
	// modifierMemoName and modifierMemo are whether the word last asked
	// about is a modifier; see modifierWord.
	modifierMemoName   string
	modifierMemo       bool
	modifierMemoSet    bool
	equalsTildeContext bool
	// pipeStatus is what the last pipeline's elements reported, and
	// pipeStatusName is what the dialect calls it. The record is only kept
	// when a dialect has named it, because nothing else can read it.
	pipeStatus     []int
	pipeStatusName string
	// pipeStatusLocal is the record's name while a local of it stands with
	// the producer aside, where the dialect says such a local is written —
	// see ProducedDeclaration.LocalArrayTakesTheRecord.
	pipeStatusLocal string
	// bound is this runner's methods as function values, made once. See
	// boundMethods.
	bound boundMethods
	// plainScratch holds a plain word's one field between its expansion and
	// argv, so that a command line of plain words builds no slice per word.
	// See simple, which is the only reader.
	plainScratch [1]string
	// plainBuiltins counts the commands plainBuiltinCommand ran itself, so a
	// test can show the route is reached. See interp/plainbuiltin.go.
	plainBuiltins int
	// plainDeclarationLines counts the declaration lines among them. See
	// plainDeclarationName.
	plainDeclarationLines int
	// plainValuedDeclarationLines counts the ones with a `name=$param`
	// operand. See paramValuedOperand.
	plainValuedDeclarationLines int
	// beforePrelude is the status pair as it stood when a prelude began,
	// put back when it ends. See SourcingPrelude.
	beforePrelude keptStatus
	// engineOwnedPrefix is the prefix a dialect keeps its *own* state under,
	// in the parameter tables because that is what a subshell copies. No
	// listing a script can reach walks past it — see engineowned.go.
	engineOwnedPrefix string
	// conditionAnswers is the conditional operators a dialect has said what
	// it means by, keyed by the operator as it is written — see
	// conditionanswer.go. Empty in the core, which has the grammar for none
	// of them.
	conditionAnswers map[string]ConditionAnswer
	// regexMatchName is what the dialect calls the record of what the last
	// `=~` captured. With no name, nothing is recorded — see regexmatch.go.
	regexMatchName string
	// regexCaptureReport is whether a `=~` also reports what it matched
	// through the parameters a reporting pattern fills. Off unless a dialect
	// asks — see regexmatch.go.
	regexCaptureReport bool
	// shellOptsName is what the dialect calls the variable holding the long
	// names of the `set -o` options that are on. With no name there is no
	// such variable and nothing is seeded from the environment — see
	// shellopts.go.
	shellOptsName string
	// optionLists are every produced, readonly variable bound to an option
	// namespace, the core's included. A dialect may have a second table the
	// core knows nothing about; see Runner.SetOptionList.
	optionLists []optionList
	// unsetRefused names refuse `unset` and nothing else — see
	// Runner.RefuseUnset.
	unsetRefused map[string]bool
	// tableFrozenByKey names produced associations whose elements are frozen
	// while the table itself is not — see
	// Runner.MarkProducedTableFrozenByKey.
	tableFrozenByKey map[string]bool
	// freezing is the names the declaration now running is assigning to as
	// operands, and freezeAfter is the ones whose `-r` is waiting for those
	// assignments to land. `declare -ar A=(x y)` carries the value and the
	// attribute in one command, so the attribute cannot be what refuses the
	// value — see markReadonly and applyDeferredFreeze.
	freezing    map[string]bool
	freezeAfter []string
	// declarationArgvLen is how long the current declaration's word list is,
	// so that a builtin can map its own operands back onto it. Zero where no
	// declaration is running. See Runner.tieOperandIsAnArrayLiteral.
	declarationArgvLen int
	// literalOperands is the subset of those names whose operand is an
	// *array literal* rather than a plain word. The declaration builtin
	// cannot see the shape for itself — the parser keeps the assignment
	// apart and hands the utility the bare name — and one dialect refuses a
	// type letter over exactly that shape. See
	// Semantics.TypeLetterAndAnArrayLiteralIsAnInconsistentType.
	literalOperands map[string]bool
	// assignmentWordsOf is the declaration now running, in the column that
	// stores an operand written as an assignment ahead of the utility, and nil
	// everywhere else. A refusal of a name one of its words was written to
	// assign is the shell's and not the utility's, even where this engine
	// leaves the store to the utility. Kept as the command rather than as the
	// names, because only a refusal reads it and every declaration would pay
	// for a set. See Runner.operandWrittenAsAnAssignment (#7188).
	assignmentWordsOf *syntax.SimpleCmd
	// operandsOverANonArray is the subset of literalOperands whose name was
	// not an array and carried an attribute a re-creation drops *before* the
	// line ran, on a line writing no type letter of its own — read by
	// Runner.arrayLiteralStartsTheNameOver once the utility has run, by which
	// time the name may be an array the line's own `-a` made. See
	// interp/operandrecreates.go.
	operandsOverANonArray map[string]bool
	// compoundOperands is the narrower subset whose operand is a *compound*
	// literal — `c=(a=1)`, whose items are assignments — rather than an
	// element list. Both spellings are parenthesized and both answer
	// syntax.Assign.IsArray, so literalOperands above cannot tell them
	// apart, and one builtin's refusal turns on exactly the difference: a
	// compound may not be exported and an index array may. See
	// Runner.exportRefusesACompound.
	compoundOperands map[string]bool
	// exportPassesOverCompounds is set while an `export` line is stored ahead
	// of the utility that refuses its compound operands: the store passes
	// over those names, and the operand store behind it performs them. Read
	// and cleared by the first `export` to run. See
	// interp/declarationstoredahead.go (#8064).
	exportPassesOverCompounds bool
	// compoundOperandUnset is, for each of those names, whether it held no
	// value when the command started. The declaration's own letters can give
	// it one before the operand lands — `typeset -C c=(a=1)` marks the name
	// a compound as it reads the letter — so the state a freeze is judged
	// against has to be recorded in front of the builtin rather than read
	// back after it. See interp/frozencompoundbody.go.
	compoundOperandUnset map[string]bool
	// heldListing is a `-p` listing this command is keeping back until its
	// own operand assignments have landed — see interp/declareprintoperand.go,
	// and Runner.assignOperands for why those run after the builtin at all.
	heldListing heldListing
	// heldTrace is this command's own `set -x` line, kept back until the
	// compound-variable operand that stands in front of it has been
	// performed — see interp/compoundoperandorder.go.
	heldTrace heldTrace
	// openTrace is an assignment list's trace line while it is being written
	// a word at a time, in the dialect that writes it so. See
	// interp/xtraceopenline.go.
	openTrace *openTraceLine
	// heldPrefix is a prefix's trace line that stopped short, written only
	// if the shell stops. See interp/xtraceprefixasitgoes.go.
	heldPrefix heldPrefixTrace
	// prefixLineForTheOperand is a prefix's trace line the walk ahead of a
	// declaration's operand left open for that operand. See
	// interp/prefixoperandline.go.
	prefixLineForTheOperand *prefixLineAheadOfTheOperand
	// redirsOpenedAhead is the redirections a declaration's first assignment
	// operand opened, and traceAheadTo the stream the trace had before they
	// did, which a clone keeps. See interp/declarationredirsahead.go.
	redirsOpenedAhead *redirectionsOpenedAhead
	traceAheadTo      io.Writer
	// storingATakenBackPrefix is set while a command's assignment prefix that
	// the command's end takes back is being stored. See
	// Runner.storePrefixQuietlyIfTakenBack.
	storingATakenBackPrefix bool
	// storingAKeptOwnLocalPrefix is set while a prefix kept over a `function`
	// body's own local is stored. See Runner.prefixToTheCallsOwnLocal.
	storingAKeptOwnLocalPrefix bool
	// declarationOperands is where in the command's expanded words the
	// `name=value` operands stand — the positions the expansion routed
	// through Runner.expandAssignArg rather than through word expansion.
	//
	// Kept rather than re-derived, because `set -x` asks the same question
	// again and an expanded string cannot answer it: `typeset "x=a b"` and
	// `n=x; typeset $n=1` both come to a word with an `=` in it and neither
	// was read as an assignment. Set for the length of one simple command
	// and restored behind it, so a command inside this one's expansion
	// answers for itself. See interp/xtracedeclaration.go.
	declarationOperands []int
	// declarationArgv is the argv declarationOperands indexes, kept beside
	// it so an operand's text can be matched to its word. See
	// Runner.operandWasAnAssignmentWord.
	declarationArgv []string
	// arrayOperands is this command's `name=( … )` operands, each with the
	// position of the bare name it leaves in argv and, while tracing, the
	// element list expanded ahead of the command's own line. Set for the
	// length of one simple command and restored behind it, for the reason
	// declarationOperands is. See interp/xtracearrayoperand.go.
	arrayOperands []arrayOperand
	// operandsTracedInTurn says this command's declaration operands wrote
	// their trace lines as they were held, so the command's own line does not
	// write them again. See interp/declarationinturn.go.
	operandsTracedInTurn bool
	// emptyKeyWarningsOwed is how many stores under a table's empty key were
	// held ahead of the utility and warned about there, so the real store the
	// utility makes is not warned about a second time. See
	// Runner.warnEmptyTableKeyTraced.
	emptyKeyWarningsOwed int
	// holdingAnOperand is set while an operand's store is being made ahead
	// of the utility, so that store's own warning is written and not
	// counted against what is owed.
	holdingAnOperand bool
	// lexedSubscriptOperands is this command's operands whose brackets the
	// **parser** read — `unset a[$k]`, where the `[` and the `]` stood
	// outside every quoting construct, so the subscript between them was a
	// word and was expanded once before the builtin saw anything.
	//
	// The texts rather than the positions, because an operand reaches a
	// builtin as a string and the argv slot it stood in does not survive
	// the option scan and the name filtering in front of it. A command that
	// writes one operand both ways in a single call — `unset a[$k]
	// "a[$k]"` — is the one place the two could be confused, and nothing in
	// the panel spells that.
	//
	// Set for the length of one simple command and restored behind it, for
	// the reason declarationOperands is. See Runner.operandSubscriptText,
	// which is the one reader: a lexed subscript has already been expanded
	// and is not expanded a second time.
	lexedSubscriptOperands []string
	// sourceClosedSubscriptOperands is this command's `name[sub]=value`
	// operands whose subscript the **source** closed — the word carried one
	// unquoted `[` and one unquoted `]` with the operator right behind it, so
	// the parser knew where the key ended before anything was expanded.
	//
	// The name half of the operand, without its value: that is what the
	// reader is given, and the value is not part of the question.
	//
	// It exists because two spellings that are one string by the time a
	// builtin sees them are not one declaration. `declare m['foo[bar']=v` and
	// `declare m[foo[bar]=v` both arrive as `m[foo[bar]=v`, and bash with
	// `shopt -s assoc_expand_once` takes the first and refuses the second.
	// See Runner.subscriptClosedInTheSource and wordSubscriptIsSourceClosed.
	//
	// Set for the length of one simple command and restored behind it, for
	// the reason declarationOperands is.
	sourceClosedSubscriptOperands []string
	// retypingFrozen is the one name a frozen-scalar retype is under way for.
	// See the method of the same name for why it is a field.
	retypingFrozen string
	// heldFreeze is the assignment to a frozen name whose refusal waits for
	// its store, and the name it refuses. See interp/frozenorder.go.
	heldFreeze heldFreeze
	// containerByThisLinesLetter holds the frozen scalars a declaration's
	// own `-a` or `-A` letter has just made containers. The letter lands
	// when the builtin runs and the operand's literal is stored after it, by
	// assignOperands, so it lives as long as literalOperands does: one
	// simple command, restored behind it. See Runner.frozenScalarRetyped.
	containerByThisLinesLetter map[string]bool
	// floatLetterByThisLine holds the names a declaration's own float letter
	// has just arrived on, for the same lifetime and the same reason: the
	// operand's literal is stored after the letter, and what it places is
	// standing when the letter arrives. See Runner.keyedFloatElementListed.
	floatLetterByThisLine map[string]bool
	// badNameWordedAs is the builtin whose bad-name *sentence* a declaration
	// now in progress borrows, while still naming itself. Empty is the
	// ordinary case. See Diagnostics.ExportLetterTakesExportsBadName.
	badNameWordedAs string
	// dottedOperandRefusedByALetter is set while a declaration carrying the
	// export or reference letter is checking its operands, which is where a
	// name with a dot in it stops being a name. Its own flag rather than an
	// argument for badNameWordedAs's reason: the check runs inside
	// Runner.builtinNames, several calls below the loop that read the
	// letters. See Runner.dottedBuiltinName for the measurement.
	dottedOperandRefusedByALetter bool
	// dottedOperandRefusedWithAValue is the reference letter's half of that:
	// a dotted operand is not a name to it even carrying a value, where the
	// export letter's operand with a value is a store, and meets its parent
	// first. See Runner.refuseAnOperandWithNoParent.
	dottedOperandRefusedWithAValue bool
	// namespaceMovedOperands holds the operands a declaration in a namespace
	// body moved into the namespace, which the two refusals above do not
	// reach: the script wrote a plain name. See
	// Runner.namespaceDeclarationOperands.
	namespaceMovedOperands map[string]bool
	// indexedLetterHere is the subset of those names whose declaration also
	// carried the *indexed* container letter — `typeset -a a=([5]=q)` and not
	// `typeset -a a` followed by the assignment on the next line.
	//
	// It is the letter's presence on the same command that matters and not the
	// attribute it leaves behind, which is measurable rather than a guess:
	// ksh93u+ answers `typeset -A a=([5]=q)` for `typeset -a a; a=([5]=q)`,
	// for `a=(x y); a=([5]=q)` and for `a[0]=x; a=([5]=q)` — every route
	// where the name is already an indexed array — and `typeset -a a=([5]=q)`
	// for the one command carrying both. `typeset -a a=([1+1]=q)` is
	// `typeset -a a=([2]=q)` there, so the letter puts the subscript back to
	// being an *expression* rather than only changing the letter listed. See
	// Runner.literalSubscriptIsAKey.
	indexedLetterHere map[string]bool
	// tableLetterHere is the same record for the *table* letter — `typeset -A
	// m=(alpha one)` and not `typeset -A m` followed by the assignment on the
	// next line.
	//
	// One dialect needs the distinction and nothing else does: a literal of
	// bare words onto a table is refused there where the letter is on the same
	// command, and *converts* the name to an index array where it is not.
	// Measured 2026-09-13, with `typeset -A m=([a]=1)` in front of it,
	// `typeset -A m=(x y)` is `cannot append index array to associative array
	// m` and `m=(x y)` lists `typeset -a m=(x y)`. See
	// Semantics.BareElementsInATableLiteralEndTheScript.
	tableLetterHere map[string]bool
	// globalLetterHere is the same record for the `-g` letter — the names a
	// declaration wrote it over, for the operand assignments that run after
	// the builtin has returned. See interp/globaloperand.go, where the
	// measurement is; the letter's rule for a *scalar* is asked at the store
	// instead, in setGlobalVar, and needs no record because the declaration
	// itself does that write.
	globalLetterHere map[string]bool
	// integerBase is the base an integer name renders in — `typeset -i16 h`
	// makes 255 read back as `16#ff`. A property of the name like the
	// attribute itself, and consulted by every store afterwards rather than
	// by the declaration that named it. Absent, or 10, or a base the dialect
	// has no digits for, all mean plain decimal. Written only through
	// setIntegerBase, which records the name in integerBaseNames: see
	// interp/integerbasenames.go.
	integerBase      map[string]int
	integerBaseNames nameFilter
	// floatPrecision is how many decimal places a float name renders in —
	// `typeset -F 3 x=1.5` makes it read back as `1.500`. Presence is the
	// attribute itself, the way the table is for an associative array: a
	// name in here is a float and a name that is not is not, so there is no
	// second map saying which. The value is the precision the letter named,
	// and zero is the letter with no number after it — which is ten, the
	// default both shells with the attribute print, rather than no places at
	// all. Measured 2026-09-07: `typeset -F x=1.5` is `1.5000000000`.
	floatPrecision map[string]int
	// floatExact is the number behind the rendering, for the float names
	// that have one. The rendering is what is stored — `${#f}` counts its
	// characters and a child is told it — and the letters decide only how it
	// is written, so a `-E3` name still holds every digit it was assigned
	// and a later `-F` writes them. See interp/floatformat.go, where the
	// measurements and the one place the record is dropped are.
	floatExact map[string]storedFloat
	// arrivingFloat is the number an arithmetic store is about to hand the
	// ordinary store as characters, for the one call it takes to get there.
	//
	// One slot and not an entry in floatExact, because the two say different
	// things: floatExact describes the characters the name **is holding**,
	// and this describes the characters it is **being given**. Keyed on both
	// the name and the text and cleared as soon as the store has run, so
	// that an ordinary assignment of the same characters is read as
	// characters — `typeset -F1 f=3.14159265358979; f=3.1` really is three
	// tenths. See interp/floatformat.go and #4662.
	arrivingFloat *arrivingFloat
	// fieldWidth is the width attribute a name carries — `typeset -L 5 s`
	// and its two neighbors. Presence is the attribute, the way it is for
	// floatPrecision; see fieldwidth.go, which holds the measurements and
	// the rule.
	fieldWidth map[string]fieldWidth
	// capitalized is the third of them — `declare -c`, which one dialect has
	// and does not advertise: its own usage line omits the letter. It is the
	// same shape as the other two and belongs to the same family rather than
	// beside it, which is what caseLettersCancel says out loud.
	capitalized map[string]bool
	// localMarked names a parameter a *call* opened, which the shell reports
	// as local without there being a function scope holding it. It is what
	// localCell cannot see: a produced parameter is registered and taken away
	// again by the code running the call rather than by entering and leaving
	// a scope, so the fact the shell states about it has to be stated too.
	// See Runner.MarkLocal.
	localMarked map[string]bool
	// shellOwn names the parameters the shell provides itself, for the ones
	// that hold an ordinary stored value and so look like a script's. See
	// interp/shellownparameter.go, and ParameterAttributes.Provided, which
	// is what reads it.
	shellOwn map[string]bool
	// shellOwnWhileSet is the names the shell owns only while they hold a
	// value — see MarkShellOwnParameterWhileSet. Written at setup and never
	// again, so a subshell shares it.
	shellOwnWhileSet map[string]bool
	// condFinishing says the `[[ ]]` being evaluated has met an arithmetic
	// failure, or an operand that would not expand, and is running to its
	// end before the line is abandoned. See
	// Semantics.ConditionFinishesAfterAFailure.
	condFinishing bool
	// condArithWhileFinishing says an arithmetic comparison in the `[[ ]]`
	// being evaluated failed, or was read after a failure. Either keeps the
	// failure from being ended. See Semantics.SubscriptedSetTestEndsTheFinish.
	condArithWhileFinishing bool

	// finishedConditionAbandoned says the line being abandoned was ended by
	// such a condition, which one dialect's `&&` reads. See
	// Semantics.AndAfterAFinishedConditionFails.
	finishedConditionAbandoned bool
	// localKeepsOuter is the names whose valueless local holds the outer
	// value. Written at setup and never again, so a subshell shares it. See
	// MarkLocalKeepsTheOuterValue.
	localKeepsOuter map[string]bool
	// emptyShadows counts the declaration operands that made a local over a
	// name with nothing to shadow, so a test can show the route is reached.
	// See emptyshadow.go.
	emptyShadows int
	// plainScalarShadows counts the `local` operands that made a local over
	// a name an enclosing scope bound to a plain scalar, through the same
	// route. See declareOverAPlainScalar.
	plainScalarShadows int
	// emptyReturns counts the names a scope's return put back through the
	// one step an empty shadow over a still-plain name needs, so a test can
	// show that route is reached. See emptyshadow.go.
	emptyReturns int
	// unreadHolds counts the declaration operands stored in turn that were
	// not held, because nothing behind them could read the hold, so a test
	// can show that route is reached. See interp/unreadoperandhold.go.
	unreadHolds int
	// plainLineOperands counts the declaration operands a plain line's route
	// declared without the utility's line setup, so a test can show that route
	// is reached. See interp/plainline.go.
	plainLineOperands int
	// heldSubscriptFailure, where it is set, receives the sentence about a
	// subscript that would not evaluate in place of the shell writing it, for
	// the one caller that words it as its own. See testIsSetSubscriptFailed.
	heldSubscriptFailure *string
	// patternPolicyRouted counts the matches whose setup read the pattern's
	// text facts from its family rather than scanning it, so a test can show
	// that route is reached. See interp/patternpolicy.go.
	patternPolicyRouted int
	// plainKeyReads counts the keys a subscript of one bare `$name` came to by
	// a single read, so a test can show that route is reached. See
	// interp/plainkey.go.
	plainKeyReads int
	// plainQuotedPatterns counts the condition pattern operands compared as
	// the literal they are, so a test can show that route is reached. See
	// interp/plainquotedpattern.go.
	plainQuotedPatterns int
	// plainArithReads counts the expansions inside arithmetic read by a plain
	// read rather than the full road, so a test can show that route is
	// reached. See interp/plainarithspan.go.
	plainArithReads int
	// envNotAdopted names the parameters whose entry in the environment this
	// shell **did not take over**: the value is the shell's own, the entry
	// goes to a child as it arrived, and the export the environment brought
	// stays off the parameter. See Runner.MarkEnvironmentEntryNotAdopted,
	// which is where the measurement is.
	envNotAdopted map[string]bool
	// envCopyHeld is the value a child is still handed for an exported name
	// whose stores since were ones that leave the environment's copy behind
	// — OPTARG and OPTIND as `getopts` writes them, in the dialect that does.
	// Any other store takes the entry away. See
	// Runner.getoptsFillOwnParameter (#6475).
	envCopyHeld map[string]heldEnvCopy
	// evalContexts is what the shell is currently inside, innermost last,
	// with the route's own entry left out — see interp/evalcontext.go, and
	// Runner.EvalContextStack, which puts it back.
	evalContexts []EvalContext
	// nextBodyContext is a context a dialect asked to stand over the next
	// function body to open, and nextBodyContextSet whether one is waiting.
	// See CallNextBodyAs.
	nextBodyContext    EvalContext
	nextBodyContextSet bool
	// notShellOwn names the produced parameters that are **not** the shell's
	// own, which is the one case ParameterAttributes.Provided gets wrong by
	// deriving it from a shape. See interp/shellownparameter.go.
	notShellOwn map[string]bool
	// scopeFixed names the parameters whose binding the shell holds itself,
	// so that a declaration asking to move one into a function's scope is
	// refused. Only one word in the panel asks for that — see
	// interp/parameterscopefixed.go, which has the measured set, and
	// interp/privatescope.go for the word. Not shellOwn above: `unset` takes
	// a name out of that one and leaves this one alone, and the two sets are
	// not the same names anyway.
	scopeFixed map[string]bool
	// kindFixed names the parameters the shell holds in a slot of a fixed
	// kind, against the set of kinds that slot will take. A declaration
	// whose kind letter would leave the name anything else is refused. See
	// interp/parameterkindfixed.go, which is a different table from the one
	// above and says why.
	kindFixed map[string]parameterKinds
	// nameref names the parameters that are **references to another
	// parameter**: the entry is the name — or the name and subscript — that
	// every read, write and `unset` through this one really lands on. See
	// interp/nameref.go, which is the whole of the mechanism.
	//
	// A table rather than a value on a cell for the reason every other
	// attribute here is one: the name is what carries it, so a shadowed
	// binding keeps its own and gets the outer one back on return —
	// nameAttributes carries it through localattributes.go with the rest.
	nameref map[string]string

	// unsetElementThroughAReference says the subscript an `unset` is acting
	// on came from a name reference's target rather than from the script's
	// own operand. See refuseSubscriptOnAScalar, where the two part.
	unsetElementThroughAReference bool
	// hideLetterWritten says the declaration being run wrote the `-h` letter
	// itself, which exempts every name it touches from the rule that a kind
	// change forgets the attribute — the line is writing the attribute, not
	// carrying one over. A flag rather than an argument because the value of
	// `typeset -h v=(a b)` is stored by Runner.assignOperands, which runs
	// after the builtin has returned and has no letters of its own to read.
	// Kept the way Runner.privateDeclarationRan is, and for the same reason.
	// See Runner.watchDeclarationKinds.
	hideLetterWritten bool
	// hideWatching says a bare assignment or a declaration is being run, and
	// hideKindsWatched is the kind each hidden name it has written or named
	// held when it started — only those names, since every store announces
	// the name it writes and a declaration names what it retypes. See
	// Runner.watchHiddenKinds and Runner.watchDeclarationKinds.
	hideWatching     bool
	hideKindsWatched map[string]ParameterKind
	// tied holds the ties `typeset -T` made — see tiedscalar.go — under
	// both of each tie's names, so either half finds it.
	tied map[string]tie
	// declaredTypes holds the type names `typeset -T` registered, in the
	// order they were first written, for the dialect whose `T` letter names
	// a type — see interp/declaretype.go. Names and not definitions: a type
	// is a compound value this engine has no representation for (#2620), so
	// what is kept is the one thing the bare `-T` listing can write back.
	declaredTypes []string
	// mirroring says a tie is already writing the other half, which is what
	// keeps the two mirrors from calling each other forever.
	mirroring bool
	// leavingACountedSlot says the array being stored is a counted slot
	// being made, which a freeze does not refuse. See storeSlotted.
	leavingACountedSlot bool
	// lastSubst is the pattern and replacement `${x:s/l/r/}` last used, which
	// an empty pattern and `${x:&}` both reach for. Shell-wide rather than
	// per parameter — measured: a substitution made on one name is the one an
	// empty pattern on another name reuses, on the same line. A scalar, so a
	// subshell gets its own copy of it with the parent's contents the way
	// every other scalar on this struct does.
	lastSubst lastSubstitution
	// funcs holds defined functions, and funcsGen counts the writes to it:
	// every one goes through setFunc or dropFunc. A clone copies both.
	funcs    map[string]*syntax.FuncDecl
	funcsGen uint64
	// disciplined names every variable a discipline function has ever been
	// defined for, so that the read path can find out there is nothing to
	// run with one map lookup instead of building `name.get` and asking the
	// function table for it. A hint rather than the truth: `unset -f g.get`
	// takes the hook away by taking the function away, and the name left
	// behind here only costs the lookup that then finds nothing. See
	// interp/discipline.go.
	disciplined map[string]bool
	// disciplineRunning is the hooks on the stack right now, by their full
	// `name.event` spelling — the guard that keeps a `.get` which reads its
	// own variable from being a loop. Per event and not per variable,
	// measured: a `.get` that *assigns* its variable does fire that
	// variable's `.set`.
	disciplineRunning map[string]bool
	// disciplineStatus is what the last `.set` or `.append` hook to run
	// returned, and whether one ran at all since the flag was cleared.
	//
	// It exists because a *plain* assignment answers with the hook's status
	// — measured on ksh93u+ 2012-08-01, 2026-09-16, `function s.set { return
	// 5; }; s=1` leaves 5 in `$?` while the assignment itself still happens
	// — and the store that runs the hook is several frames below the command
	// that has to report it. `typeset s=1`, `read s` and `for s in …` all
	// fire the same hook and all report 0 there, which is why the flag is
	// read by the bare-assignment path alone and not by the store.
	//
	// The last hook wins: `a=1 b=2` with a hook on each reports b's, and
	// `b=1 a=2` reports a's. A scalar, so a subshell gets its own copy.
	disciplineStatus    int
	disciplineStatusSet bool
	// askingTheStoreOnly marks a read that is a **set-ness test** rather
	// than a read of a value, so the value's producer is not run for it.
	// See Runner.askTheStoreOnly, where the measurement is. A scalar, and
	// restored by the closure that set it rather than cleared, because a
	// set-ness test can be written inside one — `${x+${y+S}}`.
	askingTheStoreOnly bool
	// askingWhetherSet is the name `${+name}` is reading whole, so a
	// produced table of that name answers that it exists without being
	// built. Empty when no such read is under way. See Runner.assocFor.
	askingWhetherSet string
	// The frame a script has pointed the shell's location parameters at, the
	// depth it did so from, and a name written over the top of it. See
	// interp/callstack.go, where all four are documented together.
	selectedFrame     int
	selectedFrameName string
	frameSelected     bool
	frameNamed        bool
	frameSelectedAt   int
	// mathFuncs holds the `functions -M` registrations: names arithmetic may
	// call, each naming a shell function to run. mathOrder is the order they
	// arrived in, because the listing walks it backwards. See mathfunc.go.
	mathFuncs map[string]mathFunc
	// withdrawnMathFuncs are the names a dialect's module selection has taken
	// out of mathFuncs. The registration is kept — see
	// withdrawnmathfunc.go — so putting one back needs nothing remembered
	// elsewhere.
	withdrawnMathFuncs map[string]bool
	mathOrder          []string
	// lastArith is the value of the last arithmetic expression this shell
	// evaluated, anywhere.
	//
	// It exists for one caller — a math function's return value is this and
	// not `REPLY`, which is measured and set out in mathfunc.go — and it is
	// the shell's rather than a call's on purpose: an evaluation from before
	// a registration was made is still what an implementation that evaluates
	// nothing hands back.
	lastArith arithNum
	// arithOutput is the output format the expression being evaluated carries
	// — `$(( [#16] 255 ))` — and nil for an expression with none, which is
	// every expression in every dialect without the construct.
	//
	// Held here rather than passed down because it has to reach a place the
	// value does not: an assignment *inside* the expression stores the
	// formatted text, so `x=5; (( x = [#16] 255 ))` leaves x holding `16#FF`.
	// Set while the expression under the specifier is evaluated and put back
	// afterwards, so nothing leaks into the next evaluation — measured,
	// `echo $(( [#16] 255 )); echo $(( 255 ))` is `16#FF` then `255`.
	arithOutput *syntax.ArithOutput
	// arithValueDepth counts how far inside a *stored value being read again
	// as an expression* this runner is: `x=y; y=5; $((x+1))` is one level in
	// while `y` is being looked up, and zero again once it has been.
	//
	// A field rather than an argument because the re-read goes back through
	// the whole evaluator — a value is an expression and not just a name, so
	// every operand in it is reached through the ordinary walk, which carries
	// no depth of its own. Two callers need it: the bound that stops `x=x`
	// from recurring forever, and Semantics.ArithRecursedNameMustBeSet, which
	// asks whether a name was reached through a value or written in the
	// expression itself.
	arithValueDepth int
	// arithValuesReread counts every stored value read again as an
	// expression, which is the one way an arithmetic expansion whose own
	// text only reads can end up writing: `x='i=7'; i=$((x))`. The plain
	// store (plainstore.go) admits `name=$((expr))` on the strength of the
	// text, and hands the value to the full road when this moved while the
	// value was expanded.
	arithValuesReread uint64
	// plainStoreHandedOn counts the assignments storePlainScalar handed to
	// the full road after expanding them, so a test can say the hand-off is
	// made.
	plainStoreHandedOn int
	// plainArithStores and plainLoopStores count the stores the two routes in
	// interp/plainarithstore.go made, so a test can say they are reached.
	plainArithStores, plainLoopStores int
	// subscriptEvalDepth counts the subscripts being evaluated as expressions
	// outside arithmetic — `${x[sub]}`, `x[sub]=v`, a builtin's `x[sub]`
	// operand — around the expression now being read. With
	// arithSubscriptDepth it says a refused store is a subscript's failure:
	// see Runner.evaluatingASubscript.
	subscriptEvalDepth int
	// arithSubscriptDepth counts how many array subscripts are being
	// evaluated around the expression now being read, so that a name inside
	// the brackets can be answered differently from the same name outside
	// them. One dialect refuses an unset one there; see
	// Semantics.ArithSubscriptNameMustBeSet.
	arithSubscriptDepth int

	// arithValueTopName is the name the expression under evaluation named
	// itself, as against the ones reached through its value. Only the
	// recursion bound reads it, and only one dialect blames that name.
	arithValueTopName string
	// arithValueNames is the chain of names being resolved through their own
	// values right now, innermost last, for the dialect whose bound is a
	// *cycle* rather than a depth — see Semantics.ArithRecursionBound. A name
	// already in it is a loop; a name that is not is followed however long
	// the chain has grown.
	//
	// A slice rather than a set because the chains this reaches are a handful
	// of names deep in every case a script writes, and a slice needs no
	// allocation at all for the overwhelmingly common one: no recursion.
	arithValueNames []string
	// indirection counts how many levels of *text being read again* this
	// runner is inside — an `eval`, a sourced file, a command substitution,
	// or a trap body other than EXIT's. One dialect repeats its trace
	// prefix's first character once per level and the rest do nothing with
	// it; see Runner.tracePrefixDepth and
	// Diagnostics.TracePrefixRepeatsAtIndirection.
	//
	// Not r.depth, which counts function calls: measured, a function call and
	// a subshell add no level and the four above each add one, so they are
	// different questions about different things. The trap body is the one
	// that is not a *route into* re-read text but text a condition reaches
	// for, and it is counted here because it measures the same way — see
	// Runner.enterTrapBody for the probes, and for why EXIT is exempt.
	indirection int
	// indirectionAtTheCopy is what indirection was when this runner was
	// copied off its parent, so the levels above it are the ones this copy
	// entered itself. A substitution's copy counts its own body as one; a
	// subshell's starts with none. See Runner.insideBorrowedText.
	indirectionAtTheCopy int
	// redirListsStanding counts the redirection lists in force right now
	// that this shell will put back as their commands end — so not
	// `exec`'s, which outlive their command, and not the ones a copy was
	// made under, which are where the copy starts from. Nought means the
	// streams are the shell's own. See
	// Runner.runExitTrapWhereTheExitWasWritten.
	redirListsStanding int
	// underRedirs is what the three standard streams and the descriptor
	// table were when the outermost of those lists was applied — what the
	// shell is left with once every one of them is put back. Read only while
	// redirListsStanding is above nought. See
	// Runner.runExitTrapInsideTheExitingCall.
	underRedirs shellUnderRedirs
	// simpleRedirListsStanding is how many of those lists were written on a
	// simple command rather than on a compound one. See
	// Runner.errexitTrapWaitsForACommandToEnd.
	simpleRedirListsStanding int
	// errexitTrapWaitsFor is simpleRedirListsStanding as a `set -e` stop
	// first found it, where the stop's EXIT trap waits for one of those
	// lists to be put back; nought where it has not waited. And
	// errexitTrapWaitsForTheEnd says it has been left to the end of the
	// shell, or of the outermost text, so the statements the stop unwinds
	// through do not run it on the way; errexitTrapParams is the positional
	// list it is to show there, where that is a call's. See
	// Runner.runExitTrapInsideTheStoppingCall.
	errexitTrapWaitsFor       int
	errexitTrapWaitsForTheEnd bool
	errexitTrapParams         *[]string
	// copyWait follows a signal a lone `( … )` aimed at this shell and left
	// waiting, out through the commands holding the copy, and groupsRedirs
	// says the redirections being applied are a brace group's. See
	// copysignalmoment.go.
	copyWait     copyWait
	groupsRedirs bool
	// borrowedFiles counts how deep inside sourced *files* this runner is,
	// which decides whether a prompt's wording applies to what it is running.
	//
	// A file is a file however it was reached: measured 2026-09-11, zsh 5.9.2
	// sourcing a file at a prompt keeps the file's name and the line in every
	// diagnostic from it, where a line typed at that prompt carries neither.
	// Text handed to `eval` is not a file and is not counted here, which is
	// measured the same way — `eval "cd /nope"` at a prompt is located like
	// the prompt in every column that locates it at all. See Runner.AtPrompt
	// and Runner.diag (#2024).
	//
	// Not r.indirection, which counts every kind of re-read including `eval`
	// and a command substitution.
	borrowedFiles int
	// locatedAsWritten turns the prompt's location off for the length of
	// one refusal, which the interactive dialect words as the text it is in
	// does rather than as the prompt does. See Runner.interactiveSubstRefusal.
	locatedAsWritten bool
	// namedAsWritten does the same for the shell's name, where the refusal
	// is in a file and the file's name is what the location starts with.
	namedAsWritten bool
	// evalTextFloor is one more than the number of frames that stood when
	// the innermost `eval` began reading its text, and zero where no `eval`
	// is reading any. It is what tells a line the *evaluated text* holds
	// from a line something the text called holds, for the dialect that
	// gives that text a location of its own — see
	// Diagnostics.LocationNamesTheEvalText.
	//
	// A depth rather than a flag, and a frame count rather than a counter of
	// its own, because `eval` pushes no frame: everything it calls does, so
	// the frames standing above the mark are exactly the function bodies and
	// sourced files between the text and the failure. A function called from
	// evaluated text is named as the function, and the mark comes back into
	// force when it returns, without anything having to be saved and
	// restored at each call.
	//
	// Saved and restored around the read rather than pushed onto a stack:
	// only the innermost is ever asked, and `eval` inside `eval` overwrites
	// the outer mark with an equal one.
	evalTextFloor int
	// evalTextNumbersFromItself says the text that mark stands for starts
	// its own line one rather than sitting at an offset into the caller's
	// numbering — Semantics.EvalTextContinuesTheCallersLines, read once
	// where the offset is settled rather than asked again at every reader.
	//
	// It is the half of the question `$LINENO` needs and the floor alone
	// cannot answer. The floor says the line is in the text; this says
	// whether the line the *function* around it was written on is a
	// comparable origin. It is not, for text numbered from itself: the two
	// numbers are lines of different texts, and subtracting one from the
	// other took the parameter below nought (#4510).
	//
	// Saved and restored beside the floor, for the floor's reasons.
	evalTextNumbersFromItself bool
	// evalOffsetHeld says the line numbering in force is an `eval` text's
	// offset into its caller's — Semantics.EvalTextContinuesTheCallersLines —
	// and evalOuterLineBase is the numbering outside the outermost such text.
	// A trap body numbered from its own first line goes back to that base when
	// it fires in there, as it would anywhere else: measured 2026-12-01, bash
	// 5.3.20 prints `U=2` for a two-line body fired inside `eval` text at the
	// top level, in a function and in an `eval` inside an `eval`, and this
	// shell numbered it on from the `eval`'s line (#7131).
	evalOffsetHeld    bool
	evalOuterLineBase int
	// evalUnits are the texts handed to `eval` that the shell is inside and
	// that are places of their own, each with the number of frames that
	// stood when it was entered. They are not frames — nothing else in the
	// shell counts `eval` as a call — and one dialect lists them among the
	// units it reports on. See CallStackWithEvals.
	evalUnits []evalUnit
	// fileLineOffset is how far the line numbering in force is from the
	// file's own: zero in a file, and the line an `eval` stands on, less one,
	// inside that `eval`'s text where the text numbers its lines from one.
	// See Frame.AbsLine.
	fileLineOffset int
	// borrowed is the stack of text the shell is reading from somewhere
	// other than the file it was handed: a file `.` read, or the string
	// `eval` was given, innermost last.
	//
	// It exists because one dialect names that text in a *run-time*
	// diagnostic and not only in a parse failure — `dash: 3: ./p.sh: NOPE:
	// parameter not set` — and by the time a run-time diagnostic is written
	// the `sourced` value that knew the name is several calls up the Go
	// stack. See Runner.borrowedAtLocation (#1128).
	//
	// A stack rather than a saved-and-restored single value, unlike
	// evalTextFloor above: that one is asked only about the innermost, and
	// this one is the chain a dialect renders. Nothing renders more than the
	// innermost yet, and the stack is still what is kept, because the two
	// answers differ the moment a sourced file sources another and a
	// one-deep record would have to be rebuilt to say so.
	borrowed []borrowedText
	// depth bounds function recursion, because a shell script can recurse
	// and a stack overflow is not a diagnostic anyone can act on.
	depth int
	// funcFloor is the depth this shell body began at, so that "am I inside a
	// function call" can be asked about *this* shell rather than about the
	// process. clone raises it, because a subshell is a shell of its own: it
	// inherits the caller's frames as state but is not running inside them.
	//
	// It exists for one measured question — see tryclause.go — and the
	// measurement is what says a plain copy of depth would be wrong.
	funcFloor int
	// actionIDs numbers this session's actions — see actionid.go. A pointer
	// so that clone shares it rather than copying it: two subshells with
	// counters of their own would hand two different actions the same id, and
	// an id that is not unique is worse than none, because it looks joinable.
	actionIDs *atomic.Uint64
	// trimWhere is the matchWhere a parameter trim matches through, kept
	// here rather than allocated per trim, and trimWhereBusy says one is in
	// use — see Runner.trimWith. A value rather than a pointer, so a
	// clone has its own.
	trimWhere     matchWhere
	trimWhereBusy bool
	// trimBad is the refusal flag a trim holding trimWhere hands the
	// matcher, borrowed with it for the same reason: a `bool` escaping per
	// `${x#pat}` was an allocation a loop paid every time (#6353).
	trimBad bool
	// condWhere and condBad are the same two for a whole-subject match — a
	// condition's pattern, a `case` arm — and condWhereBusy says they are
	// lent out. See Runner.matchPatternChecked: a configuration that matches
	// with the extended operators on built a matchWhere per match (#6423).
	condWhere     matchWhere
	condWhereBusy bool
	condBad       bool
	// askBracketAfterSub is bracketAfterSubPolicy bound to askOwner, made
	// once rather than at every pattern a script matches: a method value
	// that escapes is an allocation, and patternOpts built one per call
	// (#6353). askOwner is the Runner it was bound to, so a Runner copied by
	// value — a clone — binds its own rather than asking through its
	// parent's. See Runner.bracketAfterSubAsker.
	askBracketAfterSub func() BracketPolicy
	askOwner           *Runner
}

// maxDepth bounds nested function calls: the substrate's own ceiling, which
// no script can reach for and none can move.
//
// **It has to sit above the highest bound any dialect starts with**, or the
// ceiling speaks first and that dialect's bound is dead. zsh 5.9.2 starts
// `FUNCNEST` at 500 — measured 2026-09-27, `typeset -i10 FUNCNEST=500` in a
// fresh `zsh -f` — and at 256 this shell answered a runaway with its own
// `too deeply nested` at 256 rather than the refusal the reference writes at
// 500, which is half of what #4905 was filed on.
//
// The number is otherwise arbitrary and is not a measurement of any shell:
// what it guards is the Go stack, and a shell recursion is a handful of Go
// frames, so the room between it and 500 costs nothing until something
// actually runs away. It is still reached by the one case a dialect's
// parameter deliberately does not bound — a negative `FUNCNEST`, which zsh
// answers with a segmentation fault and this shell answers with a sentence.
const maxDepth = 1024

// clone copies the state for a subshell, so nothing it does escapes.
func (r *Runner) clone() *Runner {
	// Before the copy, so parent and subshell share one box for the pipe
	// directory rather than each making its own. See procSubHomeBox: a
	// substitution made only inside a subshell used to leave a directory the
	// parent could not clean up because it had never been told about it.
	r.procSubHomeBox()
	// And before the copy for the same reason, which is the whole of why the
	// box is made here rather than where it is written: a subshell that made
	// its own would record a stop nothing above it could ever read. Made on
	// every clone rather than lazily, so that a script with no subshell in it
	// carries a nil and pays one nil test per command. See scriptStop.
	// And the invented numbers' registry, before the copy for the same reason:
	// a background body must reach the jobs its parent started later.
	if r.inventedJobs == nil {
		r.inventedJobs = &inventedJobRegistry{}
	}
	if r.scriptStop == nil {
		r.scriptStop = &scriptStop{}
	}
	// And the PATH listings, so a subshell's fill leaves what it read where
	// the parent's next fill finds it. Guarded by its own mutex.
	if r.pathListings == nil {
		r.pathListings = &pathListings{}
	}
	// And the kept placeholder, before the copy for the same reason: a body
	// that made its own box would start a spare no other body could take.
	if r.anchorSpares == nil && len(r.ProcessAnchor) > 0 {
		r.anchorSpares = &anchorSpares{}
	}
	// And the stream locks, for the third time the same reason: the field's own
	// comment says they are "shared with every subshell", and they were made
	// lazily — so a shell that had not yet needed one handed the copy a nil and
	// each side then made its own. Two locks over one sink guard nothing, which
	// is how a substitution's body and the shell that named it came to race on a
	// caller's writer with both of them holding a lock. See lockedWriter.
	r.streamLocks()
	// And this runner's place in the fork tree, before the copy for the same
	// reason: the copy's node hangs under it. See fdlineage.go.
	fdNode := r.forkLineage()
	// And the hold on this runner's directory, taken now where it is not
	// held already, because a fork inherits the directory itself and not a
	// name for it — and because the copy may be the thing that removes the
	// directory this runner is in. Only a copy that has moved asks: the
	// shell took its hold at its own `cd`, and a copy that has not moved is
	// where the shell is, so every `$(…)` and `(…)` of an ordinary script
	// opens nothing here. See holdDirectory (#6560).
	if r.copyMoved {
		r.holdDirectory()
	}
	c := *r
	c.fdNode = fdNode
	if !r.inSubshell {
		// What the shell was holding when it made the outermost copy, which
		// a copy inside it inherits. See Runner.copysSelfAimedDeathShows.
		c.statusAtTheCopy = r.status
	}
	c.inSubshell = true
	// Where the parent was when it made the copy, for the dialect that
	// counts a subshell's EXIT trap from there. See Runner.subshellOpenLine.
	c.subshellOpenLine, c.stoppedByAnExitRequest = r.line, false
	// A copy is running its own commands and not the parent's assignment,
	// whatever the parent was doing when it made the copy: `x=$(echo
	// ${q?b})` fails a command's word. See Runner.paramErrorInABareAssignment.
	c.inABareAssignment = false
	// The kept dialect moves are this runner's: a map shared with a clone
	// would be written from two goroutines. See dialectmove.go.
	c.dialectMoves = nil
	// And the printed bodies, for the same reason. See bodytext.go.
	c.bodyTexts = nil
	// And the compounds' pipeline-status answers. See countsKeptForACompound.
	c.pipeCounts = nil
	// A clone is a fork until the one construct that knows otherwise says so,
	// and nothing a fork runs is the shell's last. See unforkedtail.go.
	c.tailCmd, c.tailPipe, c.unforkedSelf, c.slotOneIsTheBody = nil, nil, false, false
	c.tailSubshell = false
	// And the parentheses a copy was forked as are its own: see
	// Runner.parensFork.
	c.parensFork, c.parensTail = nil, nil
	// And the death an EXIT trap is running ahead of is the shell's that runs
	// the trap: a copy made inside the body is not dying of it, and an `exit`
	// it runs is its own. See Runner.exitOverridesTheDeath.
	c.exitTrapDeath = setAsideDeath{}
	c.tailPutsNothingBackOnly, c.listOnTheTail = false, false
	// And a subshell's diagnostics are its own process's in the shells this
	// one is measured against, which no line editor ever hears about. See
	// Runner.BeforeDiagnostic.
	c.BeforeDiagnostic = nil
	c.plainTail, c.tailInALoop = nil, false
	c.pendingPipeJob = nil
	c.traceTo = nil
	c.redirsOpenedAhead = nil
	// A copy's held notices are its own process's, owed at a read it never
	// makes. See lastpipenotice.go.
	c.heldNotices = nil
	// A box of its own, filled from the hook the copy carries. Sharing the
	// shell's would let a subshell copied before the front end wired the hook
	// put its nil back over the front end's the next time it starts a job.
	// See jobEndedHook.
	c.jobEndedHook = nil
	c.inParensBody, c.heldInterruptDeath, c.endedWhereItsSignalLanded = false, false, false
	// And one boundary further from the shell that was started. The flag
	// above cannot answer this: it is already true in a subshell of a
	// subshell, and a dialect that names the count needs to tell those two
	// apart. See Runner.SubshellDepth.
	c.subshellDepth = r.subshellDepth + 1
	// And one more subshell run in place, until the construct that forks
	// says otherwise. See subshellcount.go.
	c.subshellsInPlace = r.subshellsInPlace + 1
	c.subshellCountShown = c.subshellsInPlace
	// And the texts the parent was reading are the parent's. See
	// Runner.insideBorrowedText.
	c.indirectionAtTheCopy = r.indirection
	// And the redirections it was made under are its own streams, which
	// nothing in the copy puts back. See Runner.redirListsStanding.
	c.redirListsStanding = 0
	// And a copy's arrival the parent is holding is the parent's to answer.
	// See copysignalmoment.go.
	c.copyWait, c.groupsRedirs = copyWait{}, false
	// The hold on the working directory crosses, because a subshell of a real
	// shell inherits the *directory* and not a name for it: a fork's cwd is
	// the parent's object, so `mv ../d ../e; (cd .)` works in every shell in
	// the panel. Both sides now hold one descriptor, so neither may close it
	// — see heldDirectory.shared, which is read from more than one goroutine
	// because a pipeline's stages and a process substitution's body run while
	// the shell that cloned them carries on.
	if c.held != nil {
		c.held.shared.Store(true)
	}
	// A new execution unit, so a bare `exit` in it reports a status of the
	// copy's own rather than the one this shell was holding. See
	// interp/unitstatus.go for the rows and for the columns that do not.
	c.unitRanACommand = false
	// A handler a compound's word held is the shell's to run, not a copy's.
	// See headerhandler.go.
	c.handlerAwaitsACommand = false
	// And a copy runs in no shell's place unless the substitution that made
	// it says so. See Runner.runTheShellsHandlersInABody.
	c.substOwner = nil
	// And nothing it has written *itself* yet, which is what one column's
	// element unset turns on: an array this shell has not touched is one it
	// is only looking at, and removing an element of it there takes the whole
	// view with it. Cleared along with the flag, so a context that wants the
	// reading turns it on rather than inheriting it. See
	// Runner.unsetEmptiesAnUnwrittenArray.
	c.subshellWroteArrays, c.arraysAreAView, c.forkedForABackgroundJob = nil, false, false
	c.subshellUnforked = false
	c.startedAChild, c.forkedByAJob, c.childArrivalMark = false, false, 0
	c.isSubstBody, c.redirectedItsOutput = false, false
	// A trace line a command is holding back belongs to the shell holding
	// it: a subshell cloned while one waits — `typeset c=(b=$(echo two))`
	// makes one for the member's value — must not write its parent's line
	// into the middle of the operand it is waiting for. See
	// interp/compoundoperandorder.go.
	c.heldTrace = heldTrace{}
	// And the environment a program's `{name}` store is weighed against is
	// that program's, which a copy is not. See Runner.fdVarEnviron.
	c.fdVarsForTheProgram = nil
	// And a DEBUG firing a command is holding back belongs to the shell
	// holding it, for the reason the trace line above does: the command that
	// held it is this shell's, the flush is this shell's, and a copy running
	// on a goroutine must neither fire it nor append into the array it sits
	// in. See Runner.debugAfterScope.
	c.debugHeld = nil
	// And a list's firing belongs to the shell running the list. A copy is
	// either running a statement of its own — a background job, which fires
	// for its whole list from in there — or an operand whose firing the
	// original already withheld before the clone was made.
	c.sublistFired, c.sublistOperand, c.sublistLine = false, false, 0
	// A subshell body is not running inside the frames the copy inherited.
	c.funcFloor = c.depth
	// And a subshell is not running inside the loop the copy was cloned from:
	// measured, a definition refused inside `( )` inside a `for` names the
	// whole top-level statement and not the loop. See Runner.constructLine.
	c.constructLine = 0
	// A pending process substitution belongs to the command being built in
	// the runner that made it, not to a subshell cloned while it was being
	// built. Carrying them over meant the second `<(…)` of a command cloned
	// the first one's descriptor and then closed it on its way out, so
	// `cat <(echo one) <(echo two)` reported a bad file descriptor for the
	// half it had already opened.
	c.procSubs = nil
	// But the descriptors are still the subshell's to hand on, as a fork's
	// copy of them would be: `f() { cat "$1" | cat; }; f <(echo x)` is `x` in
	// bash 5.3.20. Handed on, never closed — see enclosingProcSubs.
	c.enclosingProcSubs = append(slices.Clone(r.enclosingProcSubs), r.procSubs...)
	// A clone is a fork, and a fork keeps the pipes' reading ends and drops
	// every saved copy. See keptByAFork.
	c.heldNumbers = keptByAFork(r.heldNumbers)
	c.entering = elementEntry{}
	// The positions are in this runner's text, and a clone's body is parsed
	// from its own.
	c.madeFirst = nil
	// And the same for the ones the shell is still holding a descriptor onto.
	// They belong to whichever shell opened them: a subshell must not close
	// its parent's pipe on the way out, nor wait for a body the parent is
	// going to wait for itself. `( exec > >(cat) )` gets its own entry here
	// and joins it at its own end — see endHeldProcSubs.
	c.heldProcSubs = nil
	// The list is made here, on the *parent*, rather than where a body is
	// first deferred: made lazily on whoever needed it first, a pipeline
	// element would have made one of its own and owned it, and joining it at
	// the element's end is the answer this is not.
	if r.bodies == nil {
		r.bodies, r.ownsBodies = &pendingBodies{}, true
	}
	c.bodies = r.bodies
	// bodies is deliberately *not* cleared: a subshell and a pipeline element
	// write into the stream their caller gave them, so an unwaited-for body
	// they started is the caller's to join. A command substitution takes a
	// list of its own — see Runner.collectBodies, which is the one caller
	// that asks for one.
	c.ownsBodies = false
	// The same for a pipeline's earlier elements left running, in the
	// dialect that leaves them: made on the parent so that a subshell's
	// elements are joined where the shell at the top ends. Only there, so
	// the other dialects carry a nil. See strayelements.go.
	if r.strays == nil && r.sem().PipelineEndsWithItsLastElement == Yes {
		r.strays, r.ownsStrays = &strayElements{}, true
	}
	c.strays, c.ownsStrays = r.strays, false
	// And the blocks ksh93 holds of the files a `read` reads, made on the
	// parent so that a subshell's read is the shell's. See
	// countedreadnul.go.
	c.readBuffers = r.readBuffersFor()
	// Every table the clone must own rather than share. One list, in one
	// place, with a test that fails when a new one is added — see
	// clonetables.go for why that is a check rather than a convention.
	c.ownTables(r)
	// A subshell begins with the parent's handled traps back at their
	// defaults — see trapsubshell.go for what crosses and what is only still
	// visible. After ownTables, which is what leaves it free to build the
	// three tables it owns from scratch.
	c.inheritTraps(r)
	// A copy of an unfinished trace line, for the dialect whose trace stream
	// is buffered: the child writes it ahead of its own first line. See
	// interp/xtraceprefixasitgoes.go.
	c.heldPrefix = heldPrefixTrace{}
	c.openTrace = r.prefixLineForAChild()
	if c.openTrace != nil {
		c.openTrace.owner = &c
	}
	return &c
}

// withRedirs applies a compound command's redirections around its body. Every
// compound node carries its own list because a redirection on one applies to
// everything inside it.
//
// A compound command runs in this shell, so this is redirOwnerThisShell. The
// one exception is a `( … )`, which a real shell forks for — see
// Runner.withRedirsOwnedBy, which subshell() calls instead.
func (r *Runner) withRedirs(ctx context.Context, rs []*syntax.Redirect, body func() error) error {
	return r.withRedirsOwnedBy(ctx, rs, redirOwnerThisShell, body)
}

// withRedirsOwnedBy is withRedirs with the owner named.
func (r *Runner) withRedirsOwnedBy(
	ctx context.Context,
	rs []*syntax.Redirect,
	owner redirOwner,
	body func() error,
) error {
	// A redirection is a word, and a word can be `<(cmd)`. So this is the
	// second road into an expansion that opens a pipe, and it has the same
	// rule and the same removal as the first — see scopeProcSubs, which is
	// both. Before the redirections are applied, because applying them is
	// what expands the word.
	defer r.scopeProcSubs()()
	// Whether these are a brace group's, which one dialect's handler for a
	// copy's signal never runs inside. See answerACopyBeforeItsRedirectionsGo.
	aGroups := r.groupsRedirs
	r.groupsRedirs = false
	// Whether this list is the last command's and never put back, read
	// before the body hands the tail on. See
	// Runner.runExitTrapUnderTheLastCommandsRedirections.
	nothingBack := r.putsNothingBackForTheLastList(rs)
	// A compound command's body runs in this shell, so its here-documents
	// expand here — measured, `while read x; do :; done <<END` with a body
	// of `$(( n++ ))` leaves the increment behind in all four shells.
	closers, err := r.applyRedirs(ctx, rs, true, owner)
	defer func() {
		if len(rs) > 0 {
			r.answerACopyBeforeItsRedirectionsGo(ctx, owner == redirOwnerASubshell, aGroups)
		}
		for _, c := range closers {
			_ = c.Close()
		}
	}()
	if err != nil {
		return err
	}
	if r.redirErr {
		if !r.compoundRedirectionIsJudged() {
			// One column writes the diagnostic, leaves 1 behind and calls
			// neither judge — see
			// Semantics.CompoundRedirectionFailureIsJudged. Marked rather
			// than counted, because the failure is already over: the body
			// never ran and there is nothing left for an inherited
			// suspension to cover.
			r.unjudged = true
		}
		// And where the refusal ends the shell, a compound command is
		// one the shell runs itself, except the parentheses. See
		// endsTheShellOverABadTarget.
		r.endsTheShellOverABadTarget(owner == redirOwnerThisShell)
		return nil
	}
	if !nothingBack {
		return body()
	}
	defer r.standNothingBack()()
	if err := body(); err != nil {
		return err
	}
	// The list stays up past the end of the shell, so the EXIT trap is run
	// under it here, before the closers above take it down.
	r.runExitTrapUnderTheLastCommandsRedirections(ctx)
	return nil
}

// Verbose reports `set -v`, for the front end that holds the raw lines.
func (r *Runner) Verbose() bool { return r.verbose }

// ErrExit reports `set -e`, for the front end that has one thing to decide by
// it: a line the parser refused ends the script under the option and only the
// line without it. See syntax.File.Refused.
func (r *Runner) ErrExit() bool { return r.errexit }

// NoExec reports `set -n`: the program is read and never run.
//
// Exported for the front end, which has one thing to decide by it that the
// interpreter cannot — whether to say a remark the parse produced. One shell
// remarks on every backquote substitution it reads and does so only when it
// is not going to execute, so the answer belongs to the place that both holds
// the remarks and knows the option. See interp.RemarkOnlyWhenNotRunning.
func (r *Runner) NoExec() bool { return r.noexec }

// ExitStatus reports the status of the last command.
func (r *Runner) ExitStatus() int { return r.status }

// SetExitStatus sets the status of the last command, which is what `$?`
// reports and what a shell that stops here exits with.
//
// It exists for the things a front end knows about a run that the runner does
// not. A panic caught at a run boundary is one — interp panics on an internal
// bug because it is a library, and the shell around it decides the session
// survives — and the line that panicked has to leave a status behind, or `$?`
// goes on answering for the command before it and `&&` runs on as though
// nothing happened. A line that did not *parse* is the other: it never reaches
// a Runner at all, and where the dialect reads on past it the status has to
// survive into whatever runs next, or out of the shell where nothing does.
func (r *Runner) SetExitStatus(status int) { r.status = status }

// The three streams, resolved. A nil one is empty rather than the process's,
// which the field comments give the reasoning for; these are where that is
// implemented, and the reason they are functions at all.

func (r *Runner) stdout() io.Writer {
	if r.Stdout == nil {
		return io.Discard
	}
	return r.Stdout
}

// stdin is the shell's input, empty where the caller supplied none — the
// reading half of what stdout and stderr do.
func (r *Runner) stdin() io.Reader {
	if r.Stdin == nil {
		return emptyReader{}
	}
	return r.Stdin
}

func (r *Runner) stderr() io.Writer {
	if r.Stderr == nil {
		return io.Discard
	}
	return r.Stderr
}

// emptyReader is a stream with nothing in it, which is what a nil Stdin means.
//
// A type of its own rather than a shared strings.Reader, because these streams
// are read from more than one goroutine — a background job and each half of a
// pipeline read on their own — and a reader with a position in it, however
// certainly at its end, is state two of them would share. This one has none.
type emptyReader struct{}

func (emptyReader) Read([]byte) (int, error) { return 0, io.EOF }

// errf writes a diagnostic to the shell's error stream.
//
// The write error is discarded deliberately: this is already the error path,
// there is nowhere better to report a failure to report, and a shell whose
// stderr is closed should still run the command.
// printf writes to the shell's output stream.
//
// A failed write is recorded rather than returned, because none of the
// builtins writing through here could do anything with it at the site: the
// dispatcher folds it into the command's status once the builtin returns.
// Through the stream guard, which is what makes the shell's own writes safe
// beside the one writer nothing can join — a substitution's body. Two writers on
// one descriptor are serialized by the kernel and a caller's io.Writer has no
// such property, so both parties have to take the same lock or neither is
// covered: the body already did and this did not, which left a locked writer and
// a bare one on one sink. lockWriter is identity for an *os.File and for a stream
// already guarded by this lock, so a shell binary pays nothing and the body's own
// writer is not wrapped twice. See lockedWriter and streamseal.go.
func (r *Runner) printf(format string, args ...any) {
	r.releaseHeldTraceBeforeWriting()
	if n, err := fmt.Fprintf(r.lockedStdout(), format, args...); err != nil {
		r.writeFailedAfter(n, err)
	}
}

func (r *Runner) errf(format string, args ...any) {
	r.releaseHeldTraceBeforeWriting()
	// What this shell writes to its standard error is a diagnostic unless its
	// site says otherwise with noticef — which is the side to err on: a
	// notice taken for a diagnostic costs a row in a widget, a diagnostic
	// taken for a notice is written over the line being edited. See
	// Runner.BeforeDiagnostic (#6085).
	if r.BeforeDiagnostic != nil && !r.diagnosingForTheChild {
		r.BeforeDiagnostic(r.stderr())
	}
	r.writeStderrf(format, args...)
}

// noticef is errf for what this shell writes to its standard error that is
// not a diagnostic: the trace, a job's notices, `select`'s menu and a
// prompt a builtin reads under. Measured 2026-10-05 against zsh 5.9.2 in a
// widget, `sleep 0 &` writes its `[1] pid` straight after the line and the
// trace does the same, where a diagnostic would have had a row of its own.
// See Runner.BeforeDiagnostic.
func (r *Runner) noticef(format string, args ...any) {
	r.releaseHeldTraceBeforeWriting()
	r.writeStderrf(format, args...)
}

// writeStderrf is the write errf and noticef share.
func (r *Runner) writeStderrf(format string, args ...any) {
	if r.printfOut != nil && r.printfOut.hold(fmt.Sprintf(format, args...)) {
		// A `printf` conversion is being formatted, and what it says waits
		// for it: the output in front of it is released first, or the pass
		// is taken back, and only then does this go out. See printfWriter.
		return
	}
	// Guarded for printf's reason above.
	_, _ = fmt.Fprintf(r.lockedStderr(), format, args...)
}

// diagf writes a diagnostic with the dialect's own prefix.
//
// Every message goes through here rather than spelling "sh: " itself, because
// the prefix is the dialect's answer and not this package's: dash, bash, ksh93
// and zsh each name the location differently, and one of them names it not at
// all.
func (r *Runner) diagf(format string, args ...any) {
	r.flushOpenTraceLine()
	r.errf("%s", r.diagLine(format, args...))
}

// diagLine is the text diagf would write, without choosing a stream for it.
//
// Split out because one message in the panel is not always a diagnostic: the
// "not found" `type` and `command -V` report goes to standard output in two of
// the four shells — see Diagnostics.TypeNotFoundOnStdout — and the prefix rule
// is the same wherever it lands.
func (r *Runner) diagLine(format string, args ...any) string {
	return r.diagLineNamed("", format, args...)
}

// diagLineNamed is diagLine with a construct named in the location. See
// Runner.locationPrefixNamed.
func (r *Runner) diagLineNamed(construct, format string, args ...any) string {
	msg := r.visibleDiagnostic(fmt.Sprintf(format, args...))
	if name := r.speaking(); name != "" && r.diag().BuiltinNamesTheShellAlone[name] && !r.locatedDespiteTheShellAlone {
		// A builtin that reports as the shell itself rather than as a line of
		// a script. See Diagnostics.BuiltinNamesTheShellAlone: the name is
		// the basename the shell was invoked by, on every route, and the
		// location the rest of this function would build is written by that
		// builtin nowhere.
		return path.Base(r.invokedAs()) + ": " + strings.TrimPrefix(msg, name+": ")
	}
	if from := r.builtinRenamedFrom; from != "" && r.inBuiltin != "" {
		// A builtin running under another's name: what it says about itself
		// says the name it runs as. See Runner.RunBuiltinAs.
		if rest, cut := strings.CutPrefix(msg, from+": "); cut {
			msg = r.inBuiltin + ": " + rest
		}
	}
	if as := r.builtinSpokenAs; as != "" && r.inBuiltin != "" {
		// A builtin whose complaint names something else where its own
		// name goes, and keeps its own location. See
		// Runner.getoptsSpeaksAsTheScript.
		if rest, cut := strings.CutPrefix(msg, r.inBuiltin+": "); cut {
			msg = as + ": " + rest
		}
	}
	if r.speaker != "" && r.inBuiltin != "" && r.inBuiltin != r.speaker {
		// A builtin the dialect's own function called. The complaint reaches
		// the script as that function's — `pushd /nope` is `pushd: /nope: …`
		// in every shell that has the builtin — so the name the message opens
		// with is *replaced* rather than nested. That `cd` did the work is an
		// implementation detail of this prelude and of no other shell's.
		if rest, cut := strings.CutPrefix(msg, r.inBuiltin+": "); cut {
			msg = r.speaker + ": " + rest
		}
	}
	if name := r.speaking(); name != "" && r.diag().NamesBuiltinInLocation {
		// The builtin's name belongs in exactly one place. Most dialects put it
		// at the front of the message — `cd: /x: no such directory` — and this
		// one puts it in the location instead, so a message that also opens with
		// it would say it twice: `zsh:cd:1: cd: /x: …`.
		//
		// Stripping it here rather than at each of the sixteen sites that write
		// one keeps the rule in a single place, and keeps those messages readable
		// as the sentence every other dialect prints.
		msg = strings.TrimPrefix(msg, name+": ")
	}
	return r.locationPrefixNamed(construct) + msg
}

// lineOf is where a node is in the script, rather than in the string that was
// parsed to reach it. The two differ only inside a command substitution, and
// they differ by however far into the script the substitution was written.
func (r *Runner) lineOf(p syntax.Pos) int {
	if r.linePin != 0 {
		// One dialect names where a trap fired for every line of its body,
		// so the node's own line says nothing.
		return r.linePin
	}
	return int(p.Line) + r.lineBase + r.lineOrigin
}

// lastStatementLine is Runner.enteredLine as a diagnostic may name it: the
// line of the last statement this shell entered, and the first line of the
// input where it has entered none.
//
// A script whose very first statement is the one refused is the row that
// needs the second half — `cat |&` twice and nothing else is `line 1` from a
// file, where the field still stands at zero. It is not a special case in the
// route that writes it, either: `-c` leaves line 1 out of a location in that
// dialect anyway, so the same number produces the bare sentence there and the
// numbered one from a file, which is what was measured.
func (r *Runner) lastStatementLine() int {
	if r.enteredLine == 0 {
		return 1
	}
	return r.enteredLine
}

// builtinIsSpeaking reports whether this diagnostic belongs to a builtin,
// which includes a redirection opened for one. Separate from naming the
// builtin, because the two dialects that ask want different answers for a
// failed redirection: ksh93 counts it as the builtin's and zsh does not.
func (r *Runner) builtinIsSpeaking() bool {
	if byBuiltin, answered := r.prefixValueIsTheBuiltins(); answered {
		// A value in an assignment prefix is being expanded, in the one
		// column that chooses a location shape by which command is speaking.
		// The command decides it rather than what this shell happens to have
		// on the record at the moment the value fails — see
		// interp/prefixfailurelocation.go.
		return byBuiltin
	}
	// A command with no word is the shell opening the files itself, so a
	// failure among them is located as a builtin's — measured 2026-10-15 on
	// ksh93u+ 2012-08-01, a script whose line 2 is each of these (#6655):
	//
	//	>/nonexist/x, x=1 >/nonexist/x       t.sh[2]: /nonexist/x: cannot create …
	//	echo a >/nonexist/x                  t.sh[2]: …
	//	/bin/echo a >/nonexist/x             t.sh: line 2: …
	//	>$((1/0)), <<E with $((1/0)), >&7    t.sh[2]: …
	//
	// and inside a sourced file it is `.[2]:` where a command not found on
	// line 1 of it is `.: line 1:`. The noun is the command having no word:
	// the first two rows differ only in the `echo`, which is a builtin, and
	// the third only in the word being a program. The other dialects locate
	// a builtin's redirection as they locate the shell's (measured on bash,
	// zsh and dash at a prompt, on standard input and in a file), so this
	// moves nothing there.
	return r.speaking() != "" || r.redirectForBuiltin != "" || r.redirectWithNoWord
}

// locationIsInsideEvalText reports whether the line a diagnostic is about was
// read from text `eval` is running rather than from a file or a function body
// below it. See Runner.evalTextFloor.
//
// It counts from the same depth [Runner.locationFile] and
// [Runner.locationIsInsideAFunctionBody] name theirs at, so a message located
// at the call it came from is asked about the frame it is located in and the
// three cannot disagree.
func (r *Runner) locationIsInsideEvalText() bool {
	return r.evalTextFloor > 0 && r.evalTextFloor-1 == len(r.frames)-r.outsideCall
}

// functionLineOrigin is the line a location is measured against, for the
// dialect that counts a function's lines from where the function was written.
//
// The function in force, except where the line is **pinned** — a pin is a
// location that was resolved in some other text, and the origin that goes
// with it is the one that stood when it was taken. See Runner.linePinFuncLine
// (#4758).
func (r *Runner) functionLineOrigin() int {
	if r.linePin != 0 {
		return r.linePinFuncLine
	}
	return r.funcLine
}

// locationIsInsideEvalTextNumberedFromItself is that question and one more:
// the line is in the text, *and* the text starts its own line one rather than
// continuing the caller's. See Runner.evalTextNumbersFromItself.
//
// The pair is what a reader wanting an *origin* asks, rather than the floor
// alone — only a line in the caller's numbering can be measured against a
// line of the caller's file.
func (r *Runner) locationIsInsideEvalTextNumberedFromItself() bool {
	return r.locationIsInsideEvalText() && r.evalTextNumbersFromItself
}

// locationNameAndLine is the pair a location is written from: the name that
// stands where the shell's own would, and the line counted the way that name
// counts it.
//
// Three places a line can be read from, in the order they win. Text `eval`
// is running is named for itself, over both the others. A function body is
// named by the function and the line is the offset from the line the
// function was written on. Everything else is the shell's name, or the file
// the failing line was read from where the dialect names one — the sourced
// file while it runs, and the defining file inside a function called later.
//
// Which of the three applies is the innermost *frame*'s to say and not
// r.inFunc's — see [Runner.locationIsInsideAFunctionBody]. A function that
// sources a file is still the innermost function while the file runs, so
// asking the name gave that dialect's function rule to a line the function
// never contained (#2037).
//
// **One reader, for the diagnostic and for the trace prefix alike**, because
// in the dialect that has both they are the same location. Measured
// 2026-09-12 on zsh 5.9.2: a trace from the second line of a function is
// `+q:2>` where a diagnostic from it is `q:2:`, and a line read from a file
// that function sourced is `+./x_inc:1>` where a second copy of the rule had
// kept the trace on the function. That copy is what wrote `+q:0>` for every
// line of every function and never named a sourced file at all (#2134).
//
// functionCounts is the caller saying whether the function rule applies. A
// diagnostic a *builtin* is speaking is located at the call and never as a
// function — the dialect that names a function in place of a file names the
// builtin there instead, because to the script there is no function to name
// — and no builtin is ever speaking in a trace prefix, so the one caller asks
// and the other does not.
//
// inBody reports that the function rule is what answered, which the two
// callers need for opposite reasons: only that offset can be nought, and only
// the diagnostic leaves a nought out.
func (r *Runner) locationNameAndLine(functionCounts bool) (name string, line int, inBody bool) {
	d := r.diag()
	// lineNow and not line: a `case` subject is expanded before the line
	// advances in one dialect, and a complaint it makes carries that line.
	at := r.lineNow()
	if d.LocationNamesTheEvalText && d.EvalSourceName != "" && r.locationIsInsideEvalText() &&
		!r.evalTextAtAPrompt(false) {
		if r.locationNamesInstead != "" {
			// The override wins over the text's own name too: measured
			// 2026-10-02 on zsh 5.9.2, `FUNCNEST=0; fn() { true }; fn` on
			// line 4 of an `eval` is `fn:4: maximum nested function level
			// reached` and not `(eval):4:`, and the same inside a function's
			// `eval` names the callee at the eval text's own line (#5148).
			return r.locationNamesInstead, at, false
		}
		return d.EvalSourceName, at, false
	}
	if functionCounts && d.LocationNamesTheFunction && r.locationIsInsideAFunctionBody() {
		if r.locationNamesInstead != "" {
			// One message names a function that has not been entered where
			// the one the shell is inside would have gone. See
			// Runner.locationNamesInstead.
			return r.locationNamesInstead, at - r.functionLineOrigin(), true
		}
		return r.inFunc, at - r.functionLineOrigin(), true
	}
	if r.locationNamesInstead != "" {
		// The same override where no function rule applied, so the line
		// stays the caller's rather than becoming an offset into a body the
		// shell never entered — which is exactly what the one message this
		// exists for was measured writing.
		return r.locationNamesInstead, at, false
	}
	name = r.name()
	if r.dotFailureFile != "" {
		// One message names the file it could not open where the script's own
		// name would have gone, and it is asked only where that name is what
		// would be written. See Runner.dotFailureNamesItsOperand.
		return r.dotFailureFile, at, false
	}
	if d.LocationNamesTheCurrentFile && (!r.speaksAsAtAPrompt() || r.namedAsWritten) {
		// locationFile rather than currentFile: a message located at the call
		// it came from is one frame further out than the shell is. At the top
		// level of a script the current file is the script, and under `-c` or
		// standard input there is no file at all — the stack answers the
		// shell's own name for both, so neither route changes here.
		if f := r.locationFile(); f != "" {
			name = f
		}
	}
	return name, at, false
}

// fileLineNow is the line being read counted in the file the shell is
// reading — the `%I` prompt code — where lineNow counts from the start of
// whatever unit the line is in.
//
// A function body's lines are already the file's: r.line is the file's
// numbering and only a location subtracts the function's origin. Text `eval`
// runs is numbered from itself, so it sits at an offset from the line the
// `eval` was written on — and an `eval` inside that text at a further one.
// Measured 2026-10-01 on zsh 5.9.2 over a script file, with `eval` on line 3:
//
//	eval "print -P a:%I"                  a:4    3, then the text's line 1
//	  eval \"print -P b:%I\"              b:5    on the text's line 2
//	  eval \":<newline>print -P c:%I\""   c:7    on its line 3, and line 2
//
// which is the outermost `eval`'s line, plus one, plus how far *past its
// first line* each text in the chain had read. A function called from the
// text pushes a frame and is back in the file's own numbering — `f:8` for a
// body line written on line 8, wherever the call came from.
func (r *Runner) fileLineNow() int {
	line := r.lineNow()
	if !r.locationIsInsideEvalTextNumberedFromItself() {
		return line
	}
	depth := len(r.frames)
	sum := line - 1
	outer := 0
	for i := len(r.borrowed) - 1; i >= 0; i-- {
		b := r.borrowed[i]
		if !b.eval || b.frames != depth {
			break
		}
		outer = b.callerLine
		if i > 0 {
			if p := r.borrowed[i-1]; p.eval && p.frames == depth {
				sum += b.callerLine - 1
			}
		}
	}
	return outer + 1 + sum
}

// lineNow is the line to report or to hand `$LINENO`, which is r.line except
// inside a `case` subject in the one dialect that has not advanced the line to
// the `case` yet — see Semantics.CaseSubjectKeepsThePreviousLine and
// Runner.caseSubjectLine.
//
// The axis is consulted here and nowhere else, which is what keeps it off the
// common path: a `case $- in …` never reads the line and never raises it.
//
// The offer is taken down around the question, so an *unanswered* axis — whose
// refusal is itself a diagnostic, and so comes straight back through this
// function — asks once rather than forever.
func (r *Runner) lineNow() int {
	prev := r.caseSubjectPrev
	if prev == 0 || prev == r.line {
		return r.line
	}
	r.caseSubjectPrev = 0
	yes := r.ask(r.sem().CaseSubjectKeepsThePreviousLine,
		"a `case` subject reading the line of the command before it")
	r.caseSubjectPrev = prev
	if !yes {
		return r.line
	}
	return prev
}

// locationPrefixNamed is what goes in front of a diagnostic: the location
// above, with the builtin that is speaking where this dialect puts one, and
// with a construct named between the shell's name and the line where the
// message belongs to one — `<script>: command substitution: line 2: `.
//
// The construct is a parameter rather than a field on the runner, because it
// is true of one message and not of a stretch of the run: the name rides on
// the shell's the way a speaking builtin's does — see
// Diagnostics.withBuiltinInLocation — and nothing else in the same statement
// is inside the construct. Empty for every message that belongs to the script
// itself, which is nearly all of them. See
// Diagnostics.SubstitutionParseFailureNamesTheConstruct for the one dialect
// that asks for it and for what it is measured against.
func (r *Runner) locationPrefixNamed(construct string) string {
	// A copy, and the dereference is the whole of why: this one moves the
	// style below, and diag hands back the runner's own vector rather than a
	// copy of it. Writing through that pointer would move the style for the
	// rest of the run. See diag, and TestNothingWritesThroughTheDiagnostics.
	d := r.diag().Clone()
	if d.ShellsExitTrapNamesItsFirstLine && r.runningExitTrap != nil && !r.inSubshell {
		// The shell's own EXIT trap names its first line. See the field.
		d.Location = namesEveryLine(d.Location)
		d.BuiltinLocation = namesEveryLine(d.BuiltinLocation)
	}
	if r.locatedByNameAlone {
		// One refusal this dialect locates by name alone, and it reaches
		// here by the route Diagnostics.ParseDiagnostic does not: a body
		// refused when the substitution is *expanded*. Answered the same way
		// there and here — the style is moved rather than the prefix
		// rewritten, so the shell's name, the builtin naming rule and a
		// borrowed text's own name all stay whatever they already were.
		d.Location = LocationNameOnly
	}
	if r.inSubshell && r.Interactive && d.InteractiveSubshellNamesNoLine {
		// A subshell of an interactive shell, located by name alone where
		// the shell names its line. Moved on the copy, so a borrowed text's
		// own location below still answers for itself. See
		// Diagnostics.InteractiveSubshellNamesNoLine.
		d.Location, d.BuiltinLocation = LocationNameOnly, LocationNameOnly
	}
	name, line, inBody := r.locationNameAndLine(r.speaker == "" || r.speakerAtTheCall)
	if construct != "" {
		name += ": " + construct
	}
	if r.locatedWithoutALine && !inBody {
		// Nothing to count, for the same reason the function rule below
		// leaves a nought out: the number this dialect would have written
		// is a line below the first. See Runner.locatedWithoutALine.
		return d.prefixWithoutLine(name, r.inBuiltin)
	}
	if inBody && d.bodyLocationKept {
		// The route's shape stops at the function's door. See
		// Diagnostics.keepBodyLocation.
		d.Location, d.BuiltinLocation = d.bodyLocation, d.bodyBuiltinLocation
	}
	if inBody {
		if line > 0 {
			// No borrowed name here: the function rule is the dialect
			// that names a function in place of a file, and the one
			// dialect that names borrowed text after the location does
			// not have it.
			return d.prefix(name, r.speaking(), r.builtinIsSpeaking(), line)
		}
		// Nothing to count, so nothing is written: `f: ` and not `f:0: `.
		return d.prefixWithoutLine(name, r.speaking())
	}
	if r.speaker != "" {
		line = r.speakerLine
	}
	if d.BorrowedTextRendersTheCallStack && r.callStackHasAComponent(d) {
		// One shell writes every borrowed text it is inside, each with the
		// line that entered the next, and names the innermost where the
		// script's own name would have gone. See
		// Diagnostics.BorrowedTextRendersTheCallStack for the six rows this
		// is read off, and borrowedStack for the chain itself.
		chain, innermost := r.borrowedStack(d, name)
		// prefixAfterTheFirstFrame rather than prefix: the innermost text is
		// not the first thing this shell wrote, so it names line 1 where the
		// shell's own name would have left it out.
		return chain + d.prefixAfterTheFirstFrame(innermost, r.speaking(), r.builtinIsSpeaking(), line)
	}
	if source, ok := r.borrowedNameBefore(d); ok {
		// The fourth arrangement of the same three fields: the name goes
		// between the shell's and the location rather than after it, which
		// is a prefix of its own rather than something to append. See
		// Runner.borrowedNameBefore.
		if b := r.speaking(); b != "" && d.NamesBuiltinInLocation {
			// And a builtin naming itself takes that slot, rather than
			// standing beside the text it was reached through. The same rule
			// the dialect that writes the name *after* the location follows
			// — see Runner.borrowedName and #2532 — measured here on BusyBox
			// v1.37.0, 2026-09-14, with `p.sh` holding `shift -1`:
			//
			//	./s.sh does `. /p.sh`      /s.sh: shift: line 2: Illegal number: -1
			//	the same under `-c`        /bin/ash: shift: line 2: …
			//	./e.sh does eval "shift -1"  /e.sh: shift: line 1: …
			//	an unset parameter in p.sh  /s.sh: /p.sh: line 2: NOPE: …
			//
			// so the file keeps the slot for what the *shell* says and loses
			// it to whatever builtin speaks for itself. The line is the one
			// inside the borrowed text either way.
			source = b
		}
		bd := d.forBorrowed()
		if r.evalTextNamesNoLine() {
			// Located by name alone. See
			// Diagnostics.EvalTextNamesNoLineWhenInteractive.
			bd.Location = LocationNameOnly
		}
		return bd.borrowedPrefix(name, source, line)
	}
	return d.prefix(name, r.speaking(), r.builtinIsSpeaking(), line) + r.borrowedName(d)
}

// evalTextNamesNoLine reports whether the innermost borrowed text is
// `eval`'s, in an interactive shell of the dialect that locates that text by
// name alone. See Diagnostics.EvalTextNamesNoLineWhenInteractive.
func (r *Runner) evalTextNamesNoLine() bool {
	if !r.Interactive || r.Diagnostics == nil || !r.Diagnostics.EvalTextNamesNoLineWhenInteractive {
		return false
	}
	b, ok := r.borrowedAtLocation()
	return ok && b.eval
}

// borrowedText is one level of Runner.borrowed: what the text is called, and
// the line it was entered from.
//
// A named type over `sourced` rather than `sourced` itself, so that the stack
// says what it is a stack *of* — and so that the shape had somewhere to grow
// when the dialect that renders the whole chain arrived (#2461).
type borrowedText struct {
	sourced
	// callerLine is the line, in whatever text was running, that the `.` or
	// the `eval` was written on. It is `r.line` at the moment of the push,
	// which is that number for both — verified against every measured row of
	// Diagnostics.BorrowedTextRendersTheCallStack, including the one where
	// the `.` is inside a function and the line is the function's own.
	callerLine int
	// frames is how many frames stood when it was pushed, which is what says
	// two `eval`s are one inside the other rather than one inside a function
	// the other called. See Runner.fileLineNow.
	frames int
}

// locationFileOrName is the name a diagnostic carries when nothing borrowed
// is in front of it: the file this shell is reading where the dialect names
// one, and the shell's own name otherwise.
//
// The first component of a rendered chain, and the same choice
// locationNameAndLine makes — read from one place rather than two, because a
// parse failure and a run-time failure inside the same sourced file must not
// disagree about what the outermost frame is called.
func (r *Runner) locationFileOrName() string {
	if r.diag().LocationNamesTheCurrentFile {
		if f := r.locationFile(); f != "" {
			return f
		}
	}
	return r.name()
}

// borrowedStack renders the chain of borrowed texts above the innermost one,
// and names the innermost.
//
// The rendering is one shell's and is described on
// [Diagnostics.BorrowedTextRendersTheCallStack]: every component but the last
// is `<name>[<the line in it that entered the next>]: `, and the last is left
// to the caller, which writes a location after it for a run-time failure and
// nothing for a parse failure.
//
// `outer` is the name the diagnostic would have carried on its own — the
// script's path — which is the first component. The names after it are the
// borrowed texts' own, so a chain of two sourced files reads `.[2]` for the
// middle one in the shell that names the builtin rather than the path.
func (r *Runner) borrowedStack(d *Diagnostics, outer string) (chain, inner string) {
	var b strings.Builder
	name := outer
	for i, t := range r.callStackComponents(d) {
		if i == 0 && !d.locationNamesALineAt(t.callerLine) {
			// The outermost component is the shell's own name, and where
			// that name would carry no line neither does the frame: measured
			// 2026-09-12, `ksh -u -c '. ./p.sh'` is `/bin/ksh: .: line 3: …`
			// with no bracket, exactly as its plain `-c` diagnostic is
			// `/bin/ksh: NOPE: parameter not set` with no line. The route's
			// own location showing through rather than a rule about
			// brackets.
			//
			// **And it is the line rather than the route**, which the rows
			// this was first written from could not see: their `.` was on
			// line 1 of the program in every one. The same `.` one line lower
			// is `/bin/ksh[2]: .: line 3: …`, so the question is whether the
			// location names a line *at this line*, and the frames inside
			// keep theirs however small — `/bin/ksh: eval[1]: eval: line 1:`
			// (#2417).
			fmt.Fprintf(&b, "%s: ", name)
		} else {
			fmt.Fprintf(&b, "%s[%d]: ", name, t.callerLine)
		}
		name = t.name
	}
	return b.String(), name
}

// callStackComponent is one entry of the chain borrowedStack renders: what it
// is called and the line, in the entry outside it, that entered it.
type callStackComponent struct {
	name       string
	callerLine int
}

// callStackHasAComponent reports whether there is anything for borrowedStack
// to render.
func (r *Runner) callStackHasAComponent(d *Diagnostics) bool {
	if len(r.borrowed) > 0 {
		return true
	}
	if d.KeywordCallIsACallStackComponent {
		for _, f := range r.frames {
			if f.Keyword {
				return true
			}
		}
	}
	return false
}

// callStackComponents is the borrowed texts, and in the dialect that counts
// them the calls of keyword-defined functions, outermost first.
//
// A borrowed text pushed with k frames standing is inside frames 0 to k-1 and
// outside the rest, so a keyword frame at index j goes in front of every
// borrowed text pushed with more than j frames. See
// Diagnostics.KeywordCallIsACallStackComponent.
func (r *Runner) callStackComponents(d *Diagnostics) []callStackComponent {
	var out []callStackComponent
	next := 0
	for j, f := range r.frames {
		if !d.KeywordCallIsACallStackComponent || !f.Keyword {
			continue
		}
		for ; next < len(r.borrowed) && r.borrowed[next].frames <= j; next++ {
			t := r.borrowed[next]
			out = append(out, callStackComponent{t.sourceName(d), t.callerLine})
		}
		out = append(out, callStackComponent{f.Name, f.Line})
	}
	for ; next < len(r.borrowed); next++ {
		t := r.borrowed[next]
		out = append(out, callStackComponent{t.sourceName(d), t.callerLine})
	}
	return out
}

// borrowedAtLocation is the text a diagnostic's line was read from, when that
// is text the shell borrowed rather than the file it was handed.
//
// **The innermost text still being read, with no test that the failing line
// came from it.** That is measured rather than assumed, and it is the
// surprising half. dash 0.5.12, `env -i` over a script file, four
// arrangements:
//
//	a file sourced by the script, failing in the file      names the file
//	a file sourced by the script, failing in a *function*
//	  the file called, whose body is in the outer script    names the file
//	text `eval` is running, failing in a function it called names `eval`
//	a function *defined* in a sourced file and called
//	  after the source returned                             names nothing
//
// So the third and fourth rows are what fix the rule: a function frame
// standing above the borrowed text does not end it, and the source returning
// does. A depth test like [Runner.locationIsInsideEvalText]'s would have got
// the first and last right and the middle two wrong — which is the shape of
// bug worth naming, because both halves of a wrong rule pass the obvious
// case.
func (r *Runner) borrowedAtLocation() (borrowedText, bool) {
	if len(r.borrowed) == 0 {
		return borrowedText{}, false
	}
	return r.borrowed[len(r.borrowed)-1], true
}

// borrowedName is the borrowed text's name where this dialect writes one
// beside a run-time diagnostic, and empty where it does not.
//
// Two fields have to agree before anything is written.
// [Diagnostics.BorrowedTextIsNamedAtRunTime] says the dialect names borrowed
// text here at all — see there for why the placement enum cannot answer that
// on its own — and the placement itself is [SourceNaming], the same enum the
// parse path reads through [Diagnostics.SourceReport]. Only one of its three
// values adds anything: SourceReplacesShell is already what
// LocationNamesTheEvalText and LocationNamesTheCurrentFile do, from
// locationNameAndLine above, so reaching for the name again would write it
// twice; SourceBeforeLocation is BusyBox ash's and ksh93's, and it goes in
// front of the location rather than after it, which is
// [Runner.borrowedNameBefore] and not this.
//
// Measured 2026-09-12, dash 0.5.12, `env -i` over a script file: a failure on
// line 3 of a file sourced from `./s.sh` is `./s.sh: 3: ./p.sh: NOPE:
// parameter not set`, and the same failure inside an `eval` is `./e.sh: 3:
// eval: NOPE: parameter not set` — the file by the path the script wrote, and
// the builtin's own name for text that came from no file.
//
// **A builtin's own complaint takes that slot instead, and nothing is written
// here** (#2532). The two names are alternatives rather than a pair: dash has
// one place after the location for a name, and a builtin naming itself fills
// it.
//
// The discriminator is [Runner.speaking] — the builtin that is naming itself —
// and deliberately not [Runner.builtinIsSpeaking], which the issue proposed
// and which is wider by a failed redirection opened for a builtin. Measured
// 2026-09-13, dash 0.5.12, `env -i`, each line inside a sourced file and again
// inside `eval`, both arrangements agreeing:
//
//	cd /nonexistent      ./s.sh: 1: cd: can't cd to …          no file name
//	shift 99             ./s.sh: 2: shift: can't shift …       no file name
//	nosuchcmd            ./s.sh: 1: ./i.sh: nosuchcmd: not found      named
//	readonly R=1; R=2    ./s.sh: 2: ./i.sh: R: is read only          named
//	echo hi > /bad/f     ./s.sh: 1: ./i.sh: cannot create …          named
//
// The last three are the shell speaking and keep the name; only the first two
// are a builtin speaking for itself. Taking the wider question would have
// dropped the name from the redirection row, where dash writes it.
func (r *Runner) borrowedName(d *Diagnostics) string {
	if !d.BorrowedTextIsNamedAtRunTime {
		return ""
	}
	if r.speaking() != "" {
		return ""
	}
	b, ok := r.borrowedAtLocation()
	if !ok || b.naming(d) != SourceAfterLocation {
		return ""
	}
	return b.sourceName(d) + ": "
}

// borrowedNameBefore is borrowedName's other placement: the name of the
// borrowed text for a dialect that writes it between the shell's own name and
// the location, `ash: ./p.sh: line 2: NOPE: parameter not set`.
//
// It is the fourth arrangement of [Diagnostics.BorrowedTextIsNamedAtRunTime]
// and [SourceNaming] rather than a mechanism of its own, and the four are
// worth reading together: dash names the text after the location, bash and
// zsh put it where the shell's name goes and so need no second name here,
// ksh93 renders the whole chain, and BusyBox ash writes one name in front of
// the location.
//
// The rule for *which* text is named is the same one dash uses — the
// innermost borrowed text still being read, with no test that the failing
// line came from it — and that is measured rather than inherited. BusyBox
// v1.37.0, 2026-09-12, over a script file, the same four arrangements
// [Runner.borrowedAtLocation] records for dash:
//
//	a file sourced by the script, failing in the file      names the file
//	a file sourced by the script, failing in a function
//	  the file called, whose body is in the outer script    names the file
//	text `eval` is running, failing in a function it called names `eval`
//	a function *defined* in a sourced file and called
//	  after the source returned                             names nothing
//
// The last row is the one that keeps this honest: `./s.sh: line 1: NOPE:
// parameter not set` with no name, where the frame is a function and the
// source has returned.
func (r *Runner) borrowedNameBefore(d *Diagnostics) (string, bool) {
	if !d.BorrowedTextIsNamedAtRunTime {
		return "", false
	}
	b, ok := r.borrowedAtLocation()
	if !ok || b.naming(d) != SourceBeforeLocation {
		return "", false
	}
	return b.sourceName(d), true
}

// fatalExpansion ends the script because a parameter could not be expanded —
// an unset one under `set -u`, or one `${x?}` was asked about.
//
// Its own status because one dialect answers it differently from every other
// way it stops, and differently again depending on how the shell was
// started: `bash -c 'set -u; echo $NOPE'` exits 127 and the same two lines
// in a file exit 1. Measured across eight other ways bash stops, none of
// which cares how it was invoked.
func (r *Runner) fatalExpansion(format string, args ...any) {
	r.diagf(format, args...)
	r.fatalExpansionQuiet()
}

// fatalUnsetParameter is fatalExpansion for a parameter `set -u` refuses to
// read, marked as that so a trap handler's boundary can tell it from the
// other errors in the one dialect that lets it through. See
// HandlerErrorEndsTheHandlerUnlessAParameterIsUnset. The sentence arrives
// worded, without its newline.
func (r *Runner) fatalUnsetParameter(sentence string) {
	if r.unsetOperandFinishesTheCondition() {
		r.diagf("%s\n", sentence)
		return
	}
	r.fatalExpansion("%s\n", sentence)
	r.gaveUpOverAnUnsetParameter = true
}

// fatalParamError is fatalExpansion for `${x?word}` and `${x:?word}`, the one
// expansion failure a dialect may read as a request to stop rather than as an
// error — see Semantics.ParamErrorIsAnExitRequest for what that is measured
// against and where it is asked.
func (r *Runner) fatalParamError(format string, args ...any) {
	// A failure of its own, whose status is set wherever it is written:
	// measured, `local x=${nosuch?m}` and `case x in ${nosuch?m})` leave 1 in
	// the shell that leaves `$?` alone for every other failed expansion
	// there. See Runner.failedExpansionStatus.
	//
	// Not in an interactive shell, where it keeps a failing status as every
	// other failed expansion of a command's words does: measured 2026-10-05
	// on zsh 5.9.2, `(exit 3); echo ${unset?boom}` leaves 3 at a prompt and
	// under `-i -c`, and 1 without `-i`. See
	// Semantics.FailedExpansionInACommandKeepsAFailingStatus (#6067).
	if !r.Interactive || r.sem().FailedExpansionInACommandKeepsAFailingStatus != Yes {
		defer r.failureSetsItsStatus()()
	}
	r.fatalExpansion(format, args...)
	r.abandon, r.errexitStopped = abandonParamError, false
	r.paramErrorInABareAssignment()
}

// paramErrorInABareAssignment gives `${x?word}` the status the dialect has
// for it in a bare assignment at a prompt, where there is one.
//
// zsh alone, and only interactively: measured 2026-10-15 on zsh 5.9.2 run
// `-f -i` through a terminal and from standard input, `x=${q?b}` leaves 5,
// whatever `$?` held before it (`true` or `(exit 7)` in front), and so do
// `x=${q:?}`, `a[1]=${q?b}`, `x+=${q?b}`, `y=2 x=${q?b}`, `x=$((${q?b}))`, the
// same inside a function, an `if`, `&&`, a `case` arm, `{ … } always { … }`
// (whose half reads 5), a subshell, and an `eval`. Where it is not 5:
// `x=$((1/0))` and `set -u; x=$nope` are 1, so it is this failure and not any
// failed value; `x=${q?b} true` and `a=(${q?b})` are 1, so it is the bare
// scalar store and not any assignment; `x=$((1/0)) y=${q?b}` is 1, so it is
// the failure that stopped the list; a declaration's `export x=${q?b}` keeps
// `$?`; and after a loop it is 1, the rule a loop puts on a failure's status
// as the failure leaves it (see Runner.leavingALoopOnAnError) — an `always`
// half inside the loop still reads 5. bash 5.3.20 and
// ksh93u+ leave 1 in every row, and every route that is not interactive
// ends the shell at 1 (#6580).
func (r *Runner) paramErrorInABareAssignment() {
	n := r.diag().ParamErrorInABareAssignmentStatusAtAPrompt
	if n == 0 || !r.Interactive || !r.inABareAssignment {
		return
	}
	r.status = n
	r.fatalStatusOwed = true
}

// fatalExpansionQuiet is the same for a failure that has already reported
// itself, as fatalQuiet is to fatal.
//
// The status belongs to the shell that was handed the string and not to
// every runner under it. A subshell that dies of the same failure leaves the
// dialect's ordinary fatal status behind, measured under `-c` with `x`
// unset:
//
//	set -u; : $x                     127
//	set -u; f() { : $x; }; f         127
//	set -u; ( : $x ); echo $?          1
//	set -u; v=$( : $x ); echo $?       1
//	set -u; ( ( : $x ) ); echo $?      1
//	set -u; ( ${y?w} ); echo $?        1
//
// So the discriminator is the boundary rather than the frame: a function is
// the same shell and keeps the answer, and a copy of it does not. Route is
// carried by the clone, which is why asking it alone put 127 on all six.
//
// And it is the *string's* number, so a startup file read before the string
// runs does not carry it, though the route is already the command string's
// while it is read. Measured 2026-10-05 on bash 5.3.20, `$BASH_ENV` with
// `${unset?boom}` on its second line and then `-c 'echo main $?'`: `main 1`,
// whatever the line before it left, and the same through a file `.` reads
// from `$BASH_ENV`; this left 127 (#6046). A function the startup file
// defined and the string calls is the string's again — `f; echo no` exits
// 127 — which is why the question is what is being read rather than where
// the text came from.
//
// Nor an interactive shell's: `bash -i -c 'echo ${unset?boom}'`, `set -u`
// and an unset name, and the same failure inside a function all exit 1
// there, measured 2026-10-05 on bash 5.3.20 (#6057).
func (r *Runner) fatalExpansionQuiet() {
	r.fatalQuiet()
	r.takeTheCommandStringsFatalStatus()
}

// takeTheCommandStringsFatalStatus is the status half of fatalExpansionQuiet,
// for a failure that has already been made fatal through another door: the
// command string's own number where the dialect has one and the shell is the
// one that was handed the string. See fatalExpansionQuiet for the rows.
func (r *Runner) takeTheCommandStringsFatalStatus() {
	if n := r.diag().ExpansionFailureStatusFromCommandString; n != 0 && r.Route == RouteCommandString && !r.inSubshell &&
		r.startupDepth == 0 &&
		!r.Interactive {
		r.status = n
	}
}

// name is what the shell calls itself in a diagnostic.
//
// Usually `$0`, which is the path it was invoked by — but one dialect answers
// with a fixed name instead, and the two are genuinely different questions:
// there, `$0` is still the whole path and only the diagnostic is short. That
// is why the answer is read from Diagnostics rather than written into
// Runner.Name, which would change `$0` with it.
func (r *Runner) name() string {
	if r.speaksAsAtAPrompt() && !r.namedAsWritten {
		// The last component of the name the shell was started as, a
		// login's dash kept. See Diagnostics.InteractiveShellSpeaksAsAtAPrompt.
		if n := r.Invocation; n != "" {
			return filepath.Base(n)
		}
	}
	if r.startupFileName != "" {
		// A startup file standing in for the shell's name while it runs.
		// See Diagnostics.StartupFileNamedInPlaceOfTheShell.
		return r.startupFileName
	}
	// Only where the shell is what is being named. On the script route Name
	// is the script's path, and every shell in the panel prints that — the
	// dialect that shortens its own name shortens only its own. It is the
	// same three-way split `$0` is decided by, which is why the route is the
	// question rather than some second field saying the name is a file.
	if n := r.diag().SelfName; n != "" && r.Route != RouteScriptFile {
		return n
	}
	if r.atInvocation && r.Route == RouteScriptFile && r.Invocation != "" {
		// An option word the shell was started with is refused before the
		// script it names has been opened, so it is the shell that speaks
		// and not the script. Measured 2026-10-04 with `SH -o nosuch x.sh`:
		// bash 5.3.20 writes `<shell>: line 0: <shell>: nosuch: …`, dash
		// `<shell>: 0: Illegal option -o nosuch` and ksh93u+ `ksh: nosuch:
		// bad option(s)` with `Usage: ksh …` under it, where this named the
		// script in every one of those places.
		return r.Invocation
	}
	if r.Name == "" && !r.diag().NamedByAnEmptyWord {
		return "sh"
	}
	return r.Name
}

// DiagnosticName is the name the shell's own diagnostics open with right now:
// the one a run-time failure is prefixed by, for a front end that words a
// failure the Runner never saw — a line typed at a prompt that would not
// parse. Asking here rather than passing the front end's own copy of the name
// keeps the two from parting: they did, and an interactive bash named itself
// `bash` for a command that failed and by its whole path for a line that would
// not parse (#6244).
func (r *Runner) DiagnosticName() string { return r.name() }

// invokedAs is argv[0] — what the process was executed as, which is a
// different fact from Runner.name and is what one dialect's applet-backed
// builtins report under. Falls back to the diagnostic name where nothing
// carried an argv, which is a library Runner and a test.
func (r *Runner) invokedAs() string {
	if r.Invocation != "" {
		return r.Invocation
	}
	return r.name()
}

func (r *Runner) emit(ctx context.Context, e Event) {
	if r.Events == nil {
		return
	}
	// Every event carries where it came from, filled in one place so no
	// site can forget: the line a diagnostic about the action would name,
	// and the file that line is in. Safe from the goroutines events are
	// emitted on, because each one runs a clone of its own — the same
	// arrangement diagf already relies on.
	e.Line = r.line
	e.File = r.currentFile()
	// And which shell it came from, filled in the same one place and for the
	// stronger version of the same reason: a consumer joining two records of
	// one run needs this on every line, and a site that forgot it would
	// produce a record that silently belongs to nothing.
	e.Session = r.Session
	r.Events.Emit(ctx, e)
}

// allowed consults the gate. A refusal is reported and becomes a failing
// status rather than an abort: a denied command is a command that failed.
func (r *Runner) allowed(ctx context.Context, a Action) bool {
	if r.Gate == nil || r.Gate.Allow(ctx, a) == Allow {
		return true
	}
	r.emit(ctx, Event{Kind: EventDenied, Action: a})
	r.reportRefusal(a)
	r.status = 126
	return false
}

// Run executes a whole file, returning the last command's status.
//
// The context is consulted at every command, so a caller can stop a runaway
// script: cancel it, or give it a deadline, and Run returns with the
// context's own error — `errors.Is(err, context.Canceled)` or
// `context.DeadlineExceeded` — and the status a shell stopped from outside
// reports. See cancel.go for what that costs and what else Run's error can
// be.
func (r *Runner) Run(ctx context.Context, f *syntax.File) (int, error) {
	if err := r.RunPart(ctx, f); err != nil {
		if !r.canceledChunk {
			// A canceled run does not go on to run more of the script, and
			// the EXIT trap is more of the script. The other thing this
			// error can be — a construct this shell has not got — is the
			// script ending, and there the trap belongs.
			r.runExitTrap(ctx)
		}
		// This route out does not reach Finish, and a run that stopped is
		// the one most likely to have left a body writing. See
		// streamseal.go; a caller that drives the shell on past this takes
		// the seal off again by asking for the work.
		r.sealStreams()
		return r.status, err
	}
	return r.Finish(ctx), nil
}

// RunPart runs one chunk of a script and leaves the shell open for the next,
// which is what a front end reading its input a line at a time needs: the
// variables, functions and traps of one chunk are still there for the one
// after it.
//
// Nothing is torn down here. Finish does that, once, however many chunks ran.
func (r *Runner) RunPart(ctx context.Context, f *syntax.File) error {
	r.ctx = ctx
	// The caller is handing its streams back to the shell, which is the seal
	// coming off — a Runner that has already finished once and is being
	// driven on would otherwise write the rest of the session into nothing.
	// See streamseal.go.
	r.unsealStreams()
	// Read once, here, rather than per command: see cancel.go for why that
	// is the difference between honoring the context and paying for it.
	r.watch(ctx)
	// A chunk is a typed line, and whether the shell has just shown the person
	// its stopped jobs is a fact about the line before this one — see the two
	// fields for what that buys over remembering it forever.
	r.toldOfJobsAtExit, r.tellingOfJobsAtExit = r.tellingOfJobsAtExit, false
	r.ensureLineOrigin()
	if !r.inSubstBody {
		// A substitution's body is run as a file of its own, and the reader
		// that matters is still the one that read the command holding it.
		r.readerStoodAt = r.chunkReaderLine(f)
	}
	r.ensurePWD()
	r.ensureSpecials()
	r.ensureImportedFunctions()
	// Before anything the script runs can create a file, because this is
	// what takes the mask off the process and puts it in this shell's own
	// hands. Once per process in a binary that is a shell: a clone inherits
	// the answer, and a second call does nothing. See umaskscope.go.
	r.ensureUmask()
	// And what this shell's own standard input is, before anything a script
	// writes can redirect it — see Runner.ownStdin and Runner.ChildStdin.
	r.ensureOwnStdin()
	// Before the descriptors are published, because publishing them is itself
	// an action and the first one this session records.
	r.ensureActionIDs()
	r.publishInheritedFds(ctx)
	if r.started.IsZero() {
		r.started = r.Now()
	}
	r.programEnd = int(f.End().Line + 1)
	// Taken rather than read, so that a chunk run from inside this one — a
	// substitution's body, an `eval` — is never the last of the input
	// itself. See LastPart.
	last := r.LastPart
	r.LastPart = false
	// The substitution bodies this dialect reads with the line that holds
	// them, read before any of that line runs. The cursor walks the list as
	// the lines go by, because the unit is the logical line and not the file:
	// see Runner.readSubstitutionsUpTo (#2857).
	substsRead := 0
	abandoned := 0
	// The field says which line a give-up inside this chunk gives up, and it
	// is put back afterwards for a caller that drives a runner both ways.
	outerInputLine := r.inputLine
	defer func() { r.inputLine = outerInputLine }()
	outerInputUnit := r.inputUnitLine
	defer func() { r.inputUnitLine = outerInputUnit }()
	// The here-document bodies this file's lexer read for substitutions that
	// could not feed their own, in the two dialects that read one that way.
	// Set here and put back, so that a body running as a file of its own is
	// matched against its own list and never against the list of the file
	// that holds it — the positions are per file and would otherwise
	// collide. See Runner.substSource and syntax.File.CarriedHeredocs
	// (#3711).
	outerCarried, outerEnds := r.carriedHeredocs, r.substEnds
	r.carriedHeredocs, r.substEnds = f.CarriedHeredocs, f.EndsOfInput
	defer func() { r.carriedHeredocs, r.substEnds = outerCarried, outerEnds }()
	for i, st := range f.Stmts {
		if abandoned != 0 && r.lineOf(st.Pos()) <= abandoned {
			// The rest of the line the last statement gave up on goes with
			// it. Everything inside a construct has already unwound; this is
			// what makes `r=2; echo one` print nothing where the same two on
			// separate lines run the echo.
			//
			// Never cleared, because a later statement cannot be on an
			// earlier line: the numbers only go up, so a stale one matches
			// nothing. Clearing it was equivalent under mutation, which is
			// how that was established rather than assumed.
			//
			// `<=` rather than `==` for the same reason the line it compares
			// against is the statement's *end*: a compound that gave up
			// spans several lines and the `echo` behind its `fi` is on the
			// last of them, while a backslash-continued command ends before
			// the `;` that separates it from the next. Sequential statements
			// cannot start before the one ahead of them ends, so the two
			// spellings agree on every shape either can reach.
			continue
		}
		// Everything up to the newline is parsed before any of it runs, so
		// the bodies on this logical line are read before its first
		// statement — the statement's *end* being where the line ends, which
		// is what puts a compound's whole extent on one line's worth.
		substsRead = r.readSubstitutionsUpTo(f, substsRead, st.End().Line)
		// The one place a statement is read at the level a shell reads its
		// input, which is the level one dialect's `$_` moves at.
		r.atInputLevel = r.aLoneSimpleCommandOnItsLine(f.Stmts, i)
		// And the level a give-up is measured from: whatever fails inside
		// this statement gives up this much of the input. See
		// Runner.giveUpLine.
		r.inputLine = r.inputLineOf(st)
		// And how far the *reader* had got, which is the whole unit rather
		// than this statement of it. See Runner.inputUnitLine.
		r.inputUnitLine = r.inputUnitLineOf(f.Stmts, i)
		if last && i == len(f.Stmts)-1 {
			// The last thing this shell runs. See unforkedtail.go.
			r.handTail(f.Stmts)
			r.plainTail = plainTopLevelTail(f.Stmts)
			r.tailInALoop, r.tailPutsNothingBackOnly = false, false
		}
		err := r.stmt(ctx, st)
		if arg, ok := r.takeInputLevelArgument(); ok {
			// The statement is over, so the line's own last argument is what
			// the next one reads. See interp/underscoreframe.go for the
			// dialect this is the whole of `$_` for.
			r.inputLastArg, r.inputLastArgSet = arg, true
			// And the stamp is what a write to the name gives way to: a
			// value a script wrote stands until the next command the shell
			// reads puts its own last argument there.
			r.underscoreWritten = false
		}
		r.atInputLevel = false
		if err != nil {
			return err
		}
		if r.ctl == controlAbandon {
			// The statement gave up; the shell has not. This is the one
			// place that consumes it, which is what keeps the give-up from
			// reaching Run the way a fatal error does.
			r.settleAnExpansionStoreGiveUp(!r.inCommandSubst &&
				(r.Route == RouteScriptFile || r.Route == RouteStandardInput))
			r.ctl, abandoned = controlNone, r.abandonLine
			continue
		}
		if r.ctl == controlExit {
			break
		}
	}
	if r.stoppedByTheCaller() {
		// The shell goes back into ordinary flow — the cancellation ended
		// this chunk and not the session; see releaseCancellation — and the
		// caller's own error is what says the chunk stopped. Read from the
		// context rather than remembered, because Canceled and
		// DeadlineExceeded are different answers and only the context knows
		// which this was.
		r.releaseCancellation()
		return ctx.Err()
	}
	// The input ran out with a death the shell sent itself still held — its
	// `kill` was the last command, or the last a prompt's line held — and
	// there is no next command to take it at. See selfaimeddeath.go.
	r.takeTheSelfAimedDeath()
	return nil
}

// Exited reports whether the shell has been asked to stop, so a front end
// feeding it chunks knows not to read another.
func (r *Runner) Exited() bool { return r.ctl == controlExit }

// OneCommand reports `set -t` — that the shell should stop once the line it
// is running has finished.
//
// For a front end, because the option's whole effect is on reading: a line is
// run and then nothing more is read. Asked after each line rather than once,
// since the option can be set — and unset again — by the line itself.
//
// The command-string route is where the two shells that have the option
// disagree, so it is answered here rather than in the front end: measured, a
// two-line `-c` string that turns the option on runs to its end under bash and
// stops after the first line under ksh93. It used to be a route the shared
// driver excluded outright, which was one shell's answer written where every
// dialect reads it (#1716).
//
// Read rather than `ask`ed, for the reason SetInteractiveMonitor reads its
// axis: a front end consults this after every line, so an unanswered preset
// would put "the shells disagree" between every pair of commands rather than
// once. No preset that leaves it unanswered can have the option on in the
// first place — the long name is a dialect's to declare with AddSetOptions,
// and the letter hangs on Semantics.SetHasTheTLetter.
func (r *Runner) OneCommand() bool {
	if !r.onecmd {
		return false
	}
	return r.Route != RouteCommandString || r.sem().OneCommandStopsACommandString == Yes
}

// Finish ends the session and reports the status to exit with.
//
// It is separate from RunPart because the EXIT trap fires once at the end and
// not after every chunk — and it fires even when the *next* chunk failed to
// parse, which is unanimous: a script whose last line is a syntax error still
// runs its EXIT trap.
func (r *Runner) Finish(ctx context.Context) int {
	// Whatever this shell does below — an EXIT trap, a held body's output —
	// goes to the caller, so a seal an earlier stop left on comes off first.
	// See streamseal.go.
	r.unsealStreams()
	// A substitution below this shell could not parse its body and nothing
	// has stopped on it, because the statement that held it was the script's
	// last: the sequence point in Runner.stmt is reached at the *next*
	// command and a prompt's drain never comes for a script. Measured
	// 2026-09-20, `echo one` / `echo two` / `cat <(v=$(echo hi; for))` from a
	// script file: zsh 5.9.2 leaves 1 and this left 0, with both diagnostics
	// written either way (#3355).
	//
	// Before the EXIT trap, so the handler sees the status the script died
	// of — the same order takeScriptStop's own note measures — and only for
	// the shell at the top, because every body that runs in a clone reaches
	// Finish too and one of them draining the box is one the shell above it
	// would never see.
	if !r.inSubshell {
		if status, stopped := r.takeScriptStop(); stopped {
			r.status = status
		}
	}
	// Anything that arrived during the last command still runs, before the
	// EXIT trap does — a death the shell sent itself first, as at a command.
	r.ctx = ctx
	r.takeTheSelfAimedDeath()
	r.runPendingTraps(ctx)
	// A shell with no prompt accounts for the jobs it is abandoning here,
	// because there is no `exit` to hold and no second one to leave on. At a
	// prompt this does nothing: that route has already asked, through the
	// `exit` builtin and through the end of input. Before the hangup, which
	// is the order the sentences are written in — measured 2026-09-25,
	// `zsh -fm` over a script with a running job writes `you have running
	// jobs.` and then `warning: 1 jobs SIGHUPed` (#4542).
	// The notices finished jobs are still owed come first of all, ahead of
	// that sentence and of the EXIT trap. See
	// Diagnostics.FinishedJobsReportedAtExit.
	r.reportFinishedJobsAtExit(false)
	r.tellOfJobsLeftBehind(false)
	// A shell a TRAP function interrupted ends its own way. See
	// trapinterrupt.go.
	skipExitTrap := r.interruptedAtTheEnd() || r.heldExitSkipsTheExitTrap
	// Which side of the EXIT trap the hangup falls on is the dialect's, and
	// the two shells that hang up at all answer it differently: bash writes
	// the trap's line and *then* the job's handler sees the signal, and zsh
	// writes `zsh: warning: N jobs SIGHUPed` and then the trap's line. See
	// Semantics.HangupAtExitPrecedesTheExitTrap for both measurements, and
	// note that this is the same call either way — the order is the only
	// thing that moves.
	hangupFirst := r.sem().HangupAtExitPrecedesTheExitTrap == Yes
	if hangupFirst && r.Route == RouteCommandString && !r.exitRan && r.diag().JobsAtExitOnACommandString {
		// Except where a command string ran off its end, which hangs up
		// after the trap. See Diagnostics.JobsAtExitOnACommandString.
		hangupFirst = false
	}
	if hangupFirst {
		r.hangUpJobsIfAsked()
	}
	withheld, exitBefore := r.ctl == controlExit && r.errexitStopped, r.exitRan
	if !skipExitTrap {
		r.runExitTrap(ctx)
	}
	r.withholdTheExitHook(withheld, exitBefore)
	r.runExitHook(ctx)
	if !hangupFirst {
		r.hangUpJobsIfAsked()
	}
	r.finishHistoryFile()
	if !r.inSubshell {
		r.stopSignalsAndRestore()
	}
	// After the EXIT trap and before the death below, which is the only
	// window that covers both: the trap body can run a process substitution
	// of its own, and DieBySignal does not come back.
	//
	// Here rather than in the front end because every route out of a shell
	// passes through Finish and only some of them pass through any one
	// caller — a script, `-c`, a prompt, a Session that was closed, and a
	// library embedder calling Run. Wired into one of those and not the rest
	// is what shipped: CleanUp existed, was tested, and was called by nothing
	// outside interp's own suite, so every invocation of every dialect binary
	// that used `<(…)` left its directory in /tmp. See #1284.
	// The pipeline elements this shell left running, after the EXIT trap as
	// ksh93 writes them and before anything below takes the streams away.
	// See strayelements.go. Not where the shell is about to die of a
	// signal: the elements are processes that signal never reached, and
	// the shell dies without waiting for them. See leftByItsPipeline.
	if !r.diedOfItsOwnSignal() || r.inSubshell || r.DieBySignal == nil {
		r.joinStrayElements()
	}
	// Before the directory goes, and after the EXIT trap has had its say —
	// the trap writes to the shell's standard output, which for the shape
	// this is about *is* the pipe a body is reading. See endHeldProcSubs.
	r.endHeldProcSubs()
	r.cleanUpAtEnd()
	// Last of the things that touch the caller's streams, and after the join
	// above rather than before it: endHeldProcSubs is what *delivers* a
	// `>(cmd)` body's output, and a seal set first would drop it. From here
	// the streams are the caller's again and no goroutine of this shell's —
	// an abandoned `<(cmd)` body, a background job still running — can reach
	// them. See streamseal.go.
	r.sealStreams()
	if r.diedOfItsOwnSignal() && !r.inSubshell && r.DieBySignal != nil {
		// Last, because a shell that is dying still runs its EXIT trap first
		// where the dialect says so. This does not come back.
		//
		// And only for the shell at the top, which is the same boundary
		// stopSignalsAndRestore is held behind four lines above. Finish is
		// reached by three runners that are not the shell — a `<(cmd)` body,
		// a `>(cmd)` body and a command substitution's — and in every shell
		// on the panel each of those is a *process of its own*. A fatal
		// signal one of them takes ends that process and the shell that
		// named it carries on: measured 2026-09-15 against bash 5.3, where
		// a body writing more than a pipe will hold into a reader that has
		// gone leaves `read x < <(…)` at status 0, and the same write inside
		// `x=$(…)` leaves `$?` at 141 with the next command still running.
		// The status is already what the signal made it — signalDeath set it
		// before it stopped the body — so dropping the raise here is the
		// whole difference between the two answers.
		//
		// Raising it anyway killed *this* process, which is the shell, and
		// that is the regression #3015 records: a body is a goroutine here
		// rather than a fork, so its death had nowhere else to land. Two
		// files of bash's own suite ended on SIGPIPE where bash exits 0.
		//
		// A signal a body aims at the shell on purpose — `<(kill -TERM $$)`
		// — does not come through here at all. It is recorded in the box the
		// clone shares with its parent and raised by the parent's own Finish;
		// see recordSharedDeath, which is where that boundary already lived.
		if err := r.DieBySignal(r.killedBySig); err != nil {
			r.diagf("kill: %v\n", err)
		}
	}
	// And an `exit` given 256 + N, in the dialect that dies of it. Last for
	// the same reason. See exitstatussignal.go.
	r.dieOfTheExitStatus()
	return r.status
}

// exitTrapSkippedByADeath reports whether the shell is dying of a fatal signal
// it sent itself that runs no EXIT trap: the shell's own as it ends, and a
// trap a function set for itself as the death unwinds that call (#7149).
func (r *Runner) exitTrapSkippedByADeath() bool {
	if !r.diedOfItsOwnSignal() {
		return false
	}
	// A shell killed by a signal it has no name for runs no EXIT trap, and
	// that is core rather than the axis below: the two columns that do run
	// it for a named signal do not run it here either.
	//
	// Measured 2026-09-19 with `trap 'echo EXITTRAP' EXIT; kill -N $$; echo
	// survived`, N of 15 and then of 40, each a script file under `env -i
	// PATH=/usr/bin:/bin LC_ALL=C`: bash 5.2.15 and ksh93 print EXITTRAP for
	// 15 and print nothing at all for 40, and BusyBox ash 1.37.0, dash 0.5.12
	// and zsh 5.9 print nothing for either. Five columns, no disagreement —
	// so nothing is asked (#3777).
	//
	// The discriminator is the name and not the number's size, because the
	// name is what this shell can see. On the one platform where the two
	// come apart at all they coincide exactly: Linux's range runs
	// thirty-three numbers past its last name.
	if r.killedBy == "" {
		return true
	}
	// Nor does a shell killed by KILL, in any column, and that is core too:
	// KILL cannot be caught, so a real shell is gone before anything of its
	// own could run. Measured 2026-10-30 with `trap 'echo "bye $?"' EXIT;
	// (exit 7); kill -KILL $$; echo after` under `-c`, each shell in a
	// process group of its own: bash 5.3.20, bash 3.2.57, ksh93u+, zsh 5.9.2
	// and dash all print nothing and end at 137, where this shell printed
	// `bye 137` in the two dialects that run the trap for a named signal
	// (#7144).
	if r.killedBySig == syscall.SIGKILL {
		return true
	}
	// A shell that was killed rather than ended is a two-two split: bash and
	// ksh93 treat dying as exiting and run the trap, dash and zsh do not.
	// Asked only where there is a trap and a death to disagree about — and
	// only where the signal has a name, per above.
	if !r.ask(r.sem().ExitTrapRunsOnSignalDeath, "the EXIT trap after a fatal signal") {
		return true
	}
	// Except the one fatal signal a dialect may leave to kill the shell where
	// it lands. Asked only of a SEGV, and only where the trap would otherwise
	// run for it. See Semantics.UntrappedSegvEndsTheShellWhereItLands.
	return r.killedBy == segvName && r.ask(r.sem().UntrappedSegvEndsTheShellWhereItLands,
		"the EXIT trap after an untrapped SEGV")
}

// runExitTrap runs `trap … EXIT` as the shell ends.
//
// Once per shell, and a subshell is a shell: its own EXIT trap fires when it
// ends, and the parent's does not fire there — which is two separate rules
// and not one. The parent's is already handled by inheritTraps, which hands a
// clone no EXIT trap at all; this used to carry the other half as a
// `!r.inSubshell` guard, which is what stopped a subshell's own trap from
// ever running (#2349).
//
// Measured 2026-09-12 against dash, bash 5.3, bash 3.2, ksh93 and zsh, which
// agree on every shape: `( trap … EXIT; exit 5 )` runs the handler and still
// reports 5, `( trap … EXIT; true )` runs it on the fallthrough, and
// `x=$( trap … EXIT; true )` captures what it wrote. See
// Runner.endSubshell for where the boundaries that are not a whole Run call
// this.
//
// The status is left as it is so the body can read `$?` — measured: a trap set
// after `false` sees 1, and in a subshell it sees the status the subshell is
// about to report. If the body exits with a status of its own, that wins,
// which is why the control flag is cleared first and consulted after.
//
// It reports whether the *body* left through `exit`, which is a question only
// this function can answer: it clears the control flag before running the body
// and forces it back to controlExit afterwards, so a caller reading the flag
// on either side of the call cannot tell `( trap 'exit 5' EXIT; true )` from
// `( trap 'echo T' EXIT; true )`. Runner.endSubshell needs exactly that
// distinction for zsh's exit hook, which fires for the first and not the
// second.
func (r *Runner) runExitTrap(ctx context.Context) (exitedInTheBody bool) {
	if r.exitTrap == nil {
		return false
	}
	if r.endedWhereItsSignalLanded {
		// A subshell a signal it sent the shell ended where it landed: the
		// process that would run this trap is the shell, which runs only
		// its own. See subshelltrappedsignal.go.
		return false
	}
	if r.exitTrapSkippedByADeath() {
		return false
	}
	// And a background body whose job a death already ended from outside
	// it. See exittrapinabody.go.
	if r.inbox != nil && r.diedOfItsOwnSignal() && r.inbox.wasAbandoned() {
		return false
	}
	// And a shell ending over an error it reported, with `set -e` on, in the
	// one column that runs no EXIT trap there — see
	// Runner.exitTrapSkippedByAFatalError for the table and for why neither
	// the error nor the option is the discriminator on its own.
	if r.exitTrapSkippedByAFatalError() {
		return false
	}
	// And a `-c` command string ending over one, where the option decides
	// nothing. See Runner.exitTrapSkippedOnACommandString.
	if r.exitTrapSkippedOnACommandString() {
		return false
	}
	// And a *subshell* ending over one, which is a question of its own: the
	// option decides nothing there, two columns answer it rather than one,
	// and `${x?word}` joins the errors. See
	// Runner.subshellExitTrapSkippedByAGiveUp.
	if r.subshellExitTrapSkippedByAGiveUp() {
		return false
	}
	body := *r.exitTrap
	// Cleared before running so the body cannot fire it again, and so a
	// `trap` inside it replaces rather than recurses.
	r.exitTrap = nil
	// The parameters a `set -e` stop held back for the trap, of a call
	// already gone. See Runner.errexitStopInsideTextInsideACall.
	if p := r.errexitTrapParams; p != nil {
		r.errexitTrapParams = nil
		r.Params = *p
	}
	before, beforeSig := r.status, r.diedOfSig
	if !r.exitTrapUnderTheLastList && r.exitTrapAfterAGiveUp(r.ctl) &&
		r.ask(r.sem().ExitTrapAfterAGiveUpSeesEarlierStatus, "the `$?` an EXIT trap reads after a fatal error") {
		// Shown to the body alone: the shell still leaves with `before`,
		// and a bare `exit` in the body reports that too. See
		// Semantics.ExitTrapAfterAGiveUpSeesEarlierStatus.
		r.status = r.statusWhenTheCommandBegan
	}
	if shown := r.exitTrapShownStatus; shown != nil {
		// A death from outside shows the body what the shell held when the
		// signal landed rather than 128 plus its number, and to the body
		// alone, as above. See Runner.takeOutsideDeath.
		r.exitTrapShownStatus = nil
		r.status = *shown
	}
	// Whether an exit request is what stopped the shell, read before the
	// flag goes: one dialect locates the trap by it. See
	// Runner.stoppedByAnExitRequest.
	//
	// A `return` with nothing to return from is one too, where the dialect
	// lets it end the script: it leaves the shell on its own line exactly as
	// `exit` does. Measured 2026-10-30 on zsh 5.9.2 under `-f`, a three-line
	// body failing on its second line over a file whose line 5 is `return 0`
	// is located at 5 by a file, `-c` and standard input alike, with lines
	// after the `return` or without, and a subshell whose `return 0` is on
	// line 7 at 7 rather than at its opening `(`.
	r.stoppedByAnExitRequest = r.ctl == controlReturn || r.ctl == controlExit &&
		(r.abandon == abandonRequested || r.abandon == abandonParamError)
	r.ctl = controlNone
	// And the same treatment for a pending substitution stop, for the same
	// reason: the handler is more of the script and runs to its end, and the
	// stop is still the shell's afterwards. See Runner.holdScriptStop.
	defer r.holdScriptStop()()
	// The body runs as a living shell's, and the death it is running ahead
	// of is put back once it is done. See exittrapdeath.go.
	r.setTheDeathAside()
	trapDone := r.publishTheTrapRunning()
	// Kept for a bare `exit` inside the body, which in three of the four
	// reports this rather than whatever the body's last command did.
	r.inExitTrap, r.exitTrapEntryStatus = true, before
	r.runningExitTrap = &body
	// On `exit`'s account where an `exit` is what is ending the shell, and
	// between commands where the script simply ran out — measured 2026-10-05
	// on zsh 5.9.2 under `-f`, `J` being `sleep 1 & print ${(k)jobstates}`
	// (#5909):
	//
	//	trap 'J' EXIT; exit, and from inside f()   2
	//	TRAPEXIT() { J }; exit                      2
	//	trap 'J' EXIT, the script running out       1
	//	TRAPEXIT() { J }, the same                  1
	//
	// where text held nothing on either and a function held on both.
	if r.exitRan {
		if hold, ok := r.holdACommandsJobSlot(true); ok {
			defer hold.release()
		}
		r.runTrapBody(ctx, "EXIT", body)
	} else {
		r.BetweenCommands(func() { r.runTrapBody(ctx, "EXIT", body) })
	}
	// Cleared for hygiene rather than for effect: the EXIT trap is the last
	// thing a shell runs, so nothing reads this afterwards.
	trapDone()
	r.inExitTrap, r.runningExitTrap = false, nil
	// A fatal signal that ended the body, in the dialect where that ends
	// only the trap, is not the body exiting: the shell leaves as it was
	// leaving. See Semantics.FatalSignalInTheExitTrapEndsOnlyTheTrap.
	endedBySignal := r.exitTrapEndedBySignal
	r.exitTrapEndedBySignal = false
	exitedInTheBody = r.ctl == controlExit && !endedBySignal
	if !exitedInTheBody && !r.returnNamedTheExitStatus() {
		// The body ran to the end without naming a status, so the script
		// keeps the one it already had — and what produced it, which travels
		// with it. The body's commands cleared diedOfSig as every command
		// does, and a body a signal it sent itself ended is reported by the
		// shell around it from that field, after this: it named `Signal 0:
		// 0` in the located form, TERM included, where bash 5.3.20 names
		// the signal exactly as it does with no trap at all (#7388).
		r.status, r.diedOfSig = before, beforeSig
	}
	r.copyStillDiesOfTheDeath(before, beforeSig)
	r.takeTheDeathBack()
	r.stopTheShell()
	return exitedInTheBody
}

// returnNamedTheExitStatus reports whether a `return` the EXIT trap's body
// ended on is the shell's last word, the way an `exit` written there already
// is — see Semantics.ReturnInTheExitTrapNamesTheStatus for the panel.
//
// Asked only where the body really ended on one, which is what keeps the
// question off the three columns that never reach it: a body that ran to its
// end, or that exited, has said nothing about a `return`, and the column that
// *refuses* a `return` with nothing to return from carries on past the line
// and ends with no control flow set at all.
//
// The status is already the one the `return` named — the builtin wrote it —
// so there is nothing to compute here. What this decides is whether the
// status the shell was about to report is put back over it.
func (r *Runner) returnNamedTheExitStatus() bool {
	if r.ctl != controlReturn {
		return false
	}
	return r.ask(r.sem().ReturnInTheExitTrapNamesTheStatus,
		"a `return` in the EXIT trap naming the shell's status")
}

// runExitHook runs the dialect's exit hook — zsh's `zshexit` — as the shell
// ends.
//
// After runExitTrap, which is the measured order: a script with both wrote the
// trap's line and then the hook's. See Semantics.ExitHook for the rest of what
// was measured, including why a shell killed by a signal runs neither.
//
// The chain is [Runner.FireChain], as every hook chain in this shell is, and
// the closure carries the one rule this site does not share with the others.
// Everywhere else an item that exited ends the chain, because what it ended is
// the session. Here the session is already over, so `exit` has nothing left to
// end and all it can do is record the status the shell leaves with — measured:
// `exit 9` in the named hook did not stop the member after it, and an
// `exit 11` in that member is what the shell exited with. So the flag is
// cleared around each call and the last status an item asked for is kept.
func (r *Runner) runExitHook(ctx context.Context) {
	if r.inSubshell {
		// A subshell's ending is a boundary of its own, with a narrower rule
		// — see Runner.fireExitHook, which Runner.endSubshell calls there.
		return
	}
	r.fireExitHook(ctx)
}

// fireExitHook is the whole of running the hook, at whichever of the two
// boundaries reached it.
func (r *Runner) fireExitHook(ctx context.Context) {
	name := r.sem().ExitHook
	if name == "" || r.diedOfItsOwnSignal() {
		return
	}
	if r.errexitStopped || r.exitHookWithheld {
		// A shell `set -e` ended runs no hook, where the EXIT trap still
		// runs. Measured 2026-12-01 on zsh 5.9.2 -f, after `zshexit() {
		// echo H; }`: `set -e; false`, `set -e; f() { false; }; f` and
		// `set -e; false | true; false` write nothing at 1, `trap 'echo T'
		// EXIT; set -e; false` writes `T` alone, and `( set -e; false );
		// echo st=$?` writes `st=1` and the outer shell's `H` — the
		// subshell's stop runs none either. `false`, `exit 3` and a failed
		// expansion still run it (#7084). The EXIT trap runs first and
		// clears the stop on its way, so the caller records it before the
		// trap in exitHookWithheld.
		return
	}
	// The status the shell is leaving with. FireChain hands it to every item
	// and puts it back after the last, so this only has to record the one
	// case FireChain has no opinion about: an item that asked for another.
	leaving, asked := r.ExitStatus(), false
	// Put back rather than set to controlExit on the way out. Finish did not
	// touch this flag before the hook existed, and a shell that arrived here
	// without having exited must not leave here looking as though it had —
	// see the driver's `if r.Exited()` after the startup files, which is one
	// of the callers that reads it afterwards.
	entered := r.ctl
	// A function called on `exit`'s account holds a job number and one
	// called because the script ran out holds none, as for the EXIT trap:
	// measured 2026-10-05 on zsh 5.9.2 under `-f`, `zshexit() { J }` is 1 at
	// the end of a script and 2 after `exit` (#5909). See runExitTrap.
	fire := r.FireChain
	if !r.exitRan {
		fire = func(items []string, run func(string)) {
			r.BetweenCommands(func() { r.FireChain(items, run) })
		}
	}
	fire(r.HookChain(name), func(fn string) {
		// Cleared before the call rather than once before the loop, because
		// the item before this one may have exited — and an item that ran
		// under the flag would not run at all.
		r.ctl = controlNone
		_, _ = r.CallFunction(ctx, fn)
		if r.ctl == controlExit {
			leaving, asked = r.ExitStatus(), true
		}
		// And cleared again, so FireChain's own "an item that exited ends the
		// chain" never fires here. That rule is right everywhere it is asked
		// and wrong at this one site, which is the whole of what this closure
		// is for.
		r.ctl = controlNone
	})
	r.SetExitStatus(leaving)
	r.ctl = entered
	if asked {
		r.stopTheShell()
	}
}

// runTrapBody parses and runs a trap's text, which is re-parsed at fire time
// because that is when a shell reads it.
//
// Whether the part that parsed runs before the failure is reported is a
// question: bash and dash read a line at a time, so `trap "echo a
// if" EXIT` prints `a` and then complains, and ksh93 reads the whole body
// first and prints nothing. zsh never reaches this — it reads the action
// when the trap is set and refuses one that will not parse.
func (r *Runner) runTrapBody(ctx context.Context, cond, body string) {
	defer r.enterTrapBody(cond)()
	// The action is a text, and a stop inside it may run the EXIT trap as it
	// ends, before enterTrapBody puts anything back. EXIT's own body is not
	// a level of indirection and is never left this way.
	if cond != "EXIT" {
		// Taken last, as the action's text ends with its own status
		// standing: a death the shell sent itself in it. See
		// selfaimeddeath.go.
		defer r.takeTheSelfAimedDeath()
		defer r.runExitTrapAsATrapActionEnds(ctx)
	}
	// A handler reads the live status, not one a substitution in the
	// interrupted command is holding: measured on dash, `trap 'echo U $?'
	// USR1; false; x=$(kill -USR1 $$; exit 3)` writes `U 3`. The hold is the
	// interrupted command's and is put back for it. See
	// Semantics.StatusSkipsTheCommandsOwnSubstitutions.
	if r.statusHeldPastASubstitutionSet {
		held := r.statusHeldPastASubstitution
		r.statusHeldPastASubstitutionSet = false
		defer func() { r.statusHeldPastASubstitution, r.statusHeldPastASubstitutionSet = held, true }()
	}
	// The same for what a substitution a signal ended is keeping from `$?`.
	// See Semantics.StatusSkipsASubstitutionItsSignalEnded.
	if r.statusPastASignalEndSet {
		kept := r.statusPastASignalEnd
		r.statusPastASignalEndSet = false
		defer func() { r.statusPastASignalEnd, r.statusPastASignalEndSet = kept, true }()
	}
	// And one entry on the stack of what the shell is inside, which an
	// action's own body carries and a function it calls carries on top of —
	// measured, a trap action calling `f` reads two words. See
	// interp/evalcontext.go.
	defer r.enterEvalContext(EvalContextTrap)()
	if cond != "EXIT" {
		// Where the action stands on that stack, and the status it began
		// with. See Runner.deathInATrapActionShows.
		defer r.enterTrapAction(cond)()
		// A death that ends an ERR action rather than the shell ends it
		// here, once the death has been taken below and while the action
		// still stands. See Runner.endTheErrActionOnADeath.
		defer r.endTheErrActionOnADeath()
		// And a death another process sent while the action's last command
		// was a program the shell gave up waiting for, or one a copy the
		// action made left, taken as the action ends with it still standing,
		// as at the end of a `.` file. See runSourcedText.
		defer func() {
			if !r.inSubshell && !r.takeOutsideDeath() {
				r.takeACopysDeath()
			}
		}()
	}
	// And the body is the text that runs, at the offset just settled, so a
	// refusal inside it quotes the body and never the lines of the script it
	// interrupted — measured on bash 5.3.20, `exit trap: line 1:
	// `v=$(echo hi; for)'`. Put back by enterTrapBody's restore. See
	// runningText.
	r.runText = runningText{text: body, base: r.lineBase, borrowed: true}
	p := r.ParseWithAliases(body, r.dialect())
	if r.ask(r.sem().TrapBodyRunsWhatParsed, "a trap body running the part of it that parsed") {
		r.runTrapBodyByLine(ctx, p, body)
		return
	}
	if r.unspecified {
		return
	}
	f := p.Parse()
	if err := p.Err(); err != nil {
		r.reportTrapParseFailure(err, body)
		return
	}
	r.runTrapStmts(ctx, f)
}

// runTrapBodyByLine runs each line as it parses, the way a shell reading its
// input runs what it has read. The line is the unit, not the statement, which
// is what NextLine already answers.
func (r *Runner) runTrapBodyByLine(ctx context.Context, p *syntax.Parser, body string) {
	for {
		f, ok := p.NextLine()
		if f != nil && f.Refused != nil {
			// A line of the body the reader could not finish, where only
			// that line goes — see syntax.File.Refused. Reported where this
			// body's other parse failures are reported, and then the next
			// line of the body runs, which is what the shell does with a
			// trap whose text holds one.
			r.reportTrapParseFailure(f.Refused, body)
			continue
		}
		if f != nil && !r.runTrapStmts(ctx, f) {
			return
		}
		if err := p.Err(); err != nil {
			r.reportTrapParseFailure(err, body)
			return
		}
		if !ok {
			return
		}
	}
}

// runTrapStmts runs one parsed chunk of a trap body, reporting whether to
// carry on.
//
// The control-flow check is a fast exit rather than the thing that stops an
// `exit` inside a body: stmt refuses to run anything once control flow is
// set, so a mutation of either check is equivalent. Kept because iterating
// the rest of the body — and, in the by-line path, parsing it — to do nothing
// is work for no reason.
func (r *Runner) runTrapStmts(ctx context.Context, f *syntax.File) bool {
	for _, st := range f.Stmts {
		if err := r.stmt(ctx, st); err != nil {
			r.diagf("trap: %v\n", err)
			return false
		}
		if r.ctl != controlNone {
			return false
		}
	}
	return true
}

// reportTrapParseFailure is what a trap body that will not parse produces.
//
// The same rendering a script's parse failure gets, because it is the same
// failure in text that arrived another way, and the lines it names are the
// body's adjusted by whatever enterTrapBody decided. Where the text came from
// is passed the way the front end passes `-c`, so the one dialect that names
// its input names this too and the three that do not are unaffected — a fixed
// string rather than a wording, for the same reason `-c` is one.
//
// Fatal under the rule a parse failure inside `.` or `eval` already gets:
// POSIX makes a special builtin's failure fatal to a non-interactive shell,
// and `trap` is one. The text arrives later than theirs but it is still text
// handed to a special builtin, and the panel answers it the same way here as
// there — dash ends the script, the other three carry on.
func (r *Runner) reportTrapParseFailure(err error, body string) {
	// The body's lines, moved the way every other diagnostic from inside it
	// is moved. A no-op in the two dialects that count a trap body from its
	// own first line, and what makes the third name the same line here as it
	// would for a command that failed in the same place.
	err = shiftParseError(err, r.lineBase)
	if r.bodyLineStyle() == TrapBodyLineWhereItFired {
		// And in the dialect whose every line of a body is the line it
		// fired on, a failure to read the body is placed there too, whatever
		// line of the body it gave out on. Measured 2026-10-04 in the pinned
		// image over script files: `trap 'echo a⏎if' USR1` fired by a `kill`
		// on line 5 is `line 5: syntax error: unexpected end of file
		// (expecting "then")`, and the same body on EXIT after a last command
		// on line 4 is `line 4` (#5723).
		if own := r.diag().ParseFailureLine(err); own > 0 {
			err = shiftParseError(err, r.firedAt()-own)
		}
	}
	if r.ask(r.sem().TrapParseFailureNamesWhereItFired, "a trap body's parse failure naming where the trap fired") {
		r.reportTrapParseFailureAtFiringLine(err, body)
	} else if !r.unspecified {
		// What the location calls this body, which is the condition's and
		// not simply "a trap": see trapLocationName for the six words and
		// for the second message that reads the same one.
		r.parseErrf("%s", r.diag().ParseDiagnostic(r.name(), trapLocationName(r.trapBodyCond), err, body))
	}
	// No status of its own where the failure is not fatal: measured, a
	// signal trap whose body will not parse leaves `$?` at 0 in both
	// dialects that carry on. Setting the parse status here was invisible
	// because the fatal path overwrites it and the EXIT path puts the old
	// one back — a mutation that dropped it changed nothing.
	if r.ask(r.sem().BuiltinSyntaxErrorFatal, "a parse failure inside a special builtin being fatal") {
		r.fatalQuiet()
	}
}

// reportTrapParseFailureAtFiringLine writes the failure with the *runtime*
// location in front of it rather than the parse one.
//
// ksh93 alone, and the two lines in it are different numbers on purpose:
//
//	trap "echo a
//	if" USR1        set on line 2, fired from line 5
//
//	w5.sh: line 5: syntax error at line 6: `if' unmatched
//
// The location names where the trap fired and the wording names where in the
// body the parse gave out. The line is left out when it is the first, which
// is the same rule this dialect's other location style uses — and an EXIT
// trap counts as firing on line 1, so an EXIT body's failure carries none.
func (r *Runner) reportTrapParseFailureAtFiringLine(err error, body string) {
	d := r.diag()
	loc := d.prefixWithoutLine(r.name(), "")
	if at := r.firedAt(); at > 1 {
		loc = d.prefix(r.name(), "", false, at)
	}
	r.parseErrf("%s%s\n", loc, d.ParseFailure(err))
	r.parseErrf("%s", d.echoLine(r.name(), "", d.ParseFailureLine(err), err, body))
}

// shiftParseError moves a parse failure's lines by an offset, so a failure in
// text that was parsed on its own can name the lines the shell counts it at.
func shiftParseError(err error, by int) error {
	var se *syntax.Error
	if by == 0 || !errors.As(err, &se) {
		return err
	}
	moved := *se
	moved.Pos.Line += int32(by)
	if moved.ConstructLine > 0 {
		moved.ConstructLine += by
	}
	if moved.EndLine > 0 {
		moved.EndLine += by
	}
	return &moved
}

func (r *Runner) stmt(ctx context.Context, st *syntax.Stmt) error {
	// A substitution somewhere below this shell could not parse its body, and
	// in the dialects that say so that ends the script rather than the
	// subshell it was written in. Taken here because this is the one point
	// every command passes through, and before the handlers because nothing
	// after the failure is the script's to run. See substitutionstop.go.
	if status, stopped := r.takeScriptStop(); stopped {
		// The status is the failure's and not whatever the command that held
		// the word happened to report. They are the same number wherever the
		// shell that failed is the one that stops, and two different numbers
		// where it is not — see scriptStop.status.
		r.status = status
		// The same kind the failure was raised under one shell down, and
		// for the same reason: what comes out of the box is the error that
		// shell reported, so a boundary above — an interactive prompt most
		// of all — has to see an error rather than a request to stop
		// (#3300). Without it `( v=$(echo hi; for) )` typed at a prompt
		// ended the session where the plain shape had been fixed, which is
		// the half a fix at the raise site alone cannot reach.
		r.ctl, r.abandon, r.errexitStopped = controlExit, abandonSubstParse, false
		return nil
	}
	// A death the shell sent itself and has held for its EXIT trap, which
	// the dialect that waits for the next command takes here. See
	// selfaimeddeath.go.
	if r.takeTheSelfAimedDeath() {
		return nil
	}
	// Whatever arrived while the previous command ran. A shell finishes what
	// it is doing and runs the handler between commands, which is measured
	// and unanimous — so this is the point where a signal becomes visible.
	// Unless a compound's word held a handler for the first command after
	// it to finish. See headerhandler.go.
	if !r.handlerAwaitsACommand {
		r.runPendingTraps(ctx)
	}
	// A copy's arrival is answered here in every shell, so nothing is left
	// for a redirection's end to decide. See copysignalmoment.go.
	r.copyWait = copyWait{}
	// And, in a command substitution's body, the shell's own, in the
	// dialect that runs them while the body runs. See substhandlers.go.
	r.runTheShellsHandlersInABody(ctx)
	if r.ctl != controlNone {
		return nil
	}
	// A statement is text the shell is running, so whatever `command` made
	// survivable is behind us: the word covers the builtin it named and not
	// the commands that builtin goes on to run. Cleared rather than saved,
	// because runWithoutFunctions is the only setter and it puts back what
	// it found.
	r.throughCommandWord = false
	// And the ERR trap has not fired for whatever this statement is about
	// to leave behind. See Runner.errTrapFired: the clear has to be here,
	// at the head of a statement, so that a compound clears it before its
	// body runs and still sees the body's firing when it is judged itself.
	r.errTrapFired = false
	// And which handler, if any, has taken it — see
	// Runner.errTookTheFailure, whose clear belongs at the same place and
	// for the same reason.
	r.errTookTheFailure = false
	// And the mark the statement before it may have left — see
	// Runner.unjudged. Cleared here rather than where it is read, so a
	// construct that sets it and is then not judged at all (a `time` clause
	// inside an `if` condition, say) leaves nothing behind for the statement
	// after it.
	r.unjudged = false
	// And where this statement is, which is not Runner.line: that is set by
	// the *command* dispatcher, and a `&` statement never reaches it in this
	// shell — the clone runs the command and records the line on its own
	// copy. A script whose last statement is a background job therefore left
	// `line` at whatever the statement before it had, or at nought. The two
	// sentences a leaving shell writes about its jobs are located from here
	// for exactly that reason: `sleep 3 &` as the whole of a script is the
	// ordinary way to reach them. See Runner.jobsAtExitName.
	r.lastStmtLine = r.lineOf(st.Pos())
	// And, at the top of the text, the mark a killed notice is located at.
	// See noticeline.go.
	r.markATopLevelStatement(st)
	// Counted before the handlers run, so the compound this statement may be
	// can tell afterwards whether its body ran a statement of its own. See
	// Runner.stmtSerial.
	r.stmtSerial++
	serial := r.stmtSerial
	r.statusBefore = r.status
	if st.Coprocess {
		// Before Background, because a coprocess is a background job with
		// pipes on its named streams rather than an ordinary one, and the
		// two ways of starting it differ in more than the streams.
		return r.coprocStmt(ctx, st)
	}
	if st.Background {
		if r.backgroundsOnlyItsLast(st) {
			return r.listBehindItsLast(ctx, st)
		}
		return r.background(ctx, st)
	}
	if err := r.sublistExpr(ctx, st.Expr); err != nil {
		return err
	}
	// This unit has now run a command, which is what an operand-less `exit`
	// or `return` reports in the one column that reports anything but `$?`.
	// Here rather than at each place a status is written, because a
	// statement is the thing the register counts: see interp/unitstatus.go,
	// where a brace group starting no unit is the control.
	r.unitRanACommand = true
	if _, isChain := st.Expr.(*syntax.BinaryExpr); !isChain && !lastIsNegated(st.Expr) &&
		(!reportsItsBody(st.Expr) || r.stmtSerial == serial) {
		// A chain judges itself, inside expr, because only its final operand
		// counts and only when that operand actually ran.
		if p, ok := st.Expr.(*syntax.Pipeline); ok && len(p.Cmds) > 1 {
			// A pipeline whose last element ran in this shell is judged by
			// the dialect's reading of that element. See judgePipeline.
			//
			// With the line record pointed at the pipeline while it is
			// judged, because the ERR trap fires from in there and its body
			// reads `$LINENO`. The elements ran in copies of this runner, so
			// nothing moved the shell's own record off whatever ran before
			// the pipeline: measured 2026-09-23 against bash 5.3.20, `trap
			// 'echo trap: $LINENO' ERR` over `echo 2` on line 4 and `false |
			// false | false` on line 5 wrote `trap: 5` there and `trap: 4`
			// here, with the traced prefix `++[5]` against `++[4]`. It is the
			// ERR half of what #4332 fixed for DEBUG, and it is put back
			// afterwards for the reason that one is: the statement holding
			// the pipeline has not moved.
			//
			// **No test can kill the restore**, and that is recorded rather
			// than left for the next reader to hunt: the next command's own
			// dispatch sets the record again, and the two places that might
			// read it in between do not. An EXIT trap's `$LINENO` is the
			// trap's own line — `exit@1` in bash 5.3.20 and here, with or
			// without `set -e` ending the script on the failing pipeline — and
			// nothing else runs between the judging and that dispatch. It
			// stays because leaving a record pointed at a statement that has
			// finished is a fact waiting to be read wrongly.
			saved := r.line
			r.line = r.lineOf(p.Pos())
			r.judgePipeline(ctx)
			r.line = saved
		} else {
			r.checkErrExit(ctx)
		}
	}
	// A `set -e` or `${x?word}` stop this statement raised inside a call
	// fires the EXIT trap here, in the dialects that run it with the calls
	// standing. See Runner.runExitTrapInsideTheStoppingCall.
	r.runExitTrapInsideTheStoppingCall(ctx)
	return nil
}

// reportsItsBody reports whether a statement is a compound command that
// answers with the status the last statement of its body left — a group, a
// loop, an `if`, a `case` — rather than with a status of its own.
//
// Such a statement is not judged by `set -e` or the ERR trap once its body
// has run a statement, because that statement was already judged or was
// exempt. Judged, a failure has already stopped the script or fired the trap
// and there is nothing left to add. Exempt — the left operand of an `&&` that
// short-circuited, a `!`, a condition — and judging the compound in its place
// ends the script over a status the shell was told not to act on:
//
//	set -e; for i in 1 2; do [ "$i" = 3 ] && echo three; done; echo survived
//
// writes `survived` in bash 5.3.20, bash 3.2, zsh 5.9.2, ksh93u+ 2012 and
// dash, and ended at 1 here in every column (#3344). POSIX XCU 2.8.1 says the
// same of `set -e`: a compound other than a subshell whose status came from a
// failure while the option was being ignored is not a failure it sees.
//
// A compound whose body never ran is still judged, because then the status is
// the compound's own: `{ :; } >/nonexistent/f` fails at the redirection.
// A subshell is not in the list, because its status is a child's exit — the
// child's own judgment happened in a copy — and every shell judges it.
func reportsItsBody(e syntax.Expr) bool {
	p, ok := e.(*syntax.Pipeline)
	if !ok || p.Negated || len(p.Cmds) != 1 {
		return false
	}
	return commandReportsItsBody(p.Cmds[0])
}

// commandReportsItsBody is reportsItsBody asked of one command, which is the
// question a pipeline's last element needs as well as a statement.
func commandReportsItsBody(c syntax.Command) bool {
	switch c.(type) {
	case *syntax.Group, *syntax.TryClause, *syntax.IfClause, *syntax.LoopClause,
		*syntax.ForClause, *syntax.ForArithClause, *syntax.CaseClause,
		*syntax.SelectClause, *syntax.RepeatClause:
		return true
	}
	return false
}

// lastIsNegated reports whether the command `set -e` would judge carries a
// `!`. Negation tests a status rather than requiring success, so `! true`
// yields 1 and does not end the script — measured, and unanimous.
//
// It asks about the *last* operand for the same reason the `&&` rule does:
// that is the one whose status the statement reports.
func lastIsNegated(e syntax.Expr) bool {
	switch x := e.(type) {
	case *syntax.BinaryExpr:
		return lastIsNegated(x.Y)
	case *syntax.Pipeline:
		return x.Negated
	case *syntax.TimeClause:
		// A bang on either side of `time` tests the status rather than
		// requiring success: `set -e; time ! false` carries on.
		return x.Negated || lastIsNegated(x.Pipeline)
	}
	return false
}

// checkErrExit judges a statement that failed: the ERR trap fires here, and
// `set -e` then ends the script.
//
// One place, after a whole statement, because that is the granularity the
// shells use: `false | true` does not fire and `true | false` does, and both
// are one statement whose status is the pipeline's. The ERR trap shares the
// gate — measured, a failure inside an `if` condition, an `&&` operand or a
// `!` fires neither — and fires whether or not `set -e` is on, which is also
// measured and unanimous among the shells that have the condition. When both
// apply, the trap runs first and the script then stops, in that order.
func (r *Runner) checkErrExit(ctx context.Context) {
	// An error the shell is giving up over is judged in one dialect before
	// it goes on unwinding. See errTrapForAGiveUp.
	r.errTrapForAGiveUp(ctx)
	if r.status == 0 || r.ctl != controlNone || r.unjudged {
		return
	}
	// The implicit return is asked first because it is the one judgement a
	// tested context does not exempt all the way down: its exemption is
	// reset at every call, so a function called from an `if` condition
	// still takes it inside its own body. See Runner.callTested, and
	// Semantics.FailureTakesAnImplicitReturn for what was measured.
	implicitReturn := r.takesAnImplicitReturn()
	if r.tested != 0 && !implicitReturn {
		return
	}
	if r.arithZeroLeft && (r.errexit || implicitReturn || r.errTrapIsSet()) &&
		!r.ask(r.sem().ArithCommandZeroIsAFailure, "an `(( ))` whose value is zero being a failure `set -e` and ERR see") {
		return
	}
	pipefailOnly := r.pipefailRaised
	// Whether a handler has already taken this failure, read *before* the
	// trap below can take it here. See Runner.errTookTheFailure.
	taken := r.errTookTheFailure
	// The ERR trap keeps the plain exemption, so a tested context that only
	// the implicit return reached fires nothing and marks nothing.
	if r.tested == 0 {
		// Once per failure, not once per level that reports it. `set -e` is
		// deliberately outside this guard: it judges the statement it is
		// given and a failure inside a compound has already ended the script
		// before the compound is reached, so nothing here changes what it
		// stops for.
		if !r.errTrapFired {
			r.runErrTrap(ctx)
		}
		// Installed rather than fired, which is the `trap "" ERR` row on
		// Runner.errTookTheFailure.
		if r.errTrap != nil {
			r.errTookTheFailure = true
		}
		if r.ctl != controlNone {
			// The trap's own action already ended the script — its `exit`
			// wins, and judging the statement again would overwrite the
			// status that action chose.
			return
		}
	}
	if !r.errexit || r.tested != 0 {
		// `set -e` declined, so the implicit return is what is left. It is
		// asked second because **`set -e` outranks it where a shell has both
		// on**: measured 2026-09-25, `f() { setopt localoptions errexit
		// errreturn; false; print x }; f; print "post st=$?"` ends the shell
		// at 1 in zsh 5.9.2 and writes nothing, where the return alone would
		// have left the function and written `post st=1` at 0. The same
		// holds whichever of the two is the global and whichever is the
		// local, so it is the pair and not the order the script set them in.
		if implicitReturn && !taken {
			// A pipefail-only failure is one the implicit return sees
			// wherever `set -e` does, which is the same question and not a
			// second one: zsh is the only shell with the option and answers
			// Yes to both. Measured the same day — `setopt errreturn
			// pipefail; f(){ false | true; print x; }; f` writes nothing and
			// leaves 1.
			if pipefailOnly &&
				!r.ask(r.sem().ErrexitSeesPipefailFailure, "an implicit `return` for a failure only pipefail saw") {
				return
			}
			// Exactly what the `return` builtin sets, and nothing else:
			// where the transfer lands, what an `always` half makes of it
			// and whether the script ends are all already `return`'s own,
			// and answering any of them a second time here is how the two
			// spellings drift. See biReturn, and
			// Runner.transferEndsTheShell for the `always` half.
			r.returnSeenStatus = r.status
			r.ctl = controlReturn
		}
		return
	}
	// Asked only here, where the answer decides something. A pipeline whose
	// failure came only from pipefail is a failure one shell does not stop
	// for — but with `set -e` off, or with the statement's failure already
	// accounted for, nothing turns on it and the core must not refuse.
	if pipefailOnly &&
		!r.ask(r.sem().ErrexitSeesPipefailFailure, "`set -e` stopping for a failure only pipefail saw") {
		return
	}
	// The status is the failing command's, not a status of its own —
	// `set -e; exit` reports what failed.
	//
	// abandonKind is set rather than left at whatever the failing statement
	// happened to leave: this is a request to stop, and reading it as an
	// error the shell reported would let a boundary that gives up one file
	// catch a `set -e` the shell has already decided to end over.
	r.ctl, r.abandon, r.errexitStopped = controlExit, abandonRequested, true
}

// takesAnImplicitReturn reports whether the failure in hand is one
// [Semantics.FailureTakesAnImplicitReturn] turns into a `return`.
//
// The axis is read directly rather than through ask, because it is off in
// every dialect until an option turns it on: a shell that has never heard of
// `ERR_RETURN` would otherwise refuse, by name, at every failing command it
// ran. Unspecified is therefore the same answer as No here, which is the one
// place in this file that is true.
func (r *Runner) takesAnImplicitReturn() bool {
	return r.sem().FailureTakesAnImplicitReturn == Yes && r.tested == r.callTested
}

func (r *Runner) expr(ctx context.Context, e syntax.Expr) error {
	switch x := e.(type) {
	case *syntax.BinaryExpr:
		// Only the *last* command of an `&&`/`||` chain is subject to
		// `set -e`. The tree is left-associative, so everything but the
		// final operand is inside X, and one counter covers the lot.
		r.tested++
		if x.Op == syntax.TokAndAnd {
			r.andLeftOperand++
		}
		// The list's own DEBUG firing has already been made for the whole
		// of it, so each operand is armed to make none — see
		// Runner.sublistFired. Armed per operand rather than read at the
		// firing site, because it is consumed by the first pipeline that
		// sees it and must not reach the commands *inside* that operand.
		r.armSublistOperand(x.X)
		err := r.expr(ctx, x.X)
		if x.Op == syntax.TokAndAnd {
			r.andLeftOperand--
		}
		r.tested--
		if err != nil {
			return err
		}
		// What arrived while the left side ran — from a copy the left side
		// ran, or from another process — answered before the list goes on
		// and showing the left side's status. See
		// answerArrivalsBeforeTheListGoesOn. A handler that ended the shell
		// ends the list; a left side that stopped on its own is judged below
		// as before.
		if r.ctl == controlNone {
			r.answerArrivalsBeforeTheListGoesOn(ctx, r.status)
			if r.ctl != controlNone {
				return nil
			}
		}
		if x.Op == syntax.TokAndAnd && r.status == 0 && r.finishedConditionAbandoned &&
			r.ctl == controlExit && r.abandon == abandonError &&
			r.ask(r.sem().AndAfterAFinishedConditionFails,
				"an `&&` behind a `[[ ]]` that ran to its end after its arithmetic failed") {
			// See Semantics.AndAfterAFinishedConditionFails.
			r.status = 1
			return nil
		}
		// && runs the right side when the left succeeded, || when it failed.
		// Both are one level and left-associative, which the tree already
		// encodes; nothing here re-decides it.
		runRight := (x.Op == syntax.TokAndAnd) == (r.status == 0)
		if !runRight {
			// The chain short-circuited, so the final operand never ran and
			// there is nothing for `set -e` to judge: `false && :` leaves
			// status 1 and does not end the script.
			return nil
		}
		if job := r.theJobFor(x); job != nil {
			// The last pipeline of a list the `&` binds to alone: it is
			// the job, and nothing here judges it. See andorbackground.go.
			return r.startTheLastAsTheJob(ctx, x, job)
		}
		r.armSublistOperand(x.Y)
		key := "||"
		if x.Op == syntax.TokAndAnd {
			key = "&&"
		}
		pop := r.openRuntime(key)
		err = r.expr(ctx, x.Y)
		pop.undo()
		if err != nil {
			return err
		}
		if !lastIsNegated(x.Y) {
			r.checkErrExit(ctx)
		}
		return nil
	case *syntax.Pipeline:
		return r.pipeline(ctx, x)
	case *syntax.TimeClause:
		if hold, ok := r.holdACommandsJobSlot(true); ok {
			defer hold.release()
		}
		if r.openTrace != nil {
			// As a loop does. See Runner.writeHandedTextOnEntry.
			r.writeHandedText()
		}
		return r.timeClause(ctx, x)
	}
	return r.unsupported(fmt.Sprintf("%T", e))
}

func (r *Runner) pipeline(ctx context.Context, p *syntax.Pipeline) error {
	// Whether this pipeline waits for a child is its own question, and the
	// answer is the enclosing one's too: a call that ran a program has.
	r.runAHeldHeaderHandlerBeforeAPipe(ctx, p)
	outerWaited := r.waitedForAChild
	r.waitedForAChild = false
	// Here, around pipelineRun, rather than beside the defers in it: Go
	// open-codes a function's defers only while its returns times its
	// defers stay at fifteen or under, and with this one among them the
	// body was over, so every statement paid for a deferred-call record and
	// the unwinder that walks it (#6423).
	defer func() { r.waitedForAChild = r.waitedForAChild || outerWaited }()
	return r.pipelineRun(ctx, p)
}

// pipelineRun is pipeline once the wait it tracks for the enclosing one has
// been set aside.
func (r *Runner) pipelineRun(ctx context.Context, p *syntax.Pipeline) error {
	// An operand of an `&&`/`||` list whose firing was made once for the
	// whole list makes none of its own — not the pipeline's, and not the
	// head or the simple command's firing one element would otherwise make.
	// Read and dropped here, so nothing nested inside this pipeline inherits
	// it. See Runner.sublistFired.
	quiet := r.sublistOperand
	r.sublistOperand = false
	// The pipeline's own DEBUG firing is held here rather than in an
	// element's slot: what it precedes is the whole statement, so a
	// dialect that fires behind the command fires behind the last element
	// and not behind the first. See Runner.debugAfterScope.
	if r.debugTrapRunsBehindTheCommand() {
		defer r.debugAfterScope(ctx)()
	}
	// Consumed here so that only the timed clause's own body is measured
	// per element — a pipeline nested anywhere inside one of its elements
	// is that element's work, not a row of the report.
	timing := r.timedPipeline
	r.timedPipeline = nil
	if timing != nil {
		timing.grow(p.Cmds)
	}
	timed := r.timedClause
	r.timedClause = false
	if p.Negated {
		// A negated pipeline is a status being *tested*, so `set -e` is
		// suspended for the whole of it — and the suspension is inherited,
		// exactly as an `if` condition's is. Skipping only the judgement of
		// the finished statement, which is what lastIsNegated does, leaves a
		// failure *inside* what the negation ran free to end the script:
		//
		//	set -e; f() { false; echo body; }; ! f; echo end
		//	set -e; ! { false; echo body; }; echo end
		//
		// bash, ksh93 and dash print both lines and carry on; so does zsh
		// for the group. This shell printed neither and stopped, which is
		// the shape `set -e` is least forgiving of — a script that says
		// "I am testing whether this fails" was ended by the failure it
		// asked about. Counted here rather than in stmt so that it covers
		// the pipeline wherever one is reached from.
		r.tested++
		defer func() { r.tested-- }()
	}
	outerTested := r.tested
	if p.Negated {
		outerTested--
	}
	r.pipefailRaised = false
	switch {
	case len(p.Cmds) == 0:
		// A `!` written with no pipeline after it, which one grammar flag
		// admits. Nothing runs, so the status the negation below inverts is
		// a success — `true; !` and `false; !` both answer 1, measured, so
		// what came before it is not carried through.
		r.status = 0
	case len(p.Cmds) == 1:
		if p.Negated {
			// See Runner.negatedSole. Restored rather than cleared: a
			// negated pipeline of one can hold a body with another inside
			// it, and clearing would hand the inner element the outer `!`.
			saved, savedCall := r.negatedSole, r.negatedSoleCalled
			r.negatedSole, r.negatedSoleCalled = p, false
			defer func() { r.negatedSole, r.negatedSoleCalled = saved, savedCall }()
		}
		if timing != nil {
			// One element, run in the current shell like any other single
			// command; the element's externals bill its slot for as long
			// as it runs.
			saved, savedElem := r.elemCPU, r.timedElem
			r.elemCPU, r.timedElem = &timing.elems[0].cpu, &timing.elems[0]
			start := time.Now()
			r.elementFired = r.elementFired || quiet
			err := r.command(ctx, p.Cmds[0])
			timing.elems[0].wall = time.Since(start)
			r.elemCPU, r.timedElem = saved, savedElem
			if err != nil {
				return err
			}
		} else {
			r.elementFired = r.elementFired || quiet
			if err := r.command(ctx, p.Cmds[0]); err != nil {
				return err
			}
		}
		r.recordSingleStatus(p)
	default:
		before, began := r.line, r.status
		if err := r.runPipeline(ctx, p, timing, timed, quiet); err != nil {
			return err
		}
		// Every element is a child of the shell in the shells this models.
		r.waitedForAChild = true
		// A fatal signal from outside that landed while the shell waited:
		// what the EXIT trap reads for it. See outsidedeath.go.
		r.aPipelineGaveUpForADeath(began)
		// A pipeline is not a command, so nothing dispatched it and nothing
		// moved the line record onto it, and where every element ran in a
		// copy nothing moved it at all: what the shell said or ran next,
		// before the next command, named the statement in front of the
		// pipeline. Measured 2026-11-01 under `-c`, `:` on line 2 and `{ kill
		// -USR1 $$; } | /bin/cat` on line 4: `trap 'echo L=$LINENO' USR1`
		// writes `L=4` in ksh93u+ and zsh 5.9.2 (here `L=2`), and bash 5.3.20
		// locates the warnings of Diagnostics.WaitingSignalLostItsTrap at the
		// pipeline's line (#7170). An element that ran in this shell has moved
		// it already, and keeps what it set.
		if r.line == before {
			r.line = r.pipelineLine(p)
		}
		// What an element aimed at the body this pipeline runs in, answered
		// as the wait for it ends. See answerCopiesAsTheWaitEnds.
		r.answerCopiesAsTheWaitEnds(ctx, r.status)
	}
	// What arrived from another process while the pipeline ran, answered as
	// it ends and before a `!` inverts its status — after it, in the one case
	// of one dialect's. See answerArrivalsAsThePipelineEnds.
	r.settleWhatAChildSent()
	inverts := p.Negated && p != r.jobsOwnBang && r.negationInverts()
	afterTheNegation := inverts && r.handlerSeesTheNegatedStatus(p)
	if !afterTheNegation && r.ctl == controlNone {
		r.answerArrivalsAsThePipelineEnds(ctx)
		if r.ctl != controlNone {
			return nil
		}
	}
	if inverts {
		// `!` applies to the whole pipeline and inverts its status.
		if r.status == 0 {
			r.status = 1
		} else {
			r.status = 0
		}
		r.judgeANegatedCall(ctx, outerTested)
	}
	if afterTheNegation {
		r.answerArrivalsAsThePipelineEnds(ctx)
	}
	if r.selfHandlersAfterTheNegation {
		// What the negated `kill` sent the shell. See
		// Runner.killIsTheNegatedCommand.
		r.selfHandlersAfterTheNegation = false
		r.runPendingTraps(ctx)
	}
	return nil
}

// judgeANegatedCall puts the inverted status of `! f` to `set -e` in the one
// dialect that judges it — see Semantics.ErrexitJudgesANegatedCall. Only where
// the negation's sole command was a function call or an `eval`, and only where
// nothing around the negation is tested.
func (r *Runner) judgeANegatedCall(ctx context.Context, outerTested int) {
	if !r.negatedSoleCalled || outerTested != 0 || r.status == 0 ||
		r.sem().ErrexitJudgesANegatedCall != Yes {
		return
	}
	r.tested = outerTested
	defer func() { r.tested = outerTested + 1 }()
	r.checkErrExit(ctx)
}

// noteANegatedCall records that the command now running as the sole element
// of a negated pipeline is a function call or an `eval`. See
// judgeANegatedCall.
func (r *Runner) noteANegatedCall(c syntax.Command) {
	if r.negatedSole != nil && len(r.negatedSole.Cmds) == 1 && c == r.negatedSole.Cmds[0] {
		r.negatedSoleCalled = true
	}
}

// negationInverts reports whether the `!` in front of a pipeline moves the
// status.
//
// Always, when the pipeline ran: inverting is the whole of what a `!` is for,
// and no shell disagrees. The question is only for `set -n`, where nothing
// under the negation ran and the status being inverted was reported by no
// command — six of the seven panel columns leave it alone there and zsh
// inverts it anyway. See Semantics.UnrunNegationInvertsTheStatus, where the
// panel is measured.
//
// The vector is read only under `set -n`, so an ordinary negated pipeline
// neither consults it nor can refuse over it: asking on the running route
// would make `! grep -q pat file` unanswerable in the core, which is a
// question the shells never posed.
func (r *Runner) negationInverts() bool {
	if r.ctl == controlExit {
		// The shell is ending, and a status it is ending *with* is not a
		// status the `!` was testing. Measured 2026-09-17 on zsh 5.9.2, a
		// script file, each inside `( … )` so the number is readable:
		// `! exit 3` leaves 3, `! set -A 1bad v` leaves the 0 that refusal
		// leaves, and `! typeset "a[b c]"=v` leaves its 0 — where inverting
		// gave 0, 1 and 1. A command that merely *failed* is still inverted,
		// which is the control: `! nosuchcommand` is 0 there and here.
		//
		// This was reachable before and wrong in one direction only; the
		// refusals that leave 0 made it wrong in the other as well, which is
		// how it was found (#3504).
		return false
	}
	if !r.noexec {
		return true
	}
	return r.ask(r.sem().UnrunNegationInvertsTheStatus,
		"a `!` inverting the status of a pipeline `set -n` never ran")
}

func (r *Runner) command(ctx context.Context, c syntax.Command) error {
	// The pipe this command may be a pipeline element on belongs to *this*
	// command's redirection list and to no command inside it. Moved here
	// rather than taken by the list itself, because a group or a function
	// body with no redirections runs no list at all — see
	// Runner.ownPipeMultio.
	r.ownPipeMultio()
	defer func() { r.pipeMultioOwn = pipeAsAMultioTarget{} }()
	// And whether its list is the tail's. See Runner.tailPutsNothingBack.
	r.listOnTheTail = r.isTail(c)
	// A DEBUG firing this command holds until it has run is flushed here, on
	// the way back out — see Runner.debugAfterScope for why the slot is the
	// command's and not the runner's. Installed only in the one state that
	// holds anything, because this is the door every command in the shell
	// goes through and the other five columns must not pay a closure for a
	// question they answer the other way.
	if r.debugTrapRunsBehindTheCommand() {
		defer r.debugAfterScope(ctx)()
	}
	// What else a command puts back on its way out is put back by a function
	// of its own, entered only by the kinds that have something to put back.
	// This door is every command in the shell, and a function whose deferred
	// calls the compiler cannot inline — one with as many ways out as the
	// body below — runs the runtime's deferred-call machinery at every
	// return whether or not anything was deferred: the two above, inlined,
	// cost nothing like it. Measured at about 8% of a loop of `[[ ]]` and
	// `(( ))` in a Linux profile while every command paid it (#6423).
	//
	// Where the shell has got to: once a loop is done the shell is back where
	// it was before it — measured on ksh93u+, `:` on line 2 and then a loop
	// on lines 3-5 locates a later failure at line 2 — and a subshell never
	// moved it, its parentheses included. Except that the arithmetic form's
	// header counts as run: the same `:` and an arithmetic loop on lines 3-5
	// is line 3.
	var err error
	switch c.(type) {
	case *syntax.LoopClause, *syntax.ForClause, *syntax.SelectClause, *syntax.Subshell:
		err = r.commandPuttingTheLineBack(ctx, c)
	case *syntax.ForArithClause:
		err = r.commandLeavingItsHeaderLine(ctx, c)
	default:
		err = r.commandAt(ctx, c)
	}
	// A command has finished, so the status it left is what `$?` reads from
	// here on, whatever a substitution in its words held. Released on the way
	// out rather than on the way in, because a command inside a `case` body
	// or a function the command called still reads what was held. See
	// Semantics.StatusSkipsTheCommandsOwnSubstitutions.
	r.statusHeldPastASubstitutionSet = false
	r.statusPastASignalEndSet = false
	return err
}

// commandPuttingTheLineBack runs a loop or a subshell and puts back the line
// the shell had reached before it. See Runner.command.
//
// Read at the entry rather than beside the line record below, which is where
// it was read while this was one function: nothing between the two writes the
// field, and the one route that returns before the record — `set -n` — leaves
// it as it found it, so putting it back there is putting back what is there.
func (r *Runner) commandPuttingTheLineBack(ctx context.Context, c syntax.Command) error {
	reachedBefore := r.reachedLine
	defer func() { r.reachedLine = reachedBefore }()
	return r.commandAt(ctx, c)
}

// commandLeavingItsHeaderLine runs an arithmetic `for` and leaves the shell
// at the line of its header. See Runner.command.
//
// Not under `set -n`, which records no line for the command and so had no
// line to leave it at.
func (r *Runner) commandLeavingItsHeaderLine(ctx context.Context, c syntax.Command) error {
	if r.noexec {
		return r.commandAt(ctx, c)
	}
	at := r.commandLine(c)
	defer func() { r.reachedLine = at }()
	return r.commandAt(ctx, c)
}

// commandAt is the rest of Runner.command, and defers nothing.
func (r *Runner) commandAt(ctx context.Context, c syntax.Command) error {
	// Whatever ended the last command is not what ends this one. Cleared
	// here rather than beside each assignment to status, because this is the
	// one door every command goes through.
	r.diedOfSig = 0
	if r.noexec {
		// `set -n` — commands are read and never executed, and nothing turns
		// it back off: even `set +n` is a command. Syntax errors still
		// surface, because they happen on the way in, not here.
		//
		// The words of a *simple* command are still read in one column, far
		// enough to raise what reading them raises. Returning here is what
		// keeps every compound silent without a rule of its own: a group, a
		// subshell, an `if`, a loop, a `case` and a function body are all
		// declined on this line, so nothing in a body is ever reached. See
		// interp/noexecwords.go.
		if x, simple := c.(*syntax.SimpleCmd); simple {
			// The line first, because the refusal is located and the
			// location is this command's own. Nothing else the block below
			// records belongs to a command that is not going to run.
			if c != nil {
				r.prevLine, r.line = r.line, r.commandLine(c)
			}
			r.readWordsWithoutRunning(x)
		}
		return nil
	}
	// A fatal signal from another process that the shell has been handed to
	// die of stops it at this door, the way an interrupt does below: a
	// statement boundary is not soon enough for the second command of a
	// `&&` list. Before the status the next command begins with is recorded,
	// because the EXIT trap is shown the one the interrupted command began
	// with. See outsidedeath.go.
	if r.takeOutsideDeath() || r.takeTheSelfAimedDeath() || r.stopForTheBodysDeath() {
		return nil
	}
	// Where this command begins, not where the statement holding it did.
	// `true &&` on one line and the command on the next is two commands and
	// two lines, and every shell in the panel reports the second at its own
	// — taking the statement's line named the operator's instead, so a
	// not-found on line 12 of a `&&` chain was reported at the line the chain
	// started on.
	if c != nil {
		// Guarded because this dispatcher already tolerated a nil command —
		// it falls through to unsupported(%T) and reports rather than
		// crashing. Our own parser never produces one, so no test can see
		// the difference; an embedder building a tree by hand can, and this
		// package is a library.
		r.prevLine, r.line = r.line, r.commandLine(c)
		r.reachedLine = r.line
		r.statusWhenTheCommandBegan = r.status
		// A command after a `.` is where the script stopped, if it stops
		// here, and not the file the `.` read. See Runner.dotStoppedAt.
		r.dotStoppedAt = dotStop{}
		switch c.(type) {
		case *syntax.Group, *syntax.Subshell, *syntax.NamespaceClause:
			// A grouping's head is not a statement, so it does not advance
			// the count of the last statement entered. What runs *inside* a
			// brace group does, at this level; what runs inside a subshell
			// advances the clone's copy and goes with it. See
			// Runner.enteredLine.
		default:
			r.enteredLine = r.line
		}
	}
	// And this door is where an interrupt has to be noticed, because for a
	// loop of the shell's own commands there is no other: nothing in `while
	// :; do echo tick; done` blocks, waits or returns to anywhere else.
	//
	// *After* the line is recorded, and that is not tidiness. Giving up the
	// line means naming the line to give up, and on the first command of a
	// chunk the number is still zero — so an interrupt taken there matched no
	// statement, and everything after it on the line ran as though nothing
	// had happened.
	if r.takeInterrupt() {
		return nil
	}
	// And the same door for a caller that has asked the run to stop. Beside
	// the interrupt rather than in the loop drivers, for the reason the
	// interrupt is here: this is the one place a loop of the shell's own
	// commands passes through. See cancel.go.
	//
	// Returning here is a fast exit rather than the thing that stops the
	// command: canceled() sets the control flow, and every dispatcher below
	// refuses once that is set. Measured by mutation — dropping the return
	// leaves the behavior identical, and the difference is only whether a
	// stopped shell walks through a command's bookkeeping to find out it is
	// not running it.
	if r.canceled() {
		return nil
	}
	if c != nil {
		// And what the command *is*, for the one message that says a
		// command back rather than naming it: a signal that ends one is
		// reported with the command written out. See Runner.recordKilled.
		r.recordKilled(c)
	}
	// The input a pipeline's pipe replaced reaches this command's *words*
	// and no further. A compound command's body, a function's body and an
	// `eval`'s program all run after the element's redirections are in
	// place, and the shell that parts from the panel here agrees with it at
	// every one of them — `printf "PIPE\n" | { cat <(cat); }` reads the
	// pipe in all five. So anything that is not one simple command drops it
	// on the way in. See Runner.shellStdin.
	if _, simple := c.(*syntax.SimpleCmd); !simple {
		r.shellStdin = nil
	}
	// A command that is not a simple one fires the DEBUG trap here, where
	// the dialect's reading says a head fires at all. After the line record
	// and before the dispatch, so the trap names the head's own line, and an
	// action that sets control flow takes the command it was about to
	// precede with it — the same two rules the simple-command site follows.
	//
	// A function's body is the exception and is not a head in any column,
	// however it is written: measured, no shell in the panel writes a head
	// for one, though the one that writes most of them writes a head for a
	// `{ }` standing on its own. The caller says so for the one dispatch;
	// see callFuncAs, which fires the separate entry head itself.
	//
	// A pipeline element whose firing the pipeline itself has already made —
	// or deliberately withheld — is the other exception, and it covers the
	// simple site below as well as this one, which is why it is read here
	// and handed down rather than left in the field. Read and cleared at
	// this one door so that nothing *inside* the element inherits it; those
	// commands are commands in their own right and fire as usual.
	r.arithZeroLeft = false
	fired := r.elementFired
	r.elementFired = false
	head := !r.suppressedHead
	r.suppressedHead = false
	if head && !fired {
		r.debugCompoundHead(ctx, c)
		if r.debugTrapStopped() {
			return nil
		}
	}
	var err error
	if holdsAJobSlot(c) && c != r.bodyHoldsNoSlot {
		err = r.dispatchHoldingAJobSlot(ctx, c, fired)
	} else {
		err = r.dispatch(ctx, c, fired)
	}
	// What a compound's word sent the shell and held for a command to end.
	// See headerhandler.go.
	r.runAHeldHeaderHandler(ctx)
	return err
}

// dispatchHoldingAJobSlot runs a command that holds a job slot while it runs.
// A function of its own for the reason Runner.command gives.
func (r *Runner) dispatchHoldingAJobSlot(ctx context.Context, c syntax.Command, fired bool) error {
	_, brace := c.(*syntax.Group)
	if hold, ok := r.holdACommandsJobSlot(!brace); ok {
		defer hold.release()
	}
	return r.dispatch(ctx, c, fired)
}

// dispatch runs a command once Runner.command has recorded it.
func (r *Runner) dispatch(ctx context.Context, c syntax.Command, fired bool) error {
	if r.openTrace != nil {
		// A loop, an `if` and a subshell write the text a substitution's
		// child was handed. See Runner.writeHandedTextOnEntry.
		r.writeHandedTextOnEntry(c)
	}
	if _, simple := c.(*syntax.SimpleCmd); !simple && r.marksANoticeLine() {
		// Inside a compound command, which may move the mark a killed
		// notice is located at. See noticeline.go.
		return r.endedACommand(c, r.dispatchInANoticeScope(ctx, c, fired))
	}
	return r.endedACommand(c, r.dispatchByKind(ctx, c, fired))
}

// dispatchInANoticeScope is dispatchByKind inside the scope a compound command
// opens for the mark a killed notice is located at. A function of its own so
// that dispatch, which every command passes through, defers nothing.
func (r *Runner) dispatchInANoticeScope(ctx context.Context, c syntax.Command, fired bool) error {
	defer r.leaveANoticeScope(r.enterANoticeScope(c))
	return r.dispatchByKind(ctx, c, fired)
}

// dispatchByKind runs a command by what kind of command it is.
func (r *Runner) dispatchByKind(ctx context.Context, c syntax.Command, fired bool) error {
	switch x := c.(type) {
	case *syntax.SimpleCmd:
		// A simple command is the one kind that can *run* the failure it
		// reports — a function call, a `.`, an `eval` — and the dialects
		// disagree about whether it is then a second place the ERR trap
		// fires. Whether an ERR trap was set when the command began is part
		// of one column's answer, so it is read here, before the command
		// runs, and not afterwards when the body may have set one.
		set := r.errTrapIsSet()
		r.execSerial = 0
		serial := r.stmtSerial
		began := r.status
		err := r.simple(ctx, x, fired)
		// What a `$( … )` in it aimed at this shell, answered as it ends and
		// inside whatever redirection it is in. See answerCopiesAsTheWaitEnds.
		if err == nil {
			r.answerCopiesAsTheWaitEnds(ctx, began)
		}
		// What a function body, an `eval` or a `.` ended on is theirs; the
		// command reporting it is not an arithmetic command.
		r.arithZeroLeft = false
		// Whether this command was handed to the exec path rather than run
		// by the shell itself: a command a body ran is at a later statement,
		// so a function whose body ran an external command still ran here.
		// See Runner.lastSimpleRanOnPath.
		r.lastSimpleRanOnPath = r.execSerial == serial && serial != 0
		r.reopenErrJudgment(set)
		return err
	case *syntax.Group:
		if x != r.openRunBody {
			return r.underRuntime(ctx, "{", x)
		}
		r.openRunBody = nil
		return r.group(ctx, x)
	case *syntax.NamespaceClause:
		return r.namespaceClause(ctx, x)
	case *syntax.TryClause:
		return r.tryClause(ctx, x)
	case *syntax.Subshell:
		return r.subshell(ctx, x)
	case *syntax.IfClause:
		return r.ifClause(ctx, x)
	case *syntax.LoopClause:
		key := "while"
		if x.Until {
			key = "until"
		}
		return r.underRuntime(ctx, key, x)
	case *syntax.ForClause:
		return r.underRuntime(ctx, "for", x)
	case *syntax.ForArithClause:
		return r.forArithClause(ctx, x)
	case *syntax.CaseClause:
		return r.underRuntime(ctx, "case", x)
	case *syntax.FuncDecl:
		return r.funcDecl(x)
	case *syntax.TestClause:
		return r.testClause(ctx, x)
	case *syntax.SelectClause:
		return r.underRuntime(ctx, "select", x)
	case *syntax.RepeatClause:
		return r.underRuntime(ctx, "repeat", x)
	case *syntax.AnonFunc:
		return r.anonFunc(ctx, x)
	case *syntax.ArithCmdClause:
		return r.arithCmd(ctx, x)
	case *syntax.CoprocClause:
		return r.coprocClause(ctx, x)
	}
	return r.unsupported(fmt.Sprintf("%T", c))
}

// underRuntime runs a compound command with the dialect's run-time record of
// it open — see Runner.openRuntime — and closes it on the way out. A function
// of its own for the reason Runner.command gives.
func (r *Runner) underRuntime(ctx context.Context, key string, c syntax.Command) error {
	defer r.openRuntime(key).undo()
	switch x := c.(type) {
	case *syntax.Group:
		r.openRunBody = nil
		return r.group(ctx, x)
	case *syntax.LoopClause:
		return r.loop(ctx, x)
	case *syntax.ForClause:
		return r.forClause(ctx, x)
	case *syntax.CaseClause:
		return r.caseClause(ctx, x)
	case *syntax.SelectClause:
		return r.selectClause(ctx, x)
	case *syntax.RepeatClause:
		return r.repeatClause(ctx, x)
	}
	return r.unsupported(fmt.Sprintf("%T", c))
}

// onlyCommandsOwnOptions says whether the words behind a line's modifiers
// leave it with nothing to run: none at all, or — behind `command` — only the
// `-p` and `--` that `command` takes for itself. Measured on zsh 5.9.2,
// `v=1 command -p` and `v=1 command --` leave `$_` and drop the value as `v=1
// command` does, where `command -v` is a lookup of nothing and sets `$_`.
//
// A word behind `--` is the command and never an option, whatever it is
// spelled: `command -- -p` runs `-p` and is `command not found: -p` at 127
// in zsh 5.9.2, as in bash 5.3, ksh93 and dash (#7122).
func onlyCommandsOwnOptions(rest []string, stoppedAtCommand bool) bool {
	for i, w := range rest {
		if !stoppedAtCommand || (w != "-p" && w != "--") {
			return false
		}
		if w == "--" {
			return i == len(rest)-1
		}
	}
	return true
}

// unsupported refuses rather than silently doing nothing.
func (r *Runner) unsupported(what string) error {
	return fmt.Errorf("not implemented yet: %s", what)
}

// simple runs a simple command. fired says the pipeline this command is an
// element of has already made — or withheld — its DEBUG firing, so there is
// none to make here; see Semantics.DebugTrapPipelines and Runner.elementFired.
func (r *Runner) simple(ctx context.Context, c *syntax.SimpleCmd, fired bool) error {
	if len(r.lang().DeclarationReservedWords) > 0 {
		saved := r.reservedCommand
		r.reservedCommand = r.declaresByReservedWord(c)
		defer func() { r.reservedCommand = saved }()
	}
	if r.inbox != nil || r.tailCmd != nil || r.lastElementsCommand != nil || r.jobsLastElement {
		// And where this shell has a last command, which it may become
		// rather than fork. See tailexec.go. And where it is running a
		// pipeline's last element that is one command in braces, which a
		// held interrupt reads. See holdingInterrupts. And in the last
		// element of a job's pipeline, whose fork may become one. See
		// jobbodykilled.go.
		saved := r.runningSimple
		r.runningSimple = c
		defer func() { r.runningSimple = saved }()
	}
	if r.timedElem != nil {
		saved := r.timedElemDirect
		r.timedElemDirect = r.timedElem.node == syntax.Command(c)
		defer func() { r.timedElemDirect = saved }()
	}
	// The DEBUG trap fires here, before anything about the command is even
	// expanded. A simple command fires it in every column that has the
	// condition; which *compound* heads fire it as well is the dialect's
	// answer and is fired from the dispatcher — see debugCompoundHead, whose
	// table replaced a claim written here that a compound heading fires
	// nothing, which no column in the panel does. An action that exits takes
	// the command it was about to precede with it.
	//
	// And this is where the command is recorded as the one the shell is
	// running, before its own words are expanded — so a command reading the
	// parameter that names it reads itself. See RunningCommand.
	//
	// The record is written whether the firing was made here or by the
	// pipeline this command is an element of: what a pipeline withholds is
	// the *firing*, and an element that did not record itself would leave
	// the parameter reading whichever element the pipeline fired for last.
	// Measured — `echo "A:[$BASH_COMMAND]" | sed …` names the `echo` in bash
	// 5.3.15, not the `sed`.
	r.recordRunning(c, WholeCommand)
	// This frame has now run something, for the one diagnostic that asks —
	// see Frame.ran. Marked on the way *out* so that the command raising a
	// refusal is still the frame's first, and by captured index rather than
	// by reading the top of the stack at exit, because a call made from here
	// pushes and pops frames of its own in between.
	//
	// The first token's word, for the one message that asks where in the
	// command a substitution stands. Put back rather than cleared: a command
	// substitution's body runs in a runner of its own, but a function called
	// from here runs in this one and its commands must not leave their
	// answer behind for the caller's next word.
	//
	// One deferred call for the two, which are independent of each other.
	fi := len(r.frames) - 1
	savedFirstWord := r.commandFirstWord
	defer func() {
		r.commandFirstWord = savedFirstWord
		if fi >= 0 && fi < len(r.frames) {
			r.frames[fi].ran = true
		}
	}()
	r.commandFirstWord = firstTokenWord(c)
	// What this command says about its own operands, put back when it is
	// over: a builtin can run a builtin, and the inner command's answers must
	// not be the outer one's. Saved together and restored by one deferred
	// call rather than one each, because a defer is a cost every command
	// pays and the six are independent fields restored in any order (#6353).
	savedDash := r.dashPrecommand
	savedExecName := r.execName
	savedOperands, savedDeclArgv := r.declarationOperands, r.declarationArgv
	savedLexed := r.lexedSubscriptOperands
	savedSourceClosed := r.sourceClosedSubscriptOperands
	savedArrayOperands := r.arrayOperands
	savedRejoined := r.operandWasRejoined
	savedTracedInTurn, savedOwed := r.operandsTracedInTurn, r.emptyKeyWarningsOwed
	// And what this command records about itself, which is set aside and
	// not only saved: a command run in the middle of this one — a function
	// this one calls, which may be this very node again — starts with none
	// of this one's records, and this one gets them back when it ends. See
	// interp/commandrecords.go (#6989).
	outerRecords := r.commandRecords
	r.commandRecords = commandRecords{}
	// And the command a substitution in its words belongs to, put back by the
	// same deferred call: one more defer here takes simple past what the
	// compiler inlines. See Runner.continuationsBeforeASubstitution.
	savedSimple := r.expandingSimple
	if r.diag().SubstitutionBodySkipsTheCommandsContinuations {
		r.expandingSimple = c
	}
	defer func() {
		r.expandingSimple = savedSimple
		r.dashPrecommand = savedDash
		r.execName = savedExecName
		r.declarationOperands, r.declarationArgv = savedOperands, savedDeclArgv
		r.lexedSubscriptOperands = savedLexed
		r.sourceClosedSubscriptOperands = savedSourceClosed
		r.arrayOperands = savedArrayOperands
		r.operandWasRejoined = savedRejoined
		r.operandsTracedInTurn, r.emptyKeyWarningsOwed = savedTracedInTurn, savedOwed
		r.commandRecords = outerRecords
	}()
	if assignmentsAlone(c) {
		return r.assignmentsAloneCommand(ctx, c, fired)
	}
	if plain, valued := r.plainBuiltinShape(c); plain {
		return r.plainBuiltinCommand(ctx, c, fired, valued)
	}
	return r.simpleCommand(ctx, c, fired)
}

// simpleCommand is the rest of Runner.simple. The steps of its walk over
// the words that only some words take are methods of their own below it,
// from takeADeclarationsOperand to matchTheHeldWords (#7907).
func (r *Runner) simpleCommand(ctx context.Context, c *syntax.SimpleCmd, fired bool) error {
	waits := r.debugTrapWaitsForTheWords(fired)
	if !r.startSimpleCommand(ctx, fired || waits) {
		return nil
	}
	started := r.running
	// Whatever this command's process substitutions opened is closed when the
	// command is done, whether it turned out to be a builtin, a function or
	// something on PATH.
	//
	// Here rather than beside the exec, which was where it started and was
	// wrong: `echo hi > >(tr a-z A-Z)` never reaches an exec at all, so the
	// pipe stayed open, `tr` waited for an end-of-file that was never coming,
	// and the substitution simply produced nothing.
	//
	// Only this command's own — see scopeProcSubs, which is that rule and is
	// shared with the other road into an expansion, a compound command's
	// redirections.
	defer r.scopeProcSubs()()
	// What a declaration's operand opens, closed where the command gives up
	// before its route. See interp/declarationredirsahead.go.
	defer r.putBackTheRedirectionsOpenedAhead(ctx, r.holdTheRedirectionsOpenedAhead())
	// `=cmd` is resolved across the whole command before any of it is
	// expanded, which is measured rather than assumed: `echo [[a == a]]`
	// reports the `==` and never reaches the `[[a`, so zsh has finished this
	// phase before pathname expansion begins on the first word.
	//
	// The words it rewrites are copies, and so is the command that holds
	// them: the tree is the program, and a function body that kept the path
	// its first call resolved went on running that path after PATH changed
	// (#6433). written is the command as the tree holds it, for the checks
	// that ask which node is running.
	written := c
	var args []*syntax.Word
	for i, w := range c.Args {
		// Only a word that opens with `=` can move, and asking that first
		// keeps the brace scan off every other word (#6496). See
		// Runner.resolveAnEqualsWord.
		if opensWithAnEquals(w) {
			args = r.resolveAnEqualsWord(c, args, i, w)
		}
	}
	if args != nil {
		resolved := *c
		resolved.Args = args
		c = &resolved
	}
	if r.theWordsAreGivenUp(c) {
		return nil
	}
	// Sized for one field a word, which is what nearly every command line
	// is; growing it from nothing was an allocation per word (#2508, #6353).
	argv := make([]string, 0, len(c.Args))
	// The leading words are scanned for the dialect's precommand modifiers
	// before any word is matched against the filesystem, which is the only
	// order `noglob` can be honored in: what it switches off is the stage
	// that would otherwise already have expanded the words behind it. See
	// precommand.go for the family and what was measured about each of them.
	scanning := len(r.precommands) > 0
	noglob := false
	// The `-` modifier, which the command carries all the way to its argv[0]
	// rather than spending here. See PrecommandDash.
	dash := false
	// Whether the scan *read a modifier at all*, taken away or kept, and
	// whether one of them was the word whose own no-command form is defined.
	// Neither is the same question as whether the command has any words left.
	// See the refusal below.
	sawModifier, sawRedirectionForm := false, false
	// Whether the scan stopped at `command`, which is the one modifier whose
	// no-command form throws the whole line away. See the no-redirection
	// half of the commandless rule below.
	stoppedAtCommand := false
	// `exec`'s own options, read before the match where the dialect reads
	// them there. See Runner.execOptionWordsAhead.
	var execScan execOptionScan
	// Whether the next field is the name `builtin` was given, which one
	// dialect looks up before any word behind it is matched. See
	// Semantics.BuiltinNameIsLookedUpBeforeGlobbing.
	builtinNameNext := false
	// How many of the words in argv the scan itself put there. A command
	// whose only words are modifiers has nothing to run; one with a word
	// behind them has.
	modifierWords := 0
	// The words `set -k` takes out of the argument list and puts in front of
	// the command, in the order they were written. Collected here and applied
	// below by rewriting the command, so that from the moment one is promoted
	// it is an ordinary prefix assignment and every axis that already answers
	// for one answers for it — whether it reaches a child's environment,
	// whether it outlives a call, what `set -x` writes for it. See
	// keywordassign.go.
	var promoted []*syntax.Assign
	// Where in argv the declaration operands land, for the trace. See
	// Runner.declarationOperands.
	var operandAt []int
	// The operands stored one at a time as they are reached, in the column
	// that does, and what that walk holds for the operands behind each. Put
	// back at the end of the command as the backstop; the walk releases it
	// once every operand is expanded. See interp/declarationinturn.go. Kept
	// for the next declaration once the command is over — see
	// interp/scopespares.go.
	var turn *operandsInTurn
	// The assignment prefix's values, held under their names while a
	// declaration's operands expand in the columns that work through the
	// prefix first, and put back beneath what the walk held. See
	// interp/prefixoperandorder.go.
	var prefixHeld heldPrefix
	defer func() {
		turn.release(r, &prefixHeld)
		r.spares.releaseTurn(turn)
	}()
	// Whether that walk gave the command up: a frozen entry it refused, or an
	// axis nobody answered. Either has said what it costs.
	prefixStopped := false
	// A declaration's plain words, expanded ahead of its first assignment
	// operand in the dialect that does. See
	// interp/declarationplainwordsahead.go.
	var plainAhead plainWordsAhead
	// How much of argv had been built when each of the command's words was
	// reached, which is what puts an array-literal operand back at the index
	// it was written at. See interp/operandwrittenorder.go.
	// On this frame for a command of up to eight words, which is nearly all
	// of them; it is read once below and never kept.
	var argvBefore0 [8]int
	var lexedAt, sourceClosedAt []string
	// The words' fields, expanded and waiting for the pathname stage, and
	// the positions whose operands wait to be read after it. On this frame
	// for the same reason argvBefore is. See interp/pathnamestage.go.
	var waiting0 [8]heldGlob
	var lexedFrom0 [2]int
	held := heldWords{waiting: waiting0[:0], argvBefore: argvBefore0[:0], lexedFrom: lexedFrom0[:0]}
	if len(c.Args) > len(waiting0) {
		// A longer command — a `setopt` of several names is the common one —
		// is sized once for its words rather than outgrowing the frame's
		// eight and being copied (#6423).
		held.argvBefore = make([]int, 0, len(c.Args))
		held.waiting = make([]heldGlob, 0, len(c.Args))
	}
	endGlobUnit := r.beginGlobUnit()
	// A refusal of a pattern in the command's words is held for this
	// command, over whatever the substitutions in its words run. See
	// interp/programglobrefusal.go.
	defer r.openWordList()()
	// A failed expansion in a declaration's words leaves `$?` alone, in the
	// dialect that says so: set word by word, since only the words after a
	// declaration's name are its own. See
	// Semantics.FailedExpansionInADeclarationOrCaseSetsNoStatus.
	keepsTheStatus := r.sem().FailedExpansionInADeclarationOrCaseSetsNoStatus == Yes
	statusBefore := r.failedExpansionStatus
	// And any command's words keep a failing status, in the dialect that
	// says so — see Semantics.FailedExpansionInACommandKeepsAFailingStatus.
	// The rule the words are read under outside a declaration's own. See
	// Runner.theWordsRule.
	wordsRule := r.theWordsRule(statusBefore)
	failedUnder, declaredYet := statusBefore, false
	// Whether the stage runs as the walk goes once a declaration's
	// assignment operand is reached, rather than once at the end. See
	// Semantics.DeclarationWordsAreMatchedInTurnFromAnAssignment.
	matchesInTurn := r.sem().DeclarationWordsAreMatchedInTurnFromAnAssignment == Yes
	// How many written words open the command as modifiers, so that the word
	// at i names the command when i is no more than this. See
	// leadingModifierWords.
	namedAfter := r.leadingModifierWords(c.Args)
	for i, w := range c.Args {
		held.argvBefore = append(held.argvBefore, len(argv))
		// Whether the word is written `name=…` or `name+=…`, read once: the
		// three questions below each used to scan the word for itself.
		// Never asked of the first word, which names the command.
		var assignShaped, appendShaped bool
		if i > 0 {
			_, _, appends, shaped := r.declarationNameSplit(w)
			assignShaped, appendShaped = shaped && !appends, shaped && appends
		}
		failedUnder = r.failedUnderTheWord(keepsTheStatus, failedUnder)
		// From the first assignment operand on, which the two rules below
		// read. An array-literal operand counts as one, though it is not
		// among the words (#7005).
		if (keepsTheStatus || matchesInTurn) && i > 0 && len(argv) > 0 &&
			(declaredYet || r.anAssignmentOperandOfADeclaration(c, w, argv, assignShaped || appendShaped)) {
			declaredYet = true
		}
		r.readTheWordUnder(keepsTheStatus, declaredYet, wordsRule)
		if r.expandErr || r.ctl == controlExit {
			// The command is abandoned at its first failed expansion rather
			// than diagnosing every word that would fail. Unanimous in the
			// panel: `printf "[%s]" "${(q)x}" "${(qq)x}"` writes one line in
			// all six columns, and `set -u; printf "[%s]" "$a" "$b"` names
			// only `a`. Both wrote one line per bad word here.
			break
		}
		if matchesInTurn && declaredYet && len(held.waiting) > 0 {
			// The words held so far are matched before this one is
			// expanded, and before the operand's own value or the prefix
			// in front of the command: zsh's order behind a declaration's
			// assignment operand, where a refusal leaves every later word
			// unexpanded. See
			// Semantics.DeclarationWordsAreMatchedInTurnFromAnAssignment
			// (#7125).
			argv, operandAt, lexedAt = r.matchTheHeldWords(argv, &held, operandAt, lexedAt,
				statusBefore, modifierWords, stoppedAtCommand)
			held.matched()
			if r.pathnameStageStopped() {
				break
			}
		}
		// A declaration utility's `name=value` arguments are assignments and
		// expand as ones, which is what keeps `typeset -i n=3*3` from being
		// read as a pattern. Only after the first word is expanded is it
		// known which utility this is, so the test is inside the loop.
		// **Not `len(argv) > 0`.** What this asks is whether the word is the
		// command word, and the command word is the *first written* one —
		// `$e c=7` with `$e` empty leaves `c=7` an argument, not a command
		// name. Reading it off argv instead made a word that nothing had yet
		// expanded into the command, so `set -k` never saw it and the shell
		// ran `c=7` and reported 127. Measured 2026-09-20 on bash 5.3.20,
		// bash 3.2.57 and ksh93u+ 2012-08-01, which agree on every probe:
		// `set -k; e=; $e c=7` is `st=0` with `c` holding 7, and `$e $e c=12`
		// is the same (#3903).
		//
		// A declaration is still asked about only where there is a command
		// word to be a declaration: with argv empty there is no utility yet,
		// so the word is an ordinary promotion and the axis below is never
		// reached.
		if assignShaped {
			var step wordStep
			argv, step = r.readAnAssignmentShapedWord(ctx, c, i, w, argv, operandWalk{
				&operandAt, &sourceClosedAt, &promoted, &prefixHeld, &turn, &prefixStopped, &plainAhead, statusBefore,
			})
			if step == wordStopsTheLoop {
				break
			}
			if step == wordIsTaken {
				continue
			}
		}
		// An appending operand, `typeset x+=v`. A second reading beside
		// assignNameSplit rather than a loosening of it — see
		// interp.appendNameSplit for why the two cannot be one — and gated
		// on the grammar flag that gives a dialect the operator at all,
		// because the panel splits exactly there.
		//
		// Measured 2026-09-19, `set -x; export x+=q*` in a directory
		// holding a file named `x+=q1`, a script file under
		// `env -i PATH=/usr/bin:/bin LC_ALL=C`:
		//
		//	bash 5.3.20	`+ export 'x+=q*'`	the word is an assignment
		//	bash 3.2.57	the same        	…
		//	zsh 5.9.2  	`export x+='q*'` 	…
		//	ksh93u+    	`+ x+='q*'`      	…
		//	dash 0.5.12	`+ export x+=q1` 	an ordinary word, matched
		//	BusyBox ash	`+ export 'x+=q1'`	…
		//
		// The same three take it and the same two leave it for splitting:
		// `v="a b"; export x+=$v` reaches BusyBox ash's trace as two words,
		// `'x+=a' b`. So this is the grammar's `name+=value` in operand
		// position and not a rule of its own, and the flag is the gate.
		//
		// Which of the three then *accepts* the name `x+` is a later and
		// separate question — zsh and ksh93 refuse it, bash appends — and
		// that is Semantics.DeclarationTakesAnAppendOperand, which was
		// answering about a word that had already been split (#3772).
		appendOperand := appendShaped && len(argv) > 0 &&
			r.declarationCommand(c, argv)
		if appendOperand && r.lang().AppendAssign {
			// The appending spelling of the same operand, so the same
			// ordering question with the same answer.
			var on bool
			if argv, on = r.takeADeclarationsOperand(ctx, c, i, w, argv, operandWalk{
				&operandAt, &sourceClosedAt, &promoted, &prefixHeld, &turn, &prefixStopped, &plainAhead, statusBefore,
			}); !on {
				break
			}
			continue
		}
		if len(c.Redirs) > 0 && r.redirsOpenedAhead == nil && len(argv) > 0 &&
			anArrayOperandIsWrittenAhead(c, w) && r.openTheRedirectionsAtTheOperand(ctx, c, argv) {
			// A word behind an array operand is behind the first assignment
			// operand. See interp/declarationredirsahead.go.
			prefixStopped = true
			break
		}
		operandStart := len(argv)
		// The word naming the command is not a tilde context, whatever its
		// shape — measured, and decided by where the word is written rather
		// than by what the words in front of it came to. See
		// interp/equalscontextposition.go.
		restorePosition := func() {}
		if i <= namedAfter {
			restorePosition = r.outsideTheEqualsContextWord()
		} else if r.equalsOpensATildeContextFor(c, argv, i) {
			restorePosition = r.equalsTildeContextWord()
		}
		// expandWord split in two, so the match can be decided between the
		// halves rather than before the word is read.
		fields, kept := r.builtinDeclarationOperand(c, argv, i, w)
		if !kept {
			if taken, ahead := plainAhead.take(i); ahead {
				// Expanded already, ahead of the operands. See
				// interp/declarationplainwordsahead.go.
				fields = taken
			} else if lit, plain := r.plainLiteralWord(w); plain {
				// expandWordEscaped's own answer for a plain word, held in
				// the runner's one-field scratch rather than in a slice of
				// its own. Safe because nothing between here and the end of
				// this iteration expands anything or keeps the slice: the
				// field is copied into argv below.
				r.plainScratch[0] = lit
				fields = r.plainLiteralFields(r.plainScratch[:])
			} else if v, plain := r.plainParamWord(w); plain {
				// The same, for an unquoted `$name` of a plain scalar.
				r.plainScratch[0] = v
				fields = r.plainLiteralFields(r.plainScratch[:])
			} else {
				fields = r.expandWordEscaped(w)
			}
		}
		// Put down before the next word rather than at the end of the
		// command: only the word this armed it for stands in that position.
		restorePosition()
		// Over fields and not over words: one word can produce several and
		// the front of that list is what carries the modifier —
		// `c=(noglob echo); $c a[b]c` prints the three characters.
		if execScan.reading || builtinNameNext {
			fields, argv, noglob, builtinNameNext = r.takeTheWordsAModifierAsks(
				fields, argv, noglob, builtinNameNext, &execScan,
			)
		}
		if scanning && len(fields) > 0 {
			if m, ok := r.precommand(fields[0]); !ok {
				scanning = false
			} else {
				// The rest of the scan, from the modifier the fields open
				// with. See Runner.scanThePrecommands.
				var s precommandScan
				fields, argv, s = r.scanThePrecommands(m, fields, argv, precommandScan{
					scanning, noglob, dash, sawModifier, sawRedirectionForm,
					stoppedAtCommand, builtinNameNext, modifierWords,
				}, &execScan)
				scanning, noglob, dash, sawModifier, sawRedirectionForm = s.scanning, s.globOff, s.dash,
					s.sawModifier, s.sawRedirectionForm
				stoppedAtCommand, builtinNameNext, modifierWords = s.stoppedAtCommand, s.builtinNameNext,
					s.modifierWords
			}
		}
		// The fields go onto the list expanded and not yet matched: the
		// pathname stage runs over the whole list once every word is
		// expanded, below, or behind a declaration's assignment operand
		// before the next word is, above. Behind the command's name a
		// refusal there may be the program's, which is what armed carries.
		// See interp/pathnamestage.go (#6768).
		argv, held.waiting = holdGlob(argv, held.waiting, fields, noglob, !scanning && len(argv) > modifierWords)
		// Behind a declaration's first assignment operand, a refusal of the
		// stage leaves `$?` as any other failure there does. Measured
		// 2026-10-30 on zsh 5.9.2 with `(exit 3);` in front: `typeset y=1
		// *nomatch*`, `typeset y=1 z *(Z)` and `typeset y=1 a[` exit 3,
		// `typeset *nomatch* y=1` and `typeset y *nomatch*` exit 1 (#7005).
		held.waiting[len(held.waiting)-1].declared = keepsTheStatus && declaredYet
		if appendOperand && len(argv) == operandStart+1 {
			// One field, so there is a single position to record. A word that
			// split has none, and nothing in the panel splits one. Whether
			// the match leaves it one field is asked after the stage.
			operandAt = append(operandAt, operandStart)
		}
		// The same one-field rule, for the same reason, and the fact is about
		// the word as *written*: whether the brackets of a subscripted
		// operand stood outside every quoting construct. See
		// Runner.lexedSubscriptOperands.
		if len(argv) == operandStart+1 && wordBracketsAreLexed(w) {
			held.lexedFrom = append(held.lexedFrom, operandStart)
		}
	}
	failedUnder = r.failedUnderTheLastWord(keepsTheStatus, failedUnder, statusBefore)
	r.failedExpansionStatus = statusBefore
	// Every word is expanded, so the pathname stage runs over the list now,
	// word by word, and stops at the first word it refuses. See
	// matchTheHeldWords (#6768). Nothing is held after this, so nothing is
	// emptied.
	argv, operandAt, lexedAt = r.matchTheHeldWords(argv, &held, operandAt, lexedAt,
		statusBefore, modifierWords, stoppedAtCommand)
	return r.finishTheWordsAndHandThemOn(ctx, c, written, argv, theExpandedWords{
		failedUnder:        failedUnder,
		statusBefore:       statusBefore,
		modifierWords:      modifierWords,
		stoppedAtCommand:   stoppedAtCommand,
		endGlobUnit:        endGlobUnit,
		waits:              waits,
		started:            started,
		sawModifier:        sawModifier,
		sawRedirectionForm: sawRedirectionForm,
		dash:               dash,
		operandAt:          operandAt,
		lexedAt:            lexedAt,
		sourceClosedAt:     sourceClosedAt,
		promoted:           promoted,
		prefixStopped:      prefixStopped,
	}, held.argvBefore, &prefixHeld, &turn)
}

// The steps of simpleCommand's walk over its words that only some words
// take: a declaration's operand, an assignment-shaped word, a precommand
// modifier, and the pathname stage over what the walk has held. Each is
// reached behind the check that already decided the word takes it, so a
// plain word pays for none of them (#7907).

// operandWalk is what simpleCommand keeps of the declaration's operands as
// its walk reaches them, for the steps that store one. The pointers are to
// simpleCommand's own variables, which it reads once the walk is over.
type operandWalk struct {
	operandAt      *[]int
	sourceClosedAt *[]string
	promoted       *[]*syntax.Assign
	prefixHeld     *heldPrefix
	turn           **operandsInTurn
	prefixStopped  *bool
	plainAhead     *plainWordsAhead
	statusBefore   failedExpansionStatus
}

// anAssignmentOperandOfADeclaration says whether w, behind the command word
// argv opens with, is an assignment operand of a declaration: shaped as
// one, or an array-literal operand written before it, which is not among
// the words (#7005).
func (r *Runner) anAssignmentOperandOfADeclaration(
	c *syntax.SimpleCmd, w *syntax.Word, argv []string, shaped bool,
) bool {
	return (shaped || anArrayOperandIsWrittenBefore(c.Assigns, w)) && r.declarationCommand(c, argv)
}

// wordStep is what a step of the walk did with the word it was given.
type wordStep uint8

const (
	// wordGoesOn: the step left the word to the rest of the loop.
	wordGoesOn wordStep = iota
	// wordIsTaken: the step put the word where it goes; on to the next.
	wordIsTaken
	// wordStopsTheLoop: the walk is over, as a failed expansion ends it.
	wordStopsTheLoop
)

// takeADeclarationsOperand stores w, the declaration's operand written at i,
// as it is reached. It says whether the walk goes on, which it does not
// where an axis asked about the word went unanswered.
func (r *Runner) takeADeclarationsOperand(
	ctx context.Context, c *syntax.SimpleCmd, i int, w *syntax.Word, argv []string, walk operandWalk,
) ([]string, bool) {
	if r.unspecified {
		return argv, false
	}
	// The prefix first, in the two columns that work through it before they
	// reach the operand. Here rather than anywhere earlier because *here* is
	// where the word is known to be a declaration's operand at all, and an
	// ordinary command's argument is expanded before its prefix everywhere.
	// See interp/prefixoperandorder.go. A value there that would not expand
	// is the prefix's failure and not this word's, so it is given up under
	// the rule outside the declaration's words (#8066). See
	// interp/prefixoperandfailure.go.
	//
	// And behind the redirections, where the dialect opens them here. See
	// interp/declarationredirsahead.go. The plain words behind it before all
	// of that, where the dialect expands them first. See
	// interp/declarationplainwordsahead.go.
	if !r.expandThePlainWordsAhead(c, argv, i, walk.plainAhead) {
		return argv, false
	}
	if r.openTheRedirectionsAtTheOperand(ctx, c, argv) ||
		!r.prefixAheadOfTheOperandCarriesOn(c.Assigns, argv, walk.prefixHeld, walk.statusBefore) {
		*walk.prefixStopped = true
		return argv, false
	}
	// The prefix's line, still open while the operand expands. See
	// interp/prefixoperandline.go.
	line := r.takeThePrefixLineForTheOperand()
	// Stored and traced as it is reached, in the column that does, with the
	// literal operands written in front of it settled before its word
	// expands — see interp/declarationinturn.go.
	turn, on := r.reachOperandInTurn(ctx, c, w, argv, *walk.turn)
	*walk.turn = turn
	if !on && turn != nil && turn.stopped {
		line.close(r)
		return argv, false
	}
	*walk.operandAt = append(*walk.operandAt, len(argv))
	argv = append(argv, r.expandADeclarationsAssignArg(w))
	line.close(r)
	argv = r.storeOperandInTurn(argv, turn, c, c.Args[i+1:])
	if turn != nil && turn.stopped {
		return argv, false
	}
	*walk.sourceClosedAt = recordASourceClosedSubscript(*walk.sourceClosedAt, w, argv)
	return argv, true
}

// readAnAssignmentShapedWord is the walk's step for w, written at i in the
// shape `name=value`: a promotion under `set -k`, a declaration's operand,
// or an argument expanded as an assignment's value.
func (r *Runner) readAnAssignmentShapedWord(
	ctx context.Context, c *syntax.SimpleCmd, i int, w *syntax.Word, argv []string, walk operandWalk,
) ([]string, wordStep) {
	declaring := len(argv) > 0 && r.declarationCommand(c, argv)
	// `set -k` takes the word before the declaration route can, where the
	// dialect says it reaches that far. bash's does and ksh93's does not,
	// which is measured and is why this is asked rather than assumed — see
	// Semantics.KeywordPromotesADeclarationsOperand. A non-declaring command
	// never asks it.
	if r.keywordAssignments && r.keywordPromotable(w) &&
		(!declaring || r.ask(r.sem().KeywordPromotesADeclarationsOperand,
			"`set -k` reaching a declaration utility's own operand")) {
		if a := r.keywordAssign(w); a != nil {
			*walk.promoted = append(*walk.promoted, a)
			return argv, wordIsTaken
		}
	}
	if r.unspecified {
		return argv, wordStopsTheLoop
	}
	if declaring {
		var on bool
		if argv, on = r.takeADeclarationsOperand(ctx, c, i, w, argv, walk); !on {
			return argv, wordStopsTheLoop
		}
		return argv, wordIsTaken
	}
	if r.operandsKeepTheirAssignments && r.sem().TheFirstUnquotedEqualsInAWordOpensATildeContext == Yes {
		// One shell's `kshtypeset` beside its `magicequalsubst`: an
		// assignment-shaped argument of *any* command is expanded as an
		// assignment's value and not split. Measured 2026-10-02 on zsh
		// 5.9.2, `print -l split=$(echo maybe not)` writes one line with both
		// options on and two with either off, and `x$(echo a b)` beside it is
		// still two (#5155).
		return append(argv, r.expandAssignArg(w)), wordIsTaken
	}
	return argv, wordGoesOn
}

// resolveAnEqualsWord resolves w, the word of c written at i, which opens
// with `=`, into args: a copy of c's words, made the first time one moves.
func (r *Runner) resolveAnEqualsWord(c *syntax.SimpleCmd, args []*syntax.Word, i int, w *syntax.Word) []*syntax.Word {
	// A word with braces in it is answered a name at a time, after the braces
	// made them, unless `shfileexpansion` puts `=` first: zsh 5.9.2 writes
	// `/bin/ls =` for `print ={ls,}` and refuses `{ls,}` with the option on
	// (#5155).
	if _, braced := findBraceFrom(w.Spans, cursor{0, 0}); braced && !r.shFileExpansion {
		return args
	}
	if moved := r.expandEquals(w); moved != w {
		if args == nil {
			args = slices.Clone(c.Args)
		}
		args[i] = moved
	}
	return args
}

// theWordsAreGivenUp says whether c is given up before any of its words is
// expanded: a `=cmd` that failed, or an `rm *` the person declined.
func (r *Runner) theWordsAreGivenUp(c *syntax.SimpleCmd) bool {
	if r.expandErr {
		// Only what this pass just set. Testing r.ctl here as well made every
		// *later* command in an already-abandoned script report a fresh
		// failure of its own.
		r.failedExpansion()
		return true
	}
	if r.declinesRmStar(c) {
		// The person at the terminal said no, which is asked before any word
		// is matched: `rm d/*` with no `d` is the question and not `no
		// matches found`. See interp/rmstar.go.
		r.status = 1
		r.failedExpansion()
		return true
	}
	return false
}

// theWordsRule is the rule a command's words are read under outside a
// declaration's own, statusBefore being the rule the command was reached
// under, and puts it in force.
func (r *Runner) theWordsRule(statusBefore failedExpansionStatus) failedExpansionStatus {
	// A loop around it still ends at 1 whatever `$?` held: measured on zsh
	// 5.9.2, `for i in 1; do (exit 6); print $((1/0)); done` exits 1, and so
	// does a function doing the same called from a loop's body, where the
	// function called outside one exits 6. The loop sets that as the error
	// leaves it — see Runner.leavingALoopOnAnError.
	if statusBefore == failedExpansionSetsTheStatus &&
		r.sem().FailedExpansionInACommandKeepsAFailingStatus == Yes {
		r.failedExpansionStatus = failedExpansionKeepsAFailingStatus
		return failedExpansionKeepsAFailingStatus
	}
	return statusBefore
}

// failedUnderTheLastWord is failedUnderTheWord once the walk is over, where
// the last word failed and the loop ended on it. Inlined.
func (r *Runner) failedUnderTheLastWord(
	keepsTheStatus bool, failedUnder, statusBefore failedExpansionStatus,
) failedExpansionStatus {
	if keepsTheStatus && r.expandErr && failedUnder == statusBefore {
		return r.failedExpansionStatus
	}
	return failedUnder
}

// failedUnderTheWord is the rule a failed expansion was read under, for the
// report after the walk: failedUnder until a word has failed, and then the
// rule that word was read under. Inlined, and asked of every word.
func (r *Runner) failedUnderTheWord(keepsTheStatus bool, failedUnder failedExpansionStatus) failedExpansionStatus {
	if keepsTheStatus && r.expandErr {
		// The word that failed was read under the rule set for it, and its
		// failure is reported after the walk.
		return r.failedExpansionStatus
	}
	return failedUnder
}

// readTheWordUnder sets the rule the next word is read under, in the dialect
// where a failed expansion in a declaration's words leaves `$?` alone: the
// rule outside the declaration's words, wordsRule, until its first
// assignment operand, and from there on its own. Inlined, and asked of every
// word.
func (r *Runner) readTheWordUnder(keepsTheStatus, declaredYet bool, wordsRule failedExpansionStatus) {
	if !keepsTheStatus {
		return
	}
	// Measured, `local $((1/0))` and `local -a $((1/0))` leave 1, and
	// `local x=1 $((1/0))` leaves 0, and `typeset -a a=(1) *nomatch*`
	// leaves 3 behind `(exit 3);` too.
	r.failedExpansionStatus = wordsRule
	if declaredYet {
		r.failedExpansionStatus = failedExpansionKeepsTheStatus
	}
}

// precommandScan is what simpleCommand's scan for precommand modifiers has
// read so far. It is the walk's own variables, gathered only for the length
// of a scan that found a modifier: see Runner.scanThePrecommands.
type precommandScan struct {
	scanning, globOff, dash           bool
	sawModifier, sawRedirectionForm   bool
	stoppedAtCommand, builtinNameNext bool
	modifierWords                     int
}

// scanThePrecommands carries the scan on from m, the modifier fields opens
// with, over the fields behind it, onto argv. Only a command that opens with
// a modifier reaches it.
func (r *Runner) scanThePrecommands(
	m PrecommandModifier, fields, argv []string, s precommandScan, execScan *execOptionScan,
) ([]string, []string, precommandScan) {
	for {
		switch m {
		case PrecommandNoGlob:
			// Taken away, and not matched itself: the modifier is a word of
			// the command line and the scan reads it before anything is a
			// pattern.
			s.globOff, s.sawModifier = true, true
			fields = fields[1:]
		case PrecommandDash:
			// Taken away too, and what it asks for is carried below: a dash on
			// the command's argv[0], and no option scan for the modifiers
			// behind it.
			s.dash, s.sawModifier = true, true
			fields = fields[1:]
		default:
			// It stays — it is a builtin with work of its own — and the scan
			// carries on past a transparent one, so a modifier may stand
			// behind it.
			s.sawModifier = true
			if m == PrecommandRedirectionForm {
				s.sawRedirectionForm = true
			}
			argv = append(argv, r.globFieldsUnlessSuppressed(fields[:1], s.globOff)...)
			s.modifierWords++
			execScan.reading = !s.dash && r.execOptionWordsAhead(fields[0])
			s.builtinNameNext = !s.dash && r.builtinNameWordAhead(fields[0])
			fields = fields[1:]
			fields, argv, s.globOff, s.builtinNameNext = r.takeTheWordsAModifierAsks(
				fields, argv, s.globOff, s.builtinNameNext, execScan,
			)
			if m == PrecommandStopsTheScan {
				// What follows is a command name and not a modifier, which is
				// measured: `command builtin >f` looks `builtin` up on the
				// filesystem and reports 127.
				s.scanning, s.stoppedAtCommand = false, true
				return fields, argv, s
			}
		}
		if len(fields) == 0 {
			return fields, argv, s
		}
		var ok bool
		if m, ok = r.precommand(fields[0]); !ok {
			s.scanning = false
			return fields, argv, s
		}
	}
}

// takeTheWordsAModifierAsks takes from fields what the modifier in front of
// them asked for: the options `exec` reads before the match, onto argv
// unmatched, and the name `builtin` was given, which says whether the words
// behind it are matched at all.
func (r *Runner) takeTheWordsAModifierAsks(
	fields, argv []string, noglob, builtinNameNext bool, execScan *execOptionScan,
) ([]string, []string, bool, bool) {
	if execScan.reading {
		n := execScan.take(fields)
		argv = append(argv, r.globFieldsUnlessSuppressed(fields[:n], true)...)
		fields = fields[n:]
		r.takeExecName(execScan)
	}
	if builtinNameNext && len(fields) > 0 {
		builtinNameNext = false
		noglob = noglob || r.namesNoBuiltin(fields[0])
	}
	return fields, argv, noglob, builtinNameNext
}

// matchTheHeldWords runs the pathname stage over the runs held so far, word
// by word, stopping at the first it refuses, and moves the positions
// recorded while they were built to where the matches put them. Armed around
// each word behind the command's name alone: the stage runs no
// substitution, and the code a qualifier runs has a hold of its own. Under
// the command's own rule for a failed expansion, statusBefore, which is the
// rule once every word is expanded, whenever it runs. See
// interp/pathnamestage.go (#6768).
//
// The list, operandAt and lexedAt are handed in and back, and what the walk
// holds is read through h and never written through it: a slice stored
// through a pointer is one the compiler moves off simpleCommand's frame, for
// every command. The caller empties what is held — see heldWords.matched.
func (r *Runner) matchTheHeldWords(
	built []string, h *heldWords, operandAt []int, lexedAt []string,
	statusBefore failedExpansionStatus, modifierWords int, stoppedAtCommand bool,
) ([]string, []int, []string) {
	waiting := h.waiting
	rule := r.failedExpansionStatus
	r.failedExpansionStatus = statusBefore
	built = r.pathnameStage(built, waiting, func(list []string) {
		r.armProgramGlob(list, modifierWords, stoppedAtCommand)
	})
	r.failedExpansionStatus = rule
	argvBefore := h.argvBefore
	for i, at := range argvBefore {
		argvBefore[i] = shiftedBy(waiting, at)
	}
	kept := operandAt[:0]
	for _, at := range operandAt {
		if from := shiftedBy(waiting, at); cameToOneField(waiting, at) || !heldAt(waiting, at) {
			kept = append(kept, from)
		}
	}
	for _, from := range h.lexedFrom {
		if cameToOneField(waiting, from) {
			lexedAt = append(lexedAt, built[shiftedBy(waiting, from)])
		}
	}
	return built, kept, lexedAt
}

// heldWords is what simpleCommand's walk holds for the pathname stage: the
// runs waiting for it, how much of argv each written word found, and the
// positions of the operands whose brackets were lexed.
type heldWords struct {
	waiting    []heldGlob
	argvBefore []int
	lexedFrom  []int
}

// matched empties what is held once the stage has run over it: a run held
// after this is built at a position the list already has.
func (h *heldWords) matched() {
	h.waiting, h.lexedFrom = h.waiting[:0], h.lexedFrom[:0]
}

// theExpandedWords is what simpleCommand learned of its words on the way
// through them, handed to [Runner.finishTheWordsAndHandThemOn] once every word
// is expanded and matched.
type theExpandedWords struct {
	failedUnder        failedExpansionStatus
	statusBefore       failedExpansionStatus
	modifierWords      int
	stoppedAtCommand   bool
	endGlobUnit        func()
	waits              bool
	started            RunningCommand
	sawModifier        bool
	sawRedirectionForm bool
	dash               bool
	operandAt          []int
	lexedAt            []string
	sourceClosedAt     []string
	promoted           []*syntax.Assign
	prefixStopped      bool
}

// aFiringBehindThePrefix is the DEBUG firing over a command's words that
// waits for its prefix, stored ahead of the redirections, to fire first: the
// command that was running, and the words and operand positions as they
// stood. See Runner.debugFiresBehindThePrefix.
type aFiringBehindThePrefix struct {
	started  RunningCommand
	words    []string
	operands []int
}

// finishTheWordsAndHandThemOn is [Runner.simpleCommand] from the point every
// word is expanded and matched: the held refusal and the DEBUG firing that
// waited for the words, the operand positions, the stops, the null command
// and `$_`, and then the hand-off — to storeTheAssignmentsAlone for a command
// with no words, and to [Runner.runTheCommandItsWordsName] for the rest.
//
// argvBefore is a parameter of its own rather than a field of words because
// it is usually a slice of the caller's frame, and words' other slices are
// kept on the runner: in one struct, escape analysis would move the frame's
// array to the heap with them.
//
// prefixHeld and turn are the caller's own, by address, because the caller's
// deferred release reads them after this returns.
func (r *Runner) finishTheWordsAndHandThemOn(
	ctx context.Context,
	c, written *syntax.SimpleCmd,
	argv []string,
	words theExpandedWords,
	argvBefore []int,
	prefixHeld *heldPrefix,
	turn **operandsInTurn,
) error {
	failedUnder, statusBefore := words.failedUnder, words.statusBefore
	modifierWords, stoppedAtCommand := words.modifierWords, words.stoppedAtCommand
	endGlobUnit, waits, started := words.endGlobUnit, words.waits, words.started
	sawModifier, sawRedirectionForm, dash := words.sawModifier, words.sawRedirectionForm, words.dash
	operandAt, lexedAt, sourceClosedAt := words.operandAt, words.lexedAt, words.sourceClosedAt
	promoted, prefixStopped := words.promoted, words.prefixStopped
	if len(argv) > modifierWords {
		r.armProgramGlob(argv, modifierWords, stoppedAtCommand)
	}
	endGlobUnit()
	// Every word is expanded, so a pattern refused in one of them is raised
	// now, ahead of the redirections and the assignment prefix, neither of
	// which is expanded after it. See Runner.holdPathnameRefusal (#6677).
	r.raiseHeldRefusal()
	// And off for the redirections, whose own refusal is not held: it is
	// raised after the line below has looked for a held one.
	r.disarmProgramGlob()
	// And the DEBUG firing that waited for the words, ahead of the prefix
	// and the redirections as they are. See
	// Semantics.DebugTrapFiresOnceTheWordsAreExpanded.
	// Unless a prefix stored ahead of the redirections fires first, which
	// puts this firing behind it. See Runner.debugFiresBehindThePrefix.
	var behind *aFiringBehindThePrefix
	if waits && r.debugFiresBehindThePrefix(c, argv) {
		behind = &aFiringBehindThePrefix{
			started:  started,
			words:    slices.Clone(argv),
			operands: slices.Clone(operandAt),
		}
	} else if waits && !r.fireDebugTrapOverTheOperands(ctx, started, argv, operandAt) {
		return nil
	}
	// The operand positions belong to this command alone: a command
	// substitution in one of the values has already run, with a set of its
	// own, and whatever ran before this command must come back afterwards.
	// The dash belongs to this command alone, and it is written rather than
	// pushed: a command that carries none clears it, so a function called
	// behind a dash does not hand it to the commands in its body. Measured —
	// `f() { /bin/sh -c '"'"'printf "[%s]" "$0"'"'"'; }; - f` writes
	// `[/bin/sh]` there, with the dash spent on the function's own argv[0],
	// which is a name and not a path.
	// A modifier was written and what it stood in front of is not there.
	//
	// **A word that was written is not the same state as no word at all**,
	// and the redirection is what makes the two tell apart: `>f` alone runs
	// the dialect's null command at 0 and makes the file, while `noglob >f`,
	// `- >f`, `builtin >f` and `command >f` are `redirection with no command`
	// at 1 and make nothing. Measured 2026-09-28 on zsh 5.9.2, the one column
	// with modifiers at all — see PrecommandRedirectionForm for the grid and
	// for the two rows that are *not* this: `nocorrect >f`, which the grammar
	// takes so that a bare redirection is what reaches the command, and
	// `v=1 builtin >f`, which an assignment prefix takes off the route.
	//
	// **Whether the modifier was taken away or kept is not the question**,
	// which is where this was first written too narrowly: `noglob` is taken
	// and `builtin` stays, and both are commandless. What decides is whether
	// anything is left *to run* — so the test is the word count against the
	// modifiers' own, not against zero.
	//
	// **And an assignment prefix takes the command off this route**, exactly
	// as it takes one off the null command's — `v=1 builtin >f` and
	// `v=1 noglob >f` are 0 with `v` set afterwards, where the same lines
	// without the prefix are refused. Runner.nullCommand already says this
	// for its own route and says why: a command with a prefix is a command.
	// It was missing here, so the narrower form of this rule refused
	// `v=1 noglob >f` and `v=1 - >f` — a wrong answer this package shipped.
	//
	// Asked before the null command below rather than after, which is the
	// same ordering the discard this replaced was written with and for the
	// same reason.
	if sawModifier && !sawRedirectionForm &&
		len(argv) == modifierWords && len(c.Redirs) > 0 {
		if len(c.Assigns) == 0 {
			r.fatal("%s\n", Wording(r.diag().RedirectionWithNoCommand,
				"redirection with no command"))
			return nil
		}
		// **The same predicate, and the prefix chooses which road.** With
		// assignments in front of it the command is not refused — it is the
		// bare assignment's own road, so nothing runs and the names persist.
		// That is measured rather than inferred from the refusal's absence:
		// `print MARK; v=1 command >f; print "_=[$_] v=[$v]"` writes
		// `_=[] v=[1]` in zsh 5.9.2, and `_=[]` is what a *bare* `v=1`
		// leaves — where a `command` that had run would leave `_=[MARK]`,
		// which is what the same line without the redirection does.
		//
		// Emptied here rather than left for the roster below, because the
		// roster is about which builtin ran and on this road none did:
		// `v=1 command >f` keeps the value while `v=1 command` drops it, and
		// `command` is not on any roster.
		argv = nil
	}
	// **Without a redirection the same predicate is a third road**, the
	// one the reference takes for a line of modifiers with nothing behind
	// them (#5137). Measured 2026-10-01 on zsh 5.9.2, `: MARK; X; print
	// "_=[$_] v=[$v]"` and the same under `set -x`:
	//
	//	v=1 builtin   _=[MARK] v=[1]  traced `v=1 `, as the bare assignment
	//	v=1 exec      _=[MARK] v=[1]  … and noglob, -, nocorrect, builtin builtin
	//	v=1 command   _=[MARK] v=[]   traced not at all, and the value is
	//	                              never expanded: `v=$(echo side >&2)
	//	                              command` writes nothing
	//	builtin       _=[MARK]        and `command`, `exec`, `noglob builtin`
	//	v=1           _=[] v=[1]      the control: a bare assignment empties it
	//
	// So nothing runs and `$_` is left where it was, which is the half
	// neither existing road had. The prefix is the bare assignment's —
	// kept, traced, its substitution's status the command's — except
	// behind `command`, where the line is dropped whole and is 0: `false;
	// v=$(exit 3) command` is 0 where `false; v=$(exit 3) builtin` is 3.
	// `command -p` and `command --` are `command` alone; `command -v` runs.
	//
	// Not through the roster: the prefix persists here because nothing ran
	// to take it back, whichever builtin the line names.
	modifiersOnly := false
	//
	// `exec` is here as much as `builtin`: its no-command form belongs to a
	// redirection, and there is none. And `nocorrect`, which the grammar
	// took away before the scan could see it, is here through the words it
	// left on the command.
	if (sawModifier || len(c.Precommands) > 0) && len(c.Redirs) == 0 &&
		len(argv) >= modifierWords && onlyCommandsOwnOptions(argv[modifierWords:], stoppedAtCommand) {
		if stoppedAtCommand {
			r.status = 0
			return nil
		}
		argv, modifiersOnly = nil, true
	}
	// Put back by Runner.simple when the command is over.
	r.dashPrecommand = dash
	r.declarationOperands, r.declarationArgv = operandAt, argv
	r.lexedSubscriptOperands = lexedAt
	r.sourceClosedSubscriptOperands = sourceClosedAt
	if len(promoted) > 0 {
		// The command as though the assignments had been written in front of
		// it. A copy rather than a write through the pointer: the tree is the
		// script and a loop body runs it again, so promoting into `c` would
		// make the second pass through a `while` see assignments the source
		// does not hold — and `set +k` inside the loop would then be unable
		// to put them back.
		rewritten := *c
		rewritten.Assigns = append(append([]*syntax.Assign{}, c.Assigns...), promoted...)
		c = &rewritten
	}
	// An array assignment written as an operand — `local a=(x y)` — reaches
	// the utility as the bare name, and the array itself is applied once the
	// utility has made the name local. Splitting it that way is what lets
	// `local` do the one thing only it can do, which is decide the scope the
	// assignment then lands in.
	r.arrayOperands = nil
	// Saved and restored beside them, and for the same reason. See
	// interp/rejoinedoperand.go.
	r.operandWasRejoined = false
	rejoins := len(argv) > 0 && r.rejoinsArrayOperand(argv[0])
	// The operands go back **where they were written** rather than onto the
	// end, because the list is read by position in two places that look
	// unrelated — the trace and `-T`'s scalar/array/separator — and a list in
	// the wrong order is wrong in both. See interp/operandwrittenorder.go,
	// which is also where the two are written down. `wordsEnd` is argv's
	// length before any of them were put back, which is what the indices are
	// computed against; `inserted` carries the shift, and the assigns arrive
	// in source order so the shift is the whole of it.
	wordsEnd, inserted := len(argv), 0
	for _, a := range c.Assigns {
		if !a.Operand {
			continue
		}
		at := writtenOperandIndex(c.Args, argvBefore, wordsEnd, a) + inserted
		if rejoins {
			// Not a declaration this shell performs: the utility reads
			// the assignment itself, so what it is handed is the text.
			// See interp/rejoinedoperand.go.
			r.operandWasRejoined = true
			words := r.rejoinedArrayOperand(a)
			argv = slices.Insert(argv, at, words...)
			inserted += len(words)
			continue
		}
		// Where the bare name lands is recorded with it, because `set -x`
		// has to put something else in that position and the expanded
		// word cannot say which operand it came from. See
		// interp/xtracearrayoperand.go.
		walked := *turn
		r.arrayOperands = append(r.arrayOperands, arrayOperand{
			assign: a, at: at, expanded: walked.literal(a), traced: walked.wasTraced(a),
			placed: walked.wasPlaced(a), refused: walked.wasRefused(a), applied: walked.wasApplied(a),
		})
		argv = slices.Insert(argv, at, r.arrayOperandName(a))
		inserted++
		// The scalar operands behind it move along with it, or the
		// trace reads the wrong word as the assignment: `typeset a=(1
		// 2) x=5` wrote `typeset a x=5` with the scalar's position
		// still counting from before the name went in.
		for k, pos := range r.declarationOperands {
			if pos >= at {
				r.declarationOperands[k] = pos + 1
			}
		}
	}
	// A command whose expansion failed, or depended on an axis no dialect
	// answered, does not run. Reporting and then running anyway would be the
	// silent wrong answer this whole structure exists to avoid.
	if r.unspecified {
		r.status = 2
		return nil
	}
	if prefixStopped {
		// A frozen prefix entry, refused where the walk in front of a
		// declaration's operand reached it: the refusal has set the status
		// and anything it ends, and no operand behind it was expanded. Ahead
		// of the failed-expansion test below, because a value in front of the
		// frozen entry that would not expand has been given up on already.
		// See interp/prefixoperandorder.go.
		return nil
	}
	if r.expandErr {
		// A failed expansion abandons the rest of the list rather than
		// running the next command, in every shell measured — which is what
		// the note here said and what the code did not do. It ended the
		// *shell*, and the two readings are the same for a list that is the
		// whole of a line: `echo $((1/0)); echo after` prints nothing more
		// either way. On separate lines they part company, and one dialect
		// prints `after` there — see FailedExpansionAbandonsTheLine, which
		// is the axis, and #1171 for how a single-line probe hid it.
		//
		// *Which* non-zero status it carries is a second axis, asked inside.
		// The diagnostic was already written by whoever failed, so this adds
		// none. Under the status rule of the word that failed: see
		// Runner.failedExpansionStatus.
		r.failedExpansionStatus = failedUnder
		r.failedExpansion()
		r.failedExpansionStatus = statusBefore
		// The prefix's line a declaration's operand left where it got to,
		// written if the failure stopped the shell. See
		// interp/prefixoperandline.go (#8087).
		r.writeHeldPrefixTrace()
		return nil
	}
	if r.ctl == controlExit || r.ctl == controlAbandon {
		// An expansion raised an error of its own — an unmatched pattern,
		// where the dialect or a `shopt` name calls that an error rather
		// than passing it through. The command does not run, and nothing
		// below may overwrite the status it set.
		//
		// **Both control values, because the same failure reaches here as
		// either one.** How far an unmatched pattern unwinds is
		// FailedExpansionAbandonsTheLine's answer, so the shell that gives
		// up the statement arrives with controlAbandon and the shells that
		// stop arrive with controlExit — and a test naming only the second
		// let the first report the complaint and then run the command
		// anyway, printing the pattern it had just refused. r.failedHeading
		// one screen down reads `!= controlNone` for exactly this reason.
		return nil
	}
	if msg := r.takeProgramGlobRefusal(); msg != "" {
		// A pattern in a program's words matched nothing, which the program
		// fails on rather than the script: every other expansion has run, the
		// redirections are never opened, and the command is 1. See
		// Semantics.UnmatchedPatternFailsOnlyTheProgram.
		r.diagf("%s\n", msg)
		r.status = 1
		return nil
	}

	if len(argv) == 0 {
		// A command that is only redirections runs the dialect's null
		// command, where the dialect has one. Substituting the word rather
		// than running it here is the whole of the implementation: the
		// command then goes through lookup, redirection, tracing and `$_`
		// exactly as a written one does, which is measured — `set -x; <f`
		// traces `more`, `$_` becomes `more` afterwards, a name that is not
		// there is `command not found` at 127, and a file that will not open
		// stops the command before it runs.
		name, hooked := r.nullCommand(c)
		switch {
		case hooked && name == "":
			// The hook with nothing in it, which is not the same shell as no
			// hook: the command is refused by name rather than quietly
			// opening its files and succeeding, and the refusal abandons the
			// script rather than leaving a status behind. Measured — `NULLCMD=;
			// >f; echo after` prints neither `after` nor a file, and the same
			// line inside `( )` ends the subshell alone. The redirections do
			// not happen either, which is what says the refusal comes before
			// them rather than after.
			r.fatal("%s\n", Wording(r.diag().RedirectionWithNoCommand,
				"redirection with no command"))
			return nil
		case hooked:
			argv = []string{name}
		}
	}

	// `$_` moves to this command's last expanded argument before it runs,
	// so the command's own expansion saw the previous one's — and a bare
	// assignment moves it to empty. Tracked unconditionally and cheaply;
	// whether a read of `$_` answers with it is the dialect's question,
	// asked where the read happens rather than on every command here.
	beforeLastArg, beforeLastArgSet := r.lastArg, r.lastArgSet
	r.noteInputLevelArgument(argv)
	if len(argv) > 0 {
		r.lastArg, r.lastArgSet = argv[len(argv)-1], true
		if w, ok := r.underscoreBeforeADeclarationsAssignment(c); ok {
			r.lastArg = w
		}
	} else if len(c.Assigns) > 0 && !modifiersOnly {
		r.lastArg, r.lastArgSet = "", true
	}

	if len(argv) == 0 && !aPrefixIsWritten(c.Assigns) {
		// Nothing to run and nothing to assign, which one column traces as
		// its prefix alone and another as a bare line. See
		// Semantics.EmptyCommandTrace.
		r.traceEmptyCommand()
	}
	if len(argv) == 0 {
		return r.storeTheAssignmentsAlone(ctx, c, argv)
	}
	return r.runTheCommandItsWordsName(ctx, c, written, argv, prefixHeld, turn, behind, beforeLastArg, beforeLastArgSet)
}

// runTheCommandItsWordsName is the rest of [Runner.simpleCommand] once the
// words have expanded to at least one: the array operands, the prefix's
// trace and walk, the redirections and the route to what the first word
// names.
//
// prefixHeld and turn are the caller's own, by address, because the caller's
// deferred release reads them after this returns. behind is the DEBUG firing
// that waits for the prefix stored ahead of the redirections, or nil.
func (r *Runner) runTheCommandItsWordsName(
	ctx context.Context,
	c, written *syntax.SimpleCmd,
	argv []string,
	prefixHeld *heldPrefix,
	turn **operandsInTurn,
	behind *aFiringBehindThePrefix,
	beforeLastArg string,
	beforeLastArgSet bool,
) error {
	// Whether this command's assignment prefix is traced, and where. Read
	// into locals because both questions are asked again below, once the
	// values have expanded, and neither answer may move in between: `x=1 set
	// +x` is the command that would move the first, and a function defined
	// by a redirection the second.
	// An array-literal operand's elements, expanded once here rather than by
	// the store that runs after the utility. Two things depend on the
	// position: the assignment the command performs can be written before the
	// command's own line, which is where two of the three columns that have
	// the construct write it, and the expansion stands **outside** this
	// command's redirections, which is where the same two columns put it —
	// `typeset a=($(echo hi >&2)) 2>/dev/null` writes `hi` there and wrote
	// nothing here (#3806). The store takes this very list.
	if len(r.arrayOperands) > 0 {
		// And the prefix before *this* body too, where the dialect works
		// through it first: the array literal is the other thing the operand's
		// parentheses can hold and it answers the same way in every column.
		// Asked only where there is an operand, so a command with none asks
		// nothing. See interp/prefixoperandorder.go.
		//
		// Unanswered, a frozen entry refused with a status of its own, or a
		// value that would not expand, which gives the command up here in
		// front of the operand. See interp/prefixcompoundoperand.go.
		//
		// Behind the redirections where the dialect opens them at the first
		// assignment operand. See interp/declarationredirsahead.go.
		if r.openTheRedirectionsAtTheOperand(ctx, c, argv) {
			return nil
		}
		if !r.prefixAheadOfTheOperandCarriesOn(c.Assigns, argv, prefixHeld, r.failedExpansionStatus) {
			if r.unspecified {
				r.status = 2
			}
			return nil
		}
	}
	// The prefix's line, still open while the elements expand. See
	// interp/prefixoperandline.go.
	line := r.takeThePrefixLineForTheOperand()
	// A declaration's array operands are its words too, read after the rest:
	// `local x=(~nosuch)` leaves `$?` alone where a failure there does. See
	// Runner.failedExpansionStatus.
	var keepForArrays failedExpansionUndo
	if len(r.arrayOperands) > 0 {
		keepForArrays = r.failedExpansionStatusIs(failedExpansionKeepsTheStatus)
	}
	expandedAll := r.expandArrayOperands(ctx, c, argv, turn,
		tableLetterAmongTheOptions(argv), indexedLetterAmongTheOptions(argv))
	line.close(r)
	// Every operand is expanded, so what the walk held for the ones behind
	// it goes back before the utility stores them for real, and the prefix
	// beneath it before the route stores that.
	(*turn).release(r, prefixHeld)
	keepForArrays.undo()
	if !expandedAll {
		// The failure has been reported and has ended what it ends. See
		// Runner.expandArrayOperands.
		return nil
	}
	holdsItsLine := r.holdsItsLineForACompoundOperand()
	if holdsItsLine {
		// A compound operand's members are performed in front of the command
		// they are written on, so the command's own line waits for them.
		// Saved and put back for the reason every field beside it is: a
		// builtin can run another command, and its line is not this one's.
		// The release here is the backstop — a command that never reaches
		// its operand, because a redirection would not open, still writes
		// the line it would have written. See
		// interp/compoundoperandorder.go.
		outerHeldTrace := r.heldTrace
		r.heldTrace = heldTrace{}
		defer func() {
			r.flushHeldCommandTrace()
			r.heldTrace = outerHeldTrace
		}()
	}

	tracesPrefix := r.tracesItsPrefix(c.Assigns, argv)
	prefixFollows := tracesPrefix && r.tracePrefixFollowsTheCommand(c.Assigns, argv)
	// In the dialect whose line waits for the redirections, the line — and
	// a prefix expanded only for it — is written once they are open, where
	// the trace went before they were. See
	// Semantics.TraceLineFollowsTheRedirections (#5547).
	traceLater := len(c.Redirs) > 0 && r.tracing() &&
		r.sem().TraceLineFollowsTheRedirections == Yes
	var lateTrace []func()
	if !tracesPrefix || prefixFollows {
		// With no prefix to write, and in the column that writes it behind
		// the command, the command's own line comes first and is unchanged.
		if traceLater {
			lateTrace = append(lateTrace, func() { r.traceCommand(argv) })
		} else {
			r.traceCommand(argv)
		}
	}

	// A frozen name in the prefix, in the dialect that checks it before
	// anything else this command does. Ahead of the redirections because
	// that is exactly what the order is about: the same shell reports the
	// name and then the file where the others report the file alone. The flag
	// is one of this command's records, so Runner.simple puts back the outer
	// command's when this one is over.
	// And a subscripted name in the prefix, in the dialect that refuses one.
	// Here for the reason the frozen-name check is here: bash reports it
	// before it expands a value, before it writes a trace line and before it
	// opens a redirection, so `a[1]=$(echo side) f >/nope/x` writes this
	// complaint, then the file's, and never runs the substitution. See
	// interp/prefixsubscript.go.
	early, answered := r.prefixExpandedBeforeTheRedirections(c.Assigns, argv)
	if !answered {
		return nil
	}
	if !early && r.refuseSubscriptedPrefixes(c.Assigns, argv) {
		// POSIX mode made the refusal cost the command, and it has already
		// unwound what it costs. See Runner.refuseOneSubscriptedPrefix.
		return nil
	}
	// Not a second time where the walk in front of a declaration's operand
	// has already asked it. See interp/prefixoperandorder.go.
	if !r.prefixCheckedFirst && r.refusePrefixesEarly(c.Assigns, argv) {
		return nil
	}
	// And an array-literal operand its own store will refuse, in the dialect
	// that refuses it ahead of the command. See interp/operandrefusedearly.go.
	if r.refuseArrayOperandsEarly(argv) {
		return nil
	}
	// On the record while the redirections are opened, so a dialect that
	// counts a redirection opened for a builtin as the builtin's own can
	// say so. Cleared before the builtin runs: from there on it is the
	// builtin itself that is speaking.
	//
	// **Behind the frozen-name check**, which is what the check being first
	// means: a complaint written before the redirections are opened is not a
	// redirection's, so it must not be located as one. ksh93 writes
	// `<script>: line 1: V: is read only` for `readonly V=0; V=1 : >/nope/f`
	// — its plain-assignment location — where this engine, having already
	// said a builtin's redirection was being opened, wrote the builtin form
	// `<script>[1]:` (#3314).
	if aPrefixValueCanFail(c.Assigns) {
		// Who a value in this command's prefix is located as if it will not
		// expand, decided from the command while the command is in hand: the
		// four routes a prefixed command takes reach the expansion from four
		// different places. Asked only where a right-hand side could raise a
		// diagnostic at all, so a literal prefix asks nothing. See
		// interp/prefixfailurelocation.go.
		r.prefixSpeaker = r.prefixFailureSpeaker(c, argv)
	}
	if len(argv) > 0 {
		// The word itself, whatever it names: a refused `{name}>` store is
		// reported under it whether it is a builtin or a program — measured,
		// `declare -n s; /bin/echo hi {s}>/dev/null` is `/bin/echo: `10':
		// not a valid identifier` in bash 5.3.20.
		r.redirForCommandWord = argv[0]
		if _, ok := r.lookupBuiltin(argv[0]); ok && r.commandRunsInThisShell(argv) {
			// And only where the word really reaches one. `command` is a
			// builtin itself, so reading argv[0] alone made `command
			// /bin/echo RAN > /nonexistent/d/f` a builtin's redirection in
			// the column that locates those differently — and that column
			// writes its ordinary `<script>: line N:` there, because the
			// redirection belongs to the process it was about to start. The
			// same reading Runner.applyRedirs takes for the *owner* one line
			// below, and the same noun: a builtin behind the word. See
			// interp/heredocprocess.go and #4707.
			r.redirectForBuiltin = argv[0]
		}
	}
	if r.loadsAnUndefinedFunctionFirst(ctx, argv) {
		// The file was read and left nothing to call, and the dialect has
		// already said so. See Runner.loadsAnUndefinedFunctionFirst.
		r.redirectForBuiltin, r.redirForCommandWord = "", ""
		return nil
	}
	if r.refuseExecWithoutACommand(argv) {
		// Ahead of every redirection on the line. See
		// interp/execwithoutacommand.go.
		r.redirectForBuiltin, r.redirForCommandWord = "", ""
		return nil
	}
	return r.walkAndTraceThePrefixAheadOfTheRedirections(
		ctx,
		c,
		written,
		argv,
		lateTrace,
		behind,
		tracesPrefix,
		prefixFollows,
		early,
		traceLater,
		holdsItsLine,
		beforeLastArg,
		beforeLastArgSet,
	)
}

// walkAndTraceThePrefixAheadOfTheRedirections is the part of
// [Runner.simpleCommand] that walks and traces the assignment prefix in front
// of the redirections, in the dialects that do. A piece of its own so that
// its defer, and the one in front of it, are open-coded rather than made on
// the stack.
func (r *Runner) walkAndTraceThePrefixAheadOfTheRedirections(
	ctx context.Context,
	c, written *syntax.SimpleCmd,
	argv []string,
	lateTrace []func(),
	behind *aFiringBehindThePrefix,
	tracesPrefix, prefixFollows, early, traceLater, holdsItsLine bool,
	beforeLastArg string,
	beforeLastArgSet bool,
) error {
	// A prefix's trace line that stopped short is written if the command
	// stopped the shell. See interp/xtraceprefixasitgoes.go.
	//
	// The prefix's records are not this call's to put back: Runner.simple set
	// them aside before anything of this command was recorded, and puts the
	// outer command's back after this has run. Taking them here, partway
	// through, kept the records the early walks had already made as the
	// "outer" ones, and a command run in the middle of this one found this
	// one's under the same node. See interp/commandrecords.go (#6989).
	defer func() {
		r.writeHeldPrefixTrace()
		// And a child's command run by this command no longer has the open
		// line in hand. See openTraceLine.keptForAChild.
		if line := r.openTrace; line != nil && line.owner == r {
			line.keptForAChild = false
		}
	}()
	asItGoes := tracesPrefix && !prefixFollows && r.tracesPrefixAsItGoes()
	tracedHere := false
	// What this command knew before any prefix value was expanded, so that a
	// failure the walk *causes* can be told from one that was already on the
	// record. Taken again before each of the three routes below, because
	// between here and them the **redirections** are opened: a here-document
	// body that will not expand sets the same flag, costs the command rather
	// than the script, and is not this command's prefix failing. See
	// interp/prefixexpansionfailed.go.
	walk := r.beginPrefixWalk(c.Assigns)
	if early {
		// The ordered walk two columns make before they open anything: the
		// refusals and the values in the order the script wrote them, and the
		// per-entry trace line with them where the shell writes one. See
		// interp/prefixredirorder.go. After the frozen-name check above, so
		// the column that refuses a prefix before it evaluates anything still
		// evaluates nothing.
		//
		// Where the prefix is a local of the running function, the walk makes
		// its cell, between each value and its join. See
		// interp/prefixdeclarationlocal.go.
		local, answered := r.prefixLocalDeclaration(c.Assigns, argv)
		if !answered {
			return nil
		}
		tracedHere = r.walkThePrefixBeforeTheRedirections(c.Assigns, argv, walk,
			tracesPrefix && !prefixFollows && r.tracesEachPrefixEntryOnItsOwnLine(), local)
		if r.unspecified {
			return nil
		}
		// A value the walk could not expand gives the command up here, in
		// front of the redirections: measured, `a=$((1/0)) echo RAN
		// >/nope/x` writes the division alone in bash 5.3.20 and never the
		// file's complaint — which is what "the prefix is expanded first"
		// means when the prefix fails. See interp/prefixexpansionfailed.go.
		if r.givesUpForAFailedPrefix(walk, r.prefixCommandOf(argv)) {
			return nil
		}
		// And a prefix that persists is stored here too, in the dialect that
		// makes it the plain assignment it is before opening anything — so a
		// redirection that fails leaves it stored. See
		// interp/prefixstoredahead.go (#6986).
		if r.storeThePrefixAheadOfTheRedirections(ctx, c, argv, walk, local) {
			return nil
		}
	}
	// The firing the prefix went ahead of. See Runner.debugFiresBehindThePrefix.
	if behind != nil && !r.fireDebugTrapOverTheOperands(ctx, behind.started, behind.words, behind.operands) {
		return nil
	}
	// Whether the prefix traced after the redirections failed to expand,
	// written by the late trace line. A pointer made only on the route that
	// sets it: a local the closure captured lived on the heap, which cost
	// every command an allocation for a route almost none of them take
	// (#6353).
	failedLate, lateTrace, stop := r.traceThePrefixAheadOfTheRedirections(
		c,
		argv,
		walk,
		lateTrace,
		tracedHere,
		tracesPrefix && !prefixFollows,
		traceLater && !early,
		asItGoes,
	)
	if stop {
		return nil
	}
	return r.openTheRedirectionsAndTakeTheRoute(
		ctx,
		c,
		written,
		argv,
		lateTrace,
		failedLate,
		walk,
		prefixFollows,
		holdsItsLine,
		beforeLastArg,
		beforeLastArgSet,
	)
}

// openTheRedirectionsAndTakeTheRoute is the end of [Runner.simpleCommand]:
// the command's redirections, the late trace line that waited for them, and
// the route to what the first word names — a program behind a path, a
// function, a builtin, or a program found on PATH.
func (r *Runner) openTheRedirectionsAndTakeTheRoute(
	ctx context.Context,
	c, written *syntax.SimpleCmd,
	argv []string,
	lateTrace []func(),
	failedLate *bool,
	walk prefixWalk,
	prefixFollows, holdsItsLine bool,
	beforeLastArg string,
	beforeLastArgSet bool,
) error {
	// **The command's own line is written; the last body may run.** This is
	// the second of the two release points the measured order asks for, and
	// its position is the whole of why holding a body is safe: it is before
	// the redirections are applied, so nothing has opened this pipe and
	// nothing can be waiting to read it. See interp/procsubtracestart.go.
	r.releaseHeldBodyTraces()

	// And whether the command is one this shell runs itself, which decides
	// where a here-document body is expanded — see heredocprocess.go.
	owner := redirOwnerThisShell
	if !r.commandRunsInThisShell(argv) {
		owner = redirOwnerTheCommand
	}
	// Where the trace goes is read before the redirections are applied,
	// because they may move it — and only when a line is waiting to be
	// written there. Reading it costs a variable lookup in the dialect that
	// names a descriptor for it, and a command with no late trace line is
	// nearly every command (#6353).
	var traceDest io.Writer
	if len(lateTrace) > 0 {
		traceDest = r.traceDestination()
	}
	r.fdVarStores, r.openedStdin = nil, nil
	// Whether this is the last command's list and never put back, which a
	// function call it runs leaves up for the EXIT trap. See
	// Runner.runExitTrapUnderTheLastCommandsRedirections.
	nothingBack := r.putsNothingBackForTheLastList(c.Redirs)
	// A declaration's operands, stored ahead of the redirections in the
	// dialect that stores them there; the builtin route below then applies
	// the attributes to the bare names. See
	// interp/declarationstoredahead.go.
	ahead, over := r.storeTheDeclarationAheadOfTheRedirections(ctx, c, argv, holdsItsLine)
	if over {
		return nil
	}
	// Opened already where a declaration's operand opened them. See
	// interp/declarationredirsahead.go.
	closers, openedAhead, err := r.takeTheRedirectionsOpenedAhead()
	if !openedAhead {
		closers, err = r.applyRedirs(ctx, c.Redirs, false, owner)
	}
	fdStores := r.fdVarStores
	openedStdin := r.openedStdin
	r.fdVarStores, r.openedStdin = nil, nil
	r.redirectForBuiltin, r.redirForCommandWord = "", ""
	// Read here rather than in the defer: a builtin that runs a program of its
	// own — `eval`, `.` — applies redirections of its own on the way, and this
	// command's are the ones that were just applied.
	wroteFds := r.redirFds
	defer r.putACommandsRedirectionsBack(ctx, c.Redirs, closers, wroteFds)
	if err != nil {
		return err
	}
	if closers == nil && len(c.Redirs) > 0 && r.status == 126 {
		// The gate refused an open; the status is already set.
		return nil
	}
	if !r.redirErr && len(lateTrace) > 0 {
		// The redirections are open, so the line that waited for them is
		// written — where the trace went before they were. See
		// Semantics.TraceLineFollowsTheRedirections.
		outerTo := r.traceTo
		r.traceTo = traceDest
		// And for a substitution's child in the prefix, in the dialect that
		// keeps it there. See interp/prefixtraceahead.go.
		outerAhead, keptAhead := r.keepThePrefixTraceAhead(c, traceDest)
		for _, f := range lateTrace {
			f()
		}
		r.traceTo = outerTo
		if keptAhead {
			r.traceAheadTo = outerAhead
		}
	}
	if r.redirErr {
		// The open failed — noclobber, a missing directory, a permission.
		// The status is already set and the command does not run.
		//
		// On a *special* builtin that is a fatal error to a non-interactive
		// shell wherever the POSIX rule is being kept, so the shell stops
		// rather than reaching the next command. Asked only there: on
		// anything else no shell in the panel stops, so there is nothing to
		// ask about `true 3>/nope/x`.
		r.giveUpOverAFailedRedirection(ctx, c, argv, owner)
		return nil
	}
	if ahead.made {
		// The declaration was stored ahead of the redirections; what runs
		// behind them is the utility over the bare names, or nothing at all
		// where it would have nothing to apply. See
		// interp/declarationstoredahead.go.
		if ahead.nothingBehind {
			r.exitWaived = false
			r.status = 0
			return nil
		}
		c, argv, holdsItsLine = ahead.c, ahead.argv, false
	}

	return r.takeTheRouteTheWordNames(
		ctx,
		c,
		written,
		argv,
		openedStdin,
		fdStores,
		failedLate,
		walk,
		prefixFollows,
		nothingBack,
		holdsItsLine,
		beforeLastArg,
		beforeLastArgSet,
	)
}

// takeTheRouteTheWordNames is the route out of [Runner.simpleCommand] once
// the redirections are open: a job specification, a prefix walked behind the
// command, a program behind `command`, a function, a builtin, or a program
// found on PATH. A piece of its own so that its one defer, and the one in
// front of it, are open-coded rather than made on the stack.
func (r *Runner) takeTheRouteTheWordNames(
	ctx context.Context,
	c, written *syntax.SimpleCmd,
	argv []string,
	openedStdin io.Reader,
	fdStores []fdVarStore,
	failedLate *bool,
	walk prefixWalk,
	prefixFollows, nothingBack, holdsItsLine bool,
	beforeLastArg string,
	beforeLastArgSet bool,
) error {
	// A standard input this command's own redirection opened is one the
	// builtin it runs reads as a stream it opened, for as long as it runs.
	// See Runner.holdBuiltinStdin.
	if openedStdin != nil {
		defer r.holdBuiltinStdin(argv, openedStdin)()
	}

	// The prefix traced after the redirections would not expand. See the
	// same check ahead of them.
	if failedLate != nil && *failedLate && r.givesUpForAFailedPrefix(walk, r.prefixCommandOf(argv)) {
		return nil
	}

	// A command word beginning with `%` is a job specification in three of
	// the panel's columns, and it is one *here* — before the function lookup
	// below — because it beats a function of the same name: measured,
	// `%prep() { echo defined; }; %prep` is the `fg` refusal in both columns
	// that have the reading and never the function. See
	// Semantics.JobSpecCommandWord.
	if r.jobSpecCommandWord(c, argv) {
		r.status = r.runJobSpecWord(ctx, argv, "fg")
		return nil
	}

	if prefixFollows && r.walkThePrefixBehindTheCommand(c, argv, r.heldExportRouteOf(argv)) {
		return nil
	}

	// A function shadows a builtin and an external command alike — with one
	// exception, and it is a state rather than a dialect: in POSIX mode the
	// standard puts a **special** builtin ahead of a function of the same
	// name, so the word does not find the function at all. See
	// Runner.specialBuiltinOutranksAFunction, and
	// Semantics.SpecialBuiltinNameIsNotAFunctionName for the mode's other
	// half, which refuses such a definition outright — a function that
	// outranks nothing here got defined before the mode was entered.
	//
	// The name is the namespace's where a `namespace NAME { … }` body defined
	// one — measured, `namespace ns { f(){ echo IN; }; f; }` runs it and a
	// bare `f` afterwards is `not found` at 127. A call to a name the region
	// holds nothing for falls through to the plain name, which is what lets a
	// function defined outside be called from inside. See
	// interp/namespace.go.
	// A named command is running, which puts back the hold a held `exit`
	// waived, unless it is the `exit` that waiver was for. See
	// Semantics.HeldExitWaivedForTheNextCommandOnly.
	if argv[0] != "exit" {
		r.exitWaived = false
	}
	// `command` in front of a program, where the prefix is the program's to
	// expand in its child: run by the program's own route, which is the one
	// that expands it there. See Runner.commandsProgramTakesTheChildsRoute.
	if prog, defaultPath, ok := r.commandsProgramTakesTheChildsRoute(c, argv); ok {
		through := prefixCommand{kind: prefixBeforeExternal, throughCommand: true}
		return r.runAPrefixedProgram(ctx, c, prog, through, defaultPath)
	}
	// And a declaration written as the reserved word it is in one column is
	// never a call: the grammar read it before any table was asked. See
	// Runner.reservedWordOutranksAFunction.
	if fn, ok := r.funcs[r.namespaceFuncLookup(argv[0])]; ok && !r.presentedButSwitchedOff(argv[0]) &&
		!r.specialBuiltinOutranksAFunction(argv[0]) && !r.reservedWordOutranksAFunction(argv[0]) {
		return r.callTheFunctionTheWordNames(
			ctx,
			c,
			written,
			argv,
			fn,
			fdStores,
			nothingBack,
			beforeLastArg,
			beforeLastArgSet,
		)
	}

	// A builtin runs in this shell, which is the whole reason it is one:
	// `set` and `shift` change state a child process could not.
	if fn, ok := r.lookupBuiltin(argv[0]); ok {
		return r.runTheBuiltinTheWordNames(ctx, c, written, argv, fn, fdStores, holdsItsLine, beforeLastArg, beforeLastArgSet)
	}

	// A builtin this shell does not have is refused rather than looked for on
	// PATH. See reserved.go: the alternative is running a child that changes
	// its own state and exits, which is how `umask 077` came to succeed and
	// do nothing.
	if r.reservedBuiltin(argv[0]) {
		return r.unsupported(argv[0] + ", which is a shell builtin and cannot be run as a command")
	}

	return r.runAPrefixedProgram(ctx, c, argv, prefixCommand{kind: prefixBeforeExternal}, false)
}

// putACommandsRedirectionsBack is what simpleCommand defers once a command's
// redirections redirs are applied: closers put the saved streams back, unless
// `exec` kept them, and wroteFds are the descriptors they wrote. Split out of
// simpleCommand for #7907; deferred with its arguments, which nothing after
// the defer changes.
func (r *Runner) putACommandsRedirectionsBack(
	ctx context.Context,
	redirs []*syntax.Redirect,
	closers []io.Closer,
	wroteFds []int,
) {
	if r.keepRedirs {
		// `exec > log` is the one command whose redirections outlive it.
		// Not closing them is the whole of that: the first closer is what
		// puts the saved streams back, and the rest hold files the script
		// still needs open.
		r.keepRedirs = false
		// Except the numbers a save would have held, which belong to a
		// command that is never put back: `exec` saves nothing, and a
		// list that reached it some other way — `command exec` — must
		// not keep a number for good. See redirHolds.
		for _, c := range closers {
			switch c := c.(type) {
			case *redirHolds:
				_ = c.Close()
			case standingRedirList:
				// Nothing will put these back, so they are no
				// longer standing over anything. See
				// Runner.redirListsStanding.
				_ = c.Close()
			}
		}
		// And outliving the command is what makes them `exec`'s, which
		// one dialect needs to know: the descriptors it opened this way
		// are the ones it keeps to itself when it runs anything.
		r.markExecOpened(wroteFds)
		// And moving standard output for good makes a subshell run in
		// place a process of its own. See subshellcount.go.
		if slices.ContainsFunc(redirs, redirectsTheOutput) {
			r.becomeAProcess()
		}
		// A redirection that outlives its command has replaced the
		// shell's **own** standard input rather than wrapped a region
		// in one, so the thing a background job's substitution is about
		// has moved. See Runner.ownStdin and Runner.backgroundStdin.
		r.noteExecReplacedStdin()
		return
	}
	if len(redirs) > 0 {
		// What a copy in an `eval` string or a `.` file left waiting, in
		// the dialect answering it inside this command's redirections.
		// See answerACopyBeforeItsRedirectionsGo.
		r.answerACopyBeforeItsRedirectionsGo(ctx, false, false)
	}
	for _, c := range closers {
		_ = c.Close()
	}
}

// giveUpOverAFailedRedirection is what a command whose redirection would not
// open costs, once the failure has set the status: on a special builtin, the
// script where the dialect keeps POSIX's rule, and otherwise what the one
// dialect that ends the shell over a bad duplication target asks for. owner is
// who the redirections were opened for. Split out of simpleCommand for #7907.
func (r *Runner) giveUpOverAFailedRedirection(
	ctx context.Context,
	c *syntax.SimpleCmd,
	argv []string,
	owner redirOwner,
) {
	if r.IsSpecialBuiltinHere(argv[0]) &&
		r.ask(r.sem().RedirectErrorOnSpecialBuiltinFatal, "a failed redirection on a special builtin ending the script") {
		stopped := r.ctl == controlExit
		// Taken before the stop is put back, because putting it back is
		// what writes over it. See Runner.redirFailureStatusOfItsOwn.
		ownStatus := r.redirFailureStatusOfItsOwn
		// The POSIX door: this fatality is POSIX's rule about a special
		// builtin, which the continue-on-error switch does not rescue.
		// See Runner.fatalPosixSpecialQuiet.
		r.fatalPosixSpecialUsageQuiet()
		if ownStatus != 0 {
			// The failure arrived with a number of its own — a
			// substitution body that would not parse — and keeps it:
			// ksh93 ends the shell at 3 here, which is neither its
			// fatal status nor a failed redirection's.
			r.status = ownStatus
			return
		}
		// The shell that stops exits with the *redirection's* status,
		// not the generic fatal one. The two are the same number in
		// every column but one, which is why this read as
		// FatalErrorStatusIsOne's for so long: dash is 2 and 2, bash,
		// ksh93 and zsh are 1 and 1. BusyBox ash is the column that
		// tells them apart — its fatal errors exit 2 (`shift` past the
		// end, `${v?}`, arithmetic, a `<&word` naming no descriptor) and
		// this one exits 1, for `exec`, `:`, `eval`, `.`, `export`,
		// under `set -C` and inside a function alike. Measured
		// 2026-09-16, BusyBox v1.37.0 in the pinned alpine image.
		//
		// Only where the dialect recorded a status of its own; the
		// substrate's zero keeps the fatal answer, so a preset that
		// never measured this does not move. And not where the failed
		// redirection had already stopped the shell on its own — a word
		// after `<&` that named no descriptor is the fatal status in ash
		// too (DuplicationTargetErrorForm).
		if st := r.diag().RedirectFailureStatus; st != 0 && !stopped {
			r.status = st
		}
		return
	}
	// One dialect ends the shell over a `<&word` that named something
	// other than a descriptor, and the boundary is the *command*: the
	// same word on an external command complains and carries on there.
	r.endsTheShellOverABadTarget(owner == redirOwnerThisShell)
	r.applyArrayOperandsPastAFailedOpen(ctx, c)
}

// traceThePrefixAheadOfTheRedirections writes a command's trace line where it
// is written before the redirections open, or adds it to lateTrace where it
// waits for them, and says whether the command is given up for a prefix value
// that would not expand. tracedHere is whether the ordered walk already wrote
// the prefix's lines; ahead is whether the prefix is traced in front of the
// command, late whether that line waits for the redirections, and asItGoes
// whether it is traced a word at a time. failedLate is made only on the route
// that waits, and is set once that line has been written. Split out of
// simpleCommand for #7907.
func (r *Runner) traceThePrefixAheadOfTheRedirections(
	c *syntax.SimpleCmd,
	argv []string,
	walk prefixWalk,
	lateTrace []func(),
	tracedHere, ahead, late, asItGoes bool,
) (failedLate *bool, _ []func(), stop bool) {
	switch {
	case tracedHere:
		// The prefix's lines are written; the command's is all that is left,
		// unless an entry with no parent stopped them. See
		// Runner.walkThePrefixBeforeTheRedirections.
		if !r.prefixTraceStoppedForNoParent {
			r.traceCommand(argv)
		}
		r.prefixTraceStoppedForNoParent = false
	case ahead && late:
		// After the redirections, with the prefix expanded there too. See
		// Semantics.TraceLineFollowsTheRedirections.
		failed := new(bool)
		failedLate = failed
		// The walk as it stands, which is what the line is written against:
		// it runs before anything below takes the walk again, and capturing
		// the variable itself kept it on the heap for every command.
		lateWalk := walk
		lateTrace = append(lateTrace, func() {
			if asItGoes {
				r.tracePrefixAsItGoes(c, argv, lateWalk)
			} else {
				r.expandPrefixTraceValues(c.Assigns, argv)
				if !r.assignmentGaveUp() {
					r.tracePrefixAndCommand(c, argv)
				}
			}
			// Read for both shapes of the line. The trace's expansion takes
			// the failure onto the record before the route below takes its
			// own walk, so that walk sees it as already there and runs the
			// command; this is what gives it up instead. Read for the
			// as-it-goes shape alone, `set -x` made dash and BusyBox ash run
			// `x=$((1/0)) eval …` with `x` empty where both end the script
			// without it (#6544).
			*failed = r.prefixWalkFailed(lateWalk)
		})
	case asItGoes:
		// A word at a time, and a value that would not expand gives the
		// command up here. The trace's own expansions take the failure off
		// the record before the route that would have read it, so without
		// this `set -x` made `a=$((1/0)) /bin/echo hi` run the program.
		r.tracePrefixAsItGoes(c, argv, walk)
		if r.givesUpForAFailedPrefix(walk, r.prefixCommandOf(argv)) {
			return nil, nil, true
		}
	case ahead:
		// Ahead of the redirections, which is measured and not incidental:
		// `z=1 cmd >/nope/f` writes `+ z=1` and `+ cmd` and *then* the
		// complaint about the file in bash — where dash, BusyBox ash and zsh
		// write no line at all, which is the branch above (#5547). After the
		// frozen-name check, so the column that refuses a prefix before it
		// evaluates anything still evaluates nothing.
		r.expandPrefixTraceValues(c.Assigns, argv)
		if !r.assignmentGaveUp() {
			// A value that would not expand gives the command up, and the
			// one line dash and BusyBox ash write for a prefixed command is
			// never reached: `set -x; a=1 b=${x?boom} true` writes the
			// complaint and nothing else there (#5509).
			r.tracePrefixAndCommand(c, argv)
		}
		// And the command is given up here, as on the as-it-goes road
		// above: the trace's expansion has put the failure on the record
		// before the route below takes its own walk, which then reads it as
		// already there and runs the command. Without this `set -x` made
		// dash and BusyBox ash run `x=$((1/0)) eval …`, where both end the
		// script (#6544).
		if r.givesUpForAFailedPrefix(walk, r.prefixCommandOf(argv)) {
			return nil, nil, true
		}
	}
	return failedLate, lateTrace, false
}

// runTheBuiltinTheWordNames is simpleCommand's builtin route: argv[0] named
// fn, a builtin, which runs in this shell under the command's prefix. The
// prefix is refused, applied and taken back here, and the builtin itself runs
// under its line's records in runABuiltinUnderItsLinesRecords. holdsItsLine
// says the command's trace line waits for a compound operand; the other
// arguments are callTheFunctionTheWordNames's. Split out of simpleCommand for
// #7907, with its defers running as simpleCommand returns.
func (r *Runner) runTheBuiltinTheWordNames(
	ctx context.Context,
	c, written *syntax.SimpleCmd,
	argv []string,
	fn Builtin,
	fdStores []fdVarStore,
	holdsItsLine bool,
	beforeLastArg string,
	beforeLastArgSet bool,
) error {
	if argv[0] == "eval" {
		r.noteANegatedCall(written)
	}
	// `$_` belongs to this call where the builtin's job is to run the
	// script's own commands — `eval` and `.` — exactly as it belongs to
	// a function call. See Runner.underscoreAcrossABuiltinsOwnCommands,
	// which reuses that bracket and is inert for every other builtin.
	defer r.underscoreAcrossABuiltinsOwnCommands(argv, beforeLastArg, beforeLastArgSet).undo()
	// An assignment prefixed to a builtin is visible to the builtin
	// while it runs — `IFS=: read x y` splits on the colon — and is
	// taken back afterward. The exception is a *special* builtin,
	// where POSIX has the assignment persist; dash and ksh93 follow
	// that and bash and zsh do not, so the dialect answers it.
	// A frozen name is decided before anything is assigned, and decided
	// once for the whole prefix: whether it is refused at all, whether
	// the builtin still runs, and whether the script ends here. Ahead of
	// the loop below because a refusal that costs the command must not
	// have applied the names in front of it first.
	// Asked only where there is a prefix: every use below is of an
	// assignment in it, or of a prefix walk, which with nothing written
	// cannot have failed. Asked for every builtin it was three or four
	// map lookups a command (#6496).
	var kind prefixCommand
	if len(c.Assigns) > 0 {
		kind = r.prefixCommandOf(argv)
	}
	// Taken here rather than below the refusal, because the frozen
	// names' values are expanded between the two and a marker behind
	// them would read a value that would not expand as something already
	// on the record. The redirections have been opened since the marker
	// runSimple took, and what they may have left is not this prefix's.
	walk := r.beginPrefixWalk(c.Assigns)
	// Put back once the refusal is made, which is what lets a refusal
	// that ends the shell leave the entries in front of it. See
	// interp/prefixentriesstay.go.
	frozenHeld := heldPrefix{route: heldExportRoute{set: true, kind: kind}}
	if !r.prefixCheckedFirst && r.expandThePrefixUpToTheFrozenName(c.Assigns, nil, false, &frozenHeld, kind) {
		// What the frozen name was being given is what failed, in one of
		// the four columns that evaluate it ahead of the refusal: its
		// sentence is the whole of what the script is told, and the
		// command is over. See interp/frozenprefixvalue.go.
		r.givesUpForAFailedPrefix(walk, kind)
		frozenHeld.release(r)
		return nil
	}
	refused, stop := r.refusePrefixes(c.Assigns, kind, true)
	frozenHeld.release(r)
	if stop {
		return nil
	}
	if kind.throughCommand && r.aPrefixSuppliesThePath(c.Assigns) {
		// `command` is a precommand word, so a PATH in front of it is a
		// PATH in front of whatever it runs — and the command hash
		// answers that the same way it answers a bare external command.
		// Before the loop below, because the loop is where the
		// assignment empties the table. See
		// holdCommandHashAcrossAPrefixedPath.
		defer r.holdCommandHashAcrossAPrefixedPath()()
	}
	// The declaration this prefix becomes a local under, where it is one,
	// so the store below lands in the running function's own cell. See
	// interp/prefixdeclarationlocal.go.
	local, answered := r.prefixLocalDeclaration(c.Assigns, argv)
	if !answered {
		return nil
	}
	// The marker was taken above the frozen names' values rather than
	// here, so a value of theirs that would not expand is this walk's
	// failure and gives the command up.
	undo, held := r.applyTheBuiltinPrefix(ctx, c, argv, kind, walk, refused, local)
	// A `{name}` this command stored, seen through the prefix — the same
	// as the function route above. See interp/fdvarprefix.go.
	r.fdVarStoresThroughThePrefix(c.Assigns, fdStores)
	// The names this command's prefix is holding, for the declaration
	// that may keep one of them — and the outer pair put back first,
	// because a builtin can run another one. See Runner.prefixHeldNames.
	outerHeld, outerKept, outerShadowed := r.prefixHeldNames, r.prefixKeptNames, r.prefixShadowed
	outerUndo, outerAssigns := r.prefixHeldUndo, r.prefixHeldAssigns
	r.prefixHeldNames, r.prefixKeptNames, r.prefixShadowed = held, nil, nil
	r.prefixHeldUndo, r.prefixHeldAssigns = undo, c.Assigns
	// Whether a failed value is ending the shell where the entries the
	// walk did apply stay as they are. See interp/prefixentriesstay.go.
	stays := false
	defer func() {
		kept, shadowed := r.prefixKeptNames, r.prefixShadowed
		r.prefixHeldNames, r.prefixKeptNames, r.prefixShadowed = outerHeld, outerKept, outerShadowed
		r.prefixHeldUndo, r.prefixHeldAssigns = outerUndo, outerAssigns
		if !stays {
			r.restoreVarsExcept(undo, kept, shadowed)
		}
	}()
	// A value that would not expand gives the builtin up. Behind the
	// take-back above rather than in front of it, so that the entries
	// the walk did apply before it failed are still put back — a prefix
	// is transient whether or not the command it stood in front of ever
	// ran — unless the failure ends the shell where the dialect leaves
	// them. See interp/prefixexpansionfailed.go.
	if r.prefixWalkFailed(walk) {
		stays = r.prefixEntriesStay(kind)
	}
	if r.givesUpForAFailedPrefix(walk, kind) {
		return nil
	}
	// The builtin is on the record for the duration, so a dialect that
	// names it in a diagnostic's location can. Saved and put back rather
	// than cleared: a builtin can run another one.
	return r.runABuiltinUnderItsLinesRecords(ctx, c, argv, fn, holdsItsLine)
}

// runABuiltinUnderItsLinesRecords runs the builtin fn for argv, with its
// prefix already applied, under the records its line keeps for it — the
// declaration's literal, compound and letter records, each set aside and put
// back because a builtin can run another one — and stores a declaration's
// array operands behind it. The second half of runTheBuiltinTheWordNames,
// split out for #7907.
func (r *Runner) runABuiltinUnderItsLinesRecords(
	ctx context.Context,
	c *syntax.SimpleCmd,
	argv []string,
	fn Builtin,
	holdsItsLine bool,
) error {
	outer := r.inBuiltin
	r.inBuiltin = argv[0]
	// `readonly a=(x)` has to set the array *before* the name is locked,
	// because locking it first refuses the very assignment the command
	// was given. Every other declaration utility wants the opposite
	// order: `local a=(x)` must make the name local first, or the array
	// lands in the caller's scope.
	//
	// Which is also what puts `readonly` on the other side of it in the
	// dialect that reads the word as its own `typeset -r`: there a
	// `readonly -a A=(x y)` inside a function is declaring a local, so
	// assigning first lands the array in the *caller's* scope and the
	// local comes into being empty. Where that is the reading it takes
	// the second order and the deferred freeze with it, which is the
	// same answer `declare -ar A=(x y)` has always needed — see
	// Semantics.ReadonlyDeclaresALocal.
	//
	// And a **container letter over an array literal** takes the second
	// order too, for the mirror of the first reason: the letter has to
	// be recorded before the literal is stored, or the value lands as
	// whatever kind it looks like and the letter then meets a name of
	// the other kind. See Runner.containerLetterOverALiteral.
	// And where the word *is* the declaration builtin under a second
	// name, it takes the declaration's order under every scope rather
	// than only inside a function — there is one word there, so there is
	// one ordering, and the scope test above reaches only half of it.
	// Measured: with the first order, `readonly -T TT tt=(a b)` at the
	// top level stored the array and then tied the name, which empties
	// it, where `typeset -rT TT tt=(a b)` — the same command under the
	// other spelling — kept both elements. See
	// Semantics.ReadonlyWord.
	locks := argv[0] == "readonly" &&
		r.sem().ReadonlyWord != ReadonlyWordIsTheDeclaration &&
		!r.readonlyScopesItsOperands() &&
		!r.containerLetterOverALiteral(argv, c)
	outerFreezing := r.freezing
	// Recorded whichever order the two halves run in, because the
	// refusal it feeds belongs to the *declaration* and `readonly -i
	// z=(1 2)` is refused in the same words as `typeset -i z=(1 2)`.
	outerLiterals := r.literalOperands
	r.literalOperands = arrayLiteralOperands(c)
	outerAssignments := r.assignmentWordsOf
	r.assignmentWordsOf = r.declarationWithAssignmentWords(c, argv)
	outerLetterContainers := r.containerByThisLinesLetter
	r.containerByThisLinesLetter = nil
	outerFloatLetters := r.floatLetterByThisLine
	r.floatLetterByThisLine = nil
	outerOverANonArray := r.operandsOverANonArray
	r.operandsOverANonArray = r.literalOperandsOverANonArray(argv)
	defer func() { r.operandsOverANonArray = outerOverANonArray }()
	// How long the command's word list is, so that a builtin reading its
	// operands **by position** can find them in it: the operands are its
	// tail, and `args` has neither the utility's own word nor its
	// letters. See Runner.tieOperandIsAnArrayLiteral, which is the one
	// reader — and which needs the position rather than the name.
	outerArgvLen := r.declarationArgvLen
	r.declarationArgvLen = len(argv)
	outerCompounds := r.compoundOperands
	r.compoundOperands = compoundLiteralOperands(c)
	outerCompoundUnset := r.compoundOperandUnset
	r.compoundOperandUnset = r.compoundOperandsHoldingNothing()
	// Recorded by the builtin as it reads its letters, and read by the
	// operand assignments that run after it — so it is cleared here
	// rather than seeded, and restored beside literalOperands for the
	// same reason: a builtin can run another one.
	outerIndexed := r.indexedLetterHere
	r.indexedLetterHere = nil
	outerTable := r.tableLetterHere
	r.tableLetterHere = nil
	outerGlobal := r.globalLetterHere
	r.globalLetterHere = nil
	// And the held listing, for the reason every field above it is saved:
	// a builtin can run another one, and the inner `-p` must not write the
	// outer one's rows.
	outerHeldListing := r.heldListing
	r.heldListing = heldListing{}
	if locks {
		r.literalOperandsOverACycle(c)
		r.assignOperands(ctx, c, false)
	} else {
		// `declare -ar A=(x y)` has the same problem `readonly` solves by
		// assigning first, and cannot solve it the same way — the array
		// has to land after the shadow. So the *freeze* waits instead:
		// the operand is part of the declaration that is applying `-r`,
		// so `-r` cannot be what refuses it. Without this the refusal
		// added below turned `declare -ar A=(x y)` into a refusal of its
		// own value, and `declare -Ar M=([k]=v)` with it.
		r.freezing = operandNames(c)
	}
	// Whether the word that reached this builtin was written or came
	// out of an expansion, which one dialect's `command` is the only
	// reader of. Saved and put back for the reason r.inBuiltin is: a
	// builtin runs builtins.
	outerWritten := r.commandWordWasWritten
	r.commandWordWasWritten = commandWordWasWritten(c)
	// Whether this word makes **private** bindings, which the operand
	// store below has to know and cannot ask the builtin, since the
	// builtin has returned by then. Cleared first so that what comes
	// back is this line's answer and not an enclosing one's — see
	// Runner.privateDeclarationRan.
	outerPrivateRan := r.privateDeclarationRan
	r.privateDeclarationRan = false
	// And whether this word wrote the `-h` letter, on exactly the same
	// terms and for the same reason: `typeset -h v=(a b)` retypes the
	// name from the operand store below, which runs after the builtin has
	// returned and cannot ask it what letters it read. See
	// Runner.watchDeclarationKinds, where a line writing the letter is what
	// exempts it from the rule that a kind change forgets the attribute.
	outerHideRan := r.hideLetterWritten
	r.hideLetterWritten = false
	outerRanAWord := r.commandRanAWord
	r.commandRanAWord = false
	outerKeptLiterals := r.refusedLineKeptItsLiterals
	r.refusedLineKeptItsLiterals = false
	st := r.callBuiltin(ctx, argv[0], fn, argv[1:])
	keptLiterals := r.refusedLineKeptItsLiterals
	r.refusedLineKeptItsLiterals = outerKeptLiterals
	if !r.commandRanAWord {
		r.reportExitValue(st)
	}
	r.commandRanAWord = outerRanAWord
	privateRan := r.privateDeclarationRan
	r.privateDeclarationRan = outerPrivateRan
	hideRan := r.hideLetterWritten
	r.hideLetterWritten = outerHideRan
	r.commandWordWasWritten = outerWritten
	r.inBuiltin = outer
	st, fatal := r.storeABuiltinsOperandsBehindIt(
		ctx,
		c,
		argv,
		st,
		keptLiterals,
		locks,
		privateRan,
		hideRan,
		outerPrivateRan,
		outerHideRan,
	)
	// The command's own trace line, now that the compound operand written
	// in front of it has been performed — and thrown away rather than
	// written where that operand was refused, which is the column's own
	// answer: `typeset -r c=(z=9); typeset c=(a=2)` is the refusal alone
	// there, with neither the member's line nor the command's. Already
	// gone where the utility itself wrote something, since anything it
	// writes releases the line first. See
	// interp/compoundoperandorder.go.
	//
	// Asked of the local rather than of r.heldTrace, because a line that
	// is waiting is not necessarily *this* command's: a builtin run from
	// inside one — `echo` in a member's `$( … )` — reaches here too, and
	// releasing the held line there wrote it in front of the operand it
	// was being held for and then again at the end.
	switch {
	case !holdsItsLine:
	case r.assignFailed || r.ctl == controlExit:
		r.dropHeldCommandTrace()
	default:
		r.flushHeldCommandTrace()
	}
	r.applyDeferredFreeze()
	// The listing a `-p` declaration held back, now that its own operands
	// have landed — which is the whole of what that spelling needed, since
	// the assignment above is where the value is really written. Behind
	// the freeze so that a name is listed with every part of its
	// declaration on it. See interp/declareprintoperand.go.
	if code, listed := r.listingHeldForItsOperands(); listed && st == 0 && !fatal {
		st = code
	}
	r.freezing = outerFreezing
	r.literalOperands = outerLiterals
	r.assignmentWordsOf = outerAssignments
	r.containerByThisLinesLetter = outerLetterContainers
	r.floatLetterByThisLine = outerFloatLetters
	r.declarationArgvLen = outerArgvLen
	r.compoundOperands = outerCompounds
	r.compoundOperandUnset = outerCompoundUnset
	r.indexedLetterHere = outerIndexed
	r.tableLetterHere = outerTable
	r.globalLetterHere = outerGlobal
	r.heldListing = outerHeldListing
	if fatal {
		r.fatalStatusSettled = false
		return nil
	}
	// A builtin can consult an axis of its own — `echo` asks about
	// backslash escapes — so the check is repeated after it runs as well
	// as before, and its status is discarded when one went unanswered.
	if r.unspecified {
		r.status = 2
		return nil
	}
	if r.fatalStatusSettled {
		// A fatal refusal inside the builtin settled the status the
		// shell ends with, and the builtin's own return is not it. See
		// Runner.producedFreezeUnderALocalEndsAtZero.
		r.fatalStatusSettled = false
		return nil
	}
	r.status = st
	return nil
}

// storeABuiltinsOperandsBehindIt stores a declaration's array operands once
// the builtin has returned st, where the order does that after the builtin
// (locks is the other order), and says what the line's status is then and
// whether a fatal error settled it. keptLiterals is whether a refused letter
// kept the literals; privateRan and hideRan are what the builtin recorded,
// put back for the store alone over the outer values. Split out of
// runABuiltinUnderItsLinesRecords for #7907.
func (r *Runner) storeABuiltinsOperandsBehindIt(
	ctx context.Context,
	c *syntax.SimpleCmd,
	argv []string,
	st int,
	keptLiterals, locks bool,
	privateRan, hideRan, outerPrivateRan, outerHideRan bool,
) (int, bool) {
	fatal := false
	// A refused letter stops the builtin and not, in every dialect, the
	// array literals written behind it: see interp/refusedlineliterals.go.
	// Nor does any other refusal stop the literals the operand walk placed
	// ahead of the utility: see Runner.literalsPlacedOutliveTheUtility.
	placedStay := st != 0 && !keptLiterals && r.literalsPlacedOutliveTheUtility()
	if (st == 0 || keptLiterals || placedStay) && !locks {
		// A `-g` declaration's array literal lands on the shell's own
		// cell, under whatever local or call prefix is standing on the
		// name. Around the operand assignment rather than inside the
		// builtin, because that is where this value is written — see
		// interp/globaloperand.go.
		putShadowsBack := r.globalOperandsRunOnTheShellsOwnCell()
		// Nothing is speaking here — the builtin has returned and
		// r.inBuiltin is back to whatever was outside it — so a refusal
		// this store raises carries no name. The dialect that answers
		// with the enclosing call's puts it in the same place, which is
		// what the letter's own ordering left empty. See
		// Runner.operandLocatedUnderTheCall.
		outerCall := r.inBuiltin
		if call, under := r.operandLocatedUnderTheCall(); under &&
			r.containerLetterOverALiteral(argv, c) {
			r.inBuiltin, r.locatedUnderACall = call, true
		}
		r.privateDeclarationRan = privateRan
		r.hideLetterWritten = hideRan
		r.assignOperands(ctx, c, placedStay)
		r.hideLetterWritten = outerHideRan
		r.privateDeclarationRan = outerPrivateRan
		r.inBuiltin, r.locatedUnderACall = outerCall, false
		putShadowsBack()
		switch {
		case r.ctl == controlExit:
			// Something here was fatal, and a fatal error has already set
			// the status its dialect gives one. The builtin's own 0 must
			// not be written over it below: two of the four end the
			// script on a refused declaration operand and both reported 0
			// for having done so.
			//
			// Reached only where the builtin itself reported 0, which is
			// what keeps this away from the option refusals — those are
			// fatal in one dialect too, and the status they report is the
			// one the corpus pins.
			fatal = true
		case keptLiterals, placedStay:
			// The refusal's own status stands over whatever the
			// literals did: the line has already failed.
		case r.assignFailed, r.lettersRefusedTheOperand:
			// A refused operand is the declaration's own failure, and
			// biDeclare cannot see it: the operand assignments land after
			// the builtin has returned, so the 0 it reported for the
			// attributes it did apply stood over the value it did not.
			// `readonly A; declare -a A=(p q)` said `A: readonly
			// variable` and reported 0. Every other spelling of the same
			// refusal already reports 1 — see biDeclare's own check.
			st = 1
		}
	}
	return st, fatal
}

// callTheFunctionTheWordNames is simpleCommand's function route: argv[0]
// named fn, a function that outranks the builtins and programs of that name.
// written is the command as the tree holds it, fdStores the `{name}` stores
// its redirections made, nothingBack whether its redirections are the last
// list's and never put back, and beforeLastArg the `$_` the call puts back.
// Split out of simpleCommand for #7907; its defers run as simpleCommand
// returns, ahead of simpleCommand's own, as they did when they were written
// there.
func (r *Runner) callTheFunctionTheWordNames(
	ctx context.Context,
	c, written *syntax.SimpleCmd,
	argv []string,
	fn *syntax.FuncDecl,
	fdStores []fdVarStore,
	nothingBack bool,
	beforeLastArg string,
	beforeLastArgSet bool,
) error {
	r.noteANegatedCall(written)
	// A name the dialect's prelude presents is a builtin to every
	// question asked about it, so switching it off has to stop the word
	// finding it — and the implementation is a function in the one table
	// this shell has, so nothing else would. Measured 2026-09-20:
	// `disable pushd; pushd /tmp` on zsh 5.9.2 and `enable -n pushd;
	// pushd /tmp` on bash 5.3.20 are both `command not found` at 127.
	// See Runner.presentedButSwitchedOff (#1117).
	//
	// A name the shell is still waiting to read a body for is read now,
	// and the definition the file leaves is what runs. Here rather than
	// inside the call, because the call is handed the declaration it
	// found and the load replaces it. See Runner.SetUndefinedFunctionLoader.
	if r.loadUndefinedFunction(ctx, argv[0]) {
		reloaded, still := r.funcs[argv[0]]
		if !still {
			// The loader took the name away — a file that did not
			// define it, which the dialect has already complained
			// about. There is nothing left to call.
			return nil
		}
		fn = reloaded
	}
	// A prefix to a frozen name is refused here, because the call below
	// is where this command ends: only the builtin path assigns through
	// setVarAs, so only that path ever met the refusal, and a prefix to
	// a function was taken in silence. `readonly x=1; x=2 f` reported 0
	// with nothing on stderr where all six panel columns complain.
	// The value is expanded before the refusal is reported, which is what
	// the external route has always done: three of the panel name the
	// expansion's failure and never mention the frozen name, and bash
	// checks the prefix first and never evaluates the value at all.
	// Ours is on the expand-first side, and this is the line that stops
	// the two routes answering it differently — a prefix to a function is
	// otherwise discarded, so its value was never expanded and bash's
	// answer fell out of a gap rather than a choice (#1219).
	// Taken again here: the redirections have been opened since the one
	// above, and what they may have left on the record is not this
	// prefix's. In front of the frozen-name expansion below rather than
	// behind it, because that loop expands a prefix's value and so is
	// part of this walk — a marker taken after it would read a value
	// that would not expand as something that had already failed.
	walk := r.beginPrefixWalk(c.Assigns)
	// Put back once the refusal is made, which is what lets a refusal
	// that ends the shell leave the entries in front of it. See
	// interp/prefixentriesstay.go.
	// A prefix scoped to a `function`-form call makes a cell of its own,
	// so a readonly name outside it does not freeze it. See
	// prefixEntryIsFrozen.
	savedFresh := r.prefixMakesAFreshCell
	r.prefixMakesAFreshCell = fn != nil && fn.Keyword && r.sem().PrefixToAKeywordFunctionIsScopedToTheCall == Yes
	frozenHeld := heldPrefix{route: heldExportRoute{set: true, kind: prefixCommand{kind: prefixBeforeFunction}}}
	if !r.prefixCheckedFirst && r.expandThePrefixUpToTheFrozenName(c.Assigns, nil, false, &frozenHeld,
		prefixCommand{kind: prefixBeforeFunction}) {
		// A frozen name's own value is what failed, in one of the four
		// columns that evaluate it first: the expansion's sentence is
		// the whole of what the script is told, the refusal is never
		// written, and the command is over. See
		// interp/frozenprefixvalue.go.
		r.givesUpForAFailedPrefix(walk, prefixCommand{kind: prefixBeforeFunction})
		frozenHeld.release(r)
		return nil
	}
	refused, stop := r.refusePrefixes(c.Assigns, prefixCommand{kind: prefixBeforeFunction}, !r.expandErr)
	r.prefixMakesAFreshCell = savedFresh
	frozenHeld.release(r)
	if stop {
		return nil
	}
	// A numbered prefix is applied to the shell here, which is measured
	// and is why the acting spelling is called rather than the asking
	// one: `set -- a b; 1=X f` shows the function `X` in `$1`.
	//
	// And a named one is applied too, which is what the whole panel does
	// and what this shell did not: the prefix used to be dropped on the
	// floor here, so `f(){ echo "[$v]"; }; v=1; v=9 f` printed `[1]`
	// where all seven columns print `[9]` (#2407). What happens to it
	// *after* the call, and whether a command the function starts is
	// told about it, are the two axes taken back below.
	// The caller's getopts cursor, before a prefix moves it. See the
	// take-back below.
	callerWord, callerChar, callerAssigned := r.optWord, r.optChar, r.optindAssigned
	// Whether the cell the prefix writes belongs to the **call** rather
	// than to the shell. Asked once for the command and not once per
	// name, because it is a fact about the function being called — see
	// Runner.prefixScopedToTheCall, where the panel is.
	scoped := r.prefixScopedToTheCall(fn, c.Assigns)
	if r.unspecified {
		return nil
	}
	// A traced call's prefix is stored as the shell's own first, and
	// then worked through again as the call's. See
	// interp/tracedcallprefix.go (#7092).
	var persisted []savedVar
	if scoped && r.tracedCallWorksItsPrefixTwice(fn, argv[0]) {
		var over bool
		if persisted, over = r.persistThePrefixAheadOfATracedCall(ctx, c, argv, walk, refused); over {
			return nil
		}
	} else if r.unspecified {
		return nil
	}
	undo, callHeld := r.applyTheFunctionPrefix(ctx, c.Assigns, walk, refused, scoped)
	// The names this call's prefix is holding, for a valueless
	// declaration inside the body that would otherwise hide them — see
	// Runner.prefixEntryShadowed. Put back rather than cleared, because
	// a function calls functions: an inner call written without a prefix
	// of its own is holding nothing, and the outer call's names come back
	// when it returns.
	// A `{name}` this command stored, seen through the prefix that names
	// it in the dialects that store after the prefix. See
	// interp/fdvarprefix.go.
	r.fdVarStoresThroughThePrefix(c.Assigns, fdStores)
	p := aCallsPrefix{
		held: callHeld, undo: undo, persisted: persisted, scoped: scoped, walk: walk,
		callerWord: callerWord, callerChar: callerChar, callerAssigned: callerAssigned,
	}
	return r.callAFunctionUnderItsPrefix(ctx, argv, fn, p, nothingBack, beforeLastArg, beforeLastArgSet)
}

// aCallsPrefix is the prefix the function route applied for a call, which
// callAFunctionUnderItsPrefix holds while the body runs and takes back once
// it returns.
type aCallsPrefix struct {
	// The names the prefix holds, and what putting them back takes;
	// persisted is a traced call's prefix, stored as the shell's own first.
	held            []string
	undo, persisted []savedVar
	// Whether the cells the prefix wrote belong to the call.
	scoped bool
	// The prefix walk, which says whether a value would not expand.
	walk prefixWalk
	// The caller's getopts cursor, before the prefix moved it.
	callerWord, callerChar int
	callerAssigned         bool
}

// callAFunctionUnderItsPrefix calls fn for argv with the call's prefix p
// applied, and takes p back once the body returns. The second half of
// callTheFunctionTheWordNames, split out for #7907 so that the defers here are
// few enough, over few enough returns, for the compiler to open-code them:
// this is every function call's path.
func (r *Runner) callAFunctionUnderItsPrefix(
	ctx context.Context,
	argv []string,
	fn *syntax.FuncDecl,
	p aCallsPrefix,
	nothingBack bool,
	beforeLastArg string,
	beforeLastArgSet bool,
) error {
	callHeld, undo, persisted, scoped, walk := p.held, p.undo, p.persisted, p.scoped, p.walk
	callerWord, callerChar, callerAssigned := p.callerWord, p.callerChar, p.callerAssigned
	outerCallHeld := r.functionPrefixNames
	r.functionPrefixNames = callHeld
	// And the same names as a **frame**, so that an `unset` written
	// inside a function this one calls can find them: the field above is
	// reset for every call and answers about the innermost one alone.
	// See interp/unsetenclosinglocal.go.
	//
	// Pushed only where there is a prefix, and taken off by *truncating*
	// rather than by putting a saved slice back. Both matter and the
	// second is what an early version got wrong: a call written without a
	// prefix of its own pushed an empty frame and then restored the slice
	// it had captured on the way in, which threw away the entry an
	// `unset` inside it had just taken out of an **outer** call's frame —
	// so `q=P c` with `c(){ d; }` and `d(){ unset q; q=NEW; }` gave the
	// name back its old value on the way out.
	frame := len(r.callPrefixes)
	if len(callHeld) > 0 {
		r.callPrefixes = append(r.callPrefixes,
			callPrefixFrame{
				names: callHeld, undo: undo, scoped: scoped,
				// Taken here, before the call's own scope is pushed, so
				// a `local` inside the body counts as inside this frame
				// and one the *caller* already had counts as outside it.
				// See Runner.shellsOwnCellUnderACallPrefix.
				scopeDepth: len(r.scopes),
			})
	}
	defer func() {
		r.functionPrefixNames = outerCallHeld
		r.callPrefixes = r.callPrefixes[:frame]
	}()
	// The line the *call* was written on, because the take-back below
	// runs once the body has moved the record to wherever its last
	// command was. A refusal of the axis there is about this command and
	// has to say so.
	callLine := r.line
	// Whether a failed value is ending the shell where the entries the
	// walk did apply stay as they are. See interp/prefixentriesstay.go.
	stays := false
	defer func() {
		bodyLine := r.line
		r.line = callLine
		// From the frame and not from `undo`, because an `unset` inside
		// the body may have taken an entry out: putting that one back
		// would resurrect a binding the script has just removed.
		left := undo
		if frame < len(r.callPrefixes) {
			left = r.callPrefixes[frame].undo
		}
		if !stays {
			r.takeBackFunctionPrefix(left, scoped)
			r.takeBackFunctionPrefix(persisted, false)
		}
		if scoped && slices.Contains(callHeld, "OPTIND") {
			// A prefixed OPTIND was the call's own cursor (see
			// localizeGetoptsCursor), so the caller gets back the
			// cursor it had, place inside a word and all — the cell's
			// take-back is not an assignment that moves it. Measured
			// 2026-10-15 on ksh93u+, `set -- -ab; getopts ab o;
			// function f { :; }; OPTIND=2 f; getopts ab o` reads `b`
			// at 2 (#6538).
			r.optWord, r.optChar, r.optindAssigned = callerWord, callerChar, callerAssigned
		}
		r.line = bodyLine
	}()
	// A value that would not expand gives the call up. Behind the
	// take-back above for the reason the builtin route's is: the entries
	// the walk did apply before it failed are still the command's and
	// still transient, unless the failure ends the shell where the
	// dialect leaves them. See interp/prefixentriesstay.go.
	if r.prefixWalkFailed(walk) {
		stays = r.prefixEntriesStay(prefixCommand{kind: prefixBeforeFunction})
	}
	if r.givesUpForAFailedPrefix(walk, prefixCommand{kind: prefixBeforeFunction}) {
		return nil
	}
	// `$_` belongs to the *call* and not to the body: whatever the last
	// command inside it was handed, the caller reads what the call was.
	// Unanimous across bash, ksh93 and zsh, and #3134's first defect.
	defer r.underscoreAcrossAFunctionCall(beforeLastArg, beforeLastArgSet).undo()
	if nothingBack {
		defer r.standNothingBack()()
	}
	err := r.callFunc(ctx, fn, argv[1:])
	// Not for the call a trap makes to its `TRAP…` function: measured,
	// `TRAPUSR1(){ false }` reports nothing when the signal arrives,
	// where `trap false USR1` reports the line.
	if _, _, trapCall := r.trapFunctionCondition(argv[0]); err == nil && (!trapCall || !r.inTrapBody) {
		r.reportExitValue(r.status)
	}
	// A call's list is one the dialect leaves up when the call is the
	// last command, where a builtin's or a program's is put back.
	if err == nil && nothingBack {
		r.runExitTrapUnderTheLastCommandsRedirections(ctx)
	}
	return err
}

// runAPrefixedProgram runs argv as a program, with c's prefix as its environment:
// the end of simpleCommand, for a word nothing in this shell answers for, and
// the route `command` takes to a program where the prefix is expanded in the
// child (see Runner.commandsProgramTakesTheChildsRoute). external is how the
// prefix reads the command, which says whether `command` was written, and
// defaultPath is `command -p`.
func (r *Runner) runAPrefixedProgram(
	ctx context.Context,
	c *syntax.SimpleCmd,
	argv []string,
	external prefixCommand,
	defaultPath bool,
) error {
	// An assignment prefix applies to this command's environment only.
	//
	// A frozen name is decided first, and for the whole prefix at once, the
	// same way the builtin route decides it. The report waits for the value
	// to have expanded below, because the order of the two is a dialect
	// question and not this one's.
	// Whether a frozen name's value is this route's to expand. The other
	// three reach the question through expandTheFrozenPrefixValues; this one
	// expands every value on its way to the child's environment, so here it
	// takes the shape of a skip. See interp/frozenprefixvalue.go.
	frozenValueSpent := r.frozenPrefixValueIsSpentForAChild(c.Assigns)
	if r.unspecified {
		return nil
	}
	// The shell the prefix's stores land in. An external command is run by a
	// **child**, and where a hook is watching one of these names, or a type
	// letter on one would fold its value, the store is the child's — see
	// Runner.prefixChildForTheStores.
	// And the shell the prefix's values are *expanded* in, which is that
	// child as well in the dialects that expand them there: a side effect in
	// a value stays in it. See Runner.prefixExpansionShell.
	ex := r.prefixExpansionShell(c.Assigns)
	child := ex.prefixChildForTheStores(c.Assigns)
	if r.unspecified {
		return nil
	}
	var prefixEnv []string
	// The produced names whose plain prefix has had its draw. See
	// Runner.drawForAPlainPrefix.
	var drewFor []string
	// What the prefix has assigned so far, visible to the entries behind it.
	// An external command is run by a child, so this route makes no store of
	// its own and there was nothing for the next entry to read — see
	// interp/prefixsees.go, where the panel is. Released before the
	// environment is read, so the child is handed the prefix and not this
	// shell's cells rewritten. Exported while it is held, since it is the
	// child's environment: `v=old; v=new w=$(printenv v) printenv w` is `new`
	// in every column (#7003). See interp/prefixheldexport.go.
	held := heldPrefix{route: heldExportRoute{set: true, kind: external}}
	// The PATH the prefix supplies, if it supplies one, held so that the
	// search below is made with it — see reachPrefixedPath.
	prefixPath, pathFromPrefix := "", false
	var prefixArrays []string
	// Taken again for the reason the function route's is.
	walk := r.beginPrefixWalk(c.Assigns)
	for _, a := range c.Assigns {
		if ex.prefixWalkFailed(walk) {
			// The entries behind a value that would not expand are not
			// expanded at all — see interp/prefixexpansionfailed.go, where
			// the panel is and where the command is given up once the walk
			// is over.
			break
		}
		if a.Operand {
			// Unreachable as things stand — every name that takes an operand
			// assignment is a builtin, so no external command ever gets here
			// with one. Kept so that the two kinds are told apart wherever
			// assignments are read, rather than in some of the places.
			continue
		}
		if _, ok := positionalAssignIndex(a.Name); ok {
			// A positional parameter in front of an external command is the
			// one place the construct does nothing: `set -- a b; 1=X
			// /bin/echo hi` leaves `a b`, and `1=X /usr/bin/env` shows the
			// child no `1`. Not applied and not exported, which is both
			// halves of that.
			//
			// The value expands all the same, which is measured rather than
			// assumed and is the same reading the subscripted prefix below
			// gets: `set -- p q; 1=$(echo side >&2; echo v) /bin/echo hi`
			// writes `side` in zsh 5.9.2, with or without a trace, and
			// leaves the parameters where they were. Expanding here is also
			// what keeps the value the trace renders from being a second
			// expansion, since prefixExpansion reads back what
			// expandPrefixTraceValues put aside.
			_ = ex.prefixValue(a)
			r.warnATruncatedPosition(a.Name)
			continue
		}
		if frozenValueSpent && r.prefixEntryIsFrozen(a) {
			// Refused without its value ever being evaluated, so
			// `x=$((1/0)) cmd` says nothing about the division in the column
			// that answers so — or already evaluated by the early check,
			// where a second expansion here would run a substitution twice.
			// The name keeps its value and the child sees that, the same as
			// below. See interp/frozenprefixvalue.go.
			if r.prefixRefusalEndsTheWalk(external) {
				// And nothing behind it is expanded either, in a shell that
				// gives the command up at the refusal (#6511). No preset
				// reaches this today — the one column that skips the value
				// (bash) carries on past the refusal — so it is here for the
				// shape rather than a measured row; the branch below is the
				// one dash, ash, ksh93 and zsh take.
				break
			}
			continue
		}
		if r.subscriptedPrefixDropped(a) {
			// Refused, and refused ahead of its own value: the child is
			// handed nothing for the name and no substitution in the
			// right-hand side runs. See interp/prefixsubscript.go.
			continue
		}
		// Split rather than prefixValue, because the two halves are two
		// different things to a hook: `.append` is entered with the part
		// being appended and `.set` with the whole value. Expanded here
		// either way, so a substitution in the right-hand side runs once and
		// runs where the trace wrote it.
		//
		// An element write's subscript is read by the child too, in turn —
		// its words ahead of the value where the dialect expands them first,
		// its arithmetic after — and a subscript that will not evaluate
		// costs the command: measured 2026-10-28, `b[1/0]=v /usr/bin/true;
		// echo after $?` writes the division and `after 1` in ksh93u+ and
		// zsh 5.9.2, where this route never read the subscript and ran the
		// program at 0. Taken from the walk where `set -x` read it already.
		// See interp/prefixsubscriptinturn.go.
		inTurn, _ := ex.readPrefixSubscriptBeforeTheValue(a)
		if ex.prefixWalkFailed(walk) {
			break
		}
		part := ex.prefixExpansion(a)
		value := ex.prefixJoined(a, part)
		if r.refuseADottedPrefix(a, value, false, false) {
			// A program takes no dotted name, and the walk ends here. See
			// interp/dottednoparent.go.
			break
		}
		if r.programsPrefixAimsTheCallsOwnReferenceInward(a, value) {
			// Refused, and the program is not run. See
			// Semantics.ProgramsPrefixAimingTheCallsOwnReferenceIsRefused.
			held.release(ex)
			return nil
		}
		if r.prefixEntryIsFrozen(a) && r.prefixRefusalEndsTheWalk(external) {
			// Its own value expanded, in the columns that evaluate it before
			// refusing the name, and the walk ends here: the entries behind a
			// refused one are never expanded where the refusal gives the
			// command up. See Runner.prefixRefusalEndsTheWalk (#6511).
			break
		}
		if ex.prefixStoresAnArray(a) {
			// The value was read as a pattern and matched more than one
			// name, or was an array literal read as the array, so the entry
			// is an **array** — and no child's environment can carry one.
			// Recorded rather than merely skipped, because the name has to
			// be taken out of what the child is given: see
			// withoutPrefixArrayNames. Held as the array for the entries
			// behind it all the same — see Runner.holdPrefixEntry.
			landsOn, _ := r.prefixEntryName(a.Name, heldExportRoute{})
			prefixArrays = append(prefixArrays, landsOn)
			ex.holdPrefixEntry(&held, a, value)
			continue
		}
		if prefixIsSubscripted(a) {
			// A child runs this command, so an element store would be the
			// child's — and an array reaches no child's environment, so
			// there is nothing to hand over either. The value has expanded
			// above because that much is measured: `arr[1]=$(echo side >&2;
			// echo v) /usr/bin/true` writes `side` in ksh93 and zsh and
			// leaves the element where it was. And so is the subscript, in
			// the child's copy, as the store would read it.
			// Held as the element it writes, and the array's name handed
			// on where the column does. See
			// Runner.placeAPrefixElementForAChild.
			prefixEnv = r.placeAPrefixElementForAChild(ex, &held, a, part,
				inTurn && !ex.prefixWalkFailed(walk), prefixEnv)
			if r.unspecified {
				held.release(ex)
				return nil
			}
			continue
		}
		// The report waits for the value to have expanded, because the order
		// of the two is a dialect question and not this change's: bash checks
		// the prefix before it expands anything and before it opens a
		// redirection, so `x=$((1/0)) cmd` and `x=2 cmd >/nope/f` complain
		// about `x` there and about the expansion and the file everywhere
		// else. Ours is on the everywhere-else side on both, and staying
		// there is what keeps this change to the half the panel agrees on.
		if r.prefixEntryIsFrozen(a) {
			// Refused, so nothing is appended: the assignment did not happen,
			// and the child is handed this shell's own environment for the
			// name. The two are only distinguishable with the name exported,
			// which is how it was measured — `export x; readonly x=1; x=2
			// env` shows the child `x=1` in bash and bash 3.2, and no column
			// in the panel ever shows it `x=2`. We showed it `x=2` and said
			// nothing, which is the silent half of #1219: a refusal that
			// hands the refused value on is not a refusal.
			continue
		}
		if child != nil && (r.disciplined != nil || r.prefixStoreFoldsThroughTheLetters(a)) {
			// The store the child makes, and the hook and the type letters
			// that go with it: what the store leaves is what the child is
			// handed. Every entry, where a hook could be watching — one may
			// write a name another entry reads — and only the entries the
			// letters fold where none can, so a letterless `HISTSIZE=5`
			// beside a typed entry never reaches a parameter's writer.
			stored, failed := child.prefixStoredForAChild(a, part)
			if failed {
				// The letters would not take the value, and the store has
				// said so. The failure is this command's, where an
				// expansion's would be, so it is put on the record the walk
				// reads: nothing behind it is expanded and the command is
				// given up below (#6698).
				ex.expandErr, ex.ctl = child.expandErr, child.ctl
				break
			}
			value = stored
		}
		// The entry is named for where the value landed and not for the word
		// in front of the command, which a **name reference** makes two
		// different names: `target=T; declare -n foo=target; foo=bar env`
		// hands the child `target=bar` in bash 5.3.20 and ksh93u+ alike, and
		// this shell handed it `foo=bar` — a name holding the *target's*
		// name everywhere else. Unanimous in the two columns that have
		// references, so it is done here and not asked. See
		// interp/namerefprefix.go (#4110).
		landsOn, _ := r.prefixEntryName(a.Name, heldExportRoute{})
		// A reference aimed at an element, in the column that makes no fresh
		// cell of it, hands the child nothing: the entry is the element's,
		// and an element reaches no child's environment, any more than
		// `b[1]=Z` in front of a program does. Measured 2026-12-25, `b=(x y
		// z); typeset -n u=b[1]; u=Z /usr/bin/printenv u` is status 1 on
		// ksh93u+, where bash 5.3.20 makes `u` a fresh plain cell and hands
		// the child `u=Z` (#7650). It is held for the entries behind it all
		// the same.
		if !slices.Contains(drewFor, landsOn) && r.drawForAPlainPrefix(landsOn) {
			// The draw a plain prefix costs the shell's generator, once a
			// command however many entries name it, as on every other
			// route: `RANDOM=3 /usr/bin/true` moves it one place in bash
			// 5.3.20. See ProducedDeclaration.PrefixDraws.
			drewFor = append(drewFor, landsOn)
		}
		if !r.prefixWritesAnElementThroughItsReference(landsOn) {
			if landsOn == "PATH" {
				// The last one wins, the same way the child's environment
				// resolves `PATH=/a PATH=/b cmd`: what is appended last is
				// what reaches it.
				prefixPath, pathFromPrefix = value, true
			}
			prefixEnv = append(prefixEnv, landsOn+"="+value)
		}
		name, ok := r.prefixHoldableName(a, heldExportRoute{})
		if ok && !ex.holdPrefixThroughAnElementReference(&held, a, value) {
			cycle := ex.outputParameterIsACycle(name)
			held.hold(ex, name, value)
			ex.holdPrefixEntryOverACycle(name, cycle)
		}
		// And the entry fires, with the value held where the action can see
		// it. See Semantics.DebugTrapFiresForEachPrefixAssignment.
		if ok && ex.debugFiresForEachAssignment() {
			ex.fireDebugTrapOverAssignmentText(ctx, assignmentOperatorText(a)+part)
		}
		if r.prefixWritesAnElementThroughItsReference(landsOn) {
			// The element's array goes to the child as `b[1]=Z` sends it,
			// read once the element is held (#7669).
			if entry, ok := r.prefixElementBaseForAChild(ex, a); ok {
				prefixEnv = append(prefixEnv, entry)
			}
			if r.unspecified {
				held.release(ex)
				return nil
			}
		}
	}
	held.release(ex)
	// What the child's expansion left on the record is this command's
	// failure, and nothing else of the child comes back. See
	// Runner.prefixExpansionShell.
	r.takeThePrefixChildsFailure(ex)
	// A value that would not expand gives the command up, here rather than
	// in front of refusePrefixes below: the report there is already withheld
	// when an expansion failed, because three of the panel name the
	// expansion and never mention the frozen name. See
	// interp/prefixexpansionfailed.go.
	if r.givesUpForAFailedPrefix(walk, external) {
		return nil
	}
	// Read after the stores above rather than before them, so a hook that
	// wrote some *other* exported name is answered by the environment the
	// child is given. See Runner.prefixChildForTheStores.
	env := r.environ()
	if child != nil {
		env = child.environ()
	}
	// Whether a `{name}` this command stored is in the program's
	// environment is a dialect's question, and it is asked of the
	// environment before the prefix joins it: the prefix is the program's
	// own word for the name and wins in every column. See fdVarEnviron.
	env = r.fdVarEnviron(env)
	if r.unspecified {
		return nil
	}
	env = append(withoutPrefixArrayNames(env, prefixArrays), prefixEnv...)
	if _, stop := r.refusePrefixes(c.Assigns, external, !r.expandErr); stop {
		// The entries in front of the refused one were released before the
		// environment was read, and a refusal that ends the shell leaves
		// them where the dialect leaves a failed prefix's: measured
		// 2026-10-30, `trap 'echo $v' EXIT; v=old; readonly r=0; v=new r=1
		// /usr/bin/true` writes `new` in dash 0.5.12 (#7004). The walk ends
		// at the refused entry in that column, so what it handed the child
		// is exactly what was in front of it. See
		// interp/prefixentriesstay.go.
		if r.prefixEntriesStay(external) {
			r.leaveThePrefixEntries(prefixEnv)
		}
		return nil
	}
	if r.prefixValueRefused(prefixEnv, external) {
		return nil
	}
	if r.prefixGuardRefuses(prefixEnv) {
		return nil
	}
	if pathFromPrefix {
		// **And the search is made with it**, which is the half that was
		// missing: the child was handed the new PATH and this shell went on
		// looking with the old one, so `PATH=/nowhere ls` ran `ls` where
		// every column in the panel reports 127 (#2626). Applied to the
		// shell rather than threaded into the search as a second PATH, so
		// that lookPath goes on having one answer to "which PATH is this" —
		// which is the same reason it reads this Runner's rather than the
		// process's.
		defer r.reachPrefixedPath(prefixPath)()
	}
	// `command -p`, whose default PATH is the lookup's and nothing else's: the
	// values above were expanded with the caller's. See
	// Runner.searchingTheDefaultPath.
	defer r.searchingTheDefaultPath(defaultPath)()
	return r.exec(ctx, argv, env)
}

// walkThePrefixBehindTheCommand is the walk the dialect that writes a
// command's prefix behind its line makes once the redirections are open:
// each entry expanded, held for the entries behind it, and written. route is
// the export attribute each held entry carries — see
// interp/prefixheldexport.go. Reports whether the command is given up.
func (r *Runner) walkThePrefixBehindTheCommand(c *syntax.SimpleCmd, argv []string, route heldExportRoute) bool {
	// ksh93 writes the assignment once the redirections are open and the
	// value has expanded, which is why this stands here and not beside
	// the branch above: `z=1 cmd >/nope/f` writes the command's line,
	// then the complaint, and no assignment line at all — the value is
	// never reached. Measured 2026-09-16 on ksh93u+ 2012-08-01.
	//
	// And an entry at a time: each is written as its value is expanded,
	// so a value that will not expand ends the lines there — measured
	// 2026-10-02, `set -x; a=1 b=${x?boom} true` writes `+ true`, `+
	// a=1` and the complaint, and no `+ b=` (#5546).
	walk := r.beginPrefixWalk(c.Assigns)
	kind := r.prefixCommandOf(argv)
	// The shell the walk expands in, which for a program is the copy its
	// own route expands in — a side effect in a value or a subscript is
	// the child's, and reading it here in this shell made `set -x`
	// change the answer: `i=1; y=$((i++)) /usr/bin/true` left `i` at 2
	// traced and at 1 untraced, where ksh93u+ leaves it at 1 either way.
	// What the walk made comes back to this shell below, so the route
	// reads it and expands nothing twice. See
	// Runner.prefixExpansionShell.
	//
	// Only where that route is the one the command takes: `command true`
	// is the builtin's, which expands its prefix in this shell, and a walk
	// that expanded in a copy there made the trace disagree with it.
	// `command /usr/bin/true` is the program's wherever
	// Runner.commandsProgramTakesTheChildsRoute hands it over.
	programsOwn := r.prefixIsTheProgramsOwn(c, argv, kind)
	ex := r
	if programsOwn {
		if ex = r.prefixExpansionShell(c.Assigns); r.unspecified {
			return true
		}
	}
	// Whether the store this walk reads a subscript for is this shell's,
	// which is what decides whether its warning is owed to it — and
	// whether the walk reads it at all: a program's prefix is read in
	// its child, which the program's own route makes, and a `command`
	// builtin that runs this shell's own word makes none.
	subscripts := subscriptsLeftToTheStore
	switch {
	case !r.subscriptedPrefixReachesAChild(kind):
		// Into a fresh array where the prefix is the command's own. See
		// interp/prefixfresharray.go.
		subscripts = r.subscriptsForThisShellsStore(route)
	case programsOwn:
		subscripts = subscriptsForTheChild
	}
	// Held across the entries, so each value sees the ones in front of
	// it, with the export attribute the route gives each. See
	// expandPrefixTraceValuesHolding and interp/prefixheldexport.go.
	held := heldPrefix{route: route}
	// A prefix scoped to a `function`-form call makes a cell of its own, so a
	// readonly name outside it is no refusal and its line is written like any
	// other. Measured 2026-12-02 on ksh93u+ from a script file and under
	// `-c`: `readonly v=x; function g { :; }; set -x; v=ab g` writes `+ g`
	// then `+ v=ab`, `v=ab w=cd g` writes both behind the call, and `v=$((1+1))
	// g` writes `+ v=2` (#7494). See prefixScopedToAKeywordCall.
	scoped := r.prefixScopedToAKeywordCall(argv)
	if scoped {
		savedFresh, exFresh := r.prefixMakesAFreshCell, ex.prefixMakesAFreshCell
		r.prefixMakesAFreshCell, ex.prefixMakesAFreshCell = true, true
		defer func() { r.prefixMakesAFreshCell, ex.prefixMakesAFreshCell = savedFresh, exFresh }()
	}
	for i := range c.Assigns {
		one := c.Assigns[i : i+1]
		a := one[0]
		if r.attrHas(a.Name, attrReadonly) && !a.Operand && !scoped {
			if r.prefixRefusalApplies(kind) {
				// A frozen name the dialect refuses here ends the
				// lines, and nothing behind it is expanded: the
				// refusal comes next. Measured 2026-10-30 on ksh93u+,
				// `readonly r=1; set -x; x=1 r=2 y=$(echo s >&2)
				// /usr/bin/true` writes `+ /usr/bin/true`, `+ x=1` and
				// the refusal, and never runs the substitution (#6987).
				break
			}
			// A frozen name the dialect does not refuse here is a
			// prefix like any other, and is written: measured
			// 2026-10-02, `readonly r; set -x; a=1 r=2 true` writes
			// `+ true`, `+ a=1` and `+ r=2` on ksh93u+ (#5546).
			ex.recordPrefixTraceValue(a, ex.prefixExpansion(a))
		}
		// An element write's subscript is read in turn by the walk,
		// written as it resolved, and its element held for the entries
		// behind it. See interp/prefixsubscriptinturn.go.
		if !ex.prefixWalkFailed(walk) {
			ex.expandPrefixTraceValuesHolding(one, &held, "", subscripts)
		}
		if ex.prefixWalkFailed(walk) {
			break
		}
		if r.dottedPrefixIsNotTaken(a, kind) {
			// Refused once the walk below reaches it, and never written:
			// `set -x; a.b=1 true` is `+ true` and the refusal. See
			// interp/dottednoparent.go.
			break
		}
		ex.tracePrefixAfterTheCommand(one, kind.kind == prefixBeforeExternal)
	}
	held.release(ex)
	r.takeThePrefixWalkFrom(ex)
	return r.givesUpForAFailedPrefix(walk, r.prefixCommandOf(argv))
}

// prefixValue is what an assignment prefix hands the command it stands in
// front of.
//
// The expansion, and — where the prefix was written `name+=value` — the
// name's current value in front of it. Unanimous: with `v` holding `14`,
// `v+=5 env` shows the child `v=145` in bash 5.3, bash 3.2, ksh93 and zsh,
// and every one of them leaves the shell's own `v` at `14` afterwards. We
// read the append operator on the assignment and then ignored it here, so
// the child was shown the tail alone — `PATH+=:/x cmd` handed the command a
// PATH of `:/x` (#2299).
//
// The name's value and not the environment's: an append reads what the shell
// holds, whether or not the name is exported, which is what the panel shows
// for a name that was never exported at all.
func (r *Runner) prefixValue(a *syntax.Assign) string {
	return r.prefixJoined(a, r.prefixExpansion(a))
}

// prefixExpansion is the prefix's own value, before an append has anything to
// join it to. Split out of prefixValue because a store fires the event the
// operator names, and `.append` is entered with the appended part alone —
// see interp/prefixdiscipline.go.
//
// **The assignment road and not the word road**, which is the noun the whole
// of interp/prefixglob.go turns on: a prefix's right-hand side is an
// assignment's value, so it is not split, not brace-expanded and not matched
// against the filesystem. This was Runner.expandWord joined with spaces, so
// `a=*.txt cmd` handed the child `a.txt b.txt c.txt` in every dialect where
// all five reference shells hand it `*.txt` (#4657).
func (r *Runner) prefixExpansion(a *syntax.Assign) string {
	if value, ok := r.prefixTraceValue(a); ok {
		// Already expanded, to be written by `set -x` before the command
		// runs. Reading it back rather than expanding again is what keeps
		// `x=$(date) cmd` from running the substitution twice under a trace
		// and once without one — and it is *this* function and not
		// prefixValue that holds the check, because a store reaches the
		// expansion through here without the join.
		return value
	}
	return r.prefixAssignValue(a)
}

// prefixJoined puts the name's current value in front of an append's, and is
// the identity for a plain assignment.
//
// Through Runner.appendedValue rather than a `+` written here, which is the
// whole of the fix #4142 needed: `+=` is one spelling over two operations and
// the *name* says which — a plain name joins the characters and a name carrying
// the integer or the float attribute **adds**. Measured on bash 5.3.20,
// `typeset -i x=2; x+=5 printenv x` is `7`, and this concatenation made it
// `25`. The statement form had asked the attribute since #2027's helper
// existed; the prefix form was the second concatenation that did not.
//
// And the left side is what the name was **assigned**, read through
// Runner.appendedOldValue as both statement forms read it, and not what a read
// of it answers — the third copy of "what does this name hold" was this one,
// on getVar. The two part where the letters fold on the read: measured
// 2026-10-15 on zsh 5.9.2, `typeset -u v=ab; v+=cd typeset -p v` lists `v=abcd`
// (as the statement `v+=cd` does) where reading `AB` first stored `ABcd`, and
// `typeset -R5 v=ab; v+=cd /usr/bin/env` shows the child `v=abcd` rather than
// the padded `   abcd`.
//
// A join that lands in a **fresh cell** is folded by the case letter of the
// binding it displaced, because the fresh cell has no letter left to fold it
// with. Measured on bash 5.3.20, `declare -u v=ab; v+=cd` written in front of
// `/usr/bin/env`, `eval` or a function hands every one of them `ABCD` — where
// the plain `v=cd` in the same place is handed `cd`, so it is the join that
// reads through the letter and not the cell. Asked only where the fold
// changes the join, so a letterless name reaches no question (#6698).
func (r *Runner) prefixJoined(a *syntax.Assign, value string) string {
	if !a.Append {
		return value
	}
	if _, globbed := r.prefixGlobFields(a); globbed {
		// **The append is not an append** where the value was read as a
		// pattern and matched. Measured on zsh 5.9.2, 2026-09-26: `setopt
		// globassign; a=x; a+=one.* printenv a` is `one.only` and not
		// `xone.only`, and `a=x; a+=*.txt f` shows the body the three names
		// alone — so a match replaces the name whichever operator was
		// written, exactly as the statement form's does. The joining `+=`
		// below is still reached by every value that was not a pattern:
		// `a=x; a+=plain printenv a` is `xplain` in both states.
		return value
	}
	landsOn, _ := r.prefixEntryName(a.Name, heldExportRoute{})
	if r.assocDeclared(landsOn) && r.sem().ScalarAssignedOverACompoundReplacesTheName == Yes {
		// Over a table, in the dialect where a scalar store replaces one, the
		// join is with nothing — the statement's own answer: measured
		// 2026-10-16 on zsh 5.9.2, `typeset -A h; h=(k v); h+=z` and `h+=z
		// eval "typeset -p h"` are both `typeset h=z`, where reading the
		// table's scalar view joined `vz` (#6902). See the table branch of
		// Runner.assign.
		return value
	}
	old := r.appendedOldValue(a.Name)
	if r.ctl == controlExit {
		// The script is already ending, which here means an earlier reading of
		// this same prefix failed and said so: the value is computed twice on
		// the way to a store — once for what the command is handed and once for
		// what the shell keeps — and the reference writes the sentence once.
		// Measured, `typeset -i x=1; x+=2+ f` is one `arithmetic syntax error`
		// in bash 5.3.20 and was two here the moment the join started
		// evaluating (#4142).
		return old
	}
	joined, ok := r.appendedValue(a.Name, old, value)
	if !ok {
		// The evaluation failed and has already said so, which ends the
		// script — appendedValue's convention. The value handed back is the
		// one the name already had, so nothing half-evaluated is stored on
		// the way out.
		return old
	}
	if name := r.attributedName(landsOn); r.caseFolded(name, joined) != joined &&
		r.prefixEntryIsFresh(name) {
		joined = r.caseFolded(name, joined)
	}
	return joined
}

func (r *Runner) exec(ctx context.Context, argv, env []string) error {
	r.execSerial = r.stmtSerial
	if r.inbox != nil {
		wasTheProgram := r.inbox.isTheProgram()
		r.inbox.reachedATail(r.runningSimple, r.exitTrap != nil, r.inheritedIgnored,
			r.bodyExecsPastAnIgnoreItSet(), r.bodyExecsPastAHandlerItSet())
		r.becameItsProgram(wasTheProgram)
	}
	if r.timedElemDirect {
		r.timedElem.forked = true
	}
	if r.restricted && restrictedPath(argv[0]) {
		// A restricted shell runs what its PATH finds and nothing a script
		// points at. Before the lookup, which is measured and is the whole
		// point of the rule: `/no/such` is this sentence and not `No such
		// file or directory`, so the shell never goes and looks — and a
		// search is exactly what the mode is confining. See
		// Runner.restrictedCommandName.
		//
		// Here rather than at the word's other readers, because this is the
		// one place a word becomes a command to start: a builtin and a
		// function are reached by name and no name of either carries a
		// separator, and `command /bin/sh` and `eval /bin/sh` arrive here
		// exactly as a bare word does. Measured on all three spellings.
		r.status = r.restrictedCommandName(argv[0])
		return nil
	}
	// A command looked for outside the shell needs a command substitution's
	// output as a descriptor, whether or not it is then found. See
	// bodyOutput.
	r.needsBodyOutput()
	// This runner's PATH, not the process's — see lookpath.go for why that
	// distinction is the whole bug and not a detail.
	resolved, spelled, written, lookErr := r.lookPathSpelled(argv[0])
	if lookErr != nil {
		// A word nothing would run may still be somewhere to go — see
		// autoCdInstead, which answers false in every shell that has not
		// asked for it. Before the exec gate rather than after, because a
		// word that turned out to be a `cd` is not an execution: nothing is
		// started, and the directory it moves to went past the file-system
		// gate on the way in.
		if st, took := r.autoCdInstead(ctx, argv); took {
			r.status = st
			return nil
		}
		resolved = argv[0]
	}
	if lookErr == nil {
		// The command hash: a bare name that PATH resolved, remembered at
		// the moment it is about to run. Before the gate rather than after,
		// because every shell in the panel hashes what it resolved whether
		// or not the run then succeeds — and a policy that refuses the exec
		// is this shell's own answer, not a fact about where the command is.
		//
		// A `command -p` search is the exception, and it is one for a reason
		// that is about the hash rather than about the run: what it resolved
		// was never on the caller's PATH. See Runner.rememberingLookups.
		if r.rememberingLookups() {
			// The hit as this dialect spells it, which is what every later
			// report reads back; the run resolves it again on the way in.
			// See Semantics.PathHitSpelled (#6044).
			r.hashCommandRun(argv[0], spelled, written)
		}
	}
	action := r.act(Action{Kind: ActionExec, Path: resolved, Args: argv})
	if !r.allowed(ctx, action) {
		return nil
	}
	if lookErr != nil {
		if handled := r.commandNotFoundHandled(ctx, argv, lookErr); handled {
			return nil
		}
		// The tail a real shell would have exec'd: it looked the name up in
		// the process it was about to replace, so the failure is the end of
		// that process and not something it goes on from. See
		// Runner.TailReached.
		if r.replacesItselfHere() {
			r.tailReached = true
		}
		r.emit(ctx, Event{Kind: EventError, Action: action, Err: lookErr})
		// 127 for a name that resolved to nothing and 126 for a file that is
		// there and will not start. Both unanimous, and collapsing them into
		// one number was the other half of this bug: `./noexec` reported
		// "command not found" where every shell says "Permission denied".
		r.status = r.cannotRun(lookErr, naming{
			bare:     r.diag().NotFound,
			fallback: "%[1]s: not found",
		})
		return nil
	}

	r.emit(ctx, Event{Kind: EventCommandStart, Action: action})
	// A program started lets go of what ksh93 held of the files it was
	// reading. See countedreadnul.go.
	r.dropReadBuffers()

	// The last thing this shell runs, in the dialects that become it rather
	// than fork it. Nothing after a successful replacement is this shell.
	// See tailexec.go.
	run := r.runSpelling(argv[0], resolved, spelled, written)
	if r.replacesItselfHere() {
		// Reached even where it is forked after all, as a file the kernel
		// will not start is: a real shell runs that in its own place too.
		// See Runner.TailReached.
		r.tailReached = true
		if r.becomeTheProgram(ctx, resolved, run, argv, env) {
			return nil
		}
	}

	// A command names itself from argv[0], and what it should find there is
	// the word that was typed rather than the path PATH resolved to. os/exec
	// sets both from the one argument, so the two have to be pulled apart
	// again: `basename --bad` complains as `basename` in every shell in the
	// panel and complained as `/usr/bin/basename` here.
	//
	// Unless the script asked for another name, which one dialect lets it do
	// by exporting one — see interp/argv0env.go. The environment is taken
	// back here rather than at cmd.Env below because the name is *spent*
	// there: what named the child must not also reach it, and the doors
	// below that fall back to running the file another way are handed the
	// same environment this one is.
	name, env, byEnv := r.namedByTheEnvironment(argv[0], env)
	env = r.underscoreForAProgram(resolved, env, nil)
	cmd := exec.CommandContext(ctx, resolved, argv[1:]...)
	cmd.Args[0] = r.programName(name, byEnv)
	// Started by the spelling and not by the path that was looked up, set
	// after the construction so os/exec never searches its own PATH for a
	// bare one; the child starts in cmd.Dir, below, so a relative spelling
	// names the same file. The absolute path stays in action.Path for every
	// door below that has to read the file. See Runner.runSpelling.
	cmd.Path = run
	ownGroup := (r.bg != nil && r.monitor) ||
		(r.bg == nil && r.monitor && r.Terminal && r.WaitForCommand != nil)
	if ownGroup {
		// A process group of its own, which is what makes signaling and
		// terminal ownership answerable at all — for a foreground command as
		// much as a background one, once there is something able to notice it
		// stopped.
		//
		// A background job gets one **only while the monitor is on**, which is
		// what every shell in the panel does and what this did not (#1738).
		// Measured 2026-09-11 with the monitor off — the default on any route
		// that is not a prompt — by having the job ask the kernel for its own
		// group: bash 5.3.15, dash, ksh93 and zsh 5.9.2 all answer the
		// *shell's* group, and this answered a group of its own. A job in a
		// group of its own is a job the shell can signal as a group, hand the
		// terminal to and stop; promising that with the monitor off promises
		// something the option says is not happening.
		//
		// A **foreground** command needs the monitor *and* a terminal, which
		// is one condition more than the job above and is measured rather than
		// symmetrical. A group only serves a foreground command by being the
		// terminal's foreground group; with no terminal there is nothing to
		// hand it to, and the group is then a standing the command should not
		// be in — a signal aimed at the shell's group reaches the shell and
		// not the command it is waiting on, so a child of a script survives a
		// stop that would have ended it anywhere else (#4250). A background
		// job's group is bookkeeping the shell can do either way, and the
		// panel lets it.
		//
		// Measured 2026-09-23, `ps -o pid,pgid` in the shell and in a child,
		// with the shell's own group as the reference:
		//
		//	                        no terminal   terminal, set -m   a prompt
		//	bash 5.3.20             the shell's   its own            its own
		//	ksh93u+                 the shell's   the shell's        its own
		//	zsh 5.9.2               the shell's   the shell's        its own
		//
		// with `set -m` making no difference to the first column in any of
		// them — bash grants the option there and puts `m` in `$-`, and still
		// leaves the child in its own group. The middle column is a
		// disagreement this shell answers bash's way in every dialect, which
		// is a deliberate divergence for ksh and zsh rather than an oversight:
		// it needs a shell that is not interactive, holds a terminal, and has
		// asked for job control in so many words. docs/spec/semantics.md
		// records it.
		setProcessGroup(cmd)
	}
	if pgid, ok := r.anchoredGroup(); ok {
		// Inside a process substitution's body that has a process group of
		// its own, a command **joins that group** — which is what a real
		// shell's fork would have done without anybody deciding, and is what
		// makes the teardown the script writes reach the daemon it started.
		//
		// After the block above rather than instead of it: the two disagree
		// only about which group, and this is the narrower answer. A group of
		// its own would leave the body's children outside the group the body
		// handed the script, so `kill -- -$pgid` would reach the placeholder
		// and nothing else. See procanchor.go.
		setProcessGroupIn(cmd, pgid)
		// And then the group is the substitution's rather than this
		// process's, so a signal aimed at the job must be aimed at the
		// process: the group holds the anchor and every other command the
		// body started.
		ownGroup = false
	}
	// Where this shell is *called now*, not the name it remembers. A child
	// inherits a working directory the kernel resolves at the moment it
	// starts, so a shell whose directory has been renamed since it moved
	// there hands over a path that is no longer anybody's. Every real shell
	// in the panel carries on regardless, because the kernel holds their
	// directory for them; this one holds it itself. See
	// interp/helddirectory.go, and note that the answer is r.Dir unchanged
	// in every case where nothing has moved.
	cmd.Dir = r.dirNow()
	cmd.Env = env
	// The fields rather than the resolved streams, so that a nil one reaches
	// os/exec as nil and the child is given /dev/null. That is the same
	// emptiness the shell's own reads and writes get, spelled the way a
	// process spells it — and cheaper, since a non-file reader or writer
	// makes os/exec build a pipe and copy through it.
	//
	// A stream the script *closed* is the one thing that must not arrive as
	// that emptiness, and childIn and childOut are where the difference is
	// kept: an empty descriptor reads end-of-file and a closed one fails.
	cmd.Stdin = r.childStdin()
	cmd.Stdout = childOut(r.Stdout)
	cmd.Stderr = childOut(r.Stderr)
	// The descriptors past the three named streams, rebuilt into the child's
	// own table — see childFiles for why that has to be done by hand and why
	// the numbering is preserved rather than packed.
	cmd.ExtraFiles = r.childFiles()

	// A child starting, in a subshell that runs in the shell's own process.
	// See subshellchild.go.
	r.aChildStarts(false)
	// A body with an EXIT trap it runs on a death ends the job itself if one
	// comes while it waits, here or in a copy it waits for. See
	// exittrapinabody.go.
	defer r.waitingWithItsTrap()()
	if r.bg != nil {
		// And what a copy's program writes once its wait is given up for
		// the body's death is nobody's. See outputsDetachedOnADeath.
		if r.inbox == nil {
			defer r.outputsDetachedOnADeath(cmd)()
		}
		// Started rather than run, so the pid can be recorded before it is
		// waited for — `$!` has to be answerable immediately. Through
		// startMasked, because a child inherits the file-creation mask at the
		// fork and this shell's is not the process's. See umaskscope.go.
		if err := r.startMasked(cmd); err != nil {
			// A file the kernel will not start may still be a shell script,
			// which is this shell's to run — see noexecscript.go. Asked at
			// every door a start can fail at, because a door that did not ask
			// would be the same bug in a different room.
			if st, ran := r.imageAsScript(ctx, action, resolved, run, argv, env, err); ran {
				r.status = st
				return nil
			}
			// And a file the kernel would not start because its `#!` names
			// something it cannot resolve, which this shell may still be
			// able to — the second question asked at every one of these
			// doors, for the same reason as the first.
			if ran, runErr := r.startViaNamedInterpreter(ctx, resolved, argv, env, err); ran {
				return runErr
			}
			r.status = r.reportStartFailure(ctx, action, argv, resolved, err)
			return nil
		}
		// The pid is final now, so anything waiting to read `$!` may proceed
		// while this goroutine blocks on the process. Once, and settlePID says
		// why: a job that starts a second external command reaches this again,
		// by which time the shell has already read the field.
		r.bg.settleStartedPID(cmd.Process.Pid, ownGroup)
		r.tookJobProcess(cmd.Process.Pid, ownGroup)
		r.programOfAJobStarted(cmd.Process.Pid)
		// The signal that ended this program, apart from one an earlier
		// command left: the notice below is about this one alone.
		priorSig := r.diedOfSig
		r.diedOfSig = 0
		r.status = r.waitForBackgroundProcess(cmd)
		if r.diedOfSig == 0 {
			r.diedOfSig = priorSig
		} else {
			// A pipeline element's end, which the job's listing writes. See
			// killedpipeline.go (#7618).
			r.noteAJobsProgramDeath(r.diedOfSig, cmd.Process.Pid)
			r.reportAProgramTheJobRan(r.diedOfSig, cmd.Process.Pid)
		}
		r.releasedJobProcess(cmd.Process.Pid)
		r.emit(ctx, Event{Kind: EventCommandEnd, Action: action, Status: r.status})
		return nil
	}

	// From here the shell starts a process and waits for it, which is where a
	// coprocess that ended is noticed — registered after the background
	// branch above, which returns before reaching this and whose wait is on a
	// goroutine that owns no coprocess. See Runner.retireCoproc.
	defer r.retireCoproc()

	if r.WaitForCommand != nil {
		return r.runWatched(ctx, cmd, argv, action, ownGroup)
	}

	held := r.holdingInterrupts()
	err := r.startAndWait(cmd, ownGroup)
	if held {
		// An interrupt that arrived while this program ran is settled now.
		// See foregroundinterrupt.go.
		sig, killed := killedBy(err)
		r.foregroundProgramEnded(killed && sig == syscall.SIGINT)
	}
	r.addChildTime(cmd.ProcessState)
	var ee *exec.ExitError
	switch {
	case err == nil:
		r.status = 0
	case errors.As(err, &ee):
		r.status = r.exitStatus(err)
		if sig, killed := killedBy(err); killed {
			r.diedOfSig = sig
			r.countUnsettled(true, false)
			r.reportKilled(sig, cmd.Process.Pid)
		}
	default:
		if st, ran := r.imageAsScript(ctx, action, resolved, run, argv, env, err); ran {
			r.status = st
			return nil
		}
		if ran, runErr := r.startViaNamedInterpreter(ctx, resolved, argv, env, err); ran {
			return runErr
		}
		r.status = r.reportStartFailure(ctx, action, argv, resolved, err)
		return nil
	}
	r.emit(ctx, Event{Kind: EventCommandEnd, Action: action, Status: r.status})
	return nil
}

// waitForBackgroundProcess waits for a background job's process, and — where
// the shell is in a position to notice — sees it *stop* rather than only end.
//
// os/exec's own Wait is an ordinary waitpid, so a job stopped by SIGSTOP or
// SIGTSTP never comes back from it: the process is still there, it is simply
// never going to finish. That is the whole of #2227. A `wait` for such a job
// blocked for as long as something outside the shell took to resume or kill
// it, and a `jobs` listing went on calling it `Running` for the same reason —
// nothing in this shell had been told otherwise.
//
// The caller's wait — the driver's, with WUNTRACED — is the one that can be
// told, which is why this reaches for r.WaitForCommand exactly as runWatched
// does for a foreground command. A stop is recorded on the job and the wait
// resumed: the job has not ended, and what the shell *does* about a job it
// now knows is stopped belongs to `wait` and to the listing rather than here.
//
// Only while the monitor is on, which is the same condition the job's own
// process group is given under, a few lines above. With it off a `&` job runs
// in the shell's own group, stopping it is not a job-control act at all, and
// no shell in the panel gives up a `wait` for one: measured 2026-09-12 with
// `sleep 97 & kill -STOP $!; wait`, bash 5.3.15, that bash as `sh`, bash
// 3.2.57, ksh93u+ and zsh 5.9.2 all sit there. So with it off this stays the
// plain os/exec wait it has always been, and nothing moves.
func (r *Runner) waitForBackgroundProcess(cmd *exec.Cmd) int {
	// The job's one program has been reaped once this returns, however it
	// was waited for. See Runner.programOfAJobReaped.
	defer r.holdTheReapedWindowOpen()
	defer r.programOfAJobReaped()
	// Run first of the three: the window between the kernel's reaping and
	// the signal above (#5651).
	defer r.holdTheUnsaidWindowOpen()
	// And the window before any of them, where the program has exited and
	// nothing has reaped it (#5854).
	r.holdTheUnreapedWindowOpen()
	if !r.monitor || r.WaitForCommand == nil || r.bg == nil {
		if r.inbox != nil || r.bodyDeath != nil {
			// A body that can be killed while it waits, and then stops
			// waiting and leaves the program running. See bodyinbox.go.
			// And a copy the body waits for, which gives its wait up for
			// the body's death: see exittrapinabody.go.
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				return r.backgroundExitStatus(err)
			case <-r.bodysDying():
				return 128 + int(r.giveUpForTheBodysDeath())
			}
		}
		return r.backgroundExitStatus(cmd.Wait())
	}
	pid := cmd.Process.Pid
	for {
		w, err := r.WaitForCommand(pid)
		if err != nil {
			// Nothing to be learned from the front end's wait, so fall back
			// to os/exec's: it is the one that still holds the child.
			return r.backgroundExitStatus(cmd.Wait())
		}
		if w.Stopped {
			r.bg.noteStopped(w.Signal)
			// Waited for again rather than answered. A stopped job has not
			// ended, and the next thing this wait returns is whatever
			// happens to it after something resumes it.
			continue
		}
		// The command has ended, so os/exec's bookkeeping is closed out the
		// way runWatched closes it — the child is already reaped by the wait
		// above, and this joins the goroutines copying its streams.
		_ = cmd.Wait()
		if cmd.ProcessState != nil {
			r.addChildTime(cmd.ProcessState)
		} else if r.elemCPU != nil {
			r.elemCPU.add(w.User, w.System)
		}
		// What ended it, where a signal did — recorded and not announced.
		// A background job's death is the *job notice*'s to report and not
		// a sentence's, which is the difference between this and runWatched:
		// the signal is carried out to Job.EndSig so the notice can name it,
		// and nothing is written here. Without it a killed job reached that
		// notice with a status of 128 plus the number and no way to tell it
		// from an `exit 143`, and was reported `done` (#4508).
		r.diedOfSig = endingSignal(w)
		status, _ := r.waitResult(w)
		return status
	}
}

// backgroundExitStatus is the status from os/exec's own wait, with the signal
// that ended the process kept beside it.
//
// The fallback route above, and it has to record what the watched route
// records or a job would be named for the signal that killed it only while
// the front end's wait is in the picture.
func (r *Runner) backgroundExitStatus(err error) int {
	if sig, killed := killedBy(err); killed {
		r.diedOfSig = sig
	}
	return r.exitStatus(err)
}

// runWatched runs a foreground command through the caller's own wait, which is
// the only kind that can report a command that *stopped*.
//
// Started rather than run: the wait is the caller's, so this must not also be
// waiting — two waits on one child is a race over who reaps it, and the loser
// gets an error instead of a status.
func (r *Runner) runWatched(ctx context.Context, cmd *exec.Cmd, argv []string, action Action, ownGroup bool) error {
	// A program the shell waits for is a job of the shell's while it runs,
	// and so reads the table the way `jobs` does: see
	// Runner.forgetANumberNobodyHolds.
	defer r.forgetANumberNobodyHolds()
	// An interrupt that arrives while this program runs is held for it, in
	// the dialect that holds one — counted before the start, because a
	// program can send one the moment it is running (#5536). See
	// foregroundinterrupt.go.
	held := r.holdingInterrupts()
	settleHeld := func(diedOfInterrupt bool) {
		if held {
			held = false
			r.foregroundProgramEnded(diedOfInterrupt)
		}
	}
	defer settleHeld(false)
	detach := r.outputsDetachedOnADeath(cmd)
	if err := r.startMasked(cmd); err != nil {
		// action.Path, the file, and not cmd.Path, which is the spelling it
		// was started by and may be relative to cmd.Dir rather than to this
		// process. See Runner.runSpelling.
		if st, ran := r.imageAsScript(ctx, action, action.Path, cmd.Path, argv, cmd.Env, err); ran {
			r.status = st
			return nil
		}
		if ran, runErr := r.startViaNamedInterpreter(ctx, action.Path, argv, cmd.Env, err); ran {
			return runErr
		}
		r.status = r.reportStartFailure(ctx, action, argv, action.Path, err)
		return nil
	}
	pid := cmd.Process.Pid
	r.tookJobProcess(pid, ownGroup)
	defer r.releasedJobProcess(pid)
	// The command's own group is the terminal's foreground group while it
	// runs, so ^C and ^Z reach it rather than this shell. Taken back
	// afterwards however it ended — a shell that left the terminal with a
	// stopped job would have no way to read the next line.
	//
	// Only where the command **leads** a group, which is what ownGroup says.
	// Handing the terminal to a process that is not a group leader is asking
	// the kernel for a group that does not exist; and where the command is in
	// this shell's group there is nothing to hand over, because the shell's
	// group is already the foreground one.
	if ownGroup && r.Foreground != nil {
		if err := r.Foreground(pid); err != nil {
			// Not fatal: a shell with no controlling terminal — a script, a
			// pipeline — has no foreground group to set, and the command
			// still runs.
			r.Foreground = nil
		} else {
			defer func() { _ = r.Foreground(0) }()
		}
	}
	var w Wait
	for {
		var err error
		w, err = r.awaitForegroundCommand(pid)
		if errors.Is(err, errAbandonedForADeath) || errors.Is(err, errAbandonedForACopysSignal) ||
			errors.Is(err, errAbandonedForTheBodysDeath) {
			// Given up for a fatal signal from outside, or one a copy aimed
			// at the body this runs in, or the death of the background body
			// this copy is in, with the program still running: nothing is
			// reported and nothing set, and the shell takes the death at its
			// next command, showing its EXIT trap the status this command
			// began with. What the program writes from here is nobody's. See
			// outsidedeath.go, waitinabody.go and exittrapinabody.go.
			detach()
			return nil
		}
		if err != nil {
			r.emit(ctx, Event{Kind: EventError, Action: action, Err: err})
			r.diagf("%s: %v\n", argv[0], err)
			r.status = 126
			return nil
		}
		if !stoppedWait(w) || r.monitor {
			break
		}
		// Stopped, and this shell is not watching jobs — so it waits the
		// command out rather than answering with it. Unanimous: measured
		// 2026-09-12 with a script whose background job stops its own
		// foreground command and lets it go again half a second later, bash
		// 5.3.15, bash 3.2.57, ksh93u+ and zsh 5.9.2 all report the
		// command's own 0 when it finally ends, for SIGSTOP and SIGTSTP
		// alike. With `set -m` bash 5.3 answers with the stop instead, which
		// is the branch below and what an interactive shell always reaches:
		// a shell with a terminal runs the monitor.
		//
		// There is nobody to tell either — a job the script cannot see is a
		// job it cannot resume — so waiting again is also the only ending
		// that does not strand the process.
	}
	if !stoppedWait(w) {
		// The command has ended, so os/exec's own bookkeeping can be closed
		// out: it copies to and from a stream that is not a file on
		// goroutines of its own, and nothing joins them but Wait. The error
		// is discarded because the child is already reaped — that *is* the
		// arrangement — and the reaping is not what this call is for.
		_ = cmd.Wait()
		if cmd.ProcessState != nil {
			r.addChildTime(cmd.ProcessState)
		} else if r.elemCPU != nil {
			// The caller's wait reaped the child, so os/exec never saw its
			// end — but the wait that reaped it read its usage, and Wait
			// carries the figures here.
			r.elemCPU.add(w.User, w.System)
		}
	}
	settleHeld(w.Killed && w.Signal == syscall.SIGINT)
	status, stopped := r.waitResult(w)
	if !stopped {
		// Reaped, so a child of this shell has ended — a stop is not one,
		// the process being still there. See Runner.childReaped.
		r.childWaitedFor()
		// And a finished background job is learned of here. See
		// Runner.noticeFinishedJobs.
		r.noticeFinishedJobs()
		// And in one column, under the monitor, a job a signal ended is
		// announced and let go of here. See
		// Semantics.ForegroundReapAnnouncesASignalDeath.
		r.announceSignalDeathsAtAForegroundReap()
		// And a job a signal has already ended is one this reap saw. See
		// Semantics.WaitIsQuietForADeathAForegroundReapSaw.
		r.markSignalDeathsSeenByAForegroundReap(reapOfAProgram)
	}
	r.status = status
	r.countUnsettled(w.Killed, stopped)
	if w.Killed {
		r.diedOfSig = w.Signal
		// Told the signal directly rather than through an error: this path
		// exists because only the caller's own wait can see a command that
		// *stopped*, and it reports what ended one just the same.
		r.reportKilled(w.Signal, pid)
	}
	if stopped {
		// Still there, so it becomes a job rather than a result. The prompt
		// comes back and the command is waiting to be told to go on.
		r.addStoppedJob(pid, argv, w.Signal)
		// And the loops it was inside end, or a ^Z would leave the shell
		// going round again with the command it was waiting for suspended —
		// which is a loop that runs *faster* for having been suspended, and
		// cannot be stopped at all.
		r.breakLoopsForAStop()
	}
	if w.Killed && w.Signal == syscall.SIGINT && r.Interactive {
		// The interrupt went to the command rather than to this shell — the
		// terminal was its process group's — so there was no signal here to
		// hear, and what it did is the only evidence. Same ending either way:
		// the line is given up.
		r.abandonForInterrupt()
	}
	r.emit(ctx, Event{Kind: EventCommandEnd, Action: action, Status: r.status})
	return nil
}

// environ is the environment a command receives: r.Env, minus what `unset`
// took away, plus exported names and carried functions. Never os.Environ —
// the process environment is shared by every Runner in the program, and a
// script's view of it must be whatever its embedder handed in, which for a
// shell binary is driver seeding Env at construction. Nil Env is therefore
// genuinely empty: nothing reaches a command but what the shell exported.
func (r *Runner) environ() []string {
	base := r.Env
	// Room for what came in and for every name exported since, which is
	// nearly the whole of what goes out. Not every parameter the shell
	// holds: a real zsh config has 815 against 93 entries, and a slice
	// sized for all of them was 14 KB allocated and zeroed for every
	// command started, most of the garbage a spawn left behind (#6363).
	out := make([]string, 0, len(base)+r.attrLen(attrExportOn))
	// What a `private -x` name puts there while its declaring call is on the
	// stack. The entry belongs to the declaring frame and supersedes both an
	// inherited one and an outer binding of the same spelling, so the two
	// passes below step over these names and the entry is written once at
	// the end. See Runner.privateExportedEnvironment (#5091).
	//
	// **The two skips cannot be observed to matter, and what makes them
	// inert is worth knowing**: `os/exec` deduplicates the list it is handed
	// and keeps the **last** occurrence of each key, so an entry appended
	// behind a duplicate wins anyway. Mutants removing either skip survive
	// the whole of interp and dialect and leave `grep -c` at one. They stay
	// because the note a few lines down says the opposite — that a child
	// sees the *first* of two, which is true of the syscall and not of what
	// this program hands it — and a list with no duplicates in it is right
	// under either belief.
	private := r.privateExportedEnvironment()
	// The bound option records this loop wrote, so the pass at the end does
	// not write one of them a second time — see exportedOptionLists.
	var writtenLists map[string]bool
	// The inherited names this loop found exported and assigned since,
	// which the walk over the shell's own names writes instead.
	var inheritedOwn []string
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			// Nothing to key on, so nothing can supersede or hide it; it is
			// passed along as written rather than dropped.
			out = append(out, kv)
			continue
		}
		if _, held := private[k]; held {
			continue
		}
		if r.envNotAdopted[k] {
			// The shell never took this entry over, so it goes to a child
			// **as written** — before the removal and export questions
			// below, because neither of them is about it: the parameter of
			// that name is a separate thing the shell maintains itself.
			//
			// Measured 2026-09-27 on zsh 5.9.2, a script run `-f` under
			// `env -i PATH=/usr/bin:/bin IFS=ZZ UID=QQ` with
			// `/usr/bin/env` as the child:
			//
			//	as inherited             IFS=ZZ  UID=QQ
			//	after IFS=x              IFS=ZZ  UID=QQ
			//	after unset IFS          IFS=ZZ  UID=QQ
			//	after export IFS         IFS=<the shell's own>
			//	after export UID         UID=501
			//
			// So an assignment does not reach it and neither does `unset`;
			// only an explicit `export` makes the shell's own value
			// supersede it, which is the one case that falls through here
			// to be written by the pass over Runner.Vars below.
			if on, spoken := r.exportedLookup(k); !spoken || !on {
				out = append(out, kv)
			}
			continue
		}
		if r.attrHas(k, attrRemoved) {
			// A name the shell unset does not reach a command either: the
			// child would otherwise see what the parent cannot.
			continue
		}
		if !r.isExported(k) {
			// The attribute came off after the name was inherited. The shell
			// goes on reading it — see inheritedEnv — and a child no longer
			// sees it at all.
			continue
		}
		if _, own := r.varsLookup(k); own {
			// Assigned since it was inherited, and the assignment supersedes
			// what came in rather than joining it below. Recorded, because
			// it is the whole of what the walk below needs to know about a
			// name nothing has spoken the export of: see inheritedOwn.
			inheritedOwn = append(inheritedOwn, k)
			//
			//
			// **Which of two entries for one name a child sees depends on
			// who hands them over, and this line used to say the wrong one.**
			// It said the first of the two survives, "and execve leaves it
			// that way". Measured 2026-09-28, the same two entries by both
			// routes:
			//
			//	syscall.Exec directly 	the child's `env` lists **both**
			//	os/exec, which is this 	the child's `env` lists `v=last`
			//
			// The raw syscall passes the list through and a reader of it —
			// `getenv` — answers the first; `os/exec` deduplicates before
			// the call and keeps the **last**. This shell goes through
			// os/exec, so a duplicate here would have handed a child the
			// *newer* value, not the stale one the sentence warned about.
			//
			// The line below is right either way and is why the question
			// stays academic: writing one entry per name is correct under
			// both readings, and it is the only thing anything here depends
			// on. The sentence is corrected rather than deleted because a
			// wrong one about a thing nothing depends on is exactly how a
			// false justification survives — see #5078.
			continue
		}
		if live, bound := r.producedOptionList(k); bound {
			// An option record is produced, so what a child must be handed
			// is this shell's options *now* and not the string this shell was
			// launched with. Nothing else in Vars can supersede it — it is
			// readonly and never stored — so this entry is the only place the
			// stale value could reach a command, and it is where it did:
			// a shell handed `xtrace` that then ran `set +x` would still have
			// been turning tracing on in everything it started. Measured, the
			// shell that has this variable hands the recomputed value down.
			//
			// Asked of every bound namespace rather than of the core's alone,
			// which is what stops a dialect's second one (`$BASHOPTS`) being
			// the copy that keeps its startup string.
			out = append(out, k+"="+live)
			if writtenLists == nil {
				writtenLists = map[string]bool{}
			}
			writtenLists[k] = true
			continue
		}
		// A name **inherited** and never assigned since reaches a child as
		// the text that came in, `.get` discipline or no `.get` discipline —
		// which is not what a read of it in the shell answers. Measured on
		// ksh93u+ 2012-08-01, 2026-09-16, with `G=raw` in the environment:
		//
		//	function G.get { .sh.value=HOOKED; }; print "$G"     HOOKED
		//	the same, then `env`                                 G=raw
		//	the same, then `export G; env`                       G=raw
		//	the same, then `G=new; env`                          G=HOOKED
		//
		// So the hook is asked for a name the shell holds and not for one it
		// is merely passing along, and the row that assigns first says why:
		// the assignment moves the name into this shell's own table, which is
		// the loop below and where the hook is asked. This loop used to ask
		// it too, and passed it the *name* rather than the value — the first
		// half of a cut it had already made — so a script with any hook
		// anywhere in it handed every command it ran a `PATH=PATH`.
		out = append(out, kv)
	}
	// The functions this shell was told to carry, written as source because
	// there is nothing but a string to carry them in.
	out = append(out, r.functionEnviron()...)
	for c := range r.slotRange(slotScalar) {
		k, v, at := c.name, c.scalar, c.attrs
		// Only exported names reach a command's environment; the rest are
		// the shell's own.
		//
		// Read off the cell rather than asked by name through isExported,
		// which comes to the same answer at a cost this walk paid on every
		// name. A name whose export something has spoken carries the answer
		// in its own attributes. For any other name the answer is whether
		// the shell inherited it, and asking that scanned the whole
		// environment once per name: on a real zsh config, 561 names
		// against 92 entries, about 40 µs of the 50 every command started
		// spent building its environment (#6363). The loop above has already
		// asked it of every inherited name that is still exported and has a
		// value of its own, and those are exactly the unspoken names that
		// reach this point exported.
		if at&attrExportSpoken != 0 {
			if at&attrExportOn == 0 {
				continue
			}
		} else if !slices.Contains(inheritedOwn, k) {
			continue
		}
		if _, held := private[k]; held {
			continue
		}
		if held, holding := r.envCopyHeld[k]; holding {
			// A store that left the copy a child is handed behind, so it is
			// the copy and not the value that goes — or nothing, where there
			// was no copy to leave. See Runner.getoptsFillOwnParameter (#6475).
			if held.present {
				out = append(out, k+"="+held.value)
			}
			continue
		}
		if entry, ok := r.exportedScalarEntry(k, v); ok {
			out = append(out, entry)
		}
	}
	// A **table** keeps no scalar view, so the loop above never sees one and
	// the dialect that hands a child its first value would hand it nothing.
	// Sorted, for the reason zeroValuedTypeExports is: a child's environment
	// must not depend on a map walk.
	out = append(out, r.exportedTables()...)
	// And a **reference** carrying the export letter, which no walk above can
	// reach either: a reference keeps no scalar view, so it is in neither
	// Vars nor AssocArrays. See exportedNamerefs.
	out = append(out, r.exportedNamerefs()...)
	for k, v := range r.hiddenExports {
		out = append(out, k+"="+v)
	}
	out = append(out, r.zeroValuedTypeExports()...)
	// And a bound option record the *script* exported, which no walk above
	// can reach: it is produced and readonly, so it is in neither Vars nor —
	// unless it was inherited — Env. See exportedOptionLists.
	out = append(out, r.exportedOptionLists(writtenLists)...)
	// And a produced parameter the script exported, which no walk above can
	// reach either: it is answered by a function rather than stored, so it is
	// in Vars only if something assigned to it and in Env only if it was
	// inherited. Measured 2026-09-22 against bash 5.3.20 — `export SECONDS`,
	// `export RANDOM` and `export BASH_ARGV0=this-bash` each put the name in
	// a child's environment with the value the shell reads for it, and this
	// shell put none of the three there.
	out = append(out, r.exportedProducedParameters(writtenLists)...)
	// And the `private -x` names the seal took out of the tables above, which
	// no walk over them can reach for exactly that reason. See
	// Runner.privateExportedEnvironment.
	for k, v := range private {
		out = append(out, k+"="+v)
	}
	return endEachEntryAtItsFirstNUL(out)
}

// exportedScalarEntry is the `name=value` an exported name holding v puts in a
// child's environment, and whether it puts one there at all. It is environ's
// answer for one name, kept apart so that a store which must remember what a
// child *was* being handed (Runner.getoptsFillOwnParameter) asks the same
// question environ does rather than a second copy of it.
func (r *Runner) exportedScalarEntry(k, v string) (string, bool) {
	if r.sem().NameBeyondASCIIStaysOutOfTheEnvironment == Yes && !isASCII(k) {
		// Exported in the shell and left out of a child's environment,
		// in the dialect that does. See
		// Semantics.NameBeyondASCIIStaysOutOfTheEnvironment.
		return "", false
	}
	if entry, compound := r.exportedCompound(k); compound {
		// A name holding an array or a table has no environment
		// representation, and the columns part over whether it reaches a
		// child at all — see
		// Semantics.ExportedCompoundReachesAChildAsItsFirstValue. The
		// scalar view this store keeps in step is *not* the answer: it
		// handed a child the first element in every dialect, and an
		// empty entry for an empty array, which is nobody's.
		if entry != "" {
			return k + "=" + entry, true
		}
		return "", false
	}
	if r.attrHas(k, attrDeclaredEmpty) {
		// Declared rather than assigned, so the name has no value of
		// its own and an exported name with no value reaches no child
		// in any shell measured — including the one whose declaration
		// makes the shell itself read it as empty.
		return "", false
	}
	// A child is told the case-folded value, not the text the assignment
	// carried: measured, `typeset -l v=AB; export v` puts `v=ab` in the
	// environment in every shell with the letter.
	//
	// The environment is **not** a read like any other, though, and the
	// width attribute is where the two part: measured 2026-09-12 on zsh
	// 5.9.2, `typeset -L 5 b=xy; export b` puts `b=xy` in the
	// environment — the raw text, five characters short of what `$b`
	// answers in the shell itself — while `typeset -u a=ab` in the same
	// run puts `a=AB` there. So the padding is a presentation of the
	// parameter and the fold is a property of the value, which is why
	// this calls the case one by name rather than the pair.
	//
	// And a `.get` discipline is asked, because the environment is a
	// *read* of the name and this is the one reader that was built from
	// the tables instead. Measured on ksh93u+ 2012-08-01, 2026-09-16:
	// `g=raw; function g.get { .sh.value=A; }; export g; env` hands the
	// child `g=A`, not the `raw` the store holds. See
	// interp/discipline.go.
	return k + "=" + r.exportedThroughDiscipline(k, r.readCaseFolded(k, v)), true
}

// endEachEntryAtItsFirstNUL cuts every entry where a NUL byte falls, because
// an environment entry is a **C string** and the kernel reads it as one.
//
// Not tidiness and not defensive: `$IFS` holds a NUL in two of the shells in
// the panel — measured 2026-09-27, `print -rn -- "$IFS" | od -c` is
// ` \t \n \0` in zsh 5.9.2 and here — so a shell started under `env IFS=x`
// that then ran `export IFS` handed a child four bytes it cannot pass on.
// Go refuses the whole `execve` for it, so **every command failed to start**
// with `exec: environment variable contains NUL` where the reference ran them
// with `IFS= \t\n` in the environment: the C string ends at the NUL and the
// rest of the value never left the shell.
//
// Done once over the finished list rather than at the dozen appends above,
// which is the only place it can be done without a site forgetting it — and
// the scan is over entries that are nearly all NUL-free, so it allocates
// nothing for them.
func endEachEntryAtItsFirstNUL(env []string) []string {
	for i, kv := range env {
		if cut := strings.IndexByte(kv, 0); cut >= 0 {
			env[i] = kv[:cut]
		}
	}
	return env
}

// producedScalar answers with the live value of a produced scalar parameter,
// and whether the name is one. Read where a child's environment is built, the
// way producedOptionList is and for the same reason.
//
// A name the shell's own table has taken over is not one: an assignment moves
// a produced name into Vars in the dialects where assigning to one is kept,
// and the walk over that map is where such a name belongs.
func (r *Runner) producedScalar(name string) (string, bool) {
	produce, ok := r.producersLookup(name)
	if !ok {
		return "", false
	}
	if _, own := r.varsLookup(name); own {
		return "", false
	}
	if !r.dynamicParameterIsThere(name) {
		// Not there at all, so there is nothing to hand down — the same
		// answer an unset name gets everywhere else.
		return "", false
	}
	return produce(r), true
}

// inheritedEntry reports whether a name came in on this shell's environment,
// which is where environ's first walk would have written it.
func (r *Runner) inheritedEntry(name string) bool {
	for _, kv := range r.Env {
		if k, _, ok := strings.Cut(kv, "="); ok && k == name {
			return true
		}
	}
	return false
}

// exportedProducedParameters is the environment entries the exported produced
// scalars earn, for the names that reached neither of environ's two walks.
func (r *Runner) exportedProducedParameters(done map[string]bool) []string {
	var out []string
	for name := range r.producersRange() {
		if done[name] || r.attrHas(name, attrRemoved) || !r.isExported(name) {
			continue
		}
		if r.inheritedEntry(name) {
			// The walk over the inherited environment already wrote it, as
			// the text that came in. Producing a second entry here would hand
			// a child the same name twice — and would *ask the producer*,
			// which is not a read this shell was asked to make: `$_` arrives
			// in the environment of nearly every process, and answering it
			// where a dialect has left the question open turned every command
			// a core shell ran into a pair of refusals.
			continue
		}
		if live, produced := r.producedScalar(name); produced {
			out = append(out, name+"="+live)
		}
	}
	// Sorted, for the reason exportedTables is: a child's environment must
	// not depend on a map walk.
	sort.Strings(out)
	return out
}

// exportedTables is the environment entries the exported keyed tables earn,
// which no other pass produces: a table has no scalar view in Vars, so the
// walk over that map cannot see one.
func (r *Runner) exportedTables() []string {
	var out []string
	for k := range r.assocsRange() {
		if _, own := r.varsLookup(k); own || !r.isExported(k) {
			continue
		}
		if entry, _ := r.exportedCompound(k); entry != "" {
			out = append(out, k+"="+entry)
		}
	}
	sort.Strings(out)
	return out
}

// exportedCompound is the environment entry an exported name holding an array
// or a table is given, and whether the name holds one at all.
//
// An empty string with compound true means no entry: either the dialect hands
// a child nothing for a compound, or the compound has nothing in it. The two
// come to the same thing for a child — measured, ksh93 refuses to export an
// empty array at all and the other two hand one nothing — so the emptiness is
// not a second question.
func (r *Runner) exportedCompound(name string) (string, bool) {
	if r.sem().ExportedCompoundReachesAChildAsItsFirstValue == No {
		// The dialect hands a child nothing for a compound, so all that is
		// asked is whether the name holds one — and the values are never
		// built. A read of the axis rather than an ask, because No is the
		// one answer that needs no values, and this runs for every exported
		// name on every command started: a real zsh config exports `fpath`
		// through its tie, and its 21 elements were copied out and thrown
		// away on each one (#6363).
		return "", r.holdsACompound(name)
	}
	values, held := r.compoundValues(name)
	if !held {
		return "", false
	}
	if !r.ask(r.sem().ExportedCompoundReachesAChildAsItsFirstValue,
		"an exported name holding a compound reaching a child at all") {
		return "", true
	}
	if table := r.assocDeclared(name); table &&
		!r.ask(r.sem().ExportedTableReachesAChild, "an exported keyed table reaching a child") {
		// The one column that hands a child an array's first element hands
		// it nothing for a table. Measured 2026-10-03 on ksh93u+: `typeset
		// -A m=([k]=v); export m; env` has no `m=` — nor with the key `0`,
		// nor after `typeset -i m` folded the element to `0` — where `a=(x
		// y); export a` gives the child `a=x`. See
		// Semantics.ExportedTableReachesAChild.
		return "", true
	}
	if len(values) == 0 {
		return "", true
	}
	if a, ok := r.arraysLookup(name); ok && !a.Has(0) {
		// An indexed array reaches a child as what it reads as, which is
		// its element 0, and an unset element 0 is no entry rather than the
		// first element that is set. Measured 2026-12-25 on ksh93u+
		// 2012-08-01, `b=(x y z); unset "b[0]"; export b; printenv b` is
		// status 1 with nothing written, where `b=(x y z); export b` hands
		// `b=x`. The same reading SubscriptedPrefixHandsAProgramItsArray
		// hands a program through prefixElementBaseForAChild (#7682).
		return "", true
	}
	return values[0], true
}

// holdsACompound is compoundValues' second answer without its first: the
// same three tables asked in the same order, the nameref followed for a table
// exactly as assocFor follows it, and nothing read out of any of them.
func (r *Runner) holdsACompound(name string) bool {
	target := r.throughNameref(name)
	if _, ok := r.assocsLookup(target); ok {
		return true
	}
	if _, ok := r.assocProducersLookup(target); ok {
		return true
	}
	if _, ok := r.arraysLookup(name); ok {
		return true
	}
	_, ok := r.arrayProducersLookup(name)
	return ok
}

// compoundValues is what a name holds when it holds an array or a table, in
// the order that array or table lists them, and whether it holds one.
func (r *Runner) compoundValues(name string) ([]string, bool) {
	if a, ok := r.assocFor(name); ok {
		return r.assocValues(name, a), true
	}
	// The *stored* array and not arrayElems, which reads a scalar back as
	// the array of one it otherwise is — every exported name would have
	// looked like a compound and reached no child at all.
	if a, ok := r.arraysLookup(name); ok {
		return r.readArray(a), true
	}
	if produce, ok := r.arrayProducersLookup(name); ok {
		return produce(r), true
	}
	return nil, false
}

// zeroValuedTypeExports is the exported names whose declaration named a
// numeric *type* and which hold no value at all, each handed to a child as
// `0` — see Semantics.NumericTypeWithNoValueReachesAChildAsZero.
//
// Sorted, because the environment a child is handed must not depend on a map
// walk: two runs of the same script would otherwise order the entries
// differently and nothing in the shell would look wrong.
//
// The name really is unset in the shell that does this — `typeset -i Z;
// export Z` leaves `${Z+set}` empty and `typeset -p Z` writing `typeset -x -i
// Z` with no value — so this cannot come from the store. What it comes from
// is the attribute: the type is what the declaration named, and zero is what
// the type makes of nothing.
func (r *Runner) zeroValuedTypeExports() []string {
	var names []string
	for name, on := range r.exportedRange() {
		if !on || r.declaredNameHolds(name) {
			continue
		}
		if _, float := r.floatPrecision[name]; !float && !r.attrHas(name, attrInteger) {
			continue
		}
		if !r.ask(r.sem().NumericTypeWithNoValueReachesAChildAsZero,
			"an exported name of a numeric type with no value reaching a child as zero") {
			return nil
		}
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, name+"=0")
	}
	return out
}

// hiddenExports yields the names a declaration left with no value of their
// own, and the value each one shadowed.
//
// A local that inherited the export attribute and was then left unset reaches
// a command with the value it hid, rather than with nothing: the shell reads
// `${FOO-UNSET}` as unset inside the function and a child is still told
// `FOO=bar`. That is the one reading measured for the combination, and it is
// reachable only from it — a dialect whose valueless declaration leaves the
// outer value showing has nothing hidden to tell a child about, and one whose
// local does not inherit the attribute records nothing here.
//
// The record dies with the scope that made it, which is what puts the outer
// value back on return. Innermost first, because the value handed over is the
// one the nearest declaration hid: two functions deep, the caller's local is
// what the callee shadowed and the global is out of reach behind it.
func (r *Runner) hiddenExports(yield func(name, value string) bool) {
	var seen map[string]bool
	for i := len(r.scopes) - 1; i >= 0; i-- {
		for _, rec := range r.scopes[i].records {
			if !rec.holds(recExportedShadow) {
				continue
			}
			name, value := rec.name, rec.exportedShadow
			if seen[name] {
				continue
			}
			if seen == nil {
				seen = map[string]bool{}
			}
			seen[name] = true
			if _, own := r.varsLookup(name); own {
				// Assigned since, so the local has a value of its own — but
				// it reaches a child only if the local carries the export
				// attribute, and `+x` on the declaration takes it off. So
				// this is two cases and not one: with the attribute the loop
				// above has already handed the local's value over, and
				// without it that loop passed the name by and the binding
				// standing behind it is still the one a child is told about.
				//
				// Measured 2026-09-06, `env -i`, from a file and through
				// `-c` alike: `export FOO=bar; f() { local +x FOO=z; env; }`
				// hands the child `FOO=bar` in bash 5.3.15, bash as `sh` and
				// bash 3.2.57 — the outer value, not `z` — while the shell
				// itself reads `z`. `export FOO` inside the same function
				// puts the attribute back on the local and the child is then
				// told `z`, and with the outer binding never exported the
				// child is told nothing, which is what says it is the outer
				// binding speaking rather than a value the local kept.
				//
				// Skipping unconditionally told the child nothing at all,
				// because neither list claimed the name.
				if r.isExported(name) {
					// Skipped rather than emitted and superseded: a
					// duplicate name in an environment is settled by execve
					// keeping the first, and this list is deduplicated the
					// other way round.
					continue
				}
			} else if !r.attrHas(name, attrRemoved) {
				// No value of its own and still visible — the dialect's
				// valueless declaration left the outer value showing — so
				// the loops above have it.
				continue
			} else if r.theRunningCallsPrefixHolds(name) {
				// Removed, and what it would show through to is the running
				// call's **own assignment prefix** — the one shadow a
				// removal takes out of a child's view as well as out of the
				// script's.
				//
				// Measured 2026-09-21 on bash 5.3.20, `foo=abc c5` with
				// `c5() { local foo; unset foo; env | grep '^foo'; }`: no
				// row at all, and none after a second `unset` either, where
				// this shell handed the child the prefix's own `foo=abc`
				// both times. The control is an exported *global* under the
				// same placeholder — `export gg=G; c(){ local gg; unset gg;
				// env; }` — which the child is still told about in both
				// shells, so it is the prefix specifically and not the
				// placeholder. A `foo=zz` on the line after the unset goes
				// through the branch above instead, and reaches the child
				// as `foo=zz` in both (#4050).
				continue
			}
			if _, own := r.varsLookup(name); !own &&
				!r.ask(r.sem().AHiddenExportStillReachesAChild,
					"an exported name a valueless local hid still reaching a child") {
				// Hidden from the child as well as from the script, in the
				// dialect that does. See Semantics.AHiddenExportStillReachesAChild.
				if r.unspecified {
					return
				}
				continue
			}
			if !yield(name, value) {
				return
			}
		}
	}
}

// isExported says whether a name reaches a command's environment.
//
// Two sources, and the order between them is the whole of it. An explicit
// answer wins: `export` puts one there and `export -n` and `declare +x` put
// the opposite there, which is why the record is a tri-state — recorded true,
// recorded false, and never spoken about — rather than a set of names.
//
// Unspoken, the environment answers. **A name the shell inherited is already
// exported**, because being in a command's environment is what carrying it in
// the environment means, and POSIX has an imported variable keep the attribute
// for the shell's whole life. Nothing recorded that, so `FOO=bar sh -c 'FOO=baz;
// cmd'` gave the child `bar`: the new value went into r.Vars, r.exported never
// heard the name, and environ() went on handing out the entry the shell was
// born with. `PATH=/new:$PATH; make` is the same bug where it costs something —
// every child gets the old PATH while the shell's own lookup is right.
//
// `unset` is the one thing that takes the attribute off without saying so.
// It is a removal rather than an assignment, so the name goes back to being
// one this shell has never heard of, and assigning to it afterwards makes an
// ordinary shell variable. All four shells agree.
func (r *Runner) isExported(name string) bool {
	if on, spoken := r.exportedLookup(name); spoken {
		return on
	}
	if r.attrHas(name, attrRemoved) {
		return false
	}
	if r.envNotAdopted[name] {
		// The name was in the environment and this parameter is not that
		// entry, so being supplied does not export it. Third state and not
		// a third table: the entry is still there and still reaches a
		// child — see environ — and what it does not do is put the export
		// attribute on the shell's own parameter.
		return false
	}
	_, born := r.bornWith(name)
	return born
}

// inheritedEnv walks what the shell was born with, minus what `unset` took
// away: the names a lookup falls back to once the runner's own tables have
// come up empty.
//
// Deliberately not environ(), which is a different list in both directions.
// A carried function is in that one and is not a variable; a name whose export
// attribute has been taken off is a variable this shell can still read and no
// child is told about. Reading values out of the list meant for children is
// what made those two the same question.
func (r *Runner) inheritedEnv(yield func(name, value string) bool) {
	for _, kv := range r.Env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || r.attrHas(k, attrRemoved) {
			continue
		}
		if !yield(k, v) {
			return
		}
	}
}

// bornWith is one name looked up in what the shell was born with, and says
// nothing about whether `unset` has since taken it away — that is the
// caller's question and each of the two asks it differently.
//
// The whole of this is a scan that does not split. inheritedEnv is the right
// shape for the four callers that want *every* name, and the wrong one for
// the two that want one: walking it called strings.Cut on all 88 entries of a
// real environment and consulted `removed` for each, then threw away
// everything but the entry that matched. That was 30% of a function-call
// benchmark — every variable lookup falling through the runner's own tables
// pays it — and the work was never needed, because an entry either starts
// with `NAME=` or cannot be the name however it splits (#2036).
//
// Deliberately no cached map. interp/clonetables.go records what one costs
// here: a table shared with a clone that runs on a goroutine ends the process
// with `fatal error: concurrent map read and map write`, which is not a Go
// panic and which panicguard cannot catch. This needs no new state to be
// fast.
//
// The first match wins, which is the answer the split walk gave for a
// duplicated name and is what a shell handed two `X=` entries reads.
func (r *Runner) bornWith(name string) (string, bool) {
	for _, kv := range r.Env {
		// The `=` has to be exactly where the name ends: `PATHX=1` must not
		// answer for `PATH`, and an entry with no `=` at all cannot match.
		if len(kv) > len(name) && kv[len(name)] == '=' && kv[:len(name)] == name {
			return kv[len(name)+1:], true
		}
	}
	return "", false
}

// inheritedValue is the value a name was born with, if the shell was handed
// one and `unset` has not taken it away.
func (r *Runner) inheritedValue(name string) (string, bool) {
	if r.attrHas(name, attrRemoved) {
		return "", false
	}
	return r.bornWith(name)
}

// scope records the variables a function made local, and what they were.
type scope struct {
	// records is what the declarations in this scope displaced, one record
	// per name in the order the names were first shadowed, and recordIndex
	// finds one by name once there are too many to compare along the list.
	// See scoperecords.go.
	records     []*shadowRecord
	recordIndex map[string]*shadowRecord
	// made is every kind of record this scope has ever written, for the
	// writers that touch a record only in a scope that already keeps that
	// kind. See scope.madeRecord.
	made recordKind
	// spares is the pushing runner's free list, which a new record is taken
	// from. Nil on a clone's copy of a scope, which allocates its own: the
	// list belongs to the runner that pushed the scope, and a subshell running
	// beside it must not take from it. See scopespares.go.
	spares *scopeSpares
	// badNamesForTheReturn are the operands of a `local` this call took
	// without a word, in the dialect that refuses them only when the call
	// returns. See Semantics.LocalBadNameWithAValueIsRefusedAtTheReturn.
	badNamesForTheReturn []string
	// namespaceOwned is every **member** name this scope holds a copy of, and
	// it is kept apart from the records above because it must outlive them:
	// the restore deletes what it puts back, and the namespace sweep asks
	// this question about names it may already have restored. See
	// compoundlocal.go.
	namespaceOwned map[string]bool
	// keyword records that the function was defined with the `function` word
	// rather than with parentheses. ksh93 gives only those functions a local
	// scope, so `typeset` needs to know which kind it is standing in.
	keyword bool
	// sealed is what the enclosing calls' declarations were, in the dialect
	// whose bodies do not see them — put aside on the way in and put back on
	// the way out. Nil in every other dialect, and in this one for a call
	// with nothing declared below it. See staticscope.go.
	sealed map[string]sealedName
	// private is the names this call declared **private** — a local that the
	// functions this call goes on to invoke read straight past. Nil for
	// every call that declared none, which is nearly all of them, and nil in
	// every dialect without the word. See interp/privatescope.go.
	private map[string]bool
	// privateSealed is what an enclosing call's private declarations were
	// when this call took its scope, put aside for the duration so that this
	// frame reads what they displaced. The same shape `sealed` above keeps
	// and deliberately the same type, because it is the same operation over
	// a narrower set of names.
	privateSealed map[string]sealedName
	// privateShielded is the subset of those whose private displaced
	// *nothing*, so that this frame has no such parameter and a write to one
	// is refused. Kept as the list to unshield at the return rather than
	// recomputed, since what was absent on the way in is not what is absent
	// on the way out. See Runner.privateShield.
	privateShielded []string
	// owner is the runner whose call pushed this scope.
	//
	// A subshell is a clone that shares the stack, so a scope reached from
	// one is not necessarily one it may write on — see Runner.ownScope,
	// where the difference is a trap the parent set being cleared by a
	// `( … )` written inside the same function.
	owner *Runner

	// shellOptionsSaved says this call asked for the `set` table to be put
	// back when it returns — the `local -` operand, see localdash.go.
	//
	// A field on the scope rather than something inferred from the restore
	// hook, because the save is *listable*: a bare `local` writes a row for
	// it, and the hook list is closures a listing cannot ask what they are
	// for. One bool and not a count: the request is idempotent, and two
	// `local -` lines in one call write one row.
	shellOptionsSaved bool

	// optindShadowed says a declaration in this call made OPTIND local, and
	// savedOptChar and savedOptindAssigned are the half of the `getopts`
	// position that is not a parameter: how far into a clustered word the
	// scan had read, and whether the number standing there was one the
	// script wrote.
	//
	// Saved beside the value rather than with it, because it is not in Vars
	// and a scope that shadowed Vars alone handed the caller a cursor
	// pointing at the start of a word it had already part-read. What that
	// costs is not a wrong letter: a loop whose body calls a function
	// declaring `local OPTIND` starts the same word over every time round
	// and never runs out of options (#2226). Scalars rather than a map
	// because there is one name — see Semantics.GetoptsLocalOptindRestoresTheCursor.
	optindShadowed      bool
	savedOptChar        int
	savedOptindAssigned bool

	// optindCallCursor says this call was handed a `getopts` cursor of its
	// own on the way in, so the caller's intra-word half is held by the
	// call's restore rather than by a declaration's — see
	// Semantics.GetoptsFunctionPosition. It is what tells the declaration's
	// restore that "the body left the position where the declaration put
	// it" no longer means the caller's place is unchanged: the entry reset
	// moved it first, so the two answers do differ and the axis has to be
	// asked.
	optindCallCursor bool

	// optindCursorDropped records that a declaration of OPTIND in this call
	// asked GetoptsLocalOptindRestoresTheCursor and the answer was no, so
	// the caller's place *inside* a word does not come back. Read by the
	// call's own restore, which would otherwise put it back over the top
	// and make the answer that was never measured win.
	optindCursorDropped bool

	// optindListsBaseZero records that the declaration which made this
	// call's OPTIND local named no integer letter and gave no value, so the
	// cell lists with a base of 0 until the script assigns it. See
	// Runner.optindDeclaredAsTheCursor.
	optindListsBaseZero bool

	// optindUnsetHere records that OPTIND was unset while this call was the
	// innermost. See Semantics.OptindUnsetInACallStaysUnbound.
	optindUnsetHere bool

	// savedTraps is what this call displaced while its dialect was scoping
	// traps to the function, keyed by the canonical condition. Nil until the
	// first such modification, so a call that traps nothing carries nothing.
	//
	// A map rather than a list because the entry is per condition and the
	// *first* save is the one that counts: a body that moves the same
	// condition twice goes back to what it found, not to what it set first.
	// See localtraps.go.
	savedTraps map[string]savedTrapState

	// trapTableWasTaken says the whole table was taken and emptied when this
	// call was entered, rather than one condition being saved as the body
	// moved it. The two are different shells' answers to the same question
	// and they need different returns: this one has to clear whatever the
	// body set before putting the snapshot back, because a condition the
	// call raised that the caller never had is not in the snapshot at all.
	// See localtraps.go.
	trapTableWasTaken bool

	// savedOptions is the shell's whole `set -o` table as this call found
	// it, where the dialect scopes options to a `function`-word call. Nil
	// for every other call, which is every call in five of the six columns.
	//
	// A snapshot taken on the way in rather than a save per modification,
	// because the shell that has this hands the body the caller's table
	// *live* and puts the whole of it back: the body can read an option the
	// caller moved, which a per-modification save would also get right, and
	// it can be left holding a name the caller never touched, which that
	// save would not. See localsetoptions.go.
	//
	// Held as a state per name of the roster the save was taken over, rather
	// than as a table keyed by name: see optionSaveRoster.
	savedOptions      []bool
	savedOptionRoster *optionSaveRoster

	// onReturn is what runs when this call unwinds, in reverse order of
	// registration.
	//
	// The seam a dialect needs for state the substrate does not hold. One
	// shell's `emulate -L` and its LOCAL_OPTIONS make every option change
	// in a function last only as long as the call, and the options live in
	// the dialect rather than here — so what this offers is the *moment*,
	// not the state. Closures rather than a saved copy of anything, because
	// the substrate cannot know what it would be copying.
	onReturn []func()
}

// fatal reports an error that abandons the script.
//
// Every fatal error goes through here so the three things that make one are
// decided in a single place: the diagnostic, the status — which is an axis,
// dash saying 2 where the others say 1 — and the unwinding. Setting the
// status and forgetting the unwinding is the bug this replaces, and it had
// been written independently at three sites.
// fatalAtStatus is fatalQuiet for a failure that carries its own number.
//
// Rare, and it has to be measured to be used: the status of a fatal error is
// normally Semantics.FatalErrorStatusIsOne's, and a caller that answers it
// itself is saying the panel's columns do not line up with that axis here.
// `break abc` is the case — bash answers Yes to the axis and reports 2 for
// this, where ksh93 and zsh report 1 (#2800).
//
// The axis is not asked at all on this path, which is the point: asking it
// and then discarding the answer would report an unanswered axis to a
// strict-core shell over a number it never used.
//
// **The continue-on-error rescue is applied here as well as in fatalQuiet**,
// and that is the whole reason this is not three lines inline at its callers.
// It was missing, and the miss was invisible because the two doors are read
// as one: measured 2026-09-29 on zsh 5.9.2 over a script file, `setopt
// continueonerror; while true; do break abc; done; print after $?` prints
// `after 1` there and printed nothing here. A number of its own is the only
// thing this path was meant to change.
func (r *Runner) fatalAtStatus(status int) {
	r.status = status
	r.ctl, r.abandon, r.errexitStopped = controlExit, abandonError, false
	if r.rescuesAFatalError() {
		r.ctl = controlAbandon
	}
}

// fatalQuiet is fatal for a failure that has already reported itself.
func (r *Runner) fatalQuiet() {
	r.takeAStoreRefusal()
	r.setFatalStatus()
	// An error rather than a request to stop, which is what lets a boundary
	// reading a file of its own give up that file and carry on. Set here for
	// the reason the status and the unwinding are: every fatal error comes
	// through this one door, so nothing else has to remember to say so.
	r.ctl, r.abandon, r.errexitStopped = controlExit, abandonError, false
	// And one shell has a switch that makes a fatal error cost the statement
	// rather than the shell. It is applied *here*, for the same reason the
	// rest of this is: one door. See Runner.rescuesAFatalError for the route
	// it does not reach, and fatalPosixSpecialQuiet for the fatality it does
	// not rescue.
	if r.rescuesAFatalError() {
		r.ctl = controlAbandon
	}
}

// fatalPosixSpecialQuiet is fatalQuiet for a failure POSIX makes fatal
// *because a special builtin raised it*. **Two callers**: a redirection on
// one that would not open, and a `.` that could not read its file.
//
// A door of its own because one shell's continue-on-error switch does not
// rescue these, where it does rescue that shell's own fatalities. Measured
// 2026-09-29 on zsh 5.9.2, a script file:
//
//	setopt continueonerror; exec 3< ./no/x; print after
//	    `after`, 0 — not fatal here at all without the option below
//	setopt posixbuiltins continueonerror; exec 3< ./no/x; print after
//	    nothing after, 1
//	setopt posixbuiltins continueonerror; . ./no/x; print after
//	    nothing after, 1
//
// and the control that keeps it about the *special* builtin rather than
// about the option: with both options on, a refused assignment prefix in
// front of `print` — a builtin that is not special — still reaches the next
// line at 0.
//
// **A third site belongs here and is not wired.** A refused assignment
// prefix in front of a special builtin ends the reference under both options
// and is rescued here, because this shell's prefix-refusal rule does not yet
// move with that option. Left diverging rather than answered wrongly; see
// the `continueonerror` entry in dialect/zsh and #4436.
func (r *Runner) fatalPosixSpecialQuiet() {
	r.setFatalStatus()
	r.ctl, r.abandon, r.errexitStopped = controlExit, abandonError, false
}

// fatalPosixSpecialUsageQuiet is that door for a complaint about **how the
// special builtin was called**, which is fatalUsageQuiet's subject with
// fatalPosixSpecialQuiet's cost. Both of its callers are POSIX rules about a
// special builtin: a redirection that would not open, and a `.` that could
// not read its file.
func (r *Runner) fatalPosixSpecialUsageQuiet() {
	r.fatalPosixSpecialQuiet()
	r.abandon = abandonUsage
}

func (r *Runner) fatal(format string, args ...any) {
	if (r.progGlob.words != nil || r.progGlob.globbing) &&
		r.holdPathnameRefusal(strings.TrimSuffix(fmt.Sprintf(format, args...), "\n"), func() {
			r.diagf(format, args...)
			r.fatalQuiet()
		}) {
		// Raised by the pathname stage of a list's word — a qualifier that
		// will not read, or a subscript in one that will not evaluate — and
		// held as an unmatched pattern is. See interp/programglobrefusal.go.
		return
	}
	r.diagf(format, args...)
	r.fatalQuiet()
}

// fatalUsageQuiet is fatalQuiet for a builtin's complaint about **how it was
// called** — see abandonUsage and Semantics.BuiltinUsageErrorEscapesBorrowedText.
//
// A door of its own rather than a flag set before fatalQuiet: the kind and the
// unwinding are written together everywhere else in this file, and a "mark the
// next fatal" flag is the shape of state a site forgets to clear.
func (r *Runner) fatalUsageQuiet() {
	r.fatalQuiet()
	r.abandon = abandonUsage
}

// fatalUsage is fatalUsageQuiet for a complaint this call still has to write.
func (r *Runner) fatalUsage(format string, args ...any) {
	r.fatal(format, args...)
	r.abandon = abandonUsage
}

// beginHeading clears what expanding a compound command's *heading* is about
// to answer, so that failedHeading asks about this heading and not about
// whatever ran before it.
//
// A simple command already does this — it is the same three fields — and a
// heading needs it for the same reason and one more: a failed expansion that
// gave up its line leaves the flag set, and the statement loop that consumed
// the give-up does not clear it. A heading that tested the flag without
// clearing it first would abandon itself over the previous line's failure.
func (r *Runner) beginHeading() {
	r.unspecified, r.expandErr, r.badSubscript = false, false, false
	r.badRange = false
	r.arithNounsetNamedTheParameter = false
}

// failedHeading reports whether expanding a compound command's heading
// failed, having ended what the dialect says such a failure ends.
//
// The heading is the `for` word list, the `select` menu, the `case` subject,
// a `case` pattern, the parts of an arithmetic `for` and an array literal's
// element list — everything expanded *before* the construct decides what to
// run or what to store. It is a separate call from the simple command's
// because it guards a different thing: there, a failure means the command
// does not run; here it means the loop must not iterate, the `case` must not
// choose an arm and the assignment must not be made.
//
// Not choosing is the half that matters most. A subject that failed expands
// to empty, and empty *matches* — measured, `case "$((1/0))" in "") echo E;;
// *) echo A;; esac` reported the division and then ran the `""` arm, so the
// shell picked a branch from a value it had just said it could not compute,
// and exited 0 (#1215).
//
// Three questions, and the third of them used to be written outside this
// function at each site that remembered it. A heading can fail three ways: an
// axis no dialect answered, an expansion that reported through the flags, and
// an expansion that raised a **fatal error of its own** — an unmatched
// pattern where the dialect calls that an error — which reports through r.ctl
// and sets neither flag. The `case` subject and the `case` pattern each
// carried their own `|| r.ctl != controlNone` beside the call; the `select`
// menu and the array literal did not, and each was a report-then-do-it-anyway
// bug of its own: the menu was drawn from a word list the shell had refused
// (#1176) and the assignment was made from it (#1568). One clause, inside,
// rather than a fourth and fifth copy of it outside.
//
// The order is what keeps a failure from being reported twice. r.ctl is
// consulted before r.expandErr, so a heading that has already unwound is not
// sent through failedExpansion a second time to have its status rewritten.
func (r *Runner) failedHeading() bool {
	if r.unspecified {
		// An axis no dialect answered, already reported where it was asked.
		// The construct does not run, and the status is the one ask left.
		r.status = 2
		return true
	}
	if r.givingUpAlready() {
		// The heading raised a fatal error of its own, or the script is
		// being abandoned for a reason of its own. Either way the construct
		// does not run and the status it set stands.
		//
		// Not a `return`, `break` or `continue`, which reach an expansion
		// from code run inside it — a glob qualifier's, or a `${ …; }` body —
		// and take effect once the construct has finished. Measured
		// 2026-10-15: on zsh 5.9.2, `f() { x=( [ab](e:'return 3':) ); }; f`
		// leaves one element in x and `for j in 1; do x=( [ab](e:'break':) );
		// done` leaves two, and on bash 5.3 and ksh93u+ `for i in 1 2; do x=(
		// ${ break; } a ); done` leaves one. The array literal used to be
		// dropped in all three.
		return true
	}
	if !r.expandErr {
		return false
	}
	r.failedExpansion()
	return true
}

// failedExpansion ends what a command whose expansion failed should end.
//
// One dialect gives up the *line* and carries on at the next one where the
// other three end the shell — see Semantics.FailedExpansionAbandonsTheLine
// for the measurement, and controlAbandon for what the line means. The
// diagnostic was already written by whoever failed, so this adds none.
//
// The status is the same either way and is FatalErrorStatusIsOne's, because
// it is the same failure: the shell that abandons the line leaves 1 behind on
// it, which is what the next command overwrites when it succeeds. That is why
// `echo pre; echo "${(P)x}"; echo after` exits 1 and the same three commands
// on three lines exit 0 — nothing about the status changed, only how much
// stopped running.
//
// The axis is **read** rather than asked, which is Runner.setArrayLetter's
// reason one construct over: where the answer is not yes, ending the shell is
// what the standard describes, what three of the four shells do, and what
// this path already did — so an unanswered axis has a correct answer to fall
// back on rather than a missing one to complain about. It would also be the
// second complaint on this path in a run with no dialect, since fatalQuiet
// asks FatalErrorStatusIsOne and the core does not answer that either.
func (r *Runner) failedExpansion() {
	if r.arithNounsetNamedTheParameter {
		// `set -u` reaching a name an expression read, in the dialect that
		// calls that the shell's own refusal: it has already written the
		// sentence and already stopped, with the status that route gives a
		// failed expansion — 127 from a `-c` string in bash, where the
		// general give-up below would put its own 1 there. See
		// Runner.arithNounsetRefusal.
		return
	}
	abandons := r.sem().FailedExpansionAbandonsTheLine
	if (r.badSubscript || r.badRange) && r.posixModeSharpenedTheAbandon() {
		// **POSIX mode does not reach a bracketed expression, nor a
		// substring range**, so the axis either of them reads here is the
		// one the dialect holds outside the mode. Everything else the mode
		// sharpens: measured 2026-09-27
		// on bash 5.3.20 and on the 3.2.57 macOS ships, which agree row for
		// row, with `a=(1 2)` and `echo B4` in front and `echo "after st=$?"`
		// behind, each line run as a script file and as one `-c` string:
		//
		//	                 mode  file              -c
		//	echo ${a[1+]}    on    after st=1, 0     nothing, 1
		//	echo ${a[1+]}    off   after st=1, 0     nothing, 1
		//	echo $((1/0))    on    nothing, 1        nothing, 127
		//	echo $((1/0))    off   after st=1, 0     after st=1, 0
		//	echo ${#+}       on    nothing, 1        nothing, 127
		//	echo ${#+}       off   after st=1, 0     after st=1, 0
		//
		// The first pair is the finding: the two mode rows are identical for
		// a subscript and differ for everything else. A store — `v=${a[1+]}`
		// — and the same expansion inside a function body move with it, and
		// a subshell contains it on both routes in both modes, which is
		// Runner.giveUpForABadSubscript's own shape (#4784).
		//
		// **A substring range is the second shape the mode does not reach**,
		// and it was ending the shell here (#4804). Measured the same way
		// 2026-09-27 on bash 5.3.20 and 3.2.57, which agree on every one of
		// these rows, with `a=(1 2 3); v=abcdef` in front:
		//
		//	                    mode  file              -c
		//	echo ${v:1+}        on    after st=1, 0     after st=1, 0
		//	echo ${v:0:1+}      on    after st=1, 0     after st=1, 0
		//	echo ${a[@]:1+}     on    after st=1, 0     after st=1, 0
		//	echo ${a[@]:0:1+}   on    after st=1, 0     after st=1, 0
		//	echo ${a[@]:1:-1}   on    after st=1, 0     after st=1, 0
		//	echo ${v:$((1/0))}  on    nothing, 1        nothing, 127
		//	echo ${v:$((1/0))}  off   after st=1, 0     after st=1, 0
		//
		// **The two are not one rule, and the last pair is what says so.**
		// "An expression inside a parameter expansion" would have been the
		// tidy reading and it is wrong: an arithmetic expansion written
		// *in* the range is sharpened like any other, on both routes. What
		// the mode does not reach is the **reader** — the brackets' and the
		// range's — rather than the place the text stands in.
		//
		// They also do not unwind alike, which is the second reason for two
		// flags: the `-c` column above prints `after st=1` for every range
		// row and prints nothing at all for a subscript, because a bracketed
		// expression gives the whole string up. So a range takes the
		// ordinary line abandon below and a subscript does not.
		abandons = Yes
	}
	if abandons != Yes {
		if r.badSubscript {
			// A bracketed expression keeps the ordinary fatal status here
			// rather than the number a `-c` string gives a failed
			// expansion, because the column with such a number does not
			// reach this door for one: measured 2026-09-26, `bash -c 'set
			// -o posix; echo ${a[1+]}'` writes the complaint and exits
			// **1**, where `$((1/0))`, `${#+}` and `${(q)x}` on the same
			// line exit 127. Reached only by a dialect that does not give
			// up the line at all, the mode having been taken out above.
			r.fatalQuiet()
			return
		}
		// fatalExpansionQuiet and not fatalQuiet: this *is* a failed
		// expansion, so the number one column gives one from a `-c` string
		// is this path's as much as it is `${x?word}`'s. Measured
		// 2026-09-26, `bash -c 'set -o posix; echo $((1/0))'` is 127 and
		// the same line from a script file is 1, which is exactly the split
		// Diagnostics.ExpansionFailureStatusFromCommandString records
		// (#4686).
		r.fatalExpansionQuiet()
		return
	}
	if r.badSubscript {
		// A bracketed expression gives up more than a bare one: see
		// Runner.giveUpForABadSubscript, which is where that is measured and
		// which the two builtin-operand sites already went through (#3502).
		r.giveUpForABadSubscript()
		return
	}
	r.setFatalStatus()
	r.abandonTheCommand()
}

// failedSubscript is what an element assignment the shell *refuses* ends: the
// diagnostic, the dialect's fatal status, and then exactly as much unwinding
// as that dialect does for any other failed expansion.
//
// A door of its own rather than Runner.fatal, because fatal ends the shell and
// one column does not. Measured 2026-09-16 from a script file — the refusal on
// one line and `echo "NEXT=$?"` on the next, which is the pairing this
// question has to be asked on, since on one line giving up the list and giving
// up the shell print the same nothing:
//
//	                            bash 5.3  bash 3.2  zsh 5.9  ksh93
//	a[1+]=q                     NEXT=1    NEXT=1    stops    stops
//	a[1+]+=q                    NEXT=1    NEXT=1    stops    stops
//	v="1+"; a[$v]=q             NEXT=1    NEXT=1    stops    stops
//	a=(1 2 3); a[-9]=q          NEXT=1    NEXT=1    —        —
//	a=([1+]=x)                  NEXT=1    NEXT=1    stops    —
//	a=(1 2 3); a[1]=(q)         NEXT=1    NEXT=1    —        —
//
// That is Semantics.FailedExpansionAbandonsTheLine's split exactly, and the
// axis already names "a bad subscript" among the failures it governs — these
// sites were simply never wired to it and ended the file instead. An em dash
// is a column that does not refuse the line at all and so never arrives here.
//
// Two neighboring subscript refusals already spell the unwinding out by hand
// — Runner.assignWholeArraySubscript and Runner.assocAssignKey — and both are
// reached by one column only, so neither had an axis to read. These four are
// reached by three, which is why this one asks.
func (r *Runner) failedSubscript(format string, args ...any) {
	if r.arithStoreRefusal != nil {
		// An element store inside arithmetic, whose refusal the expression
		// answers rather than the store. See Runner.storePlace.
		*r.arithStoreRefusal = fmt.Sprintf(format, args...)
		return
	}
	r.diagf(format, args...)
	// Noted for the status the give-up settles at, as a refused readonly
	// store is: measured 2026-12-02 on bash 5.3.20, `a=(1); : ${a[-5]:=x}`
	// then `echo next=$?` is next=2 from a script file and next=1 under
	// `-c` (#7479). See expansionstoregiveup.go.
	r.storeRefusalPending = r.storingThroughExpansion
	// **Not** marked as a subscript failure here. The `-c` rule on
	// Runner.giveUpForABadSubscript is a rule about a subscript whose
	// *arithmetic* failed, and Runner.subscriptFailure — the wording every
	// such caller goes through — marks it. The other sentences that reach
	// this door give up the command list on both routes: measured 2026-10-16
	// on bash 5.3.20 as one `-c` string, `a=(1)` first and `echo next=$?` on
	// the line after, `a[-5]=x`, `a=([-1]=x)`, `a[1]=(p q)`, `read 'a[-5]'`,
	// `printf -v 'a[-5]' x`, `declare a[-5]=x`, an empty key in a table
	// literal and a bare element after a keyed one each write their
	// complaint and then `next=1`, where `a[b c]=v` ends the string. Marking
	// every caller ended the string for all of them (#6835).
	r.failedExpansion()
}

// setFatalStatus is the status half of fatalQuiet, for the caller that wants
// the number without the unwinding.
// setFatalStatus writes the dialect's generic status for a fatal error.
//
// **A builtin's own return value wins over it**, because the dispatcher writes
// what the builtin returned after the control flow is set — so a builtin that
// reports a usage error, ends the script and returns 2 ends it at 2 however
// this answers. That is the reading the panel wants: measured 2026-09-13,
// `shift -x`, `export -q`, `return abc` and `exit status` end a shell in POSIX
// mode at 2 in bash 5.3.15 under `set -o posix`, in that build under the name
// `sh`, and in dash, ksh93 and BusyBox ash, while bash's generic fatal status
// is 1 — a failed redirection on a special builtin ends it at 1 in the same
// shell. bash 3.2.57 is the one column that parts from it, ending `shift -x`
// at 1 while its own `export -q` ends at 2; no dialect here claims that build.
//
// So a caller on that path returns the builtin's status and never `r.status`,
// and an assignment to r.status in front of fatalQuiet is dead either way.
// Both facts were invisible while only dash, ksh93 and BusyBox ash could reach
// it — all three answer 2 to both questions — and bash reaching the same path
// through POSIX mode is what told them apart (#2583).
func (r *Runner) setFatalStatus() {
	// A declaration's words and a `case`'s, in the dialect where a failed
	// expansion there leaves `$?` alone. See Runner.failedExpansionStatus.
	//
	// Whatever `$?` is left at, a loop the error unwinds out of sets the
	// fatal status as it goes — see Runner.leavingALoopOnAnError, which is
	// where the loop's rule is kept rather than here at the failure.
	r.fatalStatusOwed = false
	switch r.failedExpansionStatus {
	case failedExpansionKeepsTheStatus:
		if r.status == 0 && r.fatalExitTurnsZeroToFailure() {
			r.turnTheZeroIntoAFailure()
			return
		}
		r.fatalSetNoStatus, r.fatalStatusOwed = true, true
		return
	case failedExpansionLeavesZero:
		if r.fatalExitTurnsZeroToFailure() {
			r.turnTheZeroIntoAFailure()
			return
		}
		r.status = 0
		r.fatalSetNoStatus, r.fatalStatusOwed = true, true
		return
	case failedExpansionKeepsAFailingStatus:
		if r.status != 0 {
			// Not fatalSetNoStatus: the status kept is the one the
			// construct ends on as well. Measured 2026-10-05 on zsh 5.9.2,
			// `(exit 4); { echo $((1/0)); } always { echo in=$? }` writes
			// `in=4` and exits 4, and so does a declaration's kept 4 (#6067,
			// re-measured 2026-10-15 for #6621).
			r.fatalStatusOwed = true
			return
		}
	}
	r.status = r.fatalStatus()
}

// leavingALoopOnAnError is the fatal status a loop sets as an error unwinds
// out of it, over whatever status the error itself left.
//
// Measured 2026-10-15 on zsh 5.9.2 under -f, by -c, a script file and standard
// input, and run `-f -i` from standard input, with an `always` half to read
// `$?` at each point:
//
//	(exit 7); { for i in 1; do export x=$((1/0)); done } always { echo $?; }   1
//	(exit 7); for i in 1; do { export x=$((1/0)) } always { echo $?; }; done   7, then 1
//	for i in 1; do { (exit 6); print $((1/0)) } always { echo $?; }; done      6, then 1
//	for i in 1; do { x=${q?b} } always { echo $?; }; done            (-i)      5, then 1
//	for i in 1; do ( (exit 6); print $((1/0)) ); echo $?; done                 6
//	( for i in 1; do (exit 6); print $((1/0)); done ); echo $?                 1
//
// and `while`, `repeat` and the arithmetic `for` the same, and a function
// failing that way called from the body the same. So it is the loop boundary
// that sets 1 and not the failure inside one: an `always` half inside the
// loop reads the status the error kept, and a subshell inside the loop ends
// on it. This was set at the failure when the runner was inside any loop at
// all, which got the first row right and the rest wrong (#6621).
//
// Owed only where the error left something other than the fatal status, which
// only the dialect that keeps a status there does — see
// Runner.fatalStatusOwed's setters.
func (r *Runner) leavingALoopOnAnError() {
	if !r.fatalStatusOwed || r.ctl != controlExit {
		return
	}
	switch r.abandon {
	case abandonError, abandonParamError:
		// And the status is set now, so an `always` half around the loop
		// reads it rather than the one the failure kept: `while :; do
		// export x=$((1/0)); done` inside the try half writes 1 there by
		// every route, where the 0 a script file turns early would be
		// handed back to it otherwise. See Runner.turnTheZeroIntoAFailure.
		r.status = r.fatalStatus()
		r.fatalStatusOwed, r.fatalSetNoStatus, r.fatalTurnedZero = false, false, false
	}
}

// turnTheZeroIntoAFailure is setFatalStatus for a failure that left `$?` at 0
// in a shell that is going to end on it: the status is the fatal one from
// here on, and the 0 is remembered for the one reader that runs before the
// shell ends.
//
// That reader is an `always` half, which sees the 0. Measured 2026-10-15 on
// zsh 5.9.2 under -f, from a script file, from standard input and through -c:
// `{ true; export x=$((1/0)) } always { echo in=$? }` writes `in=0` by every
// route and exits 1, `{ (exit 7); case x in $((1/0))) ;; esac } always { … }`
// the same, and a bare `exit` in that half exits 0. An EXIT trap and a
// TRAPEXIT function, which run as the shell ends, see 1 from the file and from
// standard input (#6621). So the conversion belongs to the end of the shell,
// and the always half is the only thing between the two that can tell: it is
// handed the 0 by Runner.tryClause rather than moving the conversion into
// every way a shell can end.
func (r *Runner) turnTheZeroIntoAFailure() {
	r.status = r.fatalStatus()
	r.fatalSetNoStatus, r.fatalTurnedZero, r.fatalStatusOwed = true, true, true
}

// fatalExitTurnsZeroToFailure reports whether the status a failed expansion
// left alone is one the shell ends on, or one it turns into a failure first.
//
// The status stands only where the shell was given its program as a command
// string, or where what ends is a subshell. Measured 2026-10-03 on zsh 5.9.2
// under -f, the same line from a script file, from standard input and through
// -c, with nothing in front of it:
//
//	                                        file   stdin   -c
//	local x=$((1/0))                        1      1       0
//	export x=~nosuch                        1      1       0
//	case x in $((1/0))) ;; esac             1      1       0
//	set -u; case ${NOPEV} in *) ;; esac     1      1       0
//	the same inside a function or a group   1      1       0
//
// and `f(){ return 3; }; f; local x=$((1/0))` ends at 3 by every route, so the
// file and stdin routes end on the status as it stood unless that was 0. A
// `( case x in $((1/0))) ;; esac ); echo $?` writes 0 by both routes: the
// subshell ends on the status it left. The corpus row is
// case/an-unset-subject-under-u-keeps-its-status, read from a file.
func (r *Runner) fatalExitTurnsZeroToFailure() bool {
	// Not an interactive shell, which does not end at all: the error costs
	// the line and the next one runs with `$?` as the failure left it.
	// Measured 2026-10-15 on zsh 5.9.2 run `-f -i` through a terminal and
	// from standard input: `true` then `export x=$((1/0))` then `echo $?`
	// writes 0, as do `local` in a function and a `case` pattern, and
	// `zsh -f -i script` carries on past the line at 0 too. It was 1 here
	// (#6580).
	if r.Interactive {
		return false
	}
	return !r.inSubshell && (r.Route == RouteScriptFile || r.Route == RouteStandardInput)
}

// fatalStatus is that number without setting it, for the one caller that has
// to choose between it and another number before either is written. Split
// out rather than copied, because a second reading of the axis is a second
// place for it to be answered differently.
func (r *Runner) fatalStatus() int {
	if r.ask(r.sem().FatalErrorStatusIsOne, "the exit status of a fatal error") {
		return 1
	}
	return 2
}

func (r *Runner) setVar(name, value string) { r.setVarAs(name, value, assignedAnyhow) }

// savedVar is one variable's state before a transient assignment, held so the
// assignment can be taken back: the value it had, whether it was set at all,
// and whether `unset` had removed it from view.
//
// The compound stores are held too, because a scalar assignment is what
// *takes an array away* now — see scalarOverCompound. Putting only the scalar
// back left `a=(p q); a=x builtin` with the string `p` where every shell in
// the panel leaves the two-element array it had, since the prefix is taken
// back whole or not at all.
type savedVar struct {
	name    string
	value   string
	present bool
	removed bool
	array   Array
	inArray bool
	table   AssocArray
	inTable bool
	// The export attribute is part of the state, and it is a tri-state
	// rather than a flag: recorded on, recorded off, and never spoken about.
	// A prefix that exports the name for the length of a call has to be able
	// to put the *silence* back, not merely record `false` — a name nobody
	// has ever exported and one `export -n` took the attribute off are
	// different things to the shell that inherited it. See Runner.isExported.
	exported     bool
	exportSpoken bool
	// frozen is whether the name was readonly at the moment the prefix was
	// applied, so a declaration the command ran over it does not leave the
	// attribute behind. `b=7; b=8 readonly b` gives the name back to the
	// shell at `7` and *writable* in zsh 5.9.2, and `y=2 typeset -r y` the
	// same — the attribute went on the temporary the prefix made and leaves
	// with it. Measured 2026-09-16 (#3437).
	//
	// A plain flag and not the export attribute's tri-state: readonly is
	// recorded in one map with no environment behind it, so absent and
	// `false` are the same thing.
	frozen bool
	// attrs are the declaration attributes the name carried then — the
	// integer, case, float and width letters — for the same reason: a
	// declaration the command ran leaves none of them behind. `i=1; i=2
	// typeset -i i` lists `declare -- i="1"` in bash 5.3.20 and `typeset -g
	// i=1` in zsh 5.9.2, with no letter on either. Measured 2026-09-16
	// (#3437).
	//
	// The whole struct rather than a letter at a time, because it is the same
	// capture a local's shadow takes and the two must not come to disagree
	// about what an attribute is. See Runner.captureAttributes.
	attrs nameAttributes
	// assigned is the message a *produced* parameter's producer was last
	// sent, and a tri-state for the reason the export attribute is: a name
	// nobody has assigned and one assigned the empty string are different
	// starting points to a producer that counts from what it was given.
	//
	// An assignment to a produced name never lands in Vars at all — see
	// setVarAs, where it becomes a message in Runner.assigned — so putting
	// the four stores above back left the message standing and the seeding
	// outlived the command. `SECONDS=100 true; echo $SECONDS` read 100 here
	// against 0 in bash 5.3.15, bash 3.2.57 and zsh 5.9.2, and ksh93 gives
	// the same name back to its own clock (#2713).
	assigned       string
	assignedSpoken bool
	// produced is what the producer was *answering* at the moment the prefix
	// was applied, for the narrower set of names whose producer has a writer:
	// there the assignment is delivered rather than left to be found, so
	// putting the message back tells the producer nothing and the take-back
	// has to send it one of its own. Nil for every other name, which is
	// almost all of them — reading a producer costs a call, and a name with
	// no writer has nothing to be told.
	produced *string
	// partner is the other half of a tie, saved alongside, and nil for the
	// overwhelming majority of names that are not tied to anything. See
	// saveVar: a tie is two names for one value and writing either moves
	// both, so a prefix on one of them has changed two cells and giving one
	// back is giving half of it back.
	partner *savedVar
	// freshened is whether the prefix this saved was given a cell of its own
	// — the elements and the letters taken off, so the command sees a plain
	// scalar. Recorded because one reader has to get the displaced binding
	// back *early*: a declaration that keeps the entry writes the prefix's
	// value into it through the ordinary rules. See
	// Semantics.AssignmentPrefixMakesAFreshCell and
	// Runner.prefixEntryTakesTheDisplacedShapeBack.
	freshened bool
	// producer is what a call's own cell over a produced parameter took out
	// of the produced tables, to go back when the cell does: `RANDOM=5 f`
	// shows a `function` body a plain exported 5 and the shell its generator
	// again afterwards. Nil for every other name. See the scoped branch of
	// Runner.runFunctionPrefix and Runner.takeProducerAside.
	producer *suspendedProducer
	// producedCell says the prefix this saved is a call's own cell over a
	// parameter the dialect produces and the producer is still answering
	// through: `SECONDS=5 f`. The listing writes such a cell with the
	// dialect's stated float letter and without its integer one — measured
	// 2026-10-27 on ksh93u+, `typeset -x -F 3 SECONDS=5.000` beside
	// `typeset -x LINENO=1` from the shell's own `typeset -i LINENO=1`
	// (#6859). See Runner.underACallsProducedCell.
	producedCell bool
}

// saveVar takes the whole of a name's state, for a prefix that will give it
// back.
//
// The two compounds are **copied** and not merely referred to. Both stores are
// maps, so holding the one that is there holds a view of whatever the prefix
// then does to it: an element write reaches through and the restore puts back
// the array it had already changed. `a=(p q); a=x true` came back
// `([0]="x" [1]="q")` in the dialects that write the first element, which is
// the value the prefix was supposed to have taken with it.
//
// **A tie is two cells and both are saved.** Writing the scalar half of
// `typeset -T PATH path` splits it into the array half, so a prefix on one
// name moves the other one too — and this saved only the name that was
// written. Measured against zsh 5.9.2 with a scratch HOME, where the two are
// the shell's own pair: `PATH=/nowhere true; echo $path` leaves `path` holding
// what it held, and ours left it holding `/nowhere` — the value the prefix was
// supposed to have taken with it, in the other half of the same tie. The
// partner is saved *alone* so that saving it does not walk back to this name
// and never stop.
func (r *Runner) saveVar(name string) savedVar {
	u := r.saveVarAlone(name)
	if t, tied := r.tieOf(name); tied {
		other := t.scalar
		if other == name {
			other = t.array
		}
		if other != name {
			p := r.saveVarAlone(other)
			u.partner = &p
		}
	}
	return u
}

// saveVarAlone is saveVar for one cell, with no tie followed.
func (r *Runner) saveVarAlone(name string) savedVar {
	old, present := r.varsLookup(name)
	a, inArray := r.arraysLookup(name)
	m, inTable := r.assocsLookup(name)
	exported, exportSpoken := r.exportedLookup(name)
	assigned, assignedSpoken := r.assigned[name]
	return savedVar{
		name: name, value: old, present: present, removed: r.attrHas(name, attrRemoved),
		frozen: r.attrHas(name, attrReadonly), attrs: r.captureAttributes(name),
		array: a.clone(), inArray: inArray,
		table: m.clone(), inTable: inTable,
		exported: exported, exportSpoken: exportSpoken,
		assigned: assigned, assignedSpoken: assignedSpoken,
		produced: r.producedValueToPutBack(name),
	}
}

// producedValueToPutBack is what the producer of a name is answering right
// now, for a name whose producer has a writer — and nil for every other name.
//
// The narrow gate is the whole of the design. A prefix to a produced name is
// *delivered*: setVarAs calls the writer, and a writer is registered exactly
// where the assignment has to do something rather than be found later. So the
// take-back has to send a message too, and the message is the value the
// producer was giving before this one arrived. A name with no writer needs
// none — putting Runner.assigned back is the whole of its state — and calling
// its producer would be a read of RANDOM or of the clock for nothing.
func (r *Runner) producedValueToPutBack(name string) *string {
	if _, hasWriter := r.dynamicWriters[name]; !hasWriter {
		return nil
	}
	if r.prefixIsPlain(name) {
		// A prefix to it takes the producer aside rather than writing to
		// it, so there is nothing to tell it afterwards — and asking would
		// be a draw of its own, sent back at the take-back as a seed. See
		// Runner.prefixOverAProducedNameIsPlain.
		return nil
	}
	produce, ok := r.producersLookup(name)
	if !ok {
		return nil
	}
	value := produce(r)
	return &value
}

// wasExported reports what isExported would have answered for this name at the
// moment it was saved, resolving the same tri-state the same way: a recorded
// attribute decides, a removed name is exported to nobody, and otherwise the
// name is exported exactly if the shell was born with it.
func (u savedVar) wasExported(r *Runner) bool {
	if u.exportSpoken {
		return u.exported
	}
	if u.removed {
		return false
	}
	_, born := r.bornWith(u.name)
	return born
}

// restoreVars takes back transient assignments, most recent first.
func (r *Runner) restoreVars(undo []savedVar) {
	for i := len(undo) - 1; i >= 0; i-- {
		r.restoreVar(undo[i])
	}
}

// restoreVar puts one name — and the other half of its tie, if it has one —
// back the way it was saved.
func (r *Runner) restoreVar(u savedVar) {
	if u.partner != nil {
		// First, so that a mirror driven by the restore below writes over
		// the partner rather than the partner writing over it. Nothing here
		// goes through setVarAs, so no mirror runs at all — but the order is
		// the one that stays right if one ever does.
		r.restoreVar(*u.partner)
	}
	if u.present {
		r.varsPut(u.name, u.value)
	} else {
		r.varsDel(u.name)
	}
	if u.inArray {
		r.arraysPut(u.name, u.array)
	} else {
		r.arraysDel(u.name)
	}
	if u.inTable {
		r.ownAssocs()
		r.assocsPut(u.name, u.table)
	} else {
		r.dropAssocTable(u.name)
	}
	if u.removed {
		r.attrSet(u.name, attrRemoved)
	} else {
		r.attrClear(u.name, attrRemoved)
	}
	if u.exportSpoken {
		r.exportedPut(u.name, u.exported)
	} else {
		r.exportedDel(u.name)
	}
	if u.frozen {
		r.attrSet(u.name, attrReadonly)
	} else {
		r.attrClear(u.name, attrReadonly)
	}
	r.restoreAttributes(u.name, u.attrs)
	if u.producer != nil {
		// Before the assignment record, which is the producer's to read.
		r.putProducerBack(u.name, *u.producer)
	}
	if u.assignedSpoken {
		if r.assigned == nil {
			r.assigned = map[string]string{}
		}
		r.assigned[u.name] = u.assigned
	} else {
		delete(r.assigned, u.name)
	}
	// And the producer is *told*, where the prefix told it something. The
	// store above is what a producer reads for itself; a writer is what the
	// shell calls, and one that moved a line editor's cursor or a prompt has
	// to be moved back rather than merely un-recorded. See
	// producedValueToPutBack.
	if u.produced != nil {
		if write, ok := r.dynamicWriters[u.name]; ok {
			write(r, *u.produced)
		}
	}
}

// applyTheFunctionPrefix makes the stores of a prefix in front of a function
// call, on the shell's own cells or, where scoped, on cells of the call's own
// — see Runner.prefixScopedToTheCall — and hands back what the take-back puts
// back and the names the call is holding.
func (r *Runner) applyTheFunctionPrefix(
	ctx context.Context,
	assigns []*syntax.Assign,
	walk prefixWalk,
	refused, scoped bool,
) (undo []savedVar, callHeld []string) {
	if !scoped && r.prefixStoredAhead.made {
		// The shell's own stores, made already ahead of the redirections.
		// See interp/prefixstoredahead.go.
		return r.prefixStoredAhead.undo, r.prefixStoredAhead.held
	}
	for _, a := range assigns {
		if r.prefixWalkFailed(walk) {
			// Nothing behind a value that would not expand is expanded
			// — see interp/prefixexpansionfailed.go.
			break
		}
		if a.Operand {
			continue
		}
		if r.prefixAssignsPositional(ctx, a) {
			continue
		}
		if refused && r.prefixEntryIsFrozen(a) {
			// The frozen name keeps what it holds, the same way the
			// builtin route leaves it: the body runs with the shell's
			// value, which is what every column shows for `readonly v=1;
			// v=2 f`. Its value was already expanded above, for the
			// refusal's ordering, so skipping it here is also what keeps
			// a command substitution in it from running twice.
			continue
		}
		if r.subscriptedPrefixDropped(a) {
			// Refused already, and refused ahead of its own value: the
			// body runs with the element the shell holds and nothing
			// here evaluates the subscript or the right-hand side.
			continue
		}
		// The name the prefix's entry is made on, which a **name
		// reference** makes different from the word the script wrote:
		// the store follows the reference, so the save, the fresh cell,
		// the export attribute and the take-back have to follow it too
		// or the write lands on a name the call never held. See
		// interp/namerefprefix.go (#4110). Except where the cell is the
		// call's own, which is on the name as written and which the default
		// branch below empties of the reference letter (#7650).
		held, _ := r.prefixEntryName(a.Name, heldExportRoute{
			set: true, kind: prefixCommand{kind: prefixBeforeFunction}, scoped: scoped,
		})
		fresh := false
		takenBack := r.subscriptedPrefixTakenBack(a) || scoped
		// The call's own cell is made once per name: an entry behind one
		// that already made it writes into it, so `s=1 s+=2 g` shows the
		// body `12` and `a[1]=x a[2]=y g` both elements. See
		// interp/prefixfresharray.go.
		ownedAlready := scoped && slices.Contains(callHeld, held)
		// A subscripted entry making the call's cell is the first element of
		// a fresh array, whose words and value are read from the name as the
		// shell holds it and whose subscript is placed in the array once it
		// is made. See interp/prefixfresharray.go.
		freshArray := scoped && !ownedAlready && prefixIsSubscripted(a)
		inTurn, read := false, true
		if freshArray {
			inTurn, read = r.readTheEntryAheadOfItsArray(a)
		}
		if takenBack && !ownedAlready {
			undo = append(undo, r.saveVar(held))
			if !scoped {
				// A produced parameter the dialect shows the call as a
				// plain cell; the scoped branch below has its own. See
				// ProducedDeclaration.PrefixIsPlain.
				r.prefixOverAProducedNameIsPlain(&undo[len(undo)-1], true)
			}
			// The prefix's own cell, asked once the binding it displaces
			// is safely saved — and only where there is a take-back to
			// put that binding back. See interp/prefixfreshcell.go.
			if fresh = r.prefixEntryIsFresh(held); fresh {
				undo[len(undo)-1].freshened = true
			}
		}
		if scoped {
			switch {
			case ownedAlready:
				// Saved and made by the entry in front, and nothing to do
				// but store into it.
			case r.DynamicParameter(held) && r.dynamicWriters[held] != nil:
				// A produced parameter whose assignment *does*
				// something is shown to the body as a plain cell, and
				// the generator comes back with the take-back: measured
				// 2026-10-27 on ksh93u+, `function f { typeset -p
				// RANDOM; echo $RANDOM; }; RANDOM=5 f; echo ${#RANDOM}`
				// is `typeset -x RANDOM=5`, `5` and then a drawn number,
				// where a hidden name's store ended the producer for
				// good and left the shell with no RANDOM at all (#6859).
				p := r.takeProducerAside(held)
				undo[len(undo)-1].producer = &p
				r.hideVar(held)
				r.emptyPrefixEntry(held)
			case r.DynamicParameter(held):
				undo[len(undo)-1].producedCell = true
				// With the script's own letters off it, as any cell:
				// `typeset -F 5 SECONDS; SECONDS=1 f` shows the body the
				// stated `-F 3`, measured 2026-10-27 (#6854).
				r.dropNameAttributes(held)
				// One of the shell's own, whose type is the shell's: the
				// prefix is an assignment to the parameter for the length
				// of the call, which the save above already carries, and
				// the producer goes on answering through it. Measured
				// the same day: `function f { typeset -p SECONDS; };
				// SECONDS=5 f` is `typeset -x -F 3 SECONDS=5.000`, the
				// body's `$SECONDS` ticks on from 5, `SECONDS=abc f` is
				// `0.000`, and `typeset -p SECONDS` after the call is
				// the shell's own clock again. Not hidden, because a
				// hidden name's store reads as an assignment after an
				// `unset` and ends the producer (#6859).
			default:
				// The cell is the call's own, so it starts from
				// **nothing** and not from what the shell holds — which
				// is the whole of why `s+=5` in front of one shows the
				// body `5` and not `base5`. Emptied after the name has
				// been saved, so the take-back below puts the shell's
				// own back.
				r.hideVar(held)
				// And with none of the letters the shell's name carries,
				// the case letter included: measured 2026-10-16 on
				// ksh93u+, `typeset -i v=1; function g { typeset -p v;
				// }; v=2+2 g` is `typeset -x v=2+2` and the same over
				// `typeset -u v=x` is `typeset -x v=abc` (#6750). Not
				// one of the shell's own, whose type is the shell's:
				// `OPTIND=x` reads 0 in the body.
				if r.attrHas(held, attrReadonly) {
					// A fresh cell over a frozen name: writable, and only what
					// the prefix gives it. The undo puts the frozen one back
					// (#6969). See prefixScopedToAKeywordCall.
					r.dropNameAttributes(held)
					r.setAttrs(held, attrReadonly, 0)
				}
				if !r.shellKeepsTheType(held) {
					r.emptyPrefixEntry(held)
				}
			}
		} else if r.sem().AssignmentPrefixPersistsAfterAFunction == Yes {
			// A prefix to a function that persists, which is a POSIX-form
			// function in one column. Read rather than asked: the take-back
			// after the call is where that question is put. See
			// Semantics.PersistingPrefixMakesATypedNameAPlainScalar.
			r.persistingPrefixResetsATypedName(a, held)
		}
		if freshArray && !r.placeTheEntryInItsArray(a, inTurn, read) {
			continue
		}
		// A prefix to a function persists here, so it is a store and
		// fires the discipline a store fires — with `.append` for `+=`,
		// which is the event the operator names. See
		// interp/prefixdiscipline.go. A scoped prefix stores into a cell
		// the call just made, which no hook is watching — see
		// Runner.prefixScopedToTheCall.
		before := r.valueBeforeAnAssignment(a, held)
		r.storePrefixQuietlyIfTakenBack(ctx, a, held, !scoped, fresh, takenBack)
		if r.ctl == controlExit {
			// The store was refused and the refusal ended the shell —
			// a value the name does not take, see RefuseValues. Nothing
			// after it in the walk is asked.
			break
		}
		callHeld = append(callHeld, held)
		if r.prefixStoresAnArray(a) {
			// An array, which takes no export attribute and drops one
			// the name had, whichever way the axes read the prefix — a
			// cell the call owns included: measured 2026-10-15 on
			// ksh93u+, `function f { typeset -p x; printenv x; }; x=(a b)
			// f` lists `typeset -a x=(a b)` and the child finds no `x`
			// (#6547). See Runner.prefixStoresAnArray.
			r.exportedPut(held, false)
		} else if on, moves := r.prefixExportAtAFunction(scoped, true); moves {
			// Recorded as `false` rather than deleted, because deleting
			// it only makes the name unspoken and an unspoken name the
			// shell was born with is still exported. See isExported.
			//
			// On the name the entry was made on, so that a prefix over a
			// reference exports the **target** and leaves the reference
			// carrying no `x` of its own — `declare -n foo=target;
			// foo=bar ff` lists `declare -n foo="target"` and `declare
			// -x target="bar"` in bash 5.3.20. See
			// interp/namerefprefix.go.
			r.exportedPut(held, on)
		}
		// And the entry fires, where each one does. See
		// Runner.fireDebugTrapOverAFunctionPrefixEntry.
		if r.debugFiresForEachAssignment() {
			r.fireDebugTrapOverAFunctionPrefixEntry(ctx, a, held, before, scoped, undo)
		}
	}
	return undo, callHeld
}

// applyTheBuiltinPrefix makes the stores of a prefix in front of a builtin, and
// hands back what the take-back puts back and the names the builtin is holding
// — the builtin route's counterpart of applyTheFunctionPrefix.
//
// Where the dialect stored a persisting prefix ahead of the command's
// redirections, the stores are made already, and what they handed back is
// handed back again. See interp/prefixstoredahead.go.
func (r *Runner) applyTheBuiltinPrefix(
	ctx context.Context,
	c *syntax.SimpleCmd,
	argv []string,
	kind prefixCommand,
	walk prefixWalk,
	refused bool,
	local string,
) (undo []savedVar, held []string) {
	if r.prefixStoredAhead.made {
		return r.prefixStoredAhead.undo, r.prefixStoredAhead.held
	}
	for _, a := range c.Assigns {
		if r.prefixWalkFailed(walk) {
			// Nothing behind a value that would not expand is expanded
			// — see interp/prefixexpansionfailed.go.
			break
		}
		if a.Operand {
			// An argument to the builtin, not a prefix to it.
			continue
		}
		if r.prefixAssignsPositional(ctx, a) {
			// The parameters are not in the table the undo below saves,
			// so this one is not taken back — which is measured, not a
			// gap. See Runner.prefixAssignsPositional.
			continue
		}
		if refused && r.prefixEntryIsFrozen(a) {
			// Reported above, or deliberately not reported where the
			// dialect says a regular builtin's prefix is no refusal at
			// all. Either way the name keeps its value: the builtin runs
			// with what the shell already holds, which is what every
			// column shows a child through `export x; readonly x=1;
			// x=2 env`.
			continue
		}
		if r.subscriptedPrefixDropped(a) {
			// Refused already, ahead of its own value — see the function
			// route above and interp/prefixsubscript.go.
			continue
		}
		if prefixIsSubscripted(a) && r.subscriptedPrefixReachesAChild(kind) {
			// `command` in front of an external: a child runs it, an
			// array reaches no child's environment, and the element is
			// not this shell's to keep. The value is still expanded,
			// which is measured — `arr[1]=$(echo side >&2; echo v)
			// command /usr/bin/true` writes `side` — so it is expanded
			// here and nothing is done with it.
			_ = r.prefixExpansion(a)
			continue
		}
		// Where the entry is a local of the running function, the value
		// and then the cell, ahead of everything below that reads or
		// resets the name: a reference the shell holds is not followed
		// into a cell the body makes fresh, and a typed outer name is not
		// the one reset. See interp/prefixdeclarationlocal.go.
		r.prefixEntryBecomesLocalAfterItsValue(a, local)
		// The name this prefix's entry is made on, which a reference
		// moves off the word the script wrote — the same rule the
		// function route above follows, and the same reason. See
		// interp/namerefprefix.go (#4110). Except where a regular
		// builtin's prefix is a cell of its own, which is on the name as
		// written — and only where the route takes the prefix back, since a
		// kept one is an ordinary assignment (#7650).
		fresh := false
		// A regular builtin's prefix to a `function` body's own local is kept,
		// and exported, in the column that keeps it. See
		// Runner.prefixToTheCallsOwnLocal (#7997).
		ownLocal := kind.kind == prefixBeforeRegularBuiltin && r.prefixToTheCallsOwnLocal(a.Name)
		persists := ownLocal || r.prefixPersistsAtThisBuiltin(argv[0], kind)
		takenBack := !persists &&
			!r.rosterKeepsThisPrefix(argv, c.Redirs) &&
			r.subscriptedPrefixTakenBack(a)
		landsOn, own := r.prefixEntryName(a.Name, heldExportRoute{set: takenBack, kind: kind})
		if own {
			// Saved with the reference letter on it, so the take-back puts
			// the reference back, and then emptied of it: the store below is
			// an ordinary store to the name, which aims nothing.
			undo = append(undo, r.saveVar(landsOn))
			r.emptyPrefixEntry(landsOn)
		} else if takenBack {
			// The second reason a prefix is not taken back, and it is a
			// *different* one: one dialect keeps what stands in front of
			// `alias` and `hash` while answering no to the specialness
			// question above, for `:` and `shift` included. See
			// Semantics.BuiltinsKeepingAnAssignmentPrefix.
			undo = append(undo, r.saveVar(landsOn))
			// A produced parameter the dialect shows the command as a
			// plain cell. See ProducedDeclaration.PrefixIsPlain.
			r.prefixOverAProducedNameIsPlain(&undo[len(undo)-1], true)
			// And the prefix's own cell, asked only where the binding it
			// displaces has just been saved: a prefix this shell *keeps*
			// has nothing to give back and is an ordinary assignment to
			// the name as it stands. See interp/prefixfreshcell.go.
			if fresh = r.prefixEntryIsFresh(landsOn); fresh {
				undo[len(undo)-1].freshened = true
			}
		}
		if r.subscriptedPrefixIsAFreshArray(a, takenBack) && !slices.Contains(held, landsOn) {
			// An element of a fresh array in the builtin's own scope,
			// made once and written into by every entry behind it, so
			// the subscript is read as an indexed name's and the name
			// the shell holds is not touched — its words and value
			// read first, from the name as it stands. See
			// interp/prefixfresharray.go.
			inTurn, read := r.readTheEntryAheadOfItsArray(a)
			r.hideVar(landsOn)
			r.emptyPrefixEntry(landsOn)
			if !r.placeTheEntryInItsArray(a, inTurn, read) {
				continue
			}
		}
		if persists {
			// And a value this shell keeps is not an enclosing call's to
			// give back. See Runner.callPrefixesLetTheNameGo, which is
			// the other end of the frames an `unset` reaches into.
			r.callPrefixesLetTheNameGo(landsOn)
			if !ownLocal {
				// The local keeps its type: measured, `typeset -i y=1;
				// y=1+1 true` leaves 2.
				r.persistingPrefixResetsATypedName(a, landsOn)
			}
		}
		// Whether a discipline hears about it is whether there is a
		// store for it to hear about. A *regular* builtin's prefix is the
		// environment it is handed and nothing else, so the assignment
		// below is this shell showing it the value rather than a write
		// the name's owner is told of; a special builtin's persists, and
		// a prefix that reached here through `command` before an
		// external is the child's store. See interp/prefixdiscipline.go.
		if ownLocal {
			// A store the local keeps, exported. See
			// Runner.storeAKeptOwnLocalPrefix.
			r.storeAKeptOwnLocalPrefix(ctx, a, landsOn, fresh)
			held = append(held, landsOn)
			continue
		}
		before := r.valueBeforeAnAssignment(a, landsOn)
		r.storePrefixQuietlyIfTakenBack(ctx, a, landsOn, kind.kind != prefixBeforeRegularBuiltin, fresh, takenBack)
		held = append(held, landsOn)
		if r.prefixStoresAnArray(a) {
			// An array takes no export attribute, through `command` or
			// otherwise, and drops one the name had. See
			// Runner.prefixStoresAnArray.
			r.exportedPut(landsOn, false)
		} else if on, moves := r.prefixExportAtThisBuiltin(kind, landsOn, true); moves &&
			(on || (!a.Append && !prefixIsSubscripted(a))) {
			// The column that takes the attribute off takes it off for an
			// assignment and not for an append or an element write: measured
			// 2026-12-25 on ksh93u+ 2012-08-01, `export b=x; b=Q :; printenv
			// b` finds nothing, `export b=x; b+=Q :` finds `xQ`, and `b=(x y
			// z); export b; b[1]=Z :` finds `x` (#7682).
			// The attribute is put back by restoreVars along with the
			// value: savedVar records the export tri-state precisely so
			// a name that was never exported goes back to unspoken
			// rather than to a recorded `false`.
			r.exportedPut(landsOn, on)
		}
		// And the entry fires, where each one does. See
		// Semantics.DebugTrapFiresForEachPrefixAssignment.
		if r.debugFiresForEachAssignment() {
			r.fireDebugTrapOverAnAssignment(ctx, a, landsOn, before)
		}
	}
	return undo, held
}

// takeBackFunctionPrefix ends an assignment prefix that stood in front of a
// *function* call, which is one axis away from ending one that stood in front
// of a builtin.
//
// The names are given back what they held, unless the dialect says a prefix to
// a function is a plain assignment to the shell that outlives the call — ksh93
// alone in the panel. See Semantics.AssignmentPrefixPersistsAfterAFunction.
//
// **Asked one name at a time, and only where the two readings differ.** A name
// the body left holding exactly what it held before the call reaches the same
// place under either answer, so there is nothing for a dialect to decide and
// an unanswered axis must not refuse it: `v=1; v=1 f` is not a question about
// anything. The comparison is of the whole state rather than the scalar,
// because the prefix is taken back whole or not at all — the array a name held
// and the export attribute it carried are as much a difference as the value.
func (r *Runner) takeBackFunctionPrefix(undo []savedVar, scoped bool) {
	for i := len(undo) - 1; i >= 0; i-- {
		if r.matchesSavedVar(undo[i]) {
			continue
		}
		if scoped && r.prefixToTheCallsOwnLocal(undo[i].name) {
			// The call's cell was made over the caller's own local, which
			// keeps the value and is exported: measured, `function f {
			// typeset y=1; y=2 g; typeset -p y; }; function g { :; }; f`
			// lists `typeset -x y=2`. See Runner.prefixToTheCallsOwnLocal.
			r.exportedPut(undo[i].name, true)
			continue
		}
		if !scoped && r.ask(r.sem().AssignmentPrefixPersistsAfterAFunction,
			"an assignment before a function persisting after the call") {
			// The persisting answer, which a *scoped* prefix never reaches:
			// what the call was given goes with the call, so there is
			// nothing left for the question to be about. See
			// Runner.prefixScopedToTheCall.
			continue
		}
		// Taking the prefix back is a store that refreshes the environment
		// copy, even of a name the call left holding one: zsh 5.9.2 hands a
		// child `OPTIND=2` after `export OPTIND=1; getopts x: o -x6; f() {
		// :; }; OPTIND=4 f`, where the call's own save and restore of OPTIND
		// held the prefix's 4 (#6497). Here and not in restoreVar, which
		// also takes back the prefix of an external command — a prefix the
		// shell's own parameter never saw, so `export OPTARG=pre; getopts
		// x: o -x6; OPTARG=4 printenv OPTARG` leaves a child after it handed
		// `pre`. See Runner.storeOwnParameter.
		r.releaseEnvCopy(undo[i].name)
		r.restoreVars(undo[i : i+1])
	}
}

// prefixScopedToTheCall reports whether an assignment prefix in front of this
// function writes a cell belonging to the **call** rather than to the shell.
//
// One shell spells functions two ways and scopes a prefix differently for
// each. Measured 2026-09-18 from a script file under `env -i` with a scratch
// HOME, with `s=base`, `pf() { print "[$s]"; }` and
// `function kf { print "[$s]"; }`:
//
//	                   s=5 pf   after   s+=5 kf   after
//	bash 5.3.20        [5]      base    [base5]   base
//	zsh 5.9.2          [5]      base    [base5]   base
//	ksh93u+ 2012       [5]      5       [5]       base
//
// The `after` column of the POSIX form is the axis
// AssignmentPrefixPersistsAfterAFunction already records. This is the other
// one, and the **append** is what makes it visible in the two columns whose
// prefix never persists: the body sees `base5` where the cell is the
// shell's, and `5` where the call has just made a fresh one. Which is the
// rule appendedScalar already writes down for `local a+=2`, arrived at from
// the prefix's side.
//
// The hook that follows the store goes with it. A discipline fires where the
// value is stored — see interp/prefixdiscipline.go — and `s=5 kf` fires
// nothing at all in the column that scopes it, because the cell the store
// lands in is one the call just made and nothing was watching it.
//
// Asked only where a `function`-form function is really being called with a
// prefix in front of it, so a dialect without the keyword is never asked.
func (r *Runner) prefixScopedToTheCall(fn *syntax.FuncDecl, assigns []*syntax.Assign) bool {
	if fn == nil || !fn.Keyword {
		return false
	}
	named := false
	for _, a := range assigns {
		if !a.Operand {
			named = true
			break
		}
	}
	if !named {
		return false
	}
	return r.ask(r.sem().PrefixToAKeywordFunctionIsScopedToTheCall,
		"an assignment before a `function`-form function belonging to the call")
}

// matchesSavedVar reports whether a name is in exactly the state that was
// saved for it, so that putting it back would change nothing.
func (r *Runner) matchesSavedVar(u savedVar) bool {
	value, present := r.varsLookup(u.name)
	if present != u.present || value != u.value || r.attrHas(u.name, attrRemoved) != u.removed {
		return false
	}
	// The *effective* attribute rather than the recorded tri-state: a name
	// nobody has spoken about and one recorded as not exported reach every
	// child alike, so a prefix that only wrote the second over the first has
	// changed nothing for a dialect to decide. Comparing the tri-state made
	// the un-exporting answer ask this axis on `v=9; v=9 f`, where the two
	// readings land in exactly the same place.
	if r.isExported(u.name) != u.wasExported(r) {
		return false
	}
	// The message a produced parameter's producer is holding is part of the
	// state too, and it is the only part a prefix to such a name changes:
	// comparing the four stores alone reported "nothing moved" for
	// `SECONDS=100 f` and skipped the take-back entirely, so the axis was
	// never asked and the seeding stood in every dialect (#2713).
	if assigned, spoken := r.assigned[u.name]; spoken != u.assignedSpoken || assigned != u.assigned {
		return false
	}
	a, inArray := r.arraysLookup(u.name)
	if inArray != u.inArray || !a.equal(u.array) {
		return false
	}
	m, inTable := r.assocsLookup(u.name)
	return inTable == u.inTable && m.equal(u.table)
}

// assignForm says how an assignment was written, which one dialect answers a
// readonly reassignment by.
type assignForm uint8

const (
	// assignedAnyhow is every other way a name is set: through a builtin,
	// as a prefix to a command, by `read`, by the shell itself.
	assignedAnyhow assignForm = iota
	// assignedAlone is an assignment standing as a command of its own —
	// `x=2` on a line, and not `export x=2` or `x=2 cmd`.
	assignedAlone
	// assignedByDeclaration is an assignment made through a declaration
	// utility — `export x=2`, `typeset x=2`, `readonly x=2`.
	assignedByDeclaration
	// attributeRatherThanAValue is not an assignment at all: it is a
	// declaration refused over a frozen name's **attribute**, with no value
	// anywhere in the line. Two shapes reach it and one shell words them
	// alike, which is why they are one form:
	//
	//	typeset +r x    an attribute the name may not give up — see
	//	                Semantics.ReadonlyAttributeCanBeRemoved
	//	typeset -i x    a type letter over a frozen name holding nothing —
	//	                see TypeLetterOverAFrozenNameWithNoValueIsRefused
	//
	// A form rather than a refusal of its own, because everything the
	// refusal decides it already decides the same way: the sentence is the
	// declaration's, and so is the fatality, and so is giving up nothing of
	// the enclosing line. Only which builtins name themselves differs, and
	// that is one table — see Diagnostics.ReadonlyAttributeRefusalNamesBuiltin.
	attributeRatherThanAValue
	// assignedAsTheCompoundView is not a script's assignment at all: it is
	// the store that keeps a plain `$a` answering for an array or a table
	// `a`, written by storeArray and setAssocElem after every element write.
	//
	// It exists so that every *other* form can mean what a script means by a
	// scalar store — that the name is a scalar now, whatever compound it was
	// holding, per Semantics.ScalarAssignedOverACompoundReplacesTheName. The
	// alternative was to name the callers that do mean it, which is a list
	// that grows with every construct that sets a name and had already been
	// missed by `for`, `read`, `select`, `getopts` and `${a::=x}` alike. One
	// caller is exempt and it says so; everything else is right by default.
	assignedAsTheCompoundView
	// assignedByBuiltin is a **builtin filling in its own output
	// parameter** — `getopts` writing OPTARG, OPTIND and the name it was
	// given.
	//
	// Neither of the two shapes the refusal above was written for. It is not
	// a declaration: the name was not written in the script at all. And it is
	// not a bare assignment: measured 2026-09-16, every panel shell that
	// reports the refusal runs the next command on the same line, where
	// `readonly x=1; x=2; echo one` never prints `one` in any of them. What
	// the refusal costs is decided where it happened, which for this form is
	// interp/getoptsbuiltin.go — see getoptsWrite, and
	// Semantics.ReadonlyRefusalInABuiltinIsFatal for the one shell that ends
	// the script over it (#3147).
	assignedByBuiltin
)

// declaresRatherThanAssigns reports whether the form is one a *declaration*
// utility wrote, which is the question three of refuseReadonly's answers turn
// on: the wording, the fatality, and whether the rest of the line is given up.
func (f assignForm) declaresRatherThanAssigns() bool {
	return f == assignedByDeclaration || f == attributeRatherThanAValue
}

// namesTheBuiltin reports whether the refusal's *sentence* may carry the name
// of the builtin that made the write, which is a wider set than the question
// above: a builtin filling in its own output parameter names itself where a
// dialect names one, and dash writes `getopts: OPTARG: is read only` through
// the same wording it writes `export: x: is read only` with.
//
// Separate from declaresRatherThanAssigns because the other two things that
// question decides — the fatality and whether the rest of the line is given
// up — are not this form's, and reading one answer for all three is what put
// `getopts` on the bare assignment's path to begin with.
//
// Folding assignedByBuiltin into that question instead is an **equivalent
// mutant today** and was reverted rather than kept: `getopts` reaches this
// sentence without going through refuseReadonly at all, so the other two
// answers are never asked of the form and nothing can tell the two spellings
// apart. What the separation buys is the next caller — a second builtin
// handed this form would otherwise inherit a declaration's fatality and its
// hold on the rest of the line, which are the two things measured *not* to be
// a builtin's (#3147).
func (f assignForm) namesTheBuiltin() bool {
	return f.declaresRatherThanAssigns() || f == assignedByBuiltin
}

// setVarAs sets a variable, knowing how the assignment was written.
// attributeFolded is what a name's attributes make of a value: the integer
// attribute evaluates it as an expression rather than storing the text, and
// the case attributes fold it. The second result is false where the integer
// evaluation failed and has already said so, in which case nothing is stored.
//
// Its own function because two callers need it and only one of them is an
// assignment: applying `-i` or `-u` to a name that already holds a value
// re-reads what it holds through the attribute that just arrived — see
// declareEmpty — and that is not an assignment, so it must not meet the
// readonly refusal or anything else setVarAs does around it.
func (r *Runner) attributeFolded(name, value string) (string, bool) {
	if _, ok := r.floatPrecision[name]; ok {
		// The name was declared float, so what is assigned to it is an
		// expression too — `typeset -F 3 x=1+2` is `3.000` — and the places
		// it is written in are the name's rather than the value's.
		//
		// Ahead of the integer branch and not beside it: the two attributes
		// cannot both stand, so applyAttributes takes one off when the other
		// arrives and only one of these can run. Reaching this first is what
		// makes that a statement rather than a hope.
		v, ok := r.arrivingFloatValue(name, value)
		if !ok {
			// The characters are all there is, so they are read as an
			// expression. The branch above is for an arithmetic store, which
			// hands over a rendering of a number it is still holding — and
			// that is what carries an infinity, whose rendering is a *name*
			// rather than a numeral and so is not an expression every
			// dialect reads back (#4662).
			if v, ok = r.floatValue(value); !ok {
				return "", false
			}
		}
		// The rendered text is what is *stored*, exactly as an integer
		// name's base is: `${#x}` counts the five characters of `1.500`, a
		// child is told `x=1.500`, and `typeset -p` lists it.
		value, ok = r.floatFormatted(name, v)
		if !ok {
			return "", false
		}
		// And the number it was written from is kept beside it, because the
		// letters say how a float is *written* and not what it is:
		// arithmetic reads every digit that was assigned, and a later letter
		// writes them. Recorded here and nowhere else — this is the one
		// place a float name's text is made — so the record cannot describe
		// a rendering that was never stored. See interp/floatformat.go.
		r.rememberStoredFloat(name, value, v)
	} else if r.attrHas(name, attrInteger) {
		// The name was declared integer, so what is assigned to it is an
		// expression rather than text.
		//
		// The base the text was written in is learned before it is
		// evaluated, in the dialect that learns one: `0x10` teaches the name
		// 16 and a later plain `5` then reads back as `16#5`, so it is the
		// name's base and not the assignment's. See
		// Semantics.IntegerBaseComesFromTheValueAssigned.
		r.learnIntegerBase(name, value)
		if r.unspecified {
			return "", false
		}
		v, ok := r.integerValue(value)
		if !ok {
			return "", false
		}
		// Written back out in the name's base, which is what is stored:
		// every read sees these characters and arithmetic parses them back.
		value = r.integerRenderedText(name, v)
		if r.unspecified {
			return "", false
		}
	}
	// The case attributes, folded here or on the way *out* — see
	// Semantics.CaseAttributeFoldsWhenRead, which is the whole of the
	// difference. Where the fold happens at assignment, `declare -l v;
	// v=ABC` stores `abc` and there is no way back to what was written;
	// where it happens on the read, the store keeps `ABC` and every read
	// answers `abc`.
	//
	// Under the same locale policy as the case-changing operators, which this
	// site did not follow until #2027: measured under LC_ALL=C, all three of
	// bash 5.3.15, ksh93u+ and zsh 5.9.2 answer CAFé for `declare -u s=café`
	// and we answered CAFÉ. caseChanged is the one place that narrowing is
	// decided, so the attribute cannot drift from the operator again — and
	// caseFolded is the one place the *letters* are read, so the two sites
	// cannot drift from each other either.
	// And the width the name carries learns itself from the first value,
	// whichever way the shell folds: the width becomes part of the
	// declaration — `typeset -L f=xy` lists back as `typeset -L2 f=xy` — so
	// it is settled where the value arrives and not where one is printed.
	r.widthLearned(name, value)
	if !r.caseFoldsOnRead() {
		value = r.caseFolded(name, value)
		// Under the same answer, for the same reason: a shell that folds on
		// the way in has no way back to the text the assignment carried, and
		// the two families were measured to split the same way. Only zsh has
		// the width letters today and zsh folds on the read, so this arm is
		// ready for the preset rather than exercised by one — see
		// fieldwidth.go.
		value = r.widthPadded(name, value)
	}
	return value, true
}

// caseFolded is what the case attributes make of one value: the whole of what
// `-l` and `-u` do, in one place, so that the assignment site and the read
// site cannot come to disagree about which letter wins or about the locale.
//
// A name never carries both — applyAttributes takes one off when the other
// arrives — so there is no order to decide here.
func (r *Runner) caseFolded(name, value string) string {
	if r.caseFoldHeld != "" && name == r.caseFoldHeld {
		return value
	}
	switch {
	case r.attrHas(name, attrLower):
		return r.caseChanged(value, unicode.ToLower)
	case r.attrHas(name, attrUpper):
		return r.caseChanged(value, unicode.ToUpper)
	case r.capitalized[name]:
		return r.capitalCase(value)
	}
	return value
}

// capitalCase is what `declare -c` makes of one value: the first character
// upper and **every other character lower**, which is the half that has to be
// measured rather than guessed — the letter's name suggests it only touches
// the front.
//
// Measured 2026-09-23 on GNU bash 5.3.15, `env -i PATH=/usr/bin:/bin LC_ALL=C`
// from a script file:
//
//	declare -c a="MIXED CASE"        a is `Mixed case`
//	declare -c b="mIxEd cAsE"        b is `Mixed case`
//	declare -c c="  leading spaces"  c is unchanged
//	declare -c d="9digit start"      d is unchanged
//	declare -c g="x"; g+=" MORE"     g is `X more`
//
// Rows three and four are the controls: the first *character* is what is
// uppercased, not the first letter, so a value opening with a space or a digit
// keeps its opening and has the rest folded down anyway. Row five is the one
// that says the fold is applied to the whole value on every assignment rather
// than once to what was added.
func (r *Runner) capitalCase(value string) string {
	if value == "" {
		return value
	}
	lowered := r.caseChanged(value, unicode.ToLower)
	first, width := utf8.DecodeRuneInString(lowered)
	if first == utf8.RuneError && width <= 1 {
		// A byte that is not a character of its own: nothing to change case
		// on, and folding the rest is what the other two letters would do.
		return lowered
	}
	return r.caseChanged(lowered[:width], unicode.ToUpper) + lowered[width:]
}

// caseFoldsOnRead reports whether this shell keeps what was assigned and
// folds every read of it, rather than folding once on the way in.
//
// Asked wherever a case-attributed scalar is stored or read, and nowhere
// else: a name with neither letter reads the same under both answers, so the
// question never arises for it. Measured 2026-09-12 with `env -i`, a scratch
// HOME and no startup files, over `typeset -l lo=AB`:
//
//	           $lo   typeset -p lo      typeset +l lo; $lo
//	bash 5.3   ab    declare -l lo="ab"  ab
//	ksh93u+    ab    typeset -l lo=ab    ab
//	zsh 5.9.2  ab    typeset -l lo=AB    AB
//
// The middle column is the listing #1755 is about — a shell that folds on
// the way in has no way back to the text the assignment carried, so its
// listing writes the folded value and the third column proves the store
// really holds it.
func (r *Runner) caseFoldsOnRead() bool {
	return r.sem().CaseAttributeFoldsWhenRead == Yes
}

// readAttributeFolded is a scalar on its way out of the store, presented as
// the attributes that act on the read say. The guard is the attribute rather
// than the axis, so the ordinary name — which is nearly every name — costs
// the map lookups every read already makes.
//
// Two families arrive here and they compose in this order, measured:
// `typeset -lL 4 d=ABCD` reads `abcd`, so the case fold runs and the width is
// applied to what it left. The width letters are fieldwidth.go's.
func (r *Runner) readAttributeFolded(name, value string) string {
	value = r.readCaseFolded(name, value)
	if !r.caseFoldsOnRead() {
		return value
	}
	if _, ok := r.fieldWidth[name]; ok {
		value = r.widthPadded(name, value)
	}
	return value
}

// readCaseFolded is the case half of readAttributeFolded on its own, for the
// one read that takes it without the other: what a child is told. See the
// environment loop, where the measurement is.
func (r *Runner) readCaseFolded(name, value string) string {
	if !r.attrHas(name, attrLower) && !r.attrHas(name, attrUpper) && !r.capitalized[name] {
		return value
	}
	if !r.caseFoldsOnRead() {
		return value
	}
	return r.caseFolded(name, value)
}

// appendedValue is what `+=` puts together: the value a name already holds
// and the text on the right of the operator.
//
// One spelling over two operations, and the *name* says which it is. A plain
// name joins the characters — `a=1; b=2; a+=b` is `1b` — while a name
// carrying the integer or the float attribute **adds**, because what it holds
// is a number and what is written on the right is an expression rather than
// text. Measured 2026-09-08: `typeset -i a=1; a+=2` is `3` in bash 5.3.15,
// bash 3.2.57, ksh93 and zsh 5.9.2 alike, and `typeset -F 3 a=1.5; a+=2.25`
// is `3.750` in the two that spell the float letter. Four columns with one
// answer is the core's answer and not a dialect's, so no axis is asked here —
// an axis with nothing to disagree about would be a question this shell can
// never be asked.
//
// The two sides are evaluated **apart** and never joined into one expression
// first. That is not a nicety: joining first is exactly the bug this
// replaced, where `typeset -i a=1 b=2; a+=b` built the text `1b` and only
// then tried to read it as a number, and the plain `a+=2` built `12` and
// stored a wrong number at status 0 with nothing said. The shells' own
// diagnostics say they do not join either — `typeset -i a=1; a+=2+` blames
// `2+` in all four and never mentions the `1` standing in front of it.
//
// The base is learned from the right-hand side, exactly as a plain
// assignment's value teaches it: measured in zsh 5.9.2, `typeset -i a=1;
// a+=0x10` is `16#11`, and a later plain `a=5` then reads back `16#5`, so
// what the append taught was the name's base and not that one value's.
//
// The second result is false where an evaluation failed and has already said
// so, in which case nothing is stored — attributeFolded's convention, and for
// the same reason: the failure ends the script and a half-written name would
// outlive it.
func (r *Runner) appendedValue(name, old, add string) (string, bool) {
	if putBack := r.liftForADepthJoin(name); putBack != nil {
		defer putBack()
	}
	// Which name's letters these are is the *target's* question where the
	// name is a reference — see attributedName, and the wrong number this
	// stored at status 0 before it asked.
	name = r.attributedName(name)
	_, isFloat := r.floatPrecision[name]
	switch {
	case isFloat:
		// Ahead of the integer branch for attributeFolded's reason: the two
		// attributes cannot both stand, and reaching this first is what makes
		// that a statement rather than a hope.
		//
		// The left side is the *number* the name is holding where it still
		// has one, and not the characters the letters wrote it as: measured
		// 2026-09-25 on zsh 5.9.2, `typeset -F1 f=3.14159265358979; f+=1`
		// reads `4.1` back and answers `4.1415926535897896` to `$(( f ))`, so
		// the join added to every digit and not to the one that was printed.
		lhs, ok := r.storedFloatValue(name, old)
		if !ok {
			if lhs, ok = r.floatValue(old); !ok {
				return "", false
			}
		}
		rhs, ok := r.floatValue(add)
		if !ok {
			return "", false
		}
		// Written out at its full width and deliberately not rendered in the
		// name's places here, for the reason the integer branch below gives
		// about its base: the store this is on its way to folds what it is
		// handed through attributeFolded, which renders it and records the
		// number behind the rendering. Rendering at this end would be a
		// second copy of that one — and the second copy is the one that
		// rounds, because the fold would then read the rounded characters
		// back.
		return floatWrittenInFull(lhs + rhs), true
	case r.attrHas(name, attrInteger):
		r.learnIntegerBase(name, add)
		if r.unspecified {
			return "", false
		}
		lhs, ok := r.integerNumber(old)
		if !ok {
			return "", false
		}
		rhs, ok := r.integerNumber(add)
		if !ok {
			return "", false
		}
		// Decimal, and deliberately not written out in the name's base here:
		// the store this is on its way to folds what it is handed through
		// attributeFolded like any other value, which renders it — so a
		// render at this end would be a second copy of that one, and the
		// second copy is what goes stale.
		return itoa(lhs + rhs), true
	}
	return old + add, true
}

// readonlyRefusalNamesBuiltin reports whether the running builtin puts its own
// name in this refusal of name. A plus form refused the attribute it wanted to
// remove asks a different table, because one shell answers the two shapes
// differently through the identical word — see
// Diagnostics.ReadonlyAttributeRefusalNamesBuiltin.
func (r *Runner) readonlyRefusalNamesBuiltin(form assignForm, name string) bool {
	if form != attributeRatherThanAValue && r.operandWrittenAsAnAssignment(name) {
		// An operand written as an assignment, in the column that stores
		// one ahead of the utility: the shell's store, refused by the shell,
		// whichever of the two this engine let make it. See
		// Runner.operandWrittenAsAnAssignment (#7188).
		return false
	}
	if r.rereadingAQuotedLiteral {
		// A store the builtin made while reading a value's text again as a
		// literal, which the dialect that re-reads names itself for every
		// declaration word — see Runner.arrayLiteralHiddenByQuoting. It is
		// not the table's question: the table is about the word, and the two
		// spellings of one word answer it differently, so a row per word
		// could not hold both. A dialect that does not re-read never
		// arrives here.
		return true
	}
	if form == attributeRatherThanAValue && r.diag().ReadonlyAttributeRefusalNamesBuiltin != nil {
		return r.diag().ReadonlyAttributeRefusalNamesBuiltin[r.inBuiltin]
	}
	return r.diag().ReadonlyRefusalNamesBuiltin[r.inBuiltin]
}

// reportReadonlyRefusal writes the complaint a refused assignment makes, and
// writes nothing else. What the refusal *costs* is the caller's, because it is
// not one answer: a bare assignment gives up the rest of its list, a
// declaration does not, and an assignment prefixed to a command splits by the
// kind of command that follows it — so the sentence is shared and the
// consequence is decided where the refusal happened (#1219).
func (r *Runner) reportReadonlyRefusal(name string, form assignForm, fatal bool) {
	r.reportFreezeRefusal(name, form, fatal, "")
}

// reportFreezeRefusal is reportReadonlyRefusal with the sentence replaced where
// sentence is not empty, and everything else about the report — which builtin
// is named, where, and whether the script ends — the freeze's. See
// RefuseValues.
func (r *Runner) reportFreezeRefusal(name string, form assignForm, fatal bool, sentence string) {
	// Asked of the name refused rather than of the one spoken, which is the
	// name an operand's record is kept under.
	namesBuiltin := r.readonlyRefusalNamesBuiltin(form, name)
	if r.refusalSpokenAs != "" {
		// A declaration that reached this through a name **reference**, in
		// the column that speaks of the operand the script wrote rather than
		// the cell the write would have landed in. See
		// Runner.declarationRefusalNamesTheOperand.
		name = r.refusalSpokenAs
	}
	if r.storeSpeaksBeforeTheBuiltin(form, name) {
		// Two writers on this path in the dialect measured, and the store is
		// the one that speaks first. See
		// Diagnostics.LiteralOperandRefusedAlsoSpeaksForTheStore.
		r.reportTheStoresOwnRefusal(name)
	}
	// Two arguments only where the wording asks for two: a format with no
	// explicit indexes and a spare argument becomes "%!(EXTRA …)", which is
	// what Wording's own note is about.
	msg := Wording(r.diag().ReadonlyVariable, "%s: readonly variable", name)
	if r.restrictedFreeze(name) {
		// A name restricted mode froze, in the dialect that words that apart
		// from an ordinary readonly. The refusal's status and fatality are the
		// readonly path's either way — measured in both shells — so only the
		// sentence moves here. See Runner.restrictedFreeze.
		msg = Wording(r.diag().RestrictedVariable, "%[1]s: restricted", name)
		if fatal && r.inBuiltin != "" {
			// Recorded for the status the script then ends with, which one
			// dialect takes from the builtin rather than from the refusal.
			// See Runner.restrictedRefusalStatus.
			r.restrictedRefusedOperand = name
		}
	}
	// A refusal made while the builtin was reading a value's hidden literal
	// names the builtin whatever form the store used, which is the one place
	// the form is not the question: the write is the builtin's own reading
	// of its own operand, and it reaches the store through the ordinary
	// array path. See Runner.operandHidesALiteral for the measurement.
	if r.locatedUnderACall && r.diag().ReadonlyVariableInDeclaration != "" {
		// The store ran after its builtin had returned, so the name in front
		// of the variable is the enclosing call's rather than a builtin's.
		// The same slot and the same wording: what the dialect puts there is
		// whoever was speaking, and by this point that is the function. See
		// Runner.operandLocatedUnderTheCall.
		msg = Wording(r.diag().ReadonlyVariableInDeclaration, "", name, r.inBuiltin)
	} else if (form.namesTheBuiltin() || r.rereadingAQuotedLiteral) &&
		r.diag().ReadonlyVariableInDeclaration != "" && namesBuiltin {
		wording := r.diag().ReadonlyVariableInDeclaration
		if r.inBuiltin == "read" && r.diag().ReadonlyVariableInRead != "" {
			// One dialect words `read`'s refusal apart from every other
			// builtin's, calling it a warning. See
			// Diagnostics.ReadonlyVariableInRead.
			wording = r.diag().ReadonlyVariableInRead
		}
		if r.inBuiltin == "read" && r.readRefusesTheArray && r.diag().ReadonlyVariableInReadArray != "" {
			// And words the array `read -A` fills apart again. See
			// Diagnostics.ReadonlyVariableInReadArray.
			wording = r.diag().ReadonlyVariableInReadArray
		}
		msg = Wording(wording, "", name, r.inBuiltin)
		if r.restrictedFreeze(name) {
			// A name restricted mode froze, refused by a builtin that names
			// itself: the mode's operand sentence, as for a letter below.
			// Measured 2026-10-31 on ksh93u+ from a script file, `set -r; f()
			// { typeset 'PATH=x'; }; f` is `<script>[2]: typeset: PATH:
			// restricted` (#7188).
			msg = Wording(r.diag().RestrictedOperand, "%[1]s: %[2]s: restricted", r.inBuiltin, name)
		}
	}
	// A name restricted mode froze, refused over a letter rather than a
	// value: the sentence is the mode's operand refusal, naming the builtin,
	// and the builtin keeps the location. Measured on ksh93u+, `typeset +x
	// PATH` in the mode is `<script>[2]: typeset: PATH: restricted` and
	// `readonly PATH` is `<script>[2]: readonly: PATH: restricted` (#5506).
	if speaker := r.operandSubscriptSpeaker(); speaker != "" && sentence == "" {
		// A store refused inside the subscript of a builtin's operand, in
		// the dialect that calls it the builtin's: the builtin in front of
		// the sentence and in the location, whatever that builtin's own
		// refusals look like. See
		// Diagnostics.ReadonlyRefusalInAnOperandsSubscriptNamesTheBuiltin.
		msg = Wording(r.diag().ReadonlyVariableInDeclaration, "%[2]s: %[1]s: readonly variable", name, speaker)
		namesBuiltin = true
		outer := r.inBuiltin
		r.inBuiltin = speaker
		defer func() { r.inBuiltin = outer }()
	}
	restrictedLetter := form == attributeRatherThanAValue && r.inBuiltin != "" && r.restrictedFreeze(name)
	if restrictedLetter {
		msg = Wording(r.diag().RestrictedOperand, "%[1]s: %[2]s: restricted", r.inBuiltin, name)
	}
	// The builtin has been taken for the wording above where a dialect wants
	// it, and this message does not carry it in the *location* in the dialect
	// that puts it there for everything else: zsh writes `zsh:1: read-only
	// variable: x` from inside `export`, not `zsh:export:1:`. So it is put
	// aside for the report and given back.
	//
	// Except where the dialect names the builtin for this very refusal, which
	// is the one case where it belongs in the location too: ksh93 answers
	// `set -A ro q` with `<script>[6]: set: ro: is read only` — its *builtin*
	// location — against `<script>: line 2: ro: is read only` for a plain
	// assignment to the same name. One table decides both, because a dialect
	// that puts the name in the sentence is the dialect that keeps the
	// builtin's location under it.
	//
	// And except for a name restricted mode froze, in the dialect that keeps
	// the builtin's location for that one. See
	// Diagnostics.RestrictedVariableNamesTheBuiltin.
	if sentence != "" {
		// A refused value rather than a freeze. The builtin goes in front
		// where the dialect puts it in front of a freeze's sentence:
		// `read: Illegal number: x` beside `read: y: is read only`.
		msg = sentence
		if r.inBuiltin != "" && (form.namesTheBuiltin() || r.locatedUnderACall) &&
			r.diag().ReadonlyVariableInDeclaration != "" && namesBuiltin {
			msg = r.inBuiltin + ": " + sentence
		}
	}
	keep := restrictedLetter || r.diag().RestrictedVariableNamesTheBuiltin && r.restrictedFreeze(name)
	if !namesBuiltin && !keep {
		outer := r.inBuiltin
		r.inBuiltin = ""
		defer func() { r.inBuiltin = outer }()
	}
	// Noted for the status the give-up it costs settles at. See
	// expansionstoregiveup.go.
	r.storeRefusalPending = r.storingThroughExpansion
	if fatal {
		r.fatal("%s\n", msg)
		if r.producedFreezeUnderALocalEndsAtZero(name, form) {
			r.status, r.fatalStatusSettled = 0, true
		}
		if r.posixModeEndsTheAssignmentAtTheStringsStatus(form) {
			r.takeTheCommandStringsFatalStatus()
		}
		return
	}
	r.diagf("%s\n", msg)
}

// posixModeEndsTheAssignmentAtTheStringsStatus reports whether a refusal POSIX
// mode made fatal ends the shell at the command string's own number, which
// **the form decides**: an assignment does, and a special builtin's
// declaration does not. Measured 2026-12-27 on bash 5.3.20 and 3.2.57, `-c`
// with `X` as `$0`, `set -o posix; readonly r;` in front, five runs a row,
// every run identical (#7912):
//
//	r=2, r+=2, r[1]=2, r=(2)          127
//	for r in 1; do :; done            127
//	select r in a; do break; done     127
//	: ${r=3}, echo $((r=1))           127
//	f(){ r=2; }; f, eval r=2, { r=2; }  127
//	. ./file holding r=2              127
//	export r=2, readonly r=2, unset r  1
//	(r=2); echo $?                    1, and the line after it runs
//	the first row from a script file  1, and from standard input 1
//	the first row with no posix mode  1, the line given up
//	the first row under `-i -c`       1, and the shell carries on
//
// So it is exactly Diagnostics.ExpansionFailureStatusFromCommandString's
// boundary — a function and `eval` keep it, a subshell, a file and a prompt
// do not — over the assignment's refusal, which the mode alone makes fatal
// in the one dialect with that number. A declaration refused by a special
// builtin is fatal in the mode too and keeps the ordinary 1: it is the
// builtin's failure, not a failed assignment.
func (r *Runner) posixModeEndsTheAssignmentAtTheStringsStatus(form assignForm) bool {
	return r.posixMode && !form.declaresRatherThanAssigns()
}

// producedFreezeUnderALocalEndsAtZero reports a fatal refusal whose status is
// 0 rather than the dialect's fatal one: a declaration that made the name the
// running call's own local, written over a frozen parameter the shell
// produces, with a value.
//
// Measured 2026-10-03 on zsh 5.9.2, `-c`:
//
//	f() { local PPID=5; }; f; echo after     `f: read-only variable: PPID`,
//	                                         nothing after it, exit 0
//	f() { local -i PPID=5; }; f              the same, 0
//	f() { readonly PPID=5; }; f              the same, 0 — readonly is a
//	                                         local-making typeset there
//	f() { false; local ARGC=5; }; f          0, whatever stood in $? before
//	f() { export PPID=5; }; f                1 — export makes no local
//	f() { local -r q=1; local q=2; }; f      1 — a name the script froze
//	typeset PPID=5                           1 — no call, no local
//
// Every 0 above is a `-c` string's. The first row from a script file, or fed
// on standard input, ends at 1.
//
// So it is the shadow over a produced parameter, and not the freeze or the
// function, that the status follows. See
// Semantics.ProducedFreezeUnderALocalEndsAtZero.
func (r *Runner) producedFreezeUnderALocalEndsAtZero(name string, form assignForm) bool {
	// The shadow is the call's own and what it shadowed was frozen: the one
	// shape the rows above share. A script's own freeze never reaches here
	// through a local — `readonly r=1; f(){ local r=5; }` is taken there —
	// so a frozen outer binding under a fresh local is the shell's.
	//
	// And the write is the declaration's own: a bare `ARGC=3` after a
	// valueless `typeset ARGC` is refused at 1 in the same shell.
	//
	// And only a `-c` string: the same lines from a script file or standard
	// input end at 1, measured the same day.
	if r.Route != RouteCommandString || form == assignedAlone ||
		!r.localInTheInnermostScope(name) || !r.outerBindingWasFrozen(name) {
		return false
	}
	return r.ask(r.sem().ProducedFreezeUnderALocalEndsAtZero,
		"a local's refused value over a produced frozen parameter ending the shell at 0")
}

// refuseReadonly reports whether an assignment to a frozen name is refused,
// having said so and having decided what the refusal does to the script.
//
// Taken out of setVarAs because an array is not stored through it. An element
// write, a whole-array literal and a compound append each reach a store of
// their own, and every one of them was taking the write: the refusal was only
// ever consulted on the path a scalar takes. The indexed spellings *looked*
// guarded, because storeArray keeps the scalar view in step and that call does
// go through setVarAs — so the complaint printed after the element had already
// been written. `declare -a A=(x y); readonly A; A[0]=z` said `A: readonly
// variable` and left `z` in the array; the associative spelling has no scalar
// view to keep in step, so it said nothing at all and reported 0.
//
// One rule reached from a second place rather than a second rule: the wording
// is the same, and so is every answer about what the refusal costs — see the
// ReadonlyReassignment axes below.
func (r *Runner) refuseReadonly(name string, form assignForm) bool {
	if r.refusePrivateWrite(name) {
		// A name an enclosing call declared private over nothing, which this
		// frame can see the shape of and may not write. Ahead of the freeze,
		// because the two are different refusals with different wordings and
		// a name can be neither, either or both — and this gate is the one
		// every route to a stored name already comes through. See
		// interp/privatescope.go.
		return true
	}
	if !r.freezeRefuses(name, form) {
		return false
	}
	// What the refusal leaves behind, which is not nothing in every column.
	// See interp/refusedstoretrace.go.
	r.refusedArithStoreSetsTheArray(name)
	// Fatal everywhere but bash, measured with a plain assignment in a
	// script — which is the contaminated-probe case oracle.md records.
	//
	// The invocation route has nothing to do with it, which took a full
	// route-by-separator square to see: `bash -c 'readonly x=1; x=2; echo
	// after'` stops and exits 1, and so does the same one-line program from
	// a *file*; the same three commands on three lines print `after` and exit
	// 0 by **both** routes. What ends is the command list, which is
	// controlAbandon below. The field that used to be read here was measured
	// from the two cells on the diagonal of that square — `-c` with a `;`
	// against a file with newlines — which varied two things at once and is
	// confirmatory for either reading (#1182).
	return r.refuseAsAFreezeWould(name, form, "")
}

// freezeRefuses reports whether the freeze on name refuses a write of this
// form, without saying so: the half of refuseReadonly that decides, for the
// caller that has expansions to perform before the refusal is reported. See
// interp/frozenorder.go.
func (r *Runner) freezeRefuses(name string, form assignForm) bool {
	if !r.nameIsFrozen(name) {
		return false
	}
	if name == r.retypingFrozen {
		// A frozen scalar being replaced by a declaration's array literal,
		// which the dialect has already allowed at the top of assign. See
		// Runner.retypingFrozen.
		return false
	}
	if r.leavingACountedSlot {
		// A counted slot, which stores no value. See Runner.storeSlotted.
		return false
	}
	if r.mirroring {
		// A write that is a tie's own **mirror**, which the freeze does not
		// refuse: what is frozen is the name a script writes, and the other
		// half following it is the pair working rather than an assignment.
		//
		// Measured 2026-09-26 on zsh 5.9.2, `-f` from a script file, in both
		// directions and with the control on each:
		//
		//	typeset -ar arr=(1 2); typeset -T SS arr
		//	                       taken at 0, and `arr` is left empty
		//	SS=q:r                 `arr` is `q r`, through the freeze
		//	arr=(x y)              read-only variable: arr, and fatal
		//	arr+=(z)               the same
		//
		//	typeset -T S1 s1; typeset -r S1
		//	s1=(x y)               `$S1` is `x:y`, through the freeze
		//	S1=direct              read-only variable: S1, and fatal
		//
		// The two refusals are the controls that say the freeze is real and
		// that this is about the route rather than about the name. The
		// *scalar* half of the tie declaration is refused, and by the check
		// declareTie makes itself before any of this: `typeset -r S=v;
		// typeset -T S s` is `read-only variable: S` and the script is over
		// (#4503, #4767).
		return false
	}
	if form == assignedAsTheCompoundView && r.freezeSurvivesAShadow(name) {
		// The empty a valueless declaration writes, over a produced
		// parameter whose freeze the shadow did *not* displace. Measured:
		// `f(){ local ARGC; print $ARGC }` is `0` in zsh and the outer value
		// is intact, where `f(){ local ARGC=5; … }` is refused — so the
		// declaration is taken and only a *value* is refused, and a letter
		// is not a value either (`local -i ARGC` is `0` there too).
		//
		// This form and no other, which is what keeps the refusal on the
		// line after: `f(){ local ARGC; ARGC=5 }` writes through
		// assignedAlone and is `read-only variable: ARGC` in both shells.
		// See freezeSurvivesAShadow, where the six rows are.
		return false
	}
	return true
}

// refuseAsAFreezeWould is the second half of refuseReadonly: the name is
// refused, and this says so and settles what that costs. sentence replaces
// the freeze's own where it is not empty — see RefuseValues, the one caller
// that refuses a name that is not frozen.
func (r *Runner) refuseAsAFreezeWould(name string, form assignForm, sentence string) bool {
	if (form == assignedAnyhow || form == assignedAsTheCompoundView) && (r.inBuiltin != "" || r.arithCommand > 0) {
		return r.refuseReadonlyInACommand(name, sentence)
	}
	fatal := r.sem().ReadonlyReassignmentFatal
	if form.declaresRatherThanAssigns() {
		// A second answer, and a different set of shells: `export x=2` stops
		// dash, ksh93 and zsh, and bash reports it and carries on — by both
		// invocation routes.
		fatal = r.sem().ReadonlyReassignmentByDeclarationFatal
		if r.IsSpecialBuiltinHere(r.inBuiltin) {
			// Except where the declaration utility is a *special* builtin —
			// see Semantics.ReadonlyReassignmentBySpecialBuiltinFatal.
			fatal = r.sem().ReadonlyReassignmentBySpecialBuiltinFatal
		}
	}
	if r.storingTheSelectName && fatal == Yes && r.ask(r.sem().SelectRefusedStoreEndsOnlyTheLoop,
		"a select loop's refused store ending only the loop") {
		// The loop's store forgiven where the assignment is not. See
		// Semantics.SelectRefusedStoreEndsOnlyTheLoop.
		fatal = No
	}
	if r.storingTheSelectName && fatal == Yes && r.ask(r.sem().SelectRefusedStoreKeepsTheStatus,
		"a select loop's refused store keeping the status") {
		// The shell ends on the status the loop found, a script file turning
		// a 0 into 1. See Semantics.SelectRefusedStoreKeepsTheStatus.
		saved := r.failedExpansionStatus
		r.failedExpansionStatus = failedExpansionKeepsTheStatus
		refused := r.refuseWithASentence(name, form, fatal, sentence)
		r.failedExpansionStatus = saved
		r.selectStoreKeptTheStatus = true
		return refused
	}
	return r.refuseWithASentence(name, form, fatal, sentence)
}

// refuseWithTheReadonlySentence writes the refusal a frozen name earns and
// settles what it costs, having been told which of the fatality answers above
// applies.
//
// Taken out of refuseReadonly for the one caller that reaches this without
// consulting attrReadonly at all: a produced table whose **elements** are frozen
// refuses with this sentence under the key's name rather than the parameter's,
// and every other thing about the refusal — the wording, the status, the line
// it gives up — is this one. See Runner.MarkProducedTableFrozenByKey.
func (r *Runner) refuseWithTheReadonlySentence(name string, form assignForm, fatal Answer) bool {
	return r.refuseWithASentence(name, form, fatal, "")
}

// refuseWithASentence is refuseWithTheReadonlySentence with the sentence
// replaced where sentence is not empty. See RefuseValues.
func (r *Runner) refuseWithASentence(name string, form assignForm, fatal Answer, sentence string) bool {
	if r.ask(fatal, "a readonly reassignment being fatal") {
		r.reportFreezeRefusal(name, form, true, sentence)
		if form == assignedByDeclaration && r.throughCommandWord && r.pendingFileError() &&
			r.operandWrittenAsAnAssignment(name) {
			// A declaration's value refused under the builtin `command`
			// named, which one dialect keeps fatal through the word. Only
			// marked here; asked where the word would take it. See
			// Runner.frozenOperandOutlivesTheWord.
			//
			// Only an operand written as an assignment word: one the utility
			// reads itself is the builtin's own and the word takes it.
			// Measured 2026-12-02 on ksh93u+ from a script file and under
			// `-c`, after `readonly b=1`: `command typeset b=7`, `command
			// typeset b+=7` and `command readonly b=7` end the script;
			// `command typeset "b=7"`, `command typeset -n "b=x"`, `command
			// export "b=7"`, `x=b=7; command typeset $x` and `command command
			// typeset "b=7"` each report and carry on at 1 (#7485).
			r.frozenOperandOutlivesTheWord = true
		}
		return true
	}
	r.reportFreezeRefusal(name, form, false, sentence)
	r.status, r.assignFailed = 1, true
	if r.evaluatingASubscript() {
		// A store refused inside a subscript's own expression is the
		// subscript's failure, and gives up what a bad subscript does. See
		// Runner.evaluatingASubscript (#7193).
		r.badSubscript = true
		r.giveUpForABadSubscript()
		return true
	}
	// Reported and not fatal, and the shell still gives up what it was
	// running: `readonly r=1; r=2; echo one` never prints `one`, and the line
	// after it runs. Measured in every shape that encloses a statement — a
	// loop, a function body, an `if`, a group, a subshell.
	//
	// A *declaration* does not give anything up. `export x=2`, `declare x=2`
	// and `readonly x=2` against a readonly name all report and run the next
	// command on the same line, which is the tell that this is about a bare
	// assignment failing rather than about the refusal.
	if r.storingTheLoopName {
		// A `for` loop's own store gives up the loop and nothing else. See
		// Runner.setLoopNameOrStop.
		r.loopNameRefused = true
		return true
	}
	if !form.declaresRatherThanAssigns() {
		r.abandonTheCommand()
	}
	return true
}

// refuseReadonlyInACommand is the refusal of a write a **command** made to a
// name it was handed — `printf -v x`, `mapfile x`, `let x=2`, `cd` updating
// OLDPWD, and `(( x = 2 ))` — rather than one the script wrote as an
// assignment.
//
// Two differences from an assignment's, and both measured 2026-09-16 from
// script files, one construct per line with an `echo` behind it on the same
// line:
//
//	                       bash 5.3.20       bash -o posix   zsh 5.9.2        ksh93u+
//	x=2                    line given up     script ends     script ends      script ends
//	printf -v x hi         same line runs    same line runs  script ends      no -v
//	let x=2                same line runs    same line runs  status 1, runs   status 1, runs
//	(( x = 2 ))            same line runs    same line runs  status 2, runs   script ends
//
// So nothing about the *line* is given up, and the status is the command's
// failure — 1 from a builtin in all three, and the arithmetic command's own
// failure status from `(( ))`, which is 2 in zsh exactly as a division by zero
// is. What ends the script is a question per kind of command: a builtin's is
// Semantics.ReadonlyRefusalInABuiltinIsFatal, which `read` and `getopts`
// already ask, and the arithmetic command's is ArithCommandErrorIsFatal,
// which a failed evaluation already asks. This path used to take the
// assignment's answers, so bash gave up the line after `printf -v` and bash
// in POSIX mode ended the script there.
func (r *Runner) refuseReadonlyInACommand(name, sentence string) bool {
	r.refusedInACommand = true
	if r.arithCommand > 0 && r.inBuiltin == "" {
		// The command reports and decides in arithCmd, through the same
		// door an evaluation error goes through.
		r.reportFreezeRefusal(name, assignedAnyhow, false, sentence)
		return true
	}
	if r.inBuiltin == "let" {
		// `let` is the one builtin the axis below does not reach, and it is
		// unanimous rather than a fourth answer: measured 2026-09-18 over a
		// script file under `env -i PATH=/usr/bin:/bin` with
		// `readonly x=1; let x=2; echo after $?`, every column that has the
		// builtin reports and runs the next line — zsh 5.9.2 at 1, ksh93u+
		// at 1, bash 5.3.20 at 1, bash under argv[0] `sh` at 1, bash 3.2.57
		// at 0.
		//
		// It is not the arithmetic command's answer either, which is what
		// made this worth a branch rather than a reuse: ksh93 ends the script
		// for `readonly x=1; (( x = 2 ))` and does not for the same write
		// through `let`. So the builtin's own reading is neither axis's, and
		// the one thing the panel agrees on is that it is not fatal (#3470).
		//
		// **assignedByBuiltin rather than assignedAnyhow**, which decides
		// the sentence and not the cost: the write is one the *builtin*
		// made, so a dialect that names the builtin in this refusal names
		// this one. Measured 2026-09-18 on ksh93u+, `readonly x=1; let x=2`
		// is `<file>[2]: let: x: is read only`, where the two sentences
		// around it — that builtin's own divide-by-zero and the same
		// refusal raised from `read` — already carry the name and the
		// builtin's location, and `(( x=2 ))` on the next line carries
		// neither. The fatality is the `false` beside it, which stays
		// #3470's answer (#3568).
		r.reportFreezeRefusal(name, assignedByBuiltin, false, sentence)
		r.status = 1
		return true
	}
	fatal := r.ask(r.sem().ReadonlyRefusalInABuiltinIsFatal,
		"a builtin's refused write to its own output parameter ending the script")
	r.reportFreezeRefusal(name, assignedAnyhow, fatal, sentence)
	if !fatal {
		r.status = 1
	}
	return true
}

// assignmentLandsOn is **where an assignment's value lands** rather than what
// was written: a reference is followed to the name it points at, and a
// reference that points nowhere — or at an *element* — is its own answer.
//
// Two questions ask it and both are the same question. A plain assignment's
// **freeze** is asked about the name the write arrives at, which is what this
// was written for. A call's **assignment prefix** makes its entry on that same
// name — the save, the fresh cell, the export attribute and the take-back all
// belong to it — which is interp/namerefprefix.go, and folded in here rather
// than restated there so the two cannot drift apart.
//
// A reference and what it points at are frozen separately, and only the
// second one can refuse a write through it: measured 2026-09-16 on bash
// 5.3.20, `v=1; declare -rn r=v; r=5` is a silent 0 leaving `v` at 5, where
// `v=1; readonly v; declare -n r=v; r=5` is `v: readonly variable` and gives
// up the rest of the line. Both the name consulted and the name in the
// sentence are the **target**. This shell asked about the reference, so a
// frozen reference made every write through it a refusal the shell being
// modeled does not make.
//
// The store below already resolves the reference before its own
// refuseReadonly, so this is the one check that was reading the wrong name —
// and it is here rather than in the store because a refused assignment gives
// up the rest of the line and the store is past that point.
//
// A reference aimed at an **element** keeps the name it was written with: the
// base array's freeze is what refuses `declare -n e=ra[0]; e=7`, and both
// shells name the array in it — a route storeThroughNamerefElement already
// takes.
// frozenNameOfAnUnset is the name whose freeze can refuse an `unset`, which is
// **where the unset lands** rather than what the script wrote.
//
// The same rule assignmentLandsOn states for a write, and it was
// missing from the other half: the store followed a reference for the *delete*
// while the refusal above was asked against the written name, so the two read
// different names and both directions were wrong. Measured 2026-09-17 on bash
// 5.3.20, script files under `env -i`:
//
//	x=1; declare -rn RO=x; unset RO
//	  there: 0, `x` gone, `RO` still a frozen reference
//	  here:  `unset: RO: cannot unset: readonly variable`, `x` kept
//
//	y=1; readonly y; declare -n RT=y; unset RT
//	  there: `unset: y: cannot unset: readonly variable`, `y` kept
//	  here:  0, and a frozen variable removed
//
// A **subscripted** operand keeps its base, and that is the reason for the
// second argument rather than a tidiness: `unset r[0]` names the array the
// brackets index, and a reference standing in front of that base is a
// different question nobody has measured.
//
// A reference aimed at an *element* never arrives here as a reference — the
// unset loop has already rewritten it to the element, so the base this sees is
// the array — and `unset -n` never arrives at all, because the letter names
// the reference and its own freeze is asked in that branch.
func (r *Runner) frozenNameOfAnUnset(name string, subscripted bool) string {
	if subscripted {
		return name
	}
	if target, aimed := r.namerefTarget(name); aimed && isNameLike(target) {
		return target
	}
	return name
}

func (r *Runner) assignmentLandsOn(name string) string {
	target, aimed := r.namerefTarget(name)
	if !aimed {
		return name
	}
	if _, _, element := r.indirectElement(target); element {
		return name
	}
	return target
}

func (r *Runner) setVarAs(name, value string, form assignForm) {
	// Every store but the one that holds it refreshes the copy a child is
	// handed, so the held copy goes first. See Runner.getoptsFillOwnParameter.
	r.releaseEnvCopy(name)
	if name == "0" && r.namesAPosition(name) {
		// `$0` is a value the frame carries, not a parameter in the table,
		// and a declaration's store reaches it as `0=x` does — `local`'s
		// through setVar, the other words' through this form. Measured
		// 2026-10-16 on zsh 5.9.2: `typeset 0=x`, `export 0=x`, `readonly
		// 0=x` and `typeset -g 0=x` all set `$0`, and inside a function
		// `local 0=x` and `typeset -g 0=x` alike leave `$0` at `x` there and
		// back at the shell's name after the return — the frame's lifetime.
		// They stored into a table entry `$0` never reads (#6809).
		r.storeDollarZero(value)
		return
	}
	if form == assignedByDeclaration {
		// `set -a` reaches a declaration utility's assignment as much as a
		// plain one's — measured, and it was missing: see
		// Runner.markForAllexport. Here rather than at the five stores a
		// declaration can reach, which is exactly how one of them came to be
		// the only spelling that got it right.
		r.markForAllexport(name)
	}
	// A write inside a namespace body always makes a member, which is the half
	// of the region that keeps `x=IN` from leaving it. Ahead of the reference
	// handling, for the reason storedValue's copy of this is.
	name = r.namespaceWriteName(name)
	// A write **through** a reference with nothing to point at, where the
	// name written is one of its members. Ahead of the member path below,
	// which would hand back the name as written and store under it — and
	// only for a member path, because a plain `u=5` *aims* the reference
	// rather than writing through it, which is namerefAssignmentTarget's
	// job further down. See Diagnostics.NamerefUnaimedUse.
	// Not where the dotted name is the reference itself, which a namespace
	// body's `typeset -n r; r=x` makes of `.ns.r`: that aims it (#8042).
	if strings.Contains(name, memberSep) && !r.isNameref(name) {
		if aimless, unaimed := r.unaimedReferenceBase(name); unaimed {
			r.refuseUnaimedReference(aimless, "")
			r.fatalQuiet()
			return
		}
	}
	// The write half of the member path above, and in the same place relative
	// to the reference handling that storedValue puts it.
	name = r.compoundMemberThroughAReference(name)
	if r.storingSelfNameref == name { //nolint:revive // empty-block: the chain's documented no-op case
		// A write through a self-aimed reference is **already landing**, and
		// this is the store it borrowed doing its own bookkeeping — see
		// Runner.selfNamerefStoreOverACompound. Every reference rule below
		// has had its turn for this write: walking the reference again would
		// warn about the cycle a second time and divert the value away from
		// the cell the borrowed rule put it in.
	} else if r.selfNameref(name) {
		// The write half of the read above: a reference aimed at its own
		// name lands on the global cell. Ahead of namerefAssignmentTarget,
		// which would read the walk's `not aimed` as an invitation to
		// re-point the reference at the text being assigned — the rule for a
		// reference that points nowhere, and the wrong one for this shape.
		r.selfNamerefAssignment(name, value, form)
		return
	} else if target, write := r.namerefAssignmentTarget(name, value, form); !write {
		// The value **aimed** the reference rather than being written
		// through it, which is what a reference with nothing to point at
		// does with its first assignment. See interp/nameref.go.
		return
	} else if target != name {
		if base, sub, element := r.indirectElement(target); element {
			r.storeThroughNamerefElement(base, sub, value, form)
			return
		}
		if r.chainEndsAtAnOutwardSelfReference(target) {
			// See Semantics.WriteThroughAReferenceToASelfReferenceReachesTheShellsOwnName.
			r.selfNamerefAssignment(target, value, form)
			return
		}
		name = target
	}
	// The name is the one this write lands on from here, and nothing has
	// moved yet. See Runner.watchHiddenKinds.
	r.noteHiddenWrite(name)
	if r.refuseReadonly(name, form) {
		return
	}
	if r.refuseTheValue(name, value, form) {
		// A value this name does not take, refused on the freeze's route.
		// See RefuseValues.
		return
	}
	if !r.scopeWarningsAreOff() && !form.declaresRatherThanAssigns() &&
		form != assignedAsTheCompoundView {
		// The two opt-in scope lints, before the store rather than after it:
		// both questions are about the state this assignment found. The
		// compound view is exempt because it is not a script's assignment at
		// all — it is the store that keeps `$a` answering for an array a,
		// whose own write has already been through here. See
		// interp/scopewarnings.go.
		r.warnAboutTheScope(name, scopeWarningScalar)
	}
	// A `.set` discipline sees the value on its way in and may replace it —
	// `function s.set { .sh.value="<${.sh.value}>"; }; s=first` stores
	// `<first>`. Here rather than at the assignment statement because every
	// way of writing a scalar has to agree: measured, `typeset v=x`, `read
	// v` and `for v in a b` all fire it, and each of those reaches this
	// store without going through Runner.assign at all.
	//
	// After the readonly refusal, so a write the shell will not take does
	// not run a hook about it. See interp/discipline.go.
	if v, ran := r.disciplineWrite(name, disciplineSet, "", value); ran {
		value = v
	}
	// A name holding an array or a table is not a name a scalar simply lands
	// on — see scalarOverCompound, which either takes the write or takes the
	// compound away so that the store below is the whole of the name.
	if r.scalarOverCompound(name, value, form) {
		return
	}
	// A member of a namespace a declaration in this scope shadowed belongs
	// to the call, and is made local before it is written rather than after.
	// See compoundlocal.go, which hangs off the same five stores.
	r.localizeMemberWrite(name)
	// And a name holding a *compound variable* keeps none of it: the scalar
	// replaces the whole tree. See compoundVariableRetyped for the five
	// stores this is one of, and why it is five rather than one.
	r.compoundVariableRetyped(name)
	if !r.viewIsAlreadyFolded {
		// The compound view of an array that *has* elements is written from
		// text this name's attributes have already folded — see storeArray,
		// which folds every element and then writes the lowest one here — so
		// folding it again is a second evaluation of the same characters. It
		// is invisible where the attribute succeeds and a duplicated
		// complaint where it does not: `typeset -i a; a[0]=/x/y.z` wrote the
		// arithmetic refusal twice where ksh93 writes it once (#2818).
		//
		// An *empty* array is not that case and does not set the flag: there
		// are no elements to have been folded, and the view's own fold is
		// what makes `integer k` read back as `0`.
		var ok bool
		if value, ok = r.attributeFolded(name, value); !ok {
			return
		}
	}
	// And the unique attribute on the scalar half of a tie, which is not a
	// fold of the value's characters but of the fields the separator names —
	// so it is here rather than in attributeFolded, whose other caller writes
	// the cell by hand and would leave the array half holding the old fields.
	// See interp/tiedunique.go.
	value = r.tiedUniqueFold(name, value)
	r.endProducerUnsetEnded(name)
	if write, ok := r.registeredArrayWriter(name); ok {
		if _, record := r.pipelineStatuses(name); record {
			// A scalar written to the pipeline record is a record of one,
			// in the dialect whose name for it takes a write: measured on
			// zsh 5.9.2, `true|false; pipestatus=5` reads back `5` (#6088).
			r.nameIsBack(name)
			write(r, []string{value})
			return
		}
	}
	if _, dynamic := r.producersLookup(name); dynamic {
		// Assigning a produced parameter is a message to its producer rather
		// than a replacement for it.
		if r.assigned == nil {
			r.assigned = map[string]string{}
		}
		// The producer is told the number, not the text a declared base
		// rendered it as: `typeset -i16 SECONDS; SECONDS=20` counts from 20
		// and reads `16#14` in zsh 5.9.2 and ksh93u+, where the rendered
		// text read back as no number at all and counted from 0 (#6758).
		value = r.producedNumberOfRendered(name, value)
		if name == "SECONDS" {
			// The assignment restarts the clock: see secondsBaseOf.
			value = r.secondsBaseOf(value)
		}
		r.assigned[name] = value
		r.attrClear(name, attrRemoved)
		if name == "_" {
			// A *write* to `$_`, which is a value a script may read back in
			// the dialects that do not stamp the name before every command.
			// The producer decides whether it is visible; this is the record
			// that it happened, and the stamp is what takes it off again.
			// See interp/underscoreframe.go.
			r.underscoreWritten = true
		}
		// And where the producer has a writer, the message is delivered
		// rather than merely left for it to find. The two are not
		// alternatives: SECONDS reads what was assigned the next time it is
		// asked, and a parameter whose assignment *does* something has to act
		// now — see SetDynamicWriter.
		if write, ok := r.dynamicWriters[name]; ok {
			write(r, value)
		}
		return
	}
	if name == "OPTIND" {
		// Noted rather than compared: see optindAssigned.
		r.optindAssigned = true
		// And the script's number is the position in every column, so a
		// replacement of the parameters before it is no longer a question.
		r.optScanInDoubt = false
		if r.inBuiltin != "getopts" {
			// And the script's own number is an ordinary integer's, which
			// lists without the 0. See Runner.optindDeclaredAsTheCursor.
			if sc := r.optindCursorScope(); sc != nil {
				sc.optindListsBaseZero = false
			}
		}
	}
	// The locale the variables named until now is settled before the new
	// value replaces it, so a name that will not load falls back to that one
	// and not to whatever was settled last. See interp/localeloaded.go.
	r.settleCtypeBeforeChanging(name)
	if name == "PATH" {
		// A new PATH makes every remembered answer a guess about a search
		// nobody has run. Unanimous — bash 5.3.15, zsh 5.9.2, ksh93 and dash
		// all answer an empty table after `ls >/dev/null; PATH=$PATH; hash`,
		// and all four keep it after a bare `export PATH`, which is the
		// control: it is the assignment that empties the table and not the
		// mention.
		r.forgetEveryHashedCommand()
	}
	// The parameter that takes names out of a pathname expansion starts
	// where it is assigned rather than where it has a value, and the
	// hidden-name switch a non-null value writes goes with it. See
	// interp/ignorednames.go.
	r.ignoredNamesAssigned(name, value)
	// An assignment gives the name a value of its own, whatever a
	// declaration had left there. declareEmpty records the flag *after*
	// calling here, which is what lets one function do both.
	r.attrClear(name, attrDeclaredEmpty)
	// Read before the removal mark is cleared, which is what it turns on.
	// See interp/tieorphan.go (#6838).
	revives := r.orphanedArrayHalfComesBack(name)
	r.nameIsBack(name)
	if revives {
		r.reviveTheArrayHalf(name)
	}
	if r.storeIntoSelectedFrame(name, value) {
		// The write belongs to a frame this shell is not standing in, so it
		// goes into that frame's cell rather than the live one — and nothing
		// below applies, because the name the shell can see here has not
		// changed. See interp/framescope.go.
		return
	}
	if guard, ok := r.registeredGuard(name); ok && !r.declaringWithoutAValue {
		if msg, refused := guard(r, value); refused {
			// The assignment would change something outside the shell and
			// the change was refused, which ends the shell. See
			// Runner.SetAssignmentGuard. Named as the assignment's and not a
			// declaration builtin's: `local UID=5` is `g: failed …` in zsh
			// 5.9.2, with no `local` in it.
			speaker := r.inBuiltin
			r.inBuiltin = ""
			r.fatal("%s\n", msg)
			r.inBuiltin = speaker
			return
		}
	}
	r.varsPut(name, value)
	// And the other half of a tie, if this name is one. After the store, so
	// that the mirror's own read of this name sees the new value.
	r.mirrorScalarToArray(name, value)
	// And the message for a name whose assignment does something. After the
	// store, so that an action reading the name back sees what was written.
	if act, ok := r.registeredAction(name); ok {
		act(r, value)
	}
}

// markForAllexport marks a name for the environment where `set -a` is on.
//
// One helper rather than the marking written at each store, which is how the
// declaration utilities came to miss it: measured on bash 5.3.20, `set -a;
// typeset F=x` lists `declare -x F="x"` and this shell listed `declare -- F`,
// so a script that exported through `set -a` and assigned through `typeset`
// handed its children nothing (#4163).
//
// What is marked is measured and is narrower than "every store". A **compound**
// is not: `set -a; declare -a A=(1)` is `declare -a A=([0]="1")` in bash with no
// `x` on it, and neither a table nor an array literal earns one.
//
// It is called from the sites that store, rather than from setVarAs, because
// not every store is one every shell marks — and the ones that are not ask an
// axis instead: an expansion's or arithmetic's (markAnExpansionsStoreForAllexport),
// a loop's or `getopts`'s name and a `{fd}` redirection's
// (markAFilledNameForAllexport), and OPTARG and OPTIND as `getopts` writes them
// (markGetoptsOwnForAllexport). This one is for the stores the whole panel
// marks: an assignment, a declaration, and a builtin's output operand — `read`,
// `printf -v`, `wait -p` — which ksh93 marks too where it marks none of the
// others (#6462).
func (r *Runner) markForAllexport(name string) {
	if !r.allexport {
		return
	}
	r.markExportedByAllexport(name)
}

// markCompoundForAllexport is the same mark for an array or a table, in the
// one shell whose option reaches them — see Semantics.AllexportMarksACompound.
// Read rather than asked: it is reached from every store of a compound, and
// the base's No is the answer of every shell that has not said otherwise.
func (r *Runner) markCompoundForAllexport(name string) {
	if !r.allexport || r.sem().AllexportMarksACompound != Yes {
		return
	}
	r.markExportedByAllexport(name)
}

// markAnExpansionsStoreForAllexport is markForAllexport for a name an
// expansion or an arithmetic expression assigned — see
// Semantics.AllexportMarksAnExpansionsAssignment. The option is read first, so
// a script that never says `set -a` is asked nothing.
//
// A name that holds an array or a table after the store was written through
// as an element, which is a compound's store and has been marked, or not, by
// markCompoundForAllexport already: `a=(1 2); set -a; (( a = 5 ))` writes
// element 0 in bash 5.3.20 and lists `declare -a` with no `x`.
func (r *Runner) markAnExpansionsStoreForAllexport(name string) {
	if r.arrayDeclared(name) || r.assocDeclared(name) {
		return
	}
	r.markWhereTheAxisSays(name, r.sem().AllexportMarksAnExpansionsAssignment,
		"`set -a` exporting a name an expansion or arithmetic assigns")
}

// markAFilledNameForAllexport is markForAllexport for a name the shell fills
// while running a construct — the `for` and `select` variable, `getopts`'s
// name operand, a `{fd}` redirection's name. See
// Semantics.AllexportMarksALoopOrGetoptsName.
//
// Unlike an expansion's store, a name holding an array is marked here: `a=(1
// 2); set -a; for a in 5; do :; done` lists `declare -ax` in bash 5.3.20, and
// so does the same over `getopts x a -x`, as a bare `a=7` does.
func (r *Runner) markAFilledNameForAllexport(name string) {
	r.markWhereTheAxisSays(name, r.sem().AllexportMarksALoopOrGetoptsName,
		"`set -a` exporting a name a loop, `getopts` or a `{fd}` redirection fills")
}

// markGetoptsOwnForAllexport is markForAllexport for OPTARG and OPTIND as
// `getopts` writes them. See Semantics.AllexportMarksGetoptsOwnParameters.
func (r *Runner) markGetoptsOwnForAllexport(name string) {
	r.markWhereTheAxisSays(name, r.sem().AllexportMarksGetoptsOwnParameters,
		"`set -a` exporting OPTARG and OPTIND as `getopts` writes them")
}

// nothingStandsUnder reports, where `set -a` is on, whether a declaration with
// no value is about to bring name into being rather than name one already
// there. Asked just before declareEmpty.
//
// fresh is a local this line's shadow has just made, which is a new binding
// whatever the cell still shows: the shadow saves the outer value without
// emptying the cell, and declareEmpty is what decides what the local starts
// as. zsh 5.9.2 marks `x=1; set -a; f() { local x; }` as it marks a local
// with nothing outside it. Otherwise the name is new where nothing holds a
// value under it and no earlier declaration has recorded it: `x=1; set -a;
// declare x` is left alone in bash 5.3.20 and zsh alike.
//
// Without `set -a` it answers false and reads nothing, which keeps it off the
// common path.
func (r *Runner) nothingStandsUnder(name string, fresh bool) bool {
	if !r.allexport {
		return false
	}
	if fresh {
		return true
	}
	return !r.declaredNameHolds(name) &&
		!r.attrHas(name, attrDeclaredHoldingNothing) && !r.attrHas(name, attrDeclaredEmpty)
}

// markADeclaredNameForAllexport is markForAllexport for a scalar a
// declaration with no value has just brought into being — see
// Semantics.AllexportMarksAGlobalDeclaredWithoutAValue and
// AllexportMarksALocalDeclaredWithoutAValue, which local chooses between.
// born is nothingStandsUnder's answer from before the declaration.
//
// Asked after declareEmpty rather than before it, because that is what
// decides whether the binding ended up holding anything of its own: a local
// that starts as the outer binding (Runner.MarkLocalKeepsTheOuterValue) or
// takes an assignment prefix's value is holding a value it did not bring
// into being, and dash's `x=1; set -a; f() { local x; }` tells a child
// nothing about `x`. zsh's declared empty is not a value of its own either,
// and is marked: a child is still told nothing until the name is assigned.
//
// An array or a table is AllexportMarksACompound's question, answered where
// the compound is marked.
func (r *Runner) markADeclaredNameForAllexport(name string, born, local bool) {
	// A declaration declareEmpty has already refused over an unanswered axis
	// of its own is not made, so there is nothing to mark and no second
	// question to report.
	if !born || r.unspecified || r.arrayDeclared(name) || r.assocDeclared(name) {
		return
	}
	if r.declaredNameHolds(name) && !r.attrHas(name, attrDeclaredEmpty) {
		return
	}
	axis, question := r.sem().AllexportMarksAGlobalDeclaredWithoutAValue,
		"`set -a` exporting a global a declaration with no value makes"
	if local {
		axis, question = r.sem().AllexportMarksALocalDeclaredWithoutAValue,
			"`set -a` exporting a local a declaration with no value makes"
	}
	r.markWhereTheAxisSays(name, axis, question)
}

// markWhereTheAxisSays is the mark for a store the shells part on, asked only
// where `set -a` is on: the option is read first, so a script that never says
// `set -a` reaches no axis.
func (r *Runner) markWhereTheAxisSays(name string, axis Answer, question string) {
	if !r.allexport || !r.ask(axis, question) {
		return
	}
	r.markExportedByAllexport(name)
}

// markExportedByAllexport is the mark itself.
func (r *Runner) markExportedByAllexport(name string) {
	r.exportedPut(name, true)
}

// producerEndedByUnset reports whether `unset` has ended a produced parameter,
// so that an assignment to the name now makes an ordinary variable rather than
// sending its producer a message.
//
// An assignment is a message every time while the parameter is still there:
// `RANDOM=9` seeds the generator, `SECONDS=9` counts on from nine, and no
// shell in the panel lets the stored text shadow what the producer says. The
// split is only over what `unset` left behind — see
// Semantics.AssignmentRestoresAnUnsetProducedParameter, where one shell reads
// the assignment as the same message and the producer answers again, and four
// read the `unset` as having ended the parameter.
//
// Asked only where the two readings differ, which is the rule for every axis:
// a name nothing has unset has one answer and is never asked about. That is
// also what keeps `OPTIND` and `OPTARG` where they were — they reach
// r.removed directly (see getoptsbuiltin.go) and are no dialect's produced
// parameters, so nothing here sees them.
func (r *Runner) producerEndedByUnset(name string) bool {
	if !r.attrHas(name, attrRemoved) {
		return false
	}
	return !r.ask(r.sem().AssignmentRestoresAnUnsetProducedParameter,
		"an assignment restoring a produced parameter `unset` took away")
}

// endProducerUnsetEnded is what an assignment does to a produced parameter
// `unset` has ended, in the dialect where `unset` ends one: the producer goes
// with the name it was producing for, and the store the caller goes on to
// make is the whole of what is left. Deleted from this runner's own tables,
// of which a subshell holds a copy — a name unset inside one is still the
// parent's produced parameter afterwards.
//
// **Either shape, and from both stores.** It was the scalar store's alone and
// for scalar producers alone, so a produced *array* outlived its `unset` in
// the dialect that ends one. Measured 2026-10-05 on bash 5.3
// (/opt/homebrew/bin/bash), from /tmp (#6039):
//
//	pushd /tmp; unset DIRSTACK; DIRSTACK=(q); echo "${DIRSTACK[*]}"   q
//	unset GROUPS; GROUPS=(7); echo "${GROUPS[*]}"                     7
//	unset GROUPS; GROUPS=q; declare -p GROUPS            declare -- GROUPS="q"
//	unset FUNCNAME; FUNCNAME=q; declare -p FUNCNAME      declare -- FUNCNAME="q"
//
// where this shell went on answering the stack, the process's groups and an
// absent `FUNCNAME`. And the letters the listing was told go too: `unset
// RANDOM; RANDOM=1+1; declare -p RANDOM` is `declare -- RANDOM="1+1"` there,
// with no `-i` — the attribute was the producer's, and the value was never
// evaluated as a number here either, so only the listing was wrong. The
// dialect that keeps a producer through its `unset` — zsh's `argv` and
// `region_highlight` (#5961) — answers Semantics.AssignmentRestoresAnUnset-
// ProducedParameter yes and is untouched.
func (r *Runner) endProducerUnsetEnded(name string) {
	has := r.slotsOf(name)
	scalar, array := has&slotProducer != 0, has&slotArrayProducer != 0
	if !scalar && !array {
		return
	}
	if !r.producerEndedByUnset(name) {
		return
	}
	r.producersDel(name)
	delete(r.dynamicWriters, name)
	r.arrayProducersDel(name)
	delete(r.dynamicArrayWriters, name)
	delete(r.assigned, name)
	delete(r.dynamicDeclarations, name)
	if r.endedProducers == nil {
		r.endedProducers = map[string]bool{}
	}
	r.endedProducers[name] = true
}

// nameIsBack forgets that `unset` had taken a name away, which is what
// storing a value into it means.
//
// The record is kept as well as the value deleted, because a name that came
// from the environment is not in Vars to begin with and deleting nothing left
// it visible — see unsetName. So the record has to be lifted again by hand
// when the name comes back, and it was not: every read went on working,
// because a stored value answers ahead of the record, and everything that
// asks the record *directly* went on being told the name is gone.
//
// A listing is what that was visible in. `unset q; q=7; typeset -p q` reports
// the name as missing in every dialect here, where bash, ksh93 and zsh all
// say the name back with its value — and before `unset` cleared attributes it
// was worse than missing, listing `declare -i q` with no value at all: an
// attribute that should have gone, over a value that was there. One rule with
// #1047 rather than a second: `unset` leaves two records behind and both have
// to be lifted by whatever brings the name back.
//
// Called from the two stores rather than from the dozen assignment spellings
// above them: the scalar table, and the keyed one. An indexed array needs no
// call of its own — storeArray keeps `$a` in step through setVar, so it lifts
// the mark by that route, and a call beside it was a line no mutation could
// kill.
func (r *Runner) nameIsBack(name string) {
	r.attrClear(name, attrRemoved)
}

// ensurePWD gives `$PWD` a value before the first command runs.
//
// POSIX requires a shell to set it at startup, and until this was here `cd`
// was the only thing that ever did — so a shell handed an environment without
// PWD in it, which is exactly what the conformance harness hands one, expanded
// `$PWD` to nothing. `PATH=$PWD/d:$PATH` then meant `/d`, and a `.` lookup
// that should have found a file on PATH silently fell through to the current
// directory instead. Real bash sets it and got the case right; we did not.
//
// Only r.Vars is consulted, deliberately, and not getVar: getVar falls back to
// the process environment, whose PWD describes the *parent* rather than this
// runner. A Runner given a Dir of its own would otherwise report the directory
// the program was started in, which is a different place — and real shells do
// not trust an inherited PWD that disagrees with where they actually are
// either.
//
// Idempotent, because Run is called more than once on a runner — a dialect's
// prelude first and then the script — and because `cd` may already have moved,
// and because a caller may have set it deliberately.
func (r *Runner) ensurePWD() {
	if _, ok := r.varsLookup("PWD"); ok {
		return
	}
	// The name is exported however it is settled, which is a fact about the
	// parameter rather than about where its value came from — see
	// exportStartupPwd.
	defer r.exportStartupPwd()
	// Two shells in the panel take a name from the environment rather than
	// asking the kernel, and which name the shell knows its own directory by
	// follows from that — see StartupPwdNamePolicy, where the paragraph above
	// is half the measurement and the other half is why eight corpus rows
	// read `/private`.
	if r.settleStartupPwd() {
		return
	}
	r.setVar("PWD", r.workDir())
}

func (r *Runner) getVar(name string) (string, bool) { return r.varValue(name, true) }

// storedVar is getVar with the read fold left off: the text the store really
// holds, in the shell where those are two different things.
//
// Two callers and both of them are `+=` — the bare `a+=x` statement and the
// declaration's `typeset a+=x` operand. Measured 2026-09-12 on zsh 5.9.2,
// `typeset -l lo=AB; lo+=CD` lists back as `ABCD` and reads as `abcd` — so
// the append joins what was *assigned*, not what a read of it answers.
// Reading through getVar there stored `abCD`, which is a third text neither
// shell has.
//
// A reference aimed at an **element** is read here rather than in varValue,
// which is what #3880 was: `a=(p q r); typeset -n b='a[1]'; b+=X` left `p X
// r` where both shells that have references leave `p qX r`, because the join
// found nothing to join to and the store then wrote the right cell with the
// wrong text. varValue cannot do it — a subscript is arithmetic and
// arithmetic reaches the builtin table that function is initialized before,
// which is why throughNamerefName leaves that half alone and paramSource
// resolves it for an expansion. This is the append's own read and is on
// neither path, so it asks namerefReadsAnElement directly.
//
// **Both appends, one read.** The two routes had a copy each of "what does
// this name hold", and a fix written into one of them would have left the
// other replacing the element — which is the shape #3878 had to unpick three
// times in one commit.
//
// Deliberately narrow otherwise. Everything else that wants the store rather
// than the value already has it: a listing gathers from the tables directly,
// and the attribute letters are their own question.
func (r *Runner) storedVar(name string) (string, bool) {
	if v, set, element := r.namerefReadsAnElement(name); element {
		return v, set
	}
	return r.varValue(name, false)
}

func (r *Runner) varValue(name string, folded bool) (string, bool) {
	if r.disciplined == nil {
		// Nothing has ever defined a discipline function in this shell,
		// which is every shell but the handful that have, and every read in
		// the ones that do until the definition runs. One nil check rather
		// than a name built and a table asked on the hottest path there is.
		return r.storedValue(name, folded)
	}
	// A `.get` runs before the store is read and may replace what the read
	// answers — but only if it assigned `${.sh.value}`, which is not the
	// same question as what the parameter ends up holding. See
	// interp/discipline.go, where the order is measured: a hook that assigns
	// its *own variable* is answered by the read that ran it.
	//
	// Set-ness stays the store's either way — measured, a `.get` on a name
	// nothing has assigned fires and `${g-word}` still takes the word.
	got, replaced := r.disciplineElementRead(r.throughNamerefName(name), r.bareReadSubscript(name))
	v, ok := r.storedValue(name, folded)
	if replaced {
		return got, ok
	}
	return v, ok
}

// bareReadSubscript is the element an unsubscripted `$name` is a read of, as
// a discipline hears it.
//
// Empty for nearly everything, because nearly everything is one place. An
// *indexed array* is the exception: measured on ksh93u+ 2012-08-01,
// 2026-09-16, `a=(p q); function a.get { … }; $a` enters the hook with
// `${.sh.subscript}` as `0` — a bare read of an array is a read of its first
// element and says so — where the same probe on a scalar and on a keyed table
// both enter with the subscript empty.
func (r *Runner) bareReadSubscript(name string) string {
	if _, ok := r.arraysLookup(name); !ok {
		return ""
	}
	if !r.disciplineIsWatching(name, disciplineGet) {
		// The base is an axis, and asking it for a name with no hook would
		// make a dialect-free runner settle how arrays are numbered to read
		// a variable that has nothing to do with them.
		return ""
	}
	return itoa(r.arrayBase())
}

// storedValue is varValue with the discipline hooks left off: what the
// tables, the producers and the environment say the name holds.
func (r *Runner) storedValue(name string, folded bool) (string, bool) {
	if v, ok := r.storedScalarOnly(name); ok && storedScalarShortcut {
		// The name's cell holds a stored scalar and nothing else, and nothing
		// in front of the store answers for it — which is every read of an
		// ordinary variable. One lookup, where the chain below asks about a
		// dozen tables in turn to arrive at the same cell (#6353).
		if !folded {
			return v, true
		}
		return r.readAttributeFolded(name, v), true
	}
	// Which name a bare word means, where a `namespace NAME { … }` body is
	// running or where the name is one of a namespace's members. Ahead of the
	// reference walk below, because this decides which *cell* the written name
	// denotes and the walk decides what that cell points at. One comparison
	// against the empty string in every shell that has no such block, which is
	// five of the six columns and every line of the sixth outside one. See
	// interp/namespace.go.
	if v, set, ok := r.namespaceReferenceByItsPath(name); ok {
		// A reference a namespace body declared, named by its dotted path,
		// reads as the name it points at. See namespacedeclaration.go.
		return v, set
	}
	name = r.namespaceReadName(name)
	// And a member path whose base is a reference is the member of what that
	// reference points at, which the walk below cannot see: it is keyed on
	// whole names and `c.a` is not one of them. See
	// Runner.compoundMemberThroughAReference.
	name = r.compoundMemberThroughAReference(name)
	// A read through a name reference lands on what it points at. Only a
	// plain-name target here: a reference aimed at an *element* has its
	// subscript read as arithmetic, and arithmetic reaches command
	// substitution, which reaches the builtin table this function is
	// initialized before. So that half is resolved one level up, in
	// paramSource — see namerefReadsAnElement, which says what a caller that
	// is not an expansion therefore does not get.
	name = r.throughNamerefName(name)
	if r.selfNameref(name) {
		// A reference aimed at its own name reads the **global** cell rather
		// than the binding it is standing in front of, which is what makes
		// `local -n r=r` a handle on the outer variable. The warning the
		// read carries was already written by throughNamerefName, whose walk
		// came back to where it started. See interp/nameref.go.
		return r.selfNamerefValue(name)
	}
	// A produced array answers a plain `$name` too, and what it answers with
	// is an axis: the whole array in one shell and its first element in the
	// others.
	if elems, ok := r.pipelineStatuses(name); ok {
		return r.arrayScalar(elems), true
	}
	if f, ok := r.producersLookup(name); ok && r.dynamicParameterIsThere(name) {
		// Ahead of the stored table, because a parameter that produces its
		// value cannot be overwritten by assigning to it: `RANDOM=5` seeds
		// the generator and the next read is still a new number. What was
		// assigned is kept where the producer can see it — SECONDS counts
		// from it — rather than shadowing the producer entirely.
		if !r.attrHas(name, attrRemoved) {
			v := r.producedThroughItsAttributes(name, f(r))
			// This is the *expansion* of the parameter, so it is the reading
			// one dialect's listing writes back. Recorded here rather than
			// inside the producers because every one of them would otherwise
			// have to remember, and a producer a dialect adds tomorrow would
			// be the one that forgot. See Runner.producedReading.
			r.recordProducedReading(name, v)
			return v, true
		}
	}
	if r.isCompoundVariable(name) {
		// A compound answers with its whole tree laid out over several lines,
		// which is the shell's own — `${c}` there is `(`, a tab-indented line
		// per member, `)`. Ahead of every table because the name is in none
		// of them: see interp/compoundvariable.go.
		return r.compoundVariableText(name), true
	}
	if v, ok := r.namespaceListing(name); ok {
		return v, true
	}
	if v, set, diverted := r.valueInSelectedFrame(name); diverted {
		// A script has pointed this shell at another frame, and something
		// inner to that frame displaced this name — so the tables below hold
		// a value the selected frame cannot see. See interp/framescope.go,
		// where the walk is, and note that a name nothing displaced never
		// gets here: for that one the tables already are the frame's view.
		return v, set
	}
	if a, ok := r.arraysLookup(name); ok && !r.attrHas(name, attrRemoved) {
		// Ahead of Vars, which holds a copy of one element: the array is the
		// store, and both what a bare name reads and whether it is set at all
		// are read off it rather than off the copy.
		if name == r.countOnlyRead {
			r.countOnlyRead = ""
			if r.sem().ArrayScalarIsTheWholeArray == Yes {
				// The value is the join, and it is set however many
				// elements there are. The count that asked wants only the
				// second half, so the join is not built. See
				// lengthCountsTheArray.
				return "", true
			}
		}
		return r.arrayBareName(a)
	}
	if produce, ok := r.arrayProducersLookup(name); ok && !r.attrHas(name, attrRemoved) {
		// A produced array read without a subscript, which is the same
		// question the stored one above answers and had no answer here at
		// all: `$FUNCNAME` was empty where bash reads `g`, `${BASH_SOURCE}`
		// was empty where bash names the shell, and `[[ -v FUNCNAME ]]` was
		// false for a parameter this runner had registered — set-ness comes
		// through paramSource and paramSource comes through here (#1600).
		//
		// producedBareName rather than a reading of its own, because which
		// of the two a bare name gives is ArrayScalarIsTheWholeArray's
		// question and a produced array is not a different kind of array:
		// zsh reads `$funcstack` as `g f` and bash reads `$FUNCNAME` as `g`,
		// which is the axis and not two rules. It answers set-ness off the
		// same axis, which is what keeps `[[ -v FUNCNAME ]]` false outside a
		// call in the shell where an empty array has no base element.
		//
		// After the stored table, matching arrayElems — the two have to
		// agree about which wins, or `$a` and `${a[@]}` would read different
		// sources for one name. Guarded on r.removed in both, together, for
		// the same reason: a name `unset` took away is unset until a write
		// brings it back (storeArray lifts the mark). Measured: zsh's
		// `unset argv` and a widget's `unset region_highlight` leave
		// `${+name}` at 0, and bash's `unset DIRSTACK`, `unset GROUPS` and
		// `unset FUNCNAME` leave `${name+set}` empty (#5961). Which names
		// may be unset at all is the dialect's — zsh refuses `unset
		// funcstack` as a read-only variable, bash refuses `unset
		// BASH_SOURCE` — and is answered before anything reaches here.
		return r.producedBareName(produce(r))
	}
	if a, ok := r.assocFor(name); ok && !r.attrHas(name, attrRemoved) {
		// The associative table answers alone rather than falling through:
		// Vars may hold a scalar the name had before it was declared, and no
		// shell reads that back once the attribute is on.
		return r.assocScalar(name, a)
	}
	if v, ok := r.varsLookup(name); ok {
		// Folded here rather than when it was stored, in the shell that
		// keeps what was assigned — see caseFoldsOnRead. This is the one
		// place a stored scalar becomes a value, so `$v`, `${#v}`,
		// `${v:0:1}`, `${v/A/x}`, a `case` subject and a `[[ ]]` operand all
		// see the fold without any of them knowing about it.
		if !folded {
			return v, true
		}
		return r.readAttributeFolded(name, v), true
	}
	if r.attrHas(name, attrRemoved) {
		// `unset` took it away, and neither the environment nor a dynamic
		// parameter is allowed to put it back.
		return "", false
	}

	v, ok := r.inheritedValue(name)
	if !folded {
		return v, ok
	}
	return r.readAttributeFolded(name, v), ok
}

// assignOperands applies the array assignments a declaration utility was given
// as operands, which the parser kept apart from the prefix ones. placedOnly
// applies only the ones the operand walk placed ahead of a utility that then
// refused — see Runner.literalsPlacedOutliveTheUtility.
func (r *Runner) assignOperands(ctx context.Context, c *syntax.SimpleCmd, placedOnly bool) {
	if r.operandWasRejoined {
		// The utility read the operand itself — it was handed the text and
		// there is nothing left here to store. Asked of the flag the command
		// line set rather than of the builtin's name, because the name a
		// builtin is *running under* is not the word the operand was written
		// behind, and storing here as well left `foo=(x); eval foo+=(y z)`
		// holding five elements: three from the eval and two more from a
		// declaration nobody asked for. See interp/rejoinedoperand.go.
		//
		// In front of the held-trace bookkeeping below rather than behind it:
		// there is nothing to store, so there is no trace to put in front of
		// anything, and the function should leave that state exactly as it
		// found it. The `defer` would restore it either way — this only says
		// so without the round trip.
		return
	}

	// The one thing that goes in *front* of a held command line rather than
	// behind it, which is the whole of what holding it was for. See
	// interp/compoundoperandorder.go.
	auto := r.heldTrace.auto
	r.heldTrace.auto = false
	defer func() { r.heldTrace.auto = auto }()
	// And the mark the scope warnings read: everything below is a
	// *declaration's* operand, which the shared array store cannot tell from
	// a bare `a=( … )` on its own. Restored rather than cleared, because a
	// command substitution in one of these values runs a whole shell.
	declaring := r.writingADeclarationsOperand
	r.writingADeclarationsOperand = true
	defer func() { r.writingADeclarationsOperand = declaring }()
	for _, a := range c.Assigns {
		if !a.Operand || r.arrayOperandApplied(a) || r.arrayOperandLeftOut(a, placedOnly) {
			continue
		}
		if e := r.expandedArrayOperand(a); e != nil {
			// The elements were expanded before the utility ran, so that the
			// trace could say what this assignment is about to do. Handing
			// them over is what keeps that from being a second expansion —
			// the arrangement Runner.withPreparedValue already has for a bare
			// literal's trace.
			r.withPreparedValue(ctx, e)
			continue
		}
		r.assign(ctx, a)
	}
}

// arrayLiteralStartsTheNameOver reports whether `a=(x y)` re-creates the name
// rather than replacing its elements, having asked the dialect.
//
// Asked only where the answer could be seen: the name has to be carrying one
// of the attributes there is something to lose — nameCarriesATypeAttribute,
// which is the same list clearTypeAttributes takes off, so the question and
// the answer cannot come apart — and the literal has to be the plain
// assignment spelling rather than a declaration's own operand. Each of those
// was measured — see the fields.
//
// **Three questions, not one**, and the panel answers them differently:
//
//   - The name is already holding an array, and the literal replaces it.
//     ArrayLiteralAssignmentStartsTheNameOver — ksh93 yes, zsh and bash no.
//   - The name is not an array at all, and the literal makes it one.
//     ArrayLiteralOverANameNotDeclaredAnArrayStartsItOver — ksh93 and zsh
//     yes, bash no.
//   - The same as the second, appended rather than assigned.
//     AppendedArrayLiteralOverANameNotDeclaredAnArrayStartsItOver — zsh yes,
//     ksh93 and bash no.
//
// The middle one is #1264 and the last is its append half, which is a
// separate axis because ksh93 keeps on a join what it drops on a store.
func (r *Runner) arrayLiteralStartsTheNameOver(a *syntax.Assign) bool {
	if a.Operand {
		return r.operandLiteralStartsTheNameOver(a)
	}
	if !r.nameCarriesAnAttributeAReCreationDrops(a.Name) {
		return false
	}
	if !r.nameIsAnArray(a.Name) {
		// Never declared an array and not holding one, so the literal is
		// what makes the name one — and two of the three shells re-create it
		// rather than typing the elements. The `-l` pair is what says the
		// *letter* is the question and not the value: `typeset -l e; e=(AB
		// Cd)` loses the letter in both and `typeset -la f; f=(AB Cd)` keeps
		// it in both, over the same words.
		if a.Append {
			return r.ask(r.sem().AppendedArrayLiteralOverANameNotDeclaredAnArrayStartsItOver,
				"an appended array literal re-creating a name that is not an array")
		}
		return r.ask(r.sem().ArrayLiteralOverANameNotDeclaredAnArrayStartsItOver,
			"an array literal re-creating a name that is not an array")
	}
	if a.Append || !r.compoundNameHolds(a.Name) {
		// An array the declaration declared, holding nothing yet: the *first*
		// literal a declared name receives keeps the letter and folds —
		// measured, `typeset -a -i c; c=(5+5 6+6)` is `10 12` and lists as
		// `typeset -a -i c=(10 12)` — so what re-creates the name is
		// replacing an array it is already holding. An append never does,
		// which every column agrees about.
		//
		// The array and not "anything", deliberately: a valueless
		// declaration gives the name the empty string in one dialect and
		// nothing in the others, so a guard that asked whether the name held
		// *a value* would have made this axis's answer depend on
		// DeclaredNameWithoutValueIsEmpty's. That coupling is the bug #979
		// was, and it was in the first draft of this line.
		return false
	}
	return r.ask(r.sem().ArrayLiteralAssignmentStartsTheNameOver,
		"a whole-array assignment re-creating the name it writes")
}

// nameIsAnArray reports whether the name is an array at all — declared with
// the letter, built by an element assignment, or produced.
//
// The store *is* the record of the array letter, which is what makes #1264's
// "the letter is recorded nowhere" out of date rather than wrong: markIndexed
// puts an empty array under the name, and compoundNameHolds documents that as
// the reason it asks for `len(a) > 0` instead of membership. So the two
// questions are membership and length of one table, and a second map of
// letters beside it would be a copy that could drift.
func (r *Runner) nameIsAnArray(name string) bool {
	if _, ok := r.arraysLookup(name); ok {
		return true
	}
	if _, ok := r.arrayProducersLookup(name); ok {
		return true
	}
	ok := r.assocDeclared(name)
	return ok
}

// clearTypeAttributes takes off the letters that say what a name's values
// *are* — the integer letter, the two case letters, the float precision and
// the width attribute.
//
// Narrower than clearAttributes, which `unset` uses: this is not the name
// going away, so what is measured to go is measured to go, and nothing else
// is guessed at. The listing after a re-creating assignment keeps the array
// letter and loses these, which is what the field records.
//
// Measured 2026-09-12, zsh 5.9.2: `typeset -L 3 c; c=(a bb); typeset -p c`
// writes `typeset -a c=( a bb )` — no `L`, no width — and `typeset -F 3 b;
// b=(1 2)` writes `typeset -a b=( 1 2 )` the same way, beside the `-i`, `-l`
// and `-u` rows that were already here. The width has to go from the store
// and not only from the listing: the name can be assigned a scalar again
// afterwards, and `d=zz` then reads back `zz` rather than `zz ` (#1461).
// nameCarriesAnAttributeAReCreationDrops reports whether
// clearAttributesAReCreationDrops would take anything off the name. It is the
// guard on asking the re-creation question at all, and it is here rather than
// beside that question so the two lists are one list: an attribute added to
// the clearing and not to the guard is an attribute the question is never
// asked about, which is how the float precision and the width both survived a
// `c=(a bb)` that zsh drops them on — and, until #4676, the **export**
// attribute, which is in neither list because it is not a type attribute and
// goes for exactly the same reason.
func (r *Runner) nameCarriesAnAttributeAReCreationDrops(name string) bool {
	if r.nameCarriesATypeAttribute(name) {
		return true
	}
	return r.isExported(name)
}

// nameCarriesATypeAttribute is the *type* half of that list, which the routes
// that clear without asking the re-creation question use on its own.
func (r *Runner) nameCarriesATypeAttribute(name string) bool {
	if r.attrHas(name, attrInteger) || r.attrHas(name, attrLower) || r.attrHas(name, attrUpper) || r.capitalized[name] {
		return true
	}
	if _, ok := r.floatPrecision[name]; ok {
		return true
	}
	_, ok := r.fieldWidth[name]
	return ok
}

// anyNameCarriesATypeAttribute is nameCarriesATypeAttribute asked of every
// name at once, from the counts and the tables' sizes, so a caller on the
// common path can learn that no name in the shell carries one without asking
// about a name. The same list as the one above, deliberately written beside
// it: a letter added there and not here is a letter this answers "none" for.
// A table that keeps an entry for a name that has lost its letter only sends
// the caller the long way round.
func (r *Runner) anyNameCarriesATypeAttribute() bool {
	return r.attrLen(attrInteger) > 0 || r.attrLen(attrLower) > 0 || r.attrLen(attrUpper) > 0 ||
		len(r.capitalized) > 0 || len(r.floatPrecision) > 0 || len(r.fieldWidth) > 0
}

func (r *Runner) clearTypeAttributes(name string) {
	delete(r.caseListing, name)
	r.attrClear(name, attrInteger)
	r.attrClear(name, attrLower)
	r.attrClear(name, attrUpper)
	delete(r.capitalized, name)
	delete(r.floatPrecision, name)
	delete(r.fieldWidth, name)
}

// clearAttributesAReCreationDrops is that list plus the **export** attribute,
// which is what a re-created name loses and a retyped one does not.
//
// It is a second function rather than a line added to the one above because
// the two callers of the one above are not asking this question: those are
// the glob-assignment routes, which clear the type letters on every store —
// scalar or array, match or single match — and one of them is a *command
// prefix*, whose whole point is that the child is told the name. A route that
// took the export attribute off there would be answering a row nobody
// measured with the one thing that route exists to do.
//
// Measured 2026-09-26 against zsh 5.9.2, bash 5.3.20 and ksh93u+ 2012-08-01,
// one line to a name, then that shell's own `typeset -p` / `declare -p`:
//
//	written                          bash   zsh    ksh93
//	export a=1; a=(x y)              -ax    -a     -a
//	export a=1; a+=(x y)             -ax    -a     -x -a
//	export a=(p q); a=(x y)          -ax    -ax    -a
//
// Those are exactly the three shapes the re-creation question is already
// three axes for, and every cell of the nine agrees with the cell that axis
// holds — ArrayLiteralOverANameNotDeclaredAnArrayStartsItOver for the first,
// AppendedArrayLiteralOverANameNotDeclaredAnArrayStartsItOver for the second,
// ArrayLiteralAssignmentStartsTheNameOver for the third. So this is not a new
// disagreement and gets no axis of its own: the export attribute is one more
// thing a *re-created* name does not keep, and the panel's split over it is
// the panel's split over what counts as a re-creation.
//
// The tri-state entry is **deleted** rather than set to false, because those
// are two different states: an entry saying false is a name this shell has
// been told about, and no entry at all falls back to the environment the
// shell was born with. What a re-creation does is put the name back where an
// unexported one stands. See Runner.isExported.
//
// Two controls, both measured and both unmoved by this. `export` applied to a
// name that is **already** an array keeps the attribute everywhere —
// `a=(x y); export a` is `typeset -ax a=( x y )` in zsh — so this is about
// the assignment and not about whether an array may carry it. And the child
// sees nothing either way: `typeset -x a=1; a=(p q); printenv a` exits 1 in
// zsh and here, because that shell exports no array's value whatever the
// attribute says. What moves is what a listing reports (#4676).
func (r *Runner) clearAttributesAReCreationDrops(name string) {
	r.clearTypeAttributes(name)
	r.exportedDel(name)
}

// assignAll performs a bare assignment list, tracing it as it goes.
//
// One loop, and every shell's order comes out of it, because the order follows
// from a single fact: the value is expanded once, and each assignment is stored
// before the next one is expanded. That much is unanimous — `set -x; x=1 y=$x`
// traces `y=1` in all four, so the second value was expanded after the first
// had landed. Expanding the whole list up front traced `y=”` while storing 1,
// which is a trace that disagrees with the run it is describing.
//
// What the dialects split on is when the line can be written. A shell that
// gives each assignment its own line writes it the moment that value is known,
// so a substitution's own trace sits immediately above the line reporting what
// it produced: bash 5.3 and ksh93 answer `set -x; x=$(echo a) y=$(echo b)`
// with `echo a`, `x=a`, `echo b`, `y=b`. A shell that writes one line for the
// whole list cannot write it until the last value is known, so dash answers
// `echo a`, `echo b`, `x=a y=b`. The same axis decides both, which is why it is
// asked once here rather than inside the printing.
//
// Nothing re-expands. Tracing observes a command; it does not run it again, and
// doing so ran the command substitution on a right-hand side twice with both
// sets of side effects (#1915).
func (r *Runner) assignAll(ctx context.Context, assigns []*syntax.Assign) {
	if !r.tracing() {
		for _, a := range assigns {
			r.assign(ctx, a)
			if r.assignmentGaveUp() {
				// The same stop the traced loops below make: a value that
				// would not expand ends the list, so `x=$((1/0)) y=6`
				// leaves `y` alone and `y=6 x=$((1/0))` keeps the `y=6`
				// already made — measured in bash 5.3.20, and in zsh,
				// ksh93 and BusyBox ash interactively (#6544).
				return
			}
		}
		return
	}
	separately := r.ask(r.sem().TraceAssignmentsSeparately,
		"each assignment getting its own trace line")
	if !separately && r.assignListIsWrittenAsItGoes(assigns) {
		r.assignAllAsItGoes(ctx, assigns)
		return
	}
	values := make([]string, len(assigns))
	prepared := make([]*expandedAssign, len(assigns))
	for i, a := range assigns {
		// An element write in the dialect that expands its subscript first
		// leaves its value to the store, which expands it after the
		// subscript's words — and the line waits for the store, since the
		// value is not known before. See interp/elementorder.go (#6604).
		later := elementWriteHasAValueToOrder(a) && r.subscriptExpandsBeforeTheValue(a)
		if r.unspecified {
			return
		}
		if later {
			prepared[i] = r.prepareTracedAssign(a, "")
			prepared[i].valuePending, prepared[i].tracesAfterTheStore = true, true
		} else {
			// Both readings, in one expansion. The fields are nil for every
			// assignment but the one shape the option reaches — see
			// Runner.expandScalarAssignValue — and they travel with the
			// value so that the store below matches nothing a second time.
			value, fields, globbed := r.expandScalarAssignValue(a.Value)
			if r.assignmentGaveUp() {
				// The value would not expand and the shell is on its way
				// out, so the list is over: nothing after it is stored, and
				// nothing about it is written. Every column stops its trace
				// at the failure — the ones with a line each have written
				// the lines before it, and the ones with one line for the
				// list never reach the line (#5509).
				return
			}
			values[i] = value
			prepared[i] = r.prepareTracedAssign(a, values[i])
			prepared[i].fields, prepared[i].fieldsSet = fields, globbed
		}
		// The subscript is the one thing a trace can show that only the
		// *store* knows, because resolving it here as well would resolve it
		// twice — `a[i++]=v` steps `i` once in the column that prints the
		// number. So that column's line waits for the assignment, which is
		// also why a refused one leaves no line at all there.
		after := prepared[i].tracesAfterTheStore
		// A keyed literal's lines, in the column that writes one per element,
		// are written by the store as it places each element rather than
		// before or after the whole of it. See interp/xtraceelementlines.go.
		held := separately && (prepared[i].elementsTracedAsStored || r.elementLinesFollowTheirStores(a, prepared[i]))
		if separately && !after && !held {
			r.traceAssignments(assigns[i:i+1], values[i:i+1], prepared[i:i+1])
		}
		r.withPreparedValue(ctx, prepared[i])
		r.traceUnstoredElementLines(prepared[i])
		if r.assignmentGaveUp() {
			// The store was refused and the refusal ends the list. A line
			// already written for it stays; the one line a list-at-once
			// column writes is never written, which is what dash and BusyBox
			// ash do with `readonly r; set -x; a=1 r=2` (#5509).
			return
		}
		values[i] = prepared[i].value
		if separately && after && !held {
			r.traceAssignments(assigns[i:i+1], values[i:i+1], prepared[i:i+1])
		}
	}
	if !separately {
		r.traceAssignments(assigns, values, prepared)
	}
}

// prepareTracedAssign expands, ahead of the trace, whatever this dialect's
// trace prints the *value* of rather than the text of.
//
// Nothing here is a second expansion: what it produces is handed to the store
// through Runner.expanded, which is the same arrangement assignValue has used
// for a scalar since #1915. What is new is that an array literal's elements
// and an element write's subscript are two more things a trace can print the
// value of, and two more things that must therefore be expanded exactly once.
//
// Asked only where the construct is written, so a dialect that answers neither
// axis is never questioned about a line that has no literal and no subscript
// in it.
func (r *Runner) prepareTracedAssign(a *syntax.Assign, value string) *expandedAssign {
	e := &expandedAssign{assign: a, value: value, tracedAs: r.tracedThroughTheReference(a, nil)}
	if a.IsArray && a.Members == nil && a.Index == nil && !a.Operand && r.assocDeclared(a.Name) &&
		r.sem().TraceSubscriptedArrayLiteralIsElementAssignments == Yes &&
		r.tableLiteralIsStoredAsItIsExpanded(a.Elems) {
		// Expanded by the store a pair at a time, which writes each pair's
		// line as it goes. See Runner.assignAssocElemsAsTheyExpand (#6770).
		e.elementsTracedAsStored = true
		return e
	}
	if a.IsArray && a.Members == nil && a.Index == nil && len(a.Elems) > 0 &&
		!r.frozenLiteralIsRefusedBeforeItsWords(a) &&
		r.ask(r.sem().TraceArrayLiteralShowsTheExpandedElements,
			"an array literal traced as what its elements expanded to") {
		parsed, ok := r.literalElems(a.Elems,
			r.literalReadsSubscripts(a.Name, a.Elems, a.Append),
			r.bareLiteralElementIsOneValue(a.Name, a.Elems, false))
		// A list that failed partway is handed on as well, with its failure,
		// so the store makes of it what it makes of any failed list rather
		// than expanding the elements a second time with the failure still
		// standing: that read every element as empty, and the traced
		// `typeset -A a; a=([k]=1 [x]=$((1/0)))` left `['']=''` where the
		// untraced one leaves `[k]=1` (#6683).
		e.elems, e.elemsSet, e.elemsFailed = parsed, true, !ok
	}
	if a.Index != nil && r.ask(r.sem().TraceElementSubscriptIsEvaluated,
		"a traced subscript written as what it resolved to") {
		e.tracesAfterTheStore = true
	}
	if r.sem().TraceLineFollowsTheStore == Yes {
		// Every assignment's line waits for its store, which a refused one
		// never makes. See Semantics.TraceLineFollowsTheStore (#5546).
		e.tracesAfterTheStore = true
	}
	return e
}

// withPreparedValue performs one assignment from what prepareTracedAssign
// expanded for it.
func (r *Runner) withPreparedValue(ctx context.Context, e *expandedAssign) {
	saved := r.expanded
	r.expanded = e
	defer func() { r.expanded = saved }()
	r.assign(ctx, e.assign)
}

// expandedAssign is one assignment's right-hand side, expanded once by
// whoever is about to perform it.
type expandedAssign struct {
	assign *syntax.Assign
	value  string
	// valuePending says the value has not been expanded yet and the store
	// is to expand it when it reaches it: an element write in the dialect
	// that expands its subscript first, traced. The line waits for the
	// store, which fills value in. See Runner.heldAssignValue (#6604).
	valuePending bool

	// elems is the array literal's element list, expanded once for the
	// dialect whose trace prints what the elements came to rather than what
	// the script wrote. Held here for the same reason value is: expanding a
	// second time to print it would run the second time's side effects, which
	// is the double run #1915 fixed for a scalar.
	//
	// Consumed once, by the store that is about to use it — see
	// Runner.takeExpandedElements. Single use rather than "while this
	// assignment is under way", because a *nested* literal expanded during
	// the same assignment is a different element list and must not be handed
	// the outer one's.
	elems      []literalElem
	elemsSet   bool
	elemsTaken bool
	// elemsFailed says the expansion of elems failed partway, and elems is
	// what was read before the failure. See Runner.literalElems.
	elemsFailed bool
	// elemsAreOperands says the list was expanded as a **declaration
	// utility's operand** and not as an assignment of its own. The two setters
	// of the field above are not the same route — one is the trace of a plain
	// assignment — so the route is recorded rather than inferred from the list
	// being there. See literalElem.operand.
	elemsAreOperands bool

	// fields is the match a plain scalar assignment's right-hand side made
	// against the filesystem, under the option behind
	// [Semantics.ScalarAssignmentValueIsGlobbed]. Held beside the value for
	// the reason the value is held at all: the traced route expands the word
	// before the store runs, and matching a second time down there would run
	// the substitutions in it twice (#1915).
	//
	// fieldsSet rather than a nil check, because no fields at all is a real
	// answer — `setopt globassign nullglob; a=*.nomatch` leaves the name an
	// empty scalar — and it is not the same answer as "this assignment never
	// globbed".
	fields    []string
	fieldsSet bool

	// subscript is what the store resolved this assignment's subscript to,
	// for the dialect whose trace prints that rather than the text: the
	// number for an index array, the key for a table. Recorded by the store
	// on its way past, which is why the trace for such an assignment is
	// written *after* it has been performed — see Runner.assignAll.
	//
	// Empty where nothing resolved one, which is also what a refused
	// assignment leaves: that column writes no trace line at all for
	// `readonly a=(1); a=(2 3)` or for `a[1/0]=v`, and this is why.
	subscript    string
	subscriptSet bool
	// nested is the value an element write stored where that value is an
	// array of its own — `a[k]=(x y)` in the column that nests it — and the
	// trace writes the element from it, with the subscript as it resolved
	// and unquoted. See Runner.resolvedNestedElement (#6684).
	nested *Element
	// nestedPairs is the literal that built nested where it built a table,
	// pair by pair as written, for the lines that write it in that order.
	// See interp/nestedtable.go (#6778).
	nestedPairs []literalElem
	// chain is every subscript of a chained element write — `a[1][2]=v` —
	// resolved, first to last, recorded beside subscript for the same column
	// and for the same reason. Nil for an assignment with one subscript.
	chain []string

	// tracesAfterTheStore says this assignment's line is written once it has
	// been performed, which is the arrangement the subscript above needs.
	tracesAfterTheStore bool

	// tracedAs is the assignment under the name its line writes, settled
	// before the store rather than when the line is written: a store through
	// a reference aimed at nothing aims it, and a line written after that
	// store named the variable just aimed rather than the reference. See
	// interp/xtracenameref.go.
	tracedAs *syntax.Assign

	// subscriptAhead is an element literal operand's subscript as its words
	// expanded, read once ahead of the store so that the trace can show it
	// and the store need not read it again; indexAhead is the position it
	// evaluated to, for an indexed array. See
	// Runner.resolveLiteralOperandSubscript (#6876).
	subscriptAhead    string
	subscriptAheadSet bool
	indexAhead        int
	indexAheadSet     bool

	// elementLines are a keyed literal's trace lines, one per element, in
	// the column that traces the literal as the element writes it performs
	// — and writes each of those lines once its own element is stored, so a
	// warning or a refusal the store makes lands between them. written is
	// how many have gone out. See Runner.traceStoredElementLine (#6683).
	elementLines        []string
	elementLinesWritten int

	// elementsTracedAsStored says a keyed literal is built a pair at a time
	// and each pair's line is written by the store. See
	// Runner.assignAssocElemsAsTheyExpand.
	elementsTracedAsStored bool

	// elementsTracedAtTheirTurn says a declaration's literal operand holding
	// a compound body as an element is stored at its turn, and each element
	// is traced as it is placed — a compound one by its member lines, which
	// stand in its own line's place. See interp/compoundelementinturn.go.
	elementsTracedAtTheirTurn bool
}

// resolvedNestedElement records what an element write that stores an array
// of its own resolved its subscript to and stored, for the dialect that
// traces it. See expandedAssign.nested.
func (r *Runner) resolvedNestedElement(sub string, value Element) {
	if r.expanded == nil || !r.expanded.tracesAfterTheStore {
		return
	}
	r.expanded.subscript, r.expanded.subscriptSet = sub, true
	r.expanded.nested = &value
}

// resolvedSubscript records what an assignment's subscript came to, for the
// dialect that traces it. Nothing keeps it where no trace is waiting.
func (r *Runner) resolvedSubscript(text string) {
	if r.expanded == nil || !r.expanded.tracesAfterTheStore {
		return
	}
	r.expanded.subscript, r.expanded.subscriptSet = text, true
}

// resolvedChain records what every subscript of a chained element write came
// to, once the write has landed — the chain's counterpart of
// resolvedSubscript. The last link is the subscript the value went under, so
// it is recorded there as well, which is what lets the trace tell a chain that
// landed from one that was refused.
func (r *Runner) resolvedChain(links []string) {
	if r.expanded == nil || !r.expanded.tracesAfterTheStore || len(links) == 0 {
		return
	}
	r.expanded.chain = links
	r.resolvedSubscript(links[len(links)-1])
}

// assignValue is the value an assignment stores, expanded.
//
// It hands back the value the caller expanded already when there is one,
// because expanding the word a second time *runs* it a second time: the trace
// of a bare assignment prints the value, and printing it by re-expanding ran
// the command substitution on the right-hand side twice, with both sets of
// side effects. Measured on `set -x; x=$(echo . >> f)`, which wrote two bytes
// where the panel writes one (#1915). Tracing observes; it does not run.
//
// A word rather than a flag on the Runner would not do: only the caller knows
// which assignment the value belongs to, and a stale one silently stored the
// previous assignment's value under this one's name.
func (r *Runner) assignValue(a *syntax.Assign) string {
	if e, ok := r.heldAssignValue(a); ok {
		return e.value
	}
	return r.expandAssignValue(a.Value)
}

// assign performs one assignment, which is three different things wearing the
// same syntax: a scalar, a whole array, or one element of one.
func (r *Runner) assign(ctx context.Context, a *syntax.Assign) {
	if chain, ok := r.elementWriteThroughAnElementReference(a); ok {
		// `e[k]=1` with `e` aimed at `a[x]`, in the column where that is
		// `a[x][k]=1`. See interp/namerefelementwrite.go (#7113).
		r.assignThroughAnElementReference(ctx, a, chain)
		return
	}
	if self, ok := r.elementWriteThroughAChainToASelfReference(a); ok {
		r.assign(ctx, self)
		return
	}
	// Most assignments store a value and nothing else; see
	// interp/plainstore.go, which answers every question below for them
	// before anything is expanded.
	if r.storesAPlainScalar(a) {
		r.storePlainScalar(ctx, a)
		return
	}
	// A bare assignment retypes a name as readily as a declaration word
	// does — `v=(p q)` over a scalar — and the hide attribute goes with the
	// kind either way. No letters here, so nothing is ever exempt. See
	// Runner.kindChangeForgetsTheHide.
	if w, on := r.watchHiddenKinds(a.Name); on {
		defer r.endHiddenWatch(w)
	}
	if a.Name != "" {
		// A script writing the name is a reference to it, so a parameter
		// waiting on its first one arrives here — measured, and the row that
		// separates it from the shell's own writes to the same table:
		// `aliases=(zz 1)` brings `$aliases` in where `alias zz=1` leaves it
		// waiting. Ahead of every refusal below, because an assignment that
		// is *refused* has referred to the name too: the freeze it meets is
		// the freeze the arrival put there. See interp/deferredparam.go.
		r.referredToParameter(a.Name)
		// A produced parameter `unset` ended is an ordinary name from this
		// write on, and it has to be one *before* an element or an append
		// reads what the name holds — or the write starts from what the
		// producer would have said. See Runner.endProducerUnsetEnded.
		r.endProducerUnsetEnded(a.Name)
	}
	// An element or an array literal written through a reference that
	// resolves outward lands on the shell's own cell, as the scalar write
	// does. See Runner.containerWriteResolvesOutward (#7911).
	if putBack := r.containerWriteResolvesOutward(a); putBack != nil {
		defer putBack()
	}
	// A dotted name whose parent is missing, in the grammar that has dotted
	// names, ahead of every kind of store below. See
	// interp/dottednoparent.go.
	if r.refuseAStoreWithNoParent(a) {
		return
	}
	// The refusal stands in front of all three, and it used to stand in front
	// of one: setVarAs is where it lived, and only the scalar branch below
	// goes through setVarAs. An element write, an array literal and a
	// compound append each reach a store of their own and every one of them
	// took the write — see refuseReadonly.
	//
	// Only the array form is ever an operand (see syntax.Assign.Operand), so
	// a declaration utility's own `a=(…)` arrives here too — and it is
	// refused as a bare assignment rather than as a declaration, which is not
	// what the spelling suggests. Measured in bash: `declare r=2` and
	// `export r=2` against a frozen name report and run the next command on
	// the same line, and `declare r=2` names the builtin in the complaint,
	// while `typeset -a a=(p q)` does neither — it gives up the rest of the
	// line and names only the variable, exactly as `a=(p q)` and `a[0]=z` do.
	// The array operand goes through the assignment machinery in every shell
	// that has it, and the builtin's name never reaches it.
	if r.refusesEmptyAssignSubscript(a) {
		// `a[]=6`, brackets written with nothing in them. Ahead of every
		// branch below, member path included, because the brackets are
		// refused before anything asks what the name holds or whether it is
		// frozen — see interp/emptyassignsubscript.go for the ordering that
		// was measured.
		return
	}
	if a.Member != "" {
		// `a[1].p=9` — a member of the compound an element holds. The three
		// pieces name one ordinary name once the subscript has a value, so
		// the assignment is rewritten to that name and the rest of this
		// function never sees a subscript. See interp/subcompound.go.
		r.assignElementMember(ctx, a)
		return
	}
	if n, ok := positionalAssignIndex(a.Name); ok {
		// A number where the name would be, which one dialect's grammar
		// admits. Ahead of the refusal because a positional parameter cannot
		// be frozen — `readonly 1` is `not an identifier: 1` in the shell
		// that has this — so there is nothing for refuseReadonly to consult
		// and a name of `1` in the frozen set would have come from nowhere.
		r.assignPositional(a, n)
		return
	}
	switch {
	case r.frozenScalarRetyped(a):
		// Exempt for the whole store and not just for this check. The
		// literal reaches storeArray, which keeps the scalar view in step
		// through setVarAs — so a name let past here met the same refusal one
		// frame down and printed the sentence anyway.
		outer := r.retypingFrozen
		r.retypingFrozen = a.Name
		defer func() { r.retypingFrozen = outer }()
	case r.frozenNameTakesACompoundBody(a):
		// A freeze over a name holding no value does not refuse the compound
		// body that would first give it one. See
		// interp/frozencompoundbody.go, where the state the rows part on is
		// the one `${c+word}` answers.
	default:
		// A frozen name is refused once what the dialect expands ahead of
		// the refusal has been expanded — the value, a whole literal, or
		// everything up to the store. See interp/frozenorder.go (#6674).
		switch outcome, name := r.refuseAFrozenAssignment(a); outcome {
		case freezeRefusedIt:
			return
		case freezeWaitsForTheStore:
			outer := r.heldFreeze
			r.heldFreeze = heldFreeze{assign: a, name: name, spoken: r.frozenWriteSpokenAs(a, name)}
			defer func() { r.heldFreeze = outer }()
		}
	}
	if r.unspecified {
		return
	}
	if r.fixedSlotRefusesABareArrayLiteral(a) {
		// An array literal over a slot whose kind is not a container — a
		// `private` the declaration made a scalar, or one of the shell's own
		// names. Such a slot keeps its kind where an ordinary name is
		// retyped by the literal, and this is the *bare* assignment's
		// sentence; the declaration words have one of their own. See
		// interp/privatekindfixed.go.
		return
	}
	if r.fixedContainerKeepsItsKind(a) {
		// And the same rule read the other way: a plain value over a private
		// holding a **container** does not retype it either — an array takes
		// the value as its one element and a table refuses outright. See
		// interp/privatekindfixed.go.
		return
	}
	// **A subscript does not aim a reference.** A write to a name with
	// nothing to point at is the write that aims it — `typeset -n ref;
	// ref=foo` leaves `declare -n ref="foo"` — but a *subscripted* write is
	// not that write: it names an element of whatever the reference points
	// at, and it points at nothing, so the element has no name to belong to.
	// Here the subscript was thrown away and the value aimed the reference,
	// so `ref` came out pointing at the value and the element was never
	// written anywhere (#4178).
	//
	// Measured 2026-09-24, and **both** columns were wrong, each in its own
	// words. bash 5.3.20 and bash 5.3.15 agree with each other:
	//
	//	typeset -n ref; ref[0]=foo    `` `': not a valid identifier ``, 1,
	//	                              and `ref` still `declare -n ref`
	//	typeset -n ref; ref[k]=foo    the same
	//	typeset -n ref; ref=foo       taken, and the reference is aimed
	//	v=(p q); typeset -n ref=v
	//	  ref[0]=foo                  written through into `v`
	//
	// and ksh93u+ 2012-08-01 answers `ref: no reference name` and ends the
	// script — the ordinary unaimed *use* refusal it already has, at the cost
	// a write through one already pays here. See
	// Diagnostics.NamerefUnaimedUse.
	//
	// The empty name in bash's sentence is the reference's target standing
	// where the element's base belongs, which is why the word it quotes is
	// empty whatever the subscript was. assignedAlone is the cost bash gives
	// it: measured, `ref[0]=foo; echo after` on one line writes the sentence
	// and never reaches `after`, and the next line runs.
	if a.Index != nil && r.outputParameterIsACycle(a.Name) {
		// An element written over a reference into the shell's own cycle
		// makes the name the array, saying the warning twice: measured
		// 2026-12-27 on bash 5.3.20, `a[1]=x` and `a[1]+=x` over `declare
		// -n a=b b=a` are two warnings, 0, and `declare -a a=([1]="x")`
		// (#7891). See Runner.arrayWriteOverACycle.
		r.warnAboutACycle(a.Name)
		r.arrayWriteOverACycle(a.Name)
	}
	if r.refuseAnElementOverAnUnaimedReference(a) {
		return
	}
	// An element write's value, ahead of its subscript, in the dialects that
	// expand it there — and the stores below read it from where it is put.
	// The other answer is each store's own order: the subscript's words,
	// then the value, then the subscript's arithmetic. See
	// interp/elementorder.go (#6604).
	if e := r.valueAheadOfTheSubscript(a); e != nil {
		if r.assignmentGaveUp() {
			// A value that would not expand stores nothing, and the
			// subscript is never expanded: `a[$(echo SUB >&2; echo
			// 1)]=$((1/0))` writes no `SUB` in either column that expands
			// the value first.
			return
		}
		saved := r.expanded
		r.expanded = e
		defer func() { r.expanded = saved }()
	} else if r.unspecified {
		return
	}
	// The store, chosen by what the assignment is — a compound body, an
	// array literal, an element, or a scalar — in the order the shapes are
	// decided in.
	switch {
	case a.Members != nil && a.Index != nil:
		// The body standing where one *element's* value goes, which is the
		// same construct under a name the subscript supplies. Ahead of the
		// bare-name branch because both answer to `a.Members`, and ahead of
		// every array branch because they all answer to `a.IsArray`, which
		// is true here too: one spelling, three constructs.
		r.assignSubscriptedCompound(ctx, a)
		return
	case len(a.Members) > 0 && !a.Append && r.assocDeclared(a.Name):
		// The same body with no subscript written, on a name that is a
		// **table**: `typeset -A c=(p=1 q=2)` puts the compound at the key
		// `0` rather than making `c` a compound of its own. Ahead of the
		// bare-name branch and behind the subscripted one, which is the
		// order the three are decided in. See interp/subcompound.go.
		r.assignTableCompoundBase(ctx, a)
		return
	case a.Members != nil:
		// A compound variable's body, which the parser told apart from an
		// element list by the first word inside the parentheses. Ahead of
		// every array branch because each of them answers to `a.IsArray`,
		// which is true here too: one spelling, two constructs.
		//
		// Through a reference where the name written is one, which the
		// array-literal branch below already did for its own shape and this
		// one did not — see Runner.namerefCompoundBodyTarget for the rows.
		// The store's own question is asked here and not by that rule, which
		// the read shares: a reference aimed at **nothing** has no name to
		// carry a body to, and the one column with the construct refuses
		// rather than storing under the name written. See
		// Runner.namerefCompoundBodyStore.
		r.assignCompoundBodyThroughAReference(ctx, a)
		return
	case a.IsArray && a.Index != nil:
		// An array literal *and* a subscript, which is a third thing rather
		// than either of the two below: the words go where the subscript
		// points instead of becoming the whole array. Ahead of both array
		// branches because they answer to `a.IsArray` alone and would take
		// this line, dropping the subscript — which is what made
		// `fpath[$i]=()` empty `fpath` (#1330).
		r.assignElemLiteral(a)
	case a.IsArray && r.isNameref(a.Name):
		// A literal assigned through a reference goes where the reference
		// points; the branches below read the name as itself, which wrote
		// into no container at all. See namerefArrayLiteralTarget for the
		// three answers and what was measured.
		if target, write := r.namerefArrayLiteralTarget(a.Name); write {
			through := *a
			through.Name = target
			r.assign(ctx, &through)
		}
	case a.IsArray && r.assocDeclared(a.Name):
		// The attribute was declared, so the literal's elements are keyed
		// rather than counted.
		r.assignAssocLiteral(a.Name, a.Elems, a.Append)
	case a.IsArray:
		// Each bare element is a word, so `a=(1 $x 3)` expands and splits
		// like any other — which is how an array is built from a command's
		// output — and a `[sub]=value` element places its value instead.
		// `a+=(d)` adds to the end rather than to the first element, which is
		// what makes append two operations sharing a spelling rather than one.
		r.assignBareArrayLiteral(a)
	case len(a.Leading) > 0:
		// A chain of subscripts — `a[1][2]=v` — where each one after the
		// first reaches into the value the one before it named. Ahead of
		// every branch below, because each of those reads Index as the
		// *only* subscript and would write the last one straight into the
		// name. See interp/chainassign.go.
		r.assignChainedElement(a)
	case a.Index != nil && a.IndexFlags == nil && wholeArraySubscript(a.IndexText):
		// `a[@]=Z` and `a[*]=Z`, the whole-array spelling on the *left*.
		// Ahead of both the keyed branch and the arithmetic one because each
		// of them would answer it: the table reading takes `@` for a key —
		// which two of the four columns do not — and the arithmetic reading
		// meets a character it has no operand for and complains about the
		// expression, which is nobody's answer at all. See
		// Runner.assignWholeArraySubscript.
		r.assignWholeArraySubscript(a)
	case a.Index != nil && a.IndexFlags != nil && r.assocDeclared(a.Name):
		// A group over a *table* is answered by the letters it holds rather
		// than stored under the text it was written with. Ahead of the
		// ordinary keyed branch because that one would take `(r)v` for a key,
		// which is a plausible wrong element and exactly what this construct
		// must not produce. See Runner.assignFlaggedTableElement.
		defer r.armAssignSubscript(a).undo()
		r.assignFlaggedTableElement(a)
	case a.Index != nil && r.assocDeclared(a.Name):
		// A declared name takes its subscript as a string, expanded and
		// never evaluated: `m[1+1]=x` stores under the three characters.
		// This is the switch the attribute exists to throw — the same text
		// on an undeclared name falls through to the arithmetic reading.
		r.assignAssocElement(a)
	case a.Index != nil && a.IndexRange != nil:
		// A pair whose ends carry flag groups names a span by them. See
		// interp/flaggedpairassign.go.
		r.assignFlaggedSpan(a)
	case a.Index != nil && a.IndexFlags != nil:
		// A flag group names the element instead of an expression naming it:
		// `a[(r)y]=Q` replaces the element whose value is `y`, and
		// `a[(i)nomatch]=W` appends, because `(i)` missing answers one past
		// the last element. See Runner.flaggedAssignIndex.
		r.assignFlaggedElement(a)
	case a.Index != nil:
		// The subscript is an expression, and one that will not evaluate ends
		// the script in every shell measured — the same complaint, worded the
		// same way, as the identical text inside `$(( ))`. It used to be a
		// wording of our own that named the array rather than the expression,
		// and it carried on to the next command.
		//
		// Read already where a prefix walk read it in turn, and taken from
		// there rather than expanded again. See
		// interp/prefixsubscriptinturn.go.
		r.assignIndexedElement(a)
	default:
		r.assignScalarValue(a)
	}
}

// refuseAnElementOverAnUnaimedReference refuses an element written through
// a reference that points at nothing, and reports whether it did. See the
// comment above its call in Runner.assign for the rows (#4178).
func (r *Runner) refuseAnElementOverAnUnaimedReference(a *syntax.Assign) bool {
	if a.Index == nil || !r.isNameref(a.Name) {
		return false
	}
	if _, aimed := r.namerefTarget(a.Name); aimed {
		return false
	}
	if aimless, unaimed := r.unaimedReferenceBase(a.Name); unaimed {
		r.refuseUnaimedReference(aimless, "")
		r.fatalQuiet()
		return true
	}
	r.refuseNamerefAim("", assignedAlone)
	return true
}

// assignScalarValue is Runner.assign's store for a plain value with no
// subscript: a pattern's match, a compound copied by name, an append to a
// table or an array, or the string itself.
func (r *Runner) assignScalarValue(a *syntax.Assign) {
	value, fields, globbed := r.scalarAssignValue(a)
	if globbed {
		// The right-hand side was a pattern and this shell asked for it
		// to be one. A match replaces the name outright — the kind, the
		// value and the numeric attributes together — so none of the
		// scalar machinery below is on its road. See
		// interp/globassign.go.
		r.storeGlobbedScalarAssign(a, fields)
		return
	}
	if r.assignmentGaveUp() {
		// The value would not expand, so there is nothing to store and
		// the name keeps what it held. Measured 2026-10-15: `x=4` then
		// `x=$((1/0))` on the next line leaves `[4]` in bash 5.3.20
		// (`-c`, a file and `-i`), and in zsh 5.9.2, ksh93u+ and BusyBox
		// ash 1.38 interactively, the one route where those reach the
		// next line; an unset name stays unset, and a partial value —
		// `x=$(echo hi)$((1/0))` — is not stored either. Here rather
		// than at a caller because every road ends here: the untraced
		// list, the traced one, and the plain store's hand-off for a
		// failed `$(( ))` all reach this store, and only the traced list
		// used to look before it. That made `set -x` change the answer
		// (#6544).
		//
		// Behind the pattern's store, which has a failure of its own to
		// answer: a refused miss takes the name with it rather than
		// leaving what it held. See interp/globassign.go.
		return
	}
	if r.compoundAssignedFromAName(a.Name, value, a.Append) {
		// A bare *name* on the right of an assignment whose target is
		// already a compound copies that variable rather than storing
		// the four characters: `c=(a=1 b=2); d=(a=9); d=c` is
		// `typeset -C d=(a=1;b=2)` there. Only a compound source is read
		// that way, which is why this asks and does not always take the
		// line. See interp/compoundcopy.go.
		return
	}
	if r.assocDeclared(a.Name) && a.Append {
		// `m+=x` over a declared table asks the **same two questions**
		// `m=x` asks — whether a scalar store over a table is refused at
		// all, and then whether it replaces the name — rather than the
		// array append's, which asks where the value joins. Measured
		// 2026-09-26 on zsh 5.9.2: with `setopt ksharrays` both
		// spellings earn `h: attempt to set associative array to scalar`
		// and end the shell, and without it both make the name a plain
		// scalar. Joining the element whose key is `0` is what the
		// *writing* answer does with this spelling, and it is the only
		// part of this that belongs to the operator.
		if r.tableRefusesAScalarStore(a.Name) {
			return
		}
		if r.scalarStoreReplacesACompound() {
			// And the replacing answer joins **nothing**: measured,
			// `typeset -A h=(0 pre); h+=x` is `typeset h=x` and not
			// `prex`, where a bare `$h` reads `pre`. So this is the plain
			// store and not the string append below — setVarAs reaches
			// scalarOverCompound, which takes the table away and leaves
			// the value the whole of the name, and which is the one place
			// that deletion is written so that a reference or a namespace
			// member resolves the same way it does for `m=x`.
			//
			// Both fields are asked a second time down there, which costs
			// nothing: Yes and No have no side effect, and neither can be
			// the unanswered reading by the time we are here — that
			// reading returned above and takes the join below.
			r.setVarAs(a.Name, value, assignedAlone)
			r.markForAllexport(a.Name)
			return
		}
		if r.unspecified {
			return
		}
		v, ok := r.appendedValue(a.Name, r.assocsAt(a.Name)["0"].scalar(), value)
		if !ok {
			return
		}
		r.setAssocElem(a.Name, "0", v)
		return
	}
	if old, ok := r.arraysLookup(a.Name); ok && a.Append {
		// `a+=x` over a name holding an *array* joins the array. The
		// lines below are the string append, and taking them would leave
		// a plain scalar where the script built an array — see
		// appendScalarToArray, which is also where the two answers about
		// which element the value joins are asked.
		//
		// Only the append. A plain `a=x` over an array goes on to
		// replace the name, which is #1390's question and not this one.
		r.appendScalarToArray(a.Name, old, value)
		return
	}
	lift := func() {}
	if a.Append {
		// `+=` is its own event. The hook is given **only the part being
		// appended** — `p=base; p+=more` enters `p.append` with
		// `${.sh.value}` as `more` — and rewriting it there is what makes
		// `p` `base<more>`. Measured on ksh93u+ 2012-08-01.
		if v, ran := r.disciplineWrite(a.Name, disciplineAppend, "", value); ran {
			value = v
		}
		// And an append fires *only* that event: with a `.set` discipline
		// and no `.append` one, `p+=more` runs nothing. The store below
		// is the same one a plain assignment ends at, so the mark is what
		// keeps the two events apart.
		lift = r.suppressDiscipline(a.Name, disciplineSet)
		// The *stored* text, which is what an append joins — see
		// storedVar, and Semantics.CaseAttributeFoldsWhenRead for the
		// shell where that is not what a read answers.
		old := r.appendedOldValue(a.Name)
		if r.isCompoundVariable(a.Name) {
			// A compound answers a value — its whole tree as text — and
			// it is not one a scalar append joins: measured,
			// `c=(a=1); c+=z` is `c=z` there and not the rendering with
			// a `z` after it. The whole-name write below then takes the
			// members, which is the other half of the same row. See
			// compoundVariableSubscripted for the subscripted shapes,
			// which keep them.
			old = ""
		}
		// The operator is not the whole of what `+=` means — see
		// appendedValue. An attributed name adds here, and the string
		// join is what is left when the name carries no attribute.
		v, ok := r.appendedValue(a.Name, old, value)
		if !ok {
			lift()
			return
		}
		value = v
	}
	// What this does to an array or a table the name is already holding
	// is setVarAs's, through scalarOverCompound — it used to be a
	// `delete(r.Arrays, a.Name)` written here, which made the assignment
	// *statement* the only spelling that got it right (#1645).
	r.setVarAs(a.Name, value, assignedAlone)
	lift()
	r.markForAllexport(a.Name)
}

// assignCompoundBodyThroughAReference stores a compound variable's body under
// the name written, or where a reference written there points. The comment at
// its call in Runner.assign has the rows.
func (r *Runner) assignCompoundBodyThroughAReference(ctx context.Context, a *syntax.Assign) {
	target, store := r.namerefCompoundBodyStore(a.Name)
	if !store {
		return
	}
	body := *a
	body.Name = target
	if base, sub, element := r.indirectElement(target); element {
		// And a reference aimed at an **element**, where the element
		// then holds the compound. The members land in its namespace
		// either way — that is the member path again — so what this
		// adds is the element's own value. See
		// Runner.assignCompoundBodyIntoElement.
		r.assignCompoundBodyIntoElement(ctx, &body, base, sub)
		return
	}
	r.assignCompoundVariable(ctx, &body)
}

// assignBareArrayLiteral is Runner.assign's store for `a=(…)` and `a+=(…)`
// over an ordinary name, with no subscript and no reference in the way.
func (r *Runner) assignBareArrayLiteral(a *syntax.Assign) {
	var startOver func()
	if r.arrayLiteralStartsTheNameOver(a) {
		// One dialect reads this spelling as a *new* name rather than as
		// new elements for the one that is there, so the attributes go
		// before the elements land — see
		// Semantics.ArrayLiteralAssignmentStartsTheNameOver. Asked here,
		// of the name the literal found, and done once the words have
		// expanded: a literal that fails leaves the name as it was,
		// letters and export included (#7317).
		startOver = func() { r.clearAttributesAReCreationDrops(a.Name) }
		if a.Operand {
			// A declaration's own literal takes the type letters away
			// and leaves the export alone — see
			// interp/operandrecreates.go for why.
			startOver = func() { r.clearTypeAttributes(a.Name) }
		}
	}
	if a.Operand && !a.Append {
		// A declaration's literal also starts the array's history over,
		// emptied or not: measured 2026-11-02 on ksh93u+, after `e=(7);
		// unset 'e[0]'` the line `typeset -a e=()` lists `typeset -a e`
		// rather than `([0]=)`, and a later `e+=(z)` is `(z)` and `e=/y`
		// lists `typeset -a e=/y` — the never-held state, where a
		// valueless `typeset -a e` keeps the history. Only the listing,
		// the store and the append that read attrHeldAnElement can see
		// it, and those are one dialect's (#7393).
		before := startOver
		startOver = func() {
			if before != nil {
				before()
			}
			r.attrClear(a.Name, attrHeldAnElement)
		}
	}
	if r.unspecified {
		return
	}
	r.assignArrayLiteral(a.Name, a.Elems, a.Append, startOver)
}

// assignFlaggedElement is Runner.assign's store for an element named by a
// flag group rather than an expression: `a[(r)y]=Q`. See
// Runner.flaggedAssignIndex.
func (r *Runner) assignFlaggedElement(a *syntax.Assign) {
	defer r.armAssignSubscript(a).undo()
	place, ok := r.flaggedAssignPlace(a)
	if !ok {
		return
	}
	text := subscriptSubject(a.IndexText, r.subscriptAsWritten(a.Index))
	// Expanded where each of the three stores below used to expand it,
	// behind the subscript and its text, and refused before any of them
	// takes it — see Runner.assignIndexedElement (#6579).
	value := r.assignValue(a)
	if r.assignmentGaveUp() {
		return
	}
	if place.span {
		// `(f)` over a string names the **span** of characters its line
		// covers, and the value replaces the whole of it:
		// `v=$'aa\nbb\ncc'; v[(f)2]=ZZ` is `aa\nZZ\ncc`. Handing the
		// line's first character on instead would put the value inside
		// the line — `aa\nZZbb\ncc` — which is the plausible wrong
		// string the letter was refused by name for until now. See
		// Runner.lineTargetSpan.
		r.spliceCharacterSpan(a.Name, place.from, place.to, value, a.Append)
		return
	}
	if a.Append {
		r.appendArrayElem(a.Name, place.from, text, value)
		return
	}
	r.setArrayElem(a.Name, place.from, text, value)
}

// assignIndexedElement is Runner.assign's store for one element named by an
// arithmetic subscript, or a span of them named by a pair. The comment at its
// call says what the subscript's failures cost.
func (r *Runner) assignIndexedElement(a *syntax.Assign) {
	text, ahead := r.subscriptReadAhead(a)
	if !ahead {
		var expanded bool
		if text, expanded = r.indexedAssignSubscriptText(a); !expanded {
			return
		}
	}
	// What a refusal quotes back is the subscript as it was *written*,
	// which is not the text the arithmetic reads: `i=-9; a[$i]=q` is
	// `a[$i]: bad array subscript` in the column that names it. Only the
	// boundary refusals take it — an expression that will not evaluate is
	// quoted back expanded in every column (#1373).
	subject := subscriptSubject(r.writtenIndex(a), text)
	// The match a pattern on the right came to, in the shell that reads
	// an assignment's value as one — read after the subscript and before
	// the span, so the order the two are expanded in does not move, and
	// not read at all where the option is off. See interp/globassign.go.
	globbed := r.globbedElementValue(a)
	if r.globbedElementIsAList(a, text, globbed) {
		// Several names where the element holds one, so the match takes
		// the element's place and pushes the rest along — or the target
		// has no room for a list and is refused by name.
		return
	}
	// The value, before anything evaluates the subscript: every column
	// expands the value ahead of the subscript's arithmetic, including the
	// one that expands the subscript's words first — `a[$(echo SUB >&2;
	// echo 1/0)]=$(echo VAL >&2)y` writes `VAL` before the division is
	// reported, and `i=1; a[i++]=$((i*10))` stores 10. Where the value
	// was expanded ahead of the subscript too this reads that one. See
	// interp/elementorder.go (#6604).
	value := r.elementValue(a, globbed)
	if r.assignmentGaveUp() {
		// A value that would not expand is not stored, and the element
		// keeps what it held — the scalar store's rule (#6544), and the
		// same rule for every store that names a subscript. Measured
		// 2026-10-15: `a=(1 2)` then `a[0]=$((1/0))` leaves `[1 2]` in
		// bash 5.3.20 (`-c`, a file and `-i`) and in ksh93u+ and zsh
		// 5.9.2 interactively, the one route where those two reach the
		// next line; `a[5]=…`, `a[0]+=…` and a partial
		// `a[1]=$(echo hi)$((1/0))` add nothing, and an unset name is
		// not created. It stored the empty string, and in the dialect
		// whose arrays start at one `a[0]=…` went on to refuse the
		// subscript after the division had already been reported
		// (#6579).
		//
		// Checked between each road's own expansion of the value and its
		// store rather than hoisted to the top, so the order the pieces
		// are expanded in does not move. Every sibling road asks the same
		// question at the same point: the flagged one above, the table's
		// keyed store, the whole-array spelling, the chain and the
		// positional parameters.
		return
	}
	// A range on the left names a span of elements rather than one, and
	// the value is the single word that replaces the whole span:
	// `a=(1 2 3); a[2,3]=x` is `[1][x]`. Ahead of the single-subscript
	// reading because that one would take the pair for the arithmetic
	// comma's right operand and write element 3, leaving element 2 in
	// front of it — see Runner.assignSpan.
	from, to, outcome := r.assignSpan(a, text)
	if outcome == spanResolved && r.refuseTheHeldFreeze(a) {
		// A frozen name, refused now that the span is evaluated —
		// see interp/frozenorder.go.
		return
	}
	switch {
	case outcome == spanReported:
		return
	case outcome == spanResolved && r.spanReplacesElements(a.Name):
		// The elements are read only after the value, which may write
		// them.
		elems, _ := r.arrayElemsOfTheName(a.Name)
		r.spliceElementSpan(a.Name, subject, elems, from, to, []string{value})
		return
	case outcome == spanResolved && r.subscriptSplicesCharacters(a.Name):
		// The name is holding a string, so the pair names a span of its
		// *characters* and the value replaces the whole span:
		// `v=abc; v[2,3]=XY` is `aXY`. Under the single-subscript reading
		// below the pair would be the arithmetic comma's right operand and
		// only the last character would move, which is a plausible wrong
		// answer at status 0 — see spliceCharacterSpan for the ends.
		if r.spanIsBelowTheFirstElement(from, to) {
			r.fatal("%s\n", Wording(r.diag().BadArraySubscript,
				"%[1]s[%[2]s]: bad array subscript", a.Name, subject))
			return
		}
		r.spliceCharacterSpan(a.Name, from, to, value, false)
		return
	}
	// The position, evaluated now or taken from the walk that evaluated
	// it in turn. See Runner.indexedAssignPosition.
	idx, ok := r.indexReadAhead(a)
	if !ok {
		if idx, ok = r.indexedAssignPosition(a, text); !ok {
			return
		}
	}
	if r.refuseTheHeldFreeze(a) {
		// A frozen name, refused at the store: after the value, the
		// subscript's words and its arithmetic, in the dialects that
		// get this far. See interp/frozenorder.go (#6674).
		return
	}
	// The number, for the trace that writes it — see
	// Semantics.TraceElementSubscriptIsEvaluated. Here rather than at the
	// store below because both the plain write and the append pass
	// through it, and because the value is this one whichever they do.
	r.resolvedSubscript(itoa(r.tracedElementPosition(a.Name, idx)))
	if r.elementWriteThroughAnElementReferenceRefused(a) {
		// `e[k]=1` with `e` aimed at `a[x]`, in the column that refuses
		// it: the statement's refusal, which gives up the line. See
		// interp/namerefelementwrite.go (#7367).
		return
	}
	if a.Append {
		// `a[0]+=Q` appends to element 0. Distinct from `a+=(Q)`, which
		// adds an element after the last: the subscript is what says
		// which of the two `+=` means.
		r.appendArrayElem(a.Name, idx, subject, value)
		return
	}
	r.setArrayElem(a.Name, idx, subject, value)
}

// exitStatus turns a wait error into a status.
//
// A process killed by a signal has no exit code of its own, and Go says -1 —
// which is not a status a shell can report at all. It reached `$?` as -1 and
// the process's own exit code as 255, which is how the run sweep found it:
// /usr/bin/wish is killed by its own launcher and every shell in the panel
// says 137 where we said 255.
//
// The signal goes in the number instead. Which base is the axis.
func (r *Runner) exitStatus(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return r.signalDeathStatus(ws.Signal())
		}
		return ee.ExitCode()
	}
	return 126
}

// signalDeathStatus is 128 or 256 plus the signal.
//
// Measured across INT, TERM, KILL, QUIT, HUP, PIPE, ABRT and SEGV: bash, dash
// and zsh use 128 for every one of them and ksh93 uses 256 for every one of
// them. Neither is a special case for any particular signal.
func (r *Runner) signalDeathStatus(sig syscall.Signal) int {
	base := 128
	if r.ask(r.sem().SignalDeathStatusIsTwoFiftySix, "the status of a command killed by a signal") {
		base = 256
	}
	return base + int(sig)
}

// retypingFrozen is the name whose freeze one array-literal store is exempt
// from, set only where Semantics.ArrayLiteralOperandRetypesAFrozenScalar said
// so and put back the moment the store is done.
//
// A field rather than an argument threaded through, because the store is four
// frames deep and every one of them is shared with the paths that must still
// refuse: assign, assignArrayLiteral, storeArray and setVarAs. A parameter
// would have to be added to all four and defaulted on the callers that are not
// this, which is the shape that goes wrong silently the next time one of them
// grows a caller.
//
// Empty is the ordinary state and no name is ever "" here, so the comparison
// needs no second flag beside it.

// frozenScalarRetyped reports whether this assignment is the one shape a
// frozen name still takes: a declaration utility's own `name=(…)` operand
// over a name that is not a compound yet.
//
// Asked ahead of refuseReadonly and only where a refusal was actually coming,
// so the axis stays off every path that had no question. Three guards before
// the dialect is reached, and each is a measured discriminator rather than an
// economy — see Semantics.ArrayLiteralOperandRetypesAFrozenScalar for the
// rows:
//
//   - the name is frozen, or there was nothing to be exempt from;
//   - the operand is a declaration's array literal, so a bare `q=(b)` and a
//     scalar `typeset -g q=b` both keep the refusal they had;
//   - the name is not already an array or a table, which is the *retype* half
//     — a frozen array's elements may not be replaced in either shell — and
//     is not a module's absent parameter, whose kind this shell does not know.
//
// An append is not one of these and needs no guard of its own: the spelling
// does not exist on a declaration operand, and `typeset -g q+=(b)` is `not
// valid in this context: q+` in the shell this is for.
func (r *Runner) frozenScalarRetyped(a *syntax.Assign) bool {
	if !r.attrHas(a.Name, attrReadonly) || !a.Operand || !a.IsArray || a.Index != nil || a.Append {
		return false
	}
	if r.nameIsAnArray(a.Name) && !r.containerByThisLinesLetter[a.Name] {
		// Already a container, so this is not a retype — unless the
		// container is this very operand's letter's own doing. The letter
		// lands before the value, so `typeset -a v=(x)` over a frozen scalar
		// would otherwise refuse its own literal for the array its own `-a`
		// had just made, where `typeset v=(x)` with no letter is taken.
		// Measured 2026-10-15 on zsh 5.9.2, `typeset -r v=1` in front: `typeset
		// -a v=(x)`, `typeset -A v=(k x)`, `local -a`, `export -a`, `readonly
		// -a` and `typeset -a v=()` are all taken and leave the freeze on,
		// and `typeset -ra v=(a); typeset -a v=(x)` is still refused (#6514).
		return false
	}
	if r.AbsentParameter(a.Name) {
		// A name a module reserved and this shell holds no cell for. It is
		// not a scalar the script may retype: the shell being modeled has a
		// real parameter of a real kind under the name, and it refuses the
		// same line — measured 2026-09-12, `typeset -g jobstates=(a)` is
		// `can't change type of autoloaded parameter` before the module is
		// loaded and `read-only variable: jobstates` after it. What this
		// engine has under the name is a refusal rather than a kind, so it
		// cannot tell a scalar from a table here and must not guess the one
		// answer that lets the write through.
		return false
	}
	return r.ask(r.sem().ArrayLiteralOperandRetypesAFrozenScalar,
		"a declaration's array literal replacing a frozen scalar")
}

// awaitForegroundCommand is Runner.WaitForCommand with a seam in it for a
// background job that finishes while the foreground command is still running.
//
// The dialect that reports a finished job the moment it ends reports it *in
// the middle of* a foreground command — measured 2026-09-25 on zsh 5.9.2,
// `sleep 0.3 &` followed by `sleep 1.5; print FGDONE` writes `[1]  + done
// sleep 0.3` and then `FGDONE`, a second apart. This shell wrote it after
// `FGDONE`, because the shell is inside the caller's wait and a wait on one
// pid does not come back for another process (#4531).
//
// So the wait is moved off this goroutine and selected over. Three things make
// that safe rather than merely workable:
//
//   - The hook is **captured before the goroutine starts**, so nothing over
//     there reads a field of this Runner. wait4 on a pid is not tied to the
//     goroutine that calls it.
//   - The notice is written **here**, on the shell's own goroutine, which is
//     the rule Runner.JobEnded states in as many words: the job table, the job
//     numbers and the `+`/`-` markers belong to this goroutine, and the note
//     carries nothing.
//   - This returns only once the wait has answered, so the goroutine never
//     outlives the call.
//
// And it is reached at all only where the axis says the notice arrives at
// once, which is one dialect of five with an option turned on in a session —
// or where the shell has an EXIT trap a fatal signal from outside would be
// handed over for, which gives the wait up and leaves the program running, as
// every reference leaves it (see outsidedeath.go). That is the one ending
// where the goroutine outlives the call, and the process is about to as well.
// Every other route takes the same single call it always took.
func (r *Runner) awaitForegroundCommand(pid int) (Wait, error) {
	// A later program lets go of a death a subshell is holding. See
	// unforkeddeath.go.
	r.aProgramLetsAHeldDeathGo()
	note := r.jobNoticeWake()
	dying := r.abandonsForADeath()
	// And a copy's fatal signal to the body this program runs in. See
	// waitinabody.go.
	copied := r.copysDeathWake()
	// And, in a copy a background body waits for, the body's death. See
	// exittrapinabody.go.
	var body <-chan struct{}
	if r.inbox == nil {
		body = r.bodysDying()
	}
	wait := r.WaitForCommand
	if note == nil && dying == nil && copied == nil && body == nil {
		return wait(pid)
	}
	type answer struct {
		w   Wait
		err error
	}
	answered := make(chan answer, 1)
	go func() {
		w, err := wait(pid)
		answered <- answer{w, err}
	}()
	for {
		select {
		case a := <-answered:
			if dying == nil || !r.deathSentAsTheProgramEnded(dying) ||
				r.inAnUnforkedSubshell() && r.holdTheDeath() {
				return a.w, a.err
			}
			r.waitAbandonedForADeath()
			return Wait{}, errAbandonedForADeath
		case <-note:
			r.writeFinishedJobNotices()
		case <-dying:
			if r.inAnUnforkedSubshell() && r.holdTheDeath() {
				// Waited out instead, inside a subshell the shell runs
				// in its own process. See unforkeddeath.go.
				dying = nil
				continue
			}
			r.waitAbandonedForADeath()
			return Wait{}, errAbandonedForADeath
		case <-copied:
			if r.aCopysSignalEndsThisBody() {
				return Wait{}, errAbandonedForACopysSignal
			}
		case <-body:
			r.giveUpForTheBodysDeath()
			return Wait{}, errAbandonedForTheBodysDeath
		}
	}
}

// failedExpansionStatus says what a failed expansion does to `$?`.
type failedExpansionStatus uint8

const (
	// failedExpansionSetsTheStatus is the fatal status, everywhere but the
	// two places below.
	failedExpansionSetsTheStatus failedExpansionStatus = iota
	// failedExpansionKeepsTheStatus leaves what `$?` held: a declaration's
	// words, which a command substitution among them may have moved.
	failedExpansionKeepsTheStatus
	// failedExpansionLeavesZero leaves 0: a `case`'s subject and patterns.
	failedExpansionLeavesZero
	// failedExpansionKeepsAFailingStatus leaves what `$?` held where that
	// was a failure, and sets the fatal status over a 0: any other simple
	// command's words, in the dialect that says so. See
	// Semantics.FailedExpansionInACommandKeepsAFailingStatus.
	failedExpansionKeepsAFailingStatus
)

// globRefusalSetsItsStatus is for a refusal of the glob phase — an unmatched
// pattern, a qualifier list that will not read — which sets the fatal status
// in a command's words, where another failed expansion keeps a failing one,
// and keeps it in a declaration's words as every failure there does.
// Measured 2026-10-05 on zsh 5.9.2: `(exit 4); print zz*zz` and `(exit 4);
// print *(.zzq)` exit 1, and `(exit 4); local -a x=(zz*zz)` and the same
// with `*(.zzq)` exit 4 (#6067). Undone by the returned function.
func (r *Runner) globRefusalSetsItsStatus() func() {
	if r.failedExpansionStatus != failedExpansionKeepsAFailingStatus {
		return func() {}
	}
	return r.failureSetsItsStatus()
}

// failureSetsItsStatus is for a failure that sets the fatal status wherever
// it is written, until the returned function runs. See
// Runner.failedExpansionStatus.
func (r *Runner) failureSetsItsStatus() func() {
	saved := r.failedExpansionStatus
	r.failedExpansionStatus = failedExpansionSetsTheStatus
	return func() { r.failedExpansionStatus = saved }
}

// failedExpansionStatusIs sets what a failed expansion leaves in `$?` until
// the returned undo runs, where the dialect says a failure there sets no
// status of its own.
func (r *Runner) failedExpansionStatusIs(st failedExpansionStatus) failedExpansionUndo {
	if r.sem().FailedExpansionInADeclarationOrCaseSetsNoStatus != Yes {
		return failedExpansionUndo{}
	}
	undo := failedExpansionUndo{r: r, saved: r.failedExpansionStatus}
	r.failedExpansionStatus = st
	return undo
}

// failedExpansionUndo is failedExpansionStatusIs's undo, and the zero value
// undoes nothing. A value with a method rather than a closure, for
// substLevelUndo's reason: every `case` subject and every arm's patterns set
// one, and the closure was an allocation each time (#6423).
type failedExpansionUndo struct {
	r     *Runner
	saved failedExpansionStatus
}

func (u failedExpansionUndo) undo() {
	if u.r != nil {
		u.r.failedExpansionStatus = u.saved
	}
}

// loadsAnUndefinedFunctionFirst reads the body of a function the shell is
// still waiting for **before** the command's redirections are opened, where
// the dialect does, and reports whether that left nothing to call.
//
// Measured 2026-10-03 on ksh93u+ 2012-08-01, with `fns/bb` holding `echo "bare
// body"` and nothing else, `FPATH=$PWD/fns; typeset -fu bb` first:
//
//	bb >/dev/null 2>/dev/null; echo "after=$?"
//	    `bare body` on the shell's own standard output, then `function,
//	    built-in or type definition for bb not found in …` on its own
//	    standard error, and the script ends at 126
//	{ bb; } 2>/dev/null; echo "after=$?"
//	    `bare body`, nothing on stderr, `after=126` — the group's
//	    redirection is open around the call, so it is the *call's* own
//	    redirections the load stands in front of
//
// So the file runs, and its failure is reported, as part of finding the
// command rather than of running it. zsh reads the file under the call's
// redirections. See Semantics.UndefinedFunctionLoadsBeforeTheRedirections.
//
// The load is the same Runner.loadUndefinedFunction the call site asks; done
// here, it has already taken the mark off, so the second asking finds nothing
// to do.
func (r *Runner) loadsAnUndefinedFunctionFirst(ctx context.Context, argv []string) bool {
	if len(argv) == 0 || r.loadUndefined == nil {
		return false
	}
	if _, ok := r.funcs[r.namespaceFuncLookup(argv[0])]; !ok ||
		r.presentedButSwitchedOff(argv[0]) || r.specialBuiltinOutranksAFunction(argv[0]) ||
		r.reservedWordOutranksAFunction(argv[0]) {
		return false
	}
	// Asked of every call to a function where the dialect installed a loader
	// at all, which is the narrowest place the question can be put without
	// the load having already happened — and a dialect with a loader answers
	// it. The core answers No, which is where the load always was.
	if !r.ask(r.sem().UndefinedFunctionLoadsBeforeTheRedirections,
		"an undefined function's body read before the call's redirections") {
		return false
	}
	if !r.loadUndefinedFunction(ctx, argv[0]) {
		return false
	}
	_, still := r.funcs[argv[0]]
	return !still
}

// chunkReaderLine is where the reader stood once it had read f: the line
// after f's last when the token that ended f was a newline, which the reader
// has consumed, and f's last line itself where the input ran out. See
// Runner.readerStoodAt.
//
// Read from the program text the front end handed over, because a position
// cannot say what character it is at; with no text, or a text the position
// does not fall inside, it is the last line alone.
func (r *Runner) chunkReaderLine(f *syntax.File) int {
	if f == nil || !f.Last.IsValid() {
		return 0
	}
	line := int(f.Last.Line)
	if off := int(f.Last.Offset); off >= 0 && off < len(r.scriptText) && r.scriptText[off] == '\n' {
		line++
	}
	return line + r.lineOrigin
}

// startSimpleCommand is what every simple command does before anything about
// it is expanded: the DEBUG trap, and the per-command answers cleared. It
// reports whether the command is to run at all.
func (r *Runner) startSimpleCommand(ctx context.Context, fired bool) bool {
	if !fired {
		r.runDebugTrap(ctx)
		if r.debugTrapStopped() {
			return false
		}
	}
	r.unspecified, r.expandErr, r.badSubscript, r.assignFailed = false, false, false, false
	r.badRange = false
	r.lettersRefusedTheOperand = false
	r.arithNounsetNamedTheParameter = false
	// Here rather than beside the assignments, which is where it used to be
	// cleared and is the whole of #4589. A command that runs nothing reports
	// what its *last* command substitution reported, and the substitutions in
	// its words run before the ones in its assignments — so a clear placed
	// after the words had already expanded threw away every substitution but
	// an assignment's, and `$(exit 3)` on a line of its own reported 0.
	// See storeTheAssignmentsAlone for the rule and its measurement.
	r.substRan = false
	return true
}

// storeTheAssignmentsAlone is a simple command that came to no words: its
// assignments are made in this shell and outlive it, and its redirections
// are opened and closed around them.
func (r *Runner) storeTheAssignmentsAlone(ctx context.Context, c *syntax.SimpleCmd, argv []string) error {
	// Assignments with no command name persist, which is the difference
	// between `x=1` and `x=1 cmd`.
	//
	// The status cannot be decided until they have run. `x=1` succeeds
	// and `x=$(false)` reports what the substitution reported, which
	// once made zeroing *first* look right — but `$?` on a right-hand
	// side names the command before the assignment, so zeroing first
	// meant `E=$?` read 0. That is the most common idiom in shell and it
	// was silently returning success; /usr/sbin/apachectl exiting 0
	// where it should exit 1 is what surfaced it.
	//
	// So: run them with the previous status still in place, and decide
	// afterwards from whether a substitution reported anything.
	//
	// **And the words count too, not only the assignments** — the same
	// rule reached from the other side, and #4589. A command whose words
	// all expanded away has run nothing either, and it reports the status
	// of the last command substitution it performed, wherever in the
	// command that substitution stood. Runner.substRan is cleared in
	// startSimpleCommand for that reason: by the time control gets
	// here the words have already expanded, and a clear on this line
	// discarded every substitution but an assignment's.
	//
	// The noun is **the last substitution the command ran**, not the
	// last one it was written with, and those two part company in the
	// ordinary way: the words expand before the assignments do. Measured
	// 2026-09-26 from a script file across the whole panel — bash 5.3.20,
	// bash 3.2.57, ksh93u+ 2012-08-01, dash 0.5.12, zsh 5.9.2 and
	// BusyBox ash 1.37.0 — which agree on every row:
	//
	//	false; $(exit 3)                 3  the one substitution
	//	false; $(exit 3) $(exit 0)       0  the last one, and it is zero
	//	false; $(exit 0) $(exit 3)       3  the last one, and it is not
	//	false; $(exit 3)$(exit 4)        4  one word, still the last one
	//	false; $(exit 3) $(echo)         0  it decides having said nothing
	//	false; e=; $e                    0  no substitution, so success
	//	false; e=; $(exit 3) $e          3  an empty word does not reset it
	//	false; X=$(exit 2) $(exit 3)     2  the assignment expands last
	//	false; X=$(exit 0) $(exit 3)     0  …so its zero wins over the word
	//	false; X=$(exit 2) Y=$(exit 4)   4  and the last assignment wins
	//	set -e; $(exit 3); echo after    3, and `after` is not printed
	//
	// Written as `false;` above so that a 0 cannot be the previous
	// command's status left in place, which is the only way to tell this
	// rule from doing nothing at all: our answer used to be 0 either way
	// and the two zero rows looked correct for that reason alone.
	//
	// The one row the panel splits on has a **redirection** in it, and
	// that is a different question with a home of its own: `$(exit 3)
	// >f` runs zsh's null command and reports what *that* did, where the
	// five columns with no such hook report the substitution's 3. See
	// Runner.nullCommand, which takes the command off this path before
	// it ever gets here.
	// Which of the two goes first — these assignments' own right-hand
	// sides or the redirection words — is the disagreement
	// interp/prefixredirorder.go records, asked here for the command
	// that has no word at all. Asked only where both are written, so a
	// bare `>f` and a bare `x=1` ask nothing and no dialect has to have
	// an answer for them.
	redirsFirst := false
	if len(c.Redirs) > 0 && aPrefixIsWritten(c.Assigns) {
		first, answered := r.assignmentsExpandedBeforeTheRedirections()
		if !answered {
			return nil
		}
		redirsFirst = !first
	}
	if redirsFirst {
		put, stop, err := r.openTheBareRedirections(ctx, c, argv)
		// Held open **across the assignments**, which is the other half
		// of opening them first: measured 2026-09-26, `Y=$(echo A >&2)
		// 2> $(echo B >&2; echo /dev/null)` writes `B` alone in dash
		// 0.5.12, zsh 5.9.2 and BusyBox ash 1.37.0, because the `A` goes
		// to the file the command has already opened. bash and ksh93
		// write both, having expanded the right-hand side first.
		defer put()
		if err != nil {
			return err
		}
		if stop {
			// The open failed, and in these columns nothing behind it
			// runs: `X=$(echo A >&2; echo v) > /nope/dir/x` writes no
			// `A` and leaves `X` unset.
			return nil
		}
	}
	// And whether a `.set` or `.append` discipline ran, whose status the
	// assignment answers with — see the block below and
	// Runner.disciplineStatus. Cleared here rather than by the store, so
	// that a hook fired by the *previous* command cannot decide this
	// one's status.
	r.disciplineStatusSet = false
	bareBefore := r.inABareAssignment
	r.inABareAssignment = true
	r.assignAll(ctx, c.Assigns)
	r.inABareAssignment = bareBefore
	if r.ctl == controlReturn && r.substRan {
		// A `return` raised by glob qualifier code in one of the values
		// takes effect once the list is done, and the function leaves at
		// the **list's** status rather than the operand's: 0, or the last
		// substitution's. Measured 2026-10-27 on zsh 5.9.2 in a function,
		// `x=( [ab](e:"return 3":) ) y=$(print side >&2)` leaves 0 with no
		// `side`, `y=$(exit 7) x=( [ab](e:"return 3":N) )` leaves 7, and
		// `y=1` beside either leaves 0 — where this left 3 (#6752). The
		// status that stood as the code began is the last substitution's,
		// since one after the pattern never runs. See
		// Runner.globCodeStatusBefore.
		r.status = r.globCodeStatusBefore
	}
	if r.ctl == controlExit || r.ctl == controlAbandon {
		// A readonly reassignment is fatal in three of the four shells
		// and abandons the statement in the fourth. Zeroing the status
		// here is what made it look survivable: the script stopped, and
		// then reported success for having done so.
		return nil
	}
	if r.expandErr {
		// A right-hand side that could not be expanded is the same
		// failure a command's arguments suffer, reached one block later:
		// the check above this switch runs *before* the assignments do,
		// so nothing had yet failed when it looked. Without this,
		// `x=$(( } ))` reported the arithmetic out loud and left 0 — so
		// `x=$((…)) || handle` never fired and `set -e` never tripped.
		//
		// The same door a command's failure goes through, which is what
		// keeps the two axes it asks from being answered twice: the
		// status is 1 or 2 by dialect, and bash alone gives up the line
		// and carries on at the next. Measured: `x=$(( } )); echo after`
		// prints no `after` anywhere in the panel, and on two lines bash
		// prints it where dash and zsh stop (#1191).
		r.failedExpansion()
		return nil
	}
	if r.disciplineStatusSet {
		// A discipline ran for one of these assignments, and what it
		// returned is what the command reports. Ahead of the
		// substitution's own status rather than beside it: measured on
		// ksh93u+ 2012-08-01, 2026-09-16, `function s.set { return 5; };
		// s=$(false)` is 5 and the same hook returning 0 is 0, so the
		// hook is the answer and not merely a way of failing.
		//
		// The *last* hook to run wins — `a=1 b=2` with a hook on each
		// reports b's and `b=1 a=2` reports a's — which is what
		// recording rather than combining gives.
		//
		// Only the bare assignment reads this. `typeset s=1`, `read s`
		// and `for s in one` fire the very same hook and all report 0
		// there, and each of them reaches its status through a builtin
		// or a clause rather than through here.
		r.status = r.disciplineStatus
	} else if !r.substRan && !r.assignFailed && !r.unspecified {
		// Nothing in them reported, so the assignment itself does, and
		// an assignment that happens cannot fail. One that was *refused*
		// did fail, which is what assignFailed carries: the dialect that
		// reports a readonly reassignment and carries on leaves 1 in
		// `$?`, and zeroing here said the refusal had not happened.
		//
		// After the fatal check above, not before: an assignment that
		// stopped the script has a status of its own and this would
		// report success for it. An assignment *refused* for want of a
		// dialect is the same case reached the other way — the check
		// above this block runs before the assignments do, so without
		// the guard here a refused subscript reported success.
		r.status = 0
	}
	if !redirsFirst {
		put, _, err := r.openTheBareRedirections(ctx, c, argv)
		put()
		if err != nil {
			return err
		}
	}
	// No zeroing here: the status was decided above from what the
	// right-hand sides did. Zeroing here is what once made
	// `set -e; x=$(false)` carry on.
	return nil
}

// assignmentsAloneShortcut switches assignmentsAloneCommand on. A variable
// so a test can run the same script with simpleCommand answering every
// command.
var assignmentsAloneShortcut = true

// assignmentsAlone reports whether c is written as assignments and nothing
// else — `i=$((i + 1))` — which is two of every three commands in a counting
// loop and the shape assignmentsAloneCommand takes.
func assignmentsAlone(c *syntax.SimpleCmd) bool {
	if !assignmentsAloneShortcut || len(c.Args) != 0 || len(c.Redirs) != 0 || len(c.Precommands) != 0 ||
		len(c.Assigns) == 0 {
		return false
	}
	for _, a := range c.Assigns {
		if a.Operand {
			return false
		}
	}
	return true
}

// assignmentsAloneCommand is simpleCommand for a command assignmentsAlone
// accepted: with no word to expand, no redirection and no modifier, what
// simpleCommand does comes down to this, and its frame — several kilobytes,
// set up for the words' loop — is not set up at all (#6496). Each line is
// the one simpleCommand reaches for such a command, in its order; the word
// pass in between makes no change when there are no words.
//
// TestACommandOfAssignmentsAloneAnswersAsSimpleCommandDoes runs the same
// scripts with this on and off, and
// TestTheAssignmentsAloneRoadIsTheOneItWasCheckedAgainst fails when the
// calls simpleCommand makes change, which is the moment to read this again.
func (r *Runner) assignmentsAloneCommand(ctx context.Context, c *syntax.SimpleCmd, fired bool) error {
	waits := r.debugTrapWaitsForTheWords(fired)
	if !r.startSimpleCommand(ctx, fired || waits) {
		return nil
	}
	if waits {
		// The firing that waits for the words waits here for the values to
		// be stored. See Semantics.DebugTrapFiresOnceTheWordsAreExpanded.
		started := r.running
		defer func() {
			if r.ctl == controlNone {
				status := r.status
				r.fireDebugTrapOverTheAssignments(ctx, started, c.Assigns)
				r.status = status
			}
		}()
	}
	defer r.scopeProcSubs()()
	r.dashPrecommand = false
	r.declarationOperands, r.lexedSubscriptOperands, r.sourceClosedSubscriptOperands = nil, nil, nil
	r.declarationArgv = nil
	r.arrayOperands, r.operandWasRejoined = nil, false
	r.operandsTracedInTurn, r.emptyKeyWarningsOwed = false, 0
	if r.ctl == controlExit || r.ctl == controlAbandon {
		return nil
	}
	r.noteInputLevelArgument(nil)
	r.lastArg, r.lastArgSet = "", true
	return r.storeTheAssignmentsAlone(ctx, c, nil)
}
