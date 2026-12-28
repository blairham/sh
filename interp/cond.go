// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"errors"
	"regexp"
	resyntax "regexp/syntax"
	"strings"

	"github.com/blairham/sh/syntax"
)

// condStatusError is a condition operand that produced neither true nor false but
// a status of its own — `[[ -o name ]]` in the one dialect that refuses a
// name it does not have.
//
// An error rather than a third boolean because that is what already
// propagates the way the shells were measured to: `!` leaves it alone, which
// falls out of CondNot returning what it was given, and `&&` stops on it,
// which falls out of the short-circuit. Only `||` had to learn it.
//
// Error is never rendered — the complaint is written where the status is
// produced, because it is said even in the arrangements where the status is
// then thrown away.
type condStatusError struct{ code int }

func (c condStatusError) Error() string { return "condition option status" }

// testClause evaluates `[[ … ]]`. It exits 0 when the condition holds.
func (r *Runner) testClause(ctx context.Context, c *syntax.TestClause) error {
	return r.withRedirsOfABracketedCommand(ctx, c.Redirs, func() error {
		// The trace is opened here and closed on the way out, because the
		// shell that writes one line for the whole condition cannot write it
		// until the condition is over — and the shell that writes a line per
		// primary writes each of them from inside the walk below. One tracer
		// answers both; see condTrace.
		defer r.beginConditionTrace()()
		// And each primary's firing, where each fires. See condFiring.
		defer r.beginConditionFiring(c)()
		// The same clearing a compound command's heading does, and for the
		// same reason: an operand is expanded before the condition decides
		// anything, and a failure left over from the previous command would
		// abandon this one. See Runner.beginHeading.
		r.beginHeading()
		r.finishedConditionAbandoned = false
		r.condArithWhileFinishing = false
		ok, err := r.evalCond(ctx, c.Expr)
		if r.condFinishing {
			// The condition ran to its end after its arithmetic failed, and
			// what it came to is the status the line is abandoned with.
			r.condFinishing = false
			if err == nil {
				r.status = r.statusAfterAFinishedCondition(ok)
				r.abandonOverArithmetic()
				r.finishedConditionAbandoned = true
				return nil
			}
		}
		if r.unspecified {
			r.status = 2
			return nil
		}
		if err != nil {
			if errors.Is(err, errCondOperandFailed) {
				// An operand whose expansion failed, already complained
				// about where it failed and already ended whatever this
				// dialect ends. The status failedHeading left stands.
				return nil
			}
			// A status the condition produced for itself, already complained
			// about where it happened; anything else is a failure this
			// construct reports at 2.
			var cs condStatusError
			if errors.As(err, &cs) {
				r.status = cs.code
				return nil
			}
			r.diagf("%v\n", err)
			r.status = 2
			return nil
		}
		if r.ctl == controlExit {
			// The condition rejected its pattern outright and the shell is
			// being abandoned, so the status belongs to the refusal rather
			// than to a comparison that never finished. Measured, real zsh
			// exits 2 from `[[ x == (#Z)a ]]` and the answer would read as
			// the ordinary `1` for "did not match" without this.
			return nil
		}
		r.status = boolInt(!ok)
		return nil
	})
}

func (r *Runner) evalCond(ctx context.Context, c syntax.CondExpr) (bool, error) {
	switch x := c.(type) {
	case nil:
		return false, nil

	case *syntax.CondGroup:
		return r.evalCond(ctx, x.X)

	case *syntax.CondNot:
		// The `!` prints with the primary it negates rather than as a part of
		// its own: `[[ ! -z a ]]` is one line in every shell that has the
		// construct.
		r.traceConditionNot()
		r.notInFrontOfAPrimary(x.X)
		v, err := r.evalCond(ctx, x.X)
		return !v, err

	case *syntax.CondLogic:
		l, err := r.evalCond(ctx, x.X)
		if err != nil {
			// An operand that produced a status of its own rather than a
			// truth value. The combining operators read it as a status, so
			// `||` goes on to the right exactly as it would past a false and
			// the right-hand answer is the whole answer, where `&&` stops on
			// it. Measured on zsh: `[[ -o zzz || 1 == 1 ]]` is 0 and
			// `[[ 1 == 1 && -o zzz ]]` is 3.
			//
			// Only this error. A condition that failed for another reason —
			// a regular expression that will not compile — is a plain false
			// in all three shells, `!` flips it and `||` sees a false, so
			// widening this would be a change nothing measured asked for.
			var cs condStatusError
			if x.Op == "||" && errors.As(err, &cs) {
				r.traceConditionOp(x.Op)
				return r.evalCond(ctx, x.Y)
			}
			return false, err
		}
		// An action that unwound at the left primary's firing ends the
		// condition there. See condFiring.
		if r.condFiring != nil && r.ctl != controlNone {
			return l, nil
		}
		// Short-circuit, as everywhere else.
		if x.Op == "&&" && !l {
			return false, nil
		}
		if x.Op == "||" && l {
			return true, nil
		}
		// Recorded on the way *through* rather than on the way in, so an
		// operator whose right-hand side never ran leaves nothing in the
		// line. Measured: `[[ -n a || -n b ]]` traces `[[ -n a ]]` in zsh,
		// the one shell whose line could have held the whole expression.
		r.traceConditionOp(x.Op)
		return r.evalCond(ctx, x.Y)

	case *syntax.CondUnknown:
		return r.condUnknown(x)

	case *syntax.CondCompletion:
		return r.evalCondCompletion(ctx, x)

	case *syntax.CondUnary:
		v, err := r.evalCondUnary(x)
		r.fireTheConditionPrimary(ctx)
		return v, err

	case *syntax.CondBinary:
		v, err := r.evalCondBinary(x)
		r.fireTheConditionPrimary(ctx)
		return v, err
	}
	return false, arithError{msg: "unsupported condition"}
}

// condUnknown refuses a condition the grammar accepted and this shell cannot
// name: a known operator standing with the wrong number of operands, or a
// `-word` that is no condition here at all.
//
// The refusal the grammar handed on rather than made — see
// syntax.Dialect.ConditionIsResolvedWhenItRuns, which is what lets the
// condition parse at all, and #965. The operator is named and nothing else
// is: measured on zsh 5.9.2, `[[ -n ]]`, `[[ -n x y ]]` and `[[ -n x -z "" ]]`
// are all `unknown condition: -n`, so it is the operator's name and not the
// surplus word's.
//
// One sentence for both shapes because that shell gives one: `[[ -Q x ]]`,
// `[[ -R x ]]` and `[[ -bogus x ]]` are `unknown condition: <word>` at the
// same status and in the same position, measured 2026-09-22 (#4261). A second
// refusal written beside this one would be the same complaint twice, and the
// two would drift.
//
// It ends the shell at 2, in every position measured — before a `||`, inside
// an `if` head, inside a function, inside a loop, from `-c` and from a script
// file — and the commands before it on the same line have already run, which
// is the whole difference this makes. The status is written here rather than
// left to FatalErrorStatusIsOne: that axis answers the *generic* fatal error
// and this refusal is 2 in the one shell that has it, where the same shell's
// generic answer is 1.
//
// **Every one of those positions is a lexical one, and the route is what
// decides the other half.** Borrowed text gives up *itself* and the shell
// carries on, which none of the rows above could show because none of them
// crossed that boundary. Measured 2026-09-29 on zsh 5.9.2, script files, with
// a second statement inside the borrowed text and a third after it:
//
//	eval "[[ -fail badly ]]; print inner"   inner never runs, `$?` is 2
//	  . ./f.zsh, the same two lines         inner never runs, `$?` is 126
//	f(){ eval "…" }; f; print after         the function runs on, at 0
//	the same two lines at the top level     the shell ends
//
// So this is an ordinary fatal error and goes through the ordinary door with
// a number of its own. It reached stopTheShell before, which raises the same
// controlExit without marking it an *error* — and that mark is exactly what a
// boundary reading a file of its own tests to decide whether the give-up is
// its file's or the shell's. The readonly refusal one line away was already
// right on all four rows, which is what says the mechanism was there and this
// site was not using it.
func (r *Runner) condUnknown(x *syntax.CondUnknown) (bool, error) {
	if ok, answered, err := r.namedCondition(x); answered {
		return ok, err
	}
	d := r.diag()
	r.diagf("%s\n", Wording(d.UnknownCondition, "unknown condition: %s", x.Op))
	status := orDefault(d.UnknownConditionStatus, 2)
	r.fatalAtStatus(status)
	// A status rather than a message, because the complaint is already
	// written: condStatusError is the shape testClause takes the number from
	// without saying anything further, and the shell has been stopped above.
	return false, condStatusError{code: status}
}

// namedCondition answers an infix `-word` condition a dialect has, before the
// refusal above is reached.
//
// The grammar hands every `-word` it does not know to CondUnknown, with the
// operand written in front of the operator kept in Left for exactly this —
// see syntax.CondUnknown. A dialect that has one of them answers here; the
// third result is whether it was answered at all, so an operator no dialect
// claims falls through to the sentence unchanged.
//
// `-regex-match` is the one, and it is handled in this package rather than
// registered from dialect/zsh because it *is* [Runner.regexMatch] — measured,
// byte for byte, against `=~` over eleven expressions. Reaching it through a
// dialect seam would mean a second copy of the operand reading, the empty
// operand refusal, the ERE validation, the leftmost-longest rule and the
// record, which is how two spellings of one question come to disagree. See
// [Semantics.RegexMatchCondition], which carries the measurement.
func (r *Runner) namedCondition(x *syntax.CondUnknown) (ok, answered bool, err error) {
	if x.Op != "-regex-match" || x.Left == nil || len(x.Words) != 1 {
		// The infix shape and nothing else. `[[ -regex-match abc ]]` is
		// `unknown condition: -regex-match` in the reference too, measured,
		// so a prefix spelling is not this condition written short.
		return false, false, nil
	}
	if !r.ask(r.sem().RegexMatchCondition, "the `-regex-match` condition") {
		return false, false, nil
	}
	if r.unspecified {
		return false, true, condStatusError{code: r.status}
	}
	if !r.infixConditionPresent(x.Op) {
		// The dialect has it and has not loaded it: the same refusal as a
		// condition it never had. See SetInfixConditionLoaded.
		return false, false, nil
	}
	// Both operands before either is expanded, which is the rule every other
	// primary here follows: the command a refused process substitution holds
	// is never started.
	for _, w := range []*syntax.Word{x.Left, x.Words[0]} {
		if e := r.condProcSubAllowed(w, false); e != nil {
			return false, true, e
		}
	}
	leftMarked, err := r.condRead(x.Left)
	if err != nil {
		return false, true, err
	}
	left := syntax.UnmarkArithValue(leftMarked)
	if r.condFinishing {
		// An expression read after a failure matches nothing, as `=~` does.
		return false, true, nil
	}
	// The same pair `=~` reads: the operand as it expanded, and the same
	// operand with everything the script quoted turned into letters. Which
	// of the two the matcher gets is the dialect's answer about quoting, and
	// it is the same answer, because this is the same operator.
	text, literal, digitClass, _ := r.condRegexOperand(x.Words[0])
	if r.condOperandFinishes() {
		return false, true, nil
	}
	if r.condOperandDidNotExpand() {
		return false, true, errCondOperandFailed
	}
	if r.conditionPrimaryWritten() {
		r.traceConditionPrimary(r.traceCondOperand(left), x.Op, r.traceCondOperand(text))
	}
	pat := text
	if x.Words[0].IsQuoted() && r.regexQuotingIsLiteral() {
		pat = literal
	}
	ok, err = r.regexMatch(pat, left, digitClass)
	return ok, true, err
}

// evalCondCompletion answers one of the four completion-context conditions —
// `-prefix`, `-suffix`, `-after` and `-between`.
//
// The grammar has them wherever a dialect asked for them and the *meaning* is
// the dialect's, because it is a question about a completion in flight and
// this package has no completion system. A dialect says what it means with
// Runner.SetConditionAnswer; nothing registered is the refusal below, which
// is also what a shell with the grammar and no completion system gives.
//
// **The refusal is what a completion condition reached anywhere else gets**,
// and it is fatal: measured 2026-09-12 over a script file on zsh 5.9.2, the
// line after it does not run and the status is 1. The sentence names neither
// the operator nor the operand — `[[ -prefix : ]]`, `[[ -prefix 'ab' ]]` and
// `[[ -prefix //(a|b)/ ]]` all get the same one.
//
// **Loading the module is not what decides this.** Measured 2026-09-19 on a
// fresh `zsh -f`, whose module listing is `zsh/main` alone: the sentence is
// identical before and after `zmodload zsh/complete`, so the conditions are
// the grammar's at all times and the state that matters is whether a
// completion is running (#3042).
func (r *Runner) evalCondCompletion(ctx context.Context, x *syntax.CondCompletion) (bool, error) {
	// Before any word is expanded, so the command a refused process
	// substitution holds is never started — the rule every other primary
	// here follows.
	for _, w := range x.Words {
		if err := r.condProcSubAllowed(w, false); err != nil {
			return false, err
		}
	}
	// Each operand as the matcher reads it: unquoted it is a pattern and
	// quoted it is a literal, which is measured inside a real completion and
	// is why the tree keeps words rather than strings. See ConditionAnswer.
	operands := make([]string, 0, len(x.Words))
	for _, w := range x.Words {
		operands = append(operands, r.patternOf(w))
	}
	if r.condOperandDidNotExpand() {
		return false, errCondOperandFailed
	}
	r.traceConditionPrimary(append([]string{x.Op}, operands...)...)
	if ask := r.conditionAnswers[x.Op]; ask != nil {
		if ok, answered := ask(r, ctx, x.Op, operands); answered {
			return ok, nil
		}
	}
	r.diagf("%s\n", Wording(r.diag().CompletionConditionOutsideCompletion,
		"condition can only be used in completion function"))
	r.stopTheShell()
	return false, condStatusError{code: 1}
}

func (r *Runner) evalCondUnary(x *syntax.CondUnary) (bool, error) {
	// Before the word is expanded, so the command a refused process
	// substitution holds is never started. The bare-word form arrives here
	// too, as `-n` over the word, which is what puts every operand of every
	// operator behind the one question.
	if err := r.condProcSubAllowed(x.X, false); err != nil {
		return false, err
	}
	// Nothing inside `[[ ]]` is split or globbed, so a word yields exactly
	// one operand however it was written — which is why `[[ -z $u ]]` needs
	// no quoting where the `[` builtin does.
	held := r.holdConditionLine("")
	// Read before the operand is, so `-v` can tell its own failure from one
	// an operand before it met.
	finishingAlready := r.condFinishing
	marked, err := r.condRead(x.X)
	held()
	if err != nil {
		return false, err
	}
	s := syntax.UnmarkArithValue(marked)
	if r.conditionPrimaryWritten() {
		r.traceConditionPrimary(x.Op, r.traceCondOperand(s))
	}
	switch x.Op {
	case "-n":
		return s != "", nil
	case "-z":
		return s == "", nil
	case "-t":
		// Whether this shell's descriptor is a terminal — the same question
		// `test -t` asks and the same answer, through the same helper. An
		// operand that is not a number is a question of its own first.
		if on, handled, failure := r.terminalTestArithmetic(s); handled {
			if failure != "" {
				return false, r.condArithFailed(r.diag().arithConstructFailure("[[", failure))
			}
			return on, nil
		}
		on, isNumber := r.terminalTest(s)
		if !isNumber &&
			r.ask(r.sem().TerminalTestRequiresANumber, "`[[ -t x ]]` refusing a non-number") {
			return false, arithError{msg: Wording(r.diag().testIntegerWording(s),
				"%[2]s: %[1]s: integer expected", s, "[[")}
		}
		return on, nil
	case "-v":
		// Whether a parameter is set, which is a question about the
		// parameter and not about its value: a name holding the empty
		// string is set. Shared with `test -v` — see parameterIsSet, where
		// the whole of the answer and its two axes are.
		//
		// The word rather than s, because the one thing this route has that
		// the builtin's does not is which brackets were written: see
		// condParameterIsSet.
		if r.condFinishing && finishingAlready && r.subscriptedSetTestEndsTheFinish(x.X) {
			// The failure an earlier operand met is over, and this operand
			// is read as though it never happened. See
			// Semantics.SubscriptedSetTestEndsTheFinish.
			r.condFinishing = false
			held := r.holdConditionLine("")
			marked, err := r.condRead(x.X)
			held()
			if err != nil {
				return false, err
			}
			s = syntax.UnmarkArithValue(marked)
		}
		if r.condFinishing {
			// The condition is finishing over a failure — this operand's,
			// or one before it — so the operand is not read a second time:
			// condParameterIsSet expands the word again, and that wrote the
			// failure again. Measured 2026-12-26 on zsh 5.9.3, the one
			// column that finishes: `[[ -v x[$((1+))] ]]` and `[[ -n
			// $((1+)) || -v x[$((2+))] ]]` each write the sentence once, on
			// `-c`, a script file and standard input (#7641).
			if !finishingAlready {
				// This operand's own failure, which asks about the name
				// written ahead of it. See nameWrittenAheadIsSet.
				return r.nameWrittenAheadIsSet(s), nil
			}
			return r.writtenNameIsSet(x.X, s), nil
		}
		set, err := r.condParameterIsSet(x.X, s)
		if err == nil && r.expandErr && r.ctl == controlNone && !r.unspecified &&
			r.conditionFinishesAfterAFailure() {
			// The failed lookup is a name that is not set, and the
			// condition runs on. See Semantics.ConditionFinishesAfterAFailure.
			r.expandErr, r.badSubscript = false, false
			r.condFinishing = true
			return false, nil
		}
		if err == nil && r.condOperandDidNotExpand() {
			// A subscript that would not evaluate has been reported where
			// it failed, and it ends what a failed expansion ends rather
			// than making the test false: `[[ -v 'a[1/0]' ]]; echo st=$?`
			// writes the division and nothing after it in bash 5.3.20, zsh
			// 5.9.2 and ksh93u+ alike, measured 2026-10-03 (#5579).
			return false, errCondOperandFailed
		}
		return set, err
	case "-R":
		// Whether the name is a **reference**, which is a question about the
		// binding rather than about what it points at: the reference answers
		// true and its target answers false. The same question `test -R`
		// asks and the same answer, through the same helper — the corpus case
		// puts the two spellings side by side so they cannot come apart.
		//
		// The grammar has already decided this word is an operator at all
		// (Dialect.NameReferenceTest); this asks the separate question of
		// whether the dialect answers it, which is what the builtin's gate
		// asks too.
		if !r.ask(r.sem().TestHasTheNameReferenceOperator,
			"`[[ -R r ]]` asking whether r is a name reference") {
			return false, nil
		}
		return r.isNameref(s), nil
	case "-o":
		// The shell's own option state, read through the dialect's namespace
		// — which for one of the panel is far wider than its `set -o` names.
		// A name this shell has is a plain true or false in all three that
		// have the operator; only a name none of them would know is a
		// question, and it is asked there and nowhere else.
		if on, known := r.conditionOption(s); known {
			return on, nil
		}
		if !r.ask(r.sem().UnknownConditionOptionIsAStatus,
			"`[[ -o ]]` given a name this shell does not have") {
			return false, nil
		}
		d := r.diag()
		// Said here rather than carried out in the error, because it is said
		// even when nothing downstream reports the status: `[[ -o zzz || 1
		// == 1 ]]` is 0 in zsh with the complaint already written.
		r.diagf("%s\n", Wording(d.UnknownConditionOption, "no such option: %s", s))
		return false, condStatusError{code: d.UnknownConditionOptionStatus}
	case "-N":
		// Written since last read — the same question `test -N` asks, the
		// same answer, and the same helper, exactly as the file tests below
		// share `fileTest`.
		//
		// Ungated here and gated there, which is not an oversight: every
		// shell that has `[[ ]]` has this operator, while dash and BusyBox
		// ash have the builtin without it, so the narrower set is the one
		// that needs an axis. `-a` immediately below is the same shape.
		return r.modifiedSinceRead(s), nil
	case "-e", "-a", "-f", "-d", "-s", "-r", "-w", "-x",
		"-b", "-c", "-p", "-S", "-g", "-u", "-k", "-L", "-h",
		"-O", "-G":
		// The file questions are `test`'s, answered by the same code: the
		// two constructs disagree about how an operand is obtained, never
		// about what the filesystem says about it. fileTest stats through
		// the gate, so a `[[ ]]` probe is as visible to a policy as the
		// builtin's — a file test is an existence oracle either way.
		return r.fileTest(x.Op, s), nil
	}
	return false, arithError{msg: "unsupported test " + x.Op}
}

func (r *Runner) evalCondBinary(x *syntax.CondBinary) (bool, error) {
	// Both operands, and the question is asked before either word is
	// expanded: a shell that refuses a process substitution must not have
	// started the command first, which is observable because the command has
	// side effects. The left is asked first for the same reason — the
	// operands are read left to right, so the sentence names the first of
	// them where a condition holds two.
	pattern := x.Op == "==" || x.Op == "=" || x.Op == "!="
	// The operator decides what a `<(` between brackets in an operand is, and
	// it is read before either word is expanded for the reason above: an
	// arithmetic comparison reads its operand's subscript as an expression, so
	// the substitution is not one and its command must never start. Measured
	// 2026-09-22 on bash 5.3.20 with `a=(1 2 3)`: `[[ a[1<(2)] -lt 9 ]]` holds
	// with nothing run, where `[[ a[1<(2)] = "a[1]" ]]` on the same word runs
	// the substitution's command. One word, two readings, and only the
	// operator parts them (#4253). See syntax.ProcSubstInSubscriptAsText.
	if condOpReadsArithmetic(x.Op) {
		x = &syntax.CondBinary{
			Op: x.Op,
			X:  syntax.ProcSubstInSubscriptAsText(x.X, false, r.lang().ProcSubstInSubscriptIsReprinted),
			Y:  syntax.ProcSubstInSubscriptAsText(x.Y, false, r.lang().ProcSubstInSubscriptIsReprinted),
		}
	}
	// The status the refusal leaves is a property of the **expression** and
	// not of the word the sentence names, which is measured: `[[ <(x) ==
	// <(y) ]]` and `[[ <(x) == >(y) ]]` both refuse the left one by name and
	// leave 2 and 1, differing only in what stands behind the operator.
	rightIsInput := pattern && wordOpensAnInputProcSubst(x.Y)
	if err := r.condProcSubAllowed(x.X, rightIsInput); err != nil {
		return false, err
	}
	if err := r.condProcSubAllowed(x.Y, rightIsInput); err != nil {
		return false, err
	}
	// The line as far as it has got, held while each operand expands, for a
	// substitution in one to write ahead of its own. See
	// Runner.holdConditionLine.
	held := r.holdConditionLine("")
	leftMarked, err := r.condRead(x.X)
	held()
	if err != nil {
		return false, err
	}
	left := syntax.UnmarkArithValue(leftMarked)

	if x.Op == "=~" {
		// A use loads the module the operator lives in, in the dialect that
		// keeps one. See SetRegexOperatorLoads.
		r.regexOperatorUsed()
	}
	if x.Op == "=~" && r.condFinishing {
		// An expression read after a failure matches nothing, whichever
		// side failed: `[[ ${(P)'a b'} =~ '' ]]` is 1 in the reference. See
		// Semantics.ConditionFinishesAfterAFailure.
		if spelled := r.diag().TraceRegexMatch; spelled != "" {
			r.traceConditionPrimary(r.wordAsWritten(x.X), spelled, r.wordAsWritten(x.Y))
		} else {
			r.traceConditionPrimary(r.traceCondOperand(left), x.Op, r.wordAsWritten(x.Y))
		}
		return false, nil
	}
	if x.Op == "=~" {
		// The one place the pattern language is regular expressions rather
		// than globs, and — like the glob operators below — a place where
		// the right operand has to be read a span at a time rather than as
		// the string it expands to. bash matches the **quoted portions** of
		// the expression as literal text and leaves the rest an expression,
		// so `[[ ab =~ ^"a"b$ ]]` holds: the `a` is a letter and the anchors
		// on either side of it are still anchors.
		//
		// This used to ask the *word* whether anything in it was quoted and
		// then escape the whole expanded value, which made one quote
		// anywhere in the operand turn every metacharacter in it into a
		// letter. Measured against bash 5.3.20, 2026-09-22 — the left column
		// is what that reading answered:
		//
		//	[[ ab  =~ ^"a"b$ ]]    was 1, is 0 — the anchors became letters
		//	[[ ab  =~ ^'ab'$ ]]    was 1, is 0
		//	[[ ab  =~ ^\ab$ ]]     was 1, is 0 — a backslash counts as a quote
		//	[[ axb =~ "a".b ]]     was 1, is 0 — and so did the `.`
		//	[[ aab =~ "a"a*b ]]    was 1, is 0
		//	[[ x   =~ [$"a"-z] ]]  was 1, is 0 — a quote inside a bracket
		//
		// The control that says the escaping still happens where it should
		// is the row a quote is *about*: `[[ axb =~ "a.b" ]]` is 1 and
		// `[[ a.b =~ "a.b" ]]` is 0, in bash and here alike.
		if spelled := r.diag().TraceRegexMatch; spelled != "" && r.condTrace != nil {
			// The column that writes the operands as the script spelled them
			// holds the whole primary that way. Measured 2026-10-30 on zsh
			// 5.9.2, `set -x; [[ a =~ $(echo a) ]]` is `+zsh:1> [[ a
			// -regex-match $(echo a)+zsh:1> echo a` (#6711).
			held = r.holdConditionLine(" " + r.wordAsWritten(x.X) + " " + spelled + " " + r.wordAsWritten(x.Y))
		}
		text, literal, digitClass, traced := r.condRegexOperand(x.Y)
		held()
		if r.condOperandFinishes() {
			return false, nil
		}
		if r.condOperandDidNotExpand() {
			return false, errCondOperandFailed
		}
		// The trace holds the operand as it expanded, without the escaping
		// the match is about to apply: bash traces `[[ ab =~ ab ]]` for
		// `[[ ab =~ "a"b ]]`, so the line says what the words came to rather
		// than how the matcher was told to read them.
		if !r.conditionPrimaryWritten() { //nolint:revive // empty-block: the chain's documented no-op case
			// Not tracing, so nothing below would be written: the operands
			// are not rendered for a line nobody prints.
		} else if r.diag().TraceConditionAsKsh93 {
			// One dialect traces the match as the pattern it is to that
			// shell: `==` and an extended-regex group. See the field.
			r.traceConditionPrimary(r.traceCondOperand(left), "==", "~(E)"+traced)
		} else if spelled := r.diag().TraceRegexMatch; spelled != "" {
			r.traceConditionPrimary(r.wordAsWritten(x.X), spelled, r.wordAsWritten(x.Y))
		} else {
			r.traceConditionPrimary(r.traceCondOperand(left), x.Op, r.traceCondOperand(text))
		}
		pat := text
		// bash treats a quoted portion as a literal string; ksh93 and zsh
		// keep it an expression, so quoting a regex is unportable in either
		// direction. Asked only where a quote was written, so the axis is
		// not consulted about a word that has nothing to quote.
		if x.Y.IsQuoted() && r.regexQuotingIsLiteral() {
			pat = literal
		}
		return r.regexMatch(pat, left, digitClass)
	}

	if pattern {
		if r.condFinishing {
			// Read after the failure, and so never expanded — and traced as
			// written: `[[ ${(P)'a b'} = y ]]` traces `'' = y`.
			r.traceConditionPrimary(r.traceCondOperand(left), x.Op, r.wordAsWritten(x.Y))
			return matchAfterAFailure(x.Op, left, x.Y.Spans), nil
		}
		if got, ok := r.plainQuotedMatch(x, left); ok {
			return got, nil
		}
		// Unquoted, the right operand is a pattern; quoted, a literal. Only
		// the spans still know which, which is why the tree keeps a word.
		reached := ""
		if r.condTrace != nil {
			reached = " " + r.traceCondOperand(left) + " " + x.Op + " "
		}
		held = r.holdConditionLine(reached)
		pat := r.patternOf(x.Y)
		held()
		if r.condOperandFinishes() {
			// The pattern is the word that failed, and is what was written
			// ahead of its first substitution.
			return matchAfterAFailure(x.Op, left, spansAheadOfItsSubstitutions(x.Y)), nil
		}
		// A pattern that did not expand is a failed operand like any other,
		// and ends what the dialect says a failed expansion ends: bash stops
		// a `-c` script at `[[ x == ${~p} ]]` with `bad substitution` at 1,
		// exactly as it stops at `echo ${~p}`, where this used to answer the
		// comparison and carry on.
		if r.condOperandDidNotExpand() {
			return false, errCondOperandFailed
		}
		// What the line holds, and in one column a second expansion for the
		// match. See Semantics.TracedConditionPatternIsExpandedTwice.
		tracedPat := pat
		if r.condTrace != nil && r.sem().TracedConditionPatternIsExpandedTwice == Yes {
			held = r.holdConditionLine(reached + r.tracePattern(tracedPat))
			pat = r.patternOf(x.Y)
			held()
			if r.condOperandDidNotExpand() {
				return false, errCondOperandFailed
			}
		}
		// The trace prints the pattern the matcher is about to be handed,
		// backslashes and all, rather than a quoted value — which is what two
		// of the three shells do and is the more informative of the two
		// renderings: `p='a*'; [[ abc == $p ]]` traces `a\*` where the
		// expansion is literal and `a*` where it is live, so the line says
		// which characters were patterns. It is also the only rendering that
		// costs nothing, since re-expanding the word to print it would run a
		// substitution in it twice (#1915). ksh93 quotes the unexpanded value
		// instead and is recorded rather than modeled.
		switch {
		case !r.conditionPrimaryWritten():
			// Not tracing: quoting both operands for a line nobody prints
			// was most of what a long comparison cost (#6363).
		case r.diag().TraceConditionAsKsh93:
			r.traceConditionPrimary(r.traceCondOperand(left), ksh93TraceOperator(x.Op), r.ksh93TracePattern(x.Y, tracedPat))
		default:
			r.traceConditionPrimary(r.traceCondOperand(left), x.Op, r.tracePattern(tracedPat))
		}
		got := r.matchPatternR(pat, left, patternInACondition)
		if x.Op == "!=" {
			return !got, nil
		}
		return got, nil
	}

	// Every other operator reads its right-hand side as a value. It is
	// expanded here rather than inside each branch because the trace holds
	// both operands and is written before the test is answered, which is
	// where every shell that has the construct puts it — and because the
	// expansion must happen exactly once however many readers it has.
	held = r.holdConditionLine("")
	rightMarked, err := r.condRead(x.Y)
	held()
	if err != nil {
		return false, err
	}
	right := syntax.UnmarkArithValue(rightMarked)
	if r.conditionPrimaryWritten() {
		r.traceConditionPrimary(r.traceCondOperand(left), x.Op, r.traceCondOperand(right))
	}

	switch x.Op {
	case "-eq", "-ne", "-lt", "-le", "-gt", "-ge":
		// The word-spelled operators compare numbers, and their operands are
		// *expressions* rather than literals: with `n=5`, `[[ n -eq 5 ]]`
		// holds, because the bare name is read the way `$(( n ))` reads it.
		// Every shell in the panel that has `[[ ]]` does this, so it is the
		// core's answer and not an axis — see condArith.
		//
		// `<` and `>` compare strings, which is why `[[ 10 > 9 ]]` is false
		// and `[[ 10 -gt 9 ]]` is true — the sharpest trap in the construct.
		l, err := r.condArith(r.conditionSubscriptText(leftMarked, left))
		if err != nil {
			return false, err
		}
		rv, err := r.condArith(r.conditionSubscriptText(rightMarked, right))
		if err != nil {
			return false, err
		}
		switch x.Op {
		case "-eq":
			return l == rv, nil
		case "-ne":
			return l != rv, nil
		case "-lt":
			return l < rv, nil
		case "-le":
			return l <= rv, nil
		case "-gt":
			return l > rv, nil
		}
		return l >= rv, nil

	case "-nt", "-ot", "-ef":
		return r.compareFiles(x.Op, left, right)

	case "<":
		return left < right, nil
	case ">":
		return left > right, nil
	}
	return false, arithError{msg: "unsupported test " + x.Op}
}

// condOpReadsArithmetic reports whether this comparison reads its operands as
// arithmetic expressions rather than as strings.
//
// The word-spelled six and nothing else: `<` and `>` compare strings, which is
// why `[[ 10 > 9 ]]` is false and `[[ 10 -gt 9 ]]` is true. Named here because
// the same set decides two things now — how the operands are compared, and
// whether a `<(` between brackets in one is a substitution at all — and a
// second list of the six is a second chance to write five.
func condOpReadsArithmetic(op string) bool {
	switch op {
	case "-eq", "-ne", "-lt", "-le", "-gt", "-ge":
		return true
	}
	return false
}

// condOperand expands a word to a single string. Nothing inside `[[ ]]` is
// split or globbed, so joining is the whole of it — with the one exception
// the vendor manual states, a word ending in a `(#q…)` group, which is
// measured and explained in interp/condqualifier.go.
//
// The pattern-match operators' right-hand side does not come through here:
// evalCondBinary reads it with patternOf, which is what keeps this exception
// off the one side the manual says it does not apply to.
func (r *Runner) condOperand(w *syntax.Word) string {
	// Marked as a condition's operand for the length of its expansion, so a
	// `set -u` refusal inside it can take the door every other failed
	// operand takes. See Runner.unsetOperandFinishesTheCondition.
	outer := r.expandingCondOperand
	r.expandingCondOperand = true
	defer func() { r.expandingCondOperand = outer }()
	if r.condWordQualifies(w) {
		return r.condGlobbedOperand(w)
	}
	// Marked, and every caller but the arithmetic one takes the marks
	// straight back off. A condition still holds the *word*, so it still
	// knows which of the brackets in the finished text a script wrote
	// unquoted — and that is the only stage at which anything can know it.
	// The two readings are one expansion, which is what the operand must
	// have however many readers it has.
	// A condition's operand protects every span that is not plain unquoted
	// text: a bracket behind a quote, and one out of an expansion, are both
	// content. Measured 2026-09-16 from a script file with `declare -A a;
	// a[']']=5`, and again 2026-09-22 over the other two spellings:
	// `[[ a[']'] -eq 5 ]]`, `[[ a["]"] -eq 5 ]]` and `[[ a[\]] -eq 5 ]]` all
	// hold in bash 5.3.20 and under that build as `sh`. It is bash's alone —
	// ksh93u+ 2012-08-01 says `a[]]: arithmetic syntax error` to the first of
	// them, and reads the same subscript inside `(( ))` perfectly well — so
	// which of the two readings is taken is the dialect's, and the marking is
	// only what makes both available. See
	// Semantics.ConditionArithmeticReadsTheWrittenSubscript and
	// conditionSubscriptText, which asks it (#3302).
	//
	// A substring's range is the other caller of the same marking and does
	// **not** protect the same set — see rangeProtectsSpan.
	return r.markedSubscriptWord(w, func(syntax.Span) bool { return true })
}

// condRegexOperand expands a `=~` right operand once and gives back both
// readings of it: the text the word came to, and the same text with the
// **quoted spans** escaped so that a matcher reads them as letters.
//
// Two readings out of one pass, for the reason every other paired reading in
// this file is built that way: the operand must be expanded exactly once
// however many readers it has, and `[[ x =~ $(f) ]]` must not run `f` twice.
//
// Which spans are the expression's and which are text is the span's own
// quoting, and nothing else: unquoted literal text and the result of an
// unquoted expansion are both regular expression, and every other span is a
// string. That is the same split [Runner.patternSpan] makes for globs, with
// one difference that matters — a dialect can re-read an expansion's result
// as a *pattern*, and no dialect re-reads one as an expression, so there is
// no axis in the middle of this one.
//
// traced is the operand as the dialect that traces it as a pattern writes it
// — see Diagnostics.TraceConditionAsKsh93 and ksh93TraceEscape.
func (r *Runner) condRegexOperand(w *syntax.Word) (text, literal string, digitClass bool, traced string) {
	if r.condWordQualifies(w) {
		// A word that ends in a glob qualifier group has already matched
		// against the filesystem, so what comes back is a path and not
		// something a quote could have divided. See interp/condqualifier.go.
		t := syntax.UnmarkArithValue(r.condGlobbedOperand(w))
		return t, t, false, ksh93TraceEscape(t, false)
	}
	var b, tb strings.Builder
	text = r.wordTextNoSplit(w, func(s syntax.Span, part string) string {
		switch {
		case regexSpanIsLive(s):
			tb.WriteString(ksh93TraceEscape(part, false))
			// A `\d` the operand arrived with rather than one the script
			// wrote is the same escape and reaches the same engine, which
			// is measured: `r='za\db'; [[ za1b =~ $r ]]` matches in ksh93u+
			// and not in the other three columns, exactly as the written
			// spelling does.
			if !digitClass && regexHoldsDigitEscape(part) && r.regexReadsDigitClass() {
				digitClass = true
			}
			b.WriteString(part)
		case r.regexKeepsWrittenBackslash(s):
			// The backslash is the **engine's** in this dialect, so the pair
			// reaches it as it was written rather than as the letter quote
			// removal would otherwise take. Both readings keep it, because
			// both are handed to the same engine — see
			// Semantics.RegexKeepsAWrittenBackslash and, for the two letters
			// that were the narrow case of it,
			// Semantics.RegexDigitClassEscape.
			if regexHoldsDigitEscape(`\`+part) && r.regexReadsDigitClass() {
				// Asked for its own two letters rather than set for every
				// pair: a column could hand the backslash through without
				// reading `\d` as a class, and escapedOrdinary is the half
				// that decides what the engine does with those two.
				digitClass = true
			}
			b.WriteString(`\` + part)
			tb.WriteString(`\` + part)
			return `\` + part
		default:
			tb.WriteString(ksh93TraceEscape(part, true))
			// **Marked rather than escaped.** A backslash in front of a
			// quoted character is the right spelling everywhere but inside a
			// bracket expression, where a backslash is an ordinary member and
			// the rewrite that follows reads it as one — so `[[ \\ =~ [\.] ]]`
			// matched here and does not in the reference. The mark says the
			// character is the script's own wherever it lands, and nothing
			// reaches the engine holding one. See condRegexMark (#4173).
			markQuotedRegex(&b, part)
			if r.regexDoubleQuotedBackslashStands(s, part) {
				// The backslash is a **character** in this dialect rather
				// than a quote the shell takes, so what the engine is
				// handed is an escaped one. What stands behind it keeps
				// whatever it meant — see
				// Semantics.RegexDoubleQuotedBackslashStands.
				return strings.ReplaceAll(part, `\`, `\\`)
			}
		}
		return part
	})
	return text, b.String(), digitClass, tb.String()
}

// ksh93TraceAlwaysEscaped and ksh93TraceQuotedEscaped are the characters
// that shell's trace writes with a backslash in a pattern operand: the first
// set however they were written, the second only where the script quoted
// them. Measured 2026-10-04 on ksh93u+ 2012-08-01, a character at a time in
// `[[ abc =~ "aCb" ]]` and bare where it can be:
//
//	escaped however written   blank, tab, ; & < > $
//	escaped where quoted      * ? [ ] ( ) | \ { }
//	never escaped             ^ . # ~ ! = % , - @ + '
//
// so `^a.c$` is `^a.c\$`, `"a b"` is `a\ b` and `a|b` is `a|b` where
// `"a|b"` is `a\|b`.
const (
	ksh93TraceAlwaysEscaped = " \t;&<>$"
	ksh93TraceQuotedEscaped = "*?[]()|\\{}"
)

// ksh93TraceEscape writes part the way that trace writes a pattern operand's
// text, quoted saying whether the script quoted it.
func ksh93TraceEscape(part string, quoted bool) string {
	var b strings.Builder
	for i := 0; i < len(part); i++ {
		c := part[i]
		if strings.IndexByte(ksh93TraceAlwaysEscaped, c) >= 0 ||
			(quoted && strings.IndexByte(ksh93TraceQuotedEscaped, c) >= 0) {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}

// ksh93TraceOperator is a pattern operator as that trace spells it: `=` is
// written `==`, measured — `[[ abc = "a b" ]]` traces `[[ abc == 'a b' ]]`.
func ksh93TraceOperator(op string) string {
	if op == "=" {
		return "=="
	}
	return op
}

// ksh93TracePattern is a `==` or `!=` pattern operand as that trace writes
// it, from the pattern the matcher was handed (a backslash before each
// character the script quoted). A word with no expansion in it and no live
// pattern character is written as the value it is, quoted the way the trace
// quotes a value; anything else is written as a pattern, by ksh93TraceEscape.
// Measured 2026-10-04 on ksh93u+ 2012-08-01:
//
//	"a b"   'a b'      a\ b    'a b'     a" "b   'a b'      ""   ''
//	a"*"b*  a\*b*      "a b"*  a\ b*     $p      a\ b  (p='a b')
//	"$p"    a\ b       @(a|b)  @(a|b)    $p      a*    (p='a*')
func (r *Runner) ksh93TracePattern(w *syntax.Word, pat string) string {
	var value, traced strings.Builder
	live := false
	for i := 0; i < len(pat); i++ {
		c, quoted := pat[i], false
		if c == '\\' && i+1 < len(pat) {
			i++
			c, quoted = pat[i], true
		} else if strings.IndexByte("*?[(|", c) >= 0 {
			live = true
		}
		value.WriteByte(c)
		traced.WriteString(ksh93TraceEscape(string(c), quoted))
	}
	if !live && !spansHoldAnExpansion(w) {
		return r.traceCondOperand(value.String())
	}
	return traced.String()
}

// spansHoldAnExpansion reports whether any span of w is something other
// than text the script wrote.
func spansHoldAnExpansion(w *syntax.Word) bool {
	for _, s := range w.Spans {
		if s.Kind != syntax.Literal {
			return true
		}
	}
	return false
}

// regexKeepsWrittenBackslash reports whether this span of a `=~` operand is a
// backslash the **engine** reads rather than a quote the shell takes.
//
// **One axis, and it is Semantics.RegexKeepsAWrittenBackslash.** Whether a
// written backslash survives quote removal is this function's whole question,
// and the character behind it does not matter.
//
// Semantics.RegexDigitClassEscape used to be asked here too, for `d` and `D`
// alone, and is not any more: it is the *engine's* question — whether `\d`
// names a digit class once the engine has it — and a column can answer the
// two differently. BusyBox v1.37.0 is that column: its engine reads the
// class and its quote removal still eats a written backslash, so it answers
// that axis Yes and this one No, and asking it here would have made its
// written `za\db` a class it is not (#4991).
//
// **Backslash-quoted and nothing else**, which is measured rather than tidy:
// a double-quoted `"za\db"` is a different question with a different answer
// in each of the four columns, and neither axis here is asked about one.
// `[[ zadb =~ "za\db" ]]` is no in ksh93u+ and in bash 5.3.20, yes in zsh
// 5.9.2, and no in BusyBox v1.37.0 for a third reason — there the pair
// reaches the engine and `\d` is a digit class, so `[[ za1b =~ "za\db" ]]`
// is the row that matches. Four columns and three readings, none of them
// this one.
func (r *Runner) regexKeepsWrittenBackslash(s syntax.Span) bool {
	if s.Kind != syntax.Literal || s.Quoting != syntax.BackslashQuoted {
		return false
	}
	return r.regexKeepsEveryWrittenBackslash()
}

// regexDoubleQuotedBackslashStands reports whether a backslash written inside
// **double quotes** in a `=~` operand is a character of its own rather than a
// quote the shell takes off.
//
// A different span from [Runner.regexKeepsWrittenBackslash]'s and a different
// answer, which is measured: a backslash-quoted `a\.b` and a double-quoted
// `"a\.b"` are two constructs, and no column reads them alike.
//
// Asked only for a double-quoted run that actually holds a backslash, so an
// operand without one never reaches a dialect that left the axis unanswered.
//
// **The quoting test is defensive and no row can kill it**, which is written
// down so the next reader does not go looking for one. A backslash-quoted
// span arrives with the backslash in its [syntax.Quoting] rather than in its
// text, so `part` holds the bare character and the `Contains` guard below
// already declines it; and the one span where it would not — a
// backslash-quoted backslash — is taken by regexKeepsWrittenBackslash above
// in every dialect that answers this Yes. The test says which span this axis
// is about, and that is what it is for.
func (r *Runner) regexDoubleQuotedBackslashStands(s syntax.Span, part string) bool {
	if s.Kind != syntax.Literal || s.Quoting != syntax.DoubleQuoted ||
		!strings.Contains(part, `\`) {
		return false
	}
	return r.ask(r.sem().RegexDoubleQuotedBackslashStands,
		"a double-quoted backslash in a =~ operand standing for itself")
}

// regexKeepsEveryWrittenBackslash is the wide axis. See
// Semantics.RegexKeepsAWrittenBackslash.
func (r *Runner) regexKeepsEveryWrittenBackslash() bool {
	return r.ask(r.sem().RegexKeepsAWrittenBackslash,
		"a written backslash in a =~ operand belonging to the engine")
}

// regexReadsDigitClass is the axis, asked in the one wording both halves of
// it use. See Semantics.RegexDigitClassEscape.
func (r *Runner) regexReadsDigitClass() bool {
	return r.ask(r.sem().RegexDigitClassEscape, "a `\\d` in a =~ operand naming a digit class")
}

// regexHoldsDigitEscape reports whether this text carries a `\d` or a `\D`,
// which is the only thing Semantics.RegexDigitClassEscape can change — so an
// operand without one never asks it.
//
// A backslash behind another backslash is a literal backslash and the letter
// behind *that* is an ordinary letter, which is the reading unsupportedERE's
// scan already makes and for the same reason: `\\d` is not an escape, and a
// dialect that left the axis unanswered must not be refused for having
// written one.
func regexHoldsDigitEscape(text string) bool {
	for i := 0; i < len(text); i++ {
		if text[i] != '\\' || i+1 >= len(text) {
			continue
		}
		if c := text[i+1]; c == 'd' || c == 'D' {
			return true
		}
		i++
	}
	return false
}

// markQuotedRegex writes a quoted span of a `=~` operand with every character
// of it marked as the script's own.
//
// Per rune rather than per byte, so a mark never lands between the bytes of
// one character; and a mark the *value* held is doubled, which is the
// convention syntax.ArithValueMark set and the only way a NUL in a value can
// still be a NUL.
func markQuotedRegex(b *strings.Builder, part string) {
	for _, c := range part {
		b.WriteByte(condRegexMark)
		if c == condRegexMark {
			b.WriteByte(condRegexMark)
			continue
		}
		b.WriteRune(c)
	}
}

// regexSpanIsLive reports whether this span's metacharacters are the regular
// expression's rather than letters.
//
// The quoting is the whole of the reading, and a backslash counts: `\.` is a
// span of its own whose quoting says the script wrote a quote, which is why
// `[[ ab =~ ^\ab$ ]]` matches where a reading that only looked for quotation
// marks would have made the anchors literal too.
func regexSpanIsLive(s syntax.Span) bool {
	return s.Quoting == syntax.Unquoted
}

// conditionSubscriptText is which of the two readings of a comparison's
// operand the dialect takes: the one that still knows which brackets the
// script wrote, or the text as it stands once the word has been expanded.
//
// The two are the same string wherever no quoted or expanded span put one of
// the bytes a subscript scan reads into the operand, and that equality is
// what keeps the axis from being asked of `[[ n -eq 5 ]]`. See
// Semantics.ConditionArithmeticReadsTheWrittenSubscript.
func (r *Runner) conditionSubscriptText(marked, plain string) string {
	// Nothing to read the two ways: with no bracket anywhere in the operand
	// there is no subscript for a mark to change the extent of, and an
	// operand whose quoted spans carried none of the bytes a scan reads is
	// the same string either way. Both are the ordinary case, and neither
	// demands a dialect for a question that has no operand to ask it about.
	if marked == plain || !strings.Contains(plain, "[") {
		return plain
	}
	if r.ask(r.sem().ConditionArithmeticReadsTheWrittenSubscript,
		"a comparison operand being read as the subscript the script wrote") {
		return marked
	}
	return plain
}

// condArith reads a condition operand as an arithmetic expression, which is
// what the word-spelled comparisons compare.
//
// The word has already been expanded by the time it arrives, and it is *not*
// expanded again. That is measured rather than assumed: with `x=7; v='$x'`,
// `[[ v -eq 7 ]]` does not come to 7 in any shell in the panel — the
// arithmetic sees the two characters `$x` and blames them, bash naming them
// as its error token. So the expansion happens once, on the word, and what
// reaches here is text to be read as an expression.
//
// An empty operand is zero. `e=”; [[ e -eq 0 ]]` holds in bash and zsh, and
// the expression parser has no primary to offer for nothing at all, so the
// case is answered before it is asked.
func (r *Runner) condArith(text string) (int, error) {
	if r.condFinishing {
		// Read after the failure, which is 0 without being evaluated.
		r.condArithWhileFinishing = true
		return 0, nil
	}
	v, msg := r.conditionOperand(text)
	if msg != "" {
		if r.conditionFinishesAfterAFailure() {
			r.diagf("%s\n", r.diag().arithConstructFailure("[[", msg))
			r.condFinishing = true
			r.condArithWhileFinishing = true
			return 0, nil
		}
		return 0, r.condArithFailed(r.diag().arithConstructFailure("[[", msg))
	}
	return v, nil
}

// conditionFinishesAfterAFailure reports whether a `[[ ]]` that met an
// arithmetic failure runs to its end before the line is abandoned. Asked on
// the failure path only, behind the fatal answer it refines. See
// Semantics.ConditionFinishesAfterAFailure.
func (r *Runner) conditionFinishesAfterAFailure() bool {
	return r.sem().ConditionArithmeticErrorIsFatal == Yes &&
		r.ask(r.sem().ConditionFinishesAfterAFailure,
			"a `[[ ]]` running to its end after its arithmetic failed")
}

// conditionOperand is the reading itself: the value, or the dialect's worded
// complaint about text that would not read as an expression.
//
// Split from condArith because `[[ ]]` is not the only construct that reads an
// operand this way. One dialect's `test` and `[` do too, and they answer a
// failure differently — status 1 with the builtin's name in front of the same
// sentence, and the script runs on. See
// Semantics.TestBuiltinComparisonOperandsAreArithmetic.
func (r *Runner) conditionOperand(text string) (value int, failure string) {
	if strings.TrimSpace(text) == "" {
		return 0, ""
	}
	// Asked of the trimmed text and read from the untrimmed one: the answer
	// for an all-blank operand is zero, and everything else is an expression
	// whose complaint quotes the text as the condition held it. Reading the
	// trimmed text instead lost ksh93's blanks — ` 1/0 : divide by zero`
	// against `1/0: divide by zero` (#2010).
	// An operand arrives here already expanded, so a zero-padded numeral in
	// it is text the *word* carried rather than a literal the arithmetic
	// lexer read — which is the shape one shell reads in decimal. Measured
	// 2026-09-12 on ksh93u+: `[[ 010 -eq 10 ]]` holds and `(( 010 == 10 ))`
	// does not, and `[[ 1+010 -eq 9 ]]` holds too, so it is the *leading*
	// numeral alone and not the whole operand. That is the stored value's
	// reader, which is why this is the same axis read at a site that was
	// missing it rather than one of its own (#1867) — with the one difference
	// conditionLeadingNumeral records: here the zeros go in front of an `0x`
	// prefix as well, so `[[ 0x10 -eq 16 ]]` is false in that shell (#1627).
	text = r.conditionLeadingNumeral(text)
	if v, ok := plainDecimal(text); ok && !r.arithForcesFloat {
		// A plain decimal numeral reads as itself in every dialect, and it is
		// nearly every operand a loop compares: building a parser to read
		// `10000` was the bulk of what a `[[ $i -lt N ]]` cost (#6353). What
		// evaluating it would have left behind is left behind here too.
		r.lastArith = intNum(v)
		return v, ""
	}
	// An operand arrives already expanded — the doc above measures that with
	// `x=7; v='$x'`, which no column reads as 7 — so it is read as the
	// result it is. Reading it as a program left a `$` with no tree and no
	// complaint, which evaluated to a silent 0 where bash writes `$x:
	// arithmetic syntax error: operand expected` (#3303).
	tree, perr := r.readArithText(text, arithReadExpanded)
	// The text a complaint quotes back is the one a script would recognize,
	// which is this one without the marks: they are this implementation's
	// bookkeeping, and a refusal carrying one prints a stray NUL into the
	// log. The *reading* is done from the marked text, which is the whole
	// point of having it. See syntax.ArithValueMark.
	shown := stripArithValueMarks(text)
	if perr != nil {
		return 0, r.diag().ParseFailure(unmarkArithFailure(perr))
	}
	v, err := r.evalArith(tree)
	if err != nil {
		return 0, r.arithFailure(shown, err)
	}
	return v, ""
}

// condArithFailed reports an unreadable condition operand and says how the
// construct ends.
//
// The complaint is written here rather than carried out in the error because
// it is written either way, and only what happens next differs: two of the
// three shells with `[[ ]]` abandon the input and one lets the condition be
// false and goes on. Both leave the status at 1, so the status is the
// substrate's and the abandoning is the dialect's — which is why
// ConditionArithmeticErrorIsFatal is a single boolean and not a status.
func (r *Runner) condArithFailed(msg string) error {
	r.diagf("%s\n", msg)
	if r.ask(r.sem().ConditionArithmeticErrorIsFatal, "an unreadable operand of a `[[ ]]` comparison") {
		r.abandonOverArithmetic()
	}
	return condStatusError{code: 1}
}

// condProcSubAllowed refuses a process substitution standing as a condition's
// operand where the dialect does not have one there.
//
// Measured: bash performs it and matches against the path, which never
// matches anything a script would write down; zsh reads the word and then
// refuses it — `process substitution <(x) cannot be used here`; ksh93 refuses
// while reading and dash has no `[[ ]]` at all. Three shells say no and only
// the moment and the wording differ, which is the line between the axis and
// the Diagnostics vector.
//
// **Every operand, not only the one a comparison holds.** Measured 2026-09-18
// on zsh 5.9.2 over eight shapes — `[[ -e <(echo x) ]]`, `[[ -n <(echo x) ]]`,
// `[[ <(echo x) == x ]]`, `[[ b -nt <(echo x) ]]`, `[[ a =~ <(echo x) ]]`,
// `[[ ! -e <(echo x) ]]`, `[[ ( -e <(echo x) ) ]]` and the comparison this
// used to be asked at — and the refusal reaches all of them. It is lazy, so a
// short-circuit still hides one: `[[ x == y && -e <(echo x) ]]` runs the
// command in neither shell and answers 1 (#3280).
//
// rightIsInput says the right operand of a pattern comparison holds a `<(`,
// which is the one shape whose status differs — see condProcSubRefusal, where
// the measurement is. It is a property of the expression and not of the word
// this call is about.
func (r *Runner) condProcSubAllowed(w *syntax.Word, rightIsInput bool) error {
	if w == nil {
		return nil
	}
	for _, s := range w.Spans {
		if s.Kind != syntax.ProcSubstIn && s.Kind != syntax.ProcSubstOut &&
			s.Kind != syntax.ProcSubstFile {
			continue
		}
		answer := r.sem().ProcessSubstitutionInCondition
		if r.ask(answer, "a process substitution standing as a condition's operand") {
			return nil
		}
		if answer != No {
			// Unanswered: ask has already refused by name, and the refusal
			// is the substrate's rather than a shell's, so it stops at the
			// condition the way every other unanswered axis does.
			return condStatusError{code: 2}
		}
		r.diagf("%s\n", Wording(r.diag().ProcessSubstitutionNotInCondition,
			"process substitution %[1]s cannot be used here", procSubSource(s)))
		// And the input is abandoned, not merely this condition. Measured:
		// the rest of the command string does not run, and the status is
		// neither the 1 a condition that simply did not hold gives nor the
		// status this dialect gives an ordinary fatal error, so it is
		// written here rather than routed through either.
		r.stopTheShell()
		return condStatusError{code: condProcSubRefusal(rightIsInput)}
	}
	return nil
}

// condProcSubRefusal is the status a refused process substitution leaves
// behind in a condition.
//
// **One is the answer and 2 is the exception**, which is measured rather than
// a slip. 2026-09-18 on zsh 5.9.2, the only shell that reaches this wording,
// over fourteen shapes: every operand of every operator leaves 1 — `[[ -e
// <(x) ]]`, `[[ <(x) == a ]]`, `[[ b -nt <(x) ]]`, `[[ a =~ <(x) ]]`,
// `[[ a == >(x) ]]`, `[[ a == =(x) ]]` — and 2 comes back only where the
// **right** operand of a pattern comparison is the **input** spelling:
//
//	[[ a == <(echo hi) ]]        2       [[ a == >(echo hi) ]]   1
//	[[ a != <(echo hi) ]]        2       [[ a == =(echo hi) ]]   1
//	[[ <(x) == <(y) ]]           2       [[ <(x) == >(y) ]]      1
//	[[ <(x) == a ]]              1       [[ b -nt <(x) ]]        1
//
// The third pair on the left is what says the status belongs to the *right*
// operand and not to the word the sentence names: both of those refuse the
// left one by name and differ only in what stands behind the operator. The
// earlier reading of this had the direction wrong — `>(` was 2 and only the
// file spelling was 1 — which the six rows on the right now pin. Same
// sentence and the same abandoned input in all fourteen; `echo after` runs in
// none of them. It is a fact about one shell's word handling rather than
// about the panel, since no second shell reaches the wording at all, which is
// why it is written here beside it instead of becoming an axis nobody could
// answer twice.
func condProcSubRefusal(rightIsInput bool) int {
	if rightIsInput {
		return 2
	}
	return 1
}

// wordOpensAnInputProcSubst reports whether a word holds a `<(cmd)`, which is
// the one spelling the status above turns on. `>(cmd)` and `=(cmd)` are the
// other two and neither moves it.
func wordOpensAnInputProcSubst(w *syntax.Word) bool {
	if w == nil {
		return false
	}
	for _, s := range w.Spans {
		if s.Kind == syntax.ProcSubstIn {
			return true
		}
	}
	return false
}

// procSubSource is a process substitution as it was written. The span keeps
// its inside and its direction, and a diagnostic names the whole of it.
func procSubSource(s syntax.Span) string {
	open := "<("
	switch s.Kind {
	case syntax.ProcSubstOut:
		open = ">("
	case syntax.ProcSubstFile:
		open = "=("
	}
	return open + s.Value + ")"
}

// invalidRegex writes a pattern's refusal in the dialect's own words and
// answers the status it leaves, or nil where the dialect named neither and
// the substrate's own refusal stands. See Diagnostics.InvalidRegex.
func (r *Runner) invalidRegex(pat string, err error) error {
	d := r.diag()
	if d.InvalidRegex == "" && !d.InvalidRegexSaysNothing {
		return nil
	}
	if !d.InvalidRegexSaysNothing {
		r.diagf("%s\n", Wording(d.InvalidRegex, "", unmarkRegex(pat), regexFailureReason(err)))
	}
	return condStatusError{code: orDefault(d.InvalidRegexStatus, 2)}
}

// regexFailureReason is the reason POSIX regcomp gives for a pattern, read off
// whichever check refused it: the ERE validation, whose refusals carry their
// reason, or the engine's own parse, whose error codes map onto the same
// vocabulary. Empty for a code nothing here has been measured against.
func regexFailureReason(err error) string {
	var ne notAnEREError
	if errors.As(err, &ne) {
		return ne.reason
	}
	var se *resyntax.Error
	if !errors.As(err, &se) {
		return ""
	}
	switch se.Code {
	case resyntax.ErrMissingBracket:
		return "brackets ([ ]) not balanced"
	case resyntax.ErrMissingParen, resyntax.ErrUnexpectedParen:
		return "parentheses not balanced"
	case resyntax.ErrTrailingBackslash:
		return `trailing backslash (\)`
	case resyntax.ErrInvalidRepeatSize:
		return "invalid repetition count(s)"
	case resyntax.ErrInvalidRepeatOp, resyntax.ErrMissingRepeatArgument:
		return regexBadRepeat
	case resyntax.ErrInvalidCharRange:
		return regexBadRange
	case resyntax.ErrInvalidCharClass:
		return "invalid character class"
	}
	return ""
}

// regexMatch is `=~`: whether left holds a match for the extended regular
// expression pat, with the captures recorded the way the dialect names them.
// Shared by the conditional and by the `[[` that is a command, which differ
// in what a quoted pattern means and in nothing past that.
func (r *Runner) regexMatch(pat, left string, digitClass bool) (bool, error) {
	// An empty right operand is where the engine underneath shows
	// through. POSIX ERE, which the shells that refuse this are built
	// on, has no empty expression; Go's regexp compiles `` happily and
	// then matches the empty string at every position, so a global
	// replace over `abc` writes between every pair of characters
	// instead of doing nothing. The compile cannot report it, so the
	// emptiness is asked about before the compile rather than by it.
	if pat == "" && r.ask(r.sem().EmptyRegexOperandIsAnError,
		"an empty =~ right operand being an error") {
		// The sentence and the status are both the dialect's, and they do
		// not move together: one column calls it a failure of the construct
		// and the other a match that did not happen. See
		// Diagnostics.EmptyRegexOperand.
		d := r.diag()
		r.diagf("%s\n", Wording(d.EmptyRegexOperand,
			"invalid regular expression: empty (sub)expression"))
		return false, condStatusError{code: orDefault(d.EmptyRegexOperandStatus, 2)}
	}
	// The expression and the subject as the *engine* must see them,
	// which is not always as the script wrote them: the case fold is
	// narrowed to ASCII under a C or POSIX locale, and the only way to
	// narrow the engine's is to write the characters it must not fold
	// out of its reach. back maps an offset in the subject it matched
	// against back to an offset in the script's own. See regexmatch.go.
	// What a POSIX ERE is, over and above what the engine would compile: the
	// two bracket constructs it has and RE2 has not, rewritten; and the two
	// RE2 takes and ERE does not, refused. Both are silent wrong answers
	// otherwise — `[[ a =~ [[.a.]] ]]` compiled to a set of three characters
	// and missed, and `[[ a =~ (a|) ]]` matched where every shell in the panel
	// refuses the expression. See interp/regexere.go (#4173).
	// Validated before it is rewritten, because the rewrites deliberately
	// write constructs the validator refuses: a repetition of a repetition
	// becomes a non-capturing group, and `(?` is exactly the shape a POSIX ERE
	// has no atom for. Reading the finished pattern instead had the rewrite
	// tripping the check it had just been let through by.
	err := validERE(pat)
	expr := pat
	if err == nil {
		expr, err = asERE(pat, digitClass)
	}
	if err != nil {
		if refusal := r.invalidRegex(pat, err); refusal != nil {
			return false, refusal
		}
		// The pattern as the script wrote it and never the rewrite, which is
		// empty where the rewrite is what failed.
		// The pattern as the script wrote it, marks off: the message
		// quotes the operand back and a mark is this shell's own
		// bookkeeping.
		return false, arithError{msg: "invalid regular expression: " + unmarkRegex(pat)}
	}
	pat = expr
	expr, subject, back := r.regexOperands(pat, left)
	re, err := regexp.Compile(expr)
	if err != nil {
		if refusal := r.invalidRegex(pat, err); refusal != nil {
			return false, refusal
		}
		// The pattern as the script wrote it, never the folded spelling:
		// a script that never asked for `(?i)` must not read about one.
		// The pattern as the script wrote it, marks off: the message
		// quotes the operand back and a mark is this shell's own
		// bookkeeping.
		return false, arithError{msg: "invalid regular expression: " + unmarkRegex(pat)}
	}
	// Leftmost-**longest**, which is what a POSIX regular expression means
	// and is not what this package matches by default: `regexp` prefers the
	// leftmost match the first alternative reaches, so `[[ ab =~ a|ab ]]`
	// matched `a` where every shell with the construct matches `ab`. The
	// whole match is what a script reads back — the first element of the
	// record, and the parameters that report where it began and ended — so
	// the difference is a value carried forward rather than a status.
	//
	// Measured 2026-09-22 against bash 5.3.20, the record's first element:
	//
	//	[[ ab   =~ a|ab ]]      ab, where this package answered a
	//	[[ abc  =~ ab|abc ]]    abc
	//	[[ aaa  =~ a|aa|aaa ]]  aaa
	//
	// The rule is the expression's and not the dialect's: POSIX defines the
	// match this way and ERE is what all three columns with `=~` compile, so
	// there is nothing here for a semantics axis to hold.
	re.Longest()
	// The captures are the point of matching, not a by-product: element 0
	// is the whole match and the rest are the groups. The core records
	// them and a dialect names the record — see regexmatch.go.
	//
	// The offsets are asked for rather than the texts, because the two
	// records a dialect can ask for want different things out of one
	// match: the dense array wants the strings, and the reporting
	// parameters want where each span began and ended. Matching twice to
	// get both would be two answers to one question.
	loc := scriptOffsets(re.FindStringSubmatchIndex(subject), back)
	var m []string
	var took []bool
	if loc != nil {
		m, took = make([]string, len(loc)/2), make([]bool, len(loc)/2)
		for i := range m {
			if loc[2*i] >= 0 {
				m[i], took[i] = left[loc[2*i]:loc[2*i+1]], true
			}
		}
	}
	// The offsets and not the texts say which groups took part: a group that
	// matched the empty string and a group the match never reached are both
	// the empty string by the time they are elements.
	r.recordRegexMatch(m, took)
	r.publishRegexCapture(left, loc)
	return loc != nil, nil
}

// errCondOperandFailed is a condition whose operand did not expand: the
// complaint is already written and whatever the dialect ends is already
// ended, so testClause takes the status that was left and says nothing more.
var errCondOperandFailed = errors.New("condition operand did not expand")

// condOperandDidNotExpand reports whether the operand just expanded failed,
// and ends what a failed expansion ends in this dialect.
//
// The same question a compound command's heading asks, through the same
// helper, and that is the whole of why the panel needs no axis of its own
// here: a failed expansion is fatal in three of the four columns with the
// construct and is not in the fourth, which is already measured and already
// answered. Measured 2026-09-18, a script file under `env -i`, over
// `[[ $((1/0)) -eq 0 ]]` with a `printf` on either side of it:
//
//	bash 5.3.20, bash 3.2.57   the division is reported, the condition is
//	                           **false** at 1, and the script carries on
//	zsh 5.9.2, ksh93u+, ash    the division is reported and the script ends
//
// The condition is abandoned whole rather than the primary being false,
// which is what the two shapes past a plain reading say: `[[ ! $((1/0)) -eq
// 0 ]]` is 1 in bash rather than the 0 a negated false would give, and
// `[[ $((1/0)) -eq 0 || 1 -eq 1 ]]` is 1 rather than the 0 the right-hand
// side would give. The `||` that never reaches it is the control —
// `[[ 1 -eq 1 || $((1/0)) -eq 0 ]]` is 0 and starts no division at all.
//
// An **empty** operand is not this: `[[ "" -eq 0 ]]` and `[[ $nosuch -eq 0 ]]`
// are both 0 in bash, so the row is about the expansion having failed and
// not about the text it left behind — which is exactly what this shell used
// to answer, the failed expansion leaving an empty string that read as zero
// and made the comparison hold (#3556).
func (r *Runner) condOperandDidNotExpand() bool {
	return r.failedHeading()
}

// condRead is one operand of a condition, marked as condOperand marks it:
// the word expanded, or — where the condition is finishing over a failure —
// the word as the script wrote it, unexpanded. The error is
// errCondOperandFailed where the expansion failed and the failure ended what
// the dialect ends.
//
// One door for the operands that are strings, because the rule has three
// arms and every site would otherwise carry all three. See
// Semantics.ConditionFinishesAfterAFailure.
func (r *Runner) condRead(w *syntax.Word) (string, error) {
	if r.condFinishing {
		return r.wordAsWritten(w), nil
	}
	s := r.condOperand(w)
	if r.condOperandFinishes() {
		return r.writtenAheadOfItsSubstitutions(w), nil
	}
	if r.condOperandDidNotExpand() {
		return "", errCondOperandFailed
	}
	return s, nil
}

// condOperandFinishes reports whether the operand just expanded failed in the
// dialect whose condition runs to its end over that, and starts the finish
// where it did: the complaint is already written, and the rest of the
// condition is read without being worked out. See
// Semantics.ConditionFinishesAfterAFailure.
//
// Only a failure that set the expansion's flag and nothing more. `${x?}` and
// `${x:?}` have already ended the shell at a status of their own, which is
// what the reference does with them inside the brackets too: `[[ -z ${x?} ]]`
// ends a command string at 1 where `[[ -z ${(P)'a b'} ]]` ends it at 0.
func (r *Runner) condOperandFinishes() bool {
	if !r.expandErr || r.unspecified || r.ctl != controlNone {
		return false
	}
	if !r.ask(r.sem().ConditionFinishesAfterAFailure,
		"a `[[ ]]` running to its end after an operand would not expand") {
		return false
	}
	r.expandErr, r.badSubscript, r.badRange = false, false, false
	r.condFinishing = true
	return true
}

// writtenAheadOfItsSubstitutions is what a word whose expansion failed reads
// as, in the condition that finishes over the failure: the text the script
// wrote ahead of its first substitution, quotes and all, and nothing of the
// substitutions — not even one that had already expanded. Measured 2026-10-30
// on zsh 5.9.2 under `-c`: `[[ a$PATH${(P)'a b'} = a ]]` and `[[
// a${(P)'a b'}b = a ]]` hold, and `[[ 'a'${(P)'a b'} = "'a'" ]]` holds where
// `= a` does not.
func (r *Runner) writtenAheadOfItsSubstitutions(w *syntax.Word) string {
	ahead := spansAheadOfItsSubstitutions(w)
	if len(ahead) == len(w.Spans) {
		return r.wordAsWritten(w)
	}
	// From the source where it is in hand, because an opening double quote
	// belongs to no literal span and is still written ahead of the
	// substitution: `[[ -z "${(P)'a b'}" ]]` is 1 in the reference.
	text, _ := r.textInForce()
	if from, to := int(w.Start.Offset), int(w.Spans[len(ahead)].Pos.Offset); from >= 0 && from <= to && to <= len(text) {
		return text[from:to]
	}
	if len(ahead) == 0 {
		// Not the printer, which renders an empty word as the `''` it needs
		// to survive being read back.
		return ""
	}
	return syntax.PrintWord(&syntax.Word{Spans: ahead})
}

// subscriptedSetTestEndsTheFinish reports whether a `-v` over w, reached while
// the condition finishes over an earlier operand's failure, ends that finish.
// It does where w opens with an unquoted `name[` and the name is set, and no
// arithmetic comparison failed or was read since the failure. See
// Semantics.SubscriptedSetTestEndsTheFinish (#7728).
func (r *Runner) subscriptedSetTestEndsTheFinish(w *syntax.Word) bool {
	if r.condArithWhileFinishing || len(w.Spans) == 0 {
		return false
	}
	head := w.Spans[0]
	if head.Kind != syntax.Literal || head.Quoting != syntax.Unquoted {
		return false
	}
	name, _, bracket := strings.Cut(head.Value, "[")
	if !bracket || !isPlainName(name) {
		return false
	}
	if set, _ := r.parameterIsSet(name); !set {
		return false
	}
	return r.ask(r.sem().SubscriptedSetTestEndsTheFinish,
		"a `-v name[…]` ending the finish of a `[[ ]]` over a failure")
}

// nameWrittenAheadIsSet answers a `-v` whose own operand failed to expand, in
// the condition that finishes over that: whether the name written ahead of
// the operand's first substitution, up to its first `[`, is set.
//
// Measured 2026-12-26 on zsh 5.9.3 under `-c`, `(exit 3)` in front: `[[ -v
// x[$((1+))] ]]` exits 1 with x never created, and 0 once x holds `(a b)`,
// an empty array, the empty string, a scalar or a table, so holding the
// operand fixed, whether the name is set decides. `[[ -v x$((1+)) ]]` and
// `[[ -v x[$((1+))]y ]]` exit 0 with x set, and `[[ -v ${(P)'a b'}x[1] ]]`,
// with nothing written ahead, exits 1. `[[ ! -v x[$((1+))] ]]` exits 1. A
// script file and standard input exit 1 whatever the condition came to — see
// statusAfterAFinishedCondition (#7728).
func (r *Runner) nameWrittenAheadIsSet(ahead string) bool {
	name, _, _ := strings.Cut(ahead, "[")
	if !isPlainName(name) {
		return false
	}
	set, _ := r.parameterIsSet(name)
	return set
}

// writtenNameIsSet answers a bare `-v` reached while the condition finishes
// over an earlier operand's failure. The answer is whether the parameter its
// operand names, as written, is set. Only an operand written as one unquoted
// literal names a parameter: a quoted one, or one holding a substitution or a
// `[`, comes to false.
//
// Measured 2026-12-26 on zsh 5.9.3 under `-c`, with `x=1; a=(p q); set -- z`
// in front of `[[ -n $((1+)) || OPERAND ]]`. `-v x`, `-v 1`, `-v ?` and
// `-v -` exit 0, and so do `( -v x )` and `-v y[$((1+))] || -v x`. `-v y`
// exits 1. So with the operand's position fixed, whether the named parameter
// is set decides. `-v "x"`, `-v 'x'`, `-v \x` and `-v x""` exit 1, so quoting
// means the text is not a name. `! -v x` exits 1. A script file and standard
// input exit 1 whatever the condition came to; see
// statusAfterAFinishedCondition (#7804).
func (r *Runner) writtenNameIsSet(w *syntax.Word, s string) bool {
	if w == nil || len(w.Spans) != 1 {
		return false
	}
	sp := w.Spans[0]
	if sp.Kind != syntax.Literal || sp.Quoting != syntax.Unquoted || sp.Value != s ||
		strings.Contains(s, "[") {
		return false
	}
	set, _ := r.parameterIsSet(s)
	return set
}

// spansAheadOfItsSubstitutions is the run of literal spans a word opens with.
func spansAheadOfItsSubstitutions(w *syntax.Word) []syntax.Span {
	for i, s := range w.Spans {
		if s.Kind != syntax.Literal {
			return w.Spans[:i]
		}
	}
	return w.Spans
}

// matchAfterAFailure answers `=`, `==` or `!=` over a pattern read in a
// condition finishing over a failure. See patternAfterAFailure.
func matchAfterAFailure(op, left string, spans []syntax.Span) bool {
	text, live := patternAfterAFailure(spans)
	got := !live && left == text
	if op == "!=" {
		return !got
	}
	return got
}

// patternAfterAFailure is a pattern operand in a condition finishing over a
// failure, read from spans that are not expanded: the text they hold with the
// quotes taken off, and live where an unquoted span of it, or any
// substitution's written text, holds a pattern character. A live one
// matches nothing at all — `[[ ${(P)'a b'} = * ]]` is 1 and `!=` the
// opposite — and anything else compares as the literal it is, so
// `[[ -z ${(P)'a b'} && $nosuch = $nosuch ]]` holds. Measured 2026-10-30 on
// zsh 5.9.2 under `-c`; see Semantics.ConditionFinishesAfterAFailure.
func patternAfterAFailure(spans []syntax.Span) (text string, live bool) {
	var b strings.Builder
	for _, s := range spans {
		part := s.Value
		if s.Quoting == syntax.DollarSingleQuoted {
			// Its `$` is not a quote character and stays: `[[ -z
			// ${(P)'a b'} && $x = $'x' ]]` holds in the reference.
			part = "$" + part
		}
		if s.Kind != syntax.Literal {
			// What the script wrote for it, which is what stands in the
			// pattern when nothing was expanded. Printed unquoted, because
			// the quoting is the span's and not part of the text.
			bare := s
			bare.Quoting = syntax.Unquoted
			part = syntax.PrintWord(&syntax.Word{Spans: []syntax.Span{bare}})
		}
		if (s.Quoting == syntax.Unquoted || s.Kind != syntax.Literal) && strings.ContainsAny(part, "*?[(") {
			return "", true
		}
		b.WriteString(part)
	}
	return b.String(), false
}

// wordAsWritten is a word's text as the program spelled it: the slice of the
// running source it was read from, and the printer's rendering of it where
// the source is not in hand or the word did not come from it. The printer is
// the fallback and not the answer, because it re-escapes what the script
// left bare — `^a$` comes back as `^a\$`.
func (r *Runner) wordAsWritten(w *syntax.Word) string {
	text, _ := r.textInForce()
	if from, to := int(w.Start.Offset), int(w.Stop.Offset); from >= 0 && from < to && to <= len(text) {
		return text[from:to]
	}
	return syntax.PrintWord(w)
}

// statusAfterAFinishedCondition is the status a `[[ ]]` that ran to its end
// after a failure leaves the shell it abandons: the condition's own where what
// ends is a subshell or a command string's own text, and 1 where it is a
// script read from a file or standard input, or text `eval` or `.` was
// running. Measured 2026-10-03 on zsh 5.9.2 with `a=(x y z)` and `[[ ! -v
// 'a[1/0]' ]]`, whose condition holds:
//
//	-c, at the top                 exits 0
//	a script file, at the top      exits 1    and so does standard input
//	eval '…'; echo st=$?           st=1
//	( … ); echo st=$?              st=0       on both routes
//	f() { … }; f                   exits 0 under -c, 1 from a file
//
// so the route and the boundary decide it, and the condition only shows
// through where nothing between it and the exit says 1 (#5588).
//
// A loop between the condition and the exit says 1 as well, inside a subshell
// or not, which is the raiser refusalZeroIsRaisedBackToOne measured for a
// refused store. Measured 2026-12-26 on zsh 5.9.3 under `-c`, `x=(a b)` in
// front and `[[ -n x[$((1+))] ]]`, which holds: alone it exits 0, and inside
// `for i in 1; do …; done`, `while :; do …; break; done`, `while … ; do
// break; done` and a function called from a loop it exits 1, as does `( for
// i in 1; do …; done ); echo st=$?` with `st=1`; a function defined in a loop
// and called after it exits 0, so the loop running is what decides (#7728).
func (r *Runner) statusAfterAFinishedCondition(held bool) int {
	if r.loopDepth > r.subshellLoopFloor {
		return 1
	}
	if r.inSubshell || (r.Route == RouteCommandString && len(r.borrowed) == 0) {
		return boolInt(!held)
	}
	return 1
}
