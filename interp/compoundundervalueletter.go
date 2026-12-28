// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// A declaration that adds a **value letter** over a name holding a compound
// variable folds the compound into a scalar: the tree's text — what `$c`
// answers — read through the letter, exactly as a scalar's text is.
//
// Measured 2026-12-28 from script files and `-c` alike under `env -i
// PATH=/usr/bin:/bin LC_ALL=C`, five runs each, AT&T ksh93u+ 2012-08-01
// (`/bin/ksh`):
//
//	                                         ksh93u+                       ours, before
//	typeset -i c=(a=1+1); typeset -p c       typeset -i c=2                typeset -i c=(a=1+1)
//	typeset -i c=(a=1+1) y=${c.a}            y=2                           y=0
//	typeset -i c=(a=1+1); echo "$a"          2                             empty
//	typeset -i c=(a=x)                       c=0                           the compound
//	typeset -i8 c=(a=9)                      typeset -i 8 c=8#11           the compound
//	typeset -F c=(a=1)                       typeset -F c=1.0000000000     the compound
//	typeset -E c=(a=1)                       typeset -E c=1                the compound
//	typeset -u c=(a=xy)                      typeset -u c=$'(\n\tA=XY\n)'  the compound
//	typeset -l c=(a=XY)                      typeset -l c=$'(\n\ta=xy\n)'  the compound
//	c=(a=1); typeset -i c                    typeset -i c=1                the compound
//	c=(a=1 b=2); typeset -u c                typeset -u c=$'(\n\tA=1\n\tB=2\n)'  the compound
//	typeset -i c=(a=1+1 b=3)                 arithmetic syntax error       the compound
//	typeset -i c; c=(a=1+1)                  the compound                  the compound
//	typeset -ia c=(1 2)                      typeset -a -i c=(1 2)         the same
//
// So **the declaration's letter decides**, and the minimal pair is the last
// two compound rows: the same letter and the same body, and only the line that
// *declares* the letter over the compound folds it — a later assignment to a
// name already carrying `-i` stores the compound as it is. That is the
// question AttributeRereadsTheValueItFinds already asks of a scalar
// (`FOO=bar; typeset -i FOO` is 0 in ksh93), and a compound's value for it
// is the text `$c` reads: `(a=1+1)` is evaluated as the expression
// `( a=1+1 )`, which assigns `a` and answers 2, and `(a=1+1 b=3)` has two
// expressions on two lines with nothing between them, which is the syntax
// error. The members go with the mark, as they go wherever a compound is
// given another kind (see compoundVariableRetyped): `${!c.*}` is empty after.
//
// The width letters fold the text too, and their widths count characters as
// interp/justify does for any other value; ksh93's own count passes over the
// newline and the tab, which is a question about the width letters and not
// about the compound.
//
// The fold is at the utility, after every operand has been stored, so a later
// operand reads the members the body stored: `y=${c.a}` is `1+1` there, and
// it is `y`'s own letter that makes it 2. That is why a line with a value
// letter can be performed at its turn — see interp/compoundoperandinturn.go:
// the compound is stored at its turn, and the utility behind the walk finds
// it and folds it.
//
// A compound variable is the one column's, and the question it answers is
// asked already, so there is no new axis: the shells that keep a scalar's
// text under a new letter answer No and never fold here either.

// foldACompoundUnderAValueLetter folds the compound variable a declaration has
// just given a value letter, reporting whether the name was one.
func (r *Runner) foldACompoundUnderAValueLetter(name string) bool {
	if len(r.compoundVariable) == 0 || !r.isCompoundVariable(name) || !r.foldsElements(name) {
		return false
	}
	if !r.ask(r.sem().AttributeRereadsTheValueItFinds,
		"an attribute re-reading the value the name already holds") {
		return true
	}
	text := r.compoundVariableText(name)
	delete(r.compoundVariable, name)
	r.unsetCompoundMembers(name)
	folded, ok := r.attributeFolded(name, text)
	if !ok {
		// Refused, and the line's status says so: `command typeset -i
		// c=(a=1 b=2)` is 1 there, with `c` declared and holding nothing.
		r.assignFailed = true
		return true
	}
	r.varsPut(name, folded)
	return true
}

// compoundOperandStoredAtItsTurn reports whether this line's compound operand
// on name was stored at its turn, ahead of the utility now reaching its bare
// name. A compound on the old route is stored after the utility, so the name
// the utility sees still holds whatever stood before the line.
func (r *Runner) compoundOperandStoredAtItsTurn(name string) bool {
	for _, op := range r.arrayOperands {
		if op.applied && op.assign.Members != nil && op.assign.Name == name {
			return true
		}
	}
	return false
}
