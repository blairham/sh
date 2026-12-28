// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/dialect/zsh"
	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// The per-shell answers the interp tests used to assert inline: the interp
// package proves what each axis value does, and this file pins which value
// this preset gives — plus the few composites that are this shell's alone.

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
// A directory of its own, too. A snippet that globs needs files to match,
// and without this the runner works where the package's source is — so a row
// that made one left it in the tree, and `dialect/zsh/v5` was committed
// before anyone noticed (#1221).
func answersRun(t *testing.T, src string) (string, int) {
	t.Helper()
	out, st, err := preset.Combined(t, dialecttest.Base{
		Name: "sh", Dir: t.TempDir(), Env: []string{"PATH=/usr/bin:/bin"},
	}, src)
	if err != nil {
		return out + "unsupported: " + err.Error(), -1
	}
	return out, st
}

// TestTheHelperRunsUnderThisDialectAndNotTheCore guards the field answersRun
// sets. The pattern-matching half of the same claim is in
// condalternation_test.go, which is where #849 was found; this is the nested
// parse, which no dialect's suite covered.
//
// `repeat` is this shell's loop and not the core's, and an `eval` reparses
// its argument with Runner.Dialect. Measured, zsh 5.9.2:
//
//	$ zsh -c 'eval "repeat 2 echo hi"'
//	hi
//	hi
//
// Without the field the reparse happens under the core, where `repeat` is
// not a keyword and there is no such command.
func TestTheHelperRunsUnderThisDialectAndNotTheCore(t *testing.T) {
	t.Parallel()
	out, st := answersRun(t, `eval 'repeat 2 echo hi'`)
	if strings.TrimSpace(out) != "hi\nhi" || st != 0 {
		t.Errorf("answersRun = %q status %d, want two lines of hi: the runner was not told the dialect",
			out, st)
	}
}

func TestAnswersTheInterpAxisTestsRelyOn(t *testing.T) {
	t.Parallel()
	s := zsh.Semantics()
	for _, tc := range []struct {
		axis string
		got  interp.Answer
		want interp.Answer
	}{
		{"BraceExpansion", s.BraceExpansion, interp.Yes},
		{"BracketCaretNegates", s.BracketCaretNegates, interp.Yes},
		{"EqualsExpansion", s.EqualsExpansion, interp.Yes},
		{"LastPipelineElementInCurrentShell", s.LastPipelineElementInCurrentShell, interp.Yes},
		{"ProcessSubstitutionBodyReadsTheShellsInput", s.ProcessSubstitutionBodyReadsTheShellsInput, interp.Yes},
		{"UnsetPositionalIsAllowed", s.UnsetPositionalIsAllowed, interp.No},
		{"ExitTrapIsFunctionLocal", s.ExitTrapIsFunctionLocal, interp.Yes},
		{"ArithNameValueRecurses", s.ArithNameValueRecurses, interp.Yes},
		{"ArithRecursedNameMustBeSet", s.ArithRecursedNameMustBeSet, interp.No},
		{"FatalErrorStatusIsOne", s.FatalErrorStatusIsOne, interp.Yes},
		{"RedirectErrorOnSpecialBuiltinFatal", s.RedirectErrorOnSpecialBuiltinFatal, interp.No},
		{"InteractiveMonitorNeedsATerminal", s.InteractiveMonitorNeedsATerminal, interp.Yes},
		{"InteractiveScriptAnnouncesJobs", s.InteractiveScriptAnnouncesJobs, interp.Yes},
		{"InteractiveCommandStringAnnouncesJobs", s.InteractiveCommandStringAnnouncesJobs, interp.Yes},
		{"NextJobNumberRefillsAHole", s.NextJobNumberRefillsAHole, interp.Yes},
		{"FinishedJobNoticeNeedsAPrompt", s.FinishedJobNoticeNeedsAPrompt, interp.No},
		// `NOTIFY`, on out of the box here and off in the rest of the panel:
		// the notice is written the moment the job ends. The one axis here a
		// running script can move, through `unsetopt NOTIFY` (#4524).
		{"FinishedJobNoticeArrivesAtOnce", s.FinishedJobNoticeArrivesAtOnce, interp.Yes},
		{"SubshellRunsOnAfterSignalingTheShell", s.SubshellRunsOnAfterSignalingTheShell, interp.Yes},
		{"UnsetReadonlyFatal", s.UnsetReadonlyFatal, interp.Yes},
		{"MultiDigitDuplicationTargetIsAnError", s.MultiDigitDuplicationTargetIsAnError, interp.No},
		{"EchoInterpretsEscapes", s.EchoInterpretsEscapes, interp.Yes},
		{"RegexQuotingMakesLiteral", s.RegexQuotingMakesLiteral, interp.No},
		// A written backslash in a `=~` operand comes off here and the
		// character behind it keeps its regex meaning, so `[[ axb =~ a\.b ]]`
		// matches where it does not in ksh93 or bash. See
		// interp.Semantics.RegexKeepsAWrittenBackslash.
		{"RegexKeepsAWrittenBackslash", s.RegexKeepsAWrittenBackslash, interp.No},
		// A backslash inside double quotes is a quote here and comes off,
		// leaving a literal character: `[[ zadb =~ "za\db" ]]` matches
		// where it does not in ksh93. See
		// interp.Semantics.RegexDoubleQuotedBackslashStands.
		{"RegexDoubleQuotedBackslashStands", s.RegexDoubleQuotedBackslashStands, interp.No},
		{"ReadonlyReassignmentFatal", s.ReadonlyReassignmentFatal, interp.Yes},
		{"EmptyParamSubscriptIsAnError", s.EmptyParamSubscriptIsAnError, interp.Yes},
		{"EmptyAssociativeKeyIsAnError", s.EmptyAssociativeKeyIsAnError, interp.No},
		{"EmptyAssociativeKeyIsReportedWhenRead", s.EmptyAssociativeKeyIsReportedWhenRead, interp.No},
		{"EmptyAssociativeKeyRefusesTheLength", s.EmptyAssociativeKeyRefusesTheLength, interp.No},
		// The one column that reads an array with no elements as set (#2298).
		// The unit a string conversion's field is counted in (#2298).
		{"PrintfFieldCountsCharacters", s.PrintfFieldCountsCharacters, interp.Yes},
		{"PrintfLongModifierCountsCharacters", s.PrintfLongModifierCountsCharacters, interp.No},
		{"EmptyArrayIsSet", s.EmptyArrayIsSet, interp.Yes},
		// The one column `set -u` reaches through a length and through a
		// whole-array subscript on an absent name (#2980).
		{"LengthOfAMissingElementIsRefused", s.LengthOfAMissingElementIsRefused, interp.Yes},
		{"UnsetNameWithAWholeArraySubscriptIsRefused", s.UnsetNameWithAWholeArraySubscriptIsRefused, interp.Yes},
		{"ErrorOperatorSeesOnlyTheBareElement", s.ErrorOperatorSeesOnlyTheBareElement, interp.No},
		{"AssignOrErrorOperatorDeclaresTheKey", s.AssignOrErrorOperatorDeclaresTheKey, interp.No},
		{"AssignOrErrorOperatorLeavesACountedSlot", s.AssignOrErrorOperatorLeavesACountedSlot, interp.No},
		{"NegativeTableSliceOffsetIsItsMagnitude", s.NegativeTableSliceOffsetIsItsMagnitude, interp.No},
		{"TableSliceCountsFromOne", s.TableSliceCountsFromOne, interp.No},
		// And the colon form counts the elements under `[@]`, so a
		// one-element array holding "" is a value (#3425).
		{"AssignThroughExpansionMayNameAPositional", s.AssignThroughExpansionMayNameAPositional, interp.Yes},
		{"TraceAssignmentsSeparately", s.TraceAssignmentsSeparately, interp.No},
		{"TraceShowsItsOwnDisabling", s.TraceShowsItsOwnDisabling, interp.Yes},
		{"LocalInheritsTheExportAttribute", s.LocalInheritsTheExportAttribute, interp.No},
		{"ReadonlyDeclaresALocal", s.ReadonlyDeclaresALocal, interp.Yes},
		{"DeclarationAssignmentResetsTheAttributes", s.DeclarationAssignmentResetsTheAttributes, interp.No},
		{"UnsetSubscriptOnAScalarIsAnError", s.UnsetSubscriptOnAScalarIsAnError, interp.No},
		{"StdinOptionNamesTheOperands", s.StdinOptionNamesTheOperands, interp.Yes},
		{"HangupIsAnOrderlyExit", s.HangupIsAnOrderlyExit, interp.Yes},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %v, want %v", tc.axis, tc.got, tc.want)
		}
	}
	if got, want := s.UnterminatedBracket, interp.BracketBadPattern; got != want {
		t.Errorf("UnterminatedBracket = %v, want %v", got, want)
	}
	// a bracket a sub-expression left open is no pattern at all, as a bare one is.
	if got, want := s.UnterminatedBracketAfterASubExpression, interp.BracketBadPattern; got != want {
		t.Errorf("UnterminatedBracketAfterASubExpression = %v, want %v", got, want)
	}
	// no parameter for it either: this shell orders an expansion with glob qualifiers, which are part of the pattern.
	if got, want := s.SortOrderVariable, ""; got != want {
		t.Errorf("SortOrderVariable = %q, want %q", got, want)
	}
	if got, want := s.UnknownCharacterClass, interp.UnknownClassIsInert; got != want {
		t.Errorf("UnknownCharacterClass = %v, want %v", got, want)
	}
	// the one column with neither construct: `[[.a.]]` matches `a]`.
	if got, want := s.CollatingElements, interp.NoCollatingElements; got != want {
		t.Errorf("CollatingElements = %v, want %v", got, want)
	}
	// And the `[:` that nothing closes, which is the axis beside it
	// rather than a corner of it — see #1431.
	if got, want := s.UnterminatedCharacterClass, interp.UnterminatedClassIsOrdinaryCharacters; got != want {
		t.Errorf("UnterminatedCharacterClass = %v, want %v", got, want)
	}
	if got, want := s.BackgroundJobInput, interp.BackgroundJobInputIsTheShells; got != want {
		t.Errorf("BackgroundJobInput = %v, want %v", got, want)
	}
	if got, want := s.StatusArgument, interp.StatusArgArithmetic; got != want {
		t.Errorf("StatusArgument = %v, want %v", got, want)
	}
	if got, want := s.SubshellJobTable, interp.SubshellJobsKeptUnderTheMonitor; got != want {
		t.Errorf("SubshellJobTable = %v, want %v", got, want)
	}
	// `$!` before any background command, which is a form rather than a pair
	// of flags because the panel answers two questions there in three
	// combinations — see interp.LastBackgroundPidPolicy.
	if got, want := s.LastBackgroundPid, interp.LastBackgroundPidZero; got != want {
		t.Errorf("LastBackgroundPid = %v, want %v", got, want)
	}
}

// The invocation answers this preset gives that are not Answers.
func TestPlusSignedCommandStringNaming(t *testing.T) {
	t.Parallel()
	if got := zsh.Semantics().PlusSignedCommandStringIsDollarZero; got != false {
		t.Errorf("PlusSignedCommandStringIsDollarZero = %v, want false", got)
	}
}

func TestDiagnosticAnswersTheInterpTestsRelyOn(t *testing.T) {
	t.Parallel()
	d := zsh.Diagnostics()
	// Lazy rather than QuoteShell since #2695. This shell drops the empty
	// `''` segments that closing and reopening a quoted run leaves, so
	// `ab'` traces as `'ab'\\'` where bash writes `'ab'\\'''`. It shared the
	// eager value until then because the only corpus row used `it's`, whose
	// quote is in the middle — the one shape the two shells agree on.
	if got, want := d.TraceQuoting, interp.QuoteShellLazy; got != want {
		t.Errorf("TraceQuoting = %v, want %v", got, want)
	}
	// The character sets are the whole of #2141: which words the quoting
	// above is applied to, measured over 36 words on 2026-09-12.
	if got, want := d.TraceMetacharacters.Anywhere, "*?[]{}~#=^"; got != want {
		t.Errorf("TraceMetacharacters.Anywhere = %q, want %q", got, want)
	}
	if got, want := d.TraceMetacharacters.Leading, ""; got != want {
		t.Errorf("TraceMetacharacters.Leading = %q, want %q", got, want)
	}
	if got, want := d.TraceBareBracket, interp.TraceBracketCommandWordBare; got != want {
		t.Errorf("TraceBareBracket = %v, want %v", got, want)
	}
	if got, want := d.TraceStyle, interp.TraceNameLine; got != want {
		t.Errorf("TraceStyle = %v, want %v", got, want)
	}
	if got, want := d.TraceForHeader, interp.TraceForAssign; got != want {
		t.Errorf("TraceForHeader = %v, want %v", got, want)
	}
	if got, want := d.TraceCaseHeader, interp.TraceCaseArm; got != want {
		t.Errorf("TraceCaseHeader = %v, want %v", got, want)
	}
	if got, want := d.TraceCondition, interp.TraceCondWhole; got != want {
		t.Errorf("TraceCondition = %v, want %v", got, want)
	}
	if got, want := d.TraceConditionQuoting, interp.QuoteShell; got != want {
		t.Errorf("TraceConditionQuoting = %v, want %v", got, want)
	}
	// The two arithmetic sites disagree in this dialect alone: a `(( ))`
	// command keeps its parentheses and a `for ((;;))` part does not.
	if got, want := d.TraceArithCommand, interp.TraceArithSpaced; got != want {
		t.Errorf("TraceArithCommand = %v, want %v", got, want)
	}
	if got, want := d.TraceArithForPart, interp.TraceArithBare; got != want {
		t.Errorf("TraceArithForPart = %v, want %v", got, want)
	}
	// The part entire here too, which is the half this shell shares with
	// bash. See interp/arithforpart.go.
	if got, want := d.ArithForPartText, interp.ArithForPartTextAsWritten; got != want {
		t.Errorf("ArithForPartText = %v, want %v", got, want)
	}
	if got, want := d.Location, interp.LocationTightLine; got != want {
		t.Errorf("Location = %v, want %v", got, want)
	}
	if !d.NamesBuiltinInLocation {
		t.Error("NamesBuiltinInLocation = false, want the builtin named in the prefix")
	}
	// The two Report routes agree here; only one dialect splits them.
	if d.Report("s", 2, "m") != d.ForScript().Report("s", 2, "m") {
		t.Error("Report should not change between -c and a script")
	}
}

// TestBadPatternIsFatal is the composite the bracket policy stands for here:
// an unterminated bracket abandons the script, at this shell's own fatal 1 for
// a `case` arm and against the filesystem, and at the condition's 2 inside
// `[[ ]]`.
//
// The first row used to want 0, and the measurement behind it read a
// *subshell's* `$?` rather than the script's own exit. Re-measured 2026-09-18
// from a script file under `env -i HOME=… PATH=/usr/bin:/bin LC_ALL=C`:
// `case "[" in [) …` ends real zsh at 1 and `[[ "[" == [ ]]` ends it at 2
// (#3398).
func TestBadPatternIsFatal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		src  string
		want int
	}{
		{`case "[" in [) echo hit;; *) echo miss;; esac; echo after`, 1},
		{`[[ "[" == [ ]]; echo after`, 2},
	} {
		out, st := answersRun(t, tc.src)
		if !strings.Contains(out, "bad pattern: [") {
			t.Errorf("%s: got %q", tc.src, out)
		}
		if strings.Contains(out, "after") || strings.Contains(out, "hit") || strings.Contains(out, "miss") {
			t.Errorf("%s: the script should stop, got %q", tc.src, out)
		}
		if st != tc.want {
			t.Errorf("%s: status = %d, want %d", tc.src, st, tc.want)
		}
	}
	for _, src := range []string{`echo [a`, `echo a[`} {
		out, st := answersRun(t, src)
		if !strings.Contains(out, "bad pattern") {
			t.Errorf("%s: got %q", src, out)
		}
		if st != 1 {
			t.Errorf("%s: status = %d, want 1", src, st)
		}
	}
}

// And a refused pattern inside text a special builtin is running ends that
// text rather than the script, which is the boundary this shell already draws
// for every other fatal error. Measured 2026-09-18: `eval` reports 1 and the
// script carries on, a `.` of the same file reports 126 and the script carries
// on, and the same pattern in a function body still ends the script (#3398).
func TestARefusedPatternInsideAnEvalEndsTheEval(t *testing.T) {
	t.Parallel()
	out, st := answersRun(t, `eval 'case "[" in [) echo hit;; esac'; echo "st=$?"; echo after`)
	if !strings.Contains(out, "bad pattern: [") {
		t.Errorf("got %q", out)
	}
	if !strings.HasSuffix(out, "st=1\nafter\n") {
		t.Errorf("got %q, want the eval to report 1 and the script to carry on", out)
	}
	if st != 0 {
		t.Errorf("status = %d, want 0", st)
	}
	out, st = answersRun(t, `f() { case "[" in [) echo hit;; esac; }; f; echo after`)
	if strings.Contains(out, "after") {
		t.Errorf("got %q, want a function body to be no boundary", out)
	}
	if st != 1 {
		t.Errorf("status = %d, want 1", st)
	}
}

// TestEqualsExpansionComposite: `=cmd` becomes a path here, and a name that
// resolves to nothing is reported without a colon and abandons the script.
func TestEqualsExpansionComposite(t *testing.T) {
	t.Parallel()
	if got, _ := answersRun(t, `echo =ls`); !strings.HasSuffix(strings.TrimSpace(got), "/ls") {
		t.Errorf("=ls should expand to a path, got %q", got)
	}
	out, st := answersRun(t, `echo =nosuchcommand_xyz; echo after`)
	if strings.Contains(out, "after") {
		t.Errorf("the script continued: %q", out)
	}
	if !strings.Contains(out, "nosuchcommand_xyz not found") {
		t.Errorf("got %q", out)
	}
	if st != 1 {
		t.Errorf("status = %d, want 1", st)
	}
}

// TestTraceShowsTheForAssignment: this preset's trace prints the assignment a
// `for` iteration made — with the name-and-line prefix, and without the
// trailing space it puts on an assignment that stands alone as a command.
func TestTraceShowsTheForAssignment(t *testing.T) {
	t.Parallel()
	out, _ := answersRun(t, `set -x; for i in 1 2; do echo $i; done`)
	if !strings.Contains(out, "> i=1\n") || strings.Contains(out, "for i in") {
		t.Errorf("got %q, want an assignment and no header", out)
	}
}

// TestWordings runs the failures whose sentences are this shell's own.
func TestWordings(t *testing.T) {
	t.Parallel()
	out, _ := answersRun(t, `readonly r=1; r=2`)
	if !strings.Contains(out, "read-only variable: r") {
		t.Errorf("readonly: got %q, want it to contain %q", out, "read-only variable: r")
	}
}

// A `test` diagnostic is written by the builtin under whichever of its two
// names was typed, so no wording may spell one of them itself. This dialect
// names the builtin in the location prefix instead, so its wordings carry no
// name at all.
func TestNoTestWordingSpellsItsOwnName(t *testing.T) {
	t.Parallel()
	d := zsh.Diagnostics()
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

// TestALocalDoesNotCarryTheExportAttribute: a local shadowing an exported
// name hands a child nothing at all under that name here, where bash and dash
// hand it the local's value. The attribute is the local's to lose — the outer
// name is exported again the moment the function returns.
func TestALocalDoesNotCarryTheExportAttribute(t *testing.T) {
	t.Parallel()
	out, _ := answersRun(
		t,
		`export FOO=bar; f() { local FOO=baz; /usr/bin/env | grep '^FOO=' || echo "(none)"; }; f; /usr/bin/env | grep '^FOO='`,
	)
	if strings.Contains(out, "FOO=baz") {
		t.Errorf("got %q, want the child told nothing under the name", out)
	}
	if !strings.Contains(out, "(none)") || !strings.Contains(out, "FOO=bar") {
		t.Errorf("got %q, want nothing inside and the outer value after", out)
	}
	// A local declared without a value is set-and-empty here, and is not
	// exported either — so this is the same answer by the other road, where
	// bash and dash both tell the child something.
	out, _ = answersRun(t, `export FOO=bar; f() { local FOO; /usr/bin/env | grep '^FOO=' || echo "(none)"; }; f`)
	if !strings.Contains(out, "(none)") {
		t.Errorf("valueless: got %q, want the child told nothing", out)
	}
}

// TestAHangupEndsTheShellWithoutKillingIt is the composite this preset is
// alone in: an untrapped SIGHUP ends the script with 1 rather than with 128
// plus the number, and it runs the EXIT trap on the way out even though this
// shell does not run it for a signal that kills — which is the pair of facts
// that makes it an exit rather than a differently numbered death.
func TestAHangupEndsTheShellWithoutKillingIt(t *testing.T) {
	out, st := answersRun(t, "kill -HUP $$\necho after\n")
	if out != "" {
		t.Errorf("output %q, want the script to have stopped", out)
	}
	if st != 1 {
		t.Errorf("status %d, want 1", st)
	}
	out, st = answersRun(t, "trap 'echo bye' EXIT\nkill -HUP $$\necho after\n")
	if out != "bye\n" {
		t.Errorf("output %q, want the EXIT trap and nothing after", out)
	}
	if st != 1 {
		t.Errorf("status %d, want 1", st)
	}
	// The control, in the same preset: a signal that does kill leaves the
	// EXIT trap unrun and reports 128 plus the number.
	out, st = answersRun(t, "trap 'echo bye' EXIT\nkill -TERM $$\necho after\n")
	if out != "" {
		t.Errorf("output %q, want nothing — a death does not run the trap here", out)
	}
	if st != 128+15 {
		t.Errorf("status %d, want 143", st)
	}
}

// `$[expr]`, this shell's other arithmetic spelling and the older one.
//
// Measured 2026-09-06: `echo $[1+1]` is 2 here and in bash 5.3, bash 3.2 and
// bash as `sh`, and the same text is the literal `$[1+1]` in ksh93 and dash.
// Reading it as a glob is what made the failure `no matches found`, which
// points a person at globbing rather than at arithmetic (#900).
func TestTheOtherArithmeticSpelling(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, src, want string }{
		{"a sum", `echo $[1+1]`, "2\n"},
		{"a name", `x=5; echo $[x*2]`, "10\n"},
		{"in double quotes", `echo "[$[2+3]]"`, "[5]\n"},
		{"joined to a word", `echo a$[4+4]b`, "a8b\n"},
		{"a subscript inside", `a=(7 8 9); echo $[a[1]+1]`, "8\n"},
		{"nested in itself", `echo $[$[2+2]*2]`, "8\n"},
		{"in an operand", `echo ${p:-$[3*3]}`, "9\n"},
		{"single quotes make it text", `echo '$[1+1]'`, "$[1+1]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, st := answersRun(t, tc.src)
			if out != tc.want || st != 0 {
				t.Errorf("%s gave %q at %d, want %q at 0", tc.src, out, st, tc.want)
			}
		})
	}
}

// The three array axes #1571 and #1572 opened, pinned here as behavior so a
// preset edit cannot silently flip one — and this shell is the odd column in
// all three.
//
// `a+=x` over a name holding an array adds a *new element* after the last
// rather than joining the first: `typeset -a a=( 1 2 x )`, three elements,
// measured 2026-09-08 on 5.9.2, where bash and ksh93 have two. Note this is
// not the same question as `a+=(x)`, which every shell with arrays agrees
// about (#1502).
func TestAScalarAppendedToAnArrayAddsANewElement(t *testing.T) {
	t.Parallel()
	out, st := answersRun(t, `a=(1 2); a+=x; printf '[%s]' "${a[@]}"; echo " n=${#a[@]}"`)
	if want := "[1][2][x] n=3\n"; out != want || st != 0 {
		t.Errorf("got %q at %d, want %q at 0", out, st, want)
	}
}

// Both array letters given to a name already holding a scalar throw that value
// away and leave the name an empty compound: `b=1; typeset -a b` is
// `typeset -a b=(  )` and `b=1; typeset -A b` is `typeset -A b=( )`, both with
// `${#b[@]}` of 0 and `$b` empty. Measured 2026-09-08.
//
// This is the one column that loses the script's own value, and it was the
// answer this implementation gave every dialect — matching this shell by
// accident and losing the value in the other two at status 0 (#1572). The
// count is what is asserted, because it is the count that separates this
// answer from the other two.
func TestAnArrayLetterOverAScalarDiscardsTheValue(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, src string }{
		{"the array letter", `typeset -a b`},
		{"the table letter", `typeset -A b`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, st := answersRun(t, `b=1; `+tc.src+`; printf '[%s]' "${b[@]}"; echo " n=${#b[@]} v=[$b]"`)
			if want := "[] n=0 v=[]\n"; out != want || st != 0 {
				t.Errorf("got %q at %d, want %q at 0", out, st, want)
			}
		})
	}
}

// TestAnAssignmentThroughAnExpansionNamesAPositionalAndNotAList is #1541.
//
// The one column in the panel that *assigns* through the conditional
// operator: measured 2026-09-11 on 5.9.2, `set --; printf "<%s>" ${1:=abc}`
// is `abc` at status 0 and leaves `$1` holding it, where the other five
// refuse. `@` and `*` are refused here too, which is what makes it the
// positional alone rather than the whole family.
//
// The assertion on the assigning row is on `$1` afterwards: substituting the
// word and storing nothing looks identical on the line itself, and that is
// the wrong answer #1541 is about.
func TestAnAssignmentThroughAnExpansionNamesAPositionalAndNotAList(t *testing.T) {
	t.Parallel()
	out, st := answersRun(t, `set --; printf "<%s>" ${1:=abc}; printf "|one=%s" "$1"`)
	if out != "<abc>|one=abc" || st != 0 {
		t.Errorf("the positional = %q (status %d), want it stored at 0", out, st)
	}
	for _, tc := range []struct{ src, want string }{
		{`set --; printf "<%s>" ${@:=abc}`, "not an identifier: @"},
		{`set --; printf "<%s>" ${*:=abc}`, "not an identifier: *"},
	} {
		out, st := answersRun(t, tc.src+"\necho AFTER")
		if !strings.Contains(out, tc.want) {
			t.Errorf("%s = %q, want %q in it", tc.src, out, tc.want)
		}
		if strings.Contains(out, "AFTER") || st != 1 {
			t.Errorf("%s = %q (status %d), want the shell ended at 1", tc.src, out, st)
		}
	}
}

// TestAnEmptyParameterSubscriptIsInvalid is #1763.
//
// `invalid subscript` — the subscript machinery's own sentence, with no name in
// it and no bad-substitution wording around it — and the expansion is refused.
// Measured 2026-09-11 on 5.9.2.
//
// It refuses **whether or not the name exists**, which is the half that makes
// this a different question from the arithmetic site: there the same shell is a
// silent zero on a name nothing declared and `invalid subscript` on one that
// is set, and here it is the refusal either way.
func TestAnEmptyParameterSubscriptIsInvalid(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		`a=(5 6 7); echo "[${a[]}]"`,
		`s=hi; echo "[${s[]}]"`,
		`echo "[${nodecl[]}]"`,
		`a=(5 6 7); echo "[${#a[]}]"`,
		`a=(5 6 7); echo "[${a[]:-d}]"`,
	} {
		out, st := answersRun(t, src+"\necho AFTER")
		if !strings.Contains(out, "invalid subscript") || strings.Contains(out, "bad substitution") {
			t.Errorf("%s = %q, want `invalid subscript` and no substitution wording", src, out)
		}
		if strings.Contains(out, "AFTER") || st == 0 {
			t.Errorf("%s = %q (status %d), want the shell ended", src, out, st)
		}
	}
}

// The three-way axis is a form rather than an Answer, so it is pinned here
// beside the table rather than in it.
func TestTheDuplicationTargetErrorForm(t *testing.T) {
	t.Parallel()
	if got := preset.Semantics().DuplicationTargetError; got != interp.DuplicationTargetErrorEndsTheShellOnABuiltin {
		t.Errorf("DuplicationTargetError = %v, want %v", got, interp.DuplicationTargetErrorEndsTheShellOnABuiltin)
	}
}

// TestAnUnclosedBareSubscriptIsInvalid is #1757.
//
// A `[` directly behind an unbraced `$name` that the word never closes is
// refused, with the subscript machinery's own sentence and no name in it, and
// the input ends. Measured 2026-09-12 on 5.9.2 with `setopt noglob`, so a
// pattern that matches nothing cannot be what is being reported:
//
//	$a[1 2]     invalid subscript      the word ends at the blank
//	$a[         invalid subscript      and at the end of the word
//	x$a[1       invalid subscript      not only at the head of one
//	"$a[1"      invalid subscript      nor is it about quoting
//	$nosuch[1   invalid subscript      nor about the value
//
// The rest of the panel has no such construct and prints the brackets as
// text at 0, which is `array/a-subscript-without-braces-the-word-never-closes`
// and its pair. What is asserted here is this dialect's half: the wording,
// and that the shell stops.
func TestAnUnclosedBareSubscriptIsInvalid(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		`a=(xx yy zz); printf "<%s>" $a[1 2]`,
		`a=(xx yy zz); printf "<%s>" $a[`,
		`a=(xx yy zz); printf "<%s>" x$a[1`,
		`a=(xx yy zz); printf "<%s>" "$a[1"`,
		`printf "<%s>" $nosuch[1`,
	} {
		out, st := answersRun(t, "setopt noglob\n"+src+"\necho AFTER")
		if !strings.Contains(out, "invalid subscript") || strings.Contains(out, "bad substitution") {
			t.Errorf("%s = %q, want `invalid subscript` and no substitution wording", src, out)
		}
		if strings.Contains(out, "AFTER") || st == 0 {
			t.Errorf("%s = %q (status %d), want the shell ended", src, out, st)
		}
	}
}

// And the three shapes that are not it, in the same dialect and on the same
// line — a refusal that fired on any of these would be a shell that cannot
// print a bracket.
func TestWhatIsNotAnUnclosedBareSubscript(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ src, want string }{
		{`a=(xx yy zz); printf "<%s>" "${a}[1"`, "<xx yy zz[1>"},
		{`a=(xx yy zz); printf "<%s>" "$a]1["`, "<xx yy zz]1[>"},
		{`a=(xx yy zz); printf "<%s>" $a[1]`, "<xx>"},
		// The brackets are not a subscript here, so text with a `[` in it is
		// a word like any other — the other side of the axis, which is what
		// says the refusal above is the axis's answer and not the word's.
		{`a=(xx yy zz); setopt ksharrays; printf "<%s>" $a[`, "<xx[>"},
	} {
		out, st := answersRun(t, "setopt noglob\n"+tc.src)
		if st != 0 || out != tc.want {
			t.Errorf("%s = %q (status %d), want %q at 0", tc.src, out, st, tc.want)
		}
	}
}
