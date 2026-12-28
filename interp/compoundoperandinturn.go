// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"strings"

	"github.com/blairham/sh/syntax"
)

// A declaration's **compound** operand is performed at its turn among the
// operands, like the scalar operands around it.
//
// Measured 2026-12-28 from script files and `-c` alike under `env -i
// PATH=/usr/bin:/bin LC_ALL=C`, five runs each, AT&T ksh93u+ 2012-08-01
// (`/bin/ksh`):
//
//	                                                      ksh93u+      ours, before
//	typeset c=(a=$(echo S1 >&2)) x=$(echo S2 >&2)         S1, S2       S2, S1
//	typeset c2=(a=1) y=${c2.a}                            y=1          y=
//	d=(a=9); function f { typeset d=(a=2) w=${d.a}; }     w=2          w=9
//	f() { typeset c=(a=2) w=${c.a}; }; c=(a=9); f         w=2          w=9
//	x=0; typeset c=(a=$x) x=5                             c.a=0        c.a=5
//	c=(z=9); typeset c=(a=1) y=${c.z}-${c.a}              y=-1         y=9-
//	typeset -A m=(p=1) z=${m[0].p}                        z=1          z=
//	typeset -r c=(a=1) y=${c.a}; readonly d=(b=2) w=${d.b} 1 and 2     both empty
//	command typeset -x c=(a=1) y=${c.a}                   y=1, refused y=, refused
//	typeset c[1]=(a=1) y=${c[1].a}                        y=1          y=
//	c=(a=1); command typeset c+=(b=2)                     (a=1;b=2), refused  (a=1), refused
//	typeset -r c=(z=9); command typeset x=1 c=(a=2) y=3   `+ x=1`, refused     `+ y=3` too
//	trap … EXIT; typeset c=(a=1) x=1 y=${q?boom}          c.a=1 at exit c.a empty
//	set -x; typeset c=(a=1) x=1                           `+ c.a=1` `+ x=1`    the other way
//
// So **the operand's position decides**, and the whole of the compound's
// store happens there: its substitutions run, its member lines are written,
// the name's old members are gone, a `function`-form body has its local and a
// table letter its table — all before the next operand's word is expanded —
// and a frozen name is refused there, ending the walk. The attribute letters
// still wait for the utility: `-r` freezes and `-x` refuses after every
// operand has been stored, which is why `y` reads the member in both rows. A
// walk that stops later keeps the compound, as the scalar operands before the
// stop are kept. That is the store
// interp/declarationinturn.go already makes for a scalar operand, and the one
// interp/declarationstoredahead.go makes for the whole line ahead of its
// redirections; the compound was the one operand it passed over.
//
// The construct is one column's, so this is a fact and not an axis: bash and
// zsh have no compound, and the walk that reaches only their array literals
// (Semantics.DeclarationArrayOperandsAreStoredInTurn) never gets here.
//
// # The declaration decides the scope, at the turn
//
// interp/compoundoperandorder.go says why the store could not simply move in
// front of the utility: the members have to land in the cell the declaration
// makes, or a compound in a function body lands on the caller's (#3824). That
// still holds, so what is run at the turn *is* the declaration, for this one
// operand: the utility over the operand's bare name with the container letters
// `-a`, `-A` and `-C`, and the operand store behind it — the same split
// interp/declarationstoredahead.go makes for a whole line. The utility behind
// the walk then runs over the bare names with every letter, finds the name
// declared and holding its members, and the store after it passes over the
// operand, which is marked applied.
//
// `export` and `readonly` make no binding of their own, so their compound is
// stored directly in the cell the name reaches — and so is a `typeset`'s
// where it makes none either: no container letter, and no local to make —
// at the top level, or over a name the running function has declared
// already, which the utility redeclares and leaves holding what it holds.
// That keeps such a compound line to one run of the utility.
//
// A line with any other letter keeps the old route, where the utility runs
// first: `-i` over a compound folds it to a number in ksh93u+ (`typeset -i
// c=(a=1+1)` lists as `typeset -i c=2`), which is a question about the
// letter and not about the turn.

// Letters a `typeset` line may carry and still have its compound operands
// performed at their turn: the container letters the declaration at the turn
// takes, and the attributes that wait for the utility without changing what
// the members are.
const lettersAtACompoundsTurn = lettersStoredAhead + "rxt" + lettersFoldingACompound

// The value letters, which fold a compound into its text at the utility
// behind the walk (interp/compoundundervalueletter.go), and the digits a
// base, a precision or a width is written with.
const lettersFoldingACompound = "iluEFLRZ0123456789"

// performCompoundOperandInTurn performs one compound operand where the walk
// reached it. Reports whether the walk goes on; handled is false where the
// line keeps the old route and the compound waits for the store after the
// utility.
func (r *Runner) performCompoundOperandInTurn(
	ctx context.Context,
	c *syntax.SimpleCmd,
	a *syntax.Assign,
	argv []string,
	turn *operandsInTurn,
) (goesOn, handled bool) {
	k := traceDeclarationUtilityWord(argv)
	if k >= len(argv) {
		return true, false
	}
	utility := argv[k]
	letters, ok := compoundTurnLetters(utility, argv[k+1:])
	if !ok || (a.Members == nil && lineCarriesAValueLetter(argv[k+1:])) {
		return true, false
	}
	// A freeze over a name holding nothing lets the body through, which is
	// interp/frozencompoundbody.go's exemption asked at the turn — of the
	// state in front of this command, as it is asked there.
	if r.nameIsFrozen(a.Name) && !r.declarationWouldShadow(a.Name) && !r.frozenNameTakesACompoundBody(a) {
		r.refuseReadonly(a.Name, assignedByDeclaration)
		turn.stop(r, argv)
		return false, true
	}
	// A literal holding a compound element is expanded here, as the walk
	// expands any literal operand; its bodies run as the store places them.
	// See interp/compoundelementinturn.go.
	var e *expandedAssign
	if a.Members == nil {
		if e, ok = r.expandACompoundElementLiteral(a, argv, turn); !ok {
			return false, true
		}
	}
	if utility == "typeset" && (letters != "" || r.operandMakesAFreshLocal(a.Name, argv)) {
		if !r.declareACompoundOperandAtItsTurn(ctx, c, a, e, argv[:k+1], letters) {
			turn.stop(r, argv)
			return false, true
		}
	} else {
		declaring := r.writingADeclarationsOperand
		r.writingADeclarationsOperand = true
		if e != nil {
			r.withPreparedValue(ctx, e)
		} else {
			r.assign(ctx, a)
		}
		r.writingADeclarationsOperand = declaring
	}
	if r.unspecified || r.givingUpAlready() || r.ctl != controlNone {
		turn.stop(r, argv)
		return false, true
	}
	if turn.applied == nil {
		turn.applied = turn.appliedBuf[:0]
	}
	turn.applied = append(turn.applied, a)
	return true, true
}

// compoundTurnLetters reads the option words of a declaration line whose
// compound operands are performed at their turn, and hands back the container
// letters the declaration at the turn takes. ok is false for a line that keeps
// the old route: a utility other than `typeset`, `export` and `readonly`, an
// option to either of the last two, or a letter outside
// lettersAtACompoundsTurn.
func compoundTurnLetters(utility string, words []string) (letters string, ok bool) {
	switch utility {
	case "typeset", "export", "readonly":
	default:
		return "", false
	}
	for _, w := range words {
		if w == "--" || len(w) < 2 || (w[0] != '-' && w[0] != '+') {
			break
		}
		if utility != "typeset" || w[0] != '-' {
			return "", false
		}
		for j := 1; j < len(w); j++ {
			ch := w[j]
			if strings.IndexByte(lettersAtACompoundsTurn, ch) < 0 {
				return "", false
			}
			if strings.IndexByte(lettersStoredAhead, ch) >= 0 && strings.IndexByte(letters, ch) < 0 {
				letters += string(ch)
			}
		}
	}
	return letters, true
}

// declareACompoundOperandAtItsTurn runs the declaration for one compound
// operand: the utility over its bare name with the container letters, and the
// operand store behind it, under the line's records — as
// interp/declarationstoredahead.go runs a whole line. lead is the words up to
// and including the utility's. Reports whether it succeeded.
//
// The line's operand records are set aside for the length of it, since the
// utility and the store read them, and the walk's state is the line's.
func (r *Runner) declareACompoundOperandAtItsTurn(
	ctx context.Context,
	c *syntax.SimpleCmd,
	a *syntax.Assign,
	e *expandedAssign,
	lead []string,
	letters string,
) bool {
	// The first word's builtin, as the line's own route runs it: `command`
	// runs the utility behind it.
	fn, isBuiltin := r.lookupBuiltin(lead[0])
	if !isBuiltin {
		return false
	}
	words := make([]string, 0, len(lead)+2)
	words = append(words, lead...)
	if letters != "" {
		words = append(words, "-"+letters)
	}
	words = append(words, a.Name)
	one := syntax.SimpleCmd{Assigns: []*syntax.Assign{a}, Start: c.Start, Stop: c.Stop}
	arrayOps, declOps, declArgv := r.arrayOperands, r.declarationOperands, r.declarationArgv
	rejoined := r.operandWasRejoined
	r.arrayOperands = []arrayOperand{{assign: a, at: len(words) - 1, expanded: e}}
	r.declarationOperands, r.declarationArgv = nil, words
	r.operandWasRejoined = false
	err := r.runABuiltinUnderItsLinesRecords(ctx, &one, words, fn, false)
	r.arrayOperands, r.declarationOperands, r.declarationArgv = arrayOps, declOps, declArgv
	r.operandWasRejoined = rejoined
	return err == nil && r.status == 0
}
