// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/dialect/ksh"
	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// The per-shell answers the interp tests used to assert inline: the interp
// package proves what each axis value does, and this file pins which value
// this preset gives, so a preset edit cannot silently flip one.

// answersRun parses and runs one snippet as this dialect, under `sh` and with
// a PATH, which is the only thing it adds to the shared builder.
//
// The dialect goes to the runner as well as to the parser, and both halves are
// load-bearing. The parser decides what the source *is*; the runner asks
// Runner.Dialect what a pattern means, whether arithmetic has floats, and what
// grammar nested input — a command substitution, an `eval`, a trap body, a
// sourced file — is parsed with. A runner built without one falls back to the
// core, so a test whose whole purpose is to assert this dialect's answer was
// asserting the core's: `[[ $k == a(b|c) ]]` parsed here and then did not
// match (#849, found closing #826). dialecttest.Preset.Runner is now the one
// place that field is set, for every helper in this package.
//
// A directory of its own, too, which the zsh helper has had since #1221 and
// this one did not: without it the runner works where the package's *source*
// is, so a snippet that writes a file leaves it in the tree. A row added for
// #770 wrote `ws.txt` and it was committed before anyone noticed -- the same
// way `dialect/zsh/v5` was, which is what #1221 is.
func answersRun(t *testing.T, src string) (string, int) {
	t.Helper()
	out, st, err := preset.CombinedThroughTheAliases(t, dialecttest.Base{
		Name: "sh", Dir: t.TempDir(), Env: []string{"PATH=/usr/bin:/bin"},
	}, src)
	if err != nil {
		return out + "unsupported: " + err.Error(), -1
	}
	return out, st
}

// TestTheHelperRunsUnderThisDialectAndNotTheCore guards the field answersRun
// sets, which nothing else in this package would miss.
//
// The arithmetic evaluator asks Runner.Dialect directly rather than reading
// anything the parser left behind, and ksh93 is the only panel member that
// evaluates in floating point. Measured, ksh93u+:
//
//	$ ksh -c 'echo $((1.5 + 1))'
//	2.5
//
// Without the field the core answers, and the core refuses the operand:
// `1.5 + 1: arithmetic syntax error`.
func TestTheHelperRunsUnderThisDialectAndNotTheCore(t *testing.T) {
	out, st := answersRun(t, `echo $((1.5 + 1))`)
	if strings.TrimSpace(out) != "2.5" || st != 0 {
		t.Errorf("answersRun = %q status %d, want 2.5 and 0: the runner was not told the dialect",
			out, st)
	}
}

func TestAnswersTheInterpAxisTestsRelyOn(t *testing.T) {
	s := ksh.Semantics()
	// The one column that answers the order by the command's kind: ahead of
	// the redirections in front of a function and a special builtin, behind
	// them in front of a regular builtin and an external (#3314).
	if got := s.PrefixToAFrozenNameIsCheckedFirst; got != interp.FrozenPrefixCheckedFirstWhereItPersists {
		t.Errorf("PrefixToAFrozenNameIsCheckedFirst = %v, want %v", got, interp.FrozenPrefixCheckedFirstWhereItPersists)
	}
	for _, tc := range []struct {
		axis string
		got  interp.Answer
		want interp.Answer
	}{
		{"BraceExpansion", s.BraceExpansion, interp.Yes},
		{"BracketCaretNegates", s.BracketCaretNegates, interp.Yes},
		{"EqualsExpansion", s.EqualsExpansion, interp.No},
		{"ProcessSubstitutionBodyReadsTheShellsInput", s.ProcessSubstitutionBodyReadsTheShellsInput, interp.No},
		{"UnsetPositionalIsAllowed", s.UnsetPositionalIsAllowed, interp.Yes},
		{"ExitTrapIsFunctionLocal", s.ExitTrapIsFunctionLocal, interp.No},
		{"ArithNameValueRecurses", s.ArithNameValueRecurses, interp.Yes},
		{"ArithRecursedNameMustBeSet", s.ArithRecursedNameMustBeSet, interp.Yes},
		{"ArithInvalidOctalDigitIsError", s.ArithInvalidOctalDigitIsError, interp.No},
		{"IntegerAssignmentReadsALeadingZeroAsDecimal", s.IntegerAssignmentReadsALeadingZeroAsDecimal, interp.Yes},
		{"ArrayBaseIsZero", s.ArrayBaseIsZero, interp.Yes},
		{"ArrayLiteralSubscriptIsAKey", s.ArrayLiteralSubscriptIsAKey, interp.Yes},
		{"SubscriptCommaIsARange", s.SubscriptCommaIsARange, interp.No},
		{"SubscriptIsAQuotingContext", s.SubscriptIsAQuotingContext, interp.Yes},
		{"ScalarSubscriptIsACharacter", s.ScalarSubscriptIsACharacter, interp.No},
		// Alone in the panel on the slice, and on the same side as bash on
		// the length: `${h[@]:0:1}` is the whole value here and one
		// character everywhere else, while `${#h[@]}` is 1 here, 1 in both
		// bashes and 3 only in zsh. Two axes because no one answer gives
		// both of those partitions.
		{"WholeSubscriptOnAScalarMeasuresIt", s.WholeSubscriptOnAScalarMeasuresIt, interp.No},
		{"WholeSubscriptOnAScalarSlicesIt", s.WholeSubscriptOnAScalarSlicesIt, interp.No},
		{"FatalErrorStatusIsOne", s.FatalErrorStatusIsOne, interp.Yes},
		{"RedirectErrorOnSpecialBuiltinFatal", s.RedirectErrorOnSpecialBuiltinFatal, interp.Yes},
		{"InteractiveMonitorNeedsATerminal", s.InteractiveMonitorNeedsATerminal, interp.No},
		{"InteractiveScriptAnnouncesJobs", s.InteractiveScriptAnnouncesJobs, interp.Yes},
		{"InteractiveCommandStringAnnouncesJobs", s.InteractiveCommandStringAnnouncesJobs, interp.Yes},
		{"NextJobNumberRefillsAHole", s.NextJobNumberRefillsAHole, interp.Yes},
		{"FinishedJobNoticeNeedsAPrompt", s.FinishedJobNoticeNeedsAPrompt, interp.No},
		// At the next command boundary and not the moment the job ended:
		// measured on ksh93u+, `set -b` here changes nothing about it (#4524).
		{"FinishedJobNoticeArrivesAtOnce", s.FinishedJobNoticeArrivesAtOnce, interp.No},
		{"SubshellRunsOnAfterSignalingTheShell", s.SubshellRunsOnAfterSignalingTheShell, interp.No},
		{"UnsetReadonlyFatal", s.UnsetReadonlyFatal, interp.No},
		{"MultiDigitDuplicationTargetIsAnError", s.MultiDigitDuplicationTargetIsAnError, interp.No},
		{"SplitParamExpansion", s.SplitParamExpansion, interp.Yes},
		{"UnrunNegationInvertsTheStatus", s.UnrunNegationInvertsTheStatus, interp.No},
		{"UnquotedListJoinsOnIFS", s.UnquotedListJoinsOnIFS, interp.No},
		{"UnquotedListBoundaryIsIFSWhitespace", s.UnquotedListBoundaryIsIFSWhitespace, interp.No},
		{"TrailingElementWithNoFieldLeavesOne", s.TrailingElementWithNoFieldLeavesOne, interp.Yes},
		// bash's answer on this one against its own on the axis above: the
		// two partition the panel differently, which is why neither can
		// stand in for the other.
		{"UnsplitAtListJoinsOnIFS", s.UnsplitAtListJoinsOnIFS, interp.No},
		{"TrailingSeparatorEndsAField", s.TrailingSeparatorEndsAField, interp.No},
		{"GlobNoMatchIsError", s.GlobNoMatchIsError, interp.No},
		{"PositionalListWithNoneIsSet", s.PositionalListWithNoneIsSet, interp.No},
		{"ReadonlyReassignmentFatal", s.ReadonlyReassignmentFatal, interp.Yes},
		{"EmptyParamSubscriptIsAnError", s.EmptyParamSubscriptIsAnError, interp.No},
		{"EmptyAssociativeKeyIsAnError", s.EmptyAssociativeKeyIsAnError, interp.No},
		{"EmptyAssociativeKeyIsReportedWhenRead", s.EmptyAssociativeKeyIsReportedWhenRead, interp.No},
		{"EmptyAssociativeKeyRefusesTheLength", s.EmptyAssociativeKeyRefusesTheLength, interp.No},
		{"PrefixListingNamesADeclaredOnlyCompound", s.PrefixListingNamesADeclaredOnlyCompound, interp.Yes},
		// The unit a string conversion's field is counted in (#2298).
		{"PrintfFieldCountsCharacters", s.PrintfFieldCountsCharacters, interp.No},
		{"PrintfLongModifierCountsCharacters", s.PrintfLongModifierCountsCharacters, interp.No},
		{"EmptyArrayIsSet", s.EmptyArrayIsSet, interp.No},
		// The one column whose colon-less `?` reaches only the element a
		// bare read names, so `${a[9]?m}` is quiet and `${nope[0]?m}` is
		// not (#3241).
		{"ErrorOperatorSeesOnlyTheBareElement", s.ErrorOperatorSeesOnlyTheBareElement, interp.Yes},
		// And `=` and `?` reach a table's element as a place, so a missing
		// key is made before the test finds it set (#7187).
		{"AssignOrErrorOperatorDeclaresTheKey", s.AssignOrErrorOperatorDeclaresTheKey, interp.Yes},
		// And on an indexed array they leave a counted slot (#7208).
		{"AssignOrErrorOperatorLeavesACountedSlot", s.AssignOrErrorOperatorLeavesACountedSlot, interp.Yes},
		// And a negative offset over a table reads as its magnitude (#7839).
		{"NegativeTableSliceOffsetIsItsMagnitude", s.NegativeTableSliceOffsetIsItsMagnitude, interp.Yes},
		{"TableSliceCountsFromOne", s.TableSliceCountsFromOne, interp.No},
		{"LengthOfAMissingElementIsRefused", s.LengthOfAMissingElementIsRefused, interp.No},
		{"UnsetNameWithAWholeArraySubscriptIsRefused", s.UnsetNameWithAWholeArraySubscriptIsRefused, interp.No},
		// And the colon form of the same operator reads the array's first
		// element alone (#3425).
		{"AssignThroughExpansionMayNameAPositional", s.AssignThroughExpansionMayNameAPositional, interp.No},
		{"ShiftPastEndFatal", s.ShiftPastEndFatal, interp.Yes},
		{"TraceAssignmentsSeparately", s.TraceAssignmentsSeparately, interp.Yes},
		{"TraceShowsItsOwnDisabling", s.TraceShowsItsOwnDisabling, interp.No},
		{"LocalInheritsTheExportAttribute", s.LocalInheritsTheExportAttribute, interp.No},
		{"ReadonlyDeclaresALocal", s.ReadonlyDeclaresALocal, interp.No},
		{"ReadonlyFreezeStaysWithTheCall", s.ReadonlyFreezeStaysWithTheCall, interp.Yes},
		{"DeclarationAssignmentResetsTheAttributes", s.DeclarationAssignmentResetsTheAttributes, interp.Yes},
		{"UnsetSubscriptOnAScalarIsAnError", s.UnsetSubscriptOnAScalarIsAnError, interp.No},
		{"StdinOptionNamesTheOperands", s.StdinOptionNamesTheOperands, interp.Yes},
		{"HangupIsAnOrderlyExit", s.HangupIsAnOrderlyExit, interp.No},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %v, want %v", tc.axis, tc.got, tc.want)
		}
	}
	if got, want := s.UnterminatedBracket, interp.BracketLiteral; got != want {
		t.Errorf("UnterminatedBracket = %v, want %v", got, want)
	}
	// the column that moves between the two bracket axes: a bare `[` is a literal `[` here and `[[:alpha:]` matches nothing.
	if got, want := s.UnterminatedBracketAfterASubExpression, interp.BracketNoMatch; got != want {
		t.Errorf("UnterminatedBracketAfterASubExpression = %v, want %v", got, want)
	}
	// no parameter for the order an expansion comes back in: this shell has FIGNORE and no GLOBSORT.
	if got, want := s.SortOrderVariable, ""; got != want {
		t.Errorf("SortOrderVariable = %q, want %q", got, want)
	}
	if got, want := s.UnknownCharacterClass, interp.UnknownClassEmptiesTheBracket; got != want {
		t.Errorf("UnknownCharacterClass = %v, want %v", got, want)
	}
	// `[[.a.]]` is the collating element `a`, and one character is the whole
	// of an element: `[[.hyphen.]]` matches no `-` here.
	if got, want := s.CollatingElements, interp.OneCharacterIsACollatingElement; got != want {
		t.Errorf("CollatingElements = %v, want %v", got, want)
	}
	// And the `[:` that nothing closes, which is the axis beside it
	// rather than a corner of it — see #1431.
	if got, want := s.UnterminatedCharacterClass, interp.UnterminatedClassEmptiesTheBracket; got != want {
		t.Errorf("UnterminatedCharacterClass = %v, want %v", got, want)
	}
	if got, want := s.BackgroundJobInput, interp.BackgroundJobInputEmptyUnlessClosed; got != want {
		t.Errorf("BackgroundJobInput = %v, want %v", got, want)
	}
	if got, want := s.StatusArgument, interp.StatusArgLeadingDigits; got != want {
		t.Errorf("StatusArgument = %v, want %v", got, want)
	}
	if got, want := s.ReadTrailingEscapedSeparator, interp.ReadTrailingEscapedSeparatorTrimmed; got != want {
		t.Errorf("ReadTrailingEscapedSeparator = %v, want %v", got, want)
	}
	if got, want := s.SubshellJobTable, interp.SubshellJobsKept; got != want {
		t.Errorf("SubshellJobTable = %v, want %v", got, want)
	}
	// `$!` before any background command, which is a form rather than a pair
	// of flags because the panel answers two questions there in three
	// combinations — see interp.LastBackgroundPidPolicy.
	if got, want := s.LastBackgroundPid, interp.LastBackgroundPidUnsetButNotRefused; got != want {
		t.Errorf("LastBackgroundPid = %v, want %v", got, want)
	}
}

// The invocation answers this preset gives that are not Answers.
func TestPlusSignedCommandStringNaming(t *testing.T) {
	if got := ksh.Semantics().PlusSignedCommandStringIsDollarZero; got != true {
		t.Errorf("PlusSignedCommandStringIsDollarZero = %v, want true", got)
	}
}

func TestDiagnosticAnswersTheInterpTestsRelyOn(t *testing.T) {
	d := ksh.Diagnostics()
	// The listing's own spelling, which this shell's trace, `%q` and
	// `whence` all are (#6582).
	if got, want := d.TraceQuoting, interp.QuoteAsListed; got != want {
		t.Errorf("TraceQuoting = %v, want %v", got, want)
	}
	// And no character sets of its own: which words need quoting is the
	// listing's answer, so a set here would be read by nothing.
	if got := d.TraceMetacharacters; got != (interp.TraceMetacharacters{}) {
		t.Errorf("TraceMetacharacters = %+v, want none", got)
	}
	if got, want := d.TraceBareBracket, interp.TraceBracketPairBare; got != want {
		t.Errorf("TraceBareBracket = %v, want %v", got, want)
	}
	if got, want := d.TraceStyle, interp.TracePlain; got != want {
		t.Errorf("TraceStyle = %v, want %v", got, want)
	}
	if got, want := d.TraceForHeader, interp.TraceForNone; got != want {
		t.Errorf("TraceForHeader = %v, want %v", got, want)
	}
	if got, want := d.TraceCaseHeader, interp.TraceCaseNone; got != want {
		t.Errorf("TraceCaseHeader = %v, want %v", got, want)
	}
	if got, want := d.TraceCondition, interp.TraceCondPrimary; got != want {
		t.Errorf("TraceCondition = %v, want %v", got, want)
	}
	if got, want := d.TraceConditionQuoting, interp.QuoteAsListed; got != want {
		t.Errorf("TraceConditionQuoting = %v, want %v", got, want)
	}
	// The text between the parentheses and nothing added, at both sites.
	if got, want := d.TraceArithCommand, interp.TraceArithTight; got != want {
		t.Errorf("TraceArithCommand = %v, want %v", got, want)
	}
	if got, want := d.TraceArithForPart, interp.TraceArithTight; got != want {
		t.Errorf("TraceArithForPart = %v, want %v", got, want)
	}
	// And the text those parentheses go round is the part this shell kept,
	// which is neither the part as written nor the part with its leading
	// blanks off. See interp/arithforpart.go.
	if got, want := d.ArithForPartText, interp.ArithForPartTextLosesOneEnd; got != want {
		t.Errorf("ArithForPartText = %v, want %v", got, want)
	}
	if got := d.SyntaxStatus(); got != 3 {
		t.Errorf("SyntaxStatus() = %d, want 3", got)
	}
}

// TestScriptDiagnosticsNameTheScript: under `-c` this shell names a line only
// after the first, and a script names line 1 like any other — the reason
// ScriptLocation exists.
func TestScriptDiagnosticsNameTheScript(t *testing.T) {
	if got := diagTable(ksh.Diagnostics()).Report("s", 2, "m"); got != "s: line 2: m" {
		t.Errorf("-c: %q, want %q", got, "s: line 2: m")
	}
	if got := diagTable(ksh.Diagnostics()).Report("s", 1, "m"); got != "s: m" {
		t.Errorf("-c line 1: %q, want %q", got, "s: m")
	}
	if got := diagTable(ksh.Diagnostics()).ForScript().Report("s", 1, "m"); got != "s: line 1: m" {
		t.Errorf("script line 1: %q, want %q — a script names its first line", got, "s: line 1: m")
	}
	if got := diagTable(ksh.Diagnostics()).ForScript().Report("s", 2, "m"); got != "s: line 2: m" {
		t.Errorf("script: %q, want %q", got, "s: line 2: m")
	}
}

// TestWordings runs the failures whose sentences are this shell's own.
func TestWordings(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"arithmetic", `echo $((1/0))`, "1/0: divide by zero"},
		{"shift", `shift 5`, "shift: 5: bad number"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _ := answersRun(t, tc.src)
			if !strings.Contains(out, tc.want) {
				t.Errorf("got %q, want it to contain %q", out, tc.want)
			}
		})
	}
}

// A `test` diagnostic is written by the builtin under whichever of its two
// names was typed, so no wording may spell one of them itself.
func TestNoTestWordingSpellsItsOwnName(t *testing.T) {
	d := ksh.Diagnostics()
	for _, w := range []struct{ field, text string }{
		{"TestUnaryExpected", d.TestUnaryExpected},
		{"TestBinaryExpected", d.TestBinaryExpected},
		{"TestIntegerExpected", d.TestIntegerExpected},
		{"TestTooManyArguments", d.TestTooManyArguments},
		{"TestOperandExpected", d.TestOperandExpected},
	} {
		if strings.HasPrefix(w.text, "test:") || strings.HasPrefix(w.text, "[:") {
			t.Errorf("%s = %q: names a builtin that may have been called by its other name", w.field, w.text)
		}
	}
	if got := d.TestMissingBracket; got != "" && !strings.ContainsAny(got, "[]") {
		t.Errorf("TestMissingBracket = %q: want a bracket in it", got)
	}
}

// TestATypesetLocalDoesNotCarryTheExportAttribute: there is no `local` here,
// so the question is asked through `typeset` in a keyword function — where a
// child is told nothing about the shadowed name, and the outer name is
// exported again once the function returns.
func TestATypesetLocalDoesNotCarryTheExportAttribute(t *testing.T) {
	out, _ := answersRun(
		t,
		`export FOO=bar; function f { typeset FOO=baz; /usr/bin/env | grep '^FOO=' || echo "(none)"; }; f; /usr/bin/env | grep '^FOO='`,
	)
	if strings.Contains(out, "FOO=baz") {
		t.Errorf("got %q, want the child told nothing under the name", out)
	}
	if !strings.Contains(out, "(none)") || !strings.Contains(out, "FOO=bar") {
		t.Errorf("got %q, want nothing inside and the outer value after", out)
	}
}

// `$[expr]` is not arithmetic here, which is the half of #900 that says the
// spelling is a grammar flag rather than something the core has.
//
// Measured 2026-09-06: ksh93u+ leaves the text alone — the `$` is literal and
// the brackets are a pattern, so with nothing on the filesystem to match, the
// word stands as written. bash and zsh both read it as arithmetic.
func TestTheOlderArithmeticSpellingIsNotRead(t *testing.T) {
	out, st := answersRun(t, `x=5; echo "[$[1+1]][$[x*2]]"`)
	if want := "[$[1+1]][$[x*2]]\n"; out != want || st != 0 {
		t.Errorf("got %q at %d, want %q at 0", out, st, want)
	}
}

// The three array axes #1571 and #1572 opened, pinned here as behavior so a
// preset edit cannot silently flip one — and this shell is the reason two of
// them are separate axes at all.
//
// `a+=x` over a name holding an array joins the first element and leaves the
// rest standing: `typeset -a a=(1x 2)`, two elements, measured 2026-09-08 on
// ksh93u+. bash agrees; zsh adds a third element instead.
func TestAScalarAppendedToAnArrayJoinsTheFirstElement(t *testing.T) {
	out, st := answersRun(t, `a=(1 2); a+=x; printf '[%s]' "${a[@]}"; echo " n=${#a[@]}"`)
	if want := "[1x][2] n=2\n"; out != want || st != 0 {
		t.Errorf("got %q at %d, want %q at 0", out, st, want)
	}
}

// The two array letters over a name already holding a scalar answer
// *differently here*, which is the whole of why they are two fields rather
// than one: `b=1; typeset -a b` converts nothing and records nothing, so
// `typeset -p b` still says `b=1`, while `b=1; typeset -A b` promotes the
// value under the key `0` and lists `typeset -A b=([0]=1)`. Measured
// 2026-09-08. bash promotes under both letters and zsh discards under both.
//
// The listing is the only thing that separates the array letter's answer from
// bash's: this shell lets a scalar be subscripted, so `${b[0]}` and
// `${#b[@]}` read the same either way. A bare `typeset -a` afterwards — which
// lists every name carrying the attribute — prints nothing, which is the
// second probe that says the declaration recorded nothing.
func TestTheTwoArrayLettersOverAScalarAnswerDifferently(t *testing.T) {
	for _, tc := range []struct{ name, src, list string }{
		{"the array letter converts nothing", `typeset -a b`, "b=1"},
		{"the table letter promotes", `typeset -A b`, `typeset -A b=([0]=1)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, st := answersRun(t, `b=1; `+tc.src+`; typeset -p b; echo "n=${#b[@]}"`)
			if !strings.Contains(out, tc.list) || !strings.Contains(out, "n=1") || st != 0 {
				t.Errorf("got %q at %d, want %q and a count of 1 at 0", out, st, tc.list)
			}
		})
	}
}

// TestAnAssignmentThroughAnExpansionCannotNameAListOrAPositional is #1541.
//
// Measured 2026-09-11. This shell names neither the parameter nor the
// operator: the whole *word* is blamed, which is what the rows with text and
// quotes around the expansion are for — `x${@:=abc}y` and `"${@:=abc}"` are
// each reported entire.
func TestAnAssignmentThroughAnExpansionCannotNameAListOrAPositional(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`set --; printf "<%s>" ${@:=abc}`, "${@:=abc}: bad substitution"},
		{`set --; printf "<%s>" ${*:=abc}`, "${*:=abc}: bad substitution"},
		{`set --; printf "<%s>" ${1:=abc}`, "${1:=abc}: bad substitution"},
		{`set --; printf "<%s>" x${@:=abc}y`, "x${@:=abc}y: bad substitution"},
		{`set --; printf "<%s>" "${@:=abc}"`, `"${@:=abc}": bad substitution`},
	} {
		out, st := answersRun(t, tc.src+"\necho AFTER")
		if !strings.Contains(out, tc.want) {
			t.Errorf("%s = %q, want %q in it", tc.src, out, tc.want)
		}
		if strings.Contains(out, "AFTER") || st != 1 {
			t.Errorf("%s = %q (status %d), want the shell ended at 1", tc.src, out, st)
		}
	}
	out, st := answersRun(t, `set -- p; printf "<%s>" ${@:=abc}`)
	if out != "<p>" || st != 0 {
		t.Errorf("a parameter that is there = %q (status %d), want <p> at 0", out, st)
	}
}

// TestAnEmptyParameterSubscriptIsTheEmptyExpression is #1763, and this is the
// one column that reads it.
//
// The brackets hold an expression that happens to be empty, which is zero — so
// the subscript names element zero rather than failing. Measured 2026-09-11 on
// 93u+: an indexed array answers its first element, a scalar answers itself,
// and a name nothing declared answers nothing at all. The other five columns
// refuse the expansion.
//
// The scalar row is what separates this from "the number zero": a policy
// worded that way would have answered `0` where this shell answers `hi`.
func TestAnEmptyParameterSubscriptIsTheEmptyExpression(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`a=(5 6 7); echo "[${a[]}]"`, "[5]"},
		{`s=hi; echo "[${s[]}]"`, "[hi]"},
		{`echo "[${nodecl[]}]"`, "[]"},
		{`a=(5 6 7); echo "[${#a[]}]"`, "[1]"},
		{`a=(5 6 7); echo "[${a[]:-d}]"`, "[5]"},
	} {
		out, st := answersRun(t, tc.src)
		if strings.TrimSpace(out) != tc.want || st != 0 {
			t.Errorf("%s = %q (status %d), want %s at 0", tc.src, out, st, tc.want)
		}
	}
}

// The three-way axis is a form rather than an Answer, so it is pinned here
// beside the table rather than in it.
func TestTheDuplicationTargetErrorForm(t *testing.T) {
	if got := preset.Semantics().DuplicationTargetError; got != interp.DuplicationTargetErrorCarriesOn {
		t.Errorf("DuplicationTargetError = %v, want %v", got, interp.DuplicationTargetErrorCarriesOn)
	}
}
