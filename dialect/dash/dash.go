// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package dash answers the substrate's questions the way dash does.
package dash

import (
	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// Dialect is what dash parses.
func Dialect() syntax.Dialect {
	// dash is the POSIX shell language and nothing more.
	d := syntax.POSIX()
	// An unterminated `${` in a here-document body is refused with the
	// line. See the flag.
	d.HeredocBodyBraceIsReadWithTheLine = true
	// A NUL byte in the program's text is not there. See the flag.
	d.SourceDropsNulBytes = true
	// A backquoted body ends at a word that ends a list. See the flag
	// (#6319).
	d.BackquoteBodyEndsAtAStopWord = true
	// dash expands aliases in a script, with no option to turn on, and by
	// every route: `-c`, a file and standard input all expand.
	// A here-document body line that joined *before* any text of it was
	// written still reaches the delimiter — `\` alone over `ABC` ends an
	// `ABC` document — and one that joined after text does not. bash and zsh
	// take both and ksh93 neither (#2430).
	d.HeredocDelimiterAcrossAContinuation = syntax.HeredocDelimiterAfterALeadingContinuation
	// See syntax.Dialect.HeredocStrippedLoneBackslashIsKept, measured 2026-10-03.
	d.HeredocStrippedLoneBackslashIsKept = true
	// And a line a leading continuation brought in loses its tabs too:
	// `\` ⏎ `→foo` writes `foo`. See
	// syntax.Dialect.HeredocLeadingContinuationStripsTheNextLine.
	d.HeredocLeadingContinuationStripsTheNextLine = true
	// `${!name}` is refused **past the parse** rather than ending it, which
	// is where this shell refuses every other expansion it cannot read.
	// Measured 2026-09-28 from a script file under `env -i`, with `set -n`
	// as the instrument that tells the two apart — a construct the *parser*
	// refuses is refused wherever it stands, one the expander refuses only
	// where the words are read:
	//
	//	                                  expanded        set -n
	//	"${!x}"                           bad subst, 2    silent, 0
	//	{ "${!x}"; }                      bad subst, 2    silent, 0
	//	if :; then "${!x}"; fi            bad subst, 2    silent, 0
	//	"${9nope}"              (control) bad subst, 2    silent, 0
	//	{ "${9nope}"; }         (control) bad subst, 2    silent, 0
	//	"${x                    (control) —               refused, 2
	//
	// The `${9nope}` rows are the control and they are the whole argument:
	// an expansion every column defers answers each position exactly as
	// `${!x}` does. The unterminated row is the other one, and it is what
	// says a silent cell is this shell declining to refuse rather than
	// `set -n` being unable to report a parse failure at all.
	// See syntax.Dialect.IndirectionRefusedAtExpansion (#4974).
	d.IndirectionRefusedAtExpansion = true
	// The unquoted part of a here-document's delimiter is plain text, so no
	// substitution is scanned there: a `$(` leaves the `(` where no word may
	// have one, and a backquote does not protect a blank. A quoted run in a
	// delimiter is unaffected. See syntax.HeredocDelimiterSubstitution for
	// the panel (#4691).
	d.HeredocDelimiterSubstitutions = syntax.HeredocDelimiterScansNoUnquotedSubstitution
	// **Both** spellings of a command substitution are parsed while the line
	// that holds them is read, so a body that will not parse refuses the
	// line before any of it runs. Measured 2026-09-19: `echo before; v=$(if)`
	// and the same with backquotes each write nothing at all, where bash 5.3
	// writes `before` for the second of them. See
	// syntax.Dialect.SubstitutionBodyRead (#2857).
	d.SubstitutionBodyRead = syntax.EverySubstitutionBodyReadWithItsLine
	// And a body it refuses settles the read, exactly as in bash: measured
	// 2026-09-22, `echo before; : $(case x in esac|in) foo;; esac)` answers
	// `"in" unexpected` and never writes `before`. See
	// syntax.Dialect.SubstitutionBodyRefusalEndsTheRead (#4134).
	d.SubstitutionBodyRefusalEndsTheRead = true
	d.AliasesExpandUnlessTold = true
	d.ExpandAliasesInProgramText = syntax.RouteOnEveryRoute
	// And it splices the body's text, so a newline in one is a line of the
	// program: everything after an expansion shifts down by one per newline.
	// Set here rather than inherited because this dialect starts from the
	// bare POSIX vector rather than from the core.
	d.AliasBodyCountsLines = true
	// A backslash an alias body ends with reaches the newline after the
	// alias word, where it is an ordinary line continuation and joins the
	// next line to the word. zsh and bash 3.2 are the columns that do not.
	// See syntax.Dialect.AliasBodyBackslashJoinsTheNextLine (#2710).
	d.AliasBodyBackslashJoinsTheNextLine = true
	// Not a construct it adds but how it reads one it already has: a name
	// followed by `(` is a function definition here, whether or not the `)`
	// comes next, which is what decides the token a malformed one is blamed
	// on.
	d.FuncDefAtParen = true
	d.ArithSubstClosesOnlyAtTwoParens = true
	d.ParenAfterAWordEndsTheCommand = true
	d.CaseRunsOutAtAPattern = true
	// And a quoted word, or one holding an expansion, is a definition there
	// too, whose name is refused once the parens close: `"f"() { :; }` is
	// `Bad function name`. See syntax.Dialect.WordAtParenIsARefusedName.
	d.WordAtParenIsARefusedName = true
	// And having committed, it checks: a name with punctuation is refused
	// once the parens close — `Bad function name`.
	d.FunctionNamePunctuation = false
	// The same refusal for a name that is perfectly well formed and is a
	// *special* builtin's. dash's special builtins are the fifteen POSIX
	// marks special plus `local`; `.` and `:` are two of them and are
	// already refused by the rule above, so the set holds the other
	// fourteen. `true`, `read`, `cd` and every other regular builtin are
	// ordinary names here. The refusal is
	// while *reading*, so `printf a; export() { :; }; printf b` prints
	// neither word and `if false; then export() { :; }; fi` is refused as
	// well. Measured 2026-09-15 on all three routes; see
	// syntax.Dialect.FunctionNamesRefused (#2932).
	d.FunctionNamesRefused = map[string]bool{
		"break": true, "continue": true, "eval": true, "exec": true,
		"exit": true, "export": true, "local": true, "readonly": true,
		"return": true, "set": true, "shift": true, "times": true,
		"trap": true, "unset": true,
	}
	// One operator may stand where a case pattern belongs, opening an arm
	// that matches nothing — measured by running it, not inferred from the
	// error it causes elsewhere.
	d.CasePatternAcceptsOperator = true
	// The loop-variable position is read as a name whatever stands there, so
	// `for` with nothing after it is `Bad for loop variable` here and an
	// unexpected token in the other three.
	d.ForNonWordIsANameError = true
	return d
}

// Semantics is what dash means where the shells conflict.
//
//nolint:funlen // data table: one entry per measured fact, so the length is the table's
func Semantics() interp.Semantics {
	s := interp.PosixSemantics()
	// A body that is nothing but `(( … ))` is a nested subshell running a
	// command, because this shell has no arithmetic command at all. Measured
	// 2026-09-18, `echo "[$( (( 1+1 )) )]"` is `1+1: not found` and `[]` at
	// 0 — the parentheses nest and the word inside them is a command name
	// (#3364).
	// A command word beginning with `%` is an ordinary command name here,
	// looked up and not found: measured 2026-09-29, `%prep` is `%prep: not
	// found` at 127, where bash and zsh run `fg` on it. See
	// interp.Semantics.JobSpecCommandWord.
	s.JobSpecCommandWord = interp.JobSpecCommandWordIsNotOne
	// unanswered ArithSubscriptDollarSingleIsDecoded: no `$'…'` in an arithmetic
	// subscript reaches a reading that takes its quotes off here. See the field.
	// `fg` and `bg` read their options before anything else: measured
	// 2026-10-04 on dash 0.5.12 with no job control, `bg -x` is `bg: Illegal
	// option -x`, `bg --version` is `bg: Illegal option --` and `bg --` is
	// `bg: No current job`. See interp.Semantics.JobResumeRefusesAnOptionFirst.
	s.JobResumeRefusesAnOptionFirst = interp.Yes
	// A valueless `local` of a name its own scope already holds lists
	// nothing and keeps the value: measured 2026-10-04 on dash 0.5.12,
	// `export FOO=bar; f() { local FOO=x; local FOO; echo "[$FOO]"; }; f`
	// prints `[x]` and nothing on standard error. zsh is the column that
	// lists. See interp.Semantics.ValuelessDeclarationOfAHeldNameListsIt.
	s.ValuelessDeclarationOfAHeldNameListsIt = interp.No

	s.ArithmeticOnlyBodyIsAnArithmeticExpansion = interp.No
	// unanswered DebugActionArmingErrExitSkipsTheCommand: this shell has no
	// DEBUG trap to arm anything from. Measured 2026-09-30 —
	// `trap 'echo d' DEBUG` is `trap: DEBUG: bad trap` in dash 0.5.12, so
	// the action the axis is about cannot exist here.
	s.TraceFromBorrowedTextFollowsItsRedirection = interp.Yes
	// unanswered NoclobberProtectsAnFdVariable: the same reason as the axis
	// below it — there is no `{name}` redirection here for `set -C` to
	// protect the name of.
	// unanswered FdVariableBadName: there is no `{name}` redirection here,
	// so no word for it to refuse.
	// unanswered FdVariableReachesTheProgramsEnvironment: there is no
	// `{name}` redirection here for a program's environment to hold.
	// unanswered FdVariableOnASubshellIsTheSubshells: there is no `{name}`
	// redirection here for a subshell to carry, the same reason as the two
	// axes beside it.
	// unanswered ReadonlyFdVariableRefusesAClose: there is no `{name}`
	// unanswered FdVariableStoredAfterThePrefix: there is no `{name}`
	// redirection here for a prefix to meet.
	// unanswered FdVariableMakesABareListASubshell: there is no `{name}`
	// redirection here for a command of redirections alone to carry.
	// unanswered FdVariableReadonlyRefusedFirst: there is no `{name}`
	// redirection here for a frozen name to be aimed by, the same reason as
	// the axis below it.
	// redirection here at all, so there is no close through a name for a
	// frozen name to refuse. Measured 2026-09-29, a script file: `exec
	// {m}>f` is `exec: {m}: not found` at 127, which is `{m}` taken as the
	// command word.
	// unanswered IndirectionIsTheSubscriptFlag: there is no `${!name}` here for
	// the sigil to mean anything by. Measured 2026-09-28 on `/bin/dash`,
	// `x=y; y=V; printf "[%s]" "${!x}"` is `Bad substitution` at 2, so the
	// expansion never reaches a reading — the axis is the third answer to a
	// question this shell does not put (#4957).
	// unanswered KindLetterReplacesTheKind: there is no declaration utility
	// here to write a kind letter on, so there is no second one for the
	// question to be about. Measured 2026-09-27, `typeset -i q` is `typeset:
	// not found` at 127 and `declare` with it —
	// TestDashHasNeitherDeclarationName pins both (#4881).
	// unanswered ExportContainerLetterNeedsAValue: `export` takes no container
	// letter here, which Semantics.ExportOptions is the statement of — it is
	// empty in this dialect, so `export -A` is a bad option and the question has
	// no line to be about. Measured 2026-09-23.
	// unanswered RestrictedModeIsLeftByTheLetter: there is no `set -r` here to
	// leave a mode with — the letter is `set: Illegal option -r` at 2, measured,
	// and TestSetRefusesTheRestrictedLetter pins it.
	// unanswered RestrictedFreezeIsAReadonly: no restricted mode, so no name is
	// ever mode-frozen. The same refusal keeps it out.
	// unanswered RestrictedBuiltinRefusalIsFatal: no restricted mode, so none of
	// the three refusals exists here (#4205).
	// unanswered RestrictedFreezeRefusesAValuelessDeclaration: no restricted
	// mode, so no name is ever mode-frozen.
	// unanswered RestrictedRedirectTakesAProcessSubstitution: no restricted
	// mode, and no process substitution either.
	// unanswered RestrictedRefusalEndsWithTheBuiltinsStatus: no restricted
	// mode, so no refusal ends anything.
	// unanswered RestrictedFreezeRefusesALetterThatChangesTheName: no
	// restricted mode, so no name is ever mode-frozen.
	// unanswered RestrictedDotRefusesAPath, RestrictedCommandOptionRefusalIsFatal:
	// no restricted mode, so neither refusal exists here.
	// unanswered MixedTableLiteral, EmptyKeyInATableLiteral: this shell has no
	// tables, so there is no keyed literal of its to mix shapes in or to write
	// an empty key into. Measured 2026-09-23, `typeset -A m` is `typeset: not
	// found` here — the declaration builtin is absent too.
	// unanswered BuiltinReadsOptions: there is no `builtin` here to read one —
	// `builtin -q` is `builtin: not found` at 127 (#3217).
	//
	// unanswered WritingSubstitutionIsWaitedForAtTheCommand: this shell has
	// no process substitution, so there is no `>(cmd)` body for a command to
	// wait for or not. `echo >(:)` is the two characters as written (#2197).
	//
	// unanswered RedirectTargetSubstitutionBodyIsTraced: no substitution, so
	// no body to trace (#6799).
	//
	// unanswered SubstitutionTargetWithMoreIsRefused: the same absence — no
	// substitution, so no redirection target can begin with one (#6766).
	//
	// unanswered SubstitutionPathPrefersProcSelfFd: the same absence seen
	// from the other end — with no substitution there is no path for a
	// directory to be chosen for. `echo <(true)` is `Syntax error: "("
	// unexpected` at 2 (#3986).
	// `export a+=2` is `a+: bad variable name` here, so the append operator
	// is not an operand this shell's declarations take.
	s.DeclarationTakesAnAppendOperand = interp.No
	// `export 'a[1]+=q'` is `a[1]+: bad variable name` here as well — the
	// brackets change nothing, since this shell has no arrays to subscript.
	s.DeclarationTakesASubscriptedAppendOperand = interp.No
	// And the same operator on an array-literal operand, which this grammar
	// has no way to write — `typeset u+=(3 4)` is a syntax error here — so
	// the value is the scalar one above and is never reached.
	s.DeclarationTakesAnAppendingArrayOperand = interp.No
	// A prefix to a function is the call's environment and nothing after it,
	// which is the answer six of the seven columns give and the one POSIX
	// leaves open. Measured 2026-09-12: `f(){ env | grep "^v="; }; v=1; v=9
	// f; echo "[$v]"` prints `v=9` from the child and `[1]` after. Worth
	// saying out loud in the shell that targets the standard's text —
	// 2.9.1 makes both of these unspecified, so this is a measurement of
	// this shell rather than compliance with anything (#2407).
	// And `command` in front of a special builtin takes its persistence away
	// here, where the other shell that persists a prefix looks through the
	// word. Measured 2026-09-18 from a script file under `env -i
	// PATH=/usr/bin:/bin LC_ALL=C`: `s=base; s=C command :` leaves `base`
	// and the bare `s=P :` leaves `P`, which is the control that says the
	// difference is `command`'s (#3448).
	s.CommandKeepsASpecialBuiltinsPrefix = interp.No
	s.AssignmentPrefixPersistsAfterAFunction = interp.No
	// `f() { local y=1; y=2 true; echo $y; }; f` prints 1 in 0.5.12 (#7997).
	s.PrefixToTheCallsOwnLocalPersists = interp.No
	s.PrefixToAFunctionIsExported = interp.Yes
	// A prefix in front of `local`, which persists because `local` is special
	// here, is an ordinary assignment and not a local of the function:
	// measured 2026-10-29, `g() { echo "g v=$v"; }; f() { v=new local y=1;
	// echo "in v=$v"; g; }; v=old; f; echo "out v=$v"` is `new` all three
	// times (#7002).
	s.PrefixToALocalDeclarationIsALocal = interp.No
	// unanswered AssignmentPrefixMakesAFreshCell: the question is what a
	// prefix does to the *kind* and the *letters* of the name it displaces,
	// and this shell has neither — no arrays, no `typeset`, and so no binding
	// a prefix could overlay that a fresh cell would not match exactly. The
	// axis is asked only where a name carries one of them, so nothing here
	// reaches it (#4087).
	// Not at a builtin, though: `v=1; v=9 eval 'env | grep "^v="'` shows the
	// child nothing, and the attribute this shell already had is left where it
	// was. Measured 2026-09-16 (#3437).
	// unanswered IntegerBaseMarkIsCSpelled: there is no integer attribute
	// here and no arithmetic output specifier either, so no value is ever
	// written with a base in front of it and there is no mark to spell one
	// way or the other. The sibling IntegerBase axes are unanswered for the
	// same absence (#4502).
	// unanswered PrefixInAWholeTableListing: there is no `typeset` here and
	// `export -p` is this shell's only whole-table declaration listing, which
	// a prefix cannot be written in front of usefully — measured 2026-09-18,
	// `export k=1; k=9 export -p` writes `export k='9'`, but `export` is a
	// special builtin here so the prefix has *persisted* by then and there is
	// no second table to tell apart from the first. The axis needs a shell
	// whose prefix is taken back, and this is not one (#3446).
	// The redirections are opened first: measured 2026-09-18, `w=$(echo S
	// >&2) f > /nope/x` writes the file complaint alone, at 2 (#3449).
	s.PrefixExpandedBeforeTheRedirections = interp.PrefixExpandedBeforeRedirectionsNever
	// And so nothing of it is stored when one fails, though `:` keeps its
	// prefix: measured 2026-11-02, `x=0; x=5 : >/nope/x` leaves 0 for an
	// EXIT trap (#6986).
	s.PersistingPrefixStoredBeforeTheRedirections = interp.No
	// No `typeset` here (`dash -c 'typeset x=1'` is `typeset: not found`),
	// and `export` behind a failed redirection stores nothing: measured
	// 2026-12-28, `x=0; command export x=1 >/nope/x; echo $x` is 0 (#8053,
	// #8064).
	s.DeclarationStoredBeforeTheRedirections = interp.No
	// And `export`'s operand expands before its redirections open: measured
	// 2026-12-28 on dash 0.5.12, `export c=$(echo A >&2) 2>/dev/null` writes
	// `A` and `export e=$((1/0)) 2>/dev/null` the complaint (#8089).
	s.RedirectionsOpenAtADeclarationsFirstAssignment = interp.No
	// And `export`'s words in the order they are written: measured
	// 2026-12-28 on dash 0.5.12, `export c=$(echo A >&2) $(echo W >&2)w`
	// writes A then W, and `readonly` the same (#8100).
	s.DeclarationPlainWordsExpandFirst = interp.No
	// A prefix's trace follows the command's redirections: measured
	// 2026-12-28 on dash 0.5.12, `set -x; v=$(echo t >&2) true 2>err`
	// writes `+ echo t` to err (#8099).
	s.PrefixTraceStaysAheadOfTheRedirections = interp.No
	// Whether a command's trace line waits for its redirections. See
	// interp.Semantics.TraceLineFollowsTheRedirections (#5547).
	s.TraceLineFollowsTheRedirections = interp.Yes
	// See interp.Semantics.TraceRedirectionsOnALineOfTheirOwn (#5558).
	s.TraceRedirectionsOnALineOfTheirOwn = interp.No
	// dash writes a list's one line after every store (#5509, #5546).
	// See interp.Semantics.TraceLineFollowsTheStore.
	s.TraceLineFollowsTheStore = interp.Yes
	// And a declaration utility's operand is reached before that prefix:
	// measured 2026-09-19, `PRE=$(echo PRE >&2) export s=$(echo OP >&2)`
	// writes `OP` and then `PRE` (#3814).
	s.PrefixExpandedBeforeADeclarationsOperand = interp.No
	// And a failure that ends the shell leaves the entries already assigned,
	// in front of a program too: measured 2026-10-30, `trap 'echo $v' EXIT;
	// v=old; v=new w=${q?boom} /usr/bin/true` writes `new` (#7004).
	s.PrefixEntriesStayWhenAFailureEndsTheShell = interp.Yes
	// But an interactive shell that carries on past the failure puts them
	// back: measured 2026-11-02 under `-i` with the script on standard input,
	// `v=old`, then `v=new w=${q?boom} f`, then `echo "v=$v"` writes `v=old`.
	// The last line has to arrive after the failure, because an interactive
	// dash drops what it had already read when it carries on (#7098).
	s.PrefixEntriesStayWhenAnInteractiveShellCarriesOn = interp.No
	s.PrefixExportAtABuiltin = interp.PrefixExportAtABuiltinUnchanged
	// This shell has no declaration word but `readonly` and `export`, both
	// special builtins whose prefix persists here by the axis above — so the
	// value a promoting shell keeps is one this shell keeps for another
	// reason, and there is nothing left for this axis to move (#3437).
	s.DeclarationPromotesThePrefixEntry = interp.No
	// unanswered PrefixToARegularBuiltinFollowsAReference: there are no name
	// references here; `typeset` is `not found` in dash 0.5.12 (#7650).
	// unanswered SubscriptedAssignmentPrefix, SubscriptedPrefixIsTakenBack,
	// SubscriptedPrefixToABuiltinIsAFreshArray: a subscripted word is no
	// assignment in this grammar, so `a[1]=v f` is the *command* `a[1]=v`
	// and the complaint is `a[1]=v: not found`. The word never becomes an
	// assignment prefix and no axis of the three is reached. Measured
	// 2026-09-16 on dash 0.5.12 (#3433).
	// unanswered SubscriptedPrefixHandsAProgramItsArray: the same wall, and
	// no arrays to hand a program (#7669).
	// unanswered AppendPrefixReachesExecsReplacement: `b+=Q` is a command
	// name here, `b+=Q: not found` (#7682).
	// An unquoted list is its elements taken one at a time, never their
	// join — the reading POSIX describes, and the one an empty element
	// disappears under: `IFS=:; set -- x "" y` is two fields here and three
	// in bash.
	s.UnquotedListJoinsOnIFS = interp.No
	// And the boundary between two of those elements is itself a delimiter
	// of the splitting rule, counting as IFS whitespace — this shell and
	// BusyBox ash against the other four. Measured 2026-09-26 on dash
	// 0.5.12: `IFS=:; set -- b ':'; w x$@y` is `[xb] [y]` where bash, ksh93
	// and zsh write a field between the boundary and the separator, and
	// `IFS=:; set -- ':' ':'; w x$@y` is `[x] [] [y]` — the row that says
	// the boundary is whitespace rather than the element's separator being
	// swallowed (#4580).
	s.UnquotedListBoundaryIsIFSWhitespace = interp.Yes
	// `${1:=abc}` is `1: bad variable name` and ends the script at 2 — a
	// positional is no more assignable through an expansion here than `@`
	// is (#1541).
	s.AssignThroughExpansionMayNameAPositional = interp.No
	// The one shell in the panel that expands a here-document body in the
	// shell rather than in the process the redirection is for, so what the
	// body writes is still there afterwards: `unset u; cat <<END` with a
	// body of `${u:=zz}` leaves `u=zz` here and leaves it unset in bash,
	// ksh93 and zsh. Its own failure half still costs only the command —
	// `set -u` on an unset name in such a body reports 2 and the script
	// carries on — which is unanimous and so is not asked.
	s.HeredocExpandsInTheCommandsProcess = interp.No
	// A `( … )`'s body is the other way round, which is what makes that a
	// second axis: `n=0; ( cat ) <<END` with `$(( n+=5 ))` in it leaves `n`
	// at 0 here where `cat <<END` leaves 5. This column and BusyBox ash are
	// the pair that says one field cannot carry both rows — and the pair
	// again against the *target's* subshell axis, which this shell answers
	// No: `( : ) > "${u:=made}"` keeps the write here while the body's is
	// lost. Measured 2026-09-26 on 0.5.12 (#4700).
	s.HeredocBodyOnASubshellExpandsInTheSubshell = interp.Yes
	// And on a command this shell runs itself the body's failure is the
	// *redirection's*: `: <<END` with `$(( 1/0 ))` in it ends the shell where
	// `read x <<END`, a function and a group carry on at 2 and are caught by
	// `||`, which is `: < /nonexistent/f` against `read x < /nonexistent/f`
	// row for row. Not the ordinary failed-expansion reading, which is fatal
	// here whatever it is written on. Measured 2026-09-26 on 0.5.12 (#4684).
	s.HeredocBodyFailureIsTheRedirections = interp.Yes
	// And the same for a redirection's *target*, where this shell is alone
	// again and where the split costs more: `cat /dev/null > "${u:=made}"`
	// leaves `u` set here and unset in the other three, and `> "$NOPE"`
	// under `set -u` ends the script here where the other three lose only
	// the command. A second axis rather than the one above, because the two
	// positions do not share an answer — a body's failed expansion costs
	// this shell the command and not the script (#1228).
	s.RedirectTargetExpandsInTheCommandsProcess = interp.No
	// And a subshell's target is this shell's word too, by the same
	// measurement: `( : ) > "${u:=made}"` leaves `u` set, and `( echo RAN )
	// > $(( 1/0 ))` ends the script at 2 exactly as a group does (#4695).
	s.RedirectTargetOnASubshellExpandsInTheSubshell = interp.No
	// A *target* this shell expanded itself and could not is this shell's
	// own failed expansion and ends it at 2, on every command shape —
	// including the ones a failed *open* leaves alive, `read x <
	// /nonexistent/f` among them. The answer parts from
	// HeredocBodyFailureIsTheRedirections here, which is Yes: a failing
	// here-document **body** on the same `read` carries this shell on at 2.
	// Measured 2026-09-26 on dash 0.5.12 (#4689).
	s.RedirectTargetFailureIsTheRedirections = interp.No
	// POSIX makes an unquoted `$@` behave as `$*` where nothing is split,
	// and this shell complies: `IFS=-; set -- x y z; v=${@}` is `x-y-z`
	// here and in zsh, against `x y z` in bash and ksh93. It has no arrays,
	// so the positional spelling is the whole of the question here.
	s.UnsplitAtListJoinsOnIFS = interp.Yes
	// dash 0.5.12 prints `e1: a:b:c` for `${e1?$*}` under `IFS=:`, the
	// ordinary unsplit reading of a word wanted as a value.
	s.DiagnosticWordIsFields = interp.No
	s.CommandNotFoundStatusIsNotFound = interp.Yes
	// `command -v ./bb/tool` is `./bb/tool` here: the operand back, not the
	// absolute path POSIX asks for. Measured 2026-09-14 against 0.5.12, the
	// panel's closest reading of the standard declining to follow it.
	s.APathnameOperandIsReportedAbsolute = interp.No
	s.SetFTurnsOffGlobbing = interp.Yes
	// Neither editing mode is ever selected on its own here — measured
	// 2026-09-11, `set -o` reports both off in a script and under `-i`.
	s.InteractiveSelectsEmacs = interp.No
	// A line the prompt refused is not counted. See
	// Semantics.PromptRefusedLineIsNotCounted (#6319).
	s.PromptRefusedLineIsNotCounted = true
	// And an error there throws away the rest of the block the line was read
	// from. See Semantics.PromptErrorDiscardsTheRestOfTheReadBlock (#6322).
	s.PromptErrorDiscardsTheRestOfTheReadBlock = true
	// This shell has no braces to expand and no `-B` either, so the letter
	// is refused as the invalid option it is rather than asked about.
	s.SetBTurnsOffBraceExpansion = interp.No
	// Nor a class: `echo {abc}` is the word itself here and this shell has
	// no option that would read it as a set of characters, so the answer is
	// No rather than unmeasured.
	s.BraceBodyIsACharacterClass = interp.No
	s.ZeroSubscriptIsTheFirstElement = interp.No
	// dash 0.5.12 keeps the export letter of its own parameters (`PS1`, `IFS`, `LINENO`) through `unset`; see the axis.
	s.UnsetKeepsTheShellsOwnAttributes = interp.Yes
	// dash 0.5.12 keeps the edge an expansion leaves at the end of a substituted word; see the axis.
	s.SubstitutedWordKeepsAnExpansionsEdges = interp.Yes
	// dash 0.5.12 execs the last command of a `-c` string wherever it is, outside a loop; see interp.TailExec.
	s.TailExec = interp.TailExecWhereverLastOutsideALoop
	// unanswered BraceRangeStepPadsTheRange: the same, and for the same
	// reason as the line above — `echo {1..5..01}` is the word itself here,
	// so no step is ever read and none of its zeros can pad anything.
	// The panel's only shell with no multibyte decoder: `s=héllo; echo
	// ${#s}` is 6 here in every locale, where bash, ksh93 and zsh answer 6
	// under `LC_ALL=C` and 5 under a UTF-8 one. Measured 2026-09-05 across
	// LC_ALL, LC_CTYPE and LANG, and dash does not move for any of them.
	s.MultibyteEncodingIsHonored = interp.No
	// Having no decoder, it reads its input as bytes, and the second byte of
	// a multibyte character is whatever that byte means. Measured 2026-09-23
	// under `LC_ALL=zh_TW.Big5` with the Big5 spelling of U+03B1, whose
	// second byte is a backslash: `x=α` is a line continuation and `x=` is
	// then a command dash cannot find, `x="α"` is `Unterminated quoted
	// string`, and `read a b c` over `α b c` puts the lead byte, the space
	// the backslash rescued and `b` into `a`.
	s.MultibyteCharacterIsReadWhole = interp.No
	s.ReadTakesAMultibyteCharacterWhole = interp.No
	// The one shell that refuses the -h letter POSIX names.
	s.SetHasTheHLetter = interp.No
	// unanswered CommandTrackingStartsOn: there is no command tracking here
	// to have a default. dash has neither `hashall` nor `trackall` — `set -o
	// hashall` is `Illegal option -o hashall` at 2 — so the question cannot
	// be put to this shell. It keeps the standard's SetHLetterTracksCommands,
	// which is what Runner.commandTracking reads, so the axis is unreachable
	// here as well as unanswerable.

	// And no keyword option either. Measured 2026-09-16: `set -k` is
	// `set: Illegal option -k` at 2 and the file ends there, and `set -o
	// keyword` is refused the same way. The refusal is dash's answer rather
	// than a gap, which is what this states.
	s.KeywordAssignments = interp.No
	// A declaration utility is recognized by the name of the utility that
	// runs, however the word was written: `cmd=export; $cmd v=$b`, `\export
	// v=$b`, `'export' v=$b` and `e=; $e export v=$b` all keep `x y` whole,
	// where zsh, bash and ksh93 split at least one of them. The zero value,
	// stated here because it is measured and not inherited — 2026-09-16 on
	// dash 0.5.12, for export, readonly and local.
	s.DeclarationCommandWord = interp.DeclarationByUtilityName
	// And `command export v=$b` keeps it whole too, in every spelling of the
	// prefix and with `-p` as well. See #3341.
	s.CommandPrefixKeepsADeclaration = interp.Yes

	// unanswered KeywordPromotesADeclarationsOperand: there is no keyword
	// option here to reach a declaration with — `set -k` is `Illegal option
	// -k` and ends the file — so the question cannot be put to this shell.
	// Job control wants the tty: with none, `set -m` earns the remark
	// `can't access tty; job control turned off` — a remark, measured, not
	// a failure: the option stays off and `set` still reports 0.

	s.MonitorNeedsATerminal = interp.Yes
	// The monitor alone is what `fg` and `bg` need, which here means with a
	// terminal: the monitor is denied without one, so the gate answers no
	// through the line above. Measured 2026-09-15 on a pseudo-terminal —
	// `set -m; sleep 0 &; fg` prints `sleep 0` at 0 — and off one, where the
	// denial leaves `fg: job (null) not created under job control` at 2
	// (#2720).
	s.MonitorAloneResumesAJob = interp.Yes
	// It resumes on the monitor alone and still announces nothing on it: a
	// script with `set -m` on a pseudo-terminal prints no start notice here,
	// though it does report the job *ending*. Measured 2026-09-15 (#2838).
	s.MonitorAloneAnnouncesAJob = interp.No
	// Measured 2026-09-25 on a pseudo-terminal, `dash -m` over a script
	// holding `sleep 30 &`: nothing, and the job runs on. Worth stating
	// rather than derived, because this shell is *not* silent in the
	// neighboring case — a **stopped** job at the end of the same script is
	// `You have stopped jobs.` — and reading that as an answer here would
	// have this shell writing a sentence about a running job it says nothing
	// about. That one is StoppedJobsHoldTheExit's and is not moved here
	// (#4542).
	s.MonitorAloneAccountsForJobsAtExit = interp.No
	// How a PATH hit is written back, before the command runs and after:
	// measured 2026-10-05 with `command -v`, `PATH=/bin/` is `/bin//ls`, `PATH=./` is `.//zz`, an empty entry is the bare name (#6044). See
	// Semantics.PathHitSpelled.
	// And what the hit is started by: measured 2026-10-05, `PATH=.` starts `./z0` and an empty entry the bare name, both as written
	// (#6090). See Semantics.PathHitFromTheCurrentDirectoryRunsBare.
	// A remembered relative path written under `./` where the table answers,
	// and a table that holds only absolute entries: measured 2026-10-05
	// (#6069). See Semantics.HashedRelativePathReportedUnderDot and
	// Semantics.CommandTableHoldsOnlyAbsoluteEntries.
	// Whether `hash name` searches PATH again for a name already remembered
	// (#6110). See Semantics.HashNameSearchesAgain.
	// What waives a held exit for the exit after it (#6080). See
	// Semantics.HeldExitWaivedForTheNextCommandOnly.
	s.HeldExitWaivedForTheNextCommandOnly = interp.No
	s.HashNameSearchesAgain = interp.Yes
	s.HashedRelativePathReportedUnderDot = interp.No
	s.CommandTableHoldsOnlyAbsoluteEntries = interp.No
	s.PathHitFromTheCurrentDirectoryRunsBare = interp.No
	s.PathHitSpelled = interp.PathHitAsWritten
	// And with the monitor turned off at a prompt, a stopped job no longer
	// holds the exit: measured 2026-10-05 through a pseudo-terminal, `set
	// +m`, `sleep 5 & kill -STOP $!`, `exit` leaves saying nothing, where the
	// same lines with the monitor on are `You have stopped jobs.` (#6028).
	s.MonitorOffSilencesJobsAtExit = interp.Yes
	// dash leaves it off with no terminal too, remarking `can't access tty;
	// job control turned off` — the same sentence its `set -m` refusal uses,
	// from the same shell, about two different questions.
	s.InteractiveMonitorNeedsATerminal = interp.Yes
	// The same, and measured the same way: dash forks for `( )`, so the
	// subshell outlives the signal its `kill` sent the shell.
	s.SubshellRunsOnAfterSignalingTheShell = interp.Yes
	// And what that copy aims at the shell is answered as the body of a
	// command other than a brace group ends, inside that command's
	// redirections: `if true; then ( kill -USR1 $$ ); fi 2>f` and `eval '(
	// kill -USR1 $$ )' 2>f` write the handler into f, `{ ( kill -USR1 $$ );
	// } 2>f` past it. Measured 2026-12-26 (#7358).
	s.CopysSignalIsAnswered = interp.CopysSignalAsABodyEnds
	// And with the signal trapped: `trap 'echo T' USR1; (kill -USR1 $$; echo
	// in); echo "after $?"` writes `in`, `T` and `after 0`. Measured
	// 2026-11-01 (#7168).
	s.SubshellEndsWhenItSendsTheShellATrappedSignal = interp.No
	// Under the monitor a foreground pipeline is a group of its own: measured
	// 2026-11-01 on a pseudo-terminal, `set -m; trap 'echo T' USR1; : | (kill
	// -USR1 0; echo in)` writes the notice, no T and out=158 (#7318). See
	// interp.Semantics.MonitoredPipelineIsAGroupOfItsOwn.
	s.MonitoredPipelineIsAGroupOfItsOwn = interp.Yes
	// unanswered MonitoredProcessSubstitutionIsAGroupOfItsOwn: this shell
	// has no process substitution, so nothing is forked to ask about.
	// dash has somebody to tell on this route, and tells them exactly one
	// thing: measured on `-i script.sh` through a pseudo-terminal it writes
	// `[1] + Done sleep 0.3` and never the line that starts the job. The
	// start is AnnouncesBackgroundJob, which dash answers No, and the two
	// fields are separate because of exactly this shell.
	s.InteractiveScriptAnnouncesJobs = interp.Yes
	// And nothing whatever on the other one. Measured 2026-09-12 on `-i -c`
	// through a pseudo-terminal, with the job held open on a fifo the string
	// releases and then reaps: no start line and no `Done` row, where bash,
	// ksh93 and zsh all write at least the start. It is a real answer and not
	// an absent one — `$-` on that route is `mi`, so the shell is interactive
	// with the monitor running and still says nothing.
	s.InteractiveCommandStringAnnouncesJobs = interp.No
	// And where it does speak it speaks at once: the `Done` row on
	// `-i script.sh` is written between the commands, on a route that draws no
	// prompt at all.
	s.FinishedJobNoticeNeedsAPrompt = interp.No
	// Nor at the moment the job ends: measured 2026-09-25 on a
	// pseudo-terminal, `sleep 0.4 &` writes nothing at all here — not even
	// the job's start — and the `Done` row appears only after the next
	// command's output. `set -b` is not a letter this shell has.
	s.FinishedJobNoticeArrivesAtOnce = interp.No
	// And `$!` before any background command is unset here as it is in bash,
	// in its own words and with its own status: measured, `${!-unset}` takes
	// its default and `set -u; echo "[$!]"` writes `!: parameter not set` —
	// the name without its `$` — and stops at 2.
	s.LastBackgroundPid = interp.LastBackgroundPidUnset
	// A job started with `&` reads an empty standard input, not the shell's:
	// measured 2026-09-07, `dash -c '/bin/cat & wait; echo ---; /bin/cat' < f`
	// writes `---` and then the file's line. POSIX XCU 2.9.3.
	s.BackgroundJobInput = interp.BackgroundJobInputEmpty
	// And it reaches every inherited stream, not the shell's own alone: a
	// `{ read line; … } &` inside `for … done < names` gets the empty input
	// here where bash, ksh93 and zsh all read the file. Measured 2026-09-23
	// on 0.5.12 over the five shapes; see
	// interp.Semantics.BackgroundJobInputIsOnlyTheShellsOwn (#4153).
	s.BackgroundJobInputIsOnlyTheShellsOwn = interp.No
	s.ProcessSubstitutionIsTheLastBackgroundJob = interp.No
	// DefaultOptionLetters stays empty on purpose: measured, dash's `$-`
	// starts blank however it is invoked, save the `s` of the
	// standard-input route, which is unanimous and comes from Runner.Route.
	// Under `-c` it stays blank — neither letter, where bash and ksh93 show
	// `c` and ksh93 also shows `s`.
	//
	// InteractiveOptionLetters stays empty too, and here that is an answer
	// rather than a silence: measured 2026-09-05, `-i script.sh` reports `i`
	// and nothing else, so the interactive set is the same empty set. dash is
	// the one shell in the panel that adds nothing at a prompt, which is what
	// makes the other three's additions evidence rather than a coincidence.
	// The namespace's own way of saying `-i`, which this shell has and
	// prompts for: measured 2026-09-16 with a program on a pipe, `dash -o
	// interactive` writes `can't access tty; job control turned off` and then
	// a `$ ` prompt around the line, exactly as `dash -i` does. There is no
	// negative spelling — `-o nointeractive` is `Illegal option` here — so
	// the second name stays empty and `+o interactive` is the only way back
	// (#3195).
	s.InteractiveOptionName = "interactive"
	// Login-ness written out, and the short spelling only: measured
	// 2026-09-05, `dash -l -c cmd` reads `~/.profile` and `dash --login`
	// is refused outright with `Illegal option --` at status 2, where the
	// other three take both. dash has no escape hatch of any kind, which is
	// also measured — a startup file that breaks it is escaped by moving
	// the file.
	s.StartupFileOptions = interp.StartupFileOptions{Login: "-l"}
	// The panel's only shell that goes on to read standard input as a program
	// once the `-c` string has run, when `-s` was given too. Measured
	// 2026-09-12: `printf 'echo LINE1\necho LINE2\n' | dash -sc 'echo
	// FROM-C'` writes all three lines where the other five write FROM-C
	// alone, and the order the two options are written in makes no
	// difference.
	s.StdinOptionSurvivesTheCommandString = true
	// Semantics.SystemStartupFiles stays at the POSIX preset's `/etc/profile`,
	// which is measured for this shell and not only inherited: `dash -l -c
	// 'echo ${PATH%%:*}'` with a `~/.profile` that reports the same thing
	// sees `path_helper`'s answer in both places, where a shell that read no
	// system file would have seen the inherited one.
	// And no version option, which is left as the zero value deliberately:
	// measured 2026-09-11, `dash --version` is `Illegal option --` at status
	// 2, the same refusal every long option but `--login`'s absence gets.
	// This shell is the panel's only one that will not name its version.
	// `+i` takes the prompt back, and it is the only spelling that does —
	// there is no negative option name here. Measured 2026-09-16 with the
	// program on a pipe: `dash -i +i -c 'echo $-'` writes an empty `$-` and
	// nothing about a terminal, where `dash -i -c` writes `can't access tty;
	// job control turned off` first.
	s.PlusSignedInteractiveLetterStillPrompts = interp.No
	s.CommandStringShowsCInDollarDash = interp.No
	s.LoginShowsLInDollarDash = interp.No
	s.CommandStringShowsSInDollarDash = interp.No
	// The order of the letters, and this shell is the reason the axis is a
	// sequence rather than a discipline: it is neither sorted, nor the order
	// the script set them in, nor capitals apart. Measured 2026-09-12, the
	// `s` rows by feeding the program on standard input and the last through
	// a pseudo-terminal:
	//
	//	set -f; set -u; set -e             ufe
	//	set -a -b -C -e -f -u -v -E -I     ubaCEvIfe
	//	set -x -a -C -e -u -v              uaCvxe
	//	set -C -e, on stdin                Cse
	//	set -x -C -v -u -a -f -e, on stdin uaCvxsife
	//	-i -c, at a terminal               mi
	//
	// `n` is in the string and is the one letter here nobody can measure
	// directly: the option it stands for stops the `echo` that would read
	// `$-`. Its place is the one the rest of the order implies — this
	// shell's `set -o` listing runs `errexit noglob ignoreeof interactive
	// monitor noexec stdin xtrace verbose vi emacs noclobber allexport
	// notify nounset`, which is this string reversed, and `noexec` sits
	// between `stdin` and `interactive` there. The `mi` row is the check on
	// that: `m` precedes `i` in `$-` exactly as the reversal predicts, and
	// nothing else in the panel puts them that way round.
	s.DollarDashLetterOrder = "ubaCEVvxsnmiIfe"
	// This shell has no `typeset`, but it can still be asked and it answers:
	// `readonly` is POSIX and `local` is the one declaration here, so the
	// two words that make the question both exist. Measured 2026-09-07:
	//
	//	readonly x=1
	//	f() { local x=2; echo "in=[$x]"; }
	//	f
	//	→ local: x: is read only, and the script ends
	//
	// So `No`, and now for a measured reason rather than because the
	// question looked out of reach — it was reached with the shell's own
	// spelling of the freeze rather than with bash's.
	s.DeclarationMayShadowAReadonly = interp.No
	// And a freeze a *calling* function's own `local` earned is refused
	// exactly as the shell's is, which is where bash parts company:
	// measured 2026-09-21, `outer() { local x=O; readonly x; inner; }` with
	// `inner() { local x=I; }` is `local: x: is read only` and the script
	// ends, where bash takes the deeper declaration.
	s.DeclarationMayShadowAnEnclosingScopesReadonly = interp.No
	// But only a declaration that stores a value meets the freeze: measured
	// 2026-12-25 on dash 0.5.12 and macOS /bin/dash, `readonly a=5; f() {
	// local a; echo "in $a"; }; f` prints `in 5` at 0, where `local a=1` is
	// the refusal above (#7552).
	s.ValuelessLocalKeepsAFrozenBinding = interp.Yes
	// ReadonlyAttributeCanBeRemoved stays unanswered: there is no `typeset`
	// or `declare` here to write a plus form with, and `readonly +r x` is a
	// bad variable name rather than an option — so nothing can ask it, and
	// nothing will reach the refusal an unanswered axis makes.
	s.DeclaredNameWithoutValueIsEmpty = interp.No
	// And no record of the bare declaration is kept. `local x` is the only
	// way to write one here and this shell has no declaration listing to
	// read it back with, so nothing in it can tell the two answers apart —
	// measured 2026-09-15, `f(){ local x; set; }; f` names nothing. The axis
	// is still answered rather than left out, because `local x` reaches it
	// and an unanswered axis refuses at run time (#2272, #2999).
	s.ValuelessDeclarationRecordsTheName = interp.No
	// The `unset` route into the same state is answered for the same reason
	// and with the same value: `f(){ local x; unset x; export -p; }` is the
	// only listing this shell can be asked with and it names exported names
	// alone, so nothing here can tell the two answers apart. Answered rather
	// than left out because `local x; unset x` reaches it (#4787).
	s.UnsetOfALocalRecordsTheName = interp.No
	// No declaration listing to ask it with.
	s.ValuelessRecordIsStillAName = interp.No
	// And no listing to ask that of a name of the shell's own either.
	s.RemovedShellOwnParameterIsStillAName = interp.No
	// unanswered PrefixListingNamesADeclaredOnlyCompound: there is neither a
	// `${!prefix@}` nor a compound to declare — `${!q@}` is `Bad
	// substitution` — so nothing here can reach the axis. Measured
	// 2026-09-16 on dash 0.5.12.
	// $(( )) with nothing in it wants a primary and stops the script.
	s.EmptyArithExpressionIsAnError = interp.Yes
	// The one column that clamps a numeral past the word instead of letting
	// it go round: every over-large numeral is 9223372036854775807, decimal,
	// hexadecimal or octal alike, and nothing is said about it. The other two
	// POSIX columns wrap, which is what the preset follows (#3202).
	s.ArithNumeralPastTheWord = interp.NumeralPastTheWordSaturates
	// And the saturation is the *written* numeral's alone: the same digits
	// out of a variable are `Illegal number` at status 2, which is the one
	// place this shell's two number readers part (#3202).
	s.ArithStoredNumeralPastTheWordIsRefused = interp.Yes
	// A bare read wants a name here, where the other three fill REPLY.
	s.ReadRequiresAVariableName = interp.Yes
	// The odd one out on `echo … | sh`: dash takes the program off standard
	// input in blocks and keeps what it took, so a `read` in the script
	// finds end of input and the data line is run as a command. The other
	// three read a line at a time and leave the rest on the descriptor.
	// The block is the C library's buffer: 1024 bytes on macOS and 8192 in
	// Debian, measured 2026-10-07 (#6329).
	s.StdinProgramReadSize = interp.ReadSizeCBuffer
	// A prompt reading a pipe or a file takes the same buffer, which is what
	// an error there throws the rest of away (#6322, #6328). See
	// Semantics.PromptReadSize.
	s.PromptReadSize = interp.ReadSizeCBuffer
	// See Semantics.PromptEndOfInputEndsTheLine (#6330).
	s.PromptEndOfInputEndsTheLine = true
	// And an `-i FILE` is read at that prompt, PS1 and PS2 drawn for its
	// lines (#6805). See Semantics.InteractiveScriptIsReadAtAPrompt.
	s.InteractiveScriptIsReadAtAPrompt = true
	// And a backslash the input ends on is a word, not a continuation. See
	// Semantics.PromptBackslashTheInputEndsOnIsLiteral (#6337).
	s.PromptBackslashTheInputEndsOnIsLiteral = true
	// `-c` and `-s` together: the command string names the operands here,
	// so `sh -sc CMD name a` has `$0` of `name` and one parameter. ksh93
	// and zsh let `-s` name them instead.
	s.StdinOptionNamesTheOperands = interp.No
	// read takes -r and, alone among its letters, bash's -p prompt — an
	// argument, printed only to a terminal. The rest of bash's set (-s, the
	// counts, -d, -t, -u) is refused as unknown here.
	// unanswered ReadArrayDefault: there is no array letter here at all —
	// no `-a`, no `-A` — and no arrays for one to fill, so the question
	// cannot be put to this shell.
	// unanswered ReadArrayTakesOneNameOnly: no array letter at all, so
	// `read -A` is an unknown option here and the question cannot be put.
	// Measured 2026-09-26 on dash 0.5.13.
	// unanswered ReadEchoLettersWriteTheValues: neither letter is in the set
	// above, so the axis has no site here. Measured 2026-09-28 on dash
	// 0.5.12, `read -e v` and `read -E v` are both `Illegal option` at 2
	// (#4963).
	s.ReadOptions = "rp:"
	// Measured 2026-10-01: a NUL is dropped from what `read` and a substitution take in. See Semantics.NulInAValue.
	s.NulInAValue = interp.NulDropped
	// dash has the two POSIX letters and calls anything else illegal.
	// unanswered CodePointPastSixBytesIsEncoded: the question comes after a
	// `\u` has been read and there is no construct here that reads one.
	// unanswered DollarSingleEscEscape, DollarSingleQuestionEscape,
	// DollarSingleUnicodeEscapes and
	// DollarSingleOctalPastAByteDropsTheLastDigit: dash has no `$'…'` at all,
	// so the `$` is an ordinary character and what follows it is an ordinary
	// quoted string — measured 2026-09-16, `printf '%s' $'\e'` writes `$` then
	// `\e`, three bytes, where every other column writes one. The six other
	// axes of that construct are unanswered here for the same reason and have
	// been since the dialect was written (#3270, #3415).
	// unanswered DollarSingleBracedHex: the same absence one escape further
	// in — there is no hexadecimal escape for a brace to delimit. Measured
	// 2026-09-22 under `LC_ALL=C`, `printf '%s' $'\x{41}'` writes `$` then
	// `\x{41}`, seven bytes, where bash writes the one byte 41 (#4165).
	//
	// unanswered ReplacementAnchors: dash has no span replacement at all, so
	// there is no `/` for an anchor to stand after. Measured 2026-09-16 from
	// a script file, `v=abcabc; printf '%s' "${v/b/X}"` is `Bad
	// substitution` at 2 with nothing written and the script over (#3272).
	//
	// unanswered AnchoredEmptyReplacementPattern: the same absence one step
	// in — an empty pattern behind an anchor needs the anchor first (#3272).
	//
	// unanswered GlobalReplacementAnchors: and so does the global spelling
	// that would carry a second one (#3307).
	//
	// Three paragraphs rather than one sentence naming three axes, which is
	// what this was: `make axis-coverage` reads `unanswered NAME:` and a
	// line naming more than one matches nothing, so a reason was written and
	// no instrument could see it.
	// unanswered TraceArrayLiteralShowsTheExpandedElements: there is no
	// array literal to trace. Measured 2026-09-14, `a=(1 2)` is `Syntax
	// error: "(" unexpected` at 2 — the parenthesis, not the assignment — so
	// no line of this shape ever reaches a trace (#1959).
	// unanswered TraceSubscriptedArrayLiteralIsElementAssignments: and the
	// subscripted shape is the same literal, so it does not parse either.
	// unanswered FailedSubscriptedLiteralKeepsWhatItStored: no array
	// literal here to fail partway through.
	// unanswered FailedTableAppendKeepsThePairsItAdded: nor a table to
	// append to.
	// unanswered FailedOperandLeavesTheLettersKind: nor a container letter.
	// unanswered FailedBareLiteralStillMakesTheNameAnArray: nor a bare
	// literal to fail.
	// unanswered ElementSubscriptIsExpandedBeforeTheValue: no element write
	// to order — `a[1]=v` is a command word here.
	// unanswered FrozenElementIsRefusedBeforeItsSubscript: and so no frozen
	// element to refuse.
	// unanswered FrozenLiteralIsExpandedBeforeItIsRefused: no array literal
	// to expand.
	// unanswered TraceElementSubscriptIsEvaluated: nor a subscript. `a[1]=v`
	// is an ordinary word here, assigned to a variable literally named
	// `a[1]`, so there is nothing for the trace to resolve.
	// unanswered ArrayAttributeRemoval: this shell spells neither `-a` nor
	// `-A`, so no declaration of its can write the `+` form the axis is about.
	// Measured 2026-09-23, `typeset +A a` is `typeset: not found` here — there
	// is no declaration builtin either.
	// unanswered ArithRecursionBound: nothing here is ever bounded, because
	// nothing here recurses. ArithNameValueRecurses is No, so a value that is
	// no numeral is refused where the other columns read it again as an
	// expression — measured 2026-09-18, `x=x; echo $(( x ))` is `Illegal
	// number: x` at 2 and the chain the axis is about cannot be built at all
	// (#3416).
	// unanswered FloatLetterChangeRereadsTheRendering: dash has no float
	// letters and no declaration builtin to write one with, so neither half
	// of the question exists. Measured 2026-09-26 (#4486).
	// unanswered CompoundArithAssignmentConvertsItsValue: dash has neither
	// floats nor an integer attribute, so neither half of the question exists
	// — there is no `typeset -i` to carry the type and no `0.5` to convert.
	// Measured 2026-09-26 (#4606).
	// unanswered ArithFloatOverflowIsZero: dash has no floats, so `1e400` is
	// not a number out of range but a word its arithmetic cannot read at
	// all. Measured 2026-09-14, `$((1e400))` is `arithmetic expression:
	// expecting EOF: "1e400"` at 2, which is the same complaint `$((1e4))`
	// gets — the axis is about a value, and no value is ever read (#2766).
	// unanswered EmptyAssociativeKeyRefusesTheLength: there is no keyed
	// table to take the length of an element of. Measured 2026-09-12, `w=;
	// typeset -A m` is `typeset: not found` and `${#m[$w]}` is `Bad
	// substitution` at 2 — no subscript reaches a parameter expansion here
	// at all, so the question is refused one construct earlier than this
	// axis (#2286).
	// unanswered AttributeOverAFrozenNameIsRefused: the axis is about a type
	// **letter** meeting a frozen name, and dash has no letters to bring.
	// Measured 2026-09-13, `typeset -i q=1` is `typeset: not found` at 127,
	// so the declaration the axis asks about never happens. `export` over a
	// `readonly` name — the only attribute this shell has — is taken at 0,
	// which is a different question and not this one (#2561).
	// unanswered DeclareMatchingLetter: there is no declaration utility to
	// spell the letter on. Measured 2026-09-13, `declare -m q=1` and
	// `typeset -m q=1` are both `not found` at 127, so neither reading of
	// the letter can be put to this shell (#2345).
	// unanswered DeclareMappingLetter: the same wall. `typeset -M tolower v`
	// is `typeset: not found` here too.
	// unanswered DeclareTypeLetter: the same wall again. Measured
	// 2026-09-13, `typeset -T TS ts` and `declare -T TS ts` are both `not
	// found` at 127, so there is no builtin here to read the letter either
	// way (#2419).
	// unanswered DeclareHideValueLetter: the same, for `typeset -H h=hid`.
	// unanswered DeclarePrintReportsAMissingFunctionName: the same wall, and
	// both halves of it. Measured 2026-09-21 under `env -i
	// PATH=/usr/bin:/bin LC_ALL=C`, `typeset -pf nosuch` and `declare -pf
	// nosuch` are each `not found` at 127 here, so there is no `-p` word to
	// report with and no function letter to put beside it (#4065).
	// unanswered DeclarePrintPerformsItsOperand: the axis is what a `-p`
	// listing does with an operand carrying a value, and there is no listing
	// and no operand. Measured 2026-09-20, `typeset -p s=5` and `declare -p
	// s=5` are both `not found` at 127 with `s` unset afterwards (#3872).
	// unanswered ProducedParameterListing: the axis is what a listing with no
	// operands writes for a produced parameter, and there is no listing.
	// Measured 2026-09-13, `env -i PATH=/usr/bin:/bin` with a scratch HOME:
	// `typeset -p` and `declare -p` are both `not found` at 127, and this
	// dialect registers no producer with SetDynamicDeclaration for one to
	// name anyway — it has neither RANDOM nor SECONDS (#2518).
	// unanswered ExpansionResultSuppliesGroupSyntax: dash has no pattern
	// groups at all, so `(`, `)` and `|` out of a value are text here
	// however they arrived and there is nothing for the axis to choose.
	// unanswered TableLetterReachesItsOwnOperandsSubscript: dash has no
	// arrays and no table letter, so `typeset -A m[k]=v` is a bad command
	// name here rather than a declaration whose ordering could be measured.
	// unanswered KeyedLiteralAppendJoinsTheReplacedValue: there is no keyed
	// table and no literal to write one with. Measured 2026-09-12,
	// `m=([k]+=x)` is `Syntax error: "(" unexpected` before any element is
	// looked at, so no value is ever joined to anything (#2405).
	// unanswered StoreRefusalThroughPrintfLeavesZero: this shell's
	// `printf` has no `-v`, so no store is reached through it.
	//
	// unanswered ArrayStoreRefusalThroughSetOrReadLeavesZero: no arrays, so
	// neither `set -A` nor `read -A` exists to store a whole one (#6486).
	//
	// unanswered StoreRefusalOfADeclaredElementLeavesZero:
	// there is no declaration utility and no array for one's operand to name
	// an element of, so no store of this shell's can refuse a declaration's
	// element on either route. Measured 2026-09-14, `a=(x y); typeset
	// "a[0]"=v; echo after` is `Syntax error: "(" unexpected` at 2 from `-c`
	// and from a script file alike — the parenthesis is refused before any
	// subscript is read, which is the same wall #2250 records for the
	// neighboring array axes (#1770).
	// unanswered OperandSubscriptQuoting: there are no arrays, so no operand
	// of this shell's carries a subscript for a quote to be written inside.
	// Measured 2026-09-18, `unset "a[x]"` is `unset: a[x]: bad variable name`
	// at 2 — the brackets are part of a name and are refused as one, quoted
	// or not (#3049).
	// unanswered SubscriptBeforeTheFirstElementRead,
	// unanswered SubscriptBeforeTheFirstElementNeedsAnElement and
	// unanswered SubscriptBeforeTheFirstElementRefusesTheLength: there is no
	// array to count back through, and no subscript on the right of a name
	// either. Measured 2026-09-18, `a=(x y z)` is `Syntax error: "("
	// unexpected` at 2 and `a=x; echo "${a[-1]}"` is `Bad substitution` at 2,
	// so the brackets are refused before anything asks where they reach
	// (#3406).
	// unanswered ArrayLiteralOperandRetypesAFrozenScalar: there is no
	// declaration utility and no array literal to be one's operand. Measured
	// 2026-09-12, `readonly q=1; typeset -g q=(b)` is `Syntax error: "("
	// unexpected` at 2 — the parenthesis is refused before anything has a
	// frozen name to think about, so neither half of the question can be put
	// to this shell (#2250).
	// unanswered DeclarationRereadsAParenthesizedValue: there is no
	// declaration utility to hand a `( … )` value to. Measured 2026-09-21
	// under `env -i`, `typeset -a a="(1 2)"` is `typeset: not found` at 127
	// and `readonly -a a="(1 2)"` is `Illegal option -a` at 2, so no word
	// here can be asked what the text means (#2298).
	// unanswered NumericTypeLetterRetypesAFrozenName: there is no numeric
	// type letter to write. Measured 2026-09-12, `typeset` is `not found`
	// here and `export -i q=4` is `Illegal option -i`, so the only two words
	// that could carry the letter refuse it before a frozen name is reached
	// (#2539).
	// unanswered AttributeOverAFrozenNameIsRefused: there is no declaration
	// command to write an attribute letter with. Measured 2026-09-12,
	// `typeset` is `not found` here, so a frozen name is never reached with
	// one (#2561).
	// unanswered TypeLetterOverAFrozenNameWithNoValueIsRefused: the same
	// wall one question further in. That axis asks what a *type* letter
	// does over a frozen name holding nothing, and this shell has no letter
	// and no word to write one with — measured 2026-09-20, `readonly c;
	// typeset -i c` is `typeset: not found` at 127 (#3937).
	// unanswered KeyedLetterOverAFrozenNameHoldingAValueIsRefused: the same
	// wall again. There is no keyed table in this shell to declare, and no
	// declaration utility to declare one with — `c=1; readonly c; typeset
	// -A c` is `typeset: not found` at 127 (#3965).
	// unanswered UpperCaseLetterBesideANumericTypeLetterRecordsNothing and
	// unanswered TwoCaseLettersOnOneDeclarationCancel: there is no
	// declaration command, so neither case letter can be written at all.
	// Measured 2026-09-12, `typeset -lu z=Ab` is `typeset: not found` and
	// leaves `z` unset — the same wall the other declaration axes meet, and
	// there is no second word here that reads a case letter (#2541).
	// unanswered TableUnderAnArrayLiteralDeclaration and
	// unanswered ArrayUnderATableLiteralDeclaration: there is neither kind of
	// array to convert between nor a literal to carry a value in. Measured
	// 2026-09-12, `typeset -A h` is `typeset: not found` and `h=(x)` is
	// `Syntax error: "(" unexpected`, so the question is refused twice over
	// before there is a compound to change the kind of (#2287).
	// unanswered WholeArraySubscriptThroughAReferenceToATable: there are no
	// references either, so the route the field is about does not exist on
	// top of the two absences below. Measured 2026-09-20, `typeset -n r=x`
	// is `typeset: not found`.
	// unanswered WholeArraySubscriptAssigningAnArray and
	// unanswered WholeArraySubscriptAssigningATable: there are no arrays, so
	// a subscript on the left of an assignment is not a subscript. Measured
	// 2026-09-12, `x=(p q)` is `Syntax error: "(" unexpected` and `x[@]=Z`
	// on its own is `x[@]=Z: not found` — the word is a command name here,
	// which is a third thing again and not an answer to either field (#2285).
	// unanswered WholeArraySubscriptKeyInATableLiteral: the same wall, a
	// literal being the first thing refused (#6686).
	// unanswered EarlierDeclarationLetterBlocksALaterPlus: there is no
	// declaration command to write the letter on. `typeset` is not a
	// builtin here and `integer` is not a word, so neither sign of `-i`
	// can be put to this shell at all (#2345).
	// unanswered FloatFormatLetterE: there is no declaration command to write
	// the letter on. Measured 2026-09-15, `typeset -E 3 a=1.5` is `typeset:
	// not found` at 127 (#2559).
	// unanswered KeyedFloatElementIsListedAtPrecisionZero: the same wall,
	// and no keyed table either (#7668).
	// unanswered DeclareNumberDetachedOnlyAtTheWordEnd: the same wall — no
	// declaration builtin, so no option word for a number to stand at the
	// end of.
	// unanswered BareFloatLetterResetsThePrecision: nor any float attribute
	// to have a precision.
	// unanswered NumericTypeLetterPrecedence: nor a rank between them, the
	// declaration utility being absent entirely (#2419).
	// unanswered DeclareHideInScopeLetter: the same wall, for `typeset -h s
	// q=1`, which is `typeset: not found` at 127.
	// unanswered SetArrayEmptyPrependMakesANonArrayAnEmptyArray: the same wall
	// one letter over — `set: Illegal option -A` in the corpus row
	// `setarray/no-values-and-whether-the-name-survives`, so there is no
	// prepend here to write with no values behind it.
	// unanswered ZeroFillKeepsLeadingBlanks, ZeroFillGoesAfterAnIntegersSign:
	// the same wall — there is no zero fill here to ask either question of.
	// unanswered DeclareZeroFillLetter: the declaration utility is absent
	// entirely, so `typeset -Z 4 d=7` is `typeset: not found` at 127 and
	// there is no `Z` letter to read either way.
	// unanswered WidthJustificationPrecedence: the same wall — no width
	// letters, so no pair of them to rank.
	// unanswered WidthNumberPrecedence: and no width number either, for the
	// same reason — there is no letter to attach one to (#4827).
	// unanswered WidthLettersExcludeTheIntegerLetter: and no declaration to
	// write the integer letter beside one on (#2859).
	// unanswered NumericTypeLettersAreExclusive: nor a pair of numeric
	// letters to write together.
	// unanswered PrefixToAKeywordFunctionIsScopedToTheCall: there is no
	// `function` keyword here, so there is no second function spelling for a
	// prefix to be scoped differently in front of. Measured 2026-09-18,
	// `function kf { :; }` is `Syntax error: "{" unexpected` (#3161).
	// unanswered PrefixToATracedKeywordFunctionIsWorkedTwice: nor a
	// `function`-form function to trace, and no `typeset -ft` to mark one
	// with (#7092).
	// unanswered PrefixArrayLiteralIsAnArray: there is no array literal to
	// write as a prefix. Measured 2026-10-15, `x=(a b) true` is `Syntax
	// error: "(" unexpected` (#6547).
	// unanswered NamerefCycleIsRefused: there are no name references to make
	// a cycle of. Measured 2026-09-15, `typeset` is not a builtin here —
	// `typeset: not found` at 127 — so the declaration that would build one
	// cannot be written (#2553).
	// unanswered NamerefLetterStandsAlone: `typeset` is not a builtin here,
	// so there is no line for an `n` letter to keep company on (#3171).
	// unanswered RefusedReferenceAimIsFatal: no references to aim (#7085).
	// unanswered ContainerWriteThroughAReferenceNamesTheReference: no references.
	// unanswered DeclarationThroughAReferenceMakesTheTargetLocal: no
	// references, and no `typeset` to declare through one (#7352).
	// unanswered ValueThroughAReferenceAimsTheUnaimedEnd: no references (#7114).
	// unanswered GlobalNamedReferenceAimsOnlyOutward: no references (#7951).
	// unanswered ProgramsPrefixAimingTheCallsOwnReferenceIsRefused: no
	// references (#8004).
	// unanswered UnsetThroughASelfReferenceReachesTheShellsOwnName: no
	// references (#7961).
	// unanswered WriteThroughAReferenceToASelfReferenceReachesTheShellsOwnName:
	// no references (#7979).
	// unanswered BareReferenceLetterFollowsTheReference: no references, and no
	// `typeset` to write the letter on (#7115).
	// unanswered ElementWriteThroughAnElementReferenceNests: no references, and
	// no arrays to aim one at (#7113).
	// unanswered DeclarationOperandSplitsAfterTheSubscript: no arrays, so no
	// operand has a subscript to hold an `=`.
	// unanswered DeclarationThroughAReferenceNamesTheOperand: no references,
	// and no `typeset` to write one on (#3173).
	// unanswered ExportOrReadonlyTakesAReferenceToAnElement: the same wall,
	// and no arrays for a reference to be aimed into — so neither half of the
	// operand can be written here (#3881).
	// unanswered NamerefTargetResolvedWhenAimed: no `typeset` and no arrays,
	// so neither half of the question can be written (#3124).
	// unanswered ArrayLetterOverAnUnaimedReferenceDropsIt: the same wall —
	// no `typeset -n` to make a reference and no `typeset -a` to write over
	// it, so neither half of the question can be put (#4178).
	// unanswered NamerefArrayRefusal: the same wall, and no arrays either —
	// `r=(a b)` is `Syntax error: "(" unexpected` — so neither half of the
	// question can be put (#3103).
	// unanswered NamerefDroppedByASubscriptedOperand: the same wall twice
	// over — no `typeset -n` to make a reference and no subscripted operand
	// to write one over, since there are no arrays at all (#4178).
	// unanswered UnsetReferenceLetterRemovesANonReference: this shell has no
	// `-n` on `unset` to ask it with. Measured 2026-09-12, `unset -n x` is
	// `unset: Illegal option -n` and the operand is never read, so there is no
	// name for the question to be about (#932).
	// unanswered UnsetSubscriptSkippedWhenNameUnset: there is no subscript
	// for `unset` to skip or read. Measured 2026-09-12, `unset "nope[x+]"`
	// is `nope[x+]: bad variable name` and ends the script, so the operand
	// never reaches a base name and a bracket (#2373).
	// unanswered UnsetStatusIsTheLastSubscripts: no operand here can fail
	// and be outlived by a later one. A bad variable name, a bracketed name
	// and a readonly all end the script, measured, so there is never a
	// status left behind for a following operand to overwrite or keep
	// (#2373).
	s.UnsetOptions = "vf"

	// A call does not put the trace back here: measured 2026-09-28, `f() {
	// set -x; }; f; echo after` traces `echo after` in /bin/dash from a script file under `env -i PATH=/usr/bin:/bin`. One column in the
	// panel restores it and this is not that column — see
	// Semantics.FunctionCallRestoresTheTrace.
	s.FunctionCallRestoresTheTrace = interp.No
	// `readonly` keeps POSIX's single letter: measured 2026-09-12,
	// `readonly -a zz` is `readonly: Illegal option -a` and, this being a
	// special builtin, it ends the shell. `-A`, `-f` and `-n` are refused
	// the same way. Stated rather than left to the inherited value, since
	// the interpreter used to fix the set at `paAf` and this column
	// accepted three letters its shell has never had (#2277).
	// unanswered ReadonlyReferenceLetter: `readonly -n` is refused here, so
	// the letter never reaches the axis. Measured 2026-09-18 under
	// `env -i PATH=/usr/bin:/bin LC_ALL=C`: `readonly -n zz` is `Illegal option -n` and ends the script.
	//
	// ReadonlyOptions has no `n`, which is what keeps the question off
	// this column rather than answered wrongly.
	s.ReadonlyOptions = "p"
	s.ExportListing = interp.DeclareListingCommandWord
	s.ReadonlyListing = interp.DeclareListingCommandWord
	// The `-p` letter wins outright here and the operands beside it are
	// dropped — not listed, not looked at, and not declared. Measured
	// 2026-09-20 on dash 0.5.12 over a script file, `export -p s` writes
	// every exported name and not `s` alone, and `export -p w=8` writes the
	// same whole listing and leaves `w` unset. `readonly -p` answers both
	// ways the same. This is the one column of the panel that reads the
	// letter that way. See interp/exportprintoperand.go.
	s.ExportOrReadonlyPrintWithOperands = interp.ExportPrintDropsTheOperands
	// A bare `trap` inside the running EXIT trap lists nothing here,
	// measured 2026-10-02. See Semantics.ExitTrapListedWhileItRuns.
	s.ExitTrapListedWhileItRuns = interp.No
	// A trap's action is listed as it was written: measured 2026-10-02 on
	// dash, `trap 'echo E;   trap' USR1; trap` keeps the three blanks.
	// See Semantics.TrapActionListedFromItsParse.
	s.TrapActionListedFromItsParse = interp.No
	// unanswered ExecOptionsRequireACommand: this `exec` reads no options,
	// so a dash-word is the command and the question does not arise.
	// unanswered BuiltinNameIsLookedUpBeforeGlobbing: this shell has no
	// `builtin`, measured 2026-10-02 — `builtin echo hi` is `builtin: not
	// found` at 127.
	// unanswered NameBeyondASCIIStaysOutOfTheEnvironment: a name here is
	// ASCII under every locale, so there is no such name to export.
	// unanswered ReplacementAnchorsCombine: this shell reads no anchor on a
	// span replacement, so the two have nothing to combine.
	// unanswered CommandWordListingNeedsAKindLetter: this shell has no
	// arrays, so every name a listing could write is a scalar and there is
	// no kind to leave out or to ask a letter for.
	// dash single-quotes every listed value; it has no declare, so this
	// style exists for the two -p listings alone.
	//
	// Doubled out and never escaped, which is the same rule AliasQuoting,
	// TrapQuoting and SetListingQuoting below already carry. It has to be:
	// this shell has no `$'…'` and a backslash inside single quotes is a
	// backslash, so `'a'\''b'` would read back as five characters and the
	// listing's whole job is to be re-readable. Measured 2026-09-16 on
	// Apple's dash-16 and on upstream 0.5.12 built from source, both:
	//
	//	v="a'b"; export v      export v='a'"'"'b'
	//	r="a'b"; readonly r    readonly r='a'"'"'b'
	//
	// It was ListingQuoteAlwaysEscaped until now, so the two -p listings
	// wrote zsh's spelling while a bare `set` three fields down wrote dash's
	// — one shell's single-quoting rule held in four places and wrong in the
	// one whose comment did not repeat the rule. Found by
	// share/suite/dash/variables.tests, which asks the two listings and the
	// bare `set` in one file for exactly that reason.
	s.DeclareValueQuoting = interp.ListingQuoteAlwaysDoubled
	// unanswered ChainedSubscriptReadsANestedValue: the grammar for a chained
	// subscript is not this shell's — `${a[1][2]}` is a bad substitution or
	// a pattern here — so there is no chain for a reading to be about.
	// Measured 2026-09-15 (#2830).
	// unanswered ListedBangIsOrdinary: every listing style this shell uses
	// quotes whatever it is given, so `'!'`, `'^'`, `'a=b'` and `'é'` say
	// nothing about which bytes a listing may leave bare. Measured
	// 2026-09-14 with a bare `set` over all four (#2820).
	// unanswered ListedCaretIsOrdinary: the same always-quoting style.
	// unanswered ListedEqualsIsOrdinary: the same always-quoting style.
	// unanswered ListedNonAsciiIsSpelledAsACodePoint: this shell single-quotes
	// every value it lists and writes a control byte as itself, so it never
	// reaches `$'...'` and there is no spelling inside one to choose.
	// unanswered ListedNonAsciiTakesTheDollarFormAfterANonName: the same wall
	// — there is no form here for a character to be taken into.
	// unanswered ListedNonAsciiIsOrdinary: the same always-quoting style,
	// and no `$'...'` listing here for the escaped half of the question.
	// unanswered ListedNonAsciiIsBareOnlyWhenAlphabetic: nothing is bare
	// here, so there is no narrower set of characters for the question to be
	// about (#4829).
	// unanswered ListedAssignmentPrefixIsBare: a bare head is only visible
	// in a listing that leaves anything bare, and this one leaves nothing.
	// unanswered OperatorAfterTheSubscriptListingIsBad: `${!name[@]}` is a
	// bad substitution here in the *bare* form too, so there is no listing
	// for an operator to come after. Measured 2026-09-14 (#2821).
	s.EchoInterpretsEscapes = interp.Yes
	// Neither spelling of the escape character: this shell's set is the XSI
	// list alone, so `\e` and `\E` are the two characters they are written
	// as.
	// This shell expands escapes without `-e` and still has neither of these:
	// `echo 'a\u0041Z'` is the characters as written.
	s.EchoExpandsUnicodeEscapes = interp.No
	s.EchoExpandsEscEscape = interp.No
	s.EchoExpandsCapitalEscEscape = interp.No
	s.LengthOfSpecialIsCount = interp.No
	// `command local a=1` declares nothing, assigns nothing and reports 0:
	// the operands are still read — `command local -x c=1` is `local: -x:
	// bad variable name` at 2 — and the declaration goes nowhere (#3370).
	s.LocalThroughCommandDeclaresNothing = interp.Yes
	// And a parenthesized unary standing alone is read here, where the
	// sibling cannot close the group: `[ ( -n x ) ]` is 0.
	s.TestGroupedUnaryAloneLosesTheClosingParen = interp.No
	// A trailing operator with nothing behind it is read as a word:
	// `test -n xx -a -f` and `test -n xx -a -t` are both 0 here, measured
	// 2026-09-22 (#4162).
	s.TestTrailingUnaryOperatorIsAWord = interp.Yes
	// At exactly four words, a leading `!` in front of a negation takes the
	// three-word reading of the rest and does not negate it again:
	// `[ ! ! -n x ]` is 1 here and 0 in the other four, which is the answer
	// `[ ! -n x ]` gives on its own. Three words and five words negate as a
	// recursive reading predicts, and a four-word `!` in front of something
	// that is not a negation negates too — `[ ! x = x ]` is 1. Measured
	// 2026-09-18 and 2026-09-19 (#3700).
	s.TestFourWordsNegateANegationOnce = interp.Yes
	s.TestNegationBeforeAnOperatorIsAnOperand = interp.No
	// And at three words a leading `!` is read before the connectives,
	// which is the order POSIX gives: `[ ! -a x ]` is `-a: unexpected
	// operator` at 2 here, the two-word `-a x` refused, where bash, zsh and
	// ksh93 answer the both-set guard over `!` and `x` and give 0. `[ ! x
	// -a ]` is 0 here and `[ ! -a -o ]` is 1, each of them this shell's own
	// two-word answer negated. Measured 2026-09-19 (#3717).
	s.TestThreeWordsNegateBeforeAConnective = interp.Yes
	s.TestFailureInsideAnUnclosedGroupIsTheParen = interp.No
	// And a group with nothing in it is a false expression rather than a
	// refusal: `[ ( ) ]` is a silent 1 here and composes with the
	// connectives and the negation — `[ ( ) -o x ]` is 0, `[ x -a ( ) ]`
	// is 1, `[ ! ( ) ]` is 0 — where the other five columns write a
	// sentence and exit 2. Alone in the panel (#3687).
	s.TestEmptyGroupIsFalse = interp.Yes
	s.UnterminatedBracket = interp.BracketNoMatch
	// And the same question where a `[:name:]`, a `[.x.]` or a `[=x=]`
	// inside it is what left it open: a class that can never match, the same as a bare `[`.
	s.UnterminatedBracketAfterASubExpression = interp.BracketNoMatch
	// And no empty bracket: measured on 0.5.12, `echo []` and `echo [!]`
	// are the words themselves. See
	// interp.Semantics.EmptyBracketExpressionCompiles.
	s.EmptyBracketExpressionCompiles = interp.No
	// And inside a bracket expression the backslash protects the character
	// behind it and puts nothing of its own in the set: `[\)]` is the
	// one-character set `)`, and `[a\-z]` is the three members a, `-` and z,
	// the escape being what stops the dash reading as the range operator.
	// zsh adds the backslash to the set as well and BusyBox ash protects
	// nothing, so this value is what five of the seven columns share (#3271).
	s.BracketEscape = interp.BracketEscapeProtectsTheMember
	// But a matched member skips to the next `]` byte, escaped or not, so
	// `[a\]b]` does not match `a`. See
	// Semantics.MatchedBracketSkipsToAnEscapedBracket.
	s.MatchedBracketSkipsToAnEscapedBracket = interp.Yes
	// `echo .*` is `. .. .dot` here and `echo .*/` is `../ ./`, which is
	// ksh93's and bash 3.2's answer rather than bash 5.3's. Measured
	// 2026-09-14 (#2748). There is no parameter of GLOBIGNORE's kind, so
	// the four axes beside this one are never asked.
	s.GlobListsDotAndDotDot = interp.Yes
	// unanswered IgnoredNamesValueIsOnePattern: there is no parameter of
	// GLOBIGNORE's kind in this shell — measured 2026-09-14, setting
	// `GLOBIGNORE` and `FIGNORE` alike changes nothing about what `echo *`
	// produces — so the three questions about *how* its value is read
	// cannot be put to it. IgnoredNamesMatchTheLastComponent and
	// IgnoredNamesFollowTheParameter are unanswered beside it for the same
	// reason, and IgnoredNamesVariable being empty is what keeps any of the
	// three from ever being reached (#2748).
	// unanswered IgnoredNamesMatchTheLastComponent: see above.
	// unanswered IgnoredNamesFollowTheParameter: see above.
	s.UnknownCharacterClass = interp.UnknownClassEndsTheScan
	// `[[.a.]]` and `[[=a=]]` are the collating element and the equivalence
	// class, matching `a`. One character is the whole of an element here:
	// measured 2026-09-18 under `LC_ALL=C`, `[[.hyphen.]]` matches no `-`,
	// where bash reads that body as a name. A body this shell cannot read
	// ends the scan the way an unknown class name does: measured 2026-09-16,
	// `[a[.nosuch.]b]` matches a and not b.
	s.CollatingElements = interp.OneCharacterIsACollatingElement
	// `[[:]` stops the bracket where the `[:` stands: a member written before it still matches and nothing after it does — the same shape this shell gives a class name it has not got.
	// See interp.Semantics.UnterminatedCharacterClass (#1431).
	s.UnterminatedCharacterClass = interp.UnterminatedClassEndsTheScan
	// The bash column's reading of a value's backslash, measured the same
	// way and on the same day: `v='a\*'; set -- $v` is `a\*` here, so the
	// `*` behind the backslash is not a metacharacter (#1367).
	s.ValueBackslashInAPattern = interp.ValueBackslashQuotesWhatFollows
	// And it goes even from a piece that describes a name: `./[y]${bs}/e` is
	// `./y/e` here where bash and ksh93 leave the word as written.
	s.ValueBackslashSurvivesAPatternPiece = interp.No
	// An empty positional list is a set parameter here, with zsh: measured
	// 2026-09-12, `set --; "${@-word}"` is empty and `"${@+word}"` is
	// `word`, where bash and ksh93 answer the other way round (#1941).
	// unanswered ConditionWholeArraySubscript: this shell has no `-v` operator
	// for a subscript to be read by. Measured 2026-09-18, `test -v x` is
	// ``test: -v: unexpected operator`` at 2, and there is no `[[ … ]]` here
	// either — so the axis is unreachable in this column rather than
	// unanswered.
	s.PositionalListWithNoneIsSet = interp.Yes
	// And a fired `+` on an empty list is one empty field: `set --; set --
	// "${@:+w}"` leaves one. See Semantics.AFiredAlternateOnAnEmptyListIsOneField.
	s.AFiredAlternateOnAnEmptyListIsOneField = interp.Yes
	// See interp.Semantics.SubstitutionRunsTheBodyReadWithItsLine, measured
	// 2026-10-03.
	s.SubstitutionRunsTheBodyReadWithItsLine = interp.Yes
	// An empty `$@` takes nothing with it here: a quoted expansion beside it is
	// a field whether or not it produced anything, so `"$e$@"` and `"$@$e"` are
	// each one empty argument.
	s.EmptyListTakesTheWord = interp.EmptyListReachNothing
	// No, and unaskable any other way: no `${^spec}` flag, no
	// `RC_EXPAND_PARAM` and no arrays to distribute. Measured 2026-09-25 on
	// /bin/dash, `v='p q'; x${v}y` is the two words `xp` and `qy` rather
	// than `xpy` and `xqy`, and `set -- A B; x$@y` is `xA` and `By` (#4549).
	s.ParamExpansionDistributesOverTheWord = interp.No
	// A plain assignment's right-hand side is text and not a pattern.
	// Measured 2026-09-26 on /bin/dash in a directory holding `a.txt b.txt
	// c.txt`: `a=*.txt; echo "[$a]"` is `[*.txt]`, beside an `echo *.txt`
	// that prints the three names. Only zsh has a switch for the other
	// reading (#4638).
	s.ScalarAssignmentValueIsGlobbed = interp.No
	// The value is expanded and the redirection opened before the prefix is
	// checked, so a failure in either is what gets reported and the frozen
	// name is never named. Measured 2026-09-12, with ksh93 and zsh against
	// the three bash builds (#1943).
	s.PrefixToAFrozenNameIsCheckedFirst = interp.FrozenPrefixCheckedWithTheCommand
	// And the frozen name's own value is evaluated before the refusal —
	// `readonly r=1; r=$((1/0)) echo RAN` is the arithmetic complaint here
	// and never `r` (#4685).
	s.FrozenPrefixIsCheckedBeforeItsValue = interp.No
	// The mask reaches the trim, so an escaped IFS whitespace character
	// closing a `read` value is data and stays — this shell alone.
	// Measured 2026-09-12: `printf 'a b c\\ \n' | read x y` leaves `b c `
	// here and `b c` in the other five (#1360).
	s.ReadTrailingEscapedSeparator = interp.ReadTrailingEscapedSeparatorKept
	// `.` with no filename at all is not an error here: dash does nothing and
	// reports success, where the other three complain. Everything else about
	// `.` and `eval` is the POSIX answer, which dash keeps and the others have
	// each moved away from.
	s.DotWithNoOperandIsAnError = interp.No
	// unanswered DotSetCancelsTheRestore: that axis is about a restore this
	// shell never performs. DotPassesArguments is No here — the words after
	// the filename are ignored, so the sourced file is running on the
	// caller's own list — and a `set` it runs is therefore an ordinary
	// change to that list rather than something a restore could undo.
	// Measured 2026-09-21 on dash 0.5.12: with `set -- m n o p` in the file,
	// `set -- a b c; . ./g p q; echo "$@"` writes `m n o p`, and the control
	// with `shift` in the file writes `b c` — the caller's list, shifted,
	// which is what says the change was never made to a list of its own
	// (#4063).
	// unanswered DotWithNoOperandIsFatal: the axis above says a missing
	// operand is not an error here at all — measured, `.` alone is silent at 0
	// — so there is no failure for a cost to be asked about.
	// unanswered DotWithNoOperandIsFatalInPosixMode: its plain half is
	// unanswered for the reason above, and this shell is the mode — measured
	// 2026-09-19, `.` alone is silent at 0 under `dash` and under `sh`
	// alike, so there is still no failure for a cost to be asked about.
	s.DotReadsOptions = interp.Yes
	// `eval` reads none, unlike `.` above: `eval -- echo hi` is `eval: --:
	// not found` at 127, so the marker is the command.
	s.EvalOptions = interp.EvalReadsNoOptions
	// dash agrees with bash here, which is the whole of why the base takes
	// that reading. Same probe, entered at 4, answers 4.
	s.TrapReturnStatus = interp.TrapReturnTakesTheStatusBeforeIt
	s.DotTakesTheSearchPathOption = interp.No
	// And a directory operand is no error either: measured, `. ./` is
	// silent at status 0, which zsh agrees with and bash and ksh93 do not.
	s.DotDirectoryOperandIsAnError = interp.No
	s.ExitTrapRunsOnSignalDeath = interp.No
	// So no `exit` ever runs in a trap over a death to ask about; no is the
	// answer that leaves the death alone. A fatal signal while the EXIT trap
	// runs ends the shell by that signal: measured 2026-10-30 on dash,
	// `trap 'echo bye; kill -USR1 $$; echo after' EXIT; exit 3` writes bye
	// and dies of USR1, as it does for one sent from outside (#7064).
	s.ExitInTheExitTrapOverridesASignalDeath = interp.No
	s.FatalSignalInTheExitTrapEndsOnlyTheTrap = interp.No
	// A SEGV kills the shell where it lands, as every fatal signal does here,
	// so the question is never reached: measured 2026-10-30 on dash,
	// `kill -SEGV $$` with an EXIT trap set writes nothing and dies of it, in
	// the trap as before it (#7069).
	s.UntrappedSegvEndsTheShellWhereItLands = interp.Yes
	// And no death is ever held for an EXIT trap here, so neither question
	// about one is asked: `kill -TERM $$ 99999999` dies as it sends, without
	// the complaint about the second operand. Measured 2026-10-30 (#7062).
	s.SelfAimedDeathIsTakenAtTheNextCommand = interp.No
	s.DeathInAFunctionEndsTheCallAsKilled = interp.No
	s.OutsideInterruptPassesAPosixCall = interp.No
	// dash has no `function` keyword, and catches nothing to end one with.
	s.SignalDeathEndsAtAKeywordFunctionCall = interp.No
	// Nor a subshell to wait out: measured 2026-10-31, TERM during `(
	// /bin/sleep 2; echo in )` kills dash at once with no trap run, the
	// parentheses writing `in` at 2 s (#7068).
	s.SignalDeathWaitsForAnUnforkedSubshell = interp.No
	s.SubshellDeclarationLeavesAnEmptyLocal = interp.No
	// Nor a status to show for a death during a pipeline: measured 2026-11-01,
	// TERM during `/bin/sleep 2 | /bin/cat` kills dash with nothing run
	// (#7160).
	s.DeathDuringAPipelineShowsTheStatusBeforeIt = interp.No
	// Nor a write past `ulimit -f` to give up over: measured 2026-11-01,
	// `trap 'echo t $?' EXIT; ulimit -f 1; printf '%4000s' x > f` dies of
	// XFSZ with no trap run (#7173).
	s.CaughtWritePastTheFileSizeLimitIsAFatalError = interp.No
	// Every builtin's failed write fails it at 1, so none is outside a
	// failing list to give up over (#7230).
	s.UnlistedBuiltinWriteFailureIsAFatalError = interp.No
	// And a `-c` string ending over an error the shell reported still runs
	// it: measured 2026-10-16 on dash, a division by zero, a readonly
	// reassignment and an unset name under `set -u` each print the handler
	// through `-c`, where zsh's does not (#6666).
	s.FatalErrorOnACommandStringSkipsTheExitTrap = interp.No
	s.ExitTrapRunsInsideTheExitingCall = interp.Yes
	// And so do `set -e` firing and `${x?word}` inside a call: the trap
	// reads every call's locals, with the script's parameters (#7725).
	s.StopInsideACallRunsTheExitTrapInsideIt = interp.Yes
	// `${x?word}` is the same stop with `set -e` on or off, and the in-call
	// view is the one above (#7744).
	s.ErrexitMakesAnUnsetParameterAnExitAtTheWord = interp.No
	s.ErrexitStopShowsTheExitTrapTheCallsWithoutTheirLocals = interp.No
	// unanswered ExitTrapWaitsForBorrowedTextToBeLeft: never asked, since
	// dash's EXIT trap does not run where the `exit` was written at all —
	// `{ exit 0; } >o` writes it past the redirection (#7133).
	// unanswered ExitTrapRunsAsTheOutermostTextEnds: never asked, since
	// dash runs the EXIT trap inside no text at all (#7134).
	s.QuitIgnoredWhenNotInteractive = interp.No
	// And a reset keeps the ignore an *interactive* shell was born with,
	// which is where this shell has one to take away: measured 2026-10-16,
	// `-i -c 'trap - QUIT; kill -QUIT $$; echo alive'` and the same for
	// TERM write `alive` and end at 0 (#6718). Not interactive, an
	// untrapped QUIT kills it with or without the reset, so that route asks
	// nothing.
	s.QuitResetRestoresTheDefault = interp.No
	// Started with HUP or INT ignored, it lists a handler set for it and
	// never runs it, and the signal stays ignored: measured 2026-12-26 under
	// `-c` (#7721). See interp.Semantics.TrapOverAnIgnoreOnEntry.
	s.TrapOverAnIgnoreOnEntry = interp.TrapOverAnIgnoreOnEntryIsListedNotRun
	// Interactive, an untrapped XCPU, XFSZ or ALRM ends it as it ends a
	// shell that is not: measured 2026-10-30 under `-i -c` and from another
	// process during a `read`, a `sleep` and a busy loop (#7058). See
	// interp.Semantics.InteractiveAlarm.
	s.InteractiveIgnoresResourceLimitSignals = interp.No
	s.InteractiveAlarm = interp.InteractiveAlarmKills
	// An untrapped PIPE kills an interactive shell as it kills one that is
	// not, at a terminal or without one: measured 2026-12-26 under `-i -c`
	// (#7109). See interp.Semantics.InteractivePipe.
	s.InteractivePipe = interp.InteractivePipeKills
	s.HangupIsAnOrderlyExit = interp.No
	s.ExitInTrapReportsEarlierStatus = interp.Yes
	// A subshell's own EXIT trap runs however the subshell ended, as it does
	// in bash. Measured 2026-09-18 (#3612).
	s.SubshellExitTrapAfterAGiveUp = interp.SubshellExitTrapAlwaysRuns
	// `-n` is not an option here, so `kill -n 99` is the dash-word `n` read
	// as option letters: `kill: Illegal option -n` at 2, measured
	// 2026-09-17 on dash 0.5.12. And `-s` with nothing after it is its own
	// complaint, `No arg for -s option`, rather than the signal `s`.
	s.KillReadsTheNumberOption = interp.No
	s.KillOptionWithNoArgumentIsASignalName = interp.No
	// But `-s` takes its signal joined to it as readily as spaced, a name or
	// a number alike: `kill -sKILL $p` and `kill -s9 $p` both send at 0, and
	// `kill -s99` is the same `invalid signal number or name: 99` as
	// `kill -s 99`. Measured 2026-10-03 on dash 0.5.12. `kill -n9` stays
	// `Illegal option -n`, since `-n` is no option here however it is spelled.
	s.KillReadsASignalJoinedToItsOption = interp.Yes
	s.KillJoinsANumberToTheNameOption = interp.Yes
	s.KillListAcceptsName = interp.No
	// One subtraction, and everything else is refused — including 0, which
	// is the one column with no EXIT and no number printed back.
	s.KillListReducesRepeatedly = interp.No
	s.KillListPrintsANumberItCannotName = interp.No
	s.KillListNamesZeroAsExit = interp.No
	// And one name short of the machine's table on Linux: `kill -l 16` is
	// `16` here where bash, zsh and BusyBox ash write STKFLT, and
	// `kill -STKFLT` is `Illegal option -S`. Measured 2026-09-17 on dash
	// 0.5.12 in the panel's Alpine image. The number in range is still sent,
	// which is what separates this from the refusal a number out of range
	// draws at 2.
	s.SignalNamesTheShellLacks = "STKFLT"
	// And the listing writes that position as its bare number rather than
	// leaving it out: measured 2026-09-17 in the panel's Alpine image, where
	// this shell's `kill -l` is `…|TERM|16|CHLD|…`. Diagnostics carries the
	// rendering, since ksh93 has the same gap and writes `SIG29` for it
	// (#3536).
	s.SIGPrefixAccepted = interp.No
	s.RedirectsUseEveryTarget = interp.No
	s.KillStatus = interp.KillStatusAnyFailure
	s.SubshellJobTable = interp.SubshellJobsCleared
	s.PrintfEmptyIsNotANumber = interp.No
	s.PrintfAbsentNumberIsAnEmptyOne = interp.No
	s.PrintfStarWithoutOperandIsRefused = interp.No
	// A `*` with no operand left is a zero: `printf '[%.*f]'` is `[0]`.
	s.PrintfStarWithoutOperandIsAbsent = interp.No
	s.PrintfStarComplaintCostsTheStatus = interp.Yes
	s.PrintfNonFiniteIsConverted = interp.Yes
	// No `'` flag: the character is the conversion this shell does not
	// have, and `%'d` is `printf: %': invalid directive` at 2.
	s.PrintfGroupingFlag = interp.No
	// And the radix character, which this shell never takes from the locale at
	// all: measured on macOS 15 under the host's own `de_DE.UTF-8`, `printf
	// '%.4f' 1` is `1.0000` and `printf '%.2f' 1,5` is `printf: 1,5: not
	// completely converted` — the C locale's answer in both directions, which
	// is this shell's answer to every locale question. See
	// interp.Semantics.NumberRadix.
	s.NumberRadix = interp.RadixIsAlwaysThePoint
	s.PrintfGroupingFlagAfterTheWidth = interp.No
	// A `*` beside a width's own digits is refused here too: `printf '%5*d' 4 42`
	// is a conversion character this shell does not have (#2824).
	s.PrintfStarBesideTheFieldDigits = interp.No

	// Refused at INT_MAX itself, as bash is, and with a wording and a
	// status of its own — see Diagnostics. Measured 2026-09-15.
	s.PrintfFieldBeyondAnInt = interp.PrintfFieldRefused

	// The column that splits the two routes: dash refuses the literal
	// `%21474836470s` and wraps the same number arriving through a star —
	// `printf 'A[%*s]B' 21474836470 x` is `A[x         ]B` at 0, the -10 an
	// int32 leaves. Measured 2026-09-15.
	s.PrintfStarBeyondAnInt = interp.PrintfStarWrapsToAnInt
	s.CaseSubjectKeepsThePreviousLine = interp.No
	// unanswered SubstringRangeThirdColonIsABadSubstitution: no substring
	// range at all here, so there is no third segment to refuse.
	// unanswered SubstringEndBehindTheStart: the same absence, one segment
	// earlier — there is no length for an end to be computed from. Measured
	// 2026-09-27, `v=abcdef; echo "${v:1:-9}"` is `Bad substitution` at 2,
	// and so is `${v:1:-2}`, whose end is well inside the value, so the
	// refusal is of the construct and never reaches the bound.
	s.PrintfReportsBadNumber = interp.Yes
	s.PrintfNumberOperand = interp.PrintfNumberLeadingNumber
	s.PrintfIntegerCharConstantAfterBlanks = interp.No
	// Exact, as in bash: `printf '%d' 1000000000000000001` keeps its last
	// digit (#2907).
	// A flag past a field is no flag at all: the prefix ends there and the
	// byte arrives at the scan as the conversion character (#2910).
	// unanswered ArithDivisionByZeroYieldsAValue: the value a division by
	// zero leaves behind is only visible through a `printf` operand, and
	// this shell's printf evaluates no operand -- so the question has no
	// site here. Every other expression abandons the command, here as in
	// the two columns that do evaluate.
	s.PrintfFlagAfterTheField = interp.No
	s.PrintfIntegerOperandGoesThroughTheFloatingType = interp.No
	// C99's three, answering exactly as bash does on every row measured
	// 2026-09-14 — `%a` of 1.5 is `0x1.8p+0` and of 0.1 is
	// `0x1.999999999999ap-4`, the shortest run that names the value.
	s.PrintfC99FloatConversions = interp.Yes
	// No `%n`: `printf '%.10e%n\n' 1 count` is `printf: %n: invalid
	// directive` at 1 in dash 0.5.13 and stores nothing, measured
	// 2026-09-26.
	s.PrintfCountConversion = interp.No
	// unanswered PrintfCountAttribute: no `%n` to reach a name with, and no
	// integer attribute in this shell to leave on one.
	// unanswered PrintfCountOperandTakesASubscript: the directive is refused
	// before an operand is looked at, and this shell has no subscripts to
	// take in any case.
	// unanswered PrintfCountEmptyNameIsIgnored: no `%n` to hand an empty
	// operand to.
	// unanswered PrintfCountBadNameStopsThePass: the refusal here is of the
	// directive rather than of a name, so nothing reaches the question of
	// what a bad name costs.
	// unanswered PrintfCountFrozenNameStopsThePass: and nothing reaches a
	// freeze either.
	s.PrintfHexFloatDefaultIsTwelveDigits = interp.No
	// And a `%a`'s zero fill goes between the `0x` and the digits.
	s.PrintfHexFloatZeroFillPrecedesThePrefix = interp.No
	// unanswered PrintfRefusedOperandKeepsItsLeadingNumber: as in bash — the
	// reading above never evaluates an operand, so no arithmetic failure ever
	// reaches this question, and none reaches
	// PrintfFloatOperandIsEvaluatedTwice either.
	s.PrintfBackslashC = interp.PrintfBackslashCLiteral
	s.PrintfUnfinishedConversionIsAPercent = interp.No
	// No `\x` in a format at all: `printf 'a\x41Z'` is the six characters
	// as written, which is the whole panel's one holdout.
	// unanswered PrintfReportsAMissingHexDigit: there is no `\x` escape here
	// for a digit run to be empty after, so the complaint's site is out of
	// reach. The two columns that do reach it split, and
	// TestPrintfMissingHexDigit pins the pair (#3239).
	s.PrintfHexEscape = interp.PrintfHexEscapeAbsent
	// Nor in a `%b` argument, and neither spelling of the escape character.
	s.PrintfBHexEscape = interp.PrintfHexEscapeAbsent
	// No `\u` or `\U` at either site: `printf 'a\u0041Z'` is the ten
	// characters as written, as it is for this shell's `\x`.
	s.PrintfUnicodeEscape = interp.PrintfUnicodeEscapeAbsent
	s.PrintfBUnicodeEscape = interp.PrintfUnicodeEscapeAbsent
	// Neither spelling in a format either, which makes this the panel's one
	// column with no `\e` anywhere: `printf 'a\eZ'` is `61 5c 65 5a` in
	// 0.5.12 (#3225). XCU gives the format the XSI set and nothing else, so
	// this is the text read as written rather than an omission.
	s.PrintfEscEscape = interp.No
	s.PrintfCapitalEscEscape = interp.No
	// An escape a format does not define keeps its backslash — `printf
	// '[\q][\z][\8][\-]'` is `[\q][\z][\8][\-]` — and a floating
	// conversion's exact half goes to the even neighbor: `printf '%.0f
	// %.0f %.0f' 2.5 4.5 -2.5` is `2 4 -2` and `%.2f` of 0.125 is `0.12`.
	// Measured 2026-09-18 under `LC_ALL=C` from a script file; ksh93 is the
	// one column on the other side of both.
	s.PrintfUnknownEscapeDropsTheBackslash = interp.No
	s.PrintfFloatHalf = interp.PrintfFloatHalfToEven
	s.PrintfBEscEscape = interp.No
	s.PrintfBCapitalEscEscape = interp.No
	// The octal needs no `\0` here, which is the one thing this shell and
	// bash agree on that ksh93 and zsh do not.
	s.PrintfBOctalWithoutZero = interp.Yes
	s.PrintfBStopIsPadded = interp.Yes
	s.PrintfBTakesAField = interp.Yes
	// None: `%ld` is the conversion `l`, which dash does not have.
	s.PrintfLengthModifiers = interp.PrintfLengthModifiersAbsent
	// Bytes in every locale — dash decodes none — and no `l` to ask about:
	// `printf '[%.2s]' αβγ` is `[α]`, dash 0.5.12, 2026-09-16.
	s.PrintfFieldCountsCharacters = interp.No
	s.PrintfLongModifierCountsCharacters = interp.No
	// No `%(fmt)T`: `%(` is a directive this shell does not have.
	s.PidListingFinishesWithAJob = interp.No
	s.PrintfTimeConversion = interp.No
	s.PrintfTimeOperandIsADateString = interp.No
	s.PrintfQuote = interp.PrintfQuoteAbsent
	// C's `#` at a value of nought, which this shell hands straight to the
	// C library: `printf '%#x' 0` is `0`.
	s.PrintfAlternateFormAsksTheValue = interp.Yes
	// And counts it against the width: `printf '%#05x' 7` is `0x007`,
	// five characters, on dash 0.5.12.
	s.PrintfZeroFillCountsTheAlternatePrefix = interp.Yes
	// unanswered BraceFanExpandsEachNameOnItsOwn: dash has no brace
	// expansion, so no word is ever fanned into names and there is nothing
	// for a second name to repeat or to share. `echo {x,y}$(echo TICK >&2;
	// echo z)` writes TICK once on dash 0.5.12 and prints the one word
	// `{x,y}z` — once because there is one name, not because a fan shared.
	//
	// unanswered BraceOutputRereadAsText: dash has no brace expansion, so
	// nothing is ever produced for the word to read again — `echo $var{x,y}`
	// is the one word it was written as.
	//
	// unanswered BraceBodyReadAfterExpansion: dash has no brace expansion,
	// so there is no group whose body could be read early or late —
	// `e=a,b; echo {$e}` is the one word `{a,b}` because the braces are
	// never syntax here, which is a different fact from either reading.
	//
	// unanswered BraceScanReadsProducedText: dash has no brace expansion,
	// so no text is scanned for braces at all — `e='{a,b}'; echo $e` is
	// the one word `{a,b}` on dash 0.5.12 because a brace is never syntax
	// here, written or produced.
	//
	// unanswered BraceFreesProducedGroupSyntax: dash has no brace expansion
	// and no pattern groups either, so neither half of the question can be
	// put to it.
	// unanswered BraceMakesAProducedStarOrBracketText: dash has no brace
	// expansion, so a `{` in a word is an ordinary character and there is no
	// brace to take a produced pattern's match away.
	// unanswered BraceStopsFieldSplitting: dash has no brace expansion, so
	// a `{` is an ordinary character and cannot end anything — `IFS=:;
	// v=a:b; f x{p,q}$v` is `[x{p,q}a] [b]` on dash 0.5.12, split exactly
	// as `f x$v` is.
	//
	// unanswered BraceEmptyAlternativeIsAField: dash has no brace
	// expansion, so no alternative is ever read and none can come to
	// nothing — `f {a,}` is the one field `{a,}` on dash 0.5.12, the word
	// it was written as, which is a different fact from either reading.
	//
	// unanswered BraceRescanEntersFailedGroup: dash has no brace expansion,
	// so there is no scan to resume. `@{x}{a,b}@` is the one word it was
	// written as, and the question of how far past a group that did not
	// expand the scan steps cannot be put to a shell that never steps at
	// all. The nine `BraceRange…` and `BraceCharRange…` axes are unanswered
	// here for the same reason — `{1..}`, `{1..x}` and `{1..2..0}` are all
	// the words they were written as, and a shell that counts no range at
	// all has no reading of one it could not count.
	//
	// The three `$'…'` axes are left unanswered on purpose: dash has no
	// `$'…'` at all — `$'a\tb'` is the six characters it was written as,
	// dollar included — so the grammar refuses the form before any of them
	// can be asked. An answer here would be an invention.
	s.GetoptsAssignmentRestartsWord = interp.Yes
	// A cursor past the word after the last is a fresh one: measured
	// 2026-10-15, `set -- -a -b -c; OPTIND=5; getopts abc o` reads `a` and
	// leaves OPTIND at 2 (#6575).
	s.GetoptsCursorPastTheEnd = interp.GetoptsCursorPastTheEndRestarts
	s.GetoptsNewParametersRestartTheScan = interp.Yes
	// The refused name operand is judged after the scan here too: measured
	// 2026-09-21, `set -- -a; getopts a opt-var` leaves OPTIND at 2, at
	// this shell's own status of 2.
	s.GetoptsRefusedNameStillScans = interp.Yes
	// `kill %1` aims at the job's process group, which a script never has:
	// the monitor is off, the job leads no group, and the send is ESRCH.
	s.KillJobSpecAimsAtTheGroup = interp.Yes
	// A stopped job is left stopped — measured 2026-09-25 through a
	// pseudo-terminal, `kill -0 %1` and `kill -WINCH %1` on a `kill
	// -STOP`ped `sleep` both leaving `ps -o stat=` at `T`, against `kill
	// -CONT %1` at `S` as the control. The axis is reached here only where
	// the spec is not already refused as a process group it cannot find, so
	// in practice this shell answers it and never consults it.
	s.KillJobSpecContinuesAStoppedJob = interp.No
	// dash 0.5.12 sends it: `kill -0 -1` is 0.
	s.KillRefusesTheAllProcessesTarget = interp.No
	// dash has no array literal, so the question cannot be put.
	s.ArrayOperandIsStoredPastAFailedOpen = interp.No
	// dash 0.5.12 reads it as a target behind `-0` (`Illegal number:
	// -`). It does take it behind `-s 0`; that split is by the form the
	// signal was written in and is recorded in the spec rather than here.
	s.KillTakesEndOfOptionsAfterTheSignal = interp.No
	// Measured 2026-09-26 against dash 0.5.12: `kill a b c` is one
	// `Illegal number: a` at 2 and nothing else runs, where
	// `kill 999999 999998` reports both at 1. The two statuses are the
	// tell: a word that is not a number is an argument fault here, and an
	// argument fault ends the builtin.
	s.KillKeepsGoingPastAnOperandThatIsNotAPid = interp.No
	// Nor past a `%` spec that names no job: `kill %99 a` is one line at
	// status 2. Measured 2026-09-26 (#4666).
	s.KillKeepsGoingPastAJobSpecThatNamesNoJob = interp.No
	// The operands are read in the order they were written: `kill a %99` is
	// the complaint about `a` and nothing about the job.
	s.KillReadsJobSpecsBeforeTheOtherOperands = interp.No
	// This shell has only the stopped sentence, and that is measured
	// rather than read off the absence of the other one: with a running
	// job in *front* of a stopped one it still says it has stopped jobs,
	// where a shell reading the table would have reached the running job
	// and had nothing to say. Measured 2026-09-26 on dash 0.5.12 (#4544).
	s.JobsAtExitSentenceFollowsTheTableOrder = interp.No
	// A trim on `$@` runs over the whole list once, not over each field:
	// `set -- aa ab ba` makes `"${@#a}"` into `a ab ba` here and
	// `a b ba` in bash, zsh and ksh93.
	s.OperatorDistributesOverTheFieldList = interp.No
	// And nor does it over `"$*"`: `set -- aa ab ba` makes `"${*#a}"`
	// into `a ab ba` here and in zsh and BusyBox ash, against `a b ba` in
	// bash and ksh93. Measured 2026-09-16. Unanswered until now, so the
	// construct was a refusal in a shell that has it.
	s.OperatorDistributesOverStarSubscript = interp.No
	// OPTIND names the word *after* a cluster from its first letter on, so
	// `-abc` reads `a` with OPTIND already 2. The place inside the word is
	// kept somewhere a script cannot see. bash, ksh93 and zsh all leave
	// OPTIND naming the word until its last letter has been read.
	s.GetoptsCountsTheWordAtItsFirstLetter = interp.Yes
	// Counting a word early is the opposite end of the same question from
	// counting it late, and this shell is at the early end (#3275).
	s.GetoptsCountsTheWordOnTheNextCall = interp.No
	s.GetoptsEndOfOptionsNamesIt = interp.Yes
	// unanswered ProducedIntegerReadsInItsBase: no `typeset`, so no produced integer carries a
	// declared base.
	// A `+`-prefixed word is an operand and ends the scan: measured
	// 2026-09-17 on 0.5.12, `getopts a o +a` is 1 with the name `?`.
	s.GetoptsTakesAPlusPrefixedOption = interp.No
	// A shell function call gets a `getopts` scan of its own here, while
	// OPTIND itself stays the shell's: a helper called twice reads its
	// arguments twice, and `$OPTIND` inside the call is still the caller's
	// number. Measured 2026-09-15 — `g() { while getopts ab o "$@"; do :;
	// done; }` called twice on `-a -b` sees both options both times, where
	// bash 5.3 and ksh93u+ see them once (#2944).
	s.GetoptsFunctionPosition = interp.GetoptsFunctionPositionIsTheCallsOwn
	// unanswered OptindUnsetInACallStaysUnbound: a call's cursor is its own
	// but OPTIND stays the shell's, so the return puts nothing back over it.
	// `#` in an option string is another option letter here. Measured
	// 2026-09-16, dash 0.5.12 (#2947).
	s.GetoptsOptionStringHasANumericType = interp.No
	// OPTERR is an ordinary variable here: measured 2026-09-17 on 0.5.12, a
	// bad option is one line on stderr with it set to 0 as with it set to 1.
	s.GetoptsOptErrSilencesTheComplaint = interp.No
	s.GetoptsClearsOptarg = interp.No
	// But OPTARG is *emptied* rather than unset when the option that was read
	// is one the string has and takes no argument, which `${OPTARG-…}` and
	// `${OPTARG+…}` tell apart — the two spellings a careful script uses to
	// ask whether the option it just read carried a value. zsh agrees here
	// and disagrees on the row above, which is why the two are two axes.
	s.GetoptsEmptiesOptargForAnArgumentlessOption = interp.Yes
	// A freeze on OPTARG stops the builtin: `readonly OPTARG; getopts a: o`
	// is `getopts: OPTARG: is read only` at status 2 with the name unset and
	// OPTIND still at 1 — so the word count had not moved and nothing after
	// the refusal ran. Measured 2026-09-16 on 0.5.12.
	// The last option's argument is still there when the scan runs out, which
	// dash shares with zsh alone — and not with BusyBox ash, which unsets it.
	s.GetoptsUnsetsOptargAtEndOfOptions = interp.No
	// And every clearing this shell does make is an ordinary write a freeze
	// refuses: `OPTARG=P; readonly OPTARG; set -- -z; getopts a:b o` leaves
	// `P` standing and the freeze on.
	s.GetoptsClearingOptargIsARealUnset = interp.No
	s.GetoptsOwnParametersIgnoreAFreeze = interp.No
	s.GetoptsRefusedWriteEndsTheBuiltin = interp.Yes
	// And a freeze on the **name** ends the builtin at 2 either way without
	// ending the script: measured 2026-09-17 on 0.5.12, `readonly N` over
	// `set -- -a v` and over `set -- x`.
	s.GetoptsFrozenNameAtTheEndOfTheOptionsIsFatal = interp.No
	// unanswered GetoptsStoreRefusalLeavesZero: no refused `getopts` store
	// ends the shell here — the two axes above are both No — so there is
	// no number left by one to measure (#6588).
	// unanswered GetoptsTypedValueFailureIsAFreeze: no name here carries a
	// type, so no value can fail to fit one.
	// unanswered ReadTypedValueFailureIsAnAssignmentFailure: no name here carries a type,
	// so no value `read` writes can fail to fit one.
	// unanswered TypedValueFailureGivesUpTheLine: no name here carries a type,
	// so no value can fail to fit one.
	// And so does `read`, on the same reading and with the same status: 2
	// wherever the frozen name stood, where bash answers 1 for the last one
	// (#3208).
	s.ReadRefusedWriteEndsTheBuiltin = interp.Yes
	s.ReadRefusedWriteIsOneOnTheLastName = interp.No
	// The builtin stops; the script does not. `echo reached` on the same
	// line runs, where `readonly x=1; x=2` ends this shell outright.
	s.ReadonlyRefusalInABuiltinIsFatal = interp.No
	// Measured 2026-09-12: `OLDPWD=/nonexistent dash -c 'echo $OLDPWD'` answers
	// the path it was given, and `cd -` then answers `can't cd to` it at 2.
	s.InheritedOldpwd = interp.InheritedOldpwdTaken
	// The one column of the panel with no depth at all: dash 0.5.12 under
	// `env -i` leaves `SHLVL` unset and exports nothing, and a shell it
	// starts counts from one. Not an omission here — see
	// interp.ShellLevelPolicy.
	s.ShellLevel = interp.ShellLevelNotCounted
	// unanswered RangeOperandBackslash: there is no substring range here to
	// hold a backslash, `${x:0:1}` being a bad substitution in dash 0.5.12.
	// unanswered ShellLevelExec: this column has no depth to hand over, so
	// there is no way to ask it what a replacement does with one. Measured
	// 2026-09-18 anyway, for the record: `exec /usr/bin/env` from dash 0.5.12
	// writes no `SHLVL` at all, and an `SHLVL` a script assigned and exported
	// crosses exactly as the script wrote it.
	// What an interrupt from outside does while a foreground program runs.
	// See interp.Semantics.InterruptWaitsForTheProgram (#5416).
	s.InterruptWaitsForTheProgram = interp.InterruptEndsTheShell
	// dash names its starting directory by asking the kernel, whatever it was
	// handed, which is where it parts company with the other ash-derived
	// shell in the panel.
	s.StartupPwdName = interp.StartupPwdNameFromTheKernel
	s.CdWithoutHomeIsAnError = interp.No
	// Nothing is seeded at startup; measured 2026-09-26, `env -u HOME` leaves
	// `$HOME` empty here. See Semantics.StartupFillsAnAbsentHome.
	s.StartupFillsAnAbsentHome = interp.No
	// And whether a removed `HOME` is remembered cannot be measured in this
	// column, because the line above it means a `cd` with no home at all is
	// already a silent 0: both readings answer every row of that axis's table
	// identically here. No is what this package did before the question
	// existed. See Semantics.CdRemembersAHomeThatWasUnset.
	s.CdRemembersAHomeThatWasUnset = interp.No
	s.CdDashPrintsTheDirectory = interp.Yes
	// `cd -` reads the OLDPWD parameter: `cd /; OLDPWD=/usr; cd -` goes to
	// /usr. Measured 2026-10-03.
	s.CdDashFollowsTheShellsOwnRecord = interp.No
	// dash refuses. Measured 2026-09-26 on /bin/dash: with `d` renamed to
	// `e`, `cd .` writes `cd: can't cd to .` and exits 2, and so does `cd s`.
	// Its *children* still run in `e` and its own `pwd -P` still prints `…/e`,
	// because the kernel is holding its directory — it is only `cd` that
	// will not look. See Semantics.CdDestinationIsNotThere.
	s.CdDestinationIsNotThere = interp.CdDestinationNotThereRefuses
	// `cd nosuch/..` is 0 here and in BusyBox ash, and refused in the other
	// four: the `..` is canceled against the component in front of it
	// without either being looked at. See Semantics.CdCancelsADotDot (#4627).
	s.CdCancelsADotDot = interp.CdDotDotCanceledUnseen
	// `cd` pushes nothing, and there is nothing to push onto: measured
	// 2026-09-26, `dirs` is `dirs: not found` here and `set -o` names no
	// option with `pushd` in it, while the same grep finds `errexit`.
	s.CdPushesTheDirectoryItLeaves = interp.No
	s.PrintfAssignsWithV = interp.No
	s.PrintfRejectsUnknownOption = interp.Yes
	// dash has no options here at all, so every letter is refused.
	s.TrapParsesOptions = interp.Yes
	s.TrapPrintsWithP = interp.No
	s.TrapPrintsBareWithConditions = interp.No
	s.TrapPrintsBareWithP = interp.No
	// unanswered TrapBareListingQuotesAPseudoCondition: no bare listing and
	// no pseudo-condition (#8021).
	// unanswered EmptyActionTakesAPseudoTrapAway: no DEBUG or ERR condition
	// to take away (#8021).
	s.TrapListsSignalsWithL = interp.No
	s.TrapOneArgumentIsACondition = interp.Yes
	// A number this kernel delivers that no name in the table covers is a
	// condition here. Measured 2026-09-19 on linux/arm64, dash 0.5.12 in
	// Debian bookworm, the script file `trap 'echo CAUGHT' $1; kill -$1 $$;
	// echo SURVIVED`: 15, 40 and 64 all print CAUGHT then SURVIVED at 0.
	s.TrapTakesASignalNumberItCannotName = interp.Yes
	s.TrapReportsAnUnknownSingleCondition = interp.Yes
	s.TrapSingleUnknownConditionIsUsage = interp.No
	// The sole holdout on the pseudo-conditions: `trap … ERR` is refused
	// with the same words any word that names no signal gets, and DEBUG
	// and RETURN with it. Measured, and the refusal does not end the
	// script — the status is 1 and the next command runs.
	s.TrapHasErrCondition = interp.No
	// An error inside a signal's handler ends the shell, as it does
	// anywhere: measured 2026-10-02, `set -u; trap 'echo T1; : $nope; echo
	// T2' USR1; kill -USR1 $$; echo after` writes T1 and the error and exits
	// 2, and so does `: $((1/0))` in place of the read (#5360).
	s.AHandlersErrorEnds = interp.HandlerErrorEndsTheShell
	// Several handlers waiting together — signals that came while a
	// foreground command ran — run lowest signal number first, whatever
	// order they came in. Measured 2026-10-31; see interp.WaitingHandlerOrder
	// (#7039).
	s.WaitingHandlersRun = interp.WaitingHandlersRunUpTheSignalNumbers
	// And one of them that lost its trap to an earlier one before its turn
	// runs nothing, whether the trap was reset or ignored. Measured
	// 2026-11-01; see interp/waitingtrapgone.go (#7170).
	s.WaitingSignalWithoutItsTrapIsResent = interp.No
	// And one that arrived again while it waited runs once: `kill -USR1 $$
	// $$` is `T after`, as are two `/bin/kill`s 0.2 s apart during one
	// `/bin/sleep`. Measured 2026-11-01; see interp/waitingsignalagain.go
	// (#7166).
	s.WaitingSignalArrivingAgainRunsOnce = interp.Yes
	// And so does `CHLD`, for every child that ended while it waited:
	// `/usr/bin/true | /usr/bin/true` is `C after`. Measured 2026-12-25; see
	// interp/waitingsignalagain.go (#7242).
	s.WaitingChildConditionArrivingAgainRunsOnce = interp.Yes
	// And a `wait` on a job still running comes back on a trapped CHLD with
	// 148, where one on the job that just ended reports its status: `S1 &
	// p=$!; S6 & wait $p` is 0 and `wait` on the second child is 148.
	// Measured 2026-12-26 on /bin/dash (#7714).
	s.ChildConditionEndsAWait = interp.ChildConditionEndsAWaitForAJobStillRunning
	// unanswered ArithStoreRefusalIsAnError: there are no arrays to store an
	// element of.
	// unanswered PrintfQuoteOfNoArgumentIsEmpty: `%q` is `invalid
	// directive` here, so there is no quoting to leave out.
	// unanswered ReadDelimiterIsTheLocalesCharacter: `read -d` is `Illegal
	// option -d`, so there is no delimiter to read whole.
	// unanswered ErrTrapFiresForAnErrorTheShellGaveUpOver: there is no ERR
	// condition to raise.
	// unanswered FailingPipelineWhoseLastElementRanHere: every element of a
	// pipeline is a subshell here and nothing moves one into this shell, so a
	// pipeline is judged once by its status and the question is never put.
	// unanswered ErrTrapRefiresForTheCommandItFiredInside: the axis is how
	// many times one failure fires the ERR trap, and this shell has no ERR
	// trap for it to fire. The question is only reached where a trap with a
	// body exists, which is why the two axes above it are unanswered here
	// too.
	// unanswered ASubshellAsTheLastPipelineElementJudgesItself: the same
	// absence from the other side — the axis is an extra firing of a trap
	// this shell does not have, and its `set -e` half is already the ordinary
	// pipeline judging.
	// A pipeline waits for every element, not only its last: `{ sleep 0.3;
	// echo first >&2; } | :; echo after` writes `first` before `after`.
	// Measured 2026-11-01; see
	// interp.Semantics.PipelineEndsWithItsLastElement (#7169).
	s.PipelineEndsWithItsLastElement = interp.No
	// No implicit `return` for a failure. Measured 2026-09-25 on dash:
	// `f() { false; echo x; }; f; echo "post=$?"; echo done` writes `x`,
	// `post=0` and `done` at 0, and `errexit` is the one name in this
	// shell's seventeen-line `set -o` listing with `err` in it. Answerable
	// rather than absent, unlike the three entries below it: the question is
	// what a failing command does to the call around it, and every shell
	// runs failing commands inside functions.
	s.FailureTakesAnImplicitReturn = interp.No
	// unanswered TimedCommandIsJudged: there is no `time` keyword here.
	// Measured 2026-09-18, `set -e; time false; echo survived` reaches the
	// *external* `/usr/bin/time` and the script stops on its status, which is
	// an answer about a command and not about the construct.
	// And a redirection this shell cannot open is a failure both judges would
	// see, on a compound as on a simple command: measured the same day, `set
	// -e; { echo b; } > /nonexistent/x; printf survived` stops, as it does in
	// bash and zsh.
	s.CompoundRedirectionFailureIsJudged = interp.Yes
	s.TrapHasDebugCondition = interp.No
	// DebugTrapSublists keeps the zero value for the reason the two axes
	// below do: measured 2026-09-25, `trap 'echo T@$LINENO' DEBUG` here is
	// `trap: DEBUG: bad trap` and nothing fires, so there is no list firing
	// to count. The positive control in the same run is an EXIT trap, which
	// this shell sets and runs. The type has no unspecified value — a list
	// fires once or per operand and there is no third thing — so this is a
	// question never put rather than an unanswered axis (#4556).
	// unanswered DebugTrapRunsBeforeTheCommand: whether a firing stands
	// ahead of the command or behind it is a question about a trap the line
	// above says this shell will not set, so nothing here can ever fire one
	// to put the question to. There is no option naming the placement
	// either — the sibling of zsh's `DEBUG_BEFORE_CMD` does not exist here.
	// unanswered DebugTrapFiresOnceTheWordsAreExpanded: no DEBUG trap fires
	// here, for the reason above (#8001).
	// unanswered DebugTrapFiresForEachRedirection: the same (#8019).
	// unanswered DebugTrapFiresForEachPrefixAssignment: the same (#8019).
	// unanswered DebugTrapFiresForEachDeclarationAssignment: the same (#8019).
	// unanswered DebugTrapHeadFiresOnItsExpansion: the same (#8020).
	// No DEBUG condition, so no head to fire one at. Not an unanswered
	// axis — DebugTrapHeads has no unspecified value, because a head
	// either fires or does not and there is no third thing for a
	// dialect to be silent about.
	s.DebugTrapCompoundHeads = interp.DebugTrapHeadsNone
	// Never reached: there is no DEBUG condition.
	s.DebugListLoopHeadKeepsTheLine = interp.No
	// And a pipeline fires nothing either, because there is no condition to
	// fire: `trap … DEBUG` is refused here before a pipeline is reached.
	// The value is the absence of a pipeline rule rather than a reading of
	// one, which is what this shell would want if it ever had the trap.
	s.DebugTrapPipelines = interp.DebugTrapPipelineInEachElement
	s.TrapHasReturnCondition = interp.No
	// A subshell's listing shows only what survived the entry — the ignored
	// signals — in every boundary measured: `(trap)`, `$(trap)`, a pipeline
	// element and a background job all print nothing for a handled trap and
	// `trap -- '' INT` for an ignored one. The POSIX answer, restated here
	// because it was measured rather than assumed. Whether a kept listing
	// includes EXIT is left unanswered: nothing is ever kept to ask it of.
	s.SubshellKeepsTrapListing = interp.No
	s.PipelineElementKeepsTrapListing = interp.No
	// And the element dies of a handled signal it is sent, as the reset
	// says it should. Measured 2026-11-02 (#7327).
	s.PipelineElementKeepsTheTraps = interp.No
	s.ALoneTrapCommandKeepsTrapListing = interp.No
	s.BackgroundJobKeepsTrapListing = interp.No
	s.SubshellHidesInheritedIgnoredTraps = interp.No
	s.UmaskPrintsFourDigits = interp.Yes
	// dash parses no options for `alias`, so `-p` is a name there.
	s.AliasParsesOptions = interp.No
	s.AliasHasPrintOption = interp.No
	// Nor an `-x`, and for the same reason the line above gives: this
	// shell reads no options for `alias` at all, so `alias -x` is a
	// *name* here and the answer is `-x not found`.
	s.AliasHasExportOption = interp.No
	// It reads no options at all, so `-g` and `-s` are names it cannot
	// find rather than kinds it has.
	s.GlobalAliases = interp.No
	s.SuffixAliases = interp.No
	s.AliasListsAsDefinitions = interp.No
	s.AliasRestrictsToRegularKind = interp.No
	s.AliasOperandsCanBePatterns = interp.No
	s.AliasPlusPrintsNamesOnly = interp.No
	s.TypeNamesAnAliasOnlyWhenExpanded = interp.No
	s.AliasReportsNotFound = interp.Yes
	s.UnaliasReportsNotFound = interp.Yes
	s.AliasNotFoundStatusCounts = interp.No
	// A removed alias leaves nothing behind: `unalias h` twice is 0 then
	// 1 here.
	s.AliasRemembersTheNamesItNames = interp.No
	s.AliasOptionEndsTheLookup = interp.No
	// `alias` reads no options here, so `-p` is a *name* — `alias -p nosuch`
	// is two not-found reports at 1 — and there is no letter for an operand
	// to stand behind. See AliasParsesOptions (#3701).
	s.AliasPrintOptionIgnoresItsOperands = interp.No
	// A command word that is exactly `-` is a command name here and is
	// reported as one: `- echo hi` is `command not found` at 127 and the
	// script carries on. zsh is the column that throws the word away (#3236).
	s.UnaliasAllRefusesOperands = interp.No
	s.AliasQuoting = interp.ListingQuoteAlwaysDoubled
	s.AliasListingQuotesTheName = interp.No
	// A bare listing walks the table: by bucket, then by when the name was
	// first defined. Measured 2026-10-03; see the axis.
	s.AliasListingWalksTheTable = interp.Yes
	// `emacs` and `vi` are two options here and not one keymap: `set -o vi;
	// set -o emacs` lists both on. Measured 2026-10-03; see the axis.
	s.EditingModesAreTwoSwitches = interp.Yes
	// `$LINENO` inside a function counts from the function's own line as 1,
	// in every text it reads. Measured 2026-10-03; see the axis.
	s.LinenoCountsTheFunctionsLineAsOne = interp.Yes
	s.TrapQuoting = interp.ListingQuoteAlwaysDoubled
	s.TrapActionIsParsedWhenSet = interp.No
	s.TrapParseFailureNamesWhereItFired = interp.No
	s.SymbolicMaskTakesMoreThanOneOperator = interp.Yes
	s.SymbolicMaskWhoAloneSetsIt = interp.No
	s.SymbolicMaskOmittedWhoHonorsTheMask = interp.No
	s.SymbolicMaskTakesTheSetuidLetter = interp.Yes
	// Both, in silence — this shell sets and prints nothing.
	s.SymbolicMaskTakesAPermissionCopy = interp.Yes
	// And a copy beside permission letters is OR-ed in like any other
	// permission, so `umask 222; umask -S g=wu` is `g=rwx` here where bash
	// answers `g=rx` (#3074). Measured 2026-09-18.
	s.UmaskPermissionCopyBesideLetters = interp.UmaskPermissionCopyContributes
	s.SymbolicMaskTakesTheConditionalExecuteLetter = interp.Yes
	s.SymbolicMaskTakesTheStickyLetter = interp.No
	// No options and no marker: `shift -x`, `shift -1` and `shift --` are all
	// numbers this shell calls illegal, which is the one wording it has here.
	s.ShiftOptionWords = interp.ShiftOptionWordsNone
	s.ShiftDoubleDashEndsOptions = interp.No
	// No marker in front of a numeric operand either: `break -- 1` is
	// `break: Illegal number: --` and the script ends there, which is the
	// same answer this shell gives `shift --`.
	s.NumericOperandDoubleDashEndsOptions = interp.No
	// The count is taken and the rest of the line is not read.
	s.ExtraNumericOperand = interp.ExtraNumericOperandIgnored
	// unanswered ShiftFromTheEndLetter: no `-p`, and no dash word under
	// `shift` is an option here — `shift -p` is an illegal number, which is
	// the same complaint this shell makes about `shift -x`. Measured
	// 2026-09-26 on dash 0.5.13.
	s.ShiftNamesAreArrays = interp.No
	s.ShiftNegativeIsOutOfRange = interp.No
	s.ShiftCountTakesASign = interp.Yes
	s.WaitReadsOptions = interp.Yes
	// Only numbers, `%%`, `%+` and `%-` resolve here: a `%name` is a job
	// that is not there. `wait` complains about it with its own wording and
	// status, and there is no -n and no disown at all.
	// unanswered DisownAlwaysFails: there is no `disown` here to answer for
	// — the builtin is unregistered below — so what its status would report
	// is nobody's to infer. TestDisownIsNotABuiltin pins the absence.
	s.JobSpecsByName = interp.No
	s.WaitReportsAMissingJob = interp.Yes
	// Measured 2026-10-01: a finished job stays in the table until reported: `(exit 4) & sleep 0.3; wait %%` is 4. See Semantics.FinishedJobLeavesTheTable.
	s.FinishedJobLeavesTheTable = interp.No
	// Whether a job builtin writes a finished job's notice first, with the
	// monitor on and no prompt (#6064). See
	// Semantics.FinishedJobIsReportedByAJobBuiltin.
	s.FinishedJobIsReportedByAJobBuiltin = interp.No
	// A file `.` reads from a startup file is numbered from its own first line (#6013). See
	// Semantics.SourcedFileContinuesTheStartupLineCount.
	s.SourcedFileContinuesTheStartupLineCount = interp.No
	// A startup file given up over a fatal error: dash reads `$ENV` only when interactive and leaves 2 there (#6046).
	// See Semantics.StartupFileGivenUpLeavesTheStatusBefore.
	s.StartupFileGivenUpLeavesTheStatusBefore = interp.No
	// A failed expansion in a command's words: dash sets 2 (#6067).
	// See Semantics.FailedExpansionInACommandKeepsAFailingStatus.
	s.FailedExpansionInACommandKeepsAFailingStatus = interp.No
	// A fatal error in an interactive shell's program: dash ends the program under `-i` as without it (#6073).
	// See Semantics.InteractiveProgramErrorWhenInteractive.
	s.InteractiveProgramErrorWhenInteractive = interp.InteractiveProgramErrorEndsTheProgram
	// At a prompt, dash numbers the session (#6074). See Semantics.PromptNumbersEachInputFromOne.
	s.PromptNumbersEachInputFromOne = interp.No
	// A fatal error in `.` or `eval` text: an interactive dash gives up the text (#6057).
	// See Semantics.BorrowedTextErrorWhenInteractiveCostsTheLine.
	s.BorrowedTextErrorWhenInteractiveCostsTheLine = interp.No
	// A fatal error in an interactive shell's startup file: dash gives up the rest of `$ENV`, `${x?word}` included, and draws its prompt (#6009).
	// See Semantics.StartupFileErrorWhenInteractive.
	s.StartupFileErrorWhenInteractive = interp.StartupErrorCostsTheFileWhatever
	// A job started before `set -m`, under a terminal: dash refuses it: `fg: job (null) not created under job control` at 2 (#5927). See
	// Semantics.JobStartedWithoutTheMonitorIsRefused.
	s.JobStartedWithoutTheMonitorIsRefused = interp.Yes
	// Measured 2026-10-01: `e=; set -x; $e` traces the prefix alone. See Semantics.EmptyCommandTrace.
	s.EmptyCommandTrace = interp.EmptyCommandTracesThePrefix
	// Measured 2026-10-01: a builtin's output is held until it returns, so its
	// complaints come first on a stream that carries both. See
	// Semantics.BuiltinOutputHeldUntilItReturns.
	s.BuiltinOutputHeldUntilItReturns = interp.Yes
	// And a job it has already reported stays waitable by its process id.
	s.WaitRemembersAReapedJob = interp.Yes
	// But not one a `jobs` listing reported: 127 there.
	s.WaitRemembersAListedJob = interp.No
	// A bare `wait` keeps every job it reaped for the listing, the `$!` one
	// among them (#7679).
	s.BareWaitKeepsTheLastJobThatEndedBeforeIt = interp.Yes
	// `Terminated: 15` on the reap, which is the same sentence this shell
	// writes for a foreground command a signal ended.
	s.WaitReportsTheSignalThatEndedTheJob = interp.Yes
	s.WaitNextJob = interp.WaitNextJobAbsent
	// Nor `-p`: `wait: Illegal option -p`. Measured 2026-09-13.
	s.WaitPNamesTheFinishedJob = interp.No
	// A trapped signal cuts a `wait` short with 128 plus the signal, and the
	// form that names a job answers the same as the bare one.
	s.WaitForAJobFailsWhenInterrupted = interp.No
	// A trapped signal gives up a waiting `read` at 1. See
	// interp.Semantics.ReadIsAbandonedByATrappedSignal, measured 2026-10-03.
	s.ReadIsAbandonedByATrappedSignal = interp.Yes
	// But only by a signal that lands while it waits: one that comes while
	// input is there to be read leaves a line still arriving to be finished.
	// Measured 2026-10-29; see interp.Semantics.ReadAbandonedWhen.
	s.ReadAbandonedWhen = interp.ReadAbandonedOnlyDuringAWait
	// And the handler of a signal that lands in a read that goes on runs
	// once the read is over. Measured 2026-10-31; see
	// interp.ReadHandlerMoment (#7031).
	s.ReadHandlersRun = interp.ReadHandlersRunAfterTheRead
	// unanswered ReadLeftByAHandlersReturnAssignsWhatArrived: a handler never
	// runs in the middle of a read here, so none can return out of one.
	// A signal another process sends while a command substitution runs has
	// its handler run after the command: `echo Y "$(/bin/kill -INT $$)"
	// "$(echo E >&3)"` writes `E`, `Y` and then `T`. Measured 2026-10-31; see
	// interp.Semantics.HandlersRunAsASubstitutionEnds (#7175).
	s.HandlersRunAsASubstitutionEnds = interp.No
	s.CommandRejectsUnknownOption = interp.Yes
	// Whether `command -v` answers for every name it was given, and what
	// decides the status when it found some of them. See
	// interp.Semantics.CommandReportsEveryOperand for the split.
	s.CommandReportsEveryOperand = interp.No
	s.CommandCountsAMissingOperand = interp.No
	// And whether a `command` reached through an expansion keeps the power
	// to run what it names (#3369).
	s.ExpandedCommandOnlyReports = interp.No
	// What a `command -p` search resolved is **not** remembered here: with
	// an unusable PATH, a `command -p ls` and a plain `ls` after it, the
	// second is 127 in this column and 0 in bash. See
	// interp.Semantics.DefaultPathSearchIsRemembered (#2975).
	s.DefaultPathSearchIsRemembered = interp.No
	// And the word is a boundary around everything it runs: `eval 'export -q;
	// echo INNER'` stops the script and `command eval '…'` reports 2 and
	// carries on, with the same split on `${NOPE?bad}`, a readonly
	// reassignment and an unset name under `set -u`. The first of those is
	// caught here even though this shell reads `${x?word}` as a request to
	// stop elsewhere — ParamErrorIsAnExitRequest is yes and the subshell
	// still prints `alive` behind the word.
	s.FatalErrorEndsAtTheCommandWord = interp.Yes
	// And the word takes a declaration's value refused by a freeze as it
	// takes the rest: `readonly x=0; command readonly x=5; echo after` is
	// `after` at 2, and from a function `in` and 0 (#6962). See
	// interp.Semantics.FrozenOperandRefusalOutlivesTheCommandWord.
	s.FrozenOperandRefusalOutlivesTheCommandWord = interp.No
	// Both string-ordering operators, which this shell has and the three
	// unary additions past the three-word rules it does not: `test -a f`,
	// `test -o errexit` and `test -N f` are all `unexpected operator` here.
	s.TestStringOrder = interp.TestStringOrderBoth
	// A connective with nothing behind it is the connective still, over a
	// right operand that is missing and therefore false. Measured
	// 2026-09-18: `[ x -a ]` is 1 here and `[ x -o ]` is 0, silently and at
	// every length — `[ -z a -a ]`, `[ a = b -a ]` and `[ 1 -eq 1 -a ]` are
	// all 1 — where bash and BusyBox ash refuse all of them. zsh is the only
	// other column that answers, and it answers identically on every shape
	// but one (#2917).
	s.TestTrailingConnectiveTakesAMissingOperand = interp.Yes
	s.GetoptsRejectsUnknownOption = interp.No
	s.ShiftCountIsArithmetic = interp.No
	// A `kill -CHLD` naming the shell runs the handler: this shell has no
	// notion of the condition standing for a child changing state, so the
	// number is taken like any other signal's. Measured 2026-09-26 over a
	// script file, `trap 'echo C' CHLD` / `kill -CHLD $$; echo a` / `echo b`
	// reads `C a b` (#4756).
	s.SelfAimedChildSignalRunsTheTrap = interp.Yes
	// Every child this shell reaped raises the condition, a foreground
	// external command included, rather than a background job alone.
	// Measured 2026-09-27 over script files, `trap 'echo C' CHLD` and then
	// `/bin/echo x`, a pipeline, `v=$(/bin/echo x)` or `( /bin/echo x )`,
	// each followed by `echo a`: every one of them runs the handler (#4780).
	s.ChildConditionCountsEveryReapedChild = interp.Yes
	// And a `WINCH` aimed the same way runs between commands like every other
	// signal. Measured 2026-09-26 over a script file, `trap 'echo W' WINCH` /
	// `kill -WINCH $$; echo a` / `echo b` reads `W a b` (#4755).
	s.SelfAimedWindowChangeWaitsForInputOrAChild = interp.No
	// unanswered ExitTrapFiresWhereTheScriptStopped: the same, one step
	// further in.
	// unanswered SubstringCountsBytes: there is no `${x:offset:length}` here.
	// unanswered ExitTrapFiresPastTheEnd: the axis is the line a trap body
	// counts as having fired on, and it is only asked where a body's lines
	// are numbered from that line at all. Every trap body here counts from
	// its own first line — TrapBodyLine and CommandTrapBodyLine are both
	// left alone — and the one other reader is a body's parse failure being
	// located at the firing line, which is ksh93's alone. Measured 2026-09-22:
	// the shell refuses `trap … DEBUG` outright, so the route bash reaches it
	// by does not exist here either (#4193).
	s.TrapBodyRunsWhatParsed = interp.Yes
	s.ReportsAKilledCommandInACommandSubstitution = interp.Yes
	// The standard's reading, and dash takes it: a substitution's body is a
	// subshell environment with the shell's options in it. Measured
	// 2026-09-15, `set -e; echo "end[$(false; echo no)]"` is `end[]`.
	s.ErrExitEntersACommandSubstitution = interp.Yes
	s.UmaskSetWithSPrints = interp.No
	s.UlimitBlockIsKilobyte = interp.No
	// An empty operand is a limit of nought, silently, and leaves the limit
	// at 0 afterwards (#3064). Measured 2026-09-18.
	s.UlimitEmptyOperandIsZero = interp.Yes
	// And CDPATH is a search beside the ordinary relative lookup, with the
	// fallback POSIX gives it (#2896).
	s.CdpathReplacesTheRelativeLookup = interp.No
	s.UlimitSetsBothLimits = interp.Yes
	s.UlimitTakesHardKeyword = interp.No
	s.UlimitTakesSoftKeyword = interp.No
	s.UlimitOperandIsArithmetic = interp.No
	s.BadOptionToSpecialBuiltinFatal = interp.Yes
	// `alias` is no more special here than POSIX makes it: the complaint is
	// said and the next command runs. Measured with `alias -g x`.
	s.AliasBadOptionFatal = interp.No
	// unanswered AliasNameCheckReachesALookup, AliasInvalidNameFatal: this
	// shell checks no alias name at all, so AliasNameRefusedCharacters is
	// empty and neither question is ever reached. Measured 2026-09-12:
	// `alias 'a b'=echo` is accepted in silence here and the name is listed
	// back, where the two shells that check refuse it (#2413).
	// And so is a redirection that cannot be made, which is POSIX's rule
	// verbatim: `exec 3>/nope/x` stops the script, at 2 like every other
	// fatal error here.
	// The one shell in the panel that will not take a duplication target
	// wider than one digit — `>&10` and `>&08` alike, and `>&$n` once the
	// word has expanded to one. It words it as a syntax error and stops.
	s.MultiDigitDuplicationTargetIsAnError = interp.Yes
	s.RedirectErrorOnSpecialBuiltinFatal = interp.Yes
	// dash refuses the word while parsing — `Syntax error: Bad fd number`,
	// and nothing in the line runs. The grammar takes it here, so the
	// refusal is this axis and the wording is the ordinary one.
	s.GreatAmpTarget = interp.GreatAmpTargetIsADescriptor
	// dash has no move operator: `5-` is a word naming no descriptor and is
	// refused as one, with the same `Bad fd number` sentence and the same 2
	// that `<&qq` gets. Worded as a syntax error and raised at run time —
	// the same text inside `if false; then … fi` runs clean.
	s.FdMove = interp.FdMoveIsNotAnOperator
	// unanswered FdMoveSuffixMustBeWritten: there is no move operator, so
	// no `-` is read as one however it arrived (#6746).
	s.DuplicationTargetError = interp.DuplicationTargetErrorEndsTheShell
	s.LocalOutsideAFunctionIsAnError = interp.Yes
	s.LocalOutsideAFunctionIsFatal = interp.Yes
	// A special builtin's failure is fatal, and a bad name is one — for all
	// three of them.
	s.BadNameToDeclarationFatal = interp.Yes
	s.BadNameToUnsetFatal = interp.Yes
	// `read` is not one of the three, so its bad name is reported at dash's
	// usual 2 and the script carries on.
	// unanswered BadNameToPrintfFatal: `printf` has no `-v` here, so no
	// output operand is ever judged — PrintfAssignsWithV is what stands in
	// front of it, and the option is refused before a name is read.
	s.BadNameToReadFatal = interp.No
	// And `getopts`: measured 2026-09-18, `echo A; getopts x 1bad -x; echo
	// "B st=$?"` writes all three lines here, so the refusal costs the
	// script nothing beyond its own status (#3555).
	s.BadNameToGetoptsFatal = interp.No
	// And so is a readonly name it is asked to remove.
	s.UnsetReadonlyFatal = interp.Yes
	s.DeclarationNameOperands = interp.PlainNamesOnly
	s.UnsetNameOperands = interp.PlainNamesOnly
	s.ReadNameOperands = interp.PlainNamesOnly
	// No prompt operand: `read "v?p"` is `v?p: bad variable name`.
	s.ReadPromptOperand = interp.ReadOperandIsAllName
	// dash reads the line first and refuses afterwards, so the line is gone:
	// `printf 'AAA\nBBB\n' | { read 1bad; cat; }` prints only BBB.
	s.ReadRefusesABadNameBeforeReading = interp.No
	s.ReadJudgesEveryNameBeforeReading = interp.No
	// ReadCountJudgesTheNamesAfterTheFirst is left unanswered: dash's
	// `read` has no count letter — `-n` and `-N` are both `Illegal option`
	// — so nothing here can ask it.
	// unanswered ReadCountFillsTheFirstNameWhole: the same reason.
	// unanswered ReadCountOfZeroIsNoCount: the same reason — `read -n 0 v`
	// is `Illegal option -n` at 2 before anything is read.
	// unanswered ReadCountOfAPipeExecOpenedFindsItsEnd: the same
	// reason, and there is no `-u` either.
	// unanswered ReadCountAtTheEndSticksTheDescriptor: the same reason.
	// unanswered CountedReadEndsItsValueAtANul: the same reason.
	// unanswered CountedReadStopTurnsTheNextNewlineIntoANul: the same reason.
	// unanswered ReadExactCountGivenUpKeepsWhatItTook: the same reason — it
	// is asked only of a `-N` read.
	// unanswered ExportThroughASubscriptedOperandRecordsTheLetter: no
	// arrays and no subscripted operand, so nothing reaches it.
	s.DeclarationTakesASubscript = interp.No
	// No arrays at all, so no subscripted operand is a name to any
	// declaration here either.
	// A fatal refusal takes the operands after it with it: measured
	// 2026-09-07, `export ok1=1 ":" ok2=2` leaves ok1 set and ok2 unset.
	// No arrays and no `read -a`, so neither edge question can be reached.
	// Answered anyway rather than left to refuse: the preset's reading is
	// the ordinary field split, which is this shell's everywhere else.
	s.ReadTrailingWhitespaceEndsAField = interp.No
	s.ReadNoFieldsIsOneEmptyElement = interp.No
	// The whitespace half of IFS is POSIX's three: with `IFS` the vertical
	// tab alone, `a\v\vb` is three fields here and two in bash 5.3 and
	// ksh93.
	s.IFSWhitespaceIsEverySpaceCharacter = interp.No
	// unanswered BareReadTakesTheLineWhole: `read` with no name at all is
	// `read: arg count` at 2 in this shell — ReadRequiresAVariableName above
	// — so no line ever reaches the default name and there is no value for
	// the axis to decide about.
	s.BadNameDeclaresTheOperandsAfterIt = interp.No
	s.BadNameEndsTheDeclaringNotTheAssigning = interp.No
	s.FrozenContainerTakesAnElementLiteral = interp.No
	s.ReadArrayIntoAnElementRefillsTheArray = interp.No
	s.TypesetTakesASubscript = interp.No
	// unanswered UnsetElementEmptiesAnUnwrittenArrayInASubshell: no
	// arrays, so no element for a subshell to remove.
	s.UnsetTakesASubscript = interp.No
	// No arrays at all, so a bracketed `read` operand is a word holding
	// characters a variable name may not hold: measured 2026-09-17,
	// `read 'r[2]' < in.txt` is `read: r[2]: bad variable name` at 2 with
	// nothing stored, and `r[b c]`, `r[]`, `r[@]` and `r[*]` all get that
	// one sentence — the same one the bare `1x` gets.
	//
	// unanswered StoreOperandWholeArraySubscript: the operand is refused as
	// a name before any subscript is read, so there is no whole-array
	// reading to have here.
	// unanswered StoreOperandWholeArraySubscriptOverATable: this shell has
	// no tables either, so the keyed half of that question is one further
	// out of reach again.
	s.StoreOperandTakesASubscript = interp.No
	// unanswered BareElementsInATableLiteralAreEachOneValue,
	// BareElementsInATableLiteralMustPairOff: a keyed literal needs a table
	// to be written over, and this shell has none — measured 2026-09-26,
	// `typeset -A h=(a 1 b)` is `Syntax error: "(" unexpected`, so the
	// parentheses never become a literal at all.
	// unanswered ScalarStoredOverATableIsRefused: the same absence reached
	// from the other side — `h=string` is an ordinary scalar store here
	// because nothing can have made `h` a table first, so there is no name
	// of that kind for a store to be refused over.
	// And `getopts` no more than `read` does: this shell has no arrays
	// (#3555).
	s.GetoptsOperandTakesASubscript = interp.No
	// unanswered BadSubscriptToTestIsSet: neither `-v` nor arrays here, so
	// no subscript of a `test` operand is ever evaluated.
	//
	// unanswered BadSubscriptToUnset: there is no subscript to evaluate here,
	// so the arithmetic the axis is about is never reached. Measured
	// 2026-09-17: `q=1; unset 'q[b c]'` is `unset: q[b c]: bad variable name`
	// and the script ends at 2 — the name is refused one complaint earlier.
	//
	// unanswered BadSubscriptToAnOutputOperand: the same wall one builtin
	// over. `echo Y | read 'q[b c]'` is `read: q[b c]: bad variable name` at
	// 2, so the store that walks the brackets is never reached either.
	//
	// unanswered EmptySubscriptInAnIndexedLiteralIsBad: no array literal.
	// unanswered RefusedPlacementKeepsWhatTheLiteralPlaced: no array literal.
	// unanswered AppendingSubscriptedLiteralStoresFromTheFirstPosition: no array literal.
	// unanswered AppendToAnEmptiedArrayStartsPastTheFirstPosition: no arrays.
	// unanswered EmptyBareElementOfASubscriptedLiteralTakesAPosition: no array literal.
	// unanswered NegativeSubscriptInAnIndexedLiteralIsBad: no array literal.
	// unanswered DeclarationArrayOperandsAreStoredInTurn: no array literal.
	//
	// unanswered OutOfRangeElementToAnOutputOperand: no arrays, so no subscript
	// lands out of range.
	//
	// unanswered OutOfRangeElementToADeclaration: no arrays, and no declaration
	// utility that takes a subscript.
	//
	// unanswered BadSubscriptToADeclaration: and the third site does not
	// exist at all. Measured 2026-09-17: dash has no `declare` or `typeset`
	// (`declare: not found`, 127), and its `readonly` and `export` take a
	// name rather than a subscript — `readonly 'q[b c]'=v` is `readonly:
	// q[b c]: bad variable name` at 2, the same complaint as `unset`.
	//
	// unanswered EmptySubscriptToAnAssignment: no arrays, so `a[]=6` is not
	// an assignment at all here. Measured 2026-09-20: it is a command word,
	// and the shell answers `a[]=6: not found` at 127 with the next line
	// still running.
	//
	// unanswered BadSubscriptEscapesAnArithmeticCommand: there is no
	// `(( ))` grammar here at all — `(( 1 ))` is a subshell running the
	// command `1` — so no subscript ever fails inside one.
	//
	// unanswered FailedExpansionEscapesAnArithmeticCommand: the same wall —
	// no `(( ))` grammar, so no text of one to fail to expand.
	//
	// unanswered FailedExpansionEscapesLet: there is no `let` builtin here.
	//
	// unanswered ValuelessSubscriptedOperand: the same wall, one operand
	// shape over. `readonly 'q[b c]'` with no value is the same `bad
	// variable name` at 2, so there is no subscripted operand here to read
	// the brackets of.
	// A `jobs` listing: which end it starts from, and whether a job that
	// has already ended appears in it at all.
	s.JobsListNewestFirst = interp.Yes
	// And a stopped job keeps the current-job marker, which is a separate
	// question from the order the rows come out in: measured 2026-09-12
	// through a pseudo-terminal, `sleep 40` stopped with ^Z and then
	// `sleep 41 &` lists `[1] + Suspended` before `[2] - Running`. This
	// shell will not resolve `%+` or `%-` at all — both are `No current
	// job` — so the listing is the whole of the evidence here.
	s.StoppedJobTakesTheCurrentJobMarker = interp.Yes
	// A subshell's first job is `[1]` and takes the `+`, measured with
	// `sleep 3 & ( sleep 2 & jobs )` — the answer three of the four columns
	// give, zsh being the one that does not.
	s.SubshellIsAJobInItsOwnTable = interp.No
	s.JobsListFinishedJobs = interp.Yes
	s.EndedJobIsListedAsRunningWithoutTheMonitor = interp.No
	// A job a `wait` reaped — bare or named — stays in the table for the
	// next listing to report, and a listing takes each finished job out as
	// it writes the row, so every row after it is marked against what is
	// left. Measured 2026-10-03 on dash 0.5.12: `false & wait %1; wait %1; jobs`
	// answers 1 twice and then lists `Done(1)`, and `true & true & true &
	// sleep 0.2; jobs` marks all three rows `+`. See the three fields.
	s.BareWaitLeavesJobsForTheListing = interp.Yes
	s.WaitLeavesTheJobForTheListing = interp.Yes
	s.JobsListingForgetsEachRowAsItGoes = interp.Yes
	// No pid in a notice: measured 2026-09-25 on a pseudo-terminal under
	// `dash -i` with `set -m`, `[1] + Done                       sleep 0.2`.
	s.JobNoticeNamesThePID = interp.No

	// `jobs`' letters: POSIX's pair and nothing else. `-r`, `-s`, `-n` and
	// `-x` are all "Illegal option" here, which is why the letter set is a
	// dialect answer rather than one string in the engine.
	s.JobsOptions = "lp"
	// unanswered JobsListsWhatChangedSinceTheLastReport: `jobs -n` is not a
	// letter this shell has — it is not in JobsOptions — so the axis is
	// never consulted here. ksh93 is the one column with the letter, and
	// bash's letter of the same name is a different question that stays
	// unimplemented (#3390).
	// unanswered HangupAtExitNeedsALoginShell, HangupAtExitSkipsStoppedJobs,
	// HangupAtExitPrecedesTheExitTrap, HangupAtExitSkipsJobsStartedWithoutTheMonitor: all three are about what happens once
	// a session has been asked to send SIGHUP to the jobs it is leaving, and
	// this shell has no way to ask. The switch is
	// interp.Runner.SendsHangupToJobsAtExit, which only bash's `shopt -s
	// huponexit` and zsh's `setopt hup` move; with it off the three are
	// never consulted. Measured 2026-09-25 through a pseudo-terminal: a backgrounded `sleep 30` is still
	// running after the interactive shell that started it exits, and nothing
	// is said about it.
	s.JobsPidsOnlyOption = interp.Yes
	s.JobsPidsLetterOutranksTheLongLetter = interp.No

	// Whether a `&` job's command appears in a `jobs` listing.
	s.JobsShowBackgroundCommand = interp.No

	// Whether a backgrounded job is announced to whoever is typing.
	// Whether `export -f` carries a function to a child.
	s.ExportCarriesFunctions = interp.No
	// And whether it has `-n` at all. It does not: measured, dash answers
	// `export: Illegal option -n` and the script ends there, `export` being
	// a special builtin.
	s.ExportTakesTheAttributeOff = interp.No
	s.AnnouncesBackgroundJob = interp.No
	// And nothing with the monitor off either, which is the same answer
	// reached twice: this shell announces neither end of a job in any state
	// (#1738).
	s.AnnouncesBackgroundJobWithoutTheMonitor = interp.No
	// The hole gets refilled: measured 2026-09-12, three jobs with the middle
	// one killed and reaped and then a fourth started, `jobs %2` answers 0 and
	// there is no `%4`. `jobs %2` is 0 *before* the new job as well, so the
	// dead job kept the slot here until something reused it — which is why the
	// probe asks both and not only the second.
	s.NextJobNumberRefillsAHole = interp.Yes
	s.ReportsACommandKilledBySignal = interp.Yes
	s.ReportsAnyKilledPipelineElement = interp.Yes
	s.ChildInterruptEndsTheScript = interp.No
	// An empty operand and an empty HOME are both somewhere here: `cd ""`
	// and `HOME=; cd` say nothing and report 0, staying put.
	s.CdEmptyOperandIsAnError = interp.No
	s.CdEmptyHomeIsAnError = interp.No
	// And everything after the first operand is ignored rather than
	// refused: `cd alpha beta` goes to alpha and says nothing.
	s.CdSubstitutesTheOperands = interp.No
	s.CdSubstitutionPrintsTheDirectory = interp.No
	s.CdRefusesExtraOperands = interp.No
	s.CdRefusesUnknownOption = interp.Yes
	s.CdHasQuietOption = interp.No
	s.CdHasSymlinkFreeOption = interp.No
	s.CdLastPathOptionWins = interp.Yes
	s.BadSetOptionNameFatal = interp.Yes
	// And the letter too: `set -Z; echo one` prints nothing and exits 2.
	s.BadSetOptionLetterFatal = interp.Yes
	// This shell has no POSIX mode — `set -o posix` is `Illegal option -o
	// posix` — so the only door into the core's is argv[0] of `sh`, and it
	// is measured through that one: `sh -c 'set -o zzznosuch; …'` and the
	// same with `set -Z` both stop at 2, exactly as under its own name. The
	// mode moves nothing here, which is the answer written down rather than
	// left to a refusal (#2641).
	s.BadSetOptionNameFatalInPosixMode = interp.Yes
	s.BadSetOptionLetterFatalInPosixMode = interp.Yes
	// As in bash: `set -oe x` is `Illegal option -o x`, and `set -ozzznosuch`
	// with nothing behind it lists the options and then stops at `-z`.
	s.SetOLetterAttachesItsName = interp.No
	// `dash -e -q` is `Illegal option -q` at 2, exactly as `dash -q` is.
	// Measured 2026-10-03.
	s.InvocationLetterRefusedUnderErrexitFails = interp.No
	// unanswered InvocationBareOListsTheOptions: it does list — `dash -o` with
	// standard input on /dev/null writes the table at 0 — but the states the
	// table shows are not the shell's: errexit and noglob read on
	// with none of them asked for, where `dash -c 'set -o'` lists them off.
	// Measured 2026-10-03. Nothing here models a listing of state the shell
	// does not hold, so the front end goes on refusing the bare letter.
	// Measured 2026-09-16: `dash --xtrace -c 'echo ran'` is `dash: 0: Illegal
	// option --`. It does not reach the name at all — the word is two dashes
	// and a tail, and the tail is never read.
	s.LongOptionNamesASetOption = interp.No
	// unanswered LongOptionNameIgnoresHyphens: the fold is a rule of the
	// `--name` spelling, and the axis above says this shell has no such
	// spelling. There is no site here to put the question to.
	// An option name is read exactly as it is written here. Measured
	// 2026-09-18 on dash 0.5.12: `set -o err-exit` and `set -o noerrexit` are
	// each `set: Illegal option -o <word>` at 2 (#3155, #3254).
	s.OptionNamespaceIgnoresSeparators = interp.No
	s.OptionNamespaceTakesANoPrefix = interp.No
	// unanswered LongOptionValueIsANumber: the `=value` it reads rides on a
	// `--name` option word, and the axis above says this shell has no such
	// word. There is no site here to put the question to.
	// And it takes the next word whatever it looks like: `set -o -e` is
	// `Illegal option -o -e` at 2, with the dash word refused as the name.
	s.SetODeclinesADashWord = interp.No
	s.SetListsOptionsOnceAtTheEnd = interp.No
	// A bare `-` turns `-x` and `-v` off here, and a bare `+` is consumed with no effect (#2699).
	s.BareOptionWord = interp.BareDashClearsTraceAndVerbose
	// And it applies as it goes: `command set -e -Z` leaves errexit **on**,
	// which is why the unguarded `set -e -Z` ends the script — errexit was
	// already in force when the refusal failed the builtin.
	s.SetValidatesOptionLettersFirst = interp.No
	s.BadSetOptionNameAtInvocationExitsZero = interp.No
	// dash has no `[[ ]]` to ask it in; answered so that a shell built from
	// this preset with the construct turned back on is not left refusing.
	s.UnknownConditionOptionIsAStatus = interp.No
	// unanswered RegexMatchSurvivesAFailedMatch,
	// RegexMatchOmitsGroupsThatDidNotMatch,
	// PatternMatchWritesTheMatchRecord: there is no `=~` here to
	// evaluate, and nothing names a record for one to fill, so neither
	// question can be put, and no pattern match has one to write. The line above is the same absence at the
	// construct that would hold the operator.
	s.ReturnOutsideAFunctionIsRefused = interp.No
	s.InterruptEndsAtAKeywordCallItsCallerHandles = interp.No
	s.TrapInASubshellCatchesForTheShell = interp.No
	s.StartAnchoredSearchingSuffixTrimIsLongest = interp.No
	s.SetMInAForkedBodyTurnsOnJobControl = interp.No
	s.BuiltinOutputGoesThroughAStdioBuffer = interp.No
	s.ForkedSimpleCommandSkipsItsExitTrap = interp.No
	s.BackgroundAndOrListSkipsItsExitTrap = interp.No
	s.AJobsTailCallFollowsIntoAParenFunction = interp.Yes
	s.ExitTrapInsideACallSeesTheScriptsParameters = interp.Yes
	s.SetTestReadsAScalarAsElementZero = interp.No
	s.ExpansionStoreToTheWholeArrayIsRefused = interp.No
	// unanswered ExpansionStoreToTheWholeTable: there are no tables, so no
	// whole-table store is ever reached (#7549).
	// unanswered AFiredWholeArrayStoreYieldsTheList: there are no arrays, so
	// no whole-array store is ever reached (#7606).
	s.BackgroundJobListsItsInterruptIgnores = interp.No
	s.BackgroundBodyExecsPastAHandlerItSet = interp.No
	s.ReportsAKilledCommandSubstitution = interp.Yes
	s.APipelineElementExecsItsTail = interp.No
	s.AJobsForkRunsACompoundsTailAsAChild = interp.No
	s.StatusSkipsTheCommandsOwnSubstitutions = interp.Yes // #7573
	s.StatusSkipsASubstitutionItsSignalEnded = interp.No
	s.HandlersForASubstitutionsOwnSignalRunAsItEnds = interp.No
	s.HandlerForASubstitutionsOwnSignalInACompoundsWordWaitsForACommand = interp.No
	s.HandlerHeldPastASubstitutionIsLostToASubshell = interp.No
	s.SubshellThatStartedAChildKeepsOnlyItsLastArrival = interp.No
	s.SubshellEndsWhereAnArrivalInterruptsItsSleep = interp.No
	s.SubstitutionForksWhereItsBodyRedirectsItsOutput = interp.No
	s.HandlersRunWhileASubstitutionsBodyRuns = interp.No
	s.WaitIsQuietForADeathAForegroundReapSaw = interp.Yes
	s.WaitIsQuietForADeathASubshellsReapSaw = interp.Yes // #7503
	s.BackgroundBodyExecsPastAnIgnoreItSet = interp.BodyExecsPastAnIgnoreItSetAlways
	s.SubshellPassesAnInheritedIgnoreOn = interp.Yes // #7088
	s.FailingReturnIsJudgedInItsFrame = interp.Yes   // #7083
	// `break` with no loop around it is ignored here, silently: measured,
	// `echo t; break; echo after` prints both and ends at 0, with no
	// wording to go with it.
	s.LoopControlOutsideALoopIsFatal = interp.No
	// The count is read first: `break abc` with no loop around it is
	// `break: Illegal number: abc` and the script ends, where this shell
	// has nothing at all to say about the place.
	s.LoopControlPlaceIsJudgedBeforeTheCount = interp.No
	// A call is a boundary and a subshell is not, which is the pairing that
	// makes these two fields rather than one: `f(){ break; }` called from a
	// loop leaves the loop running, and `( break )` inside one leaves only
	// the subshell. Silently in both cases — the complaint is
	// LoopControlOutsideALoop's, and this shell writes none.
	s.FunctionCallIsALoopControlBoundary = interp.Yes
	s.SubshellIsALoopControlBoundary = interp.No
	// A startup file is a sourced script, so a `return` in one is accepted
	// everywhere — the split is only over what its argument does, and this
	// shell keeps it: measured through a pty, an rc of `return 3` and one
	// of `false; return 3` both leave `$?` as 3 at the first prompt, where
	// bash leaves 0 and 1. A `return` with no argument means the last
	// command's status here as everywhere.
	s.StartupFileReturnCarriesItsArgument = interp.Yes
	// A startup file that runs no command keeps the status before it: measured,
	// an empty `$ENV` after a `.profile` of `false` leaves 1 for `dash -l -i -c`
	// (#5883).
	s.StartupFileThatRunsNothingLeavesZero = interp.No
	s.LoneDashIsAnOption = interp.No
	// `-t`'s operand is a number this shell could not read rather than an
	// expression it evaluated: measured in dash 0.5.12, `x=0; [ -t x ]`
	// leaves `x=0` and complains `[: Illegal number: x` at 2, and the script
	// runs on (#5058).
	s.TerminalTestOperandIsArithmetic = interp.No
	// And a lone `+` is a name to `export` and `readonly` here as well —
	// measured 2026-09-12, `export +` is `export: +: bad variable name` at
	// 2. There is no `typeset` in this shell for the other half of the
	// question, so only this field is answered.
	s.SignAloneIsAnOptionWordToExport = interp.No
	s.UnsetFunctionChecksTheName = interp.No
	s.UnsetFunctionReportsMissing = interp.No
	s.UnsetReachesTheFunctionTable = interp.No

	// Whether a redirection target is expanded as an ordinary word.
	s.RedirectTargetIsAnOrdinaryWord = interp.No
	// And no pathname expansion: POSIX's rule, followed here. `cat <
	// only-*.txt` is `cannot open only-*.txt: No such file` at 2 with the
	// match sitting there, and the output side creates a file by that name
	// (#3207).
	s.RedirectTargetTakesPathnameExpansion = interp.No

	// Whether `type --` ends the options.
	// `type .` is `. is a special shell builtin` in dash 0.5.12, and `type
	// echo` is a plain one.
	// dash 0.5.12 ends the script from inside `( … )`, printing `start` and
	// exiting 2 where ksh93 carries on (#3274). The POSIX preset answers the
	// same way and this says so out loud, because an answer inherited in
	// silence is how six axes came to hold dash's value for another shell.
	s.SubstitutionParseErrorEscapesASubshell = interp.Yes
	// And from a here-document body: measured 2026-09-17 on dash 0.5.12,
	// `cat <<END` over a body holding `$(echo hi; for)` prints `start` and
	// exits 2, where bash 5.3.20 and ksh93u+ carry the script on (#3318).
	s.SubstitutionParseFailureInAHeredocBodyEndsTheShell = interp.Yes
	// The status is the refusal's own here. Measured 2026-09-17, the
	// substitution at the top level of a script, inside a file `.` read and
	// inside an `eval` argument all exit 2 — the column that says bash's 1 is
	// the borrowed route's doing rather than a different reading of the
	// failure (#3319).
	s.SubstitutionParseFailureCarriesTheFatalStatus = interp.No
	s.TypeDistinguishesSpecialBuiltins = interp.Yes
	// And `local` is on that side here, which POSIX's list does not have at
	// all. Measured 2026-09-16 against both builds — Apple's dash-16 and
	// 0.5.12 in `debian:stable-slim`, which agree line for line: `type
	// local` is `local is a special shell builtin` where `type echo` is
	// plain; `local qq` outside a function ends the script at 2; and inside
	// one, `LV=1 local x` leaves LV at 1 where `CV=1 command true` leaves CV
	// unset. The fatality was already right here and reached from somewhere
	// else, which is exactly the drift a membership closes (#3290).
	s.SpecialBuiltinsBeyondPosix = "local"
	s.TypePrintsFunctionBody = interp.No
	s.TypeEndsOptionsWithDashDash = interp.No
	// `type -t f` looks `-t` up as a name and answers `f` after it —
	// `-t: not found` and 127, measured on dash 0.5.12 2026-10-03.
	s.TypeLeadingDashWordAsksForTheBareAnswer = interp.No

	// `local` reads no options at all here — `local -r x` declares a
	// variable named `-r` and then refuses it as the bad name it is — so
	// LocalOptions stays empty. A bare `local` writes nothing, and a bare
	// `set` lists the variables alone, every value single-quoted with an
	// embedded quote doubled out: `'quo'"'"'te'`.
	// `local -` is the one operand this shell's `local` reads as something
	// other than a name, and it reads it even though the builtin takes no
	// option letters at all: measured 2026-09-15, `f() { local -; set -f; };
	// f; echo $-` comes back without the letter.
	s.LocalDashSavesTheShellOptions = interp.Yes
	s.BareLocalListing = interp.BareLocalListsNothing
	// unanswered LocalListingIsTheRunningCallsOwn: there are no option
	// letters here, so `-p` is a name rather than a listing and the question
	// of whose names such a listing writes is never put. Measured
	// 2026-09-21: `f() { local -p x; }; f` is ``local: -p: bad variable
	// name`` at 2, which is the name check answering and not a listing.
	s.SetListing = interp.SetListingAssignments
	s.SetListingQuoting = interp.ListingQuoteAlwaysDoubled
	// And a bad name carrying a value is taken in silence and refused when
	// the function returns, fatally: measured 2026-10-03, `f() { local
	// 1x=5; echo in=$?; }; f; echo st=$?` writes `in=0`, then `1x: bad
	// variable name`, and ends at 2. See
	// Semantics.LocalBadNameWithAValueFailsAtReturn.
	s.LocalBadNameWithAValueFailsAtReturn = interp.Yes
	// A descriptor number the process cannot hold is not checked here: with
	// `ulimit -n 6`, `exec 8>f` reports success and the descriptor is
	// unusable afterwards, where bash and ksh93 hand the kernel's refusal
	// back. Unreachable for a two-digit number, which this shell does not
	// read as one at all.
	s.FdNumberBoundedByOpenFileLimit = interp.No
	// No descriptor-number ceiling of this shell's own (#3210), and no `-t`
	// on `read` at all, so nothing here reads one as an expression (#3209).
	// The `-v` echo writes a file's last line as it was read (#3130).
	s.DescriptorNumberCeiling = interp.NoDescriptorNumberCeiling
	s.VerboseEchoAddsAMissingNewline = interp.No
	s.ReadTimeoutOperandIsArithmetic = interp.No

	return s
}

// Diagnostics is how dash reports failure.
//
//nolint:funlen // data table: one entry per measured fact, so the length is the table's
func Diagnostics() interp.Diagnostics {
	return interp.Diagnostics{
		// An assignment written in front of a command is traced on the
		// command's own line, exactly as the script spells it: `+ A=3 f zz`,
		// where bash writes two lines and ksh93 writes the command first.
		TracePrefixAssignment: interp.TracePrefixOnTheCommandLine,
		// This shell names the text a failure came out of in a *run-time*
		// diagnostic and not only in a parse failure, which is the panel's
		// fourth answer to that question and the only one the placement enum
		// below has to be asked for: `./s.sh: 3: ./p.sh: NOPE: parameter not
		// set` for a sourced file, and `./e.sh: 3: eval: …` for text `eval`
		// is running. EvalNaming and SourceFileNaming are left at their zero
		// value, SourceAfterLocation, which is where this shell puts it and
		// is already what its parse failures use (#1128).
		BorrowedTextIsNamedAtRunTime: true,
		// A duplication target wider than one digit is refused before the
		// descriptor is looked at, and worded as a syntax error even though
		// the parse succeeded — no number, no file, one sentence.
		MultiDigitDuplicationTarget: "Syntax error: Bad fd number",
		// And a target that is not a number at all gets the same sentence,
		// again with the parse already over: `echo A; echo hi >&qq` prints
		// `A` first and then this, and exits 2 without running what follows.
		// Neither the word nor the number appears in it.
		DuplicationTargetIsNotADescriptor: "Syntax error: Bad fd number",

		TypeKeyword:  "%[1]s is a shell keyword",
		TypeFunction: "%[1]s is a shell function",
		// And the third sentence for an external, once the name is in the
		// command hash: measured 2026-09-18, `type ls` is `ls is /bin/ls`
		// on a first lookup and `ls is a tracked alias for /bin/ls` after an
		// `ls` has run. The same words ksh93 writes, and a different
		// question: there they are the *first* answer, keyed on the slash
		// rather than on the table (#3579).
		TypeHashedExternal: "%[1]s is a tracked alias for %[2]s",
		// `a is an alias for echo hi`, body raw.
		TypeAlias:     "%[1]s is an alias for %[2]s",
		CommandVAlias: "alias %[1]s=%[2]s",
		// No shell name and no location in front of it, alone among the
		// messages dash prints.
		TypeNotFound:           "%[1]s: not found",
		TypeNotFoundUnprefixed: true,
		// And on standard output, where the sentences about the names it
		// *could* account for go. dash has no option letters on `type` at
		// all, so `type -t f cd if ls` reads every word as a name and prints
		// five lines — two misses and three answers — in one stream, in
		// order. Measured: `type nope 1>/dev/null` prints nothing.
		TypeNotFoundOnStdout: true,
		// `command -V` says it the same way, shell's name and all.
		CommandVNotFound: "%[1]s: not found",
		// And a missing *command*'s status rather than a plain failure.
		TypeNotFoundStatus: 127,
		// `[1] + ` — a space each side of the marker — then a 27-wide state.
		// The command column is empty for a `&` job because dash kept no
		// text for one, which JobKeepsBackgroundCommand answers; a job dash
		// stopped itself does print its command here.
		JobLine: "[%[1]d] %[2]s %-27[3]s%[4]s",
		// `jobs -l`: the process id after the marker, and the state column
		// narrowed by exactly what the id took — dash is the one shell in
		// the panel that keeps the command column where it was. The 21 is
		// the measured width for a five-digit id; nothing sees the
		// difference, because dash's command column is empty for a `&` job
		// and what moves is trailing whitespace.
		JobLineLong: "[%[1]d] %[2]s %[3]d %-21[4]s%[5]s",
		// The words and nothing else — no process id, no command, and alone
		// among this shell's messages, no name and no line in front of it.
		KilledCommandNotice: "%[2]s",
		// The operator is part of the sentence here: this shell writes `-o`
		// whichever way it was asked.
		ParamNullOrNotSet:    "parameter not set or null",
		SetInvalidOptionName: "set: Illegal option -o %[1]s",
		// The sign is part of the sentence for the same reason `-o` is:
		// this shell writes `-q` for `set +q` as well as for `set -q`, so
		// the wording takes the bare letter and spells the dash itself.
		SetInvalidOptionLetter: "set: Illegal option -%[2]s",
		// A `--word` this front end could not place, and the one sentence in
		// the panel that names no word: measured 2026-09-16, `dash --badopt`,
		// `dash --xyz`, `dash --a` and `dash --login=x` each write exactly
		// `<shell>: 0: Illegal option --` at status 2 — the two dashes and
		// nothing after them. So the format has no verb in it and Wording
		// passes it through, and the `0:` is this shell's own unread-line
		// prefix rather than part of the sentence.
		InvocationBadLongOption: "Illegal option --",
		// Both 2, and both written down: see bash's pair for why a shell
		// that answers the two spellings alike still says so (#2629).
		SetInvalidOptionNameStatus:   2,
		SetInvalidOptionLetterStatus: 2,
		UnimplementedOptionLetters: map[string]string{
			// `set` letters dash has and this shell does not: -b job
			// notices, -i interactive, and the three about its line editor
			// and end-of-file — -E emacs, -V vi, -I ignoreeof. Measured
			// 2026-09-05 by asking dash for every letter of the alphabet in
			// both cases and both signs.
			//
			// `s` was the sixth and is gone: the letter abbreviates the
			// `stdin` name this dialect already lists, so it is declared in
			// the letter table Apply installs and moves the same state the
			// name moves (#3411). `b`, `E`, `I` and `V` went the same way on
			// 2026-10-03: each abbreviates a name this dialect lists —
			// notify, emacs, ignoreeof, vi — and is in `$-` when on.
			"set": "i",
		},
		// Said whichever spelling asked, so the verb goes unused; status 0,
		// the field's default, is what makes it a remark rather than an
		// error.
		MonitorDenied: "set: can't access tty; job control turned off",
		// The same sentence without `set: ` in front of it, because nothing
		// asked: this one is the shell's own decision at startup rather than a
		// builtin refusing. It is located, like every other dash diagnostic —
		// `<name>: 0: …`, at the line it has not reached yet, which
		// InvocationNamesTheUnreadLine already spells.
		NoJobControlAtStartup: "can't access tty; job control turned off",
		// And it names the script it was handed rather than itself, which is
		// `$0` — measured, `-i script.sh` writes the script's path here and
		// `-i -c` and `-i -s` write dash's own. bash writes its own name on
		// all three.
		NoJobControlAtStartupNamesTheScript: true,
		// Backticks alone: this shell numbers a `$( … )` body from the file
		// like the other three, and a backquoted one from one.
		BackquotedSubstitutionRestartsLines: true,
		KilledCommandNoticeUnprefixed:       true,
		JobRunning:                          "Running",
		// dash names the signal that stopped it rather than calling it
		// stopped: `Suspended: 18`, where 18 is SIGTSTP.
		JobStopped: "Suspended: %[1]d",
		// ^Z prints the listing's own row, straight after the `^Z` the
		// terminal echoed — no newline of its own, which is where dash and
		// ksh93 part company with bash and zsh. Measured through a
		// pseudo-terminal on 2026-09-05.
		//
		// `fg` names the command alone, which is the empty default; `bg`
		// prints the job number and the command, with no marker and no `&`.
		JobResumedInBackground: "[%[1]d] %[3]s",
		JobDone:                "Done",
		JobExited:              "Done(%[1]d)",
		Location:               interp.LocationColonLine,
		// A parse failure in `$ENV` names the shell and the file's line,
		// as everything said from inside it does: `dash: 3: Syntax error:
		// ")" unexpected` (#5869).
		StartupParseFailureNamesTheShell: true,
		// The one shell in the panel that tells neither failure from the
		// other: a script operand that is missing and one that will not open
		// share a wording and a status, and the status is the 2 it gives a
		// usage error rather than the 127 or 126 the other three reach for.
		// The reason is its own — `No such file`, from FileNotFound — and it
		// writes the line it has not reached yet, `<shell>: 0: cannot open …`,
		// which nothing else in the panel does.
		ScriptNotFound:               "cannot open %[1]s: %[2]s",
		ScriptNotFoundStatus:         2,
		ScriptNotReadableStatus:      2,
		InvocationNamesTheUnreadLine: true,
		// dash names what it wanted instead, and calls the token by its
		// class rather than by name.
		// A bad digit is not a diagnosis dash reaches at all: the literal
		// simply ends there and what follows is left over, so `08`, `09`,
		// `0778` and `0x1z` are all "expecting EOF" — the same sentence it
		// gives $((1 2)). Ours calls it a digit too great for its base and
		// dash words that as the leftovers it would have seen.
		DigitTooGreatForBase:   "expecting EOF",
		ArithOperandExpected:   "expecting primary",
		ArithOperatorExpected:  "expecting EOF",
		ArithMissingCloseParen: "expecting ')'",
		SyntaxUnexpected:       "Syntax error: \"%[1]s\" unexpected",
		SyntaxUnexpectedWord:   "Syntax error: word unexpected",
		// And the newline is unquoted with it — `newline unexpected` beside
		// `";;" unexpected` — and blamed on the line it ends (#1364).
		// A line typed at a prompt is numbered by the session: the second
		// line typed is line 2, for a parse failure and for a command that
		// was not found alike (#2022).
		PromptCountsTheSessionsLines:     true,
		SyntaxUnexpectedNewline:          "Syntax error: newline unexpected",
		UnexpectedNewlineIsOnTheNextLine: true,
		SyntaxExpecting:                  " (expecting \"%[1]s\")",
		SyntaxExpectingClass:             " (expecting %[1]s)",
		// dash does not name the token when it is a redirection operator.
		SyntaxRedirectUnexpected:    "Syntax error: redirection unexpected",
		ForName:                     "Syntax error: Bad for loop variable",
		Unterminated:                "Syntax error: end of file unexpected (expecting \"%[4]s\")",
		UnterminatedExpectingAClass: "Syntax error: end of file unexpected (expecting %[4]s)",
		// With nothing open there is nothing it could have been expecting,
		// and the parenthetical goes rather than standing empty.
		UnterminatedNoConstruct: "Syntax error: end of file unexpected",
		UnmatchedQuote:          "Syntax error: Unterminated quoted string",
		UnmatchedBackquote:      "Syntax error: EOF in backquote substitution",
		// A body this shell refused replaces the sentence above rather than
		// standing beside it, exactly as in bash. Measured 2026-09-22,
		// dash 0.5.12 under `-c`, each body written closed and unclosed:
		// `v=$(esac)` and `v=$(esac` both answer `"esac" unexpected`, where
		// `v=$(echo hi` with no closer is the end-of-file sentence — which
		// is the same discriminator bash draws. See
		// UnterminatedSubstitutionIsItsBodysRefusal.
		UnterminatedSubstitutionIsItsBodysRefusal: true,
		UnmatchedCmdSubst:                         "Syntax error: end of file unexpected (expecting \")\")",
		UnmatchedBraceSubst:                       "Syntax error: Missing '}'",
		// `echo ${x` with the input running out at the newline after the
		// name is a line earlier here than `echo ${ echo hi` is, although
		// this shell has no command form and reads both as an ordinary
		// expansion. See UnmatchedBraceSubstDropsTheNameNewline for the
		// rows (#2232).
		UnmatchedBraceSubstDropsTheNameNewline: true,
		// This shell names the two characters that never came rather than
		// the one the other dialect echoes, so the closer is written in
		// rather than taken from the construct. It has no `$[` at all —
		// `echo $[1+2` runs and prints the text — so there is one spelling
		// to word here and not two.
		UnmatchedArithSubst: "Syntax error: Missing '))'",
		SyntaxError:         "Syntax error: %[1]s",
		BadSubstitution:     "Bad substitution",
		// The bare name and the shell's own sentence for a name nothing may
		// be assigned to: `${@:=w}` with no parameters is `@: bad variable
		// name`, and `${1:=w}` is `1: bad variable name`. It exits 2 where
		// the others exit 1, which FatalErrorStatusIsOne already answers
		// (#1541).
		AssignThroughExpansionBadName: "%[1]s: bad variable name",
		// The builtin in front, which its plain form does not have.
		ReadonlyVariableInDeclaration: "%[2]s: %[1]s: is read only",
		// And `local`, the third and last declaration this shell has:
		// measured 2026-09-07, `readonly x=1; f() { local x=2; }; f` is
		// `local: x: is read only`. It names all three of them, where bash
		// names only the two POSIX has not got (#1168).
		// And `getopts`, which names itself for a refused write to OPTARG,
		// to OPTIND or to the name it was given: measured 2026-09-16,
		// `readonly OPTARG; getopts a: o` is `getopts: OPTARG: is read
		// only`. It is the one entry here that is not a declaration utility,
		// which is the point — a builtin filling in its own output parameter
		// reports like one.
		// And `read`, which names itself the same way: measured 2026-09-16,
		// `a=A; readonly a; printf 'x\n' | read a` is `read: a: is read
		// only`.
		ReadonlyRefusalNamesBuiltin: map[string]bool{
			"export": true, "readonly": true, "local": true, "getopts": true,
			"read": true,
		},
		ReadonlyVariable: "%s: is read only",
		UnsetReadonly:    "unset: %s: is read only",
		// The one name this shell refuses to unset without being readonly is
		// OPTIND, and the sentence names no name at all: it is the number
		// check meeting an empty value. See Apply.
		UnsetRefused:  "unset: Illegal number: ",
		InvalidNumber: "Illegal number: %s",
		// A conditional with no `:` says which byte it wanted; a missing
		// value is the ordinary `expecting primary`, so ArithConditionalValue
		// stays empty.
		ArithConditionalColon: "expecting ':'",
		NumericArgument:       "%[1]s: Illegal number: %[2]s",
		ArithError:            "arithmetic expression: %[2]s: \"%[1]s\"",
		FileNotFound:          "No such file",
		TestNamesFirstOperand: true,
		// 2 rather than the 1 the other three report, for a read and a write
		// alike. Not fatal — the script carries on — so this is a different
		// question from FatalErrorStatusIsOne, which is about a failure that
		// ends the shell.
		RedirectFailureStatus: 2,
		// A verb, and a different one for each direction.
		CannotOpen:   "cannot open %[1]s: %[2]s",
		CannotCreate: "cannot create %[1]s: %[2]s",
		// Under `set -C` a target that is not a regular file is opened
		// rather than created — the file is already there — and dash is the
		// one shell whose verb follows: `cannot open d: Is a directory` with
		// the option on, `cannot create d: Is a directory` with it off,
		// measured 2026-09-10 against dash 0.5.12.
		NoclobberFallbackIsAnOpen: true,
		// The name twice — `dash: 1: echo: echo: I/O error` — and its own
		// fixed reason whatever the errno was, so the format never mentions
		// %[2]s. Measured on echo, printf, pwd and type: the doubling is the
		// builtin's, not the location's.
		BuiltinWriteError: "%[1]s: %[1]s: I/O error",
		// Its own text for ENOENT, and a different one each way: a read that
		// finds nothing is "No such file", a write that cannot make one is
		// "Directory nonexistent". The OS says "No such file or directory"
		// for both.
		DirectoryNotFound: "Directory nonexistent",
		ShiftTooMany:      "shift: can't shift that many",
		SyntaxErrorStatus: 2,
		// dash ends the script rather than reporting a status here, so only the
		// wording speaks — and it uses two, where the other three use one.
		//
		// The reason verb goes unused in the first: dash truncates strerror's
		// "No such file or directory" to "No such file" for this message
		// alone, so the text is spelled out rather than taken from the error.
		// An indexed format may ignore an argument, which is what makes that
		// safe.
		DotCannotOpen: ".: cannot open %[1]s: No such file",
		DotNotFound:   ".: %[1]s: not found",
		// A command word names no builtin; `exec` names itself.
		CannotExecute:     "%[1]s: %[2]s",
		ExecCannotExecute: "exec: %[1]s: %[2]s",
		ExecNotFound:      "exec: %[1]s: not found",
		// One message for either operator position.
		// dash names no pid at all, and prints a blank line after the one
		// message it has for a target — measured rather than assumed, because
		// an invisible trailing newline is exactly what a golden record is for.
		// No reason at all, so `cd` onto a file and `cd` onto nothing read
		// identically here — the one shell whose message cannot tell you
		// which it was.
		GetoptsBadOption:       "Illegal option -%[1]s",
		GetoptsMissingArgument: "No arg for -%[1]s option",
		// Nothing in front of it at all — the only diagnostic in the panel
		// that names neither the shell nor a line.
		GetoptsUnprefixed: true,
		// The usage line does carry a location, unlike the two above, and it
		// opens with a capital where bash's is lower case. Measured
		// 2026-09-14: `<script>: 1: getopts: Usage: getopts optstring var
		// [arg]`, the same `var` BusyBox ash writes (#2801).
		BuiltinUsage: map[string]string{
			"getopts": "getopts: Usage: getopts optstring var [arg]",
		},
		CdCannotChange:         "cd: can't cd to %[1]s",
		CdStatus:               2,
		PrintfBadNumber:        "printf: %[1]s: expected numeric value",
		PrintfIncompleteNumber: "printf: %[1]s: not completely converted",
		PrintfNumberOutOfRange: "printf: %[1]s: Result too large",
		// Every complaint about an argument is 2 here, as it is elsewhere.
		PrintfBadVerbStatus:     2,
		PrintfBadVerb:           "printf: %[2]s: invalid directive",
		PrintfMissingVerb:       "printf: missing format character",
		PrintfMissingVerbStatus: 2,
		PrintfBadOption:         "printf: Illegal option %[1]s",
		// A width or a precision past a C int, which dash reports from the
		// formatting call that failed rather than naming the number.
		// Measured 2026-09-15: `printf '[%21474836470s]' x` writes `[` and
		// then `printf: xvsnprintf failed` at 2.
		PrintfFieldBeyondAnInt:       "printf: xvsnprintf failed",
		PrintfFieldBeyondAnIntStatus: 2,
		UmaskBadMask:                 "umask: Illegal number: %[1]s",
		// No shell and no line in front of either, which dash does almost
		// nowhere else.
		AliasNotFound:             "%[1]s: %[2]s not found",
		AliasNotFoundUnprefixed:   true,
		UnaliasNotFound:           "%[1]s: %[2]s not found",
		UnaliasNotFoundUnprefixed: true,
		// dash quotes the whole argument back and does not say what in it
		// was wrong, so there is no operator wording to go with this.
		UmaskBadSymbolicMode: "umask: Illegal mode: %[1]s",
		UmaskBadOption:       "umask: Illegal option %[1]s",
		UmaskBadMaskStatus:   2,
		UlimitBadOption:      "ulimit: Illegal option -%[1]s",
		UlimitBadNumber:      "ulimit: bad number",
		// dash names neither the resource nor the operand, and reports 2.
		UlimitCannotChange:       "ulimit: error setting limit (%[3]s)",
		UlimitCannotChangeStatus: 2,
		UlimitBadNumberStatus:    2,
		BuiltinBadOption:         "%[1]s: Illegal option %[2]s",
		// The same sentence kill already had for its own missing argument,
		// measured for the builtins' shared reader with `read -p`.
		OptionNeedsArgument: "%[1]s: No arg for -%[2]s option",
		ShiftBadNumber:      "shift: Illegal number: %[1]s",
		WaitBadJob:          "wait: Illegal number: %[1]s",
		WaitBadJobStatus:    2,
		WaitNoSuchJob:       "wait: No such job: %[1]s",
		WaitNoSuchJobStatus: 2,
		KillNoSuchJob:       "kill: No such job: %[1]s",
		// The same shape for `jobs`, `fg` and `bg`, which is dash's house
		// order everywhere: the sentence first and the spec after it.
		// Measured on `jobs %9`, `fg %9` and `bg %9` — dash is the one shell
		// that reaches this for all three in a script.
		NoSuchJob: "%[1]s: No such job: %[2]s",
		// And dash's usage number rather than a plain failure, which is what
		// it reports for every one of the three.
		NoSuchJobStatus: 2,
		// dash is the one member that reads `fg` and `bg`'s operand before
		// noticing it has no job control, so it is the one that reaches a
		// resolved job and has to say why it will not resume it. Measured
		// 2026-09-13 from a script with no terminal, `sleep 0 & fg %1`.
		JobNotUnderJobControl:       "%[1]s: job %[2]s not created under job control",
		JobNotUnderJobControlStatus: 2,
		// A bare `fg` has no operand, and dash's message shows the null
		// pointer its formatter was handed rather than leaving a hole.
		AbsentJobSpec: "(null)",
		// And with nothing in the table to resolve to, a different sentence
		// again — measured on `fg` and `bg` alike in a script that started
		// no job.
		NoCurrentJob:          "%[1]s: No current job",
		NoCurrentJobStatus:    2,
		LocalOutsideAFunction: "local: not in a function",
		// One wording for all three, naming the part in front of any `=`.
		BuiltinBadName: map[string]string{
			"export":   "%[1]s: %[2]s: bad variable name",
			"readonly": "%[1]s: %[2]s: bad variable name",
			"unset":    "%[1]s: %[2]s: bad variable name",
			"local":    "%[1]s: %[2]s: bad variable name",
			// And `getopts`, measured 2026-09-18: `getopts x 1bad -x` is
			// `getopts: 1bad: bad variable name` at this shell's 2, and the
			// line after it runs (#3555).
			"getopts": "%[1]s: %[2]s: bad variable name",
			// `read` says the same and carries dash's 2 with it, which is
			// how a caller tells it from the 1 that means end of input.
			"read": "%[1]s: %[2]s: bad variable name",
		},
		// The sentence a bad `local` name with a value earns when the
		// function returns, which leaves the builtin's name off: the
		// refusal is the unwinding's and not the builtin's. Measured
		// 2026-10-03, `f() { local 1x=5; }; f` and `f() { local a-b=5; };
		// f` alike — the leading digit that this used to be keyed on is not
		// what decides it, the value is: `local 1x` is `local: 1x: bad
		// variable name` at once.
		LocalBadNameAtReturn: "%[1]s: bad variable name",
		BuiltinBadNameStatus: 2,
		// `ulimit -a`, row for row as the engine writes it.
		// The twelve rows dash 0.5.12 prints on Linux; macOS has neither of
		// the last two and prints the ten above them unchanged. Measured
		// 2026-09-18 on both, with the letter of each row read back by
		// setting it and finding the number in the row — which is the only
		// way to learn them here, since this is the one table that names no
		// letters. Two are its own: the process count is `-p`, which is the
		// pipe buffer in bash and ksh93, and file locks are `-w`, which is
		// swap in ksh93. There is no `-u` at all (#2806).
		UlimitListing: []interp.UlimitListingRow{
			{Prefix: "time(seconds)        ", Letter: 't', Res: interp.ResourceCPUTime, Scale: 1},
			{Prefix: "file(blocks)         ", Letter: 'f', Res: interp.ResourceFileSize},
			{Prefix: "data(kbytes)         ", Letter: 'd', Res: interp.ResourceData, Scale: 1024},
			{Prefix: "stack(kbytes)        ", Letter: 's', Res: interp.ResourceStack, Scale: 1024},
			{Prefix: "coredump(blocks)     ", Letter: 'c', Res: interp.ResourceCore},
			{Prefix: "memory(kbytes)       ", Letter: 'm', Res: interp.ResourceResidentSet, Scale: 1024},
			{Prefix: "locked memory(kbytes) ", Letter: 'l', Res: interp.ResourceLockedMemory, Scale: 1024},
			{Prefix: "process              ", Letter: 'p', Res: interp.ResourceProcesses, Scale: 1},
			{Prefix: "nofiles              ", Letter: 'n', Res: interp.ResourceOpenFiles, Scale: 1},
			{Prefix: "vmemory(kbytes)      ", Letter: 'v', Res: interp.ResourceAddressSpace, Scale: 1024},
			{Prefix: "locks                ", Letter: 'w', Res: interp.ResourceFileLocks, Scale: 1},
			{Prefix: "rtprio               ", Letter: 'r', Res: interp.ResourceRealtimePriority, Scale: 1},
		},
		PrintfUsage:             "printf: usage: printf format [arg ...]",
		TrapBadSignal:           "trap: %[1]s: bad trap",
		TrapBadSignalUnprefixed: true,
		KillNoSuchProcess:       "kill: No such process\n",
		KillNotPermitted:        "kill: Operation not permitted\n",
		KillInvalidSignal:       "kill: invalid signal number or name: %[1]s",
		// `kill -l` is handed an exit status rather than a signal, and this
		// shell is the one that says so in the refusal.
		KillListBadNumber: "kill: invalid signal number or exit status: %[1]s",
		// The first character alone: dash stopped reading there.
		KillIllegalOption:         "kill: Illegal option -%[2]s",
		KillNotAPid:               "kill: Illegal number: %[1]s",
		KillMissingSignalArgument: "kill: No arg for %[1]s option",
		KillUsage: "kill: Usage: kill [-s sigspec | -signum | -sigspec] [pid | job]... or\n" +
			"kill -l [exitstatus]",
		// dash answers every complaint about its arguments with 2, which is the
		// one dialect where the option and the operand are not two questions.
		KillUsageStatus:     2,
		KillBadOptionStatus: 2,
		KillArgumentStatus:  2,
		// `[ -Q x -a -n x ]` is `[: -Q: unexpected operator` here, naming the
		// first of the two operands the primary is left with (#1290).
		TestUnknownLongOperator: interp.TestUnknownOperatorLeavesAnOperand,
		TestUnaryExpected:       "%[2]s: %[1]s: unexpected operator",
		TestBinaryExpected:      "%[2]s: %[1]s: unexpected operator",
		TestIntegerExpected:     "%[2]s: Illegal number: %[1]s",
		// No "too many arguments" sentence at all: a well-formed expression
		// with words left over is the *last word the parse took* called an
		// unexpected operator. `test a = b = c` is `test: b: unexpected
		// operator` and `test a b c d` is `test: a:` — one past the end of
		// what parsed, never the leftover itself. Measured 2026-09-16 on
		// Apple's dash-16 and Debian's dash 0.5.12, which agree.
		TestTooManyArguments: "%[2]s: %[1]s: unexpected operator",
		TestOperandExpected:  "%[2]s: argument expected",
		// And with the operator named, for the two-word form whose second
		// word is a binary operator this shell has: what is missing there is
		// the operator's right operand rather than the first word being in
		// the wrong place. Measured 2026-09-18, `[ a = ]` is `[: =: argument
		// expected` and `[ a -eq ]` names `-eq`, where bash names the word
		// in front. The set is exactly the operators this shell has, which
		// is what makes it a reading rather than a list: `<` and `>` name
		// themselves and `==`, which this shell has not got, falls back to
		// `a: unexpected operator` (#2917).
		TestTrailingBinaryOperandExpected: "%[2]s: %[1]s: argument expected",
		TestMissingBracket:                "[: missing ]",
		// A group the reading never closed names the parenthesis here rather
		// than the missing operand: measured 2026-09-22 on dash 0.5.12,
		// `test "(" 1 = 2` is `test: closing paren expected` at 2 and
		// `[ "(" 1 = 2 ]` is the same sentence under the other name. One
		// sentence for every shape — there is no word named.
		TestClosingParenExpected: "%[2]s: closing paren expected",
		// Six decimal places, the most of any shell in the panel.
		TimesDecimals: 6,
		// dash hands the path to execve rather than checking first, so a
		// directory comes back as a permission error.
		DirectoryReason:     "Permission denied",
		ReadArgCount:        "read: arg count",
		OptionListingHeader: "Current option settings",
		OptionListingWidth:  16,
		// And the order, which is this shell's own option table rather than
		// a sort: the other two shells with a `set -o` listing sort their
		// names and this one does not, so `set -o | head` reads a different
		// line here. Measured 2026-09-13 on dash, `env -i dash -c 'set -o'`,
		// and again with three of them on — the order does not move with the
		// states.
		OptionListingOrder: []string{
			"errexit", "noglob", "ignoreeof", "interactive", "monitor",
			"noexec", "stdin", "xtrace", "verbose", "vi", "emacs",
			"noclobber", "allexport", "notify", "nounset", "nolog", "debug",
		},
		KillListing:                interp.KillListingZeroFirst,
		KillListingUnnamedPosition: "%[1]d",
		// And when that directory was the PATH search's only match, dash
		// names it in the message and still numbers the failure 127.
		DirectoryOnPathStatus: 127,
		// A path through a file is a path that is not there, for a command
		// and a redirection alike (#6092). See
		// interp.Diagnostics.NotADirectoryIsNotFound.
		NotADirectoryIsNotFound: true,
	}
}

// Apply makes any adjustment that is not a vector value. dash needs none:
// it has `local`, which is the only builtin the panel disagrees about.
func Apply(r *interp.Runner) {
	// The prompt table, installed for the same reason the other three
	// dialects install theirs even though this one's has no escape language
	// in it: what a shell does to a prompt parameter before drawing it is the
	// dialect's answer, and "nothing but expansion" is an answer rather than
	// an absence. A runner told it draws `\u` as `\u` because this table says
	// so, not because nobody told it anything. #1455.
	r.SetPromptStyle(PromptStyle())
	// The three `set -o` names this shell has and the rest of the panel does
	// not, and all three are about **how the shell was started** rather than
	// about a behavior a script chose — which is why a script reads `set -o`
	// for them at all. Measured 2026-09-13: `interactive` is on under `-i`,
	// `stdin` is on when the program arrived on standard input, and `debug`
	// is a name this shell's shipped build lists and acts on no more than
	// this one does. All three are settable in both directions at 0, and the
	// first two carry the `$-` letter naming the same fact. See
	// interp's extraSetOptions, which holds what happens for each.
	//
	// Their absence was three rows missing from a seventeen-row listing
	// (#2624), and the two that describe the invocation are exactly the two
	// nothing else in the language can tell a dash script.
	// `emacs` and `nolog` are here rather than in the substrate's common
	// table since #3366: BusyBox ash has neither, so the table stopped
	// being unanimous. Both are in this shell's own listing, measured on
	// dash 0.5.12.
	r.AddSetOptions("interactive", "stdin", "debug", "emacs", "nolog")
	// And the letter that abbreviates the second of them. `set -s` is not a
	// request this shell has to build anything for: it is the `stdin` name
	// above, spelled short, and the letter and the name are one request with
	// one answer — measured 2026-09-17 from a script file under
	// `env -i PATH=/usr/bin:/bin`, `set -s` leaves `$-` as `s` and `stdin
	// on` in the listing, `set +s` empties both, and nothing else was
	// observed to move: the program is not re-read.
	//
	// Declared in this dialect's own letter table rather than in the shared
	// one because `s` is a letter the panel spells three different options
	// with, which is exactly what that table is for — ksh93 sorts its
	// operands with it (Semantics.SetSLetterSortsTheOperands), zsh means its
	// own invocation option, and bash refuses it outright. The shared
	// reading answers on that axis, which is `No` here, so before this the
	// letter reached the refusal `s` carried in
	// Diagnostics.UnimplementedOptionLetters above and a script that wrote
	// it ended at 2 where dash carries on (#3411). See
	// interp.Runner.SetOptionLetterNames.
	//
	// And `E` and `V`, which are `emacs` and `vi` spelled short and are in
	// `$-` when on: measured 2026-10-03, `set -E` is 0 with `$-` reading `E`
	// and the listing `emacs on`, where this refused the letter as not
	// implemented and ended the script at 2 (opt/set-e-carries-the-err-trap).
	r.SetOptionLetterNames(map[rune]string{
		's': "stdin", 'E': "emacs", 'V': "vi", 'b': "notify", 'I': "ignoreeof",
	})
	// **OPTIND cannot be unset here.** Measured 2026-10-03 on dash 0.5.12:
	// `unset OPTIND` and `unset -v OPTIND` are `unset: Illegal number: ` at
	// 2 and end the script, as any special builtin's error does, whatever
	// OPTIND held — `OPTIND=3; command unset OPTIND` keeps the 3 and goes on
	// at 2. The refusal is the readonly one's route with the readonly one's
	// fatality, and `unset -f OPTIND` is not refused, since it names a
	// function. Corpus rows getopts/an-unset-optind-is-not-a-fresh-cursor
	// and its two neighbors.
	r.RefuseUnset("OPTIND")
	// **And every other store into it is checked for a number**, on the
	// route a freeze's refusal takes: `OPTIND=x` ends the script with
	// `Illegal number: x`, `read OPTIND` over a letter is `read: Illegal
	// number: x` at 2 and goes on. The `unset` above is the same check
	// meeting the empty string. See optindRefuses and interp.RefuseValues
	// (#6537).
	r.RefuseValues("OPTIND", optindRefuses)
	// dash has no `builtin`.
	r.Unregister("builtin")
	// No `compgen` here; it is bash's alone.
	r.Unregister("compgen")
	r.Unregister("compopt")
	// fc really is an external here: `command -v fc` answers /usr/bin/fc.
	r.Unregister("fc")
	r.Unregister("complete")
	// And neither `mapfile` nor its other name; both are bash's alone.
	r.Unregister("mapfile")
	r.Unregister("readarray")
	// dash has neither `typeset` nor `declare`. The core provides `typeset`
	// because three of the four do; the one that does not takes it away, the
	// same way ksh93 takes `local` away.
	r.Unregister("typeset")
	// dash has no disown: real process groups or not, the name is simply
	// not a builtin there and resolves like any other missing command.
	r.Unregister("disown")
	// And no `let`. The other three evaluate arithmetic with it; dash has
	// only `$(( ))`, and reports `let: not found` like any other command it
	// has never heard of.
	r.Unregister("let")
	// This shell has no `enable` either.
	r.Unregister("enable")
}
