// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"io"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/blairham/sh/interp"
)

// A fatal signal that arrives from outside has to end this shell the way it
// ends every other one, and the Go runtime will not do it.
//
// dieBySignal covers the signal a script sends *itself*: it puts the kernel's
// default action back before raising, so `kill -QUIT $$` kills the shell
// silently. A signal from another process takes a different road and never
// reaches that code at all — the runtime's own handler is still installed, and
// what it does depends on a classification we get no say in. Signals it calls
// killing, HUP and INT and TERM, it forwards to the default action, which is
// what a shell wants and is why those already work. Signals it calls throwing
// — QUIT, ABRT, ILL, TRAP, SYS, SEGV, BUS, FPE — it turns into a goroutine
// dump on standard error and an exit status of 2.
//
// Measured against the panel, with the shell in the foreground so nothing has
// inherited an ignore: bash, dash and zsh all die of every one of those eight,
// print nothing at all, and leave 128 plus the number. This shell printed a
// page of Go and exited 2 for all eight. There is no disagreement to model and
// no dialect answer to ask for; it is one behavior, and it is the last road
// for the leak internal/panicguard exists to close.
//
// So the front end listens. os/signal is what turns the runtime's handler into
// a delivery this program can act on, and acting on it is dieBySignal — the
// same restore-and-raise the self-signal path already uses, so the two roads
// end in the same place.
//
// On every platform, which it was not: darwin had a file of its own saying the
// front end must not listen there, because asking os/signal for a signal makes
// that runtime open a *pipe* to carry it, on descriptors low enough for a
// script to name — and `exec 3>f` then wrote over the runtime's own end of it,
// killing the shell where it was about to become the command. That was #799.
// driver/lowfds_unix.go keeps the runtime above every number a script can
// name, so the pipe is out of reach and this file has no exception left to
// make. Five of the eight arrive on darwin rather than all eight, for a
// reason that is the kernel's and not ours; driver/die_test.go's
// reachesTheFrontEnd has it measured.
//
// # The signals the runtime drops
//
// There is a third class, and it was the quietest: signals whose default
// action ends a process and which the runtime, with nothing subscribed,
// catches and drops. USR1, USR2, ALRM, VTALRM and XCPU sent from another
// process ended nothing here. Measured 2026-10-29 with `/bin/kill -SIG` from
// another process at a shell parked in a builtin `read` on a pipe, in an
// external `sleep` and in a busy loop: bash 5.3, bash 3.2, ksh93, zsh and dash
// each die of every one of them, in all three places, and print nothing. This
// shell carried on in all fifteen cells (#7046). The watch takes them on and
// answers them as it answers the throwing class.
//
// Three more of that class need more than a subscription, each for a reason of
// its own, and one of them is still not taken:
//
//   - PIPE and XFSZ are what the kernel raises at a write of the shell's
//     *own* — into a pipe nobody reads, or past `ulimit -f` — and a pipeline
//     element, a subshell and a substitution body are this process's writes
//     here, where in every reference shell they are a child's. The copy the
//     kernel raises for one of those arrives exactly as one sent by `kill`
//     does, so a watch that died of it would end the whole shell for a
//     subshell's broken pipe. A shell's own broken pipe, and its own write
//     past the limit, are answered at the write instead (interp's
//     writeSignalAbsorbed and filesizedeath.go).
//
//     XFSZ is taken all the same, because the kernel raises it at a write
//     only past a limit, and a process whose RLIMIT_FSIZE has never been
//     finite has had nothing to write past: every XFSZ it is sent is from
//     outside. So the watch dies of one only while that is true; see
//     fileSizeLimitInForce. PIPE has no such condition — any pipe this
//     process writes can break — so an untrapped PIPE from outside still
//     ends nothing. Telling the kernel's copy from a sent one needs the
//     sender's pid, which only a handler written outside Go could read, and
//     the maintainer decided against one (2026-11-04, #7046).
//   - PROF never reaches os/signal at all: the runtime keeps it for its
//     profiler and answers it before anything subscribed could be told. On
//     darwin a kqueue is told instead and hands it to the watch; on Linux it
//     is put at the kernel's default while the shell does nothing with it.
//     See signalobserver_darwin.go and signalobserver_linux.go.
//
// Until then none of the three ended this shell. Measured 2026-11-04, bash
// 5.3, bash 3.2, ksh93, zsh and dash on macOS, and bash 5.2, ksh93u+m, zsh 5.9
// and dash 0.5.12 on Linux, die of each at 128 plus the number. A shell
// *started* with XFSZ or PROF ignored now dies of one as well, where those
// keep the ignore: the disposition a process was born with is overwritten by
// the runtime before any Go runs, so nothing here can tell, and the maintainer
// accepted that for these signals as #7060 did for USR1 and the rest (#7055).
//
// # A reset puts the watch back
//
// `trap - SIG` is signal.Reset in a shell that owns its process, and Reset
// takes *every* subscription the process has for the signal, the watch's
// among them. For QUIT that let the runtime's throwing default through, and
// `trap 'x' QUIT; trap - QUIT` followed by a QUIT from another process
// printed a goroutine dump where bash 3.2, ksh93, zsh and dash die at 131
// (#7048). And after `trap '' SIG` it was worse, because Reset does not undo
// an ignore: what took the ignore off was a drain that stays subscribed and
// drops what it is handed, so `trap '' TERM; trap - TERM` left a shell no
// TERM from outside could end, where all five die of it (#7047). So the
// front end's half of a reset subscribes the watch again — see watchAgain —
// and the watch decides as it always has, by the shell's table.
//
// # The start does not wait for the dropped class; the first command does
//
// os/signal enables a signal nothing has asked for before by a synchronous
// round trip to the runtime's signal-mask thread, a goroutine locked to an OS
// thread of its own, so each one is about four thread handoffs. The throwing
// class is eight or nine of those. The dropped class is five more on darwin
// and thirty-seven on Linux, where the real-time range is most of it, and with
// HUP that put about 1 ms of CPU on every start on Linux and 1.3 to 1.6 ms of
// wall on the ubuntu runner, in every dialect (#7263, after #7060).
//
// So the throwing class is taken where the watch is set up, as before, and the
// watch's own goroutine takes the dropped class and HUP before it starts
// reading, while the start goes on to the prelude and everything else that
// comes before a script. awaitTheWatch is the join, and nothing that runs a
// command gets past it: a signal sent once the shell has done anything another
// process could see finds every subscription in place, exactly as it did when
// the start waited. Until then an arrival of the dropped class is dropped,
// which is what the runtime already did with it for the whole of the start
// before the watch existed — and nothing outside can have seen the shell
// ready, because nothing has run.
//
// Every hook that changes a disposition joins too, because a subscription
// still in flight would take an ignore it raced away.
//
// # A shell with an EXIT trap takes the death over
//
// Ending the process from this goroutine is right for a shell with nothing to
// run on its way out, and wrong for one with an EXIT trap in a dialect that
// runs one on a death: bash 5.3, bash 3.2 and ksh93 run `trap cleanup EXIT`
// for a TERM, a HUP or a USR1 from another process, at once, wherever they are
// standing, and then die of it. This shell never did (#7054). So before it
// dies the watch offers the signal to the shell — interp.Runner's
// TakesAFatalSignal, which takes it only where there is a trap to run — and
// the shell runs the trap and ends the process itself, through the same
// DieBySignal as a signal it sent itself. TERM and INT, which the runtime
// would end the process with before the watch heard of them, come to the
// watch once the shell first has such a trap: see listenForFatalSignals.
//
// A shell that does not take the death within handOverGrace — one standing
// somewhere nothing gives up for it — has it taken back and dies here, as
// before. A second signal while the trap runs ends the process at once, as it
// ends bash — except in the dialect where it ends only the trap, where it is
// offered as that and the shell leaves as it was leaving (#7064). See
// interp.Semantics.FatalSignalInTheExitTrapEndsOnlyTheTrap.

// fatalSignals are the ones the Go runtime treats as throwing: it prints a
// goroutine dump and exits rather than letting the default action run.
//
// KILL is not among them and could not be: nothing catches it, and nothing
// needs to, since the kernel never lets the runtime see it. The killing class
// — HUP, INT, TERM and the rest — is not here either, because the runtime
// already forwards those to the default action, and taking them over would
// mean reimplementing what already works.
//
// The kernel's own additions are in platformThrowingSignals.
var fatalSignals = append([]os.Signal{
	syscall.SIGQUIT, syscall.SIGILL, syscall.SIGTRAP, syscall.SIGABRT,
	syscall.SIGBUS, syscall.SIGFPE, syscall.SIGSEGV, syscall.SIGSYS,
}, platformThrowingSignals...)

// discardedSignals are the ones whose default action ends a process and
// which the runtime catches and drops when nothing has subscribed: a shell
// sent one from outside carried on as though nothing had happened.
//
// XFSZ is answered only while no file-size limit has been in force, and PIPE
// and PROF belong to the class and are left out of it on purpose; see the file
// comment above. The kernel's own additions are in platformDiscardedSignals.
var discardedSignals = append([]os.Signal{
	syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGALRM, syscall.SIGVTALRM,
	syscall.SIGXCPU, syscall.SIGXFSZ,
}, platformDiscardedSignals...)

// killingSignals are the ones the runtime itself ends the process with, which
// is why the watch does not subscribe to them at the start. A reset puts the
// watch on them all the same — see watchAgain — because after an ignore the
// runtime's default is no longer what answers them.
var killingSignals = []syscall.Signal{syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM}

// fatalWatch is this process's own handling of those signals.
//
// One for the process, and that is the honest model rather than a shortcut: a
// signal disposition belongs to the process, there is one process, and a
// second registration would be a second goroutine racing the first to end it.
// The shell it asks about is a pointer that moves, because a front end builds
// a Runner per invocation and a test binary builds hundreds — what matters is
// that the question reaches whichever shell is running now.
//
// # A run that returns takes the watch down
//
// And when no shell is running, nothing does: the watch lasts as long as
// something keeps it — a run of [MainArgs] for the length of that run, and a
// binary's main for good, through [KeepFatalSignalWatch]. Once the last run
// ends with nothing else keeping it, the watch's subscriptions are stopped, its
// goroutine ends, and the next run sets it up again.
//
// It stayed up once, and a test binary is where that showed. Any test that
// ran MainArgs in its own process left the watch behind for the rest of the
// binary, still asking the shell that run had built — so a later test that
// trapped USR1 in a library Runner and sent the test process a real one from
// another process had the dead shell answer "not trapped", and the watch
// killed the whole test binary with no test named (#7370). The front end
// assumes it owns the process; a run that has returned no longer does.
//
// A binary is not changed by it. [Main] keeps the watch before its run and
// ends the process after, and `cmd/sh`, whose main reads flags of its own and
// then calls MainArgs, keeps it as well — so a signal from outside while it
// shuts its plugins down after the run still ends it the way it did.
var fatalWatch struct {
	// mu guards setting the watch up and taking it down, and every
	// subscription made to ch: a run that subscribes on its way through
	// must never reach a channel another run has just stopped. All but the
	// half the watch's goroutine takes at the start, which a take-down
	// waits for instead; see letGoOfTheWatch.
	mu sync.Mutex
	// keepers counts what is keeping the watch up: each run of MainArgs
	// while it runs, and a binary's main for good. See keepTheWatch.
	keepers int
	// born reads bornIgnoring, once for the process: what it was born
	// ignoring does not change because a run came and went.
	born sync.Once
	// traps answers whether the current shell has a trap for a signal. Nil
	// until a shell that owns the process has been built.
	traps atomic.Pointer[func(syscall.Signal) bool]
	// held answers whether the current shell is holding an interrupt while
	// a foreground program runs. See interp.Runner.InterruptHeld.
	held atomic.Pointer[func() bool]
	// ignores answers whether the current shell, with no trap for a signal,
	// does nothing at all with it. See interp.Runner.IgnoresUntrapped.
	ignores atomic.Pointer[func(syscall.Signal) bool]
	// hangup answers whether the current shell, with no trap for SIGHUP,
	// ends the way `exit` does rather than by the signal, and with which
	// status. See interp.Runner.UntrappedHangupExit.
	hangup atomic.Pointer[func() (int, bool)]
	// takes hands the current shell a death it has an EXIT trap to run
	// first. See interp.Runner.TakesAFatalSignal.
	takes atomic.Pointer[takesAFatalSignal]
	// alarm answers whether the current shell, with no trap for SIGALRM,
	// ends on it as a timeout, and says what to write where. See
	// interp.Runner.TimesOutOnAnAlarm.
	alarm atomic.Pointer[alarmTimeout]
	// bornIgnoring is what the process was ignoring when the watch was first
	// set up, for the two signals the runtime lets an inherited ignore stand
	// for. Written once, before the watch first starts, and only read after.
	bornIgnoring map[syscall.Signal]bool
	// holding is set once the watch has been subscribed to SIGINT for a shell
	// that holds one, so a shell that never does keeps the runtime's default.
	// Cleared with the watch, since a stop takes that subscription too.
	holding bool
	// ch is the watch's subscription, kept so a start that had to ignore
	// a signal can hand it back. See startWithDispositions. Nil while there
	// is no watch, and closed when one is taken down, which is what ends its
	// goroutine.
	ch chan os.Signal
	// settled is closed once the watch holds every subscription it takes
	// at the start. Nil while there is no watch, and set with ch. See
	// awaitTheWatch.
	settled chan struct{}
	// unobserve ends what observeTheUnforwarded started for this watch, or
	// is nil. Written by the watch's goroutine before it closes settled, and
	// read only after a wait on settled.
	unobserve func()
}

// KeepFatalSignalWatch keeps the watch for fatal signals up for the rest of
// the process, past the end of any one run.
//
// [Main] already does, and it is exported for the main that does not go
// through Main — the same one [TuneCollector] is exported for. Without it a
// main that calls [MainArgs] has the watch taken down as the run returns, and
// whatever it does between that and its exit is answered by the runtime: a
// QUIT from outside writes a goroutine dump where every shell in the panel
// dies quietly. A test calls MainArgs and nothing else, so its process is left
// as it was found.
//
// It changes process-wide state, so only a binary's main may call it.
func KeepFatalSignalWatch() { keepTheWatch() }

// keepTheWatch keeps the watch up until the function it returns is called,
// and takes it down then if nothing else is keeping it.
//
// It does not set the watch up: that is watchFatalSignals, when a shell that
// owns the process is built. A run that never builds one — `--version`, or a
// Shell with KeepProcess set — keeps nothing up and takes down only a watch
// some other route left with nobody keeping it.
func keepTheWatch() (letGo func()) {
	fatalWatch.mu.Lock()
	fatalWatch.keepers++
	fatalWatch.mu.Unlock()
	return letGoOfTheWatch
}

// letGoOfTheWatch is what keepTheWatch returns.
func letGoOfTheWatch() {
	fatalWatch.mu.Lock()
	defer fatalWatch.mu.Unlock()
	fatalWatch.keepers--
	if fatalWatch.keepers > 0 || fatalWatch.ch == nil {
		return
	}
	// Stop first: once it returns nothing more reaches ch, so closing it is
	// safe, and with no subscription of the watch's left the runtime answers
	// each signal as it did before there was one — a library Runner's own
	// subscription being the only one told. Every other subscription to ch
	// is made under mu and finds it nil from here on.
	//
	// What the shell's answers were is left in place: an arrival from the
	// run's last moments may still be in the buffer, and it is answered as
	// that shell would have answered it. The next run replaces them.
	//
	// The one subscription to ch not made under mu is the half the watch's
	// goroutine takes at the start, so the stop waits for it: a run that
	// ended before its first command could otherwise have that half land
	// after the stop, on a channel closed here. It is a wait for something
	// already under way, and once a command has run it has already landed.
	<-fatalWatch.settled
	if fatalWatch.unobserve != nil {
		// First, so nothing the observer passes on afterwards is answered:
		// on darwin it stops the kqueue, which finds ch gone from the watch
		// if it was about to hand anything over; on Linux it puts the
		// runtime's handler for PROF back.
		fatalWatch.unobserve()
		fatalWatch.unobserve = nil
	}
	signal.Stop(fatalWatch.ch)
	close(fatalWatch.ch)
	fatalWatch.ch, fatalWatch.settled, fatalWatch.holding = nil, nil, false
	forgetSignalsSent()
	// HUP and INT are the two the runtime lets an ignore stand for, and it
	// tells an inherited ignore from its own handler by what the disposition
	// was when a subscription last put that handler on. A shell that ignored
	// one — for a child's start, or for `trap ''` — and then handed it back to
	// the watch (handBack, watchAgain) left the ignore recorded there, so the
	// stop above put SIG_IGN back, and every command the process started
	// afterwards was born ignoring it. In a test binary that was every shell
	// half a later test re-executes, which then lived through the interrupt
	// it was sent to die of.
	//
	// So where the process was not born ignoring it, the default goes back and
	// a subscription taken and dropped puts the runtime's own handler on over
	// it, now recorded over the default: how the signal stood before there was
	// a watch.
	for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGINT} {
		if fatalWatch.bornIgnoring[sig] || !ignoredByTheKernel(sig) {
			continue
		}
		if restoreDefaultDisposition(sig) != nil {
			continue
		}
		c := make(chan os.Signal, 1)
		signal.Notify(c, sig)
		signal.Stop(c)
	}
}

// subscribeTheWatch puts the watch on sigs, where there is a watch to put on
// them, and reports whether there was.
func subscribeTheWatch(sigs ...os.Signal) bool {
	fatalWatch.mu.Lock()
	defer fatalWatch.mu.Unlock()
	if fatalWatch.ch == nil {
		return false
	}
	signal.Notify(fatalWatch.ch, sigs...)
	return true
}

// holdTheRestOfTheWatch, when set, runs on the watch's goroutine before it
// takes the dropped class. Nil outside tests: it is how one holds that half
// back for longer than a start takes, to show nothing runs before it lands.
var holdTheRestOfTheWatch func()

// ignoredOnEntry is interp.Runner.IgnoredOnEntry for a shell that owns the
// process: what bornIgnoring recorded, which is HUP and INT, the two the
// runtime leaves an inherited ignore readable for (#7055). Only asked after
// watchFatalSignals, which records it once for the process and never again.
func ignoredOnEntry(sig syscall.Signal) bool {
	return fatalWatch.bornIgnoring[sig]
}

// watchFatalSignals arranges for an untrapped fatal signal from outside to end
// this process the way it ends any other shell.
//
// Called only where the front end owns the process — the same condition as
// ReplaceProcess and DieBySignal, and for the same reason. A Runner embedded in
// another program must not take that program's signal handling away from it on
// the say-so of a shell it happens to be running.
func watchFatalSignals(r *interp.Runner) {
	fatalWatch.mu.Lock()
	defer fatalWatch.mu.Unlock()
	traps := r.TrapsSignal()
	fatalWatch.traps.Store(&traps)
	held := r.InterruptHeld()
	fatalWatch.held.Store(&held)
	hangup := r.UntrappedHangupExit()
	fatalWatch.hangup.Store(&hangup)
	tellTheWatchWhatTheShellIgnores(r)
	r.HoldInterrupts = holdInterrupts
	r.SettleInterrupts = settleInterrupts
	r.SettleDeaths = settleDeaths
	if fatalWatch.ch == nil {
		// Read before anything here first subscribes, because a subscription
		// is what would take an inherited ignore away. `nohup` is the shape:
		// a HUP ignored at the start stays ignored, and a reset does not
		// hand it to the watch either. See watchAgain.
		fatalWatch.born.Do(func() {
			fatalWatch.bornIgnoring = map[syscall.Signal]bool{}
			for _, sig := range killingSignals {
				fatalWatch.bornIgnoring[sig] = signal.Ignored(sig)
			}
		})
		// Buffered, because os/signal drops an arrival rather than blocking
		// and there are a dozen and more of these. Nothing here is slow, but
		// a shell being killed is not the moment to depend on that. One more
		// for the PROF darwin's observer hands over.
		ch := make(chan os.Signal, len(fatalSignals)+len(discardedSignals)+len(killingSignals)+1)
		fatalWatch.ch = ch
		// Primed first, so that an arrival in the gap of a later ignore of
		// one of these is dropped rather than ending the shell; see
		// primeTheForward.
		notifyPrimed(ch, fatalSignals...)
		// And the dropped class, which the goroutine below subscribes to:
		// primed here, on the start's own path, where nothing else can have
		// subscribed to them yet for the ignore to take away.
		primeAhead(discardedSignals...)
		settled := make(chan struct{})
		fatalWatch.settled = settled
		hangup := !fatalWatch.bornIgnoring[syscall.SIGHUP]
		go runTheWatch(ch, hangup, settled)
	}
}

// runTheWatch is the watch's goroutine: it takes the rest of the subscriptions,
// closes settled, and then answers every arrival on ch. hangup says whether it
// subscribes to HUP itself.
func runTheWatch(ch chan os.Signal, hangup bool, settled chan struct{}) {
	// Here rather than before the `go`, so the start does not wait
	// a round trip per signal for them; see the file comment.
	if holdTheRestOfTheWatch != nil {
		holdTheRestOfTheWatch()
	}
	signal.Notify(ch, discardedSignals...)
	if hangup {
		// HUP is the runtime's to end the process with, and it
		// does — by the signal. One shell in the panel ends on it
		// the way `exit 1` ends it instead, from outside as from a
		// `kill` the script sent itself, so the watch has to be
		// the one to answer it. See
		// interp.Semantics.HangupIsAnOrderlyExit.
		signal.Notify(ch, syscall.SIGHUP)
	}
	// What the process was born with, for XFSZ; see
	// fileSizeLimitInForce.
	noteTheFileSizeLimit()
	// And the two os/signal is never told about. Before the join,
	// like every subscription here: a PROF sent once the shell has
	// run anything must find the observer, or the default, in place.
	fatalWatch.unobserve = observeTheUnforwarded(ch)
	close(settled)
	for s := range ch {
		if done, ok := s.(answeredSoFar); ok {
			close(done)
			continue
		}
		sig, ok := s.(syscall.Signal)
		if !ok {
			continue
		}
		switch sig {
		case syscall.SIGINT:
			interruptsHeard.note()
		case syscall.SIGTERM:
			deathsHeard.note()
		}
		if traps := fatalWatch.traps.Load(); traps != nil && (*traps)(sig) {
			// The script has claimed it, and interp's own
			// registration has been handed the same arrival. Two
			// channels are told; only one of them may act.
			continue
		}
		if ignores := fatalWatch.ignores.Load(); ignores != nil && (*ignores)(sig) {
			// Ignored by the shell itself, which is not the same as
			// trapped: no handler runs, and nothing dies. See
			// interp.Runner.IgnoresUntrapped.
			continue
		}
		if sig == syscall.SIGXFSZ && fileSizeLimitInForce() {
			// Possibly the kernel's copy of a write of the shell's
			// own past the limit, which the write answered — a
			// subshell's, say, which must not end the shell.
			continue
		}
		if sig == syscall.SIGINT && beforeTheWatchAnswersAnInterrupt != nil {
			beforeTheWatchAnswersAnInterrupt()
		}
		if held := fatalWatch.held.Load(); sig == syscall.SIGINT && held != nil && (*held)() {
			// Held until the program the shell waits for is done,
			// which decides whether the shell dies of it. See
			// interp.Semantics.InterruptWaitsForTheProgram.
			continue
		}
		if sig == syscall.SIGTERM && beforeTheWatchAnswersADeath != nil {
			beforeTheWatchAnswersADeath()
		}
		if takes := fatalWatch.takes.Load(); takes != nil && handedOver(*takes, sig) {
			// The shell has an EXIT trap to run first and has taken
			// the death; it ends the process itself once the trap
			// has run. See interp/outsidedeath.go.
			continue
		}
		if alarm := fatalWatch.alarm.Load(); sig == syscall.SIGALRM && alarm != nil {
			if say, status, timesOut := alarm.answer(); timesOut {
				// Not a death in this dialect's interactive shell:
				// measured 2026-10-30, zsh 5.9.2 at a prompt writes
				// `zsh: timeout` and exits 14 for an ALRM from
				// another process, where bash, dash and ash die of
				// it and ksh93 carries on (#7058).
				_, _ = io.WriteString(alarm.stderr, say)
				os.Exit(status)
			}
		}
		if hangup := fatalWatch.hangup.Load(); sig == syscall.SIGHUP && hangup != nil {
			if status, exits := (*hangup)(); exits {
				// Not a death in this dialect: measured 2026-10-29,
				// zsh 5.9.2 leaves 1 for a HUP from another process
				// in a `read`, an external `sleep` and a busy loop,
				// where bash 5.3, bash 3.2, ksh93 and dash die of it
				// at 129 (#7046).
				os.Exit(status)
			}
		}
		// Untrapped, so the shell dies of it — silently, with the
		// status a shell killed by a signal leaves, which is what
		// dieBySignal is already for. It does not return.
		_ = dieBySignal(sig)
	}
}

// answeredSoFar is not a signal. Queued on the watch's channel behind the
// arrivals os/signal has already handed it, it is closed once the watch has
// answered everything ahead of it, so it is never closed if one of those
// arrivals is a death. It is how the end of a hold waits for an interrupt
// already on its way (#7556; see settleInterrupts), and how a test learns the
// watch has answered without letting its process end first (#7391; see
// WatchHasAnsweredForTest).
type answeredSoFar chan struct{}

func (answeredSoFar) String() string { return "what the watch has answered so far" }

func (answeredSoFar) Signal() {}

// awaitTheWatch waits until the watch holds every subscription it takes at the
// start: the join for the half its goroutine takes. Called before the first
// command a shell runs and by every hook that changes a disposition, and
// immediate once the watch has settled or where there is no watch at all.
//
// Not under mu while it waits: the goroutine it waits for takes no lock, and
// a caller holding mu would keep every other subscription waiting with it.
func awaitTheWatch() {
	fatalWatch.mu.Lock()
	settled := fatalWatch.settled
	fatalWatch.mu.Unlock()
	if settled != nil {
		<-settled
	}
}

// watchWhatTheShellIgnores tells the watch what the shell ignores untrapped,
// and subscribes it to SIGTERM where an interactive shell ignores that too.
//
// Called again once the invocation has said whether the shell is
// interactive, because the answer is taken as the shell stood — see
// interp.Runner.IgnoresUntrapped. TERM is the runtime's to end the process
// with until then, which is right for every shell that is not interactive;
// an interactive one ignores it in every column of the panel, measured
// 2026-10-16 with `sh -c 'kill -TERM $PPID'` at a pseudo-terminal (#6718).
//
// Not where the process was born ignoring TERM: subscribing would take that
// ignore away from every child, and the shell ignores it anyway.
func watchWhatTheShellIgnores(r *interp.Runner) {
	fatalWatch.mu.Lock()
	defer fatalWatch.mu.Unlock()
	tellTheWatchWhatTheShellIgnores(r)
}

// tellTheWatchWhatTheShellIgnores is watchWhatTheShellIgnores with
// fatalWatch.mu already held.
func tellTheWatchWhatTheShellIgnores(r *interp.Runner) {
	ignores := r.IgnoresUntrapped()
	fatalWatch.ignores.Store(&ignores)
	// And whether it takes a death over, which is never at a prompt: taken
	// again here for the same reason. See interp.Runner.TakesAFatalSignal.
	takes := takesAFatalSignal(r.TakesAFatalSignal())
	fatalWatch.takes.Store(&takes)
	// And whether an alarm ends it as a timeout, which only an interactive
	// shell does: taken again here for the same reason.
	alarm := alarmTimeout{answer: r.TimesOutOnAnAlarm(), stderr: r.Stderr}
	if alarm.stderr == nil {
		alarm.stderr = io.Discard
	}
	fatalWatch.alarm.Store(&alarm)
	if r.Interactive && fatalWatch.ch != nil && !signal.Ignored(syscall.SIGTERM) {
		signal.Notify(fatalWatch.ch, syscall.SIGTERM)
	}
}

// holdInterrupts is interp.Runner.HoldInterrupts for a shell that owns the
// process: SIGINT comes to the watch, which asks the shell before dying of
// it, rather than ending the process where the runtime's default would.
func holdInterrupts() {
	awaitTheWatch()
	fatalWatch.mu.Lock()
	defer fatalWatch.mu.Unlock()
	if fatalWatch.ch == nil || fatalWatch.holding {
		return
	}
	fatalWatch.holding = true
	if !signal.Ignored(syscall.SIGINT) {
		signal.Notify(fatalWatch.ch, syscall.SIGINT)
	}
	noteInterruptsSent()
}

// settleInterrupts is interp.Runner.SettleInterrupts for a shell that owns the
// process: it returns once the watch has answered every SIGINT the process had
// received when it was called, so one a program sent as it exited is answered
// while the shell still holds it (#7556).
//
// No timer: signal.Stop on a subscription of its own returns only once
// os/signal has handed everything the runtime had received to every channel,
// and the marker queued behind those on the watch's channel is closed once the
// watch has answered them. Before that flush it waits for what the runtime has
// yet to have: a SIGINT darwin's kqueue says was sent (interruptsent_darwin.go),
// and one a thread is still between taking and handling on Linux
// (signalinflight_linux.go, #7956).
func settleInterrupts() {
	if asTheHoldEnds != nil {
		asTheHoldEnds()
	}
	fatalWatch.mu.Lock()
	holding := fatalWatch.ch != nil && fatalWatch.holding
	fatalWatch.mu.Unlock()
	if !holding {
		return
	}
	awaitInterruptsSent()
	awaitInterruptsInFlight()
	answeredSoFarFor(syscall.SIGINT, true)
}

// settleDeaths is interp.Runner.SettleDeaths for a shell that owns the
// process: it returns once the watch has answered every signal the process
// had received when it was called, so a death a program sent as it exited is
// handed over before the shell decides its wait was not given up (#7767). An
// answer that is a handover returns at once, as settleInterrupts' does.
//
// Flushed through TERM, which the watch holds wherever the shell can take a
// death and the process was not born ignoring it: a subscription of the
// probe's own to a signal nobody else had would catch, for a moment, one
// that should have ended the process. signal.Stop flushes every signal, not
// only the one it was handed.
//
// And, where the kernel can say a TERM was sent that the runtime has yet to
// have, it waits for that first, as awaitInterruptsSent does for SIGINT: see
// interruptsent_darwin.go. Linux cannot say that, but can say whether a
// thread is still between taking one and the runtime's handler finishing
// with it, and that is waited out too: see signalinflight_linux.go.
func settleDeaths() {
	if asTheWaitSettles != nil {
		asTheWaitSettles()
	}
	fatalWatch.mu.Lock()
	up := fatalWatch.ch != nil
	fatalWatch.mu.Unlock()
	if !up {
		return
	}
	if passed := deathsToAwait(); passed != nil {
		grace := time.NewTimer(sentButUnheardGrace)
		select {
		case <-passed:
		case <-waitingOnTheShell():
		case <-grace.C:
		}
		grace.Stop()
	}
	awaitDeathsInFlight()
	answeredSoFarFor(syscall.SIGTERM, true)
}

// deathsHeard counts the SIGTERMs the watch has had from the runtime.
var deathsHeard heardCount

// deathsLook is what deathsToAwait keeps between settles: deathsHeard as it
// stood just before the kernel was last asked.
var deathsLook struct {
	mu    sync.Mutex
	heard uint64
}

// deathsToAwait asks the kernel whether a SIGTERM was sent since it was last
// asked, and returns a channel closed once the runtime has handed the watch
// one sent since then — or nil, where none was or the process ignores it.
func deathsToAwait() <-chan struct{} {
	deathsLook.mu.Lock()
	defer deathsLook.mu.Unlock()
	before := deathsLook.heard
	deathsLook.heard = deathsHeard.load()
	if deathsSent() == 0 || signal.Ignored(syscall.SIGTERM) {
		return nil
	}
	return deathsHeard.past(before)
}

// interruptsHeard counts the SIGINTs the watch has had from the runtime.
var interruptsHeard heardCount

// heardCount is a count that can be waited on.
type heardCount struct {
	mu   sync.Mutex
	n    uint64
	more chan struct{} // closed at the next note, or nil
}

func (h *heardCount) note() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.n++
	if h.more != nil {
		close(h.more)
		h.more = nil
	}
}

func (h *heardCount) load() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.n
}

// past returns a channel closed once the count is past than.
func (h *heardCount) past(than uint64) <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.n > than {
		c := make(chan struct{})
		close(c)
		return c
	}
	if h.more == nil {
		h.more = make(chan struct{})
	}
	return h.more
}

// interruptsLook is what awaitInterruptsSent keeps between ends of a hold.
var interruptsLook struct {
	mu sync.Mutex
	// heard is interruptsHeard as it stood just before the kernel was last
	// asked: any SIGINT sent after that asking is heard after it.
	heard uint64
}

// sentButUnheardGrace bounds the wait for a SIGINT the kernel says was sent.
// It is never reached by one the runtime hands over, which ends the wait at
// once; it is there for one that will never be handed over, sent in the
// window of a child's start while the shell ignored it.
const sentButUnheardGrace = time.Second

// awaitInterruptsSent returns once the runtime has handed the watch every
// SIGINT the kernel says was sent since the last end of a hold, where the
// kernel can say so: see interruptsent_darwin.go. For answeredSoFarFor's
// reason it also returns once the watch is waiting on the shell.
func awaitInterruptsSent() {
	passed := interruptsToAwait()
	if passed == nil {
		return
	}
	grace := time.NewTimer(sentButUnheardGrace)
	defer grace.Stop()
	select {
	case <-passed:
	case <-waitingOnTheShell():
	case <-grace.C:
	}
}

// interruptsToAwait asks the kernel whether a SIGINT was sent since it was
// last asked, and returns a channel closed once the runtime has handed the
// watch one sent since then — or nil, where none was or the shell ignores it.
func interruptsToAwait() <-chan struct{} {
	interruptsLook.mu.Lock()
	defer interruptsLook.mu.Unlock()
	before := interruptsLook.heard
	interruptsLook.heard = interruptsHeard.load()
	if interruptsSent() == 0 || signal.Ignored(syscall.SIGINT) {
		return nil
	}
	return interruptsHeard.past(before)
}

// asTheHoldEnds, when set, runs as settleInterrupts starts. Nil outside tests:
// it is how one lets an interrupt the watch is made to sit on through, once the
// hold it arrived during is ending.
var asTheHoldEnds func()

// beforeTheWatchAnswersAnInterrupt, when set, runs on the watch's goroutine
// before it answers a SIGINT. Nil outside tests: it is how one makes the
// watch hear of an interrupt late, as it does under load.
var beforeTheWatchAnswersAnInterrupt func()

// asTheWaitSettles, when set, runs as settleDeaths starts, and
// beforeTheWatchAnswersADeath on the watch's goroutine before it answers a
// SIGTERM. Nil outside tests: together they make the watch hear of a death
// late, as it does under load, and let it through once the wait it was sent
// during is ending.
var (
	asTheWaitSettles            func()
	beforeTheWatchAnswersADeath func()
)

// answeredSoFarFor returns once the watch, where one is up, has answered every
// arrival of sig this process had received when it was called. With no watch
// up it returns at once, and where the watch's answer is a death it does not
// return at all. With giveWay it also returns once the watch is waiting
// for the shell to take a death, which a caller on the shell's side must not
// hold up.
func answeredSoFarFor(sig os.Signal, giveWay bool) {
	// signal.Stop returns only once os/signal has handed every arrival the
	// runtime had received to every subscribed channel, the watch's among
	// them: sigbook.Settle, for one signal.
	if !signal.Ignored(sig) {
		probe := make(chan os.Signal, 1)
		signal.Notify(probe, sig)
		signal.Stop(probe)
	}
	// Under mu, so the watch cannot be taken down and ch closed between the
	// look and the send.
	fatalWatch.mu.Lock()
	ch := fatalWatch.ch
	if ch == nil {
		fatalWatch.mu.Unlock()
		return
	}
	done := make(answeredSoFar)
	ch <- done
	fatalWatch.mu.Unlock()
	var busy <-chan struct{}
	if giveWay {
		busy = waitingOnTheShell()
	}
	select {
	case <-done:
	case <-busy:
		// The watch is waiting for the shell to take a death it handed
		// over, and has answered every arrival ahead of that one. The
		// shell is on its way out, and waiting for the rest would keep it
		// from taking the death the watch waits on until the grace ran out.
	}
}

// watchBusy says when the watch is waiting on the shell, in handedOver, so
// that the shell does not wait on the watch in turn.
var watchBusy struct {
	mu     sync.Mutex
	busy   bool
	notify chan struct{}
}

// waitingOnTheShell returns a channel that is closed once the watch is
// waiting on the shell, and already closed if it is now.
func waitingOnTheShell() <-chan struct{} {
	watchBusy.mu.Lock()
	defer watchBusy.mu.Unlock()
	if watchBusy.busy {
		c := make(chan struct{})
		close(c)
		return c
	}
	if watchBusy.notify == nil {
		watchBusy.notify = make(chan struct{})
	}
	return watchBusy.notify
}

// handingOver marks the watch as waiting on the shell until the function it
// returns is called.
func handingOver() (done func()) {
	watchBusy.mu.Lock()
	watchBusy.busy = true
	if watchBusy.notify != nil {
		close(watchBusy.notify)
		watchBusy.notify = nil
	}
	watchBusy.mu.Unlock()
	return func() {
		watchBusy.mu.Lock()
		watchBusy.busy = false
		watchBusy.mu.Unlock()
	}
}

// watchAgain puts the watch back on a signal a reset took it off, so that an
// untrapped arrival from outside ends the shell again. See the file comment
// for the two ways a reset left one that did not.
//
// Only a signal the watch answers, and not one the process was born ignoring:
// a subscription takes an ignore away, and the ignore `nohup` hands a shell
// is one every column but zsh keeps through `trap - HUP`. Measured
// 2026-10-29, `trap "" HUP; exec <shell> -c 'trap - HUP; …'` and then a HUP
// from outside: bash 5.3, bash 3.2, ksh93 and dash carry on. zsh's reset is
// the default action, which interp asks about as
// Semantics.QuitResetRestoresTheDefault for the two signals it is measured on.
//
// What the watch then does with an arrival is what it always does: the
// shell's trap table, its untrapped ignores and a held interrupt each come
// before the death, so a subscription here is never itself a death.
func watchAgain(sig syscall.Signal) {
	awaitTheWatch()
	if sig == syscall.SIGPROF {
		// Not a subscription, which PROF never answers: on Linux the
		// default again, and on darwin the observer never went away. See
		// signalobserver_linux.go.
		fatalWatch.mu.Lock()
		defer fatalWatch.mu.Unlock()
		if fatalWatch.ch != nil {
			profToItsDefault()
		}
		return
	}
	if fatalWatch.bornIgnoring[sig] || !watched(sig) {
		return
	}
	subscribeTheWatch(sig)
}

// handleSignal is interp.Runner.HandleSignal for a shell that owns the
// process: a top-level `trap` with a body for sig.
//
// Only PROF needs anything. On Linux it is at the kernel's default while
// nothing is arranged for it, and a handler set over that default would never
// see it — the kernel would end the process first. So the runtime's handler
// goes back, which hears no PROF from outside either, but does not die of one
// (#7056 leaves that cell open by decision; see signalobserver_linux.go).
func handleSignal(sig syscall.Signal) {
	awaitTheWatch()
	if sig == syscall.SIGPROF {
		profToTheRuntime()
	}
}

// watched reports whether the watch answers sig at all.
func watched(sig syscall.Signal) bool {
	for _, list := range [][]os.Signal{fatalSignals, discardedSignals} {
		for _, s := range list {
			if s == sig {
				return true
			}
		}
	}
	for _, s := range killingSignals {
		if s == sig {
			return true
		}
	}
	return false
}

// alarmTimeout is interp.Runner.TimesOutOnAnAlarm's answer and the stream the
// shell writes its diagnostics to, where the watch says what the shell would.
//
// Ended by the watch rather than handed over, so it runs no EXIT trap and the
// location it writes is the shell's name alone. That is zsh's answer at a
// prompt, which is where the signal comes from in practice — a TMOUT is a
// prompt's timer — and it is short of zsh's under `-i -c` while a command
// runs, which writes `zsh:1: timeout` and runs the trap.
type alarmTimeout struct {
	answer func() (say string, status int, timesOut bool)
	stderr io.Writer
}

// takesAFatalSignal is interp.Runner.TakesAFatalSignal's answer.
type takesAFatalSignal func(sig syscall.Signal) (claimed <-chan struct{}, revoke func() bool, taken bool)

// handOverGrace is how long the watch waits for a shell it has handed a death
// to take it, before taking it back and ending the process without the EXIT
// trap, as it did before the shell could take one at all.
//
// The shell takes it at its next command, and the waits it spends its time in
// are given up for it, so a taken death is taken in microseconds; the grace
// is for a wait nothing gives up — a write into a pipe nobody reads, say —
// where the alternative is a shell that the signal does not end at all. It is
// generous against a loaded machine for that reason: running out early costs
// the script its cleanup, and running out late costs a shell nothing could
// hand the death to this long, once.
const handOverGrace = 2 * time.Second

// handedOver offers sig to the shell as a death to take, and reports whether
// it took it: false where it had nothing to run first, and false where it did
// not take it within handOverGrace, which the watch then answers as it
// answers any other untrapped fatal signal.
func handedOver(takes takesAFatalSignal, sig syscall.Signal) bool {
	claimed, revoke, taken := takes(sig)
	if !taken {
		return false
	}
	defer handingOver()()
	grace := time.NewTimer(handOverGrace)
	defer grace.Stop()
	select {
	case <-claimed:
		return true
	case <-grace.C:
		// Taken back unless the shell took it in the meantime, in which case
		// the shell is the one ending the process.
		return !revoke()
	}
}

// listenForFatalSignals is interp.Runner.ListenForFatalSignals for a shell that
// owns the process: TERM and INT come to the watch, which offers them to the
// shell before dying of them, rather than ending the process where the
// runtime's default would.
//
// Not a signal the process was born ignoring, nor one the shell ignores now:
// a subscription takes an ignore away, from every child as well. A reset
// subscribes the watch again — see watchAgain.
func listenForFatalSignals() {
	awaitTheWatch()
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		if !fatalWatch.bornIgnoring[sig] && !signal.Ignored(sig) && subscribeTheWatch(sig) &&
			sig == syscall.SIGTERM {
			noteDeathsSent()
		}
	}
}
