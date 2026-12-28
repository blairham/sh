// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// prefixCommandKind is what an assignment prefix stands in front of.
//
// It exists because two shells in the panel answer a refused prefix by the
// *kind* of the command rather than by the prefix, and they draw the line in
// different places. Nothing else in the interpreter needs the distinction, so
// it is computed where the refusal is decided and nowhere else.
type prefixCommandKind int

const (
	// prefixBeforeExternal is a word this shell will start a process for,
	// including one it will not find: a name nothing answers for is an
	// external that fails to run, which is how the panel treats it.
	prefixBeforeExternal prefixCommandKind = iota
	// prefixBeforeRegularBuiltin is a builtin POSIX does not call special.
	prefixBeforeRegularBuiltin
	// prefixBeforeSpecialBuiltin is one POSIX does — the set that also keeps
	// the assignment where AssignmentPrefixPersistsOnSpecialBuiltin says so.
	prefixBeforeSpecialBuiltin
	// prefixBeforeFunction is a function defined in this shell.
	prefixBeforeFunction
)

// prefixCommand is how an assignment prefix's command reads, which is two
// facts rather than one: what the word *resolves to*, and whether it was
// written through `command`.
//
// Both are needed because the two shells that answer by kind read different
// ones. ksh93 reads what the word resolves to and `command` is transparent to
// it — measured 2026-09-11, `x=2 command true` says nothing at all and
// `x=2 command /bin/echo CE` refuses, never runs the echo and reports 1, which
// is exactly what the bare `true` and the bare `/bin/echo` do there. zsh reads
// the word that was written and `command` is not transparent: `x=2 true` ends
// the script and `x=2 command true` refuses, does not run it, reports 1 and
// carries on.
type prefixCommand struct {
	// kind is what the command word resolves to, looking through `command`.
	kind prefixCommandKind
	// throughCommand says `command` was the word written, whatever it named.
	throughCommand bool
	// word is the function or builtin the command word resolves to, looking
	// through `command` and a transparent modifier, and "" for an external.
	// One builtin moves its prefix's export attribute by name — see
	// PrefixExportAtABuiltinOffExceptAtExport — and a function's form decides it
	// for a function. See interp/prefixheldexport.go.
	word string
}

// prefixCommandOf reads the command a prefix stands in front of.
//
// The lookup order is the dispatch's own — a function shadows a builtin and a
// builtin shadows an external — so this cannot disagree with what will
// actually run.
func (r *Runner) prefixCommandOf(argv []string) prefixCommand {
	p := prefixCommand{}
	for len(argv) > 0 {
		if _, ok := r.funcs[argv[0]]; ok && !r.reservedWordOutranksAFunction(argv[0]) {
			p.kind, p.word = prefixBeforeFunction, argv[0]
			return p
		}
		if _, ok := r.lookupBuiltin(argv[0]); ok {
			if argv[0] == "command" && len(argv) > 1 {
				// Look through it for the resolved kind and remember that it
				// was written, which is the whole of the disagreement.
				p.throughCommand = true
				argv = commandOperandOf(argv[1:])
				continue
			}
			if m, mod := r.precommands[argv[0]]; mod && m == PrecommandTransparent && len(argv) > 1 {
				// A **transparent** modifier is looked through too, and
				// without the flag above: the prefix stands in front of
				// whatever the modifier names, and that command's own rule
				// decides. `command` is the one word that stops this, which
				// is what CommandKeepsASpecialBuiltinsPrefix answers.
				//
				// Measured 2026-09-29 on zsh 5.9.2 with `posixbuiltins` on,
				// the value read back outside a subshell:
				//
				//	x=v builtin :        x=v    looked through to `:`
				//	x=v noglob :         x=v    the same, and already right
				//	x=v command :        x=43   `command` stops it
				//	x=v builtin true     x=43   looked through to `true`
				//
				// `noglob` was already right because the front end takes it
				// away before the scan sees it; `builtin` stays in the words
				// — it is a builtin as well as a modifier — so the builtin
				// lookup above shadowed the look-through and the prefix was
				// read as standing in front of `builtin` itself.
				//
				// **The kind test is narrower than anything a script can
				// see today, and deliberately so.** Widening it to "any
				// precommand" is an equivalent mutant: `command` is caught
				// by the branch above before this one is reached, `noglob`
				// and `-` are taken away before the scan runs, and `exec`
				// with a command behind it replaces the shell, so there is
				// nothing left to observe. Measured — `exec :`, `exec true`,
				// `- :`, `- true`, `command -- :` and `noglob exec :` are
				// unchanged either way. The test stays because it states
				// which kind this is for, and the next modifier registered
				// with a different kind should not inherit it silently.
				argv = argv[1:]
				continue
			}
			p.word = argv[0]
			if r.IsSpecialBuiltinHere(argv[0]) {
				p.kind = prefixBeforeSpecialBuiltin
				return p
			}
			p.kind = prefixBeforeRegularBuiltin
			return p
		}
		p.kind = prefixBeforeExternal
		return p
	}
	// `command` with nothing after it is the builtin itself.
	p.kind = prefixBeforeRegularBuiltin
	return p
}

// commandOperandOf drops `command`'s own option words so that what follows is
// the command it names. Nothing here validates them: a word that is no option
// of `command`'s is the command, and the builtin itself is what refuses one
// that is wrong.
func commandOperandOf(argv []string) []string {
	for len(argv) > 0 && len(argv[0]) > 1 && argv[0][0] == '-' {
		if argv[0] == "--" {
			return argv[1:]
		}
		argv = argv[1:]
	}
	return argv
}

// frozenPrefixNames is the names in an assignment prefix that are readonly,
// in the order they were written.
//
// One walk rather than two: the early check asks whether there is one at all
// and refusePrefixes names each of them, and a second copy of "which of these
// count" is how the two would come to disagree about a positional prefix.
//
// positionalAssignIndex and not prefixAssignsPositional, which *performs* the
// assignment: this is a question and not a step, and asking it through the
// acting spelling gave `1=X /bin/echo hi` the parameter the external route
// deliberately withholds.
func (r *Runner) frozenPrefixNames(assigns []*syntax.Assign) []string {
	var frozen []string
	for _, a := range assigns {
		if a.Operand {
			continue
		}
		if _, ok := positionalAssignIndex(a.Name); ok {
			continue
		}
		if r.prefixEntryIsFrozen(a) {
			frozen = append(frozen, a.Name)
		}
	}
	return frozen
}

// prefixEntryIsFrozen reports whether a prefix entry is one the name may not
// take: a readonly name, or an array value over a slot of a fixed kind that
// is not a container (interp/privatekindfixed.go).
//
// **The second is the first's refusal in every respect but the sentence.**
// Measured 2026-10-15 on zsh 5.9.2, `-f` from a script file and from `-c`
// under `env -i PATH=/usr/bin:/bin` — the one shell with both an array
// prefix and fixed slots — over HOME, IFS, SECONDS, a script's scalar tie
// half and a `private` scalar alike:
//
//	HOME=(x) true; echo rc=$?          the sentence, the shell ends at 1
//	f(){ echo in; }; HOME=(x) f        the same, `in` never written
//	HOME=(x) builtin echo ran          the same
//	HOME=(x) /bin/echo ran; echo rc=$? the sentence, `ran` never written,
//	                                   rc=1 and the script carries on
//	HOME=(x) command /bin/echo ran     the same
//	HOME=(x) nosuchcmd; echo rc=$?     the same — rc=1, not 127
//	HOME=(x) B=$(echo s >&2) /bin/echo `s` never written
//	B=$(echo s >&2) HOME=(x) /bin/echo `s`, then the sentence
//	HOME=($(echo s >&2)) /bin/echo     `s`, then the sentence
//	readonly r; r=2 HOME=(x) true      `read-only variable: r` alone
//	readonly r; HOME=(x) r=2 true      the array sentence alone
//
// which is a frozen name's cost by the command, its place in the walk, its
// own value expanded first, and one complaint where the command is given up
// — so the entry is counted here and every consumer of this walk reads it.
// The controls take the literal in both shells: `x=s; x=(a) true` (an
// ordinary name), `path=(a b) true` (a container), `foo=(x) /bin/echo` over a
// tie's array half, and `private -a v; v=(x) true` (#6485).
func (r *Runner) prefixEntryIsFrozen(a *syntax.Assign) bool {
	if r.attrHas(a.Name, attrReadonly) && (!r.prefixMakesAFreshCell || r.prefixToTheCallsOwnLocal(a.Name)) {
		// A keyword call's fresh cell is no way round the running body's
		// own frozen local, which the prefix is kept over. See
		// Runner.ownFrozenLocalRefusesTheBuiltinsPrefix (#8004).
		return true
	}
	return a.IsArray && a.Index == nil && len(a.Members) == 0 &&
		r.fixedSlotTakesNoArrayValue(a.Name)
}

// reportPrefixRefusal writes the sentence for one frozen prefix entry: the
// readonly one, or the store's array sentence for a fixed slot.
func (r *Runner) reportPrefixRefusal(name string) {
	if r.attrHas(name, attrReadonly) {
		r.reportReadonlyRefusal(name, assignedAnyhow, false)
		return
	}
	r.reportAnArrayValueToAFixedSlot(name)
}

// FrozenPrefixCheckOrder is when a frozen name in an assignment prefix is
// refused, against when the command's values are expanded and its
// redirections opened — see [Semantics.PrefixToAFrozenNameIsCheckedFirst].
type FrozenPrefixCheckOrder uint8

const (
	// FrozenPrefixCheckUnspecified is no answer, and is refused like any
	// other.
	FrozenPrefixCheckUnspecified FrozenPrefixCheckOrder = iota
	// FrozenPrefixCheckedWithTheCommand does whatever the command was going
	// to do first: a value that will not expand and a file that will not
	// open each report on their own and the frozen name is never mentioned.
	// zsh and dash.
	//
	// The zero value is the unspecified one rather than this, because a
	// dialect that has not been asked has not answered.
	FrozenPrefixCheckedWithTheCommand
	// FrozenPrefixCheckedFirst refuses the name ahead of everything the
	// command does, whatever the command is: bash and BusyBox ash.
	FrozenPrefixCheckedFirst
	// FrozenPrefixCheckedFirstWhereItPersists refuses it ahead of the
	// command only where the assignment is a real store — in front of a
	// function or a special builtin — and opens the redirections first for a
	// regular builtin and an external: ksh93.
	//
	// The same split [PrefixRedirectionOrder] draws, and the same reading of
	// it: what the word resolves to, looking through `command`. It is one
	// shell reading its own persistence rule twice rather than two rules
	// that happen to agree, which is why both read prefixCommandOf.
	FrozenPrefixCheckedFirstWhereItPersists
)

func (f FrozenPrefixCheckOrder) String() string {
	switch f {
	case FrozenPrefixCheckedWithTheCommand:
		return "the frozen name is checked with the command"
	case FrozenPrefixCheckedFirst:
		return "the frozen name is checked first"
	case FrozenPrefixCheckedFirstWhereItPersists:
		return "the frozen name is checked first where the prefix persists"
	}
	return "unspecified"
}

// refusePrefixesEarly is the readonly check on an assignment prefix, run
// before the command's values are expanded and before its redirections are
// opened. That order is Semantics.PrefixToAFrozenNameIsCheckedFirst.
//
// It returns whether the command is given up on, and it sets
// Runner.prefixCheckedFirst so the dispatch routes below skip the value of a
// frozen name and refusePrefixes does not report the same names twice.
//
// The axis is read only once a name in the prefix is actually frozen, which
// is where the other three prefix axes are asked and for the same reason: a
// command with a prefix is a minority of a script's lines, and one with a
// frozen name in it a minority of those.
func (r *Runner) refusePrefixesEarly(assigns []*syntax.Assign, argv []string) bool {
	if len(argv) == 0 || len(assigns) == 0 {
		// No prefix, so no name in it can be frozen, and the question below
		// about which cell a keyword call makes for it has nothing to ask
		// about. Asked first because it is every command without a prefix,
		// and the question walks the command word's lookups (#6423).
		return false
	}
	if r.prefixScopedToAKeywordCall(argv) {
		// The call makes a cell of its own for the prefix, which a readonly
		// name outside it does not freeze (#6969). See prefixEntryIsFrozen.
		saved := r.prefixMakesAFreshCell
		r.prefixMakesAFreshCell = true
		defer func() { r.prefixMakesAFreshCell = saved }()
	}
	if len(r.frozenPrefixNames(assigns)) == 0 {
		return false
	}
	switch r.sem().PrefixToAFrozenNameIsCheckedFirst {
	case FrozenPrefixCheckedWithTheCommand:
		return false
	case FrozenPrefixCheckedFirst:
	case FrozenPrefixCheckedFirstWhereItPersists:
		// Read before the refusal rather than inside it, because the
		// question here is the *order* and not whether the name is refused
		// at all: a regular builtin is both the kind this shell opens the
		// redirections for and the kind PrefixToARegularBuiltinIsRefused
		// says nothing about, and asking the order first keeps the two
		// answers from being told apart by which one happened to fire.
		if k := r.prefixCommandOf(argv).kind; k != prefixBeforeFunction &&
			k != prefixBeforeSpecialBuiltin {
			return false
		}
	default:
		r.diagf("%s\n", r.unanswered(
			"a frozen name in a prefix checked before the command's values and redirections",
		))
		r.status, r.unspecified = 2, true
		return false
	}
	r.prefixCheckedFirst = true
	// And the values of those names before the refusal, in the column that
	// checks the name ahead of the redirections and still evaluates what it
	// was being given: BusyBox ash is on both sides of that pair, and writing
	// the refusal here gave it bash's answer. The marker is taken in front of
	// the expansion for the reason every other one is. See
	// interp/frozenprefixvalue.go.
	//
	// **Each frozen entry is refused where the walk reaches it**, in the
	// shell that names them all and carries on: the values between two of
	// them expand between the two sentences. Measured 2026-10-15 from `-c`
	// and from a script file under `env -i PATH=/usr/bin:/bin`, `readonly
	// r=1 z=1` on the line before:
	//
	//	r=2 B=$(echo s >&2) z=3 /bin/echo ran
	//
	//	bash 5.3.20, bash 3.2   r's refusal, s, z's refusal, ran
	//
	// and the same before `true`, before a function and before `export`;
	// `A=$(echo a >&2)` written in front of `r` comes out first. This wrote
	// every refusal ahead of every value, because it named the frozen entries
	// in one pass once the walk had stopped at the first (#6546). A shell that
	// gives the command up at the first refusal names only that one, so its
	// walk still stops there.
	p := r.prefixCommandOf(argv)
	var refuseEach func(string)
	if r.prefixRefusalNamesEveryEntry(p) {
		refuseEach = r.reportPrefixRefusal
	}
	walk := r.beginPrefixWalk(assigns)
	traceEach := r.tracesItsPrefix(assigns, argv) && r.tracesEachPrefixEntryOnItsOwnLine() &&
		!r.tracePrefixFollowsTheCommand(assigns, argv)
	held := heldPrefix{route: r.heldExportRouteOf(argv)}
	defer held.release(r)
	if r.expandThePrefixUpToTheFrozenName(assigns, refuseEach, traceEach, &held, p) {
		// The expansion's sentence is the whole of what the script is told,
		// and the command is over: the refusal is never written.
		r.givesUpForAFailedPrefix(walk, p)
		return true
	}
	_, stop := r.refusePrefixesNow(assigns, p, refuseEach == nil)
	return stop
}

// prefixRefusalNamesEveryEntry reports whether a refusal in front of this
// command names every frozen entry in the prefix rather than the first: the
// refusal applies, and the command still runs after it. The count follows
// from the cost — see Runner.refusePrefixesNow — so this reads the same
// answers and asks nothing of its own.
func (r *Runner) prefixRefusalNamesEveryEntry(p prefixCommand) bool {
	if !r.prefixRefusalApplies(p) {
		return false
	}
	_, skip, _, unanswered := r.prefixRefusalCost(p)
	return !skip && unanswered == ""
}

// prefixRefusalApplies reports whether a prefix to a frozen name is refused at
// all in front of this command.
//
// It is No in one shell and one position: ksh93 says nothing whatever about
// `readonly x=1; x=2 true`, runs the builtin and reports 0, and the same for
// `x=2 echo E`, for an alias naming one, and for `command` naming one. Every
// other column complains about all four. Measured 2026-09-11.
//
// Asked only in front of a regular builtin, which is the only position it
// parts the panel at: an external command, a special builtin and a function
// are refused in all six columns.
func (r *Runner) prefixRefusalApplies(p prefixCommand) bool {
	if p.kind != prefixBeforeRegularBuiltin {
		return true
	}
	return r.ask(r.sem().PrefixToARegularBuiltinIsRefused,
		"an assignment prefix to a readonly name being refused in front of a regular builtin")
}

// prefixRefusalCost decides what a refusal costs this command, without
// reporting anything: the two answers, and the name of an axis that has none.
//
// Three outcomes and not two, which is the shape the panel has: bash reports
// and runs the command anyway at status 0, ksh93 and zsh report and leave the
// command unrun at status 1, and dash ends the script.
//
// A fourth exists and has no value here: bash invoked as `sh` reports, gives
// up the rest of the command *list* and reaches the next line. No preset
// answers for that column — the `sh` invocation changes the grammar and not
// the semantics vector, so it takes bash's answer — and the corpus records it
// rather than the code modeling it. What made this issue is that the fourth
// was *ours*, in bash and in ksh, for the two of the four cells a `;` can
// see (#1219).
//
// Decided before the names are reported rather than after, because how many of
// them are named follows from this: a shell that gives the command up stops at
// the first refusal and a shell that carries on names them all.
func (r *Runner) prefixRefusalCost(p prefixCommand) (fatal, skip, giveUpTheLine bool, unanswered string) {
	if sharpened, sharpFatal := r.posixModeSharpensThePrefixRefusal(p); sharpened {
		// The mode answers both halves at once and the fatality and cost
		// axes are not consulted: see
		// Semantics.PosixModeSharpensAPrefixRefusal for the rows.
		return sharpFatal, true, !sharpFatal, ""
	}
	fatal, answered := r.prefixFatalityForTheCommand(p)
	if !answered {
		return false, true, false, "what a refused assignment prefix costs"
	}
	if fatal {
		return true, true, false, ""
	}
	switch r.sem().PrefixRefusalCostsTheCommand {
	case Yes:
		return false, true, false, ""
	case No:
		return false, false, false, ""
	}
	return false, true, false, "a refused assignment prefix costing the command it stood in front of"
}

// posixModeSharpensThePrefixRefusal reports whether POSIX mode decides what a
// refused assignment prefix costs this command, and if it does, whether the
// refusal ends the shell rather than giving up the rest of the line.
//
// Shared by the two refusals the mode moves alike — a frozen name and a
// subscripted word the dialect will not take — so the two cannot come to be
// keyed on different things. The key is the special builtin that **runs**:
// `command :` gives up the line where `:` ends the shell. See
// Semantics.PosixModeSharpensAPrefixRefusal (#7343).
func (r *Runner) posixModeSharpensThePrefixRefusal(p prefixCommand) (sharpened, fatal bool) {
	if !r.posixMode || !r.ask(r.sem().PosixModeSharpensAPrefixRefusal,
		"POSIX mode sharpening what a refused assignment prefix costs") {
		return false, false
	}
	return true, p.kind == prefixBeforeSpecialBuiltin && !p.throughCommand
}

// stopForARefusedPrefix ends the shell over a refused prefix, or gives up the
// rest of the line, which are the two costs that leave the command unrun and
// stop the walk.
//
// The fatal half is the failed expansion's door, for its number: measured
// 2026-11-02 on bash 5.3.20, `set -o posix; readonly r=1; r=2 :` and `a[1]=x
// :` each end a command string at **127** and a script file at 1, and a
// function keeps the 127 where a subshell does not — exactly
// Diagnostics.ExpansionFailureStatusFromCommandString (#7343). That column is
// the only one with such a number and is fatal here only in POSIX mode, so a
// dialect that ends the shell on every refusal keeps its ordinary status.
//
// The other half goes through the door the core's own give-ups use: measured,
// `v=3 true; echo pre=$?` writes no `pre=` and the next line reports 1, a
// function body, an `if`, a `for` and a `||` unwind alike, and a command
// string ends the shell at 1 instead.
func (r *Runner) stopForARefusedPrefix(fatal bool) {
	if fatal {
		r.fatalExpansionQuiet()
		return
	}
	r.GiveUpTheCommandAt(1)
}

// prefixRefusalEndsTheWalk reports whether a walk over a prefix in front of
// this command stops at the first refused entry: the entries behind it are
// never expanded, because the command they were for is given up there.
//
// It is the cost read as a question about the walk, and nothing else: a shell
// that skips the command (or ends) at the refusal stops expanding at it, and
// a shell that carries on goes on expanding. Measured 2026-10-15 from `-c`
// under `env -i PATH=/usr/bin:/bin`, `readonly r=1` on the line before:
//
//	r=2 B=$(echo s >&2) /bin/echo ran
//
//	dash 0.5.12   the refusal, the script ends; no `s`
//	ksh93u+       the refusal, rc=1; no `s`
//	zsh 5.9.2     the refusal, rc=1; no `s`
//	bash 5.3.20   the refusal, `s`, `ran`, rc=0
//
// The builtin and function routes already stopped there, through
// expandThePrefixUpToTheFrozenName; the external route expanded every value
// on its way to the child's environment and only then reached
// refusePrefixes, so the substitution behind the refused entry ran (#6511).
//
// Asked only once a frozen entry has been reached, so an ordinary prefix
// asks nothing. Never true where the early check has already reported: that
// check gives the command up itself, so a command it let through is one that
// carries on.
func (r *Runner) prefixRefusalEndsTheWalk(p prefixCommand) bool {
	if r.prefixCheckedFirst || !r.prefixRefusalApplies(p) {
		return false
	}
	_, skip, _, unanswered := r.prefixRefusalCost(p)
	return skip && unanswered == ""
}

// prefixFatalityForTheCommand reads Semantics.PrefixRefusalFatality against
// the command the prefix stood in front of: whether a prefix that **did not
// take** ends the shell, and whether the axis was answered at all.
//
// Split out of prefixRefusalCost because a prefix that would not *expand* asks
// this half and not the other one. The cost half — whether the command still
// runs — is only a question for a refusal: a value that could not be computed
// costs the command in every column, so nothing there is asked. See
// interp/prefixexpansionfailed.go, which holds that measurement.
//
// The POSIX-mode sharpening stays with prefixRefusalCost rather than moving in
// here, because it is the mode's answer to *both* halves at once and only one
// column has it. What that mode does to a failed expansion is the ordinary
// failed-expansion question — bash under `set -o posix` ends the shell for
// `echo $((1/0))` and `x=$((1/0))` exactly as it does for a prefix — so it
// belongs to FailedExpansionAbandonsTheLine's site and not to this one.
func (r *Runner) prefixFatalityForTheCommand(p prefixCommand) (fatal, answered bool) {
	switch r.sem().PrefixRefusalFatality {
	case PrefixRefusalNeverFatal:
		return false, true
	case PrefixRefusalAlwaysFatal:
		return true, true
	case PrefixRefusalFatalOnASpecialBuiltinOrFunction:
		return p.kind == prefixBeforeSpecialBuiltin || p.kind == prefixBeforeFunction, true
	case PrefixRefusalFatalOnACommandThisShellRuns:
		return !p.throughCommand && p.kind != prefixBeforeExternal, true
	}
	return false, false
}

// refusePrefixes reports a command's assignment prefixes to frozen names and
// says whether the command may still run.
//
// report is the caller's, because a value that failed to expand has already
// had a complaint of its own and which of the two a shell writes is a second
// split: bash names the frozen name and never evaluates the value, and dash,
// ksh93 and zsh name the expansion and never mention the name. The refusal
// itself stands either way — a value that would not expand is not a value the
// name may take.
//
// The form is assignedAnyhow and not a declaration's, which is what a prefix
// is: it is never `export x=2`, so the declaration wording and the builtin's
// name in the location are never this refusal's, whatever builtin happens to
// be running the command it is prefixed to.
func (r *Runner) refusePrefixes(assigns []*syntax.Assign, p prefixCommand, report bool) (refused, stop bool) {
	if r.prefixCheckedFirst {
		// Already reported, ahead of the values and the redirections, by the
		// dialect that checks the prefix before either. The caller still
		// needs "refused" so that the name keeps its value, and never
		// "stop": a command the early check gave up on never reached here.
		return true, false
	}
	return r.refusePrefixesNow(assigns, p, report)
}

// refusePrefixesNow is refusePrefixes without the already-reported guard, so
// that the early check can be the one report rather than a second one.
func (r *Runner) refusePrefixesNow(assigns []*syntax.Assign, p prefixCommand, report bool) (refused, stop bool) {
	frozen := r.frozenPrefixNames(assigns)
	if len(frozen) == 0 {
		// Nothing is frozen, so no axis is asked. The commands with a prefix
		// at all are a minority of a script's and the ones with a frozen name
		// in it are a minority of those, which is what keeps three axes off
		// the common path entirely.
		return false, false
	}
	ownLocal := r.ownFrozenLocalRefusesTheBuiltinsPrefix(frozen, p)
	if !ownLocal && !r.prefixRefusalApplies(p) {
		// Not a refusal in this position. The name still keeps its value —
		// the caller leaves it unassigned on the strength of the first result
		// — and the command runs with nothing said.
		return true, false
	}
	fatal, skip, giveUpTheLine, unanswered := r.prefixRefusalCost(p)
	if report && ownLocal {
		// Located as the builtin speaks. See
		// Runner.ownFrozenLocalRefusesTheBuiltinsPrefix.
		outer := r.prefixValueSpeaker
		r.prefixValueSpeaker = prefixValueSpeakerBuiltin
		defer func() { r.prefixValueSpeaker = outer }()
	}
	if report {
		// A shell that carries on names *every* frozen name in the prefix,
		// in written order; one that gives the command up stops at the first.
		// So the count is not an answer of its own — it follows from the cost
		// — and `readonly x=1 z=9; x=2 z=8 /bin/echo RAN` writes two
		// complaints in bash and one in ksh93, zsh and dash.
		named := frozen
		if skip {
			named = frozen[:1]
		}
		for _, name := range named {
			r.reportPrefixRefusal(name)
		}
	}
	switch {
	case unanswered != "":
		r.diagf("%s\n", r.unanswered(unanswered))
		r.status, r.unspecified = 2, true
	case fatal, giveUpTheLine:
		// The command is not run and neither is the rest of the command
		// list — or the shell — which is the whole of the difference from
		// the case below. See Runner.stopForARefusedPrefix.
		r.stopForARefusedPrefix(fatal)
	case skip:
		// The command is not run and the status is the refusal's own.
		// Measured: `readonly x=1; x=2 /bin/echo RAN; echo after` prints the
		// complaint, `after`, and never `RAN`, at status 1 — and a name
		// nothing can run reports 1 rather than the 127 it would have earned,
		// because the lookup never happens.
		r.status = 1
	}
	return true, skip
}

// prefixPersistsAtThisBuiltin reports whether a prefix in front of the
// builtin about to run is one the shell keeps.
//
// Two questions rather than one, and the second exists because `command` is a
// **precommand word**: the builtin whose name reaches `lookupBuiltin` is
// `command` itself, which is regular, while the thing the prefix is really in
// front of is whatever `command` names. prefixCommandOf has already looked
// through it — that is what `kind` holds — so the only thing left to decide is
// whether looking through is what this dialect does, and the panel splits on
// exactly that. See Semantics.CommandKeepsASpecialBuiltinsPrefix.
//
// Asked at the disagreement and nowhere else: a word that is itself a special
// builtin asks the first question alone, and a dialect that persists nothing
// never reaches the second.
func (r *Runner) prefixPersistsAtThisBuiltin(word string, kind prefixCommand) bool {
	throughCommand := false
	if !r.IsSpecialBuiltinHere(word) {
		// The word is a modifier, so what the prefix stands in front of is
		// whatever the modifiers resolved to. **Which modifier it was still
		// matters**, and only for `command`: measured 2026-09-29 on zsh
		// 5.9.2 under `posixbuiltins`, `x=v builtin :` and `x=v noglob :`
		// keep the value where `x=v command :` does not, and
		// CommandKeepsASpecialBuiltinsPrefix is that one word's answer.
		//
		// This used to read the written word alone, which disagreed with
		// prefixRosterName one line away: that one already looked through
		// the modifiers, so `builtin :` asked the roster about `:` and the
		// axis about `builtin`, and neither answered for the command that
		// was going to run.
		if kind.kind != prefixBeforeSpecialBuiltin {
			return false
		}
		throughCommand = kind.throughCommand
	}
	if !r.ask(r.sem().AssignmentPrefixPersistsOnSpecialBuiltin,
		"an assignment before a special builtin persisting") {
		return false
	}
	if !throughCommand {
		return true
	}
	return r.ask(r.sem().CommandKeepsASpecialBuiltinsPrefix,
		"`command` in front of a special builtin keeping its prefix")
}

// prefixScopedToAKeywordCall reports whether argv calls a `function`-form
// function in the dialect that scopes the prefix in front of one to the call.
// Such a prefix makes a fresh cell, exported and writable, over a readonly
// name too, and leaves the frozen name as it was. Measured 2026-10-27 and
// 2026-12-01 on ksh93u+ 2012-08-01, after `typeset -r v=x`:
//
//	function g { typeset -p v; echo $v; }; v=ab g   typeset -x v=ab, ab, then
//	                                                typeset -r v=x outside
//	function g { v=cd; echo $v; }; v=ab g; echo $v  cd, then x
//	function g { unset v; ... }; v=ab g             unset inside, x outside
//	g() { :; }; v=ab g                              v: is read only
//
// where this shell refused every one of them (#6969).
func (r *Runner) prefixScopedToAKeywordCall(argv []string) bool {
	if r.prefixCommandOf(argv).kind != prefixBeforeFunction {
		return false
	}
	fn := r.funcs[argv[0]]
	return fn != nil && fn.Keyword && r.sem().PrefixToAKeywordFunctionIsScopedToTheCall == Yes
}
