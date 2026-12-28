// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/blairham/sh/syntax"
)

// trapOutcome is what reading trap's options decided: either a status to
// return, or that the remaining words are trap's ordinary arguments.
type trapOutcome int

// trapKeepGoing is not a status. It is outside the range a builtin can
// return, so it cannot be confused with one.
const trapKeepGoing trapOutcome = -1

// trapOptions reads the leading options, the way printfOptions does.
//
// `trap` took none at all before this: `trap -p` set a trap whose action was
// the word `-p`, and the shell then failed to run it when the trap fired —
// a wrong answer that only surfaced later, and somewhere else. That is still
// zsh's answer, and is now zsh's alone.
//
// Ending them at `--` is unanimous, and a lone `-` is trap's own word for
// "put this condition back", never an option. The rest is which letters the
// dialect knows: bash has `-p`, `-P` and `-l`, ksh93 only `-p`, dash none at
// all, and zsh does not read options here in the first place.
func (r *Runner) trapOptions(args []string) ([]string, trapOutcome) {
	// A loop over words and over the letters in each, as every other
	// builtin reads its options. It was one step — on the reasoning that
	// each option is the whole command — and that read `trap -p -x name` as
	// a listing of the conditions `-x` and `name`, where bash 5.3.20 refuses
	// `-x` as an option, and `trap -p -l` as a listing where bash lists the
	// signals. Measured 2026-09-16, bash 5.3.20:
	//
	//	trap -p -x name     trap: -x: invalid option, and the usage line, 2
	//	trap -px EXIT       the same
	//	trap -p -- EXIT     the EXIT listing, 0
	//	trap -p -l          the signal list, 0 — `-l` wins, in either order
	//	trap -pP EXIT       trap: cannot specify both -p and -P, 2
	//	trap -l -p -P       the same refusal, ahead of the list
	var p, bigP, l bool
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if len(a) < 2 || a[0] != '-' {
			break
		}
		if a == "--" {
			i++
			break
		}
		// Whether options are read at all comes first, because it is asked
		// of the letters this shell knows as much as of the ones it does
		// not: zsh takes `-p` as the action just as it takes `-Q`.
		if !r.ask(r.sem().TrapParsesOptions, "trap reading a leading `-` word as an option") {
			if r.unspecified {
				return nil, 2
			}
			return args[i:], trapKeepGoing
		}
		known := ""
		for _, c := range a[1:] {
			var has bool
			switch c {
			case 'p':
				has = r.ask(r.sem().TrapPrintsWithP, "`trap -p`")
			case 'P':
				has = r.ask(r.sem().TrapPrintsBareWithP, "`trap -P condition`")
			case 'l':
				has = r.ask(r.sem().TrapListsSignalsWithL, "`trap -l`")
			default:
				continue
			}
			if r.unspecified {
				return nil, trapOutcome(r.status)
			}
			if has && !strings.ContainsRune(known, c) {
				known += string(c)
			}
		}
		for _, c := range a[1:] {
			if !strings.ContainsRune(known, c) {
				return nil, trapOutcome(r.refuseOption("trap", a, known))
			}
			switch c {
			case 'p':
				p = true
			case 'P':
				bigP = true
			case 'l':
				l = true
			}
		}
	}
	rest := args[i:]
	switch {
	case p && bigP:
		r.diagf("%s\n", Wording(r.diag().TrapBothPrintLetters, "trap: cannot specify both -p and -P"))
		return nil, 2
	case l:
		return nil, trapOutcome(r.listSignals())
	case bigP:
		if len(rest) == 0 {
			// The one option that insists on an operand: printing every
			// trap without saying which is `-p`'s job.
			r.diagf("%s\n", Wording(r.diag().TrapBarePrintNeedsCondition,
				"trap: -P requires at least one signal name"))
			return nil, 2
		}
		return nil, trapOutcome(r.printTraps(rest, true))
	case p:
		return nil, trapOutcome(r.printTraps(rest, r.printsBareWithConditions(rest)))
	}
	return rest, trapKeepGoing
}

// printsBareWithConditions answers whether naming conditions to `-p` changes
// what it prints.
//
// ksh93 is the dialect that says yes: `trap -p` writes the whole `trap -- :
// EXIT` line and `trap -p EXIT` writes just the action, which is what bash
// spells `-P`. Asked only when there are conditions, so the dialects that do
// not have the question are never marked as failing to answer it.
func (r *Runner) printsBareWithConditions(conds []string) bool {
	if len(conds) == 0 {
		return false
	}
	return r.ask(r.sem().TrapPrintsBareWithConditions, "`trap -p condition` writing the action alone")
}

// printTraps writes what is currently trapped, either every condition or the
// named ones. Bare is `-P`: the action alone, with nothing around it.
//
// A condition that is not trapped prints nothing and is not an error, which
// is how `trap -p EXIT` reports "nothing there" in both dialects that have it.
func (r *Runner) printTraps(conds []string, bare bool) int {
	// The listing a subshell inherited, where this dialect still shows it —
	// nil at the top level, in a subshell that has modified a trap, and in
	// the dialects that reset the listing with the traps.
	kept, refused := r.keptTrapListing()
	if refused {
		return r.status
	}
	if len(conds) == 0 {
		if bare {
			return 0
		}
		if kept != nil {
			return r.printKeptTraps(kept)
		}
		return r.printEveryTrap()
	}
	for _, c := range conds {
		if st, stop := r.printNamedTrap(c, kept, bare); stop {
			return st
		}
	}
	return 0
}

// printKeptTraps lists the traps a subshell inherited the listing of.
func (r *Runner) printKeptTraps(kept []savedTrap) int {
	for _, e := range kept {
		action, refusedExit := r.keptTrapAction(kept, e.cond)
		if refusedExit {
			return r.status
		}
		if action == nil {
			continue
		}
		r.printTrapEntry(e.cond, *action)
	}
	return 0
}

// printEveryTrap lists every trap this shell holds: the signals, then the
// pseudo-conditions.
func (r *Runner) printEveryTrap() int {
	// hideInherited is asked once, and only when an inherited ignore is
	// about to print — a listing with none never asks.
	hideInherited, askedHide := false, false
	for _, name := range r.listedTrapOrder() {
		if name == "EXIT" {
			r.printTrapEntry("EXIT", *r.listedExitTrap())
			continue
		}
		if r.inheritedIgnored[name] {
			if !askedHide {
				hideInherited = r.ask(r.sem().SubshellHidesInheritedIgnoredTraps,
					"the listing hiding an ignored signal a subshell inherited")
				if r.unspecified {
					return r.status
				}
				askedHide = true
			}
			shown, refused := r.inheritedIgnoreShown(name, hideInherited)
			if refused {
				return r.status
			}
			if !shown {
				continue
			}
		}
		r.printTrapEntry(name, r.listedTrapTable()[name])
	}
	return r.printPseudoTraps()
}

// inheritedIgnoreShown says whether the listing shows the ignore of name a
// subshell inherited, and whether asking refused.
func (r *Runner) inheritedIgnoreShown(name string, hideInherited bool) (shown, refused bool) {
	if hideInherited {
		return false, false
	}
	shown = r.listsTheInheritedIgnore(name)
	if r.unspecified {
		return false, true
	}
	return shown, false
}

// printPseudoTraps lists the pseudo-conditions.
//
// The pseudo-conditions come after the signals, which is where all
// three shells that have any put them. An inherited one is listed
// only where it still fires, which is what the subshell axes for
// each already answer.
func (r *Runner) printPseudoTraps() int {
	for _, name := range []string{"DEBUG", "ERR", "RETURN"} {
		action := *r.pseudoTrapSlot(name)
		if action == nil {
			continue
		}
		if r.pseudoTrapInherited(name) {
			listed, refusedPseudo := r.inheritedPseudoListed(name)
			if refusedPseudo {
				return r.status
			}
			if !listed {
				continue
			}
		}
		r.printTrapEntry(name, *action)
	}
	return 0
}

// printNamedTrap lists the trap on the condition c, and answers the status
// and whether the listing stops there.
func (r *Runner) printNamedTrap(c string, kept []savedTrap, bare bool) (int, bool) {
	// Only a refusal this lookup raised stops the listing: the bare
	// question just above may have gone unanswered too, and that did
	// not stop the printing before pseudo-conditions could refuse.
	asked := r.unspecified
	action, name, _, ok := r.trapFor(c)
	if r.unspecified && !asked {
		return r.status, true
	}
	if !ok {
		msg := Wording(r.diag().TrapBadSignal, "trap: %[1]s: bad trap", c)
		if r.diag().TrapBadSignalUnprefixed {
			r.errf("%s\n", msg)
		} else {
			r.diagf("%s\n", msg)
		}
		return 1, true
	}
	if kept != nil {
		// The kept listing is what a named condition reports too:
		// measured, `(trap -p USR1)` in the shell that keeps the
		// listing prints the parent's trap the plain `(trap)` shows.
		var refusedExit bool
		action, refusedExit = r.keptTrapAction(kept, name)
		if refusedExit {
			return r.status, true
		}
	}
	if action == nil {
		return 0, false
	}
	if bare {
		r.printf("%s\n", r.bareTrapAction(name, *action))
		return 0, false
	}
	r.printTrapEntry(name, *action)
	return 0, false
}

// bareTrapAction is the action a bare listing writes for the condition name:
// as it was set, or for a pseudo-condition in the dialect that quotes one,
// as the full listing writes it. See
// Semantics.TrapBareListingQuotesAPseudoCondition.
func (r *Runner) bareTrapAction(name, action string) string {
	if r.pseudoTrapSlot(name) == nil ||
		!r.ask(r.sem().TrapBareListingQuotesAPseudoCondition, "a bare `trap` listing quoting "+name+"'s action") {
		return action
	}
	return r.quotedTrapAction(action)
}

// printTrapEntry writes one row of a listing.
//
// Ordinarily that is the `trap -- action CONDITION` line every shell in the
// panel prints. Where the handler is a *function* — the dialect that reads a
// `TRAP…` name as a trap, see trapfunction.go — it is the function itself,
// printed the way a function listing prints it, because there is no action
// text: the function is the whole of the handler and the shell says so.
func (r *Runner) printTrapEntry(cond, action string) {
	if listing := r.trapFunctionListing(cond); listing != "" {
		r.printf("%s", listing)
		return
	}
	r.printf("trap -- %s %s\n", r.quotedTrapAction(action), r.printedSignalName(cond))
}

// trapFor is what a condition is currently trapped to, and whether the
// condition is one this shell knows at all.
//
// A caller must check r.unspecified afterwards: whether a dialect has a
// pseudo-condition is an axis, and "no dialect was chosen" is neither of
// this function's two answers.
func (r *Runner) trapFor(cond string) (*string, string, syscall.Signal, bool) {
	if strings.EqualFold(cond, "EXIT") || cond == "0" {
		return r.exitTrap, "EXIT", 0, true
	}
	asked := r.unspecified
	if name, ok := r.pseudoCondition(cond); ok {
		return *r.pseudoTrapSlot(name), name, 0, true
	}
	if r.unspecified && !asked {
		return nil, "", 0, false
	}
	name, sig, kind := r.canonicalSignal(cond)
	if kind == signalUnknown {
		return nil, "", 0, false
	}
	if action, ok := r.listedTrapTable()[name]; ok {
		return &action, name, sig, true
	}
	return nil, name, sig, true
}

// trapSingleArgument is `trap condition` — one word, with nothing to run.
//
// Three of the four read the word as a condition to put back, which is what
// `trap - condition` spells the long way. ksh93 refuses the form outright and
// the refusal ends the script, so `trap EXIT` is a working reset in three
// dialects and a fatal error in the fourth.
func (r *Runner) trapSingleArgument(cond string) int {
	if !r.ask(r.sem().TrapOneArgumentIsACondition, "`trap condition` putting that condition back") {
		if r.unspecified {
			return r.status
		}
		r.diagf("%s\n", Wording(r.diag().TrapConditionRequired, "trap: condition(s) required"))
		r.fatalUsageQuiet()
		return r.status
	}
	if r.unspecified {
		return r.status
	}
	_, name, sig, ok := r.trapFor(cond)
	if r.unspecified {
		return r.status
	}
	if !ok {
		return r.trapUnknownSingleCondition(cond)
	}
	// A reset is a modification like any other, so a listing this subshell
	// inherited stops standing in for its own state.
	r.trapsModified()
	// A reset takes the function form of the handler with it, the same way
	// setting an action does — measured, `TRAPZERR(){ … }; trap - ZERR`
	// leaves no TRAPZERR function behind. See trapfunction.go.
	//
	// A reset is localized like a set: measured, `f() { trap - USR1 }` with
	// the scoping on puts the caller's handler back at the return — and
	// before the function goes, so that what is kept is the function too.
	r.localizeTrap(name, sig)
	r.releaseTrapFunction(name)
	if name == "EXIT" {
		r.exitTrap = nil
		return 0
	}
	if slot := r.pseudoTrapSlot(name); slot != nil {
		*slot = nil
		r.clearPseudoInherited(name)
		return 0
	}
	r.trapSignal(name, sig, nil)
	return 0
}

// trapUnknownSingleCondition is the one word that turned out not to name a
// condition, which the three dialects that read it as one answer three ways.
//
// bash prints its usage rather than naming the word, because with one word it
// cannot tell a misspelled condition from an action someone forgot to give a
// condition to. dash names the word the same way it does anywhere else. zsh
// says nothing at all — and does say something for `trap : foo`, so this is
// the single-word form's own answer and not zsh declining to check.
func (r *Runner) trapUnknownSingleCondition(cond string) int {
	if !r.ask(r.sem().TrapReportsAnUnknownSingleCondition, "`trap notacondition` being complained about") {
		if r.unspecified {
			return r.status
		}
		return 0
	}
	if r.unspecified {
		return r.status
	}
	if r.ask(r.sem().TrapSingleUnknownConditionIsUsage, "`trap notacondition` printing the usage rather than the word") {
		if r.unspecified {
			return r.status
		}
		d := r.diag()
		// The same usage line a bad option prints, from the same table.
		if usage := d.BuiltinUsage["trap"]; usage != "" {
			if d.BuiltinUsageUnprefixed {
				r.errf("%s\n", usage)
			} else {
				r.diagf("%s\n", usage)
			}
		}
		return orDefault(d.BuiltinBadOptionStatus, 2)
	}
	if r.unspecified {
		return r.status
	}
	msg := Wording(r.diag().TrapBadSignal, "trap: %[1]s: bad trap", cond)
	if r.diag().TrapBadSignalUnprefixed {
		r.errf("%s\n", msg)
	} else {
		r.diagf("%s\n", msg)
	}
	return 1
}

// trapActionRefused parses the action now, in the dialect that reads it when
// the trap is set rather than when it fires.
//
// Three of the four store the text and parse it at fire time, so `trap "if"
// EXIT` is accepted and complains at the end — and `trap "if" INT` is
// accepted and never complains at all, because the trap never fires. zsh
// parses it here, refuses the trap, and says so twice: the parse failure in
// the action's own lines, and then that the action could not be read, on the
// line the `trap` command is written on.
//
// Checked before the conditions, because that dialect says nothing about a
// bad condition when the action will not parse. `trap - INT` needs no guard
// of its own: `-` is an ordinary word and parses, so a reset is never
// refused — verified by mutation rather than assumed.
func (r *Runner) trapActionRefused(body string) (int, bool) {
	// Parsed before the question is asked, so the question is only ever
	// asked about an action that will not parse — which is the only case
	// the dialects answer differently. A trap whose action is fine is set
	// the same way everywhere and nobody is asked anything.
	// With the tables, so that the question asked is whether the action
	// *this shell* would run parses: an alias may hold a keyword, so
	// `alias iff="if true; then"` makes `trap "iff echo x; fi" EXIT` a trap
	// that parses, and a check made without them would refuse it.
	p := r.ParseWithAliases(body, r.dialect())
	p.Parse()
	err := p.Err()
	if err == nil {
		return 0, false
	}
	if !r.ask(r.sem().TrapActionIsParsedWhenSet, "a trap's action being read when the trap is set") {
		if r.unspecified {
			return r.status, true
		}
		return 0, false
	}
	if r.unspecified {
		return r.status, true
	}
	// The action's own lines, rendered the way a script's parse failure is:
	// it is the same failure, in text that arrived another way.
	r.parseErrf("%s", r.diag().ParseDiagnostic(r.name(), "", err, body))
	r.diagf("%s\n", Wording(r.diag().TrapCouldNotParse, "couldn't read the action"))
	return 1, true
}

// quotedTrapAction spells an action the way this dialect's `trap` lists it,
// which is not always the way its `alias` does: zsh writes a tab as `$'a\tb'`
// in an alias and as a plainly quoted `'a<tab>b'` in a trap.
func (r *Runner) quotedTrapAction(action string) string {
	if r.sem().TrapActionListedFromItsParse == Yes {
		action = r.trapActionReprinted(action)
	}
	return r.quoteListedValue(r.sem().TrapQuoting, "`trap`", action, ListedValueAlone)
}

// trapActionReprinted is a trap's action written back from its parse, in the
// arrangement the shell writes a function body in, one level out.
//
// Measured 2026-10-02 on zsh 5.9.2 under `-fc`, each set and then listed:
//
//	print E; trap                  $'print E\ntrap'
//	if true; then print a; fi      $'if true\nthen\n\tprint a\nfi'
//	x=1   y=2                      'x=1 y=2 '
//	f() { print a }                $'f () {\n\tprint a\n}'
//	  print a  # c                 'print a'
//
// which is the function listing's own layout, the trailing blank of an
// assignment-only command included. An action that will not parse is listed
// as it was written (#5409).
func (r *Runner) trapActionReprinted(action string) string {
	if strings.TrimSpace(action) == "" {
		return action
	}
	f, err := syntax.Parse(action, r.dialect())
	if err != nil || len(f.Stmts) == 0 {
		return action
	}
	body := syntax.PrintWith(&syntax.Group{List: f.Stmts}, r.functionLayout)
	body = strings.TrimSuffix(strings.TrimPrefix(body, "{\n"), "\n}")
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimPrefix(line, "\t")
	}
	return strings.Join(lines, "\n")
}

// printedSignalName is how this dialect spells a signal when printing what
// is trapped: bash writes SIGINT where the other three write INT. EXIT is
// not a signal and never takes the prefix in any of them — and neither do
// the pseudo-conditions, in the one dialect that prefixes at all.
func (r *Runner) printedSignalName(name string) string {
	if name == "ERR" && r.errTrapSpelling != "" {
		// The one condition with two names, listed back under the one the
		// script used: measured, `trap 'echo E' ZERR; trap` writes ZERR and
		// the same command spelled ERR writes ERR.
		return r.errTrapSpelling
	}
	if name == "EXIT" || r.pseudoTrapSlot(name) != nil {
		return name
	}
	if n, err := strconv.Atoi(name); err == nil && signalInPlatformRange(n) {
		// A condition the shell has no name for is listed as the number it
		// is, with no `SIG` in front of it — a prefix is part of a *name*,
		// and `SIG40` is a word no shell reads back.
		//
		// This is byte-identical to one column and short of three. Measured
		// 2026-09-19 in Debian bookworm and in the digest-pinned alpine
		// image, `trap 'echo R' 40; trap`: BusyBox ash 1.37.0 writes `trap --
		// 'echo R' 40`, and bash 5.2.15, dash 0.5.12 and ksh93u+ all write
		// the C library's own name for it — `SIGRTMIN+6` in bash, `RTMIN+6`
		// in the other two — where 6 is 40 minus that library's SIGRTMIN.
		// That constant is 34 under glibc and 35 under musl, `syscall` does
		// not export it, and this binary is linked against neither, so the
		// spelling is out of reach here for the same reason
		// platformsignals_linux.go already records it as. The number is what
		// the shell can say truthfully, and it reads back into this same
		// shell as the condition it names (#3798).
		return strconv.Itoa(n)
	}
	// And the word this shell uses when it is the one naming a signal, which
	// in one column is an older spelling than the table's own: measured
	// 2026-09-17, ksh93u+ answers both `trap 'x' IOT; trap` and `trap 'x'
	// ABRT; trap` with IOT, exactly as its `kill -l` does.
	return r.diag().TrapPrintsSignalPrefix + r.signalListingName(name)
}

// listSignals is `trap -l`, and it is `kill -l`'s listing.
//
// Measured 2026-09-17 from a script file: bash 5.3.20 answers `trap -l` with
// the same numbered table its `kill -l` writes, byte for byte, and bash 3.2
// writes that table in its own width. This wrote one bare name per line while
// `kill` in the same shell wrote the table, so one shell had two answers for
// one question (#3474). It is one table and one renderer now — see
// Runner.listSignalTable, which the dialect's KillListing shapes.
//
// Only one dialect reaches it. zsh writes nothing for `trap -l` and ksh93 and
// dash have no such letter, each of which its own TrapOptions already says.
func (r *Runner) listSignals() int {
	return r.listSignalTable()
}

// listedTrapOrder is the conditions a bare listing prints, in the order this
// dialect prints them.
//
// **By signal number, not by name.** Six of the seven columns list EXIT and
// then the signals in ascending numeric order — bash 5.3, bash-as-`sh`, bash
// 3.2, zsh 5.9.2, dash and BusyBox ash — and the numbering is the host's own,
// which is what makes the order observable rather than arbitrary: ash on
// Linux prints USR1 and USR2 before TERM because they are 10 and 12 there,
// and every column on this machine prints them after it because they are 30
// and 31 here. ksh93 alone lists the same set in descending order, EXIT last.
//
// This listed by *name*, alphabetically, which is an order no shell produces:
// ABRT came before HUP and EXIT was printed outside the ordering altogether.
// A listing is the thing a script parses to save and restore traps, so the
// order is part of the output rather than a presentation detail.
//
// EXIT is in the sequence rather than ahead of it because it is signal 0 to
// the sort — which is what puts it first in the six and last in ksh93 with no
// rule of its own.
func (r *Runner) listedTrapOrder() []string {
	table := r.listedTrapTable()
	names := make([]string, 0, len(table)+1)
	if r.listedExitTrap() != nil {
		names = append(names, "EXIT")
	}
	for name := range table {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := trapConditionNumber(names[i]), trapConditionNumber(names[j])
		if a == b {
			// Two names the table cannot number — nothing produces a pair
			// today, and ordering them by name keeps two runs on one
			// machine printing the same thing.
			return names[i] < names[j]
		}
		if r.sem().TrapListingOrder == TrapListingHighestFirst {
			return a > b
		}
		return a < b
	})
	return names
}

// trapConditionNumber is what the listing sorts on: the signal's number, and
// zero for EXIT, which is signal 0 everywhere the name is written.
//
// A name the signal table does not have sorts as -1 rather than as 0, so it
// cannot land on top of EXIT. Nothing reaches this today — the table holds
// only names the shell resolved when the trap was set — and an unnumbered
// name sorting *into* the sequence would be a listing that moved when the
// table grew.
func trapConditionNumber(name string) int {
	if name == "EXIT" {
		return 0
	}
	for _, k := range knownSignals {
		if k.Name == name {
			return int(k.Sig)
		}
	}
	if n, err := strconv.Atoi(name); err == nil && signalInPlatformRange(n) {
		// A condition whose whole spelling is its number, which is what a
		// signal this kernel delivers and the table cannot name is trapped
		// under. It sorts where the number puts it and not at -1: measured
		// 2026-09-19 in Debian bookworm with HUP, TERM and 40 all trapped,
		// bash 5.2.15, dash 0.5.12 and BusyBox ash 1.37.0 list it last and
		// ksh93u+ lists it first, which is each column's own order for 1, 15
		// and 40 rather than a place of its own.
		return n
	}
	return -1
}

// listedExitTrap is the EXIT trap a listing writes: the one set, or — while
// the trap is running, which empties the slot so the body cannot fire it
// again — the body being run, in the dialects that list it there. Measured
// 2026-10-02 over `trap 'echo E; trap' EXIT; echo b`: bash 5.3.20 and zsh
// 5.9.2 list the trap after `E`, and dash, ksh93u+ and BusyBox ash list
// nothing. See Semantics.ExitTrapListedWhileItRuns (#5357).
func (r *Runner) listedExitTrap() *string {
	if r.exitTrap != nil {
		return r.exitTrap
	}
	if r.runningExitTrap != nil && r.sem().ExitTrapListedWhileItRuns == Yes {
		return r.runningExitTrap
	}
	return nil
}
