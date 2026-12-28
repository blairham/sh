// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strings"

	"github.com/blairham/sh/syntax"
)

// A declaration's array-literal operand holding a compound body as one of its
// elements — `typeset -A m=([k]=(a=1))`, `typeset a=((p=1) (q=2))` — performed
// at its turn among the operands.
//
// Where the walk stores every operand at its turn, ksh93 stores such a literal
// at its turn too, members and all, exactly as it stores a compound operand
// (interp/compoundoperandinturn.go). It traces the literal as the element
// writes it performs, in order, with a compound element written as its member
// lines and nothing else. This performed the bodies after the utility and
// wrote each compound element as an empty one, `+ m[k]=''`, in front of the
// command (#8094).
//
// Measured 2026-12-28 under `env -i PATH=/usr/bin:/bin LC_ALL=C`, five runs
// each from a script file and from -c, ksh93u+ 2012-08-01 (/bin/ksh):
//
//	typeset -A m=([k]=(a=1)) y=${m[k].a}             y=1
//	set -x; typeset -A m=([k]=(a=1)) y=1             + m[k].a=1  + y=1  + typeset -A m y
//	set -x; typeset -A m=([j]=v [k]=(a=1)) y=1       + m[j]=v  + m[k].a=1  + y=1  …
//	set -x; typeset -A m=([k]=(a=1) [j]=v) y=1       + m[k].a=1  + m[j]=v  + y=1  …
//	set -x; typeset -a a=([1]=(p=1) [2]=(q=2)) y=1   + a[1].p=1  + a[2].q=2  + y=1  …
//	set -x; typeset -a a=(x "y z" (p=1)) y=1         + a[0]=x  + a[1]='y z'  + a[2].p=1  …
//	set -x; typeset a=((p=1) x) y=1                  + a[0].p=1  + a[1]=x  + y=1  …
//	typeset -A m=([j]=old); typeset -A m=([k]=(a=1)) y=${m[j]}-${m[k].a}
//	                                                 y=-1
//	x=0; typeset m=([0]=(a=$x)) x=5                  the member reads 0, not 5
//
// A literal of words alone keeps the held route it had: `typeset -a a=(x y)`
// is still `+ a=( x y )` there, one line.

// literalHoldsACompoundElement reports whether an array-literal operand holds
// a compound body as one of its elements.
func literalHoldsACompoundElement(a *syntax.Assign) bool {
	for _, el := range a.Elems {
		if el.Nested != nil && el.Nested.Members != nil {
			return true
		}
	}
	return false
}

// lineCarriesAValueLetter reports whether a declaration's option words carry
// one of lettersFoldingACompound. Such a line keeps a literal holding a
// compound element on the held route: the value letter folds the literal's
// word elements as the utility stores them there, and a store at the turn,
// ahead of the letter, would leave them unfolded — `typeset -iA m=([j]=1+1
// [k]=(a=1))` lists `[j]=2` in ksh93u+.
func lineCarriesAValueLetter(words []string) bool {
	for _, w := range words {
		if w == "--" || len(w) < 2 || w[0] != '-' {
			return false
		}
		if strings.ContainsAny(w[1:], lettersFoldingACompound) {
			return true
		}
	}
	return false
}

// expandACompoundElementLiteral expands a literal operand holding a compound
// element at its turn, as the walk expands any literal operand, for the store
// at the turn to place. The member bodies are not run here: the store runs
// each where its element is placed. Reports whether the walk goes on.
func (r *Runner) expandACompoundElementLiteral(
	a *syntax.Assign,
	argv []string,
	turn *operandsInTurn,
) (*expandedAssign, bool) {
	tableAhead := tableLetterAmongTheOptions(argv)
	e := &expandedAssign{assign: a, elementsTracedAtTheirTurn: true}
	r.resolveLiteralOperandSubscript(a, e)
	if r.unspecified || r.givingUpAlready() {
		turn.stop(r, argv)
		return nil, false
	}
	parsed, ok := r.literalElems(a.Elems,
		r.literalReadsSubscripts(a.Name, a.Elems, a.Append),
		r.bareLiteralElementIsOneValue(a.Name, a.Elems, tableAhead))
	if !ok {
		r.keepWhatAFailedLiteralOperandStored(a, argv, parsed, tableAhead)
		turn.stop(r, argv)
		return nil, false
	}
	// Marked as a declaration's operand here rather than by the store, which
	// would mark a copy: the trace knows the list the store places by its
	// identity. See Runner.literalElems and Runner.traceStoredElementLine.
	for i := range parsed {
		parsed[i].operand = true
	}
	e.elems, e.elemsSet = parsed, true
	if r.tracing() {
		// Written by the store as it places each element, so nothing of the
		// literal goes in front of the command's line afterwards.
		e.elementLines = r.compoundElementLiteralLines(a, e)
		turn.traced[a] = true
	}
	return e, true
}

// compoundElementLiteralLines is a subscripted literal's element writes, one
// per element, with a compound element's line left empty: its member lines
// stand in its place. Nil where the literal is not one line per element — a
// positional one, whose lines Runner.traceElementPlacedAtItsTurn builds from
// the positions the store reaches.
func (r *Runner) compoundElementLiteralLines(a *syntax.Assign, e *expandedAssign) []string {
	lines, ok := r.traceLiteralAsElementWrites(a, e, r.diag())
	if !ok || len(lines) != len(e.elems) {
		return nil
	}
	for i := range e.elems {
		if e.elems[i].members != nil {
			lines[i] = ""
		}
	}
	return lines
}

// declarationLineSaysIndexed reports whether the store under way is a
// declaration's operand on a line carrying the indexed-array letter, which
// keeps a literal indexed where a plain element ahead of a nested one would
// retype it a table (nestingRetypesTheLiteral). Measured 2026-12-28 on ksh93u+
// 2012-08-01, five runs each from a script file and from -c:
//
//	typeset a=(x (p=1)); typeset -p a          typeset -A a=([0]=x [1]=(p=1))
//	typeset -a a; a=(x (p=1)); typeset -p a    typeset -A a=([0]=x [1]=(p=1))
//	typeset -a a=(x (p=1)); typeset -p a       typeset -a a=(x (p=1))
//	typeset -a a=(x (1 2)); typeset -p a       typeset -a a=(x (1 2) )
//
// So it is the letter on the same line, and not an indexed attribute the name
// already carries.
func (r *Runner) declarationLineSaysIndexed() bool {
	if !r.writingADeclarationsOperand {
		return false
	}
	k := traceDeclarationUtilityWord(r.declarationArgv)
	return k < len(r.declarationArgv) && indexedLetterAmongTheOptions(r.declarationArgv[k:])
}

// traceElementPlacedAtItsTurn writes the line of one element an indexed
// store has just placed at pos, where the literal being placed is a
// compound-element operand's held at its turn: the held line where the literal
// was subscripted, and otherwise the write at the position it reached. A
// compound element writes nothing of its own. parsed is the list the store is
// placing, and nothing is written unless it is the held literal's own.
func (r *Runner) traceElementPlacedAtItsTurn(name string, parsed []literalElem, el *literalElem, pos int, into Array) {
	e := r.expanded
	if e == nil || !e.elementsTracedAtTheirTurn || !r.tracing() || !sameElemList(e.elems, parsed) {
		return
	}
	if e.elementLines != nil {
		r.traceStoredElementLine(parsed)
		return
	}
	if el.members != nil {
		return
	}
	value := into.Get(pos)
	d := r.diag()
	var line string
	if el.nested != nil {
		line = r.traceNestedElementWrite(name, itoa(pos), false, value, d)
	} else {
		line = name + "[" + itoa(pos) + "]=" + r.traceQuote(value.scalar(), d.TraceQuoting, d.TraceMetacharacters)
	}
	r.awaitTraceTurn()
	r.traceLine(line, d)
	r.releaseTraceTurn()
}
