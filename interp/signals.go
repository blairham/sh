// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"cmp"
	"context"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/blairham/sh/internal/sigbook"
)

// Signal traps.
//
// A shell does not run a handler the moment the signal arrives. It finishes
// what it is doing and runs the handler between commands — measured: a child
// started before the signal still prints its output first, in all four shells.
// So arrival is recorded here and delivery happens in stmt, which is the only
// place that knows a command has finished.
//
// Every signal this shell knows is a word `trap` takes, KILL and STOP
// included — and those two are taken and then never fired, which is a promise
// about the *word* and not about the handler.
//
// That reads like a lie and is not one, because there is no honest
// alternative. Nothing in any process can catch SIGKILL or SIGSTOP, so no
// shell anywhere can run `trap cleanup KILL`; the only question left is
// whether it says so out loud. Measured 2026-09-15 across bash 5.3, bash 3.2,
// ksh93, zsh and dash: all five take the line and report 0, list the entry
// back from a bare `trap`, take it away again at 0, and print nothing at all
// when the signal arrives — `trap 'echo T' KILL; kill -KILL $$` prints
// nothing and exits 137 in every one of them. Unanimous, and unanimous in our
// four dialects too, so this is one answer in the shared builtin rather than a
// semantics axis (#2919).
//
// Refusing it was this shell's own idea, and it cost more than it bought.
// `trap cleanup HUP INT TERM KILL` is a common defensive spelling: it runs
// everywhere and died here, loudly, and it died a second time on the way out,
// because the reset was refused too — and a reset installs nothing, so there
// was never anything there that could fail. An honest refusal earns a
// divergence when a script asks for something this shell could do and will
// not. This script asked for something no shell does, and every shell answers
// by taking the word and staying quiet.
//
// The inertness is kept where it is real rather than at the door: see
// catchableSignal, and the two places it is asked. The table entry exists so
// that a listing can show it and `trap -` can take it away; no arrival is ever
// routed through it, because no arrival is possible.
//
// The set is derived rather than listed, because a list is what it was — nine
// entries that left `trap 'x' CONT` refused as uncatchable in a shell where
// all four panel members catch it.
var trappableSignals = func() map[string]syscall.Signal {
	m := make(map[string]syscall.Signal, len(knownSignals))
	for _, k := range knownSignals {
		m[k.Name] = k.Sig
	}
	return m
}()

// signalNumbers is the other spelling: `trap … 2` is `trap … INT`.
//
// Derived for the same reason the set above is, and it was the same mistake:
// seven entries written out by hand, so `trap 'x' 5` — TRAP, and in the wild
// on this machine, in /usr/bin/bzless — was refused as not a signal at all
// while `trap 'x' TRAP` worked. Every name the host knows now has both
// spellings, and they refuse alike too: 9 is KILL, so it meets the same
// deliberate refusal the name does rather than a different one.
//
// The numbers are the host's. 10 is BUS on a BSD and USR1 on Linux, and a
// script that says 10 means whichever one it is running on.
var signalNumbers = func() map[string]string {
	m := make(map[string]string, len(knownSignals))
	for _, k := range knownSignals {
		// No two entries share a number, which a test insists on: the aliases
		// that would collide — IOT for ABRT, CLD for CHLD, POLL for IO — are
		// not in the list, and adding one would make this map's contents
		// depend on the order it is written in.
		m[strconv.Itoa(int(k.Sig))] = k.Name
	}
	return m
}()

// signalState is the machinery, shared by every runner in one process.
//
// It is behind a pointer for a reason the race detector found: clone copies a
// Runner by value, and a mutex must not be copied. Sharing is also the honest
// model — signal handlers are installed per *process*, and nothing here forks
// for a subshell.
type signalState struct {
	mu    sync.Mutex
	traps map[string]string
	// entryIgnoreTaken is the signals ignored on entry that a `trap` has
	// taken the ignore away from, in the dialect where one can. See
	// ignoreonentry.go.
	entryIgnoreTaken map[string]bool
	// origins is where each self-raised arrival came from, a queue per
	// condition in the order they were raised: a TRAP function's return
	// interrupts the shell with a status that depends on it. See
	// interruptByATrapFunction.
	origins map[string][]trapOrigin
	// ch is where the runtime forwards a signal that came from outside this
	// process. Allocated with the state rather than on the first trap, and
	// buffered so a burst is not lost between commands: a builtin blocked in
	// `wait` selects on it, and a field that only appears part-way through
	// the wait is one the waiter is already past reading.
	ch chan os.Signal
	// wake is a nudge for a builtin blocked on something else — one token per
	// arrival, dropped when one is already outstanding, because the waiter
	// re-reads pending rather than counting tokens.
	wake chan struct{}
	// pending is what the shell already knows has arrived, ahead of the
	// runtime telling it. Only `kill` puts anything here — see selfSignaled.
	pending []string
	// queued is true while pending or a shared death may hold something,
	// and is written only with mu held, by queue and recordSharedDeath and
	// by the two takers that empty them. It is what lets the check made at
	// the top of every statement answer "nothing arrived" without taking
	// the lock — that check was about 3% of a counting loop (#6496). It may
	// say true when nothing is there; it never says false when something is.
	queued atomic.Bool
	// heldForInput is what the shell recorded for itself and is not running
	// between commands: one condition, in one dialect, that arrives when the
	// shell next reads a unit of its input or finishes waiting for a child.
	// See Runner.signalIsHeldUntilInputOrAChild and
	// Runner.releaseSignalsHeldForInput.
	//
	// A list of its own rather than a flag on pending, because what holds it
	// back is a *moment* and the pending list has already passed it: an
	// entry there runs at the top of the next statement by definition.
	heldForInput []string
	// writeAbsorbed counts, per condition, the signals a write of the shell's
	// own raised and the shell answered at the write — a broken pipe's PIPE,
	// a write past `ulimit -f`'s XFSZ — so the kernel's own copies of them,
	// forwarded whenever the shell has asked to handle one, are dropped
	// rather than counted again. A count and not a flag, because a script may
	// break several pipes before anything looks at the pending list, and one
	// write that broke its pipe part-way can raise two (#7201).
	//
	// A credit nobody spends costs at most one later copy of the same signal
	// from outside the process, which is not a thing a shell's own failed
	// write ever is.
	writeAbsorbed map[string]int
	// queuedEver counts every arrival queue has put on pending, written only
	// with mu held. It never goes down, so a reading taken at one moment
	// says, at a later one, how many of the arrivals on pending came after
	// it. See Runner.loseArrivalsSinceTheFirstChild.
	queuedEver uint64
	// groupCopies counts, per condition, the arrivals a `kill` aimed at the
	// shell's own process group has already recorded at the send, so that
	// the kernel's copy of each — which os/signal forwards a moment later on
	// a goroutine of its own — is dropped rather than run a second time. See
	// Runner.signalTheShellsOwnGroup.
	//
	// A count for the reason writeAbsorbed is one, and with the same cost: two
	// sends the runtime folds into one arrival leave a credit nobody spends,
	// and that credit takes one later copy of the same signal from outside
	// the process. The script's own sends are never the ones miscounted.
	groupCopies map[string]int
	// died and diedSig record a fatal signal a *subshell* aimed at the
	// process. The process is the top-level shell, so the death is the
	// parent's to die: the subshell that sent it carries on — measured,
	// `(kill -INT $$; echo s); echo done` prints s and not done in dash and
	// zsh — and the parent stops when it next looks, which is where a real
	// parent blocked in wait would be ended by the kernel.
	//
	// The number is what says a death was recorded, not the name. A signal
	// the platform delivers and this shell has no name for is still a death —
	// Linux's real-time range is thirty-three of them — and reading the empty
	// name as "nothing happened" is what let `(kill -40 $$)` leave the parent
	// running (#3777). Zero is not a signal: `kill -0` is the existence probe
	// and never reaches here.
	died    string
	diedSig syscall.Signal
	// diedByAKill says the death was a copy's `kill` aimed at `$$`, and
	// diedHolding is `$?` as the shell at the top held it when it made that
	// copy — which one dialect's EXIT trap reads. See
	// Runner.copysSelfAimedDeathShows.
	diedByAKill bool
	diedHolding int
	// diedUnderErrexit says that copy was one Runner.copyUnderErrexit
	// marks, and diedCopyHeld is `$?` as the copy held it as its `kill`
	// ran. See Runner.copysSelfAimedDeathShows.
	diedUnderErrexit bool
	diedCopyHeld     int
	// defaultRestored names the signals `trap -` has explicitly handed back
	// to their default action. It is not the complement of traps: a signal
	// nobody has ever mentioned is absent from both, and the difference
	// between the two matters for the one signal a shell may have been born
	// ignoring — see Semantics.QuitResetRestoresTheDefault.
	defaultRestored map[string]bool
	// borrowed records, for each signal whose *process* disposition this
	// shell has changed, whether the process was ignoring it beforehand —
	// before the first shell in the program still holding it, which is not
	// always this one (see heldSignals). It is what restoreDispositions puts
	// back; see trapSignal for why the snapshot is taken at the first change
	// and never overwritten.
	borrowed map[syscall.Signal]bool
	// outside is a fatal signal from another process that a front end
	// handed the shell to die of. See outsidedeath.go.
	outside outsideDeath
	// alarmKept says the shell keeps SIGALRM to a handler of its own that a
	// trap does not replace, so an ALRM arrival runs no trap and gives up no
	// wait. Set where an ALRM trap is set. See Semantics.InteractiveAlarm.
	alarmKept bool
}

// sigs returns the shared state, creating it on first use.
func (r *Runner) sigs() *signalState {
	if r.signals == nil {
		r.signals = &signalState{
			traps: map[string]string{},
			ch:    make(chan os.Signal, 32),
			wake:  make(chan struct{}, 1),
		}
		r.signals.outside.dying = make(chan struct{})
		r.signals.outside.claimed = make(chan struct{})
		r.signals.outside.trapEnd.dying = make(chan struct{})
		r.signals.outside.trapEnd.claimed = make(chan struct{})
	}
	return r.signals
}

// TrapsSignal hands back a question a front end may ask from a goroutine of
// its own: does this shell have something to do with a signal — a `trap` the
// script installed, or an ignore?
//
// There is one caller and it is the reason for the shape. A front end that is
// the process listens for the signals whose default action ends it, because an
// untrapped fatal one has to end the shell rather than print a Go stack —
// that is the same split as DieBySignal, with interp declining to change a
// process-wide disposition and the binary doing it. But os/signal hands an
// arrival to *every* channel registered for it, so when a script has trapped
// the signal both are told, and the front end must not kill a shell whose
// script was about to handle it. This is how it finds out.
//
// A function taken once rather than a method called later, because a signal
// arrives whenever it arrives: a method would be reading a Runner's fields
// from a goroutine that does not own them. What this closes over is the shared
// signal state, which is behind a lock of its own and is the one part of a
// Runner meant to be reached from more than one goroutine.
//
// It answers for the top-level shell, which is where the handlers are. A
// subshell's traps are its own and never reach os/signal at all.
func (r *Runner) TrapsSignal() func(sig syscall.Signal) bool {
	s := r.sigs()
	return func(sig syscall.Signal) bool {
		// signalName rather than the number table, because the two answer
		// differently for a signal the kernel delivers and the table cannot
		// name: those are trapped under their decimal spelling, and a front
		// end told "not trapped" ends the shell before the handler the
		// script installed can run.
		name, ok := signalName(sig)
		if !ok {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		_, has := s.traps[name]
		return has
	}
}

// IgnoresSignal reports whether the script has ignored sig with `trap ""`.
//
// Asked by a prompt about ^C: measured 2026-10-04, bash 5.3.20 and zsh 5.9.2
// both leave `$?` alone for a ^C at the prompt under `trap "" INT`, where
// without it they set 130. A trap with a body is not an ignore and is not
// answered here.
//
// For the top-level shell, from the goroutine that owns the Runner — the same
// shared table TrapsSignal reads, under the same lock.
func (r *Runner) IgnoresSignal(sig syscall.Signal) bool {
	name, ok := signalName(sig)
	if !ok {
		return false
	}
	s := r.sigs()
	s.mu.Lock()
	defer s.mu.Unlock()
	body, has := s.traps[name]
	return has && body == ""
}

// poke tells a waiter to look again. Never blocks: one outstanding token says
// everything ten would.
func (s *signalState) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// drainForwarded moves what the runtime has handed over onto the pending list,
// with the lock already held.
//
// Appending is what keeps the order the shell recorded itself in front: those
// are already on the list, and a forwarded arrival goes behind them.
func (s *signalState) drainForwarded() {
	for {
		select {
		case sig := <-s.ch:
			s.forwarded(sig)
		default:
			return
		}
	}
}

// queue puts arrivals on pending, with mu held, and is the only writer of it
// that adds: see signalState.queued, which it keeps true while anything is
// there.
func (s *signalState) queue(names ...string) {
	for _, name := range names {
		if name == "ALRM" && s.alarmKept {
			// The shell's own handler has it. See signalState.alarmKept.
			continue
		}
		s.pending = append(s.pending, name)
		s.queuedEver++
		s.queued.Store(true)
	}
}

// settleQueued clears signalState.queued once both of what it stands for are
// empty, with mu held.
func (s *signalState) settleQueued() {
	if len(s.pending) == 0 && s.diedSig == 0 {
		s.queued.Store(false)
	}
}

// nothingArrived reports, without the lock, that a statement has no handler
// to run and no death to die of: nothing queued, and nothing the runtime
// forwarded still in the channel. A signal that lands just after it answers
// is run at the next statement, which is where it would have run had it
// landed just after the drain this stands in for.
func (s *signalState) nothingArrived() bool {
	return !s.queued.Load() && len(s.ch) == 0
}

// forwarded records one arrival the runtime handed over, with the lock already
// held, and is the only place that decides whether it counts.
//
// One place because there are two drains and they must not part company: this
// one and the wait in awaitOrTrap, which reads the same channel while it is
// blocked on a job. The filtering below was written for the drain alone and the
// wait went on appending whatever arrived — which is how a phantom arrival came
// back through the other door and cost a background job the rest of its body.
// See awaitOrTrap.
func (s *signalState) forwarded(sig os.Signal) {
	name, ok := signalName(sig)
	if !ok {
		return
	}
	switch {
	case s.groupCopies[name] > 0:
		// The shell's own copy of a signal its `kill` sent to its own process
		// group, which the send already recorded. First, because what it
		// answers is "the shell has this one already", whatever the signal:
		// a PIPE or a CHLD the script sent its group is still one the script
		// sent, and dropping it here or below comes to the same.
		s.groupCopies[name]--
	case s.writeAbsorbed[name] > 0:
		// The kernel's copy of a broken pipe, or of a write past the
		// file-size limit, the shell already answered at the write that
		// caused it. One write is one arrival, and whether the
		// runtime's forwarding goroutine gets to run before the script ended
		// is not something a handler should fire a second time over —
		// measured at one `handled` in some runs and two in others over the
		// same script, which is the shape of a scheduler deciding.
		//
		// It is also how an element's broken pipe is kept out of the shell
		// that started it: the copy is real and the runtime delivers it here
		// whatever descriptor the write was on, and no panel shell runs the
		// outer handler for a signal the outer process never had.
		s.writeAbsorbed[name]--
	case name == "CHLD":
		// The kernel's answer to a fork this shell may not have made, and the
		// set it names is not the set of children a real shell would have had:
		// a background job here is a goroutine with no process, and the
		// processes a subshell starts are this one's children rather than the
		// subshell's. The condition is raised where a fork is finished with
		// instead — see Runner.childReaped, where both directions of that are
		// measured.
	default:
		s.queue(name)
	}
}

// signalWord is what a `trap` condition turned out to name: a signal this
// shell knows, or nothing at all. Only the second is a complaint, and the
// wording of it is the dialect's.
//
// There were three answers until #2919, with a middle one for a real signal
// nobody can catch. The distinction is real and it belongs further in: KILL
// and STOP are words `trap` takes like any other, and what is different about
// them is what happens after the table is written — see catchableSignal.
type signalWord int

const (
	signalTrappable signalWord = iota
	signalUnknown
)

// catchableSignal reports whether a handler for a signal can ever run.
//
// Two cannot, on every system this builds for: SIGKILL and SIGSTOP are acted
// on by the kernel and never offered to the process. `trap` takes their names
// all the same — see trappableSignals — so this is the line between the word
// being accepted and the handler being real, and it is asked at the only two
// places where the difference is observable: the process disposition
// trapSignal would otherwise change, and the arrival sendSignal would
// otherwise manufacture for a signal the script aimed at this shell.
//
// One function rather than the same two names written at both call sites,
// because a second copy of a decision is how one copy gets a fix and the
// other keeps the bug.
func catchableSignal(sig syscall.Signal) bool {
	return sig != syscall.SIGKILL && sig != syscall.SIGSTOP
}

// canonicalSignal reads a condition the way `trap` accepts it: a name with or
// without the SIG prefix, in any case, or a number.
//
// Whether the prefix is part of a name at all is a dialect's answer rather
// than this function's — see Semantics.SIGPrefixAccepted — and it is asked
// only where it decides something. A bare name never asks, and neither does
// `SIGNOPE`, which names no signal with the prefix taken off either.
func (r *Runner) canonicalSignal(s string) (string, syscall.Signal, signalWord) {
	up := strings.ToUpper(s)
	byNumber := false
	if name, ok := signalNumbers[s]; ok {
		up, byNumber = name, true
	} else if n, ok := r.unnamedTrapNumber(s); ok {
		// A number this kernel delivers and the table cannot name, taken as
		// the condition it is where the dialect says so. The decimal is the
		// key, because there is no name to be the key — see trapKey, which
		// is how an arrival finds the entry again.
		return strconv.Itoa(n), syscall.Signal(n), signalTrappable
	} else if trimmed, had := strings.CutPrefix(up, "SIG"); had && r.knownSignal(trimmed) {
		if !r.ask(r.sem().SIGPrefixAccepted, "the SIG prefix on a signal name") {
			// Not a name this dialect has, so it names nothing — which is
			// what dash reports it as.
			return "", 0, signalUnknown
		}
		up = trimmed
	}
	if !byNumber {
		// A word this shell spells its own way becomes the table's name for
		// the same reason the alias below does, and before it: the two are
		// resolved in the order signalNamed resolves them, so one route
		// cannot take a word another refuses. Measured 2026-09-18, BusyBox
		// v1.37.0 in the pinned image: `trap 'x' POLL; kill -POLL $$` fires
		// the handler there, and the shell writes `29) POLL` for the same
		// signal. See Semantics.SignalNamesTheShellSpellsItsOwnWay.
		if table, ok := r.signalSpelledAs(up); ok {
			up = table
		}
		// An older spelling the shell answers to becomes the name its own
		// table carries, so everything downstream — the trap table, `trap
		// -p`, the handler's name — is written in one word. Measured
		// 2026-09-17: `trap 'x' IOT` is 0 in ksh93u+ and zsh 5.9.2 and `bad
		// trap` in bash 5.3.20, which is the same split every other route
		// for a name takes. See Semantics.SignalNamesTheShellAlsoReads.
		if canonical, ok := r.signalAlias(up); ok {
			up = canonical
		}
	}
	if !byNumber && !r.knownSignal(up) {
		// A name this shell's own table has never had, which is not the same
		// as a signal the machine does not have — see
		// Semantics.SignalNamesTheShellLacks. Measured on the pair it is
		// about: ksh93 answers `trap 'x' INFO` with `bad trap` and `trap 'x'
		// 29` with 0, so the refusal follows the word and not the signal.
		return up, 0, signalUnknown
	}
	if sig, ok := trappableSignals[up]; ok {
		return up, sig, signalTrappable
	}
	return up, 0, signalUnknown
}

// unnamedTrapNumber reads a `trap` condition that is a plain decimal this
// kernel delivers and this shell's table has no name for, and reports whether
// this dialect takes one as a condition at all.
//
// Only where the number is written the way the shell writes it back. `015` is
// not a condition here and is not TERM either, which is the reading the
// number table already had — this adds numbers past the last name, not a
// second spelling for the ones that have one.
//
// The named case is asked first and separately, so the helper is total: a
// number the table *can* name is never one of these, however it is reached.
// See Semantics.TrapTakesASignalNumberItCannotName for the measurement, and
// note it is read rather than asked, exactly as the neighboring `kill` axis
// is: the refusal it would otherwise produce is a real answer one column
// gives, so a vector that says nothing keeps it.
func (r *Runner) unnamedTrapNumber(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	if err != nil || strconv.Itoa(n) != s {
		return 0, false
	}
	if _, named := signalNumbers[s]; named {
		return 0, false
	}
	if !signalInPlatformRange(n) {
		return 0, false
	}
	return n, r.sem().TrapTakesASignalNumberItCannotName == Yes
}

// trapKey is the condition a signal was trapped under: the table's name where
// the shell has one, and the decimal spelling where the kernel's range runs
// past the table.
//
// It exists because a send resolves a *name* and the trap table is keyed by
// condition, and for an unnamed number those two came apart: `kill -40 $$`
// carries an empty name, so the lookup asked the table for "" and found
// nothing however carefully the trap had been set (#3798).
func trapKey(name string, sig syscall.Signal) string {
	if name != "" {
		return name
	}
	if signalInPlatformRange(int(sig)) {
		return strconv.Itoa(int(sig))
	}
	return ""
}

// trapConditionSignal is the number a trap key names, and zero for a
// condition that is not a signal at all.
//
// The table first and the decimal second, in that order, so a key that is a
// name is never parsed and a key that is a number never has to be in the
// table. `wait` reports the signal that interrupted it by number, and reading
// an unnamed condition's number out of the name table alone answered 0 — a
// signal nobody has.
func trapConditionSignal(name string) syscall.Signal {
	if sig, ok := trappableSignals[name]; ok {
		return sig
	}
	if n, err := strconv.Atoi(name); err == nil && signalInPlatformRange(n) {
		return syscall.Signal(n)
	}
	return 0
}

// trapSignal records what to run when a signal arrives.
//
// body is nil to restore the default, and a pointer to "" to ignore the
// signal — which are different things: an ignored signal does not kill the
// shell and does not run anything.
func (r *Runner) trapSignal(name string, sig syscall.Signal, body *string) {
	if r.traps != nil && body != nil {
		// Behind a forked boundary, in one dialect, a handler over an
		// ignore the boundary was crossed with stays an ignore, and every
		// trap set raises what the listing of inherited ignores reaches.
		// See forkedignores.go.
		if *body != "" && r.keepsTheArrivedIgnore(name) {
			ignored := ""
			body = &ignored
		}
		r.noteTrappedSignal(sig)
	}
	if r.traps != nil {
		// And in a subshell of a shell that was started ignoring the
		// signal, the dialects that list that ignore list it here too. See
		// ignoreonentry.go.
		body = r.subshellTrapOverAnIgnoreOnEntry(name, sig, body)
	}
	if body != nil {
		// Caught from here on, whatever happens to the trap. See
		// keywordcalldeath.go.
		r.caughtSignals = r.caughtSignals.with(sig)
	}
	if r.traps != nil {
		// A subshell is a pretend process: its trap table is its own, and
		// the real handlers stay the top-level shell's. Nothing here may
		// touch os/signal — a subshell's `trap '' INT` outliving the
		// subshell as a process-wide ignore would be the parent inheriting
		// from the child.
		if body == nil {
			delete(r.traps, name)
		} else {
			r.traps[name] = *body
		}
		// Set on this side of the boundary now, whatever it was before: the
		// dialect that hides an inherited ignore lists one the subshell
		// makes itself.
		delete(r.inheritedIgnored, name)
		if r.inbox != nil {
			r.inbox.noteTrap(name, body)
		}
		return
	}
	s := r.sigs()
	s.mu.Lock()
	defer s.mu.Unlock()
	// Whether this line finds anything arranged, which for a shell that keeps
	// its dispositions to itself is whether it holds a subscription to give
	// up. Read before the table write below, which answers it the other way.
	_, had := s.traps[name]
	if name == "ALRM" {
		// An interactive shell may keep ALRM to a handler of its own, which
		// the trap then never replaces: measured 2026-10-30 under `-i -c`,
		// `trap 'echo T' ALRM; kill -ALRM $$; echo after` writes only
		// `after` in ksh93u+ and `T` first everywhere else, and one from
		// another process neither runs the trap nor gives up a `read -t`
		// there (#7058). See Semantics.InteractiveAlarm.
		s.alarmKept = r.Interactive && r.sem().InteractiveAlarm == InteractiveAlarmIsIgnored
	}
	// A signal the shell was started ignoring keeps its ignore in most
	// dialects, whatever `trap` says. See ignoreonentry.go.
	if r.trapOverAnIgnoreOnEntry(s, name, sig, body) {
		return
	}
	// The table first, because every condition `trap` takes gets an entry:
	// the entry is what a listing prints and what `trap -` takes away, and
	// it is the whole of what KILL and STOP ever get.
	if body == nil {
		delete(s.traps, name)
		if s.defaultRestored == nil {
			s.defaultRestored = map[string]bool{}
		}
		s.defaultRestored[name] = true
	} else {
		s.traps[name] = *body
		delete(s.defaultRestored, name)
	}
	if !catchableSignal(sig) {
		// Nothing below this line would do anything a process can observe,
		// and two of the three calls would quietly claim otherwise:
		// signal.Ignore and signal.Notify are sigaction, and the kernel
		// refuses both for these two without telling Go. Stopping here says
		// the same thing on purpose rather than by accident — and it keeps
		// the borrow ledger honest, since a disposition never changed is not
		// one restoreDispositions has to put back (#2919).
		return
	}
	// Each of the calls below changes a disposition that belongs to the
	// *process*, so the shell borrows it rather than owning it. Noted before
	// the change, and only the first time, so what goes back is the state
	// this shell was handed and not the state some earlier line of the same
	// script left. Taken after the table write above, which the ledger has
	// nothing to say about: what it records is what the *process* was doing.
	// See restoreDispositions.
	s.borrow(sig)
	if body != nil && *body != "" {
		// **URG is this runtime's own**, and a trap for it runs on signals
		// nothing sent. os/signal forwards the preemption signal the Go
		// runtime uses to interrupt a goroutine, so `trap 'x' URG` fires
		// repeatedly while a script is running — see
		// interp/urgisthisruntimes.go, which is the measurement and the three
		// closed routes out of it (#5109). Nothing here can tell that arrival
		// from a real one, so the subscription is made for URG as for any
		// other signal and the defect is recorded rather than papered over.
		//
		// Through the book, so that a window that has to ignore the signal
		// for a moment can hand this subscription back. See sigbook.
		//
		// The process's half first, where the front end owns the process: a
		// signal it leaves at the kernel's default would end the process
		// before any subscription could hear it. See Runner.HandleSignal.
		if r.HandleSignal != nil {
			r.HandleSignal(sig)
		}
		sigbook.Notify(s.ch, sig)
		return
	}
	if r.SetSignalDisposition == nil {
		s.keepToItself(sig, body != nil, had)
		return
	}
	if body == nil {
		r.SetSignalDisposition(sig, false)
		// The reset took this shell's own subscription with everybody's,
		// and the shell does not want it back.
		sigbook.Forget(s.ch, sig)
		s.dropOwnIgnore(sig)
		// And where the shell goes on ignoring the signal untrapped after
		// the reset, the process goes on handling it: the front end's reset
		// hands it back to the runtime's default, which ends the process, and the
		// front end's own subscription went with it. A drain keeps the
		// arrival harmless and still gives a child the default. Measured
		// 2026-10-16: `trap - TERM`, then a TERM from another process, leaves
		// an interactive bash, ksh93, dash and BusyBox ash running and ends
		// zsh — see bornIgnoring (#6718). Read rather than asked, because
		// the lock is held and the kill path asks the same axis anyway.
		if bornIgnoring(name, r.Interactive, func() bool { return true },
			func(a Answer, _ string) (bool, bool) { return a == Yes, a != Yes && a != No }, r.sem()) {
			sigbook.Notify(dispositionSink, sig)
		}
		return
	}
	r.SetSignalDisposition(sig, true)
	// Ignored on the process, which a subscription of this shell's own
	// would undo if a window handed it back.
	sigbook.Forget(s.ch, sig)
}

// keepToItself is a top-level `trap "" SIG` or `trap - SIG` in a shell that
// may not touch the process's dispositions, which is every Runner whose
// SetSignalDisposition is nil: what it changes is this shell's own
// subscription, and nobody else's.
//
// An ignore *subscribes*. The arrival lands on this shell's channel and is
// dropped where every arrival whose entry is empty already is — runPendingTraps
// and pendingTrapFrom run nothing for one and end no wait on one — and while
// the shell holds it the process does not die of the signal, as with a
// handler. What it does not do is call signal.Ignore, which is the process's
// one answer for the signal and takes every subscription the process has for
// it away: the embedder's own, and every other Runner's. Measured 2026-10-29
// with two Runners in one test binary and a SIGUSR1 sent from another
// process, the listener that trapped first heard nothing and the one that
// trapped second heard it, so whether a handler worked depended on an order
// no script can see (#7044).
//
// A reset gives up this shell's own subscription for the one signal, which
// signal.Reset would have done for everybody's.
//
// # What a library cannot have
//
// A command such a shell starts does not inherit the ignore. exec resets a
// handled signal to its default and keeps only SIG_IGN, and SIG_IGN is the
// process's, with no form that belongs to one subscriber. Setting it only for
// the length of a fork does not help: signal.Ignore takes the subscriptions
// away whenever it is called, and an ignore installed beside the runtime's
// back does not reach the child either, since the runtime puts every signal
// it is handling back to the default between the fork and the exec. So the
// inheritance real shells give is the front end's to give, through
// SetSignalDisposition, where the process is the shell's — the same split as
// SetUmask and ReplaceProcess.
func (s *signalState) keepToItself(sig syscall.Signal, ignore, had bool) {
	if ignore {
		sigbook.Notify(s.ch, sig)
		return
	}
	if had {
		s.release()
	}
}

// release takes this shell's subscription off every signal its table no
// longer names, and leaves every other subscription in the process alone.
//
// os/signal has no way to take one signal off one channel: Stop takes the
// channel off all of them, and Reset takes the signal off every channel. So
// the channel is stopped and subscribed again to what the table still holds.
// A bridge holds those signals across the gap, because a signal left without
// a subscriber goes back to its default action, and for TERM that ends the
// process. An arrival in the gap reaches the bridge rather than this shell
// and is lost, and the gap is the two calls between Stop and Notify; nothing
// the bridge caught is passed on, since most of it reached this shell's
// channel as well and a handler run twice is not a better answer.
//
// Called with the lock held.
func (s *signalState) release() {
	named := s.named()
	keep := make([]os.Signal, 0, len(named))
	for _, sig := range named {
		keep = append(keep, sig)
	}
	if len(keep) == 0 {
		sigbook.Stop(s.ch)
		return
	}
	bridge := make(chan os.Signal, 1)
	signal.Notify(bridge, keep...)
	sigbook.Stop(s.ch)
	sigbook.Notify(s.ch, keep...)
	signal.Stop(bridge)
}

// named is every catchable signal the table holds an entry for, handled or
// ignored, with the lock held.
func (s *signalState) named() []syscall.Signal {
	var sigs []syscall.Signal
	for name := range s.traps {
		if sig := trapConditionSignal(name); sig != 0 && catchableSignal(sig) {
			sigs = append(sigs, sig)
		}
	}
	return sigs
}

// dropOwnIgnore takes back an ignore this shell installed, so that `trap -`
// reaches the children started after it.
//
// Called with the lock held, from the `trap -` branch and only after
// signal.Reset has had its say — which, for an ignore, is nothing at all. The
// asymmetry restoreDispositions documents applies in full here: signal.Reset
// puts back the handler that was in place before the Go runtime's, and after
// signal.Ignore that is the SIG_IGN just installed. So `trap ” INT; trap -
// INT` left the process ignoring SIGINT, and every child started after the
// reset inherited an ignore the script had explicitly dropped, since an ignore
// survives exec and a handled signal does not (#2507).
//
// Unanimous across the panel and so a correction rather than an axis.
// Measured 2026-09-12 with a child that raises the signal at itself after
// `trap ” SIG; trap - SIG`, for INT, TERM, QUIT and USR1: bash 5.3,
// bash-as-`sh`, bash 3.2, zsh and dash all kill the child, and ksh93 kills it
// too and reports the death its own 256-plus-the-number way. The control —
// the same snippet without the reset — leaves the child alive in all six.
//
// # Only an ignore this shell installed
//
// The guard is borrowed, which records what the process was doing before the
// first `trap` of this script touched the signal. A shell *started* with a
// signal ignored is a different question and the panel splits on it: measured
// the same day through `trap ” INT; exec <shell> -c 'trap - INT; …'`, zsh
// drops the inherited ignore and bash 5.3, bash 3.2, ksh93 and dash all keep
// it. That split is already an axis — Semantics.QuitResetRestoresTheDefault,
// which asks the same question of the one signal a shell may be born ignoring
// — and answering it here, in the core, for every signal at once would be
// deciding it rather than asking. Leaving it alone keeps the four-column
// answer this shell already gave, and keeps `nohup` meaning `nohup`.
//
// # Why Notify and not Notify-then-Stop
//
// Notify onto a drain is what clears SIG_IGN, and it has to stay subscribed.
// Measured the same day, per signal, against a child:
//
//	after Ignore, then…     INT    HUP    USR1   TERM   QUIT
//	Reset                   ignored across the board
//	Notify                  default for all five
//	Notify then Stop        ignored ignored default default default
//
// Stop hands the signal back to the handler the runtime saved when Notify
// installed its own — which, at that moment, was the SIG_IGN being undone —
// for exactly the signals the runtime lets an inherited ignore stand for. The
// trap is that signal.Ignored answers **false** afterwards while the process
// is still ignoring the signal, so a probe that asks Go rather than a child
// reports the fix working on the two signals it does not work on.
//
// What the process keeps is therefore a *handled* signal rather than a
// defaulted one — the same trade restoreDispositions makes and for the same
// reason, since Go offers no way back to SIG_DFL once SIG_IGN is installed.
// Children see the default, which is the graded behavior, and the process
// drops an arrival it would otherwise have been ignoring anyway.
func (s *signalState) dropOwnIgnore(sig syscall.Signal) {
	if s.borrowed[sig] {
		return
	}
	if !signal.Ignored(sig) {
		return
	}
	sigbook.Notify(dispositionSink, sig)
}

// borrow records the disposition a signal had before this shell changed it.
//
// Called with the lock held, once per signal: a script that ignores SIGINT,
// traps it and resets it again has borrowed one thing, and what it owes back
// is what the process had before the first of those.
//
// What the process had is asked of heldSignals rather than of the process,
// because another Runner in the program may be holding the signal already,
// and then what the process is doing now is that Runner's subscription and not
// what either of them was handed. See heldSignals.
func (s *signalState) borrow(sig syscall.Signal) {
	if s.borrowed == nil {
		s.borrowed = map[syscall.Signal]bool{}
	}
	if _, ok := s.borrowed[sig]; !ok {
		s.borrowed[sig] = holdSignal(sig)
	}
}

// heldSignals is the program's half of every Runner's borrow ledger: for each
// signal some shell in this process has changed the disposition of, how many
// of them are holding it now, and whether the process was ignoring it before
// the first of them did.
//
// One ledger per Runner was not enough, because the two halves of a borrow do
// not belong to one Runner when two hold the same signal. Measured 2026-10-29
// in interp's test binary, with two Runners neither of which was handed
// SetSignalDisposition, in a process ignoring SIGUSR2: one traps it and
// parks, the other traps it and waits on a job, and a USR2 comes from another
// process. If the first finishes before the arrival, the second writes `done`
// and never `heard`; if it finishes after, the second hears it. The first had
// found the ignore and the second had found the first's subscription, so the
// first's end put the ignore back with signal.Ignore — which took the
// second's subscription with it — and the second, finishing last, would have
// had nothing to put back at all (#7052). It is #7044's shape on the one path
// that fix left alone, since the ignore here is the process's own.
//
// So the snapshot is the first holder's and the put-back is the last
// holder's, and the order the Runners finish in decides nothing. Only the
// put-back of an ignore waits for the last: it is the one call a borrow ends
// with that takes subscriptions away, and every Runner's at once. Taking an
// ignore *off* subscribes a drain, which deafens nobody, and stays the
// business of the shell that installed it — see restoreDispositions.
//
// A subshell is not a holder: it shares its parent's signalState and never
// reaches borrow.
var heldSignals struct {
	mu sync.Mutex
	by map[syscall.Signal]*signalHolding
}

// signalHolding is one signal's entry in heldSignals.
type signalHolding struct {
	holders    int
	wasIgnored bool
}

// holdSignal counts one more shell holding sig, and answers whether the
// process was ignoring it before the first shell still holding it changed it.
func holdSignal(sig syscall.Signal) bool {
	heldSignals.mu.Lock()
	defer heldSignals.mu.Unlock()
	if heldSignals.by == nil {
		heldSignals.by = map[syscall.Signal]*signalHolding{}
	}
	h := heldSignals.by[sig]
	if h == nil {
		h = &signalHolding{wasIgnored: signal.Ignored(sig)}
		heldSignals.by[sig] = h
	}
	h.holders++
	return h.wasIgnored
}

// letGoOfSignal counts one shell done with sig. The last one to let go puts
// back the ignore the process had before the first took hold, unless putBack
// is false.
//
// The put-back is made under the same lock a borrow takes, so no shell can
// start holding the signal between the decision that nobody else is and the
// signal.Ignore that would take its subscription away.
func letGoOfSignal(sig syscall.Signal, putBack bool) {
	heldSignals.mu.Lock()
	defer heldSignals.mu.Unlock()
	h := heldSignals.by[sig]
	if h == nil {
		return
	}
	if h.holders--; h.holders > 0 {
		return
	}
	delete(heldSignals.by, sig)
	if putBack && h.wasIgnored && !signal.Ignored(sig) {
		signal.Ignore(sig)
	}
}

// defaultRestored reports whether `trap -` has named this signal, so that a
// shell which would otherwise be ignoring it has been asked to stop.
//
// Read from the shared state rather than from a subshell's own table, which
// is the same boundary sendSignal draws when it asks whether a signal is
// trapped: the disposition belongs to the process, and a subshell here is a
// pretend child of it.
func (r *Runner) defaultRestored(name string) bool {
	s := r.sigs()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.defaultRestored[name]
}

// signalDisposition is what the shell has arranged for a signal, and it is
// three answers rather than two: nothing at all, an ignore, or a handler.
type signalDisposition int

const (
	// signalFatal is the default action, which for the signals that carry
	// one is to end the process.
	signalFatal signalDisposition = iota
	// signalHandledBy is a trap with a body to run.
	signalHandledBy
	// signalIgnored is `trap '' NAME` — an entry with an empty body, which
	// is a different thing from no entry.
	signalIgnored
)

// signalArranged reports what this runner has arranged for the named signal.
//
// It is asked by the code that decides whether a failure the kernel reported
// *was* a signal, which is a question only the disposition can answer. A write
// into a pipe nobody reads raises SIGPIPE and kills the writer — but only
// while SIGPIPE would kill. Ignore it or handle it and the kernel has nothing
// fatal to raise, so it returns EPIPE to a writer that is still there. The
// errno is identical in all three cases and the outcome is not.
//
// The table is this runner's own inside a subshell and the process's at the
// top, which is the right answer at both. An ignore is the one disposition
// POSIX carries across the boundary intact, so a pipeline element clones one
// that was set outside it — see inheritTraps — while a handled signal is back
// at its default there, which is exactly what the panel does with `trap 'x'
// PIPE; { … } | true`: the writer dies as though nothing had been trapped.
func (r *Runner) signalArranged(name string) signalDisposition {
	table := r.traps
	if table == nil {
		s := r.sigs()
		s.mu.Lock()
		defer s.mu.Unlock()
		table = s.traps
	}
	body, ok := table[name]
	switch {
	case !ok:
		return signalFatal
	case body == "":
		return signalIgnored
	default:
		return signalHandledBy
	}
}

// selfSignaled records a signal a script aimed at this shell.
//
// It is recorded rather than sent, and that is the fix. os/signal forwards
// what the runtime catches on a goroutine of its own, so a drain that only
// reads the channel is asking a question whose answer depends on the
// scheduler. Under load that goroutine could still be waiting to run when the
// script ended, and a trapped signal was then not late but *lost* — measured
// at three failures in three hundred runs on a busy machine and none at all
// on an idle one, which is the shape that had this looking like a flaky
// corpus case rather than a defect.
//
// So the trip through the kernel is not taken. A signal a script sends the
// shell is for the shell's own traps: routing it through the process would
// mean a Runner embedded in another program could fire *that* program's
// handlers with a line of script, and would buy nothing, because the shell
// already knows what it just sent. Which leaves the delivery deterministic by
// construction rather than by timing.
//
// Everything aimed anywhere else is a real signal to a real process — see
// sendSignal for the three cases and which of them still make the call.
func (r *Runner) selfSignaled(name string) {
	// Asked before the lock, because answering an axis can write a refusal
	// and nothing written to a stream belongs inside this mutex.
	held := r.signalIsHeldUntilInputOrAChild(name)
	origin := r.selfSignalOrigin()
	if origin == originSubstitution && r.subshellStartedAChild() {
		// A substitution that has started a child sends it as any other
		// process does. See subshellchild.go.
		origin = originElsewhere
	}
	s := r.sigs()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.origins == nil {
		s.origins = map[string][]trapOrigin{}
	}
	s.origins[name] = append(s.origins[name], origin)
	if held {
		// Not between commands: this one waits for the shell to read more of
		// its program or to finish waiting for a child. See
		// signalIsHeldUntilInputOrAChild.
		s.heldForInput = append(s.heldForInput, name)
		return
	}
	s.queue(name)
	// A background job sending this is the shape the issue was reported as:
	// the arrival has to reach a `wait` that is already blocked, and nothing
	// else here would tell it.
	s.poke()
}

// writeSignalAbsorbed answers the signal a failed write of this shell's own
// just caused — SIGPIPE for a pipe nobody reads, SIGXFSZ for a write past
// `ulimit -f` — delivered to a handler between commands where deliver says
// so, and taken out of the runtime's hands either way.
//
// Delivered rather than waited for, which is the argument selfSignaled makes
// at length: the shell holds the answer already — the write it just made is
// where the signal came from — and the runtime's copy arrives on a goroutine
// whose scheduling decides nothing here and would decide whether the handler
// ran at all, or twice.
//
// Absorbed even where nothing is delivered, and that is the half a second
// platform found. The kernel raises SIGPIPE for a write on any descriptor, so
// a *pipeline element* breaking its pipe hands the process a signal the shell
// that started it never had — and with a handler installed the runtime
// forwards it, and the outer handler ran. No panel shell does that.
//
// Delivered to two different lists, and that is the whole of what a subshell
// needed. A handler at the top level belongs to the process, so its arrival
// goes on the shared list with every other one. A handler a subshell set for
// itself belongs to the subshell, and its arrival goes on the subshell's own
// list — where the parent cannot see it, which is the same fact the absorbing
// above states from the other side. Recording it on the shared list is what a
// naive fix does, and it makes the parent run its own PIPE handler for a
// broken pipe an element caused: measured, no panel shell does that either.
//
// copies is how many of the runtime's copies the write may have raised. A
// broken pipe can raise two, which is in brokenpartway.go.
func (r *Runner) writeSignalAbsorbed(name string, deliver bool, copies int) {
	if deliver && r.traps != nil {
		// A subshell's own handler, for a signal that never left the
		// subshell. Run between the subshell's commands, and once more as
		// its body ends — see runSelfRaisedTraps.
		r.selfPending = append(r.selfPending, name)
		deliver = false
	}
	s := r.sigs()
	s.mu.Lock()
	defer s.mu.Unlock()
	if deliver {
		s.queue(name)
	}
	if s.writeAbsorbed == nil {
		s.writeAbsorbed = map[string]int{}
	}
	s.writeAbsorbed[name] += copies
	s.poke()
}

// answerAWriteSignal answers the signal a builtin's failed write raised, as
// arranged: where the dialect's builtins write through a buffered stream, the
// handler runs once for every write the stream tried and failed, there and
// then, and once more between commands only where the stream was left
// holding what it will try again; elsewhere once, between commands. The
// runtime's copies are taken out of its hands either way. See
// Semantics.BuiltinOutputGoesThroughAStdioBuffer.
func (r *Runner) answerAWriteSignal(
	ctx context.Context,
	name string,
	arranged signalDisposition,
	streamed streamOutcome,
	buffered bool,
	copies int,
) {
	handled := arranged == signalHandledBy
	if !handled || !buffered {
		r.writeSignalAbsorbed(name, handled, copies)
		return
	}
	// The runtime's copies are credited before the handler runs, or a copy
	// arriving while it runs is taken for one from outside and runs it once
	// more; and the one between commands is recorded after, so that the
	// handler's own commands do not run that one early.
	r.writeSignalAbsorbed(name, false, copies)
	r.runTheHandlerAtTheWrite(ctx, name, streamed.failed)
	if streamed.left {
		r.writeSignalAbsorbed(name, true, 0)
	}
}

// runTheHandlerAtTheWrite runs the handler set for a signal a builtin's own
// write raised, times times over, there and then rather than between
// commands. See Semantics.BuiltinOutputGoesThroughAStdioBuffer. The table is
// the one signalArranged reads, so the handler is the writer's own.
func (r *Runner) runTheHandlerAtTheWrite(ctx context.Context, name string, times int) {
	table := r.traps
	if table == nil {
		s := r.sigs()
		s.mu.Lock()
		table = s.traps
		s.mu.Unlock()
	}
	body := table[name]
	if body == "" {
		return
	}
	// The handler's commands are commands, and each one resets what the
	// report of this builtin's failure is about to read: whose redirection
	// aimed the stream, and which builtin is speaking.
	closedHere, builtin := r.outputClosedByThisCommand, r.inBuiltin
	for range times {
		r.runTrapHandler(ctx, name, body)
	}
	r.outputClosedByThisCommand, r.inBuiltin = closedHere, builtin
}

// selfAimedSignalIsTheCondition reports whether a signal this script aimed at
// the shell itself is the condition the trap table holds a body for.
//
// One condition asks this and the rest never reach it: `CHLD` stands for "a
// child of this shell changed state" in most of the panel, and a `kill`
// naming the shell is not that — see
// Semantics.SelfAimedChildSignalRunsTheTrap for the five columns. Asked at
// the send, where the arrival would be recorded, and only for a condition
// that has a body: everywhere else there is nothing to run either way and so
// nothing to disagree about.
//
// The key rather than the name, because that is what the pending list is read
// against — a nameless number is trapped under its decimal spelling and could
// never be this condition anyway.
func (r *Runner) selfAimedSignalIsTheCondition(key string) bool {
	if key != "CHLD" {
		return true
	}
	return r.ask(r.sem().SelfAimedChildSignalRunsTheTrap,
		"a `CHLD` a script aimed at the shell itself running the handler")
}

// signalIsHeldUntilInputOrAChild reports that a signal this script aimed at
// the shell is not one to run between commands: it waits for the shell to
// read the next unit of its input, or to finish waiting for a child.
//
// One condition asks this and the rest never reach it — see
// Semantics.SelfAimedWindowChangeWaitsForInputOrAChild, which carries the
// panel and the two arrival points. Asked at the record, where the choice of
// list is made, and only for a condition with a body: with nothing to run
// there is nothing to hold.
//
// The key rather than the name, for the reason selfAimedSignalIsTheCondition
// gives.
func (r *Runner) signalIsHeldUntilInputOrAChild(key string) bool {
	if key != "WINCH" {
		return false
	}
	return r.ask(r.sem().SelfAimedWindowChangeWaitsForInputOrAChild,
		"a `WINCH` a script aimed at the shell itself waiting for input or a child")
}

// releaseSignalsHeldForInput hands whatever is held to the list handlers run
// from, for one of the two moments such a signal waits for.
//
// Both lists, because both records exist for their own reasons: a forked body
// holds what it aimed at itself, and the shell at the top holds what a script
// aimed at `$$`. A body releasing the shared list is harmless — nothing in a
// subshell drains it, and the shell above runs it at its own next moment.
func (r *Runner) releaseSignalsHeldForInput() {
	if len(r.selfHeldForInput) > 0 {
		r.selfPending = append(r.selfPending, r.selfHeldForInput...)
		r.selfHeldForInput = nil
	}
	s := r.signals
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.heldForInput) > 0 {
		s.queue(s.heldForInput...)
		s.heldForInput = nil
	}
}

// ReadingTheNextUnitOfInput says the shell is about to read the next unit of
// its program, which is one of the two moments a held signal waits for.
//
// Called by the front end's run loop, once per unit and once more for the
// read that finds the end — a script file's last line is followed by a read
// that comes back empty, and the handler runs there. See
// Semantics.SelfAimedWindowChangeWaitsForInputOrAChild.
//
// **A command string is not input the shell reads**, and the route is what
// says so: measured 2026-09-26 on zsh 5.9.2, `-c` holding the whole program —
// however many lines it is spread over — never runs the handler at all, where
// the identical program in a file runs it at the line after the `kill`. The
// text was in hand before the shell started, so there is no read for the
// signal to arrive at.
func (r *Runner) ReadingTheNextUnitOfInput() {
	if r.Route == RouteCommandString {
		return
	}
	r.releaseSignalsHeldForInput()
}

// takeSelfPending reports what this subshell raised on itself and has not
// handled yet, and forgets it. No lock; see the field.
func (r *Runner) takeSelfPending() []string {
	got := r.selfPending
	r.selfPending = nil
	return got
}

// runSelfRaisedTraps answers what a subshell raised on itself, at the point
// its body ends.
//
// A handler runs between commands, and the last command of a subshell has no
// command after it — so the element whose *final* write breaks its own pipe
// would set a handler for exactly that and never run it. Measured on `{ trap
// 'echo child >&2' PIPE; echo "$big"; } | true`, with nothing after the failed
// write inside the element: dash, bash 5.3, ksh93 and zsh all print `child`.
//
// It is the subshell's half of what Finish does for the shell at the top, and
// it is called at the end of a *list* rather than where the subshell's body
// was started, because the two are on opposite sides of the body's
// redirections. Measured with the element's standard error sent to a file:
// dash, bash 5.3, ksh93 and zsh all put the handler's output in that file, so
// the handler runs while the redirection is still in force.
func (r *Runner) runSelfRaisedTraps(ctx context.Context) {
	if r.copysArrivalAwaitsARedirection() {
		return
	}
	if !r.inSubshell || len(r.selfPending) == 0 && r.inbox == nil && !r.copiesSignaled() {
		return
	}
	r.runPendingTraps(ctx)
}

// recordSharedDeath notes a fatal signal a subshell sent the process, for
// the top-level runner to die of. First one wins: a process killed twice
// died of the first.
func (r *Runner) recordSharedDeath(name string, sig syscall.Signal) {
	r.recordSharedDeathBy(name, sig, false)
}

// recordSharedDeathBy is recordSharedDeath told whether the copy's own `kill`
// sent it, which is what the shell's EXIT trap may be shown about it.
func (r *Runner) recordSharedDeathBy(name string, sig syscall.Signal, byAKill bool) {
	s := r.sigs()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.diedSig == 0 {
		s.died, s.diedSig = name, sig
		s.diedByAKill, s.diedHolding = byAKill, r.statusAtTheCopy
		s.diedUnderErrexit = byAKill && r.copyUnderErrexit && !r.inCommandSubst
		s.diedCopyHeld = r.status
		s.queued.Store(true)
	}
}

// sharedDeath is a death a subshell caused, as takeSharedDeath hands it over.
type sharedDeath struct {
	name    string
	sig     syscall.Signal
	byAKill bool
	holding int
	// underErrexit and copyHeld are diedUnderErrexit and diedCopyHeld.
	underErrexit bool
	copyHeld     int
}

// takeSharedDeath reports a death a subshell has already caused, once.
func (r *Runner) takeSharedDeath() (sharedDeath, bool) {
	s := r.signals
	if s == nil {
		return sharedDeath{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.diedSig == 0 {
		return sharedDeath{}, false
	}
	d := sharedDeath{
		name: s.died, sig: s.diedSig, byAKill: s.diedByAKill, holding: s.diedHolding,
		underErrexit: s.diedUnderErrexit, copyHeld: s.diedCopyHeld,
	}
	s.died, s.diedSig, s.diedByAKill, s.diedHolding = "", 0, false, 0
	s.diedUnderErrexit, s.diedCopyHeld = false, 0
	s.settleQueued()
	return d, true
}

// takeACopysDeath takes a death a subshell left for the shell, and reports
// whether there was one: a subshell killed the process, and the process is
// this shell. What the EXIT trap then reads, where the subshell's `kill` sent
// it, is a question of its own. See Runner.copysSelfAimedDeathShows.
func (r *Runner) takeACopysDeath() bool {
	d, died := r.takeSharedDeath()
	if !died {
		return false
	}
	shown, asKillRan := r.status, false
	if d.byAKill {
		shown, asKillRan = r.copysSelfAimedDeathShows(d)
	}
	r.signalDeath(d.name, d.sig)
	if d.byAKill {
		r.showTheExitTrapOf(shown, d.name, d.sig, deathLanded{asTheCopysKillRan: asKillRan})
	}
	return true
}

// takePending reports the arrivals the handler has not run yet.
//
// What the shell recorded itself comes first and is already in order; what the
// runtime forwarded — a signal from some other process — is drained after it.
func (r *Runner) takePending() []string {
	s := r.signals
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drainForwarded()
	got := s.pending
	s.pending = nil
	s.settleQueued()
	return got
}

// pendingTrap reports an arrival that has a handler waiting to run, and the
// signal it names.
//
// It looks without taking: running a handler belongs between commands, and a
// builtin that came back *because* of an arrival has not run it. The status it
// reports is the only thing it takes from the arrival.
//
// An ignored signal — a trap with an empty body — is not one of these, which
// is measured: with `trap ” USR1` set, every shell in the panel waits the
// background job out and reports 0.
//
// **A child's death is never one of these either, however it is trapped.**
// That condition is what the wait is *for*: every job this wait is about
// raises it as it ends, so a `wait` that came back on it would come back on
// its own first job every time. It did, and the job it stopped waiting for
// went on writing — `trap 'echo T' CHLD; ( sleep 1; echo b ) & wait` printed
// `T` here and lost the `b`, where bash 5.3.20 prints `b` and then `T`.
//
// Measured 2026-09-23 on bash 5.3.20 with three background sleeps ending a
// tenth of a second apart and a counting CHLD trap: `wait` returns **0** with
// the handler having run **three** times, once per child. Here it returned
// 148 with the handler having run once, the other two children being reaped
// after the script had already ended. Nothing is lost by leaving the arrivals
// on the list — they run at the top of the next statement like every other
// handler, which is where this function's own contract says they belong, and
// the order a script sees is the same.
//
// A signal that is *not* a child's death still ends the wait: `wait` cut
// short by a trapped USR1 is what the panel is unanimous about and what the
// paragraph above this is measured from.
//
// That is bash's answer, and ksh93's and zsh's. dash's `wait` on a job still
// running and BusyBox ash's on any job do come back on a trapped CHLD, which
// a `wait` on a job asks separately — see Runner.childConditionEndsThisWait
// and Semantics.ChildConditionEndsAWait (#7714).
func (r *Runner) pendingTrap() (syscall.Signal, bool) {
	return r.pendingTrapFrom(0)
}

// pendingTrapFrom is pendingTrap over the arrivals from mark on, mark being
// what arrivalMark answered: the ones that came after it and not the ones
// that were already there.
//
// One `read` needs the difference. In the dialects whose read is given up
// only by a signal that arrives while it waits, a signal that came while
// bytes were there to be read is still waiting when the next wait begins, and
// it is not the one that may end that wait (#7027). See
// ReadAbandonedOnlyDuringAWait.
//
// Nothing takes from the list while a builtin is waiting on it — handlers run
// between commands, on the goroutine that is doing the waiting — so the
// arrivals a mark counted are still the front of the list when it is read. A
// `read` that stops to run handlers in the middle of it takes the list there,
// and marks afresh before it waits again (readWatch.runHandlers).
func (r *Runner) pendingTrapFrom(mark int) (syscall.Signal, bool) {
	if name, ok := r.signals.trappedArrivalFrom(mark); ok {
		return trapConditionSignal(name), true
	}
	return 0, false
}

// trappedArrivalFrom is the condition of the first arrival from mark on that
// the shell answers with a handler, a child's death aside. s may be nil.
func (s *signalState) trappedArrivalFrom(mark int) (string, bool) {
	if s == nil {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drainForwarded()
	for _, name := range s.pending[min(mark, len(s.pending)):] {
		if name == "CHLD" {
			continue
		}
		if body, ok := s.traps[name]; ok && body != "" {
			return name, true
		}
	}
	return "", false
}

// arrivalMark is how many arrivals the shell is holding now, for a wait that
// has to tell the ones that come during it from the ones before it. See
// pendingTrapFrom.
func (r *Runner) arrivalMark() int {
	s := r.signals
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drainForwarded()
	return len(s.pending)
}

// awaitOrTrap blocks until done is closed, or until a trapped signal arrives,
// and reports the signal when one did.
//
// This is what makes `wait` interruptible, and `wait` is the only builtin that
// blocks long enough for the difference to be visible. POSIX has a wait cut
// short by a trapped signal report a status above 128 rather than resume, and
// the panel bears that out: with a background job outliving the signal by
// three seconds, every shell measured came back inside the signal's own 200ms
// rather than at the end of the job.
//
// A subshell does not ask the shared state. Its traps are its own table and
// what is in the shared state belongs to the shell at the top, so a subshell
// returning from one would be reacting to a signal it is never going to
// handle. It asks its own lists instead — what was sent to it as a job, what a
// copy of it aimed at its number — which is what cuts a body's `wait` short
// as the shell's is (#7086). See waitinabody.go.
//
// giveUp is a second way out, for the caller that has one: `wait` in the
// dialect that does not go on waiting for a job it has been told *stopped*
// (#2227). nil is the common case and needs no guard — a receive on a nil
// channel is never ready, so a caller with no second way out cannot take one.
func (r *Runner) awaitOrTrap(done, giveUp <-chan struct{}) (sig syscall.Signal, trapped, gaveUp bool) {
	return r.awaitOrArrivalFor(done, giveUp, r.pendingTrap, r.anArrivalEndsABodysWait)
}

// awaitOrArrival is awaitOrTrap with the question of which arrival ends the
// wait handed in: arrived is asked each time something may have come, and the
// wait ends on the signal it names.
//
// awaitOrTrap asks pendingTrap, so that any trapped signal waiting ends it. A
// `read` asks its own question, because the dialects disagree about which
// arrivals give one up — see Semantics.ReadAbandonedWhen — and a second copy
// of this loop beside the first is how the seams below would come to be
// handled in one of them only.
func (r *Runner) awaitOrArrival(
	done, giveUp <-chan struct{},
	arrived func() (syscall.Signal, bool),
) (sig syscall.Signal, trapped, gaveUp bool) {
	return r.awaitOrArrivalFor(done, giveUp, arrived, nil)
}

// awaitOrArrivalFor is awaitOrArrival with the question a subshell asks of
// its own lists handed in as well, nil where the caller's wait is not one an
// arrival for the body ends — a `read`, whose dialects disagree about that
// at the top level and which nobody has measured in a body.
func (r *Runner) awaitOrArrivalFor(
	done, giveUp <-chan struct{},
	arrived, bodyArrived func() (syscall.Signal, bool),
) (sig syscall.Signal, trapped, gaveUp bool) {
	s := r.signals
	// Closed once the shell has been handed a fatal signal from outside to
	// die of, and nil where nothing could be: a wait given up for it ends as
	// a trapped arrival would, and the shell takes the death at its next
	// command. See outsidedeath.go.
	dying := r.abandonsForADeath()
	if s == nil || r.inSubshell {
		if !r.inSubshell {
			bodyArrived = nil
		}
		// What this body's own lists poke, nil where nothing asks them.
		var fromTheShell, fromACopy <-chan struct{}
		if bodyArrived != nil {
			fromTheShell, fromACopy = r.bodysWakes()
		}
		for {
			if bodyArrived != nil {
				if sig, ok := bodyArrived(); ok {
					return sig, true, false
				}
			}
			select {
			case <-done:
				// Asked once more, for the reason the shell's own wait
				// below gives: the arrival wins where both are ready.
				if bodyArrived != nil {
					if sig, ok := bodyArrived(); ok {
						return sig, true, false
					}
				}
				return 0, false, false
			case <-fromTheShell:
			case <-fromACopy:
			case <-giveUp:
				return 0, false, true
			case <-dying:
				return r.waitAbandonedForADeath(), true, false
			case <-r.jobNoticeWake():
				// A *different* background job finished while this wait was
				// blocked, in the dialect that says so the moment it
				// happens. Written here because here is the shell's own
				// goroutine — the job table is its, and the note carries
				// nothing. See Runner.writeFinishedJobNotices (#4531).
				r.writeFinishedJobNotices()
			}
		}
	}
	return r.awaitOnTheShellsList(s, done, giveUp, arrived, dying)
}

// awaitOnTheShellsList is the shell's own half of awaitOrArrivalFor: it waits
// on s, the shell's list, until done or giveUp is closed or arrived names a
// signal. A `sleep` in a subshell the shell runs in its own process waits
// here too, in the dialect where an arrival for the shell ends it. See
// subshellsleep.go.
func (r *Runner) awaitOnTheShellsList(
	s *signalState,
	done, giveUp <-chan struct{},
	arrived func() (syscall.Signal, bool),
	dying <-chan struct{},
) (sig syscall.Signal, trapped, gaveUp bool) {
	for {
		if sig, ok := arrived(); ok {
			return sig, true, false
		}
		select {
		case <-done:
			// Asked once more rather than returned on, because a select
			// offered both would choose between them at random. The job in
			// the reported shape sends the signal as its last act and ends a
			// moment later, so both are ready by the time anything looks —
			// and every shell in the panel reports the signal rather than the
			// job, which is only reproducible if the arrival wins outright.
			if sig, ok := arrived(); ok {
				return sig, true, false
			}
			return 0, false, false
		case <-giveUp:
			// The same rule in the other direction: a job that stopped and
			// then ended is a job that ended, and the two are ready together
			// often enough that a random choice would be a flaky answer.
			select {
			case <-done:
				return 0, false, false
			default:
			}
			return 0, false, true
		case <-r.jobNoticeWake():
			// The same seam as in the plain wait above, and asked each time
			// round so that the option can move under a running session.
			r.writeFinishedJobNotices()
		case <-dying:
			return r.waitAbandonedForADeath(), true, false
		case <-s.wake:
		case sig := <-s.ch:
			s.mu.Lock()
			// Through the same decision the drain uses, which is the whole of
			// this: an arrival that does not count must not count here either.
			// A job's own child raised the kernel's SIGCHLD, this wait took it
			// for a trapped arrival, came back from the wait to run the
			// handler, and the script carried on — so `trap 'echo T' CHLD; (
			// sleep; echo b ) & wait` printed `T` and then lost the `echo b`,
			// where bash 5.3.20 prints `b T`. See signalState.forwarded.
			s.forwarded(sig)
			s.mu.Unlock()
		}
	}
}

// signalName maps a delivered signal back to the condition a trap was set
// under.
//
// The decimal tail is the other half of what a nameless condition needs. A
// trap on one of those subscribes to the real signal — trapSignal's
// signal.Notify takes the number, name or no name — so an arrival from
// outside the process comes back through here, and a lookup that only knew
// the table dropped it on the floor: the handler ran for a signal the script
// sent itself and never for the one its supervisor sent it.
//
// Out of range stays unnamed, which is what keeps this a mapping rather than
// a rendering: a number that is not a signal on this kernel names no
// condition, and nothing can have trapped it.
func signalName(s os.Signal) (string, bool) {
	sys, ok := s.(syscall.Signal)
	if !ok {
		return "", false
	}
	for name, want := range trappableSignals {
		if want == sys {
			return name, true
		}
	}
	if signalInPlatformRange(int(sys)) {
		return strconv.Itoa(int(sys)), true
	}
	return "", false
}

// runPendingTraps runs the handlers for whatever arrived, between commands.
//
// The status is put back afterwards: a handler that runs commands of its own
// must not change what `$?` reports to the script it interrupted. Which status
// the *handler* sees is an axis — zsh shows the one from before the command
// that triggered it, the other three the one that command produced.
func (r *Runner) runPendingTraps(ctx context.Context) {
	// Taken at every moment, so that it is this moment it holds past and
	// never a later one. A death is not held. See waitinabody.go.
	held := r.takeTheHold()
	if !r.inSubshell {
		// Between statements is where a `trap` has taken effect, so it is
		// where the front end hears whether there is an EXIT trap to hand a
		// death from outside over for. See outsidedeath.go.
		r.publishExitTrap()
	}
	if r.takeOutsideDeath() {
		// A fatal signal from another process, before any handler: a shell
		// that is dying runs nothing more but its EXIT trap.
		return
	}
	if r.inSubshell {
		// A subshell is a pretend child process: a signal aimed at `$$` is
		// aimed at the shell at the top, so what has *arrived* is the
		// parent's to handle once the subshell is done — measured, `trap
		// 'echo x' USR1; (kill -USR1 $$; echo sub)` prints sub before x in
		// bash, dash and zsh. Draining the shared list here would run the
		// parent's handler in the child, or worse, lose the arrival to a
		// runner about to be discarded.
		//
		// What the subshell raised on *itself* is not one of those, and it
		// has a list of its own for that reason. A broken pipe an element
		// wrote into is the element's signal: the process never had it, and
		// the handler that answers it is the one the element set. Measured
		// on `{ trap 'echo child >&2' PIPE; echo "$big"; echo reached >&2; }
		// | true`, every shell in the panel runs the element's handler and
		// none of them runs the shell's.
		//
		// And what the shell aimed at this body as a background job, which
		// is the same: the body's signal, answered by the body's handler.
		// See bodyinbox.go.
		// And a copy a dying body waits for stops, so the body gets its
		// turn. See exittrapinabody.go.
		if r.stopForTheBodysDeath() {
			return
		}
		// A signal that ends the body, before anything it had queued: a
		// process killed by one runs nothing more. See bodyinbox.go and
		// Runner.takeTheBodysDeath.
		if r.inbox != nil && r.takeTheBodysDeath() {
			return
		}
		// And what a copy of this body aimed at it, which settles exactly
		// as the body's own `kill` would have: a handler goes on the list
		// read next, and a death ends the body here. See selfkillbody.go.
		if r.settleCopiesSignals() {
			return
		}
		if held {
			return
		}
		pending := r.takeSelfPending()
		if r.inbox != nil {
			pending = append(pending, r.inbox.take()...)
		}
		handled := func(name string) bool { return r.traps[name] != "" }
		pending, ok := r.orderWaitingHandlers(pending, handled)
		if !ok {
			return
		}
		// One that arrived again while it waited, the dialect's way. See
		// waitingsignalagain.go.
		turns, ok := r.arrivingAgainRunsOnce(pending, handled)
		if !ok {
			return
		}
		for _, name := range pending {
			if turns.again(name) {
				continue
			}
			if body, ok := r.traps[name]; ok && body != "" {
				r.runTrapHandler(ctx, name, body)
			}
		}
		return
	}
	if s := r.signals; s == nil || s.nothingArrived() {
		return
	}
	if r.takeACopysDeath() {
		return
	}
	if held {
		return
	}
	s := r.sigs()
	handled := func(name string) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.traps[name] != ""
	}
	pending, ok := r.orderWaitingHandlers(r.takePending(), handled)
	if !ok {
		return
	}
	turns, ok := r.arrivingAgainRunsOnce(pending, handled)
	if !ok {
		return
	}
	// What each arrival had to run as the batch was taken, so that a turn can
	// tell a handler an earlier one took away. See waitingtrapgone.go.
	had := r.handledAsTheBatchIsTaken(pending)
	for _, name := range pending {
		s.mu.Lock()
		body, ok := s.traps[name]
		origin := originElsewhere
		if q := s.origins[name]; len(q) > 0 {
			origin, s.origins[name] = q[0], q[1:]
		}
		s.mu.Unlock()
		if turns.again(name) {
			// Folded into the turn its condition already had, with its
			// origin spent as that turn's was: the queue is one per
			// arrival. See waitingsignalagain.go.
			continue
		}
		firstTurn := had[name]
		delete(had, name)
		if !ok || body == "" {
			if firstTurn && r.waitingSignalLostItsTrap(name, ok) {
				return
			}
			continue
		}
		r.runTrapHandlerFrom(ctx, name, body, origin)
		if r.trapInterrupt {
			// The rest of what arrived waits for nothing: the shell is
			// unwinding.
			return
		}
	}
}

// orderWaitingHandlers puts the arrivals in the order their handlers run, which
// is the dialect's: see Semantics.WaitingHandlersRun. handled reports whether a
// condition has a handler that runs something.
//
// They are one batch: everything that arrived since handlers last ran. A read
// that runs handlers in the middle of it makes its own batches by running them
// (Semantics.ReadHandlersRun).
//
// The axis is asked only where two different conditions with a handler are in
// the batch, the one place the answers part; anywhere else the arrivals are
// handed back as they came, unasked. The bool is false where the axis has no
// answer, and nothing is then run.
//
// The sort is stable, so a condition that is in a batch twice keeps both
// arrivals, next to each other. How many of them run is
// Semantics.WaitingSignalArrivingAgainRunsOnce's to say, asked after this.
func (r *Runner) orderWaitingHandlers(arrivals []string, handled func(string) bool) ([]string, bool) {
	if !severalHandled(arrivals, handled) {
		return arrivals, true
	}
	byNumber := func(a, b string) int {
		return cmp.Compare(trapConditionSignal(a), trapConditionSignal(b))
	}
	var order func(a, b string) int
	switch r.sem().WaitingHandlersRun {
	case WaitingHandlersRunAsTheyArrived:
		return arrivals, true
	case WaitingHandlersRunUpTheSignalNumbers:
		order = byNumber
	case WaitingHandlersRunDownTheSignalNumbers:
		order = func(a, b string) int { return byNumber(b, a) }
	default:
		r.diagf("%s\n", r.unanswered("the order several waiting signal handlers run in"))
		r.status = 2
		r.unspecified = true
		return nil, false
	}
	slices.SortStableFunc(arrivals, order)
	return arrivals, true
}

// severalHandled reports whether a batch holds two different conditions with
// a handler each.
func severalHandled(batch []string, handled func(string) bool) bool {
	first := ""
	for _, name := range batch {
		if !handled(name) {
			continue
		}
		if first == "" {
			first = name
		} else if name != first {
			return true
		}
	}
	return false
}

// runTrapHandler runs one handler body, with what the interrupted script can
// see put back around it.
func (r *Runner) runTrapHandler(ctx context.Context, cond, body string) {
	r.runTrapHandlerFrom(ctx, cond, body, originElsewhere)
}

// runTrapHandlerFrom is runTrapHandler told where the arrival came from.
func (r *Runner) runTrapHandlerFrom(ctx context.Context, cond, body string, origin trapOrigin) {
	fname := r.trapFuncs[cond]
	// The action holds a job number of its own while it runs, inside a
	// command that holds one too, whether it is text or a function: it runs
	// on the account of the command the signal arrived during. Measured
	// 2026-10-05 on zsh 5.9.2 under `-f`, `J` being `sleep 1 & print
	// ${(k)jobstates}` and the signal sent by `kill -USR1 $$; :` (#5909):
	//
	//	trap 'J' USR1, at the top                 2
	//	the same inside f()                       3: f holds 1, the trap 2
	//	TRAPUSR1() { J }, at the top and in f()   2 and 3
	//
	// where text held nothing here and a function took no number of its own
	// inside f. A function trap's call then takes nothing more, a command
	// holding one already. See Runner.whileACommandRuns for `chpwd`, the
	// other caller of this kind.
	if hold, ok := r.holdACommandsJobSlot(true); ok {
		defer hold.release()
	}
	returned, handlerStatus, resumed := r.runTrapAction(ctx, cond, body)
	if resumed && fname != "" && returned && handlerStatus != 0 {
		r.interruptByATrapFunction(handlerStatus, origin)
	}
}

// runTrapAction runs one handler body with what the interrupted script can
// see put back around it, and answers whether the action ended on a
// `return` written in it, the status the action itself ended with, and
// whether the script resumes — no `exit` or other unwinding came out of it.
// What a non-zero return then does is the caller's: a script is interrupted
// by one (runTrapHandlerFrom), and a prompt decides its line by one
// (InterruptAtThePrompt).
func (r *Runner) runTrapAction(
	ctx context.Context,
	cond, body string,
) (returned bool, handlerStatus int, resumed bool) {
	outer := r.status
	if r.ask(r.sem().SignalHandlerSeesEarlierStatus, "the status a signal handler sees") {
		r.status = r.statusBefore
	}
	ctl := r.ctl
	r.ctl = controlNone
	// And the status a bare `return` in this action's own body hands back,
	// which is a question of its own because a handler is not a function.
	// Saved and put back rather than set, so a handler that fires inside
	// another handler's action reports its own entry status and gives the
	// outer one back untouched. See Semantics.TrapReturnStatus.
	outerTrap, outerIn, outerOwn := r.trapEntryStatus, r.inATrapAction, r.trapActionOwnBody
	r.trapEntryStatus, r.inATrapAction, r.trapActionOwnBody = outer, true, true
	r.gaveUpOverAnUnsetParameter = false
	// The action is the shell's own text and no builtin is speaking in it,
	// whichever one was running when the signal arrived: measured
	// 2026-10-04 on zsh 5.9.2, a handler fired by `kill -INT $$` reports a
	// missing command as `s.sh:4: command not found: …`, with no `kill:`.
	outerBuiltin, outerSpeaker := r.inBuiltin, r.speaker
	r.inBuiltin, r.speaker = "", ""
	r.runTrapBody(ctx, cond, body)
	r.inBuiltin, r.speaker = outerBuiltin, outerSpeaker
	returned, handlerStatus = r.callEndedOnAReturn && r.ctl == controlNone, r.status
	r.handlerTakesItsError(cond)
	r.trapEntryStatus, r.inATrapAction, r.trapActionOwnBody = outerTrap, outerIn, outerOwn
	if r.ctl != controlNone {
		return returned, handlerStatus, false
	}
	r.ctl = ctl
	r.status = outer
	return returned, handlerStatus, true
}

// stopSignals releases the handlers a runner installed.
func (r *Runner) stopSignals() {
	s := r.signals
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// The channel stays where it is: it is read without the lock by a waiter
	// selecting on it, so it is allocated once and never replaced. Stopping
	// it is what releases the handlers, and an unsubscribed channel simply
	// never fires again.
	sigbook.Stop(s.ch)
}

// stopSignalsAndRestore is the pair of things a shell that has finished owes
// the process: its handler subscriptions released, and every disposition it
// borrowed put back. Written as one call because forgetting the second is
// exactly what #2446 was.
func (r *Runner) stopSignalsAndRestore() {
	r.stopSignals()
	r.restoreDispositions()
}

// dispositionSink receives the signals taken over to undo an ignore the
// script asked for, and nothing ever reads it.
//
// The same device internal/oracle uses for the same reason, and for the same
// measured reason it is a drain rather than a handler: os/signal never blocks
// on delivery, so a full channel means the signal is dropped.
var dispositionSink = make(chan os.Signal, 1)

// restoreDispositions hands back the signal dispositions the shell borrowed
// from the process it is running in.
//
// A `trap` is the one thing a shell does that reaches outside its own tables.
// Everything else a script can change process-wide is already the Runner's
// own — the working directory is Dir and `cd` declines to call os.Chdir, the
// environment is Env and nothing calls os.Setenv, and `umask` and `ulimit`
// reach the process only through the SetUmask and SetRlimit hooks an embedder
// has to supply. Dispositions were the exception: `trap ” INT` called
// signal.Ignore for the whole process and nothing ever put it back.
//
// For a shell that *is* the process that costs nothing, which is why it went
// unnoticed: the process exits a moment later. It costs a great deal for a
// shell that is not. One test binary runs every corpus snippet in its own
// process — interp's printed-source round-trip — so a case whose program
// ignores a signal at the top level left it ignored for every test after it
// and for every child those tests exec'd, since an ignore survives exec and
// that is the whole of what `nohup` does. The failures landed in unrelated
// tests long afterwards and read as a load-dependent flake (#2446).
//
// Fixed here rather than in the test that noticed, because that test is not
// the only in-process embedder and a scrub around one loop leaves the next
// one to find this the same way.
//
// # How a disposition is put back, which is not how it looks
//
// signal.Reset is the obvious undo and it does not undo an ignore. Measured
// 2026-09-12 against a child that raises the signal at itself: after
// signal.Ignore the child survives, and after signal.Reset it still survives
// — Reset restores the handler that was in place before the Go runtime's,
// which is the SIG_IGN just installed. signal.Notify is what clears it, since
// exec resets a *handled* signal to its default in the child. So the two
// directions are asymmetric: an ignore that has to go back is signal.Ignore,
// and an ignore that has to come off is signal.Notify onto a drain.
//
// That is the same mechanism and the same measurement as
// internal/oracle.scrubSignalDispositions, and the ineffective
// `t.Cleanup(signal.Reset(…))` this replaces in interp's own tests had been
// standing in for it.
//
// What the process keeps is a *handled* signal rather than a defaulted one,
// which Go offers no way back from once SIG_IGN has been installed. It is the
// difference that matters: children see the default, and the process drops a
// signal it would otherwise have been ignoring anyway.
//
// # What is not touched
//
// A signal found exactly as it was left alone, so a script that only
// *handled* a signal does not go near os/signal here — signal.Stop in
// stopSignals already released that subscription, and, measured in the same
// run, Notify followed by Stop leaves a child seeing the default. That is
// what keeps this from taking an embedder's own signal.Notify away with it.
func (r *Runner) restoreDispositions() {
	if r.inSubshell {
		// A subshell shares this state with the shell it was cloned from and
		// has changed none of it — trapSignal returns before the os/signal
		// call for a clone — so putting anything back here would be a child
		// tidying up after its parent, mid-script.
		return
	}
	s := r.signals
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for sig, wasIgnored := range s.borrowed {
		// The shell is about to die of killedBySig and DieBySignal has not
		// run yet. Putting an inherited ignore back would mean the raise does
		// nothing and a shell that reported a signal death does not take one —
		// so the signal the script asked to be killed by keeps the disposition
		// the script gave it.
		dying := sig == r.killedBySig
		// An ignore the process had goes back when the last shell holding the
		// signal lets go, and not before: putting it back takes every other
		// holder's subscription with it (#7052). See heldSignals.
		letGoOfSignal(sig, !dying)
		if dying || wasIgnored || !signal.Ignored(sig) {
			continue
		}
		if r.SetSignalDisposition == nil {
			// An ignore this shell did not install, because a shell that may
			// not touch the process installs none — see keepToItself. It is
			// whoever set it's to take off, and taking it off here would be
			// this shell reaching into the process after all.
			continue
		}
		sigbook.Notify(dispositionSink, sig)
	}
	clear(s.borrowed)
}
