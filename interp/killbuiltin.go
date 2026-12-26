// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/blairham/sh/syntax"
)

// `kill`, which was not a builtin either — and this one was not merely
// borrowed, it was the reason a corpus case could not be trusted.
//
// Every shell in the panel implements `kill` itself, and POSIX lists it as a
// regular builtin, for a reason that has nothing to do with convenience: a
// shell has to know about the signals it sends. `kill -INT $$` is the shell
// aiming a signal at itself, and when /bin/kill does the aiming the shell
// finds out the way any process does — asynchronously, whenever the runtime
// gets round to saying so.
//
// In Go that is a goroutine, and a goroutine is a race. os/signal catches the
// signal and forwards it to a channel from a goroutine of its own, so a drain
// that only reads the channel is asking a question whose answer depends on
// the scheduler. Measured on a busy machine: three runs in three hundred got
// it wrong, one running the handler a command late and two never running it
// at all, against zero failures in the same three hundred runs on an idle
// one. That is not a flaky test, it is a shell that can lose a trapped
// signal, and the corpus was right to keep noticing.
//
// A builtin closes it because the shell does not have to be told what it has
// just done: the arrival is recorded at the point of sending — see
// selfSignaled — and nothing is sent. Not for a trapped signal, an ignored
// one, or one whose default action does nothing, because the process holds
// every other Runner an embedder made and kill(2) would reach all of them
// (#7040). See sendSignal for the four answers and which one hands the
// process to the driver.
//
// Four things are deliberately left out, and none of them worked before
// either — /bin/kill could not do them, so nothing that worked has stopped:
//
//   - Job specs. `kill %1` needs job control rather than signaling.
//   - The bare `kill -l` listing. Four formats over a signal table that is
//     not the same on two operating systems, and this repository's corpus is
//     graded on Linux as well as macOS, so a case recording one machine's
//     table could not pass on both. The translating forms are here and are
//     what the panel agrees on.
//   - dash's refusal of SIG-prefixed names. `trap … SIGINT` is a bad trap to
//     dash exactly as `kill -SIGINT` is a bad option, so this belongs to
//     `trap` as much as to `kill`; an axis answering it for one and not the
//     other would be worse than the gap.
//   - dash's refusal of `-n`. The other three take it.

func init() {
	builtins["kill"] = biKill
}

// knownSignals is what `kill` can send, which is a longer list than what
// `trap` can catch: KILL and STOP are perfectly good things to send and
// cannot be caught by anyone.
//
// The numbers come from the host's own constants rather than a table written
// here, because they are not the same everywhere — 7 is EMT on a BSD and BUS
// on Linux. sharedSignals below is the part every platform has; the rest of
// the table is the platform's own, in platformsignals_<goos>.go, which is
// what makes SIGEMT and SIGINFO present on the machine that has them and
// SIGSTKFLT and SIGPWR present on the machine that has those.
//
// That file also carries platformSignalMax, and the two are not the same
// question. The table is what the shell can *name*; the bound is what the
// kernel will *take*, and on Linux the gap between them is thirty-three
// signals — a script that says `kill -40` there is asking for a real-time
// signal that every reference sends and that this shell refused in every
// dialect (#3168, #3287).
type signalEntry struct {
	Name string
	Sig  syscall.Signal
	// Fatal is whether the default action ends the process, which is what
	// the shell needs to know about a signal it has just sent itself and has
	// no handler for: the script stops there rather than running one more
	// command in a process the kernel has already been told to end.
	//
	// The stopping signals are deliberately not fatal. IO is neither value
	// in the shared table, because it is not one fact: its default action
	// ends the process on Linux and is to discard the signal on a BSD. Two
	// kernels having a signal is a different question from what the signal
	// does, so the *name* stays shared and the answer comes from
	// platformSignalDefaults below.
	Fatal bool
}

var sharedSignals = []signalEntry{
	{"HUP", syscall.SIGHUP, true},
	{"INT", syscall.SIGINT, true},
	{"QUIT", syscall.SIGQUIT, true},
	{"ILL", syscall.SIGILL, true},
	{"TRAP", syscall.SIGTRAP, true},
	{"ABRT", syscall.SIGABRT, true},
	{"FPE", syscall.SIGFPE, true},
	{"KILL", syscall.SIGKILL, true},
	{"BUS", syscall.SIGBUS, true},
	{"SEGV", syscall.SIGSEGV, true},
	{"SYS", syscall.SIGSYS, true},
	{"PIPE", syscall.SIGPIPE, true},
	{"ALRM", syscall.SIGALRM, true},
	{"TERM", syscall.SIGTERM, true},
	{"URG", syscall.SIGURG, false},
	{"STOP", syscall.SIGSTOP, false},
	{"TSTP", syscall.SIGTSTP, false},
	{"CONT", syscall.SIGCONT, false},
	{"CHLD", syscall.SIGCHLD, false},
	{"TTIN", syscall.SIGTTIN, false},
	{"TTOU", syscall.SIGTTOU, false},
	// IO's Fatal is the BSD's here and platformSignalDefaults holds the
	// other kernel's, which is the one entry of this table where the two
	// disagree — measured a signal at a time, below.
	{"IO", syscall.SIGIO, false},
	{"XCPU", syscall.SIGXCPU, true},
	{"XFSZ", syscall.SIGXFSZ, true},
	{"VTALRM", syscall.SIGVTALRM, true},
	{"PROF", syscall.SIGPROF, true},
	{"WINCH", syscall.SIGWINCH, false},
	{"USR1", syscall.SIGUSR1, true},
	{"USR2", syscall.SIGUSR2, true},
}

// knownSignals is the shared table plus this platform's own names, with the
// shared table's default actions corrected where this kernel's differ.
//
// The correction is a third thing the platform file carries and it is not the
// same question as the other two. platformSignals is which signals *exist*
// here; platformSignalMax is how far `kill(2)` will take a number; and
// platformSignalDefaults is what a signal both kernels have *does* when
// nothing has arranged for it. A signal can be shared and still end the
// process on one machine and be discarded on the other, which is exactly what
// SIGIO is, and a shared table has to pick one of the two answers (#3703).
var knownSignals = func() []signalEntry {
	all := append(append([]signalEntry{}, sharedSignals...), platformSignals...)
	for i, k := range all {
		if fatal, ok := platformSignalDefaults[k.Name]; ok {
			all[i].Fatal = fatal
		}
	}
	return all
}()

// signalInPlatformRange reports whether a number is a signal on this kernel,
// whether or not the table above has a name for it.
//
// The two questions come apart only where a platform has more signals than
// names — Linux's real-time range — and that is exactly where every reference
// sends and this shell refused. A bound of zero is a platform nobody
// measured, where the table stays the whole answer.
func signalInPlatformRange(n int) bool {
	return n >= 1 && n <= platformSignalMax
}

// signalTable is the table this dialect reads names out of, which is the
// platform's minus the names this shell has never heard of.
//
// Filtered per Runner rather than per process because it is the *shell's*
// table and not the machine's: ksh93 on this machine names EMT and has no
// name for signal 29, which every other column calls INFO. See
// Semantics.SignalNamesTheShellLacks.
func (r *Runner) signalTable() []signalEntry {
	lacks := r.sem().SignalNamesTheShellLacks
	if lacks == "" {
		return knownSignals
	}
	table := make([]signalEntry, 0, len(knownSignals))
	for _, k := range knownSignals {
		if !slices.Contains(strings.Fields(lacks), k.Name) {
			table = append(table, k)
		}
	}
	return table
}

// knownSignal reports whether a bare, uppercased name is one of the signals
// this shell can send.
func (r *Runner) knownSignal(name string) bool {
	_, ok := r.signalNamed(name)
	return ok
}

// signalNamed is the table entry a bare, uppercased word names, an older
// spelling of a name included.
//
// One lookup for every route a name arrives by — `kill -s`, `kill -SPEC`,
// `kill -l NAME` and `trap` — because the alias is the *table's* and not one
// builtin's: measured 2026-09-17, ksh93u+ and zsh 5.9.2 answer all four with
// IOT and bash 5.3.20 answers none of them. See
// Semantics.SignalNamesTheShellAlsoReads.
func (r *Runner) signalNamed(name string) (signalEntry, bool) {
	if table, ok := r.signalSpelledAs(name); ok {
		// A word this shell spells its own way, back to what the table
		// carries it under — so the name the same shell *writes* for a
		// number reads back to that number, which is what makes it a name
		// and not a rendering.
		name = table
	}
	if canonical, ok := r.signalAlias(name); ok {
		name = canonical
	}
	for _, k := range r.signalTable() {
		if k.Name == name {
			return k, true
		}
	}
	return signalEntry{}, false
}

// signalAlias turns an older name this shell also answers to into the name
// its own table carries.
func (r *Runner) signalAlias(name string) (string, bool) {
	for _, pair := range strings.Fields(r.sem().SignalNamesTheShellAlsoReads) {
		if alias, canonical, ok := strings.Cut(pair, "="); ok && alias == name {
			return canonical, true
		}
	}
	return "", false
}

// signalSpelling is the word this shell writes for a table entry wherever a
// number is turned back into a name — the entry's own name in every column
// but one. See Semantics.SignalNamesTheShellSpellsItsOwnWay.
func (r *Runner) signalSpelling(name string) string {
	for _, pair := range strings.Fields(r.sem().SignalNamesTheShellSpellsItsOwnWay) {
		if table, shell, ok := strings.Cut(pair, "="); ok && table == name {
			return shell
		}
	}
	return name
}

// signalSpelledAs is that field read backwards: the table's name for a word
// this shell spells its own way, so the word is read as well as written.
func (r *Runner) signalSpelledAs(word string) (string, bool) {
	for _, pair := range strings.Fields(r.sem().SignalNamesTheShellSpellsItsOwnWay) {
		if table, shell, ok := strings.Cut(pair, "="); ok && shell == word {
			return table, true
		}
	}
	return "", false
}

// signalListingName is the word the bare listing writes for a table entry,
// which is the entry's own name in every column but one.
func (r *Runner) signalListingName(name string) string {
	if !r.diag().SignalListingWritesTheAlias {
		return name
	}
	for _, pair := range strings.Fields(r.sem().SignalNamesTheShellAlsoReads) {
		if alias, canonical, ok := strings.Cut(pair, "="); ok && canonical == name {
			return alias
		}
	}
	return name
}

func biKill(r *Runner, ctx context.Context, args []string) int {
	r.killQueuedAHandler = false
	st := biKillSend(r, args)
	if r.takeTheSelfAimedDeathAsKillReturns() {
		// The death `kill` sent the shell, in the dialect that takes it
		// here rather than at the next command. See selfaimeddeath.go.
		return r.status
	}
	if r.ctl == controlNone {
		// What the shell just sent itself is handled before `kill` returns,
		// and so before the next command of an and-or list: measured
		// 2026-10-02, `trap 'echo T' USR1; kill -USR1 $$ && echo a` writes T
		// and then a in bash 5.3.20, bash 3.2.57, dash, ksh93u+, zsh 5.9.2
		// and BusyBox ash (the pinned image) alike, where this shell wrote a
		// first. The status is still kill's own, set as it returns (#5359).
		//
		// And the handler sees that status already: `false; kill -INT $$`
		// shows an INT handler `$?` of 0 in bash, dash and ksh93, since the
		// signal is taken after kill has finished. zsh's handler sees the
		// status from before the statement instead, which is an axis that
		// reads statusBefore and not this.
		//
		// **A forked body is no different**, and it was left out: what it
		// sends its own pid goes on the body's own list (signalThisBody),
		// and that list was drained only at the body's next moment between
		// commands. A body whose `kill` was its last command — a pipeline
		// element or a `&` job that is one simple command, `eval 'trap …;
		// kill -USR1 $BASHPID' | cat` — has no such moment, and the handler
		// never ran (#7345). Measured 2026-11-02 under `-c`, each shell in
		// a process group of its own, the body's pid from `$BASHPID`,
		// `$sysparams[pid]` or a child's `$PPID`:
		//
		//	eval 'trap "echo U" USR1; kill -USR1 <pid>' | cat
		//	        U          bash 5.3.20, bash 3.2.57, zsh 5.9.2, ksh93u+,
		//	                   dash; here, before: nothing
		//	( trap "echo U" USR1; kill -USR1 <pid> && echo a )
		//	        U, a       all five; here, before: a, U
		//	eval 'trap "echo U >&2" USR1; kill -USR1 <pid>' 2>/dev/null | cat
		//	        nothing    all five: the handler runs inside the
		//	                   `eval`'s redirection, so as `kill` returns
		//	trap "echo T" USR1; kill -USR1 <pid> | cat
		//	        T          zsh, whose element keeps the parent's traps
		//	eval 'trap "echo E >&2" USR1; kill -USR1 0' | :
		//	        E          all five, beside the shell's own handler
		//
		// So the rule is the top level's, and nothing asks a Semantics
		// axis. A signal aimed at `$$` from a body is still the shell's to
		// answer and is not on the body's list, so the body runs none of
		// the shell's handlers here — see Runner.runPendingTraps.
		r.status = st
		if r.killQueuedAHandler && r.killIsTheNegatedCommand() {
			// Held until the `!` has inverted the status, in the dialect
			// whose handler sees the inverted one. See
			// Runner.killIsTheNegatedCommand.
			r.selfHandlersAfterTheNegation = true
		} else {
			r.runPendingTraps(ctx)
		}
	}
	return st
}

// killIsTheNegatedCommand reports whether the running `kill` is itself the
// sole command of a negated pipeline, in the dialect that answers what the
// shell sent itself after the `!` rather than before it. Asked only where
// the `kill` queued a handler: a fatal signal with none is a death, and where
// that is taken is Semantics.SelfAimedDeathIsTakenAtTheNextCommand's.
//
// The same split as Semantics.SignalHandlerSeesTheNegatedStatus, reached
// through the shell's own builtin rather than from another process.
// Measured 2026-12-02 under `-c`, each shell in a process group of its own,
// `trap 'echo U $?' USR1` in front of each:
//
//	true; ! kill -USR1 $$; echo b$?
//	        bash 5.3.20, 3.2.57: U 1, b1     zsh 5.9.2, ksh93u+, dash: U 0, b1
//	false; ! kill -USR1 $$ && echo a$?
//	        bash: U 1                        zsh: U 1 (its earlier status)
//
// Only `kill` written as the negated command itself: `! f` with the `kill`
// in f, `! eval 'kill …'`, `! { kill …; }` and `! kill … | true` are U 0 in
// both bash builds as everywhere else (#7377). The record of the running
// command is what tells them apart — a `kill` inside a body records itself,
// and only the sole element of a negated pipeline records the pipeline.
func (r *Runner) killIsTheNegatedCommand() bool {
	if r.running.Expr != syntax.Expr(r.negatedSole) {
		return false
	}
	return r.ask(r.sem().SignalHandlerSeesTheNegatedStatus,
		"the status the handler of a signal that lands during a negated command sees")
}

// biKillSend is `kill`'s work, without what it sent itself being handled.
func biKillSend(r *Runner, args []string) int {
	r.forgetANumberNobodyHolds()
	if len(args) == 0 {
		return r.killReport(killUsage, "")
	}
	if args[0] == "-l" {
		return r.killList(args[1:])
	}
	name, sig, rest, err := r.killSignal(args)
	if r.unspecified {
		return r.status
	}
	if err != nil {
		return r.killFailed(err)
	}
	if len(rest) == 0 {
		return r.killReport(killUsage, "")
	}
	return r.killTargets(name, sig, rest)
}

// killSignal reads the leading options and returns the signal to send.
//
// Both spellings mean the same thing and neither is the odd one out: `-s INT`
// is the POSIX form and `-INT` is the one everybody types. `-n` takes a
// number and is the only option here dash does not have.
//
// The signal may also be written *onto* the option with no space — `kill -n9`
// — which is its own reading rather than a spelling of the one above: see
// joinedKillSignal, and Semantics.KillReadsASignalJoinedToItsOption for which
// dialects have it.
func (r *Runner) killSignal(args []string) (string, syscall.Signal, []string, error) {
	spec, form := "TERM", killSpecBare
	joined, isJoined := joinedKillSignal(args[0])
	switch a := args[0]; {
	case a == "--":
		args = args[1:]
	case a == "-s" || (a == "-n" && r.ask(r.sem().KillReadsTheNumberOption, "`kill -n signum`")):
		if len(args) < 2 {
			if r.ask(r.sem().KillOptionWithNoArgumentIsASignalName,
				"`kill -s` with nothing after it read as the signal `s`") {
				// Not a missing argument at all in that reading: the letter
				// is the spec, and it meets the same refusal any other word
				// that names no signal meets.
				spec, form, args = a[1:], killSpecOption, args[1:]
				break
			}
			if r.unspecified {
				return "", 0, nil, nil
			}
			return "", 0, nil, &killError{kind: killMissingSignalArgument, operand: a}
		}
		spec, form, args = args[1], killSpecOptionFor(a), args[2:]
	case a == "-n" && r.unspecified:
		// The axis above went unanswered on the very word it is about, so
		// this shell has already said so.
		return "", 0, nil, nil
	case isJoined && r.ask(r.sem().KillReadsASignalJoinedToItsOption,
		"a signal written onto `kill -n` or `kill -s` with no space") &&
		(a[1] != 'n' || r.ask(r.sem().KillReadsTheNumberOption, "`kill -n signum`")):
		// `-n` joined is still `-n`, and a shell without that option refuses
		// it as one: dash's `kill -n9` is `Illegal option -n`.
		spec, form, args = joined, killSpecOptionFor(args[0][:2]), args[1:]
	case len(a) > 2 && a[:2] == "-n" && r.diag().KillBadSignumIsAUsageError &&
		r.ask(r.sem().KillReadsTheNumberOption, "`kill -n signum`"):
		// The dialect whose `-n` takes the rest of its word whatever it
		// holds, so `-nKILL` is `-n KILL` — a signum that is not a number,
		// and the usage error that is there. Measured 2026-10-04 on ksh93u+
		// 2012-08-01: `kill -nKILL`, `kill -nZ` and `kill -n KILL` each write
		// the usage block alone at 2, where reading the word as letters
		// named five unknown options (#5722).
		spec, form, args = a[2:], killSpecNumberOption, args[1:]
	case len(a) > 2 && a[:2] == "-s" && allDigits(a[2:]) &&
		r.ask(r.sem().KillReadsASignalJoinedToItsOption,
			"a signal written onto `kill -n` or `kill -s` with no space") &&
		r.ask(r.sem().KillJoinsANumberToTheNameOption, "a number written onto `kill -s`"):
		// The looser reading: `-s9` is `-s 9`. See
		// Semantics.KillJoinsANumberToTheNameOption.
		spec, form, args = a[2:], killSpecOption, args[1:]
	case strings.HasPrefix(a, "-") && len(a) > 1:
		if r.unspecified {
			// The axis above went unanswered, and this word is exactly the
			// one it is about. Saying anything further about the signal
			// would be answering a question this shell has just refused.
			return "", 0, nil, nil
		}
		spec, form, args = a[1:], killSpecFlag, args[1:]
	}
	if form != killSpecBare && len(args) > 0 && args[0] == "--" &&
		r.ask(r.sem().KillTakesEndOfOptionsAfterTheSignal,
			"`kill -0 --` with the end-of-options marker behind the signal") {
		// The marker is already taken in front of everything, at the top of
		// this function; this is the *second* place it can stand, and the
		// two are not the same question. `kill -- -1` is one word the panel
		// agrees about. `kill -0 -- -1` is the spelling a script writes when
		// it has a signal to name as well as a negative target, and only
		// three columns take it.
		//
		// Asked only where a signal really was read — form is not bare — so
		// a `kill -- …` that never named one does not consult the axis, and
		// a second marker stays the target it was written as, which is what
		// bash 5.3.20 and ksh93u+ both do.
		args = args[1:]
	}
	name, sig, err := r.signalSpec(spec, form)
	if err != nil {
		return "", 0, nil, err
	}
	return name, sig, args, nil
}

// joinedKillSignal is the signal written onto `-n` or `-s` with no space
// between, and whether the word is that at all.
//
// Which way round the digits go is the whole of the reading, and it is
// measured rather than assumed. `-n` joins a *number* and `-s` joins a
// *name*: `kill -n9` sends signal 9 and `kill -sKILL` sends SIGKILL, while
// `kill -nKILL` and `kill -s9` are neither — they fall through to the bare
// `-SPEC` form and are refused as the signals `nKILL` and `s9`, which is what
// bash 5.3.15 calls them. The two that *are* read report a bad spec without
// the letter, which is how the reading shows in a diagnostic: `kill -n99` is
// `kill: 99: invalid signal specification` there and `kill: n99:` in the
// build that does not read it.
//
// A number reaching `-n` may be 0, the existence probe, which is why this
// tests for digits rather than for a signal: `kill -n0` is status 0 and no
// signal, exactly as `kill -0` is. The emptiness allDigits answers `true` for
// cannot arrive — a word of two characters is not this shape.
func joinedKillSignal(word string) (string, bool) {
	if len(word) < 3 || word[0] != '-' {
		return "", false
	}
	rest := word[2:]
	switch word[1] {
	case 'n':
		return rest, allDigits(rest)
	case 's':
		return rest, !allDigits(rest)
	}
	return "", false
}

// startsWithDigit reports whether a signal spec is number-shaped — which is a
// different question from being a number, and is what separates `-9x` from
// `-NOPE` in the one column that words the two differently.
func startsWithDigit(spec string) bool {
	return spec != "" && spec[0] >= '0' && spec[0] <= '9'
}

// killSpecForm is how the signal was spelled, which two dialects report
// differently: dash and ksh93 call an unrecognized `-Q` an unknown *option*
// and an unrecognized `-s Q` an unknown *signal*, where bash and zsh use one
// message for both and set the two wordings to the same string.
type killSpecForm int

const (
	killSpecBare killSpecForm = iota
	// killSpecOption is `-s`, which takes a signal *name*.
	killSpecOption
	// killSpecNumberOption is `-n`, which takes a signal *number*. Its own
	// form because two dialects treat a number differently from a name:
	// `kill -n 99` reaches `kill(2)` in ksh93 and zsh where `kill -s 99` is
	// refused by both. See Semantics.KillSendsASignalNumberItCannotName.
	killSpecNumberOption
	killSpecFlag
)

// killSpecOptionFor is which of the two option forms a word is, given the
// option itself — `-n` or `-s`, joined spelling included.
func killSpecOptionFor(option string) killSpecForm {
	if option == "-n" {
		return killSpecNumberOption
	}
	return killSpecOption
}

// signalSpec resolves a name or a number to the signal it names.
//
// Signal 0 is not a signal: it is the existence probe, and every shell in the
// panel takes `kill -0 pid` as "is this process there".
func (r *Runner) signalSpec(spec string, form killSpecForm) (string, syscall.Signal, error) {
	bad := func() (string, syscall.Signal, error) {
		kind := killInvalidSignal
		if form == killSpecFlag {
			kind = killIllegalOption
		}
		return "", 0, &killError{kind: kind, operand: spec, fromFlag: form == killSpecFlag}
	}
	// A word written where a *number* goes and not one. `-n 9x` is that by
	// position; `-9x` is that by shape, because a dash-word starting with a
	// digit is a number to the shells that read one there where `-NOPE` is
	// not. One column has a third wording for it — measured 2026-09-17 on
	// zsh 5.9.2, where `kill -9x` is `invalid signal number: -9x`, `kill -n
	// 9x` is `invalid signal number: 9x` and `kill -s 9x` is `unknown
	// signal: SIG9X` with the listing hint after it. Note which of the three
	// carries the dash: the flag form's operand is the whole word (#3167).
	//
	// Every other column falls back to the wording it already has for the
	// form the word arrived in, which is why fromFlag is carried rather than
	// the kind being chosen by whether a dialect has the new string: dash
	// answers `-9x` with `Illegal option -9` at 2 and `-n 9x` with its
	// argument complaint, and those are two different statuses.
	badNumber := func() (string, syscall.Signal, error) {
		return "", 0, &killError{
			kind:     killInvalidSignalNumber,
			operand:  spec,
			fromFlag: form == killSpecFlag,
		}
	}
	if n, err := strconv.Atoi(spec); err == nil {
		if n == 0 {
			// Not a signal at all but the existence probe, and it is asked
			// before anything else because every column takes it after `-s`:
			// `kill -s 0 $$` is 0 in all five, zsh included.
			return "", 0, nil
		}
		if form == killSpecOption &&
			!r.ask(r.sem().KillNameOptionReadsANumber, "a number written after `kill -s`") {
			if r.unspecified {
				return "", 0, nil
			}
			// `-s` takes a name, and a word of digits is not one in the
			// column that holds to it — which reports the digits as the name
			// they are not, hint and all, rather than as a bad number.
			return bad()
		}
		for _, k := range knownSignals {
			if int(k.Sig) == n {
				// The name is the *platform's* here rather than the
				// dialect's, and deliberately: a shell with no name for a
				// number still sends it. ksh93 refuses `kill -INFO` and
				// sends `kill -29`, which is the same split every column
				// draws between a word it will not read and a number the
				// kernel understands.
				return k.Name, k.Sig, nil
			}
		}
		if form != killSpecOption && signalInPlatformRange(n) {
			// A signal this kernel has and this table cannot name — Linux's
			// real-time range, where every reference sends and this engine
			// refused in every dialect. Core rather than an axis: the shells
			// that check are checking the range and not a list of names, so
			// there is nothing here for a dialect to disagree about. `-s`
			// stays out for the reason it stays out below: it takes a name,
			// and a number there is already the wrong kind of word.
			return "", syscall.Signal(n), nil
		}
		// A number this shell has no name for. Two dialects hand it to the
		// kernel anyway and let `kill(2)` be the one to refuse it, which is
		// the difference between a word the shell would not take and a send
		// that failed — see the axis for the measurement, and note it is
		// asked only where the signal was written as a number in a position
		// that takes one, since `-s 99` is a name-shaped operand that
		// happens to be digits.
		//
		// Read rather than `ask`ed, for the reason Runner.EditingMode is:
		// an unanswered axis here would replace one refusal with another
		// rather than stop a shell from guessing. Not sending is a real
		// answer — four of the five columns give it — and it is the one the
		// standard implies, so a vector that says nothing gets a `kill` that
		// keeps its own counsel rather than one that puts a number it has
		// never heard of into a system call.
		if form != killSpecOption && n > 0 && r.sem().KillSendsASignalNumberItCannotName == Yes {
			return "", syscall.Signal(n), nil
		}
		return bad()
	}
	if form == killSpecNumberOption && r.diag().KillBadSignumIsAUsageError {
		// One column reads a word that is not a number after `-n` as a
		// misuse of the option rather than as a signal nobody has, and
		// writes the same block a bare `kill` writes, at the same status.
		return "", 0, &killError{kind: killUsage}
	}
	if form == killSpecNumberOption || (form == killSpecFlag && startsWithDigit(spec)) {
		// Number-shaped and not a number, so it never reaches the name
		// table: `SIG9X` names nothing in any column, and the one shell with
		// a wording for this says so without the prefix.
		//
		// `-s` is excluded and that is measured rather than symmetry: it
		// takes a *name*, so `kill -s 9x` is `unknown signal: SIG9X` with
		// the listing hint in the very column that writes `invalid signal
		// number: -9x` for the flag form.
		return badNumber()
	}
	up := strings.ToUpper(spec)
	if trimmed, had := strings.CutPrefix(up, "SIG"); had && r.knownSignal(trimmed) {
		// Whether the prefix is part of a name is the dialect's answer, the
		// same one `trap` asks — dash reads `SIGCONT` as neither a signal nor
		// an option and says so twice over. Asked only where it decides
		// something: `SIGNOPE` names nothing either way.
		if !r.ask(r.sem().SIGPrefixAccepted, "the SIG prefix on a signal name") {
			return bad()
		}
		up = trimmed
	}
	if k, ok := r.signalNamed(up); ok {
		return k.Name, k.Sig, nil
	}
	return bad()
}

// killTargets signals each operand, reporting each failure as it happens.
//
// A word that is not a number is not a target at all, and every shell treats
// that as an error with the argument rather than a target that failed — so it
// stops here, where a process that has already exited does not.
func (r *Runner) killTargets(name string, sig syscall.Signal, targets []string) int {
	// One dialect reads the `%` operands before it acts on any of them, so a
	// spec that names no job ends the builtin with the operands in front of
	// it neither reported nor delivered to. Asked here, before the loop,
	// because that is where the ordering it is about actually lives — and
	// asked only where it decides something, which is a missing spec with an
	// operand in front of it: a missing spec that is already first is the
	// axis below, and a spec that names a job asks nothing at all. See
	// Semantics.KillReadsJobSpecsBeforeTheOtherOperands.
	if t, ok := r.jobSpecNamingNoJobBehindAnOperand(targets); ok {
		if r.ask(r.sem().KillReadsJobSpecsBeforeTheOtherOperands,
			"`kill a %99` with a job spec that names no job behind another operand") {
			return r.killReport(killNoSuchJob, t)
		}
		if r.unspecified {
			return r.status
		}
	}
	sent, failed := 0, 0
	// The bodies this `kill` has already signaled; see deliverToABody.
	var reached []*Job
	for _, t := range targets {
		aims, named, fromJob, bad := r.killTarget(t)
		switch bad {
		case jobSpecUnanswered:
			return r.status
		case jobSpecAmbiguous:
			r.diagf("%s\n", Wording(r.diag().AmbiguousJobSpec,
				"%[1]s: %[2]s: ambiguous job spec", "kill", strings.TrimPrefix(t, "%")))
			return orDefault(r.diag().KillArgumentStatus, 1)
		case jobMissing:
			// A `%` spec that resolves to nothing is its own complaint, not
			// a malformed pid — and whether the operands behind it are still
			// operands is its own question too, with a column pattern the
			// malformed-word axis below does not share. See
			// Semantics.KillKeepsGoingPastAJobSpecThatNamesNoJob.
			if len(targets) > 1 && r.ask(r.sem().KillKeepsGoingPastAJobSpecThatNamesNoJob,
				"`kill %99 a` with operands behind a job spec that names no job") {
				// The status is killStatus's below, exactly as it is for the
				// malformed word: this decides only whether the loop runs on.
				failed++
				r.killFailed(&killError{kind: killNoSuchJob, operand: t})
				continue
			}
			if r.unspecified {
				return r.status
			}
			// Asked only where the answer can show. `kill %99` alone is this
			// complaint and this dialect's status for it in every column that
			// can be asked, and needs nobody's policy to say so.
			return r.killReport(killNoSuchJob, t)
		case killTargetNotAPid:
			if len(targets) > 1 && r.ask(r.sem().KillKeepsGoingPastAnOperandThatIsNotAPid,
				"`kill a b c` with operands behind one that is not a pid") {
				// The operands behind this one are still operands, and a
				// shell that carries on reports on each of them. The status
				// is left to killStatus below, which is where KillStatus
				// already turns a count of failures into this dialect's
				// number — this axis decides only whether the loop runs on.
				failed++
				r.killFailed(&killError{kind: killNotAPid, operand: t})
				continue
			}
			if r.unspecified {
				return r.status
			}
			// Asked only where the answer can show, which is a list with
			// something behind the bad word in it. `kill a` alone is this
			// complaint and this dialect's status for it in all five
			// columns, and needs nobody's policy to say so.
			return r.killReport(killNotAPid, t)
		}
		if fromJob && r.aimsAJobSpecAtItsGroup(aims) {
			// dash names the job's *process group* rather than its process.
			// With the monitor off — which is every script — the job's
			// process leads no group, so there is no group of that number
			// and the send is ESRCH. Measured 2026-09-16 on Apple's dash-16
			// and on Debian's and Alpine's dash 0.5.12, on a job blocked
			// opening a fifo so that it cannot have finished: `kill -0 %1`,
			// `%%` and `%+` are all `kill: No such process` at 1, where
			// `kill -0 "$!"` on the same job is 0 and `kill -0 -"$!"` is the
			// same refusal. bash, zsh and ksh93 aim at the process and
			// succeed.
			failed++
			r.killFailed(&killError{kind: killNoSuchProcess, operand: t, errno: syscall.ESRCH})
			continue
		}
		if !fromJob && len(aims) == 1 && aims[0].pid == allProcesses && r.refusesTheAllProcessesTarget() {
			// The one operand POSIX gives a meaning of its own: every
			// process this one may signal. ksh93 refuses it by name, and
			// this is the only place the answer can differ — every other
			// number, process group included, is the same send in every
			// dialect, so the question is asked here rather than beside
			// them. EPERM because that is what the refusal means and what
			// the wording in each dialect is already written against.
			failed++
			r.killFailed(&killError{kind: killNotPermitted, operand: t, errno: syscall.EPERM})
			continue
		}
		if body, ok := r.deliverToABody(named, aims, name, sig, reached); ok {
			reached = append(reached, body)
			// A job that is a body of this shell's, whose own traps answer
			// the signal: it goes to them and not to the programs the body
			// has started. See bodyinbox.go.
			sent++
			continue
		}
		if len(aims) == 0 {
			// A target that is there with nothing to reach, which is a job
			// either way: one that has ended and that the script has not
			// waited for — a child a real shell has not reaped yet — or one
			// still running that this shell has no process for. `kill`
			// succeeds at both and nothing receives anything; see
			// Runner.jobProcesses for why the panel says the target is
			// there in each. Every other route out of killTarget names at
			// least one process, so an empty list is one of those two and
			// not a list from anywhere else.
			sent++
			continue
		}
		// A `%` spec naming a job this shell has recorded as stopped, in the
		// one dialect that continues it first. Before the send, because the
		// continue is what makes the send land: a stopped process holds a
		// signal pending until something runs it again, which on Linux is
		// the whole of this bug. See
		// Semantics.KillJobSpecContinuesAStoppedJob.
		r.continueAStoppedJobSpec(named, fromJob, sig)
		if r.unspecified {
			return 2
		}
		// One operand, however many processes it named: the operand is what
		// `kill` reports on, so a job whose pipeline has already lost a
		// member is a job that was signaled and not a target that failed.
		hit, miss := 0, error(nil)
		for _, aim := range aims {
			if aim.ownGroup {
				// The process leads a group, so the signal goes to all of it.
				// Through the same hook `fg` and `bg` use, so that "a job is
				// a group" is said in one place rather than two that could
				// drift.
				if err := r.signalGroupPid(aim.pid, sig); err != nil {
					miss = err
					continue
				}
				hit++
				continue
			}
			if r.stoppedBySignal {
				// This shell has just ended itself. Nothing after the signal
				// runs, including the rest of these targets, and the status
				// is the one signalDeath settled — returned rather than only
				// assigned, because the dispatcher takes what a builtin
				// returns as the command's status.
				return r.status
			}
			if err := r.sendSignal(aim.pid, name, sig); err != nil {
				miss = err
				continue
			}
			hit++
			// And a job whose program this ends is owed that death at the
			// next fork the shell waits for. See Job.deathSent.
			r.noteADeathSent(aim.pid, name)
		}
		if r.stoppedBySignal {
			return r.status
		}
		if hit == 0 {
			failed++
			r.killFailed(&killError{kind: killFailureKind(miss), operand: t, errno: miss})
			continue
		}
		if signalStops(sig) {
			// The job is owed a stop note and has not been given one:
			// `kill(2)` returns when the signal is sent. Recorded so that a
			// script leaving immediately afterwards waits for the note
			// rather than reading the job as still running — see
			// Runner.awaitExpectedStops (#4558).
			r.expectingAStop(named, aims)
		}
		sent++
	}
	if r.stoppedBySignal {
		return r.status
	}
	return r.killStatus(sent, failed)
}

// jobSpecNamingNoJobBehindAnOperand finds the first `%` operand that names no
// job and has something written in front of it.
//
// The position is half the question. A missing spec that is already the first
// operand orders nothing — every column reports it first whether it read the
// specs first or simply read left to right — so only one behind another
// operand can tell the two readings apart, and asking on the other shape would
// put a refusal in front of a script whose answer nobody needs.
//
// It resolves with findJobQuietly rather than killTarget: the lookup is the
// whole of what is being asked, and the rest of killTarget starts counting a
// job's processes.
func (r *Runner) jobSpecNamingNoJobBehindAnOperand(targets []string) (string, bool) {
	for i, t := range targets {
		if !strings.HasPrefix(t, "%") {
			continue
		}
		if _, code := r.findJobQuietly(t); code == jobMissing {
			// The *first* missing spec is the one such a shell reports, and
			// it is only interesting here when something stands in front of
			// it. `kill %99 %98` is the shape that says why the search runs
			// past position zero rather than starting behind it: the answer
			// there is `%99`, and a search that skipped the first operand
			// would have found `%98` and reported the wrong job.
			return t, i > 0
		}
	}
	return "", false
}

// killFailureKind is what a send that failed is reported as: a target that is
// not there, or one that is there and is not ours.
//
// One function for both routes because a group and a process fail the same
// way, and because a gate's refusal arrives here as EPERM and has to land in
// the second — a refused target reads exactly as a target the kernel would
// not let us have. See signalgate.go for why that is the bargain.
// killFailureKind is which complaint a failed send draws, which is three
// cases and not two once a shell can send a signal number it cannot name.
//
// EINVAL is what `kill(2)` answers for a signal the platform does not have,
// and the two shells that get that far word it differently: zsh prints the
// errno — `kill <pid> failed: invalid argument` — and ksh93 gives every
// failed send its one sentence, `kill: <pid>: no such process`, errno
// regardless. Measured 2026-09-16 with `kill -99 $$` on macOS arm64, where
// the same two shells answer `no such process` for a pid that is really
// absent, so the wordings are separable rather than coincidental.
func killFailureKind(err error) killErrorKind {
	switch {
	case errors.Is(err, syscall.EPERM):
		return killNotPermitted
	case errors.Is(err, syscall.ESRCH):
		return killNoSuchProcess
	}
	return killSendFailed
}

// killTargetNotAPid is killTarget's own failure code, past the job lookup's:
// an operand with no `%` that is not a number either.
const killTargetNotAPid = jobSpecUnanswered + 1

// killTarget reads what `kill` was pointed at: a pid, or a job.
//
// A pid is one target and a job is as many as it has processes — `%1` names
// the job, and a backgrounded pipeline is every element of it. Each target
// carries whether its number names a process group, because reaching a group
// is a different call from reaching a process and only one of them is this
// package's to make.
func (r *Runner) killTarget(t string) (targets []jobProcess, named *Job, fromJob bool, bad int) {
	if !strings.HasPrefix(t, "%") {
		n, err := strconv.Atoi(t)
		if err != nil {
			return nil, nil, false, killTargetNotAPid
		}
		if j := r.jobByIdent(n); j != nil {
			// A number this shell invented for a job that has no process of
			// its own — what `$!` gives for `( : ) &` — so it is read as the
			// job it names rather than handed to the kernel. Without this
			// the number would reach `kill` as a process id, which is the
			// whole reason it is out above every id the kernel can issue:
			// it would find nothing. Reading it here is what makes
			// `p=$!; kill "$p"` mean the job the script started. See
			// jobident.go.
			// A number, so it is a pid as far as `kill` is concerned even
			// here: the job spec this shell reads it back as is an
			// arrangement of ours, not a `%` word the script wrote, and the
			// panel aims a number at the process in every column.
			targets, code := r.jobProcesses(j)
			return targets, j, false, code
		}
		if j := r.jobOutlivingItsFirstProcess(n); j != nil {
			// The pid `$!` gave, for a job whose first program has already
			// gone and whose body runs on: in a real shell that number is
			// the fork running the whole list, alive as long as the job is.
			// See jobOutlivingItsFirstProcess (#5387).
			targets, code := r.jobProcesses(j)
			return targets, j, false, code
		}
		return []jobProcess{{pid: n}}, nil, false, jobFound
	}
	j, code := r.findJobQuietly(t)
	if code == jobIsTheSubshell {
		// `kill` misses the subshell itself. See subshellSelfLookup.
		code = jobMissing
	}
	if code == jobOnAnEmptySlot {
		// The running command's slot: a job with nothing to reach, which
		// `kill` sends nothing and succeeds at. See
		// Semantics.ACommandHoldsAJobSlot.
		return nil, nil, true, jobFound
	}
	if code != jobFound {
		return nil, nil, true, code
	}
	targets, found := r.jobProcesses(j)
	return targets, j, true, found
}

// continueAStoppedJobSpec sends SIGCONT to a stopped job before `kill` sends
// it what the script asked for, in the dialect that does that.
//
// The point is delivery and not tidiness. A stopped process holds a signal
// pending until something runs it again, so `kill -STOP %1` followed by
// `kill -TERM %1` is a silent no-op on Linux: the job goes on being listed as
// suspended and the SIGTERM never arrives. zsh continues the job and the
// signal lands; every other column leaves it stopped. See
// Semantics.KillJobSpecContinuesAStoppedJob for the measured rows and for the
// two nouns the rule is keyed on.
//
// Keyed on the operand's **spelling** and not on what the operand resolves
// to, which is the noun the reference pins: `kill -0 %1` on a stopped job
// leaves it `SN` in zsh and `kill -0 "$!"` on that same job, in the same
// second, leaves it `TN`. So `fromJob` is a parameter rather than something
// read back off the job — a job is a job whichever word found it, and the
// word is what decides.
//
// Within this engine the only operand that is not a `%` word and still
// reaches a job is the identity invented for a job with **no process of its
// own** (see jobident.go), and such a job has nothing to continue, so today
// the parameter changes no send. It is still the rule rather than a
// formality: it is what keeps `kill "$!"` from acquiring an opinion about
// job control the moment one of those jobs gains a process.
//
// Not for a stopping signal, which is the one shape that would be
// self-defeating: `kill -STOP %1` on a job that is already stopped leaves it
// stopped in the reference too, and so do TSTP, TTIN and TTOU. Asked before
// the axis is, because a shell that never reaches the axis for those four
// takes the same path in every dialect and a refusal there would be a
// diagnostic about a question nobody has.
//
// Through signalJob rather than through the gate, for the reason `fg` and
// `bg` go that way: this is job control the shell is doing on its own, to a
// job it started and has already passed the exec gate on, and not the signal
// the script named. The script's own signal is gated a few lines below as it
// always was. A policy that refused this one would leave a stopped job that
// nothing could reach and a `kill` that reported success.
//
// A failure to continue is dropped. The job is signaled either way — that is
// the send the script asked for, and it reports its own errors — and a job
// whose last process went away between the lookup and here is an ESRCH
// nobody asked about.
func (r *Runner) continueAStoppedJobSpec(j *Job, fromJob bool, sig syscall.Signal) {
	if !fromJob || j == nil || !j.Stopped || signalStops(sig) {
		return
	}
	if !r.ask(r.sem().KillJobSpecContinuesAStoppedJob, "`kill` continuing a stopped job named by a `%` spec") {
		return
	}
	if r.signalJob(j, syscall.SIGCONT) != nil {
		return
	}
	// The table says what the job is doing, and it is running now. Without
	// this a later `jobs` would report `suspended` for a process the shell
	// has itself continued, which is the reference's answer to neither
	// half: zsh writes `running` there.
	j.Stopped = false
}

// signalStops reports whether the signal's default action is to stop the
// process rather than to end it, to be caught, or to be ignored.
//
// Four of them, and the same four on every platform this builds for. They are
// the exclusion continueAStoppedJobSpec needs, the stop a job is then owed a
// note for, and the one default action sendSignal hands to the process's
// owner rather than answering itself. The list is here rather than as a
// column on signalEntry: `Fatal` already answers a different question about
// the same table — whether the default action *ends* the process — and a
// second boolean beside it would be a field most of its callers would have to
// remember not to use.
func signalStops(sig syscall.Signal) bool {
	switch sig {
	case syscall.SIGSTOP, syscall.SIGTSTP, syscall.SIGTTIN, syscall.SIGTTOU:
		return true
	}
	return false
}

// allProcesses is the pid POSIX defines as every process the caller may
// signal. Named because `-1` read as a bare number beside a process group is
// indistinguishable from any other negative pid, and it is not one.
const allProcesses = -1

// refusesTheAllProcessesTarget reports whether this dialect answers `kill -1`
// with a diagnostic rather than with the signal.
//
// Asked only where the operand is really that pid, which is the discipline
// every conditional axis in this package follows: a shell that sends it and a
// shell that refuses it agree about every other target, so putting the
// question on the common send path would be recording a disagreement where
// there is none.
func (r *Runner) refusesTheAllProcessesTarget() bool {
	return r.ask(r.sem().KillRefusesTheAllProcessesTarget, "`kill` refusing the all-processes target")
}

// aimsAJobSpecAtItsGroup reports whether this dialect points a `%` spec at
// the job's process group, and the group is one that cannot be there.
//
// The pair is one question because only the second half is reachable in a
// script: a group id is its leader's pid, and a process that leads no group
// has no group of its number for anything to receive. So where the dialect
// aims at the group and the job's first process leads none, the send is
// ESRCH by construction and no call has to be made to find that out — which
// also keeps this shell from ever handing a negative number to the kernel on
// a job that shares its own group. Where the monitor did put the job in a
// group of its own, the ordinary group send below is already the right call.
func (r *Runner) aimsAJobSpecAtItsGroup(aims []jobProcess) bool {
	// dash names the first process of the job, so that is the one whose
	// group is in question. Where the monitor did put it in a group of its
	// own the two readings agree — the group is there, and the ordinary
	// group send below reaches it whichever the dialect aims at — so the
	// axis is put only where it decides something, which is the discipline
	// every other conditional axis in this package follows.
	if len(aims) > 0 && aims[0].ownGroup {
		return false
	}
	return r.ask(r.sem().KillJobSpecAimsAtTheGroup, "`kill` aiming a job spec at the job's process group")
}

// jobProcesses is what signaling a job aims at, whether the script named the
// job by a `%` spec or by the number `$!` gave for it.
//
// A group only where the process leads one. Started with the monitor off it
// runs in this shell's group, so naming the group would name the shell — and
// every other job it started, and on a terminal the whole foreground group.
// The process is what `%1` means there (#1738). Job.processes carries that
// answer per process.
//
// One function rather than the same three lines in two places, because the two
// routes are one decision: the number `$!` reports for a job with no process
// is read back as that job, so `kill "$!"` and `kill %1` must reach the same
// thing or the shell has two answers for one question.
func (r *Runner) jobProcesses(j *Job) (targets []jobProcess, bad int) {
	targets = j.processes()
	if len(targets) == 0 {
		if j.Finished() {
			// The job is over and the script has not waited for it, which on
			// every reference is a child that has exited and not been reaped
			// — still a process, and still something `kill` succeeds at
			// aiming a signal nothing will receive. `cmd & p=$!;
			// kill -0 "$p"` is how a script asks whether a job it started is
			// still its own to wait for, and this shell answered no for
			// every job made of builtins or of a compound command, where a
			// real shell has forked and has a body to leave behind (#2938).
			//
			// Nothing is signaled, which is the same as the reference: a
			// signal sent to a child that has already exited reaches nothing
			// either. What changes is only that the target is *there*, which
			// is what it is on every shell until `wait` collects it — and
			// what stops being true here the moment `wait` does, because
			// that takes the job out of the table and the lookups above
			// never reach this.
			return nil, jobFound
		}
		// A job still running with no process of its own, which is two
		// shapes and not one: a background builtin or compound command that
		// will never have a process, and an ordinary external command whose
		// *redirection* is still blocked on an open — `cat < fifo &` — so
		// the process is a moment away rather than never coming. This shell
		// settles a pid of zero at a blocking open so that `&` returns at
		// all, and the job stands here in between; see
		// Runner.settleBackgroundJobBeforeABlockingOpen.
		//
		// It is a target that is *there*, for the reason the finished job
		// above is: every reference forks before it opens anything, so the
		// child exists from the moment `&` returns and answers `kill -0` for
		// the whole of the job's life. Measured 2026-09-15 on bash 5.3.15,
		// zsh 5.9.2, ksh93u+ 2012-08-01 and dash, on a job blocked opening a
		// fifo as a redirection, as an operand, and made only of builtins:
		// `kill -0 "$!"` is 0 in all four for every shape (#2994). This
		// shell answered no to all of them, so the question a script asks
		// before it signals a job read as "that job is gone" while the job
		// was running.
		//
		// What is still not right, and is the same gap #2938 named rather
		// than a new one: nothing is signaled. A job this shell has no
		// process for cannot receive one, so `kill -TERM "$!"` reports the 0
		// the panel reports and the job runs on, where a real shell's fork
		// would have taken it. The number is not spent on anything else —
		// it is read back as the job here rather than handed to the kernel,
		// which is what jobident.go puts it above every issuable pid for —
		// so the failure is a signal that reaches nothing, never a signal
		// that reaches something the script did not name.
		return nil, jobFound
	}
	return targets, jobFound
}

// signalGroupPid sends to a job's process group.
//
// Nil hook means this shell has no way to reach a group, which is not the same
// as the group being gone — so it is reported as a process it could not find
// rather than silently succeeding. Asked before the gate is, because a hook
// that is not there is an action that will not happen, and an audit trail that
// recorded it would be recording a signal nothing sent.
//
// The gate is consulted here rather than inside the hook, and that is the same
// split as everywhere else: the hook is a capability the embedder supplied, in
// the embedder's own code, and the gate is a question about what the script
// asked for. It sees the target the kernel will be given — negative, because
// that is how a process group is named — so a policy reading a pid does not
// have to know which of two calls is about to be made.
func (r *Runner) signalGroupPid(pgid int, sig syscall.Signal) error {
	if r.SignalGroup == nil {
		return errNoJobProcess
	}
	if !r.signalAllowed(-pgid, sig) {
		return syscall.EPERM
	}
	return r.SignalGroup(pgid, sig)
}

// sendSignal sends one signal and settles what it means for this shell.
//
// The recording is the whole point of the builtin. kill(2) has delivered the
// signal by the time it returns, so a trap for it has already fired as far as
// the operating system is concerned, and waiting for os/signal's goroutine to
// confirm that is what made the arrival a matter of timing.
//
// A signal with no handler needs the opposite treatment and for the same
// reason. The kernel picks *some* thread to run the default action on, and a
// shell has several, so the thread that dies is rarely the one that called
// kill: measured, `kill -INT $$` with no trap printed the next command's
// output before the process went away. Nothing here can make that thread win
// the race, and nothing needs to — the script is over either way, so it stops
// here and lets the death arrive whenever it arrives.
//
// # Nothing aimed at this shell alone reaches the kernel
//
// Four answers, and none of them is kill(2). A trap runs the handler; a fatal
// signal nobody handles stops the script and leaves the death to
// Runner.DieBySignal; a signal whose default stops the process is handed to
// Runner.StopThisProcess; and everything else — an ignored signal, and a
// signal whose default action does nothing to a process that is running —
// does nothing at all, because that is the whole of what it does to the shell.
//
// The last answer used to be kill(2) at our own pid, on the reasoning that it
// was harmless: an ignored signal is ignored. It is ignored by *this* shell.
// The process is shared by every Runner an embedder made, and os/signal hands
// an arrival to every one of them that subscribed, so `trap ” USR1; kill
// -USR1 $$` ran another Runner's USR1 handler for a signal nobody sent it — in
// a test binary that runs Runners in parallel, three times in four (#7040).
// Measured 2026-10-29 in a process group of its own, bash 5.3.20, bash
// 3.2.57, ksh93u+ 2012-08-01, zsh 5.9.2 and dash; `alive=0` is every column
// unless the row says otherwise:
//
//	trap '' USR1; kill -USR1 $$; echo alive=$?    alive=0
//	trap '' TERM; kill $$ (and INT, HUP, 30)      alive=0
//	trap '' TSTP; kill -TSTP $$                   alive=0, never stopped
//	trap '' USR1; (kill -USR1 $$; echo in)        in=0 out=0; ksh93 crashes
//	kill -WINCH / -CHLD / -URG / -CONT / -IO $$   alive=0
//	kill -INFO $$                                 alive=0; ksh93 has no INFO
//	kill -TSTP / -TTIN / -TTOU / -STOP $$         stops; alive=0 once continued
//	  …in an orphaned process group               TSTP, TTIN, TTOU: alive=0,
//	                                              never stopped; STOP stops
//
// The ksh93 crash is the reference's own — a forked subshell dying of SIGTRAP
// at 261, every time — and not a reading anything here models.
//
// The stopping rows are why a stop is a hook and not a no-op or a SIGSTOP. A
// stop is the process's to take, exactly as a death is, so a library takes
// none; and the kernel discards TSTP, TTIN and TTOU for an orphaned group,
// which only a raise of the very signal the script named can reproduce.
//
// That leaves the gate with nothing to say about a signal aimed here, and the
// boundary drawn where it belongs: every call that does reach the kernel goes
// through killProcess, which asks first, and every one of them is aimed at
// another process.
func (r *Runner) sendSignal(pid int, name string, sig syscall.Signal) error {
	// Signal 0 is the existence probe and delivers nothing, and anything
	// aimed elsewhere is somebody else's process. A negative pid, and 0
	// meaning this shell's process group, are for the other members as well
	// as for the shell, so they go to the kernel — and where the group is the
	// shell's own, the shell's copy is answered at the send. See
	// signalTheShellsOwnGroup (#7043).
	//
	// Except a group only this shell has: the one a placeholder leads for a
	// body forked with the monitor off, which leads nothing in a shell that
	// forks. Before the probe, because `kill -0 -N` is the same refusal
	// (#7238). See aimedAtAGroupNoForkLeads.
	if r.aimedAtAGroupNoForkLeads(pid) {
		return syscall.ESRCH
	}
	if sig == 0 {
		return r.killProcess(pid, sig)
	}
	if pid != os.Getpid() {
		// Except for the one other number that names a shell rather than
		// somebody else: the group a forked body leads, which is what this
		// shell answers when such a body asks which process it is. The
		// process is the shell only at the top level, and keying the rule on
		// the process alone sent a subshell's signal to the placeholder that
		// leads its group (#4596). See selfkillbody.go.
		if r.aimedAtThisBody(pid) {
			return r.signalThisBody(name, sig)
		}
		// And the group of a body this runner is a copy of, which is that
		// body's to answer and never its placeholder's (#7233).
		if a := r.bodyAroundNamed(pid); a != nil {
			r.signalTheBodyAround(a, name, sig)
			return nil
		}
		// A group kill from inside a job a real shell forked under the
		// monitor, at that job's group, which the shell is not in (#7246) —
		// a pipeline element's and a process substitution's where the
		// dialect makes them groups (#7318, #7306). See jobgroupsignal.go.
		if r.theJobAGroupKillReaches(pid) != nil {
			return r.signalTheJobsGroup(name, sig)
		}
		if aimedAtTheShellsOwnGroup(pid) {
			return r.signalTheShellsOwnGroup(pid, name, sig)
		}
		return r.killProcess(pid, sig)
	}
	s := r.sigs()
	// The condition the trap table is keyed by, which is the name only where
	// the shell has one: a number past the table's last name is trapped under
	// its decimal spelling, and the send resolves it to an empty name because
	// there is nothing in the table to resolve it to. Looking the empty name
	// up found no handler however carefully the script had set one (#3798).
	key := trapKey(name, sig)
	s.mu.Lock()
	body, trapped := s.traps[key]
	if r.keepsTheIgnoreOnEntry(s, key, sig) {
		// Still ignored because the process was started ignoring it, so
		// what lands is an ignore whatever the table lists — every column
		// writes `alive` after `kill -s HUP $$` there. See ignoreonentry.go.
		body, trapped = "", true
	}
	s.mu.Unlock()
	if !catchableSignal(sig) {
		// `trap` takes KILL and STOP because every shell on the panel does,
		// and the entry it leaves is a listing rather than a handler: nothing
		// can catch either signal, so what follows is what would have
		// followed with no trap at all. Measured — `trap 'echo T' KILL; kill
		// -KILL $$` prints nothing and exits 137 in all six — which is
		// exactly the treatment below for a signal nobody trapped, so the
		// table is stepped over rather than answered a second way (#2919).
		//
		// This shell would otherwise be the one place the promise came true:
		// a signal aimed at `$$` never reaches the kernel here — see
		// selfSignaled — so a KILL handler would have fired, and a script
		// that traps KILL defensively would have survived `kill -9` here and
		// nowhere else.
		//
		// The ignore is stepped over too. `trap '' KILL` leaves an entry with
		// an empty body, which is not a handler, and taking it for one would
		// let a script that ignores KILL survive `kill -9` here and nowhere
		// else. An ignore that cannot be honored lands where no trap at all
		// lands: KILL on signalDeath, which stops the script and leaves the
		// dying to Runner.DieBySignal, and STOP on the stop below.
		trapped = false
	}
	if name == "" && !signalInPlatformRange(int(sig)) {
		// Not a signal at all: a number with no name and past the kernel's
		// last, which two columns send anyway — see
		// KillSendsASignalNumberItCannotName — and whose answer is the
		// kernel's refusal, EINVAL, printed as each column prints it. The
		// call is made because the refusal is the answer, and it reaches
		// nobody, which is the property everything below is about. (On a
		// platform nobody measured the bound is 0, and an unnamed number
		// there takes this road as it always did.)
		return r.killProcess(pid, sig)
	}
	switch {
	case trapped && body != "":
		// The shell is the only thing listening, so the kernel is not
		// involved: the handler runs before the next command because the
		// arrival was recorded here, not because a goroutine was quick.
		//
		// The key and not the name, because the pending list is read against
		// the trap table and a nameless number has no entry under "".
		//
		// Unless the condition is not what the script just sent, which is
		// one condition and not a class: see selfAimedSignalIsTheCondition
		// and Semantics.SelfAimedChildSignalRunsTheTrap (#4756).
		if r.selfAimedSignalIsTheCondition(key) {
			r.selfSignaled(key)
			r.killQueuedAHandler = true
			// And the subshell it came from ends, in the dialect that runs
			// it in the shell's own process. See subshelltrappedsignal.go.
			r.endsTheSubshellOnATrappedSignal(sig)
		}
	case trapped:
		// An ignore: `trap '' NAME` leaves an entry with an empty body, and
		// the whole of what the signal then does to the shell is nothing —
		// for a fatal signal and a stopping one alike, measured above. So
		// nothing is sent. This was kill(2) at our own pid until #7040, and
		// the process it reached held every other Runner an embedder made.
	case !trapped && fatalSignal(name, sig) && r.untrappedSignalIgnored(name):
		// The shell has taken this signal's default action away from the
		// kernel and put nothing in its place, so the raise is not merely
		// survivable — it does not happen. Reported as sent, because the
		// builtin succeeded: what the signal then did is not `kill`'s answer.
		//
		// Except to a subshell in the one dialect that runs it in the
		// shell's own process: the signal lands on the subshell, which
		// ignores nothing, and ends it while the shell above carries on.
		// Measured 2026-10-16, `ksh -i -c '(kill -TERM $$; echo inner); echo
		// st=$?'` writes `st=271` and nothing else, and QUIT is `st=259`;
		// the other columns write `inner` and `st=0` (#6718). See
		// Semantics.SubshellRunsOnAfterSignalingTheShell.
		//
		// An interactive ALRM is not one of those: what drops it there is a
		// handler of the shell's own, which the parentheses keep, and they
		// run on. See Semantics.InteractiveAlarm.
		if r.inSubshell && name != "ALRM" && !r.ask(r.sem().SubshellRunsOnAfterSignalingTheShell,
			"whether a subshell runs on after signaling the shell") {
			r.status = 128 + int(sig)
			if r.sem().SignalDeathStatusIsTwoFiftySix == Yes {
				r.status = 256 + int(sig)
			}
			r.stopTheShell()
		}
		return nil
	case !trapped && fatalSignal(name, sig):
		// Nothing is sent here either, and for a sharper reason. A signal
		// already on its way arrives on whichever thread the kernel picks,
		// which may be while the shell is still running an EXIT trap — that
		// is how a `bye` went missing from a case that expects one. The shell
		// knows it is dying; the dying is the driver's to do, once there is
		// nothing left to run.
		if r.inSubshell {
			// The process this pid names is the top-level shell, and a
			// subshell is a pretend child of it: the parent dies and the
			// sender does not — measured, `(kill -INT $$; echo s)` prints s
			// and the parent stops after the subshell. Note that the
			// *parent's* table decided trapped above, which is the same
			// boundary: a trap the subshell set for itself catches nothing
			// aimed at a pid it does not have.
			//
			// A background job's is a signal from another process instead,
			// where a front end takes one: see jobkillsshell.go.
			if !r.aJobsSignalComesFromOutside(sig) {
				r.recordSharedDeathBy(name, sig, true)
			}
			// And whether the subshell has anything left to do is the
			// dialect's. Five of the six run the rest of the body, because
			// five of the six gave the subshell a process of its own and the
			// signal was aimed at the parent. ksh93 runs a subshell in the
			// shell's own process, so the signal lands on the very thing
			// that was about to run the next command — and nothing here
			// forks either, which is what makes this a choice rather than a
			// consequence. See Semantics.SubshellRunsOnAfterSignalingTheShell.
			if !r.ask(r.sem().SubshellRunsOnAfterSignalingTheShell,
				"whether a subshell runs on after signaling the shell") {
				// Only the subshell stops here. The death is already
				// recorded, so the parent takes it at the next sequence
				// point and ends by the signal exactly as it would have.
				//
				// At the status a command killed by the signal reports, as
				// the ignored case above leaves it: the parent's EXIT trap
				// reads it. Measured 2026-10-30, `trap 'echo "bye $?"' EXIT;
				// (kill -TERM $$)` writes `bye 271` in ksh93 (#7062). Read
				// rather than asked, as there.
				r.status = 128 + int(sig)
				if r.sem().SignalDeathStatusIsTwoFiftySix == Yes {
					r.status = 256 + int(sig)
				}
				r.stopTheShell()
				// And it ended where the signal landed, so it runs no EXIT
				// trap of its own, nor does an unforked subshell around it
				// (#7153). See subshelltrappedsignal.go.
				r.endedWhereAFatalSignalLanded()
			}
			return nil
		}
		if r.holdTheSelfAimedDeath(name, sig) {
			// Sent, and the shell has caught it to run its EXIT trap: the
			// rest of the operands are still `kill`'s to send. See
			// selfaimeddeath.go.
			return nil
		}
		r.signalDeath(name, sig)
	case signalStops(sig):
		// The default action stops the process, and a stop is the process's
		// to take for the reason a death is: a line of script in a Runner
		// embedded somewhere else would otherwise suspend the host until
		// somebody found it. So it goes to the hook `suspend` already uses —
		// nil in a library, where the script carries on as it does in every
		// column once something continues it, and filled in by driver with a
		// raise of this very signal, which keeps every rule the kernel has
		// about it: TSTP, TTIN and TTOU are discarded for an orphaned group,
		// and a disposition the front end holds answers for the process.
		if r.StopThisProcess == nil {
			return nil
		}
		return r.StopThisProcess(sig)
	default:
		// A signal whose default action does nothing to a process that is
		// running: WINCH, CHLD, URG, CONT, and INFO and IO where this kernel
		// discards them. Nothing happens to the shell, so nothing is sent,
		// for the reason an ignore sends nothing above.
	}
	return nil
}

// untrappedSignalIgnored reports whether this shell has replaced a signal's
// default action with nothing, so that raising it at itself does neither what
// the kernel would do nor what a trap would.
//
// SIGQUIT is the only one the panel does this for, and the question is asked
// only where the panel disagrees about it. Interactive is unanimous — all five
// ignore an untrapped QUIT with `-i` — and so is every other fatal signal, so
// the axis is consulted for one signal in one mode and nowhere else.
//
// A second axis sits behind the first and is reached only through it. `trap -
// QUIT` gives the signal back its default action in zsh and leaves the ignore
// standing in bash and ash, so a shell that has been asked to restore the
// default is no longer ignoring anything. Asking it here rather than beside
// the first keeps it out of the shells the first has already answered no for:
// they are killed by an untrapped QUIT with or without the reset, so both
// readings run their scripts the same way and neither has to answer.
func (r *Runner) untrappedSignalIgnored(name string) bool {
	if name == pipeName {
		// Not through bornIgnoring: `trap - PIPE` does not take this one
		// away in the shell that has it. See Semantics.InteractivePipe.
		ignored, _ := r.interactivePipe()
		return ignored
	}
	return bornIgnoring(name, r.Interactive, func() bool { return r.defaultRestored(name) },
		func(a Answer, what string) (bool, bool) {
			yes := r.ask(a, what)
			// Refused rather than answered. Saying "still ignored" here
			// would swallow the refusal and run the next command, which is
			// the one thing an unanswered axis must not do; saying "not
			// ignored" hands the caller back to the path that reads
			// r.unspecified and reports it.
			return yes, r.unspecified
		}, r.sem())
}

// bornIgnoring is the rule untrappedSignalIgnored and IgnoresUntrapped both
// answer from, so that a signal the shell sends itself and one that arrives
// from another process meet the same shell. It used to be the first road
// alone, and the second was the Go runtime's: an interactive shell that
// ignored `kill -QUIT $$` died of the same signal sent by `kill` from outside.
//
// Two signals, and both measured unanimous for an interactive shell —
// 2026-10-16, `-i -c 'kill -TERM $$; echo alive'` on a pipe and the same and
// `sh -c 'kill -TERM $PPID'` at a pseudo-terminal: bash 5.3, bash 3.2, ksh93u+,
// dash, zsh 5.9.2 and BusyBox ash 1.37.0 all write `alive` and carry on, and
// the same holds for QUIT (#6718). Without `-i` every one of them dies of an
// untrapped TERM, and QUIT is the axis QuitIgnoredWhenNotInteractive.
//
// A child is not ignoring anything: `sh -c 'kill -TERM $$'` is 143 at the same
// prompt in every column, which is why this is a handler that drops the
// arrival and never a SIG_IGN a child would inherit.
//
// And `trap -` takes the ignore away in one column only — see
// Semantics.QuitResetRestoresTheDefault, which answers it for TERM too: zsh's
// reset is the default action for either signal, and the others keep what the
// shell was born with.
//
// answer reads an axis and says whether the read was refused; restored says
// whether `trap -` has named the signal.
func bornIgnoring(name string, interactive bool, restored func() bool,
	answer func(Answer, string) (yes, refused bool), sem *Semantics,
) bool {
	switch {
	case name == "TERM" && interactive, name == "QUIT" && interactive:
	case (name == "XCPU" || name == "XFSZ") && interactive:
		// One shell's interactive ignore reaches these two as well. See
		// Semantics.InteractiveIgnoresResourceLimitSignals.
		yes, refused := answer(sem.InteractiveIgnoresResourceLimitSignals,
			"whether an interactive shell ignores an untrapped XCPU or XFSZ")
		if !yes || refused {
			return false
		}
	case name == "ALRM" && interactive:
		// And one keeps a handler for ALRM that does nothing. Read rather
		// than asked — see Semantics.InteractiveAlarm.
		if sem.InteractiveAlarm != InteractiveAlarmIsIgnored {
			return false
		}
	case name == "QUIT":
		yes, refused := answer(sem.QuitIgnoredWhenNotInteractive,
			"whether an untrapped QUIT ends a shell that is not interactive")
		if !yes || refused {
			return false
		}
	default:
		return false
	}
	if !restored() {
		return true
	}
	restores, refused := answer(sem.QuitResetRestoresTheDefault,
		"whether `trap -` on an ignored signal restores its default action")
	return !restores && !refused
}

// IgnoresUntrapped hands a front end the same question for a signal that
// arrives from another process: does this shell, with no trap for it, do
// nothing at all? The shape is TrapsSignal's and for the same reason — it is
// asked from a goroutine of the front end's own, so what it closes over is
// what the shell was when it was taken and the shared signal state behind its
// lock, never the Runner's fields. Take it again once Interactive is set.
//
// The axes are read and not asked here, because there is nobody on this
// goroutine to refuse to: an unanswered one reads as no, which leaves the
// signal to end the shell as it did before anything ignored it.
func (r *Runner) IgnoresUntrapped() func(sig syscall.Signal) bool {
	s, sem, interactive := r.sigs(), r.sem(), r.Interactive
	// Whether the shell holds a terminal is asked here, on the shell's own
	// goroutine, and not on the front end's. See Semantics.InteractivePipe.
	pipeIgnored, _ := r.interactivePipe()
	return func(sig syscall.Signal) bool {
		name, ok := signalName(sig)
		if !ok {
			return false
		}
		if name == pipeName {
			return pipeIgnored
		}
		return bornIgnoring(name, interactive, func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.defaultRestored[name]
		}, func(a Answer, _ string) (bool, bool) { return a == Yes, a != Yes && a != No }, sem)
	}
}

// UntrappedHangupExit hands a front end the question signalDeath asks of a
// HUP the script sent itself, for one that arrives from another process: does
// this shell, with no trap for it, end the way `exit` ends it rather than by
// the signal, and with which status? The shape is IgnoresUntrapped's and for
// the same reason — it is asked from a goroutine of the front end's own.
//
// Read and not asked, as IgnoresUntrapped's axes are: an unanswered axis reads
// as no, which leaves the shell to die of the signal as the runtime's default
// already had it do.
//
// Only the status, for a shell with nothing to run on its way out: one with an
// EXIT trap or an exit hook is handed the HUP instead, through
// TakesAFatalSignal, and exits the way the self-signaled route does, trap,
// hook and all (#7054, #7066).
func (r *Runner) UntrappedHangupExit() func() (status int, exits bool) {
	sem := r.sem()
	return func() (int, bool) {
		return hangupExitStatus, sem.HangupIsAnOrderlyExit == Yes
	}
}

// fatalSignal reports whether a signal with no handler ends the process.
//
// Asked of the number as well as the name, because the two come apart exactly
// where the platform's range runs past its table: `kill -40 $$` on Linux names
// nothing and is still a signal the kernel delivers, and reading the answer out
// of a table keyed by name gave every one of those thirty-three numbers the
// answer a signal nobody has — survivable — so the shell ran on at status 0
// where all five references die at 128 + N (#3777).
//
// The name is asked first and the number only where there is no name, so a
// platform whose table covers its whole range never reaches the second half.
// An out-of-range number does not either: it has no name for the same reason,
// but it is not a signal, and the send that carries it is the kernel's to
// refuse — see KillSendsASignalNumberItCannotName.
func fatalSignal(name string, sig syscall.Signal) bool {
	for _, k := range knownSignals {
		if k.Name == name {
			return k.Fatal
		}
	}
	return name == "" && signalInPlatformRange(int(sig)) &&
		platformUnnamedSignalsEndTheShell
}

// signalDeath stops the script because the shell has just killed itself.
//
// The status is the one a process killed by a signal reports, and it is set
// here rather than left to the driver because the driver will not get the
// chance if the kernel is quicker.
//
// Except where the ending is not a death at all. One shell in the panel ends
// on an untrapped SIGHUP the way `exit 1` ends it, and recording no death is
// the whole of that: nothing sets killedBy, so the driver raises nothing, the
// EXIT trap runs without ExitTrapRunsOnSignalDeath being asked, and an `exit`
// inside that trap still takes the status. Both routes here — the raise, and
// a subshell's raise collected by the parent — pass through this function,
// which is why the answer is read here rather than at either of them.
func (r *Runner) signalDeath(name string, sig syscall.Signal) {
	r.stoppedBySignal = true
	if name == "ALRM" && r.alarmTimesOut() {
		// Not a death either, in the one shell whose interactive handler
		// ends the session on it. See Semantics.InteractiveAlarm.
		r.alarmTimeout(sig)
		return
	}
	if name == "HUP" && r.ask(r.sem().HangupIsAnOrderlyExit,
		"whether an untrapped HUP exits the shell rather than killing it") {
		r.status = hangupExitStatus
		r.captureLeavingContexts(false)
		r.stopTheShell()
		r.hungUp = true
		return
	}
	if name == pipeName {
		if _, exits := r.interactivePipe(); exits {
			// Nor here, in the one shell that ends an interactive session
			// with no terminal on a PIPE the way it ends one on a HUP, at
			// the signal's number. See Semantics.InteractivePipe.
			r.status = int(sig)
			r.captureLeavingContexts(false)
			r.stopTheShell()
			r.hungUp = true
			return
		}
	}
	if r.fatalSignalEndsOnlyTheExitTrap(name) {
		// Not a death either, in the one shell where a fatal signal while
		// the EXIT trap runs ends the trap. See exittrapdeath.go.
		return
	}
	// Where it was taken, for a `function name { … }` call it may end
	// instead. See keywordcalldeath.go.
	r.deathTaken = takenDeath{depth: r.depth, held: r.status}
	r.killedBy, r.killedBySig = name, sig
	r.diedOfSig = sig
	r.status = 128 + int(sig)
	r.stopTheShell()
}

// diedOfItsOwnSignal reports whether this shell sent itself a fatal signal and
// has still to die of it.
//
// The number and not the name, because a platform can deliver a signal this
// shell has no name for and the death is no less real for that: Linux's
// real-time range is thirty-three numbers `kill` sends and the table cannot
// name, and reading the empty name as "no death" left the EXIT trap, the
// history file and above all the re-raise all treating a killed shell as one
// that had exited normally (#3777). Zero is not a signal — `kill -0` is the
// existence probe and never reaches signalDeath.
func (r *Runner) diedOfItsOwnSignal() bool { return r.killedBySig != 0 }

// hangupExitStatus is what a shell that treats SIGHUP as an exit exits with.
// Measured, and it is a constant rather than the signal's number: it stays 1
// whatever the previous command reported.
const hangupExitStatus = 1

// killStatus answers what the whole command reports, which is an axis with
// three answers rather than a majority and an exception.
//
// Only where it is actually a question. One target that failed is 1 in every
// shell in the panel, and it takes a second target for the three answers to
// become visible at all, so the common case needs no dialect.
func (r *Runner) killStatus(sent, failed int) int {
	if failed == 0 {
		return 0
	}
	if sent+failed == 1 {
		return 1
	}
	switch r.killStatusPolicy() {
	case KillStatusAnySuccess:
		if sent > 0 {
			return 0
		}
		return 1
	case KillStatusFailureCount:
		return failed
	default:
		return 1
	}
}

// signalCell is one position of the bare listing: the number the host gives
// it, and the word this shell writes there.
type signalCell struct {
	sig  int
	text string
}

// signalListing is the bare listing's positions, in the host's numbering.
//
// It walks the *platform's* table rather than this dialect's, because a
// position the dialect cannot name is not always a position it leaves out.
// Measured 2026-09-17: ksh93u+ on macOS writes `SIG29` where every other
// column writes `INFO`, and dash on Linux writes a bare `16` for the STKFLT
// it is short of — two shells with the same gap and two renderings of it, and
// this engine dropped the row in both. See
// Diagnostics.KillListingUnnamedPosition, whose empty value is the third
// answer: leave the position out, which is what a shell whose table is the
// platform's never has to decide.
//
// The walk runs to platformSignalMax and not to the last name, because those
// are the two separate questions signalEntry's own comment names — what the
// shell can name against what the kernel will take — and a position past the
// last name is the same gap as a position the dialect is short of, reached
// from the other side. Where the kernel's range runs past the table, the
// listing said the position did not exist while the translating form
// answered for it: `kill -l 40` writes `40` (#3287) on a machine whose bare
// listing skipped 40 entirely, so one shell gave two answers to what 40 is
// called (#3792). A dialect whose rendering is empty still leaves it out,
// which is what makes that the third answer rather than a missing one.
func (r *Runner) signalListing() []signalCell {
	return r.signalListingUpTo(platformSignalMax)
}

// signalListingUpTo is that walk with the kernel's bound handed to it rather
// than read out of the build, which is the only way to ask it the question the
// issue is about on every machine that runs the tests.
//
// The gap it fills exists exactly where a kernel takes more numbers than this
// table has names for, and that is one of the two platforms: macOS names every
// number its `kill(2)` accepts, so a test reaching this through
// platformSignalMax asserts the fix on Linux and asserts nothing at all here —
// and a probe that cannot fail on the machine it is written on is the one that
// gets believed. See TestTheListingFillsEveryPositionTheKernelTakes, which
// hands it a bound past the table and fails on the walk this replaced.
func (r *Runner) signalListingUpTo(maxSig int) []signalCell {
	byNumber := append([]signalEntry{}, knownSignals...)
	sort.Slice(byNumber, func(i, j int) bool { return byNumber[i].Sig < byNumber[j].Sig })
	unnamed := r.diag().KillListingUnnamedPosition
	cells := make([]signalCell, 0, len(byNumber))
	// next is the lowest position nothing has been written for yet, so the
	// positions the table has no entry at all for are filled in around the
	// entries rather than after them — a gap below the last name is the same
	// question as the range above it.
	next := 1
	fill := func(upto int) {
		if unnamed == "" {
			next = max(next, upto)
			return
		}
		for ; next < upto; next++ {
			cells = append(cells, signalCell{next, fmt.Sprintf(unnamed, next)})
		}
	}
	for _, k := range byNumber {
		fill(int(k.Sig))
		switch {
		case r.knownSignal(k.Name):
			cells = append(cells, signalCell{int(k.Sig), r.signalSpelling(r.signalListingName(k.Name))})
		case unnamed != "":
			cells = append(cells, signalCell{int(k.Sig), fmt.Sprintf(unnamed, int(k.Sig))})
		}
		next = max(next, int(k.Sig)+1)
	}
	fill(maxSig + 1)
	return cells
}

// listSignalTable writes the whole signal table, which is what `kill -l`
// with no operands prints and — in the one dialect whose `trap` has the
// letter — what `trap -l` prints too.
//
// One function for both because they are one listing: measured 2026-09-17,
// bash 5.3.20's `trap -l` is its `kill -l` byte for byte, and the table is
// the shell's rather than either builtin's (#3474). This wrote one bare name
// per line under `trap` while `kill` already had all four shapes, so the
// same shell answered the same question two ways.
//
// The order is the host's numbering and not the order the table is written
// in, which is what makes the listing a fact about the machine rather than
// about this file.
func (r *Runner) listSignalTable() int {
	cells := r.signalListing()
	names := make([]string, len(cells))
	for i, c := range cells {
		names[i] = c.text
	}
	// Four shells, four shapes; the constant says whose this is.
	switch r.diag().KillListing {
	case KillListingNumbered:
		var b strings.Builder
		for i, k := range cells {
			fmt.Fprintf(&b, "%2d) SIG%s", k.sig, k.text)
			// A tab after every entry and a newline instead of it at the end
			// of a row, so a short last row carries the tab it was separated
			// by and then a newline of its own. Measured: bash's last line is
			// `31) SIGUSR2<tab>` on a 31-signal machine and
			// `64) SIGRTMAX<tab>` on a 64-signal one, and the full rows above
			// them end with no tab at all.
			if (i+1)%5 == 0 {
				b.WriteByte('\n')
				continue
			}
			b.WriteByte('\t')
			if i == len(cells)-1 {
				b.WriteByte('\n')
			}
		}
		r.printf("%s", b.String())
	case KillListingNumberedPerLine:
		var b strings.Builder
		for _, k := range cells {
			// The number in a two-wide right-aligned column and the name
			// bare — ` 1) HUP` and `10) USR1`. No `SIG` and no packing, so
			// this shares only the number column with the shape above it.
			fmt.Fprintf(&b, "%2d) %s\n", k.sig, k.text)
		}
		r.printf("%s", b.String())
	case KillListingSpaceJoined:
		r.printf("%s\n", strings.Join(names, " "))
	case KillListingZeroFirst:
		r.printf("0\n%s\n", strings.Join(names, "\n"))
	default:
		r.printf("%s\n", strings.Join(names, "\n"))
	}
	return 0
}

// killList is `kill -l`.
//
// The translating forms are the useful ones and the panel agrees on them:
// a number gives the name and a name gives the number. The bare listing is
// four different formats over the platform's table, which is why it took a
// platform table to write: it was one machine's shortest column before, and
// a case recording it could not pass on both.
func (r *Runner) killList(args []string) int {
	if len(args) == 0 {
		return r.listSignalTable()
	}
	for _, a := range args {
		if n, err := strconv.Atoi(a); err == nil {
			name, ok := r.killListName(n)
			if r.unspecified {
				return r.status
			}
			if !ok {
				return r.killReport(killListNumberNotASignal, a)
			}
			if name == "" {
				// The blank answer is **no output at all** and not an empty
				// line. Measured 2026-09-21 in the panel's pinned image,
				// GNU bash 5.3.20 on Linux: `kill -l 32` and `kill -l 160`
				// each write zero bytes and exit 0, where this wrote a
				// newline and lost `bash/builtins.tests` over it (#3984).
				// See Semantics.KillListLeavesAnUnnamedSignalBlank.
				continue
			}
			_, _ = fmt.Fprintln(r.stdout(), name)
			continue
		}
		switch r.killListAcceptsName() {
		case No:
			return r.killReport(killNotAPid, a)
		case Unspecified:
			return r.status
		}
		name, sig, err := r.signalSpec(a, killSpecOption)
		if err != nil || name == "" {
			// The listing form's own complaint rather than the signal
			// spec's, which is measured: BusyBox ash says `unknown signal
			// 'nope'` for `kill -l nope` and `bad signal name 'nope'` for
			// `kill -s nope`, where the other columns word both alike and
			// so are unmoved by the kind (#3165).
			return r.killReport(killListNumberNotASignal, a)
		}
		_, _ = fmt.Fprintln(r.stdout(), int(sig))
	}
	return 0
}

// killListName turns a number into what `kill -l` writes for it.
//
// The number is not a signal number. It is an *exit status*: `$?` is 128 plus
// the signal for a child the kernel ended, so `kill -l "$?"` is the ordinary
// way a script turns a death back into a name, and every shell on the panel
// answers `kill -l 129` with `HUP`. This engine refused all four columns
// until #3053, because the lookup was against the signal table alone.
//
// Three axes, because the agreement stops at the common case:
//
//   - how far the 128 comes off. bash, zsh and dash take it off once and keep
//     the result only when it names something; ksh93 and BusyBox ash subtract
//     while the number is still 128 or more, which is what makes `kill -l
//     257` HUP there and a refusal in the other three.
//   - what is left when nothing matches: printed back in zsh, ksh93 and ash,
//     refused in bash and dash.
//   - whether 0 is `EXIT`, which is the trap table's pseudo-signal rather
//     than the kernel's.
//
// The first subtraction is not one of them. It is unanimous, so it is core
// and asks nobody; the axes begin where the references stop agreeing.
//
// The number printed back is the number **as written**. The two shells that
// reduce repeatedly have already walked it down by the time they reach the
// printing, and zsh — the one that prints a number it did not reduce — keeps
// its single subtraction only where it names a signal. That sentence was
// here before the code said it: the reduced number was offered the
// unnamed-in-range answer first, so zsh's `kill -l 160` came back `32`
// where the shell writes `160` (#3984).
func (r *Runner) killListName(n int) (string, bool) {
	if name, ok := r.killSignalName(n); ok {
		return name, true
	}
	if name, ok, answered := r.killListUnnamedInRange(n); answered {
		return name, ok
	}
	// One 128 off, kept when what is left names a signal. Unanimous across
	// the seven columns — bash 5.3, bash-as-`sh`, bash 3.2, zsh, ksh93, dash
	// and BusyBox ash all answer `kill -l 129` with `HUP` and `kill -l 159`
	// with the last signal on the table — so it is core and asks nobody.
	if n >= 128 {
		if name, ok := r.killSignalName(n - 128); ok {
			return name, true
		}
		// The reduction landed on a signal the kernel has and this shell has
		// no name for, and that is where the columns part. Measured
		// 2026-09-21 in the panel's pinned images, `kill -l 160` on the
		// kernel whose real-time range starts at 32: dash answers `32` and
		// bash answers nothing at all, both of them taking the *reduction's*
		// own answer, where zsh 5.9.2 answers `160` — the number as written.
		//
		// So the road belongs to the columns that refuse a number they
		// cannot name, and the axis is read rather than asked because the
		// columns it is Yes for have an answer of their own below: zsh's is
		// the written number and ksh93's and BusyBox ash's is the repeated
		// reduction, which lands back here on a number under 128. A shell
		// that has chosen neither reaches those asks and is refused there,
		// which is right — the four columns really do give three answers to
		// this row (#3984).
		if r.sem().KillListPrintsANumberItCannotName == No {
			if name, ok, answered := r.killListUnnamedInRange(n - 128); answered {
				return name, ok
			}
		}
	}
	// Past here the panel parts, and each question is asked only where the
	// numbers reach it.
	if n == 0 {
		if r.ask(r.sem().KillListNamesZeroAsExit, "`kill -l 0` naming the EXIT trap") {
			return "EXIT", true
		}
		if r.unspecified {
			return "", false
		}
	}
	if n >= 128 {
		if r.ask(r.sem().KillListReducesRepeatedly, "`kill -l 257` reduced by 128 more than once") {
			for n >= 128 {
				n -= 128
			}
			return r.killListName(n)
		}
		if r.unspecified {
			return "", false
		}
	}
	if r.ask(r.sem().KillListPrintsANumberItCannotName, "`kill -l 160` answered with the number") {
		// The number **as written**, which is why this is asked before the
		// reduced number gets a second chance below: zsh 5.9.2 answers
		// `kill -l 160` with `160` and not with the `32` that 160 less 128
		// lands on, measured 2026-09-21 in the panel's pinned image beside
		// `kill -l 191` giving `RTMAX-1` — so the one subtraction this
		// column makes is kept only where it names a signal (#3984). The
		// two columns that reduce repeatedly reach here with a number the
		// loop above has already walked down, which is the same rule.
		return strconv.Itoa(n), true
	}
	return "", false
}

// killListUnnamedInRange answers `kill -l N` for a number this kernel really
// has and this shell has no name for, and reports whether that was the
// question at all.
//
// The panel writes the number back at status 0 — dash included, which refuses
// a number *outside* the range at 2. Those are two questions and running them
// together is what made dash's row read as a dialect answer (#3287). bash is
// the one column that answers with **nothing at all**, which is the axis: not
// an empty line, zero bytes. Measured 2026-09-21 in the panel's pinned image,
// `kill -l 32 | od -c` in bash 5.3.20 is an empty file at status 0 (#3984).
//
// Nothing on a platform whose whole range the table names can reach this
// through a number alone; on macOS it is reached through a shell whose own
// table is short of the platform's, which is ksh93 and signal 29.
func (r *Runner) killListUnnamedInRange(n int) (name string, ok, answered bool) {
	if !signalInPlatformRange(n) {
		return "", false, false
	}
	if r.ask(r.sem().KillListLeavesAnUnnamedSignalBlank,
		"`kill -l` writing nothing for a signal it has no name for") {
		return "", true, true
	}
	if r.unspecified {
		return "", false, true
	}
	return strconv.Itoa(n), true, true
}

// killSignalName is the signal table read backwards, and the only lookup
// `kill -l` had before #3053.
//
// This dialect's table rather than the platform's, which is what makes
// ksh93's `kill -l 29` the number 29 where every other column here writes
// INFO: the signal is there and the shell has no name for it.
func (r *Runner) killSignalName(n int) (string, bool) {
	for _, k := range r.signalTable() {
		if int(k.Sig) == n {
			// The shell's own word where it has one, which is the same word
			// its listing writes: a column that renames a signal renames it
			// everywhere a number comes back as a name. Not the listing's
			// alias preference, which one column holds for its listing
			// alone — see signalListingName.
			return r.signalSpelling(k.Name), true
		}
	}
	return "", false
}

// killError is a `kill` that did not get as far as signaling anything.
type killError struct {
	kind    killErrorKind
	operand string
	// errno is what `kill(2)` said, for the one wording that prints it. Nil
	// for every failure the shell decided on its own.
	errno error
	// fromFlag says the spec was written as `-SPEC` rather than after `-s`
	// or `-n`, which two things read: the status a number-shaped refusal
	// carries, and whether the operand is printed with its dash.
	fromFlag bool
}

type killErrorKind int

const (
	// killUsage is nothing to signal: no operands at all.
	killUsage killErrorKind = iota
	// killMissingSignalArgument is `-s` with nothing after it.
	killMissingSignalArgument
	// killInvalidSignal is a name or number that names no signal.
	killInvalidSignal
	// killListNumberNotASignal is a number `kill -l` could not turn into a
	// name. Its own kind because one dialect calls the operand an exit
	// status there and a signal name everywhere else, which is the whole
	// point of the listing form: the number it is given is a `$?`.
	killListNumberNotASignal
	// killInvalidSignalNumber is a word written where a *number* goes and
	// not one: `-n 9x`, and `-9x`, which is number-shaped by starting with a
	// digit. One dialect has a third wording for it, distinct from both the
	// unknown-signal one and the unknown-option one; every other column
	// falls back to whichever of those two the form it arrived in already
	// draws, which is what killError.fromFlag decides.
	killInvalidSignalNumber
	// killIllegalOption is the same thing spelled as a flag, which two
	// dialects report as an unknown option instead.
	killIllegalOption
	// killNotAPid is an operand that is not a number.
	killNotAPid
	// killNoSuchProcess is a target that is not there.
	killNoSuchProcess
	// killSendFailed is a send the kernel refused for any other reason,
	// which is reachable only where the shell sends a signal number it has
	// no name for — see Semantics.KillSendsASignalNumberItCannotName. One
	// dialect prints the errno here and the rest fall back on the sentence
	// they use for a target that is not there, which is measured: ksh93
	// really does call an EINVAL `no such process`.
	killSendFailed
	// killNotPermitted is a target that is there and is not ours.
	killNotPermitted
	// killNoSuchJob is a `%` spec that names no job.
	killNoSuchJob
)

func (e *killError) Error() string { return e.fallback() }

// verbs is what a wording may name: the operand as written, and its first
// character alone. One dialect wants the second for an illegal option and
// nothing else wants it at all.
func (e *killError) verbs() []any {
	first := e.operand
	if r := []rune(first); len(r) > 0 {
		first = string(r[0])
	}
	// Exactly one prefix, however many the operand arrived with: zsh names an
	// unknown signal `SIGQ` for `Q` and `SIGNOPE` for `SIGNOPE`, so passing
	// the operand as written to a format that adds one gave SIGSIGNOPE.
	prefixed := "SIG" + strings.TrimPrefix(strings.ToUpper(e.operand), "SIG")
	// And the kernel's own words, for the dialect that prints them. Go
	// spells an errno the way strerror does and in lower case already —
	// `invalid argument` — which is how zsh prints it.
	reason := ""
	if e.errno != nil {
		reason = e.errno.Error()
	}
	// And the operand as the script wrote it, dash and all, which is the one
	// verb the flag form needs: zsh prints `invalid signal number: -9x` for
	// the flag and `: 9x` for `-n 9x`, so the dash belongs to the *form* and
	// not to the wording.
	written := e.operand
	if e.fromFlag {
		written = "-" + written
	}
	return []any{e.operand, first, prefixed, reason, written}
}

func (e *killError) fallback() string {
	switch e.kind {
	case killMissingSignalArgument:
		return "kill: %[1]s: option requires an argument"
	case killInvalidSignal, killIllegalOption, killListNumberNotASignal, killInvalidSignalNumber:
		return "kill: %[1]s: invalid signal specification"
	case killNotAPid:
		return "kill: %[1]s: not a pid"
	case killNoSuchJob:
		return "kill: %[1]s: no such job"
	case killNoSuchProcess, killSendFailed:
		return "kill: (%[1]s) - No such process"
	case killNotPermitted:
		return "kill: (%[1]s) - Operation not permitted"
	}
	return "kill: usage: kill [-s sigspec | -n signum | -sigspec] pid ... or kill -l [sigspec]"
}

func (e *killError) format(d *Diagnostics) string {
	switch e.kind {
	case killMissingSignalArgument:
		// The operand is the option itself, which is the only thing that
		// tells the two sentences apart: one column calls what `-s` wants a
		// signame and what `-n` wants a numeric signum.
		if e.operand == "-n" {
			return orElse(d.KillMissingNumberArgument, d.KillMissingSignalArgument)
		}
		return d.KillMissingSignalArgument
	case killInvalidSignal:
		return d.KillInvalidSignal
	case killListNumberNotASignal:
		return orElse(d.KillListBadNumber, d.KillInvalidSignal)
	case killInvalidSignalNumber:
		// The form the word arrived in picks the fallback, so a dialect with
		// no wording of its own answers exactly as it did before there was
		// one: an unknown option for `-9x`, an unknown signal for `-n 9x`.
		if e.fromFlag {
			return orElse(d.KillInvalidSignalNumber, d.KillIllegalOption)
		}
		return orElse(d.KillInvalidSignalNumber, d.KillInvalidSignal)
	case killIllegalOption:
		return d.KillIllegalOption
	case killNotAPid:
		return d.KillNotAPid
	case killNoSuchJob:
		return d.KillNoSuchJob
	case killNoSuchProcess:
		return d.KillNoSuchProcess
	case killSendFailed:
		return orElse(d.KillSendFailed, d.KillNoSuchProcess)
	case killNotPermitted:
		return d.KillNotPermitted
	}
	return d.KillUsage
}

// status is what this class of failure reports, which is three questions
// rather than one: a dialect can be strict about arguments and relaxed about
// options, and one is strict about neither.
func (e *killError) status(d *Diagnostics) int {
	switch e.kind {
	case killUsage:
		return orDefault(d.KillUsageStatus, 2)
	case killIllegalOption, killMissingSignalArgument:
		return orDefault(d.KillBadOptionStatus, 1)
	case killNoSuchJob:
		// A missing job is its own number in one column and the argument
		// status everywhere else — see Diagnostics.KillNoSuchJobStatus, where
		// the measurement that separates them is.
		return orDefault(d.KillNoSuchJobStatus, orDefault(d.KillArgumentStatus, 1))
	case killInvalidSignalNumber:
		// The same split the wording takes, and for the same reason: dash
		// answers 2 for an illegal option and its argument complaints
		// elsewhere, so a shared status here would move one of them.
		if e.fromFlag {
			return orDefault(d.KillBadOptionStatus, 1)
		}
		return orDefault(d.KillArgumentStatus, 1)
	}
	return orDefault(d.KillArgumentStatus, 1)
}

func orDefault(v, fallback int) int {
	if v == 0 {
		return fallback
	}
	return v
}

// usesTheOptionWording reports whether this failure is written with the
// unknown-option wording, which two kinds reach: the option complaint itself,
// and a number-shaped word in the flag form, whose fallback is that wording.
func usesTheOptionWording(e *killError, d *Diagnostics) bool {
	if e.kind == killIllegalOption {
		return true
	}
	return e.kind == killInvalidSignalNumber && e.fromFlag && d.KillInvalidSignalNumber == ""
}

// lines is the complaint, which is one line in every dialect but one.
//
// ksh93 splits a dash-word into its characters and says `kill: -N: unknown
// option` for each, in order and repeats included — its option parser's doing
// rather than `kill`'s, and measured as such: `kill -NOPE` is four lines there
// and `kill -Q` is one. The word itself is never printed.
func (e *killError) lines(d *Diagnostics) []string {
	if e.kind == killNoSuchJob {
		if line, ok := jobSpecMiss(d, "kill", e.operand); ok {
			return []string{line}
		}
	}
	w, fallback := e.format(d), e.fallback()
	if !usesTheOptionWording(e, d) || !d.KillIllegalOptionPerLetter {
		return []string{Wording(w, fallback, e.verbs()...)}
	}
	out := make([]string, 0, len(e.operand))
	for _, c := range e.operand {
		per := &killError{kind: e.kind, operand: string(c), fromFlag: e.fromFlag}
		out = append(out, Wording(w, fallback, per.verbs()...))
	}
	return out
}

// killReport prints one failure and returns the status it carries.
func (r *Runner) killReport(kind killErrorKind, operand string) int {
	return r.killFailed(&killError{kind: kind, operand: operand})
}

func (r *Runner) killFailed(err error) int {
	var ke *killError
	if !errors.As(err, &ke) {
		r.diagf("kill: %v\n", err)
		return 1
	}
	d := r.diag()
	if ke.kind == killNoSuchJob && r.jobSpecMissIsSilent() {
		return 1
	}
	target := ke.kind == killNoSuchProcess || ke.kind == killNotPermitted || ke.kind == killSendFailed
	// One dialect prints the usage and a failed target with no location and
	// no shell name at all. The one that writes its *own name* in front of
	// every `kill` message says so through Diagnostics.BuiltinNamesTheShellAlone
	// instead, which the ordinary prefix path already reads.
	bare := (ke.kind == killUsage && d.KillUsageUnprefixed) ||
		(target && d.KillTargetUnprefixed)
	say := r.diagf
	if bare {
		say = r.errf
	}
	if ke.kind == killNoSuchJob && d.KillNoSuchJobIsLocated {
		// The one `kill` complaint that is located as an ordinary builtin's
		// in the dialect whose others name the shell alone. See
		// Diagnostics.KillNoSuchJobIsLocated.
		r.locatedDespiteTheShellAlone = true
		defer func() { r.locatedDespiteTheShellAlone = false }()
	}
	for _, line := range ke.lines(d) {
		say("%s\n", line)
	}
	if usesTheOptionWording(ke, d) && d.KillIllegalOptionUsage != "" {
		// Printed once however many complaints came before it, which is what
		// took it out of the wording: one shell splits a dash-word into its
		// letters and complains about each, and the block follows the lot.
		//
		// It is the same block a bare `kill` writes, so it is prefixed the
		// same way — which in the one shell that has it is not at all.
		usage := r.diagf
		if d.KillUsageUnprefixed {
			usage = r.errf
		}
		usage("%s\n", d.KillIllegalOptionUsage)
	}
	if (ke.kind == killInvalidSignal || ke.kind == killIllegalOption) && d.KillUnknownSignalHint != "" {
		r.diagf("%s\n", d.KillUnknownSignalHint)
	}
	return ke.status(d)
}
