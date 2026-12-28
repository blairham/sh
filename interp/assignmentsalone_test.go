// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"

	. "github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// assignmentsAloneScript runs commands made of assignments alone through
// everything simpleCommand answers for one: the status a substitution leaves,
// `$_`, a function's locals, `set -x`, the DEBUG and ERR traps,
// `set -e`, a readonly name, a value that will not expand, and a loop. A
// refusal is made inside a subshell, so it is part of the output both runs
// must agree on and the script carries on.
const assignmentsAloneScript = `p() { printf '<%s>' "$@"; echo; }
false; x=1; p "$?"
false; x=$(exit 3); p "$?"
false; X=$(exit 2) Y=$(exit 4); p "$?" "$X$Y"
echo a b >/dev/null; x=1; p "$_"
i=0; i=$((i + 1)); j=$((i * 5)); p "$i" "$j"
f() { local v; v=$1; w=$((v + 1)); p "$v" "$w"; }; f 4; p "$w"
set -x; tx=1 ty=$((tx + 1)); set +x
trap 'echo dbg' DEBUG; dx=1; trap - DEBUG
trap 'echo err' ERR; ex=$(false); trap - ERR
(set -e; sx=$(false); echo no); p "$?"
(readonly ro=1; ro=2; echo after); p "$?"
(bx=$(( } )); echo after); p "$?"
(nx=$((1 / 0)); echo after); p "$?"
x=1 && p and; x=$(false) || p or
cnt=0; while [ $cnt -lt 3 ]; do cnt=$((cnt + 1)); done; p "$cnt"
p end
`

// assignmentsAloneVectors are the readings the script is run under: the
// substrate's own, one where `$_` moves only between the lines the shell
// reads — the reading where a command run in this shell from inside an
// assignment's value must not count as the line's command — and one with the
// grammar for arrays and process substitution.
func assignmentsAloneVectors() map[string]struct {
	script string
	rows   []string
	enable func(*syntax.Dialect)
	setup  func(*Runner)
} {
	with := func(set func(*Semantics)) func(*Runner) {
		return func(r *Runner) {
			sem := *r.Semantics
			sem.UnderscoreTracksTheLastArgument = Yes
			sem.UnderscoreIsAParameterAtAll = Yes
			sem.TrapHasDebugCondition, sem.TrapHasErrCondition = Yes, Yes
			sem.DebugTrapRunsBeforeTheCommand, sem.ErrTrapRunsInSubshells = Yes, Yes
			if set != nil {
				set(&sem)
			}
			r.Semantics = &sem
		}
	}
	return map[string]struct {
		script string
		rows   []string
		enable func(*syntax.Dialect)
		setup  func(*Runner)
	}{
		"standard": {
			assignmentsAloneScript,
			[]string{"<0>\n<3>\n<4><>\n<>\n<1><5>\n", "<4><5>\n<5>\n", "dbg\n", "err\n", "<and>\n<or>\n<3>\n", "<end>\n"},
			nil, with(nil),
		},
		"arrays and substitutions": {
			assignmentsAloneGrammar,
			[]string{"<1><2><3>\n", "<end>\n"},
			func(d *syntax.Dialect) { d.ArrayLiteral, d.ProcessSubstitution = true, true },
			with(nil),
		},
		"input-level underscore": {
			assignmentsAloneInputLevel,
			[]string{"[two]\n"},
			func(d *syntax.Dialect) { d.CurrentShellSubstitution = true },
			with(func(s *Semantics) { s.UnderscoreMovesOnlyBetweenInputCommands = Yes }),
		},
	}
}

// assignmentsAloneGrammar is the rows that need more grammar than the
// substrate's: an array assigned alone, and a process substitution in an
// assignment's value, which is closed with the command it belongs to.
const assignmentsAloneGrammar = `p() { printf '<%s>' "$@"; echo; }
a=(1 2 3); p "${a[@]}"
x=<(echo ps) && p "$(cat "$x" 2>/dev/null || echo closed)"
p end
`

// assignmentsAloneInputLevel is the one reading of `$_` where only the lines
// the shell reads move it.
const assignmentsAloneInputLevel = `echo one two
x=${ echo a b; }
echo "[$_]"
`

// TestACommandOfAssignmentsAloneAnswersAsSimpleCommandDoes runs each of
// assignmentsAloneVectors with assignmentsAloneCommand on and off, and
// requires the same output and status (#6496).
func TestACommandOfAssignmentsAloneAnswersAsSimpleCommandDoes(t *testing.T) {
	for name, v := range assignmentsAloneVectors() {
		t.Run(name, func(t *testing.T) {
			run := func(on bool) (string, int) {
				was := SetAssignmentsAloneShortcutForTest(on)
				defer SetAssignmentsAloneShortcutForTest(was)
				return runGrammar(t, v.script, v.enable, v.setup)
			}
			full, fullStatus := run(false)
			short, shortStatus := run(true)
			if short != full || shortStatus != fullStatus {
				t.Errorf("with the shortcut:\n%s(status %d)\nwithout it:\n%s(status %d)", short, shortStatus, full, fullStatus)
			}
			// The rows the comparison leans on, so a script that stopped
			// early compares nothing.
			for _, row := range v.rows {
				if !strings.Contains(full, row) {
					t.Errorf("the script did not reach %q:\n%s", row, full)
				}
			}
		})
	}
}

// theRoadToNoWords is every method and field simpleCommand reaches on the
// runner outside its loops over the words and before it hands a command with
// no words to storeTheAssignmentsAlone — the statements a command of
// assignments alone passes through — as assignmentsAloneCommand was checked
// against it. A call added there is one assignmentsAloneCommand does not make:
// when this test fails, decide whether the new call can do anything for a
// command with no words, redirections or modifiers, make it in
// assignmentsAloneCommand if so, and then update the list.
var theRoadToNoWords = []string{
	"arrayOperandName", "arrayOperands", "beginGlobUnit",
	"ctl", "dashPrecommand", "declarationArgv", "declarationOperands", "declinesRmStar", "expandErr",
	"failedExpansion", "failedExpansionStatus", "fatal", "diag", "lastArg", "lastArgSet",
	"lexedSubscriptOperands", "noteInputLevelArgument", "nullCommand", "operandWasRejoined",
	"precommands", "rejoinedArrayOperand", "rejoinsArrayOperand", "scopeProcSubs", "sem",
	"sourceClosedSubscriptOperands", "startSimpleCommand", "status", "storeTheAssignmentsAlone",
	"traceEmptyCommand", "underscoreBeforeADeclarationsAssignment", "unspecified", "leadingModifierWords",
	// The DEBUG firing that waits for the words (#8001), which
	// assignmentsAloneCommand makes too, once the values are stored: a
	// command of assignments alone has nothing else to wait for. simpleCommand
	// hands the firing the declaration operands' positions as well (#8019),
	// which a command with no words has none of.
	"debugTrapWaitsForTheWords", "fireDebugTrapOverTheOperands", "running",
	// Whether that firing waits as well for a prefix stored ahead of the
	// redirections (#8019): a command with no words has no command for a
	// prefix to stand in front of, and assignmentsAloneCommand fires each
	// assignment itself. See Runner.fireDebugTrapOverTheAssignments.
	"debugFiresBehindThePrefix",
	// The hold for a refusal in the command's words (#6524, #6677), which a
	// command with no words never fills: no word reaches the pathname stage,
	// so nothing is held, raiseHeldRefusal raises nothing and nothing is
	// written. The entry and its restore are for a substitution in a later
	// word, which a command of assignments alone does not have.
	"armProgramGlob", "diagf", "disarmProgramGlob", "openWordList", "raiseHeldRefusal",
	"takeProgramGlobRefusal",
	// The pathname stage over the command's words, run once every word is
	// expanded (#6768): a command with no words holds no run of fields for
	// it, so it matches nothing and moves nothing.
	"pathnameStage",
	// The prefix's line a declaration's operand that would not expand left
	// held (#8087): only an operand holds it, and a command with no words has
	// none, so there is nothing to write.
	"writeHeldPrefixTrace",
	// The redirections a declaration's first assignment operand opens
	// (#8089): a command with no words has no operand to open them, so the
	// hold puts the enclosing command's aside and the put back hands them
	// back with nothing of its own to close.
	"holdTheRedirectionsOpenedAhead", "putBackTheRedirectionsOpenedAhead",
	// The kept declaration operand walks (#6373): the deferred hand-back
	// releases the command's walk, which a command with no words never starts
	// — startOperandsInTurn needs a declaration utility in argv — so it hands
	// back nil and releaseTurn keeps nothing.
	"spares",
}

// simpleCommandsPieces names the methods simpleCommand was split into for
// #7907, so that both of its road guards still read the road whole: where
// simpleCommand calls a piece, the guards read the piece's body as though it
// were written there. What a piece reaches is what the road reaches, and the
// piece itself is not a question of its own. A piece listed here and missing
// from runner.go fails both guards, as a road does.
var simpleCommandsPieces = []string{
	"callTheFunctionTheWordNames", "callAFunctionUnderItsPrefix", "runTheBuiltinTheWordNames",
	"runABuiltinUnderItsLinesRecords", "storeABuiltinsOperandsBehindIt", "traceThePrefixAheadOfTheRedirections",
	"giveUpOverAFailedRedirection", "putACommandsRedirectionsBack", "finishTheWordsAndHandThemOn",
	"runTheCommandItsWordsName", "walkAndTraceThePrefixAheadOfTheRedirections", "openTheRedirectionsAndTakeTheRoute",
	"takeTheRouteTheWordNames", "resolveAnEqualsWord", "theWordsAreGivenUp", "theWordsRule",
	"readAnAssignmentShapedWord", "takeADeclarationsOperand", "takeTheWordsAModifierAsks", "scanThePrecommands",
	"failedUnderTheWord", "readTheWordUnder", "failedUnderTheLastWord", "matchTheHeldWords",
	"anAssignmentOperandOfADeclaration",
}

// simpleCommandsRoad is simpleCommand's body, read from runner.go, and the
// runner's methods, so that the road can be followed into the pieces
// simpleCommandsPieces names. A piece simpleCommand's body ends in, as
// `return r.piece(…)`, is the rest of the body, so body holds that piece's
// statements in place of the return.
type simpleCommandsRoad struct {
	body    []ast.Stmt
	methods map[string]*ast.FuncDecl
}

func readSimpleCommandsRoad(t *testing.T) simpleCommandsRoad {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "runner.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	road := simpleCommandsRoad{methods: map[string]*ast.FuncDecl{}}
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv != nil && fn.Body != nil {
			road.methods[fn.Name.Name] = fn
		}
	}
	for _, p := range simpleCommandsPieces {
		if _, ok := road.methods[p]; !ok {
			t.Errorf("found no method %s, a piece of simpleCommand, in runner.go: update simpleCommandsPieces", p)
		}
	}
	if fn, ok := road.methods["simpleCommand"]; ok {
		road.body = road.spliced(fn.Body.List)
	}
	return road
}

// spliced is list with a closing `return r.piece(…)` replaced by the piece's
// own statements, spliced the same way.
func (road simpleCommandsRoad) spliced(list []ast.Stmt) []ast.Stmt {
	if len(list) == 0 {
		return list
	}
	ret, ok := list[len(list)-1].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return list
	}
	call, ok := ret.Results[0].(*ast.CallExpr)
	if !ok {
		return list
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return list
	}
	body := road.piece(sel)
	if body == nil {
		return list
	}
	return append(slices.Clone(list[:len(list)-1]), road.spliced(body.List)...)
}

// piece is the body of the piece a selector names, or nil where it names
// something else.
func (road simpleCommandsRoad) piece(sel *ast.SelectorExpr) *ast.BlockStmt {
	if id, ok := sel.X.(*ast.Ident); !ok || id.Name != "r" || !slices.Contains(simpleCommandsPieces, sel.Sel.Name) {
		return nil
	}
	if fn, ok := road.methods[sel.Sel.Name]; ok {
		return fn.Body
	}
	return nil
}

// selectors records every method and field n reaches on the runner, reading
// each piece it calls in place of the call.
func (road simpleCommandsRoad) selectors(n ast.Node, calls map[string]bool) {
	if n == nil {
		return
	}
	ast.Inspect(n, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if body := road.piece(sel); body != nil {
			road.selectors(body, calls)
			return true
		}
		if id, ok := sel.X.(*ast.Ident); ok && id.Name == "r" && !slices.Contains(simpleCommandsPieces, sel.Sel.Name) {
			calls[sel.Sel.Name] = true
		}
		return true
	})
}

// text is nodeText over n and over each piece it calls.
func (road simpleCommandsRoad) text(n ast.Node) string {
	var b strings.Builder
	b.WriteString(nodeText(n))
	ast.Inspect(n, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if body := road.piece(sel); body != nil {
				b.WriteString(road.text(body))
			}
		}
		return true
	})
	return b.String()
}

// TestTheAssignmentsAloneRoadIsTheOneItWasCheckedAgainst fails when what
// simpleCommand reaches around its word loop changes. See theRoadToNoWords.
func TestTheAssignmentsAloneRoadIsTheOneItWasCheckedAgainst(t *testing.T) {
	road := readSimpleCommandsRoad(t)
	body := road.body
	// The loops over the words, which a command with none never enters,
	// and the statement that hands such a command to
	// storeTheAssignmentsAlone; everything else up to it is the road.
	loops, handOff := map[int]bool{}, -1
	for i, s := range body {
		if rs, ok := s.(*ast.RangeStmt); ok {
			if sel, ok := rs.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "Args" {
				loops[i] = true
			}
		}
		if is, ok := s.(*ast.IfStmt); ok && handOff < 0 && strings.Contains(road.text(is.Body), "storeTheAssignmentsAlone") {
			handOff = i
		}
	}
	if len(loops) != 2 || handOff < 0 {
		t.Fatalf(
			"found %d loops over the words and the hand-off at %d in simpleCommand, want 2 and one: the guard is looking in the wrong place",
			len(loops),
			handOff,
		)
	}
	calls := map[string]bool{}
	for i, s := range body[:handOff+1] {
		if loops[i] {
			continue
		}
		road.selectors(s, calls)
	}
	got := make([]string, 0, len(calls))
	for name := range calls {
		got = append(got, name)
	}
	slices.Sort(got)
	want := slices.Clone(theRoadToNoWords)
	slices.Sort(want)
	if added, removed := difference(got, want), difference(want, got); len(added) > 0 || len(removed) > 0 {
		t.Errorf("simpleCommand's road to a command with no words now reaches [%s] and no longer [%s]: read "+
			"assignmentsAloneCommand against the change, then update theRoadToNoWords",
			strings.Join(added, ", "), strings.Join(removed, ", "))
	}
}

// nodeText is the names an AST node mentions, enough to recognize a call.
func nodeText(n ast.Node) string {
	var b strings.Builder
	ast.Inspect(n, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			b.WriteString(id.Name)
			b.WriteByte(' ')
		}
		return true
	})
	return b.String()
}
