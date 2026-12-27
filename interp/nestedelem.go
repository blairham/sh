// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"fmt"
	"strings"

	"github.com/blairham/sh/syntax"
)

// nestElemLiteral is `a[i]=(p q)` where the literal becomes the element's own
// value rather than words spliced into the array around it.
//
// ksh93's answer, and the one the store had no shape for until Element grew a
// Nested field. The array keeps its length and the element stops being a
// string: `a=(x y); a[1]=(p q)` is still two elements, `${a[1]}` is `p`, and
// `typeset -p a` prints `typeset -a a=(x (p q) )`.
//
// Measured on ksh93u+ 2012-08-01, 2026-09-13, `env -i` with a scratch HOME:
//
//	a=(x y);   a[1]=(p q)   ${a[@]} -> x p     n=2
//	a=(x y z); a[1]=()      ${a[@]} -> x, an empty one, z    n=3
//	a=(x y);   a[1]+=(p)    typeset -a a=(x (p) )     the element was a string
//	a=(x y);   a[1]=(p q); a[1]+=(r)   typeset -a a=(x (p q r) )   and now not
//	s=abc;     s[1]=(p q)   typeset -a s=(abc (p q) )
//	unset a;   a[3]=(x y)   ${a[@]} -> x       n=1, the gap is no element
//	typeset -A h; h[a,b]=(x y)   typeset -A h=([a,b]=(x y) )
//
// The nested words are reachable both ways, and this comment said otherwise
// for longer than it was true. A second subscript in an **expansion** reads
// them — measured 2026-09-19, `a=(x y); a[1]=(p q)` then `${a[1][1]}` is `q`
// and `${a[1][0]}` is `p` here and on ksh93u+ 2012-08-01 alike, with the
// listing byte-identical beside them — which is what #2830 built and what
// interp/nestedchainsub.go is. It was a parse error when this construct
// landed, so `typeset -p` was the only way to see what had been stored; a
// comment left saying so makes the shell look less finished than it is. A
// second subscript on the left of an **assignment** is read too, and builds
// this same value by the other route: see interp/chainassign.go, which is
// `a[1][2]=v` (#2491).
//
// No range reading is asked for and that is not an omission: this dialect
// reads a subscript's comma as the arithmetic operator whose value is its
// right operand, so `a[2,3]=(x y)` is `a[3]=(x y)` — the same reading
// `a[2,3]=x` already takes here, reached by the same single-subscript route.
//
// The value is built on the side of the subscript elementLiteralBuilt says,
// and the subscript is read whole — words and arithmetic — on the other:
// `a[$(echo SUB >&2; echo 1/0)]=(p $(echo VAL >&2))` reports the division
// without writing VAL in the column that does this (#6675).
func (r *Runner) nestElemLiteral(a *syntax.Assign) {
	if len(a.Leading) > 0 {
		// A chain of subscripts in front of the literal: the walk the scalar
		// chain takes, with the literal as what lands at the end of it. It
		// read the last subscript alone and nested the literal one level
		// too shallow, under `f[2]` (#6733).
		r.assignChainedElementWith(a, func() (Element, bool) {
			return r.nestedLiteral(a.Name, a.Elems)
		})
		return
	}
	value, ok := elementLiteralBuilt(r, a, func() (Element, bool) {
		return r.nestedLiteral(a.Name, a.Elems)
	})
	if !ok {
		return
	}
	if r.assocDeclared(a.Name) {
		// A keyed table takes the same value under a key, which is the row
		// `h[a,b]=(x y)` measures — and it is not refused as a slice the way
		// the splicing dialect refuses it, because nothing here replaces a
		// span.
		key, keyed := r.subscriptReadAhead(a)
		if !keyed {
			key, keyed = r.assocAssignKey(a.Name, a.Index)
		}
		if !keyed {
			return
		}
		// A frozen table takes the literal under a key it holds, in one
		// shell, and refuses it under one it does not. See
		// interp/frozenliteral.go (#6833).
		_, keyThere := r.assocsAt(a.Name)[key]
		if r.frozenLiteralTaken(a, true, keyThere) { //nolint:revive // empty-block: the chain's documented no-op case
			// Lifted, and the store below goes ahead.
		} else if r.heldFreeze.assign == a && r.diag().FrozenElementRefusalNamesTheElement {
			// Refused under the key it came to: `k='p q'; a[$k]=(p)` over a
			// frozen table is `a[p q]: is read only`. See
			// Diagnostics.FrozenElementRefusalNamesTheElement (#6774).
			r.heldFreeze.spoken = a.Name + "[" + key + "]"
		}
		v, built := value()
		if !built {
			return
		}
		written := v
		if a.Append {
			v = keyedNestedAppended(r.assocsAt(a.Name), key, v)
		}
		r.storeAssocElement(a.Name, key, v)
		// The line says what was written, not what the key came to hold:
		// `a[n]+=(v)` traces `( v )` whatever was there.
		r.resolvedNestedElement(key, written)
		return
	}
	text, ahead := r.subscriptReadAhead(a)
	if !ahead {
		text = r.joinWord(a.Index)
	}
	// The subscript as written is what a boundary refusal quotes back, and it
	// is not the text the arithmetic reads — see subscriptSubject.
	subject := subscriptSubject(r.writtenIndex(a), text)
	var idx int
	var err error
	if at, ok := r.indexReadAhead(a); ok {
		idx = at
	} else {
		idx, err = r.subscriptValueAsWritten(subject, text)
	}
	if err != nil {
		r.fatal("%s\n", r.subscriptFailure(text, err))
		return
	}
	// A frozen indexed array takes the literal at any element, in one
	// shell. See interp/frozenliteral.go (#6833).
	if r.frozenLiteralTaken(a, false, false) {
		defer r.storeThroughTheFreeze(a.Name)()
	}
	v, built := value()
	if !built {
		return
	}
	r.storeArrayElement(a.Name, idx, subject, v, a.Append)
	if r.ctl == controlNone {
		r.resolvedNestedElement(itoa(idx), v)
	}
}

// nestedLiteral is the value a literal standing in an element's place builds.
//
// Through literalInto, the placement the whole-array spelling uses, so that a
// literal placing its own elements — `a[1]=([2]=z)` — nests an array with a
// gap in it rather than a dense one. Two spellings of one construct must not
// come to disagree about what a literal *is*; see literalWords, which is the
// same call for the dialect that splices.
func (r *Runner) nestedLiteral(name string, elems []*syntax.ArrayElem) (Element, bool) {
	parsed, ok := r.literalElems(elems, r.literalShapeReadsSubscripts(elems), false)
	if !ok {
		return Element{}, false
	}
	if table, keyed := r.nestedTable(parsed); keyed {
		// Subscripts that are keys build a table, as they do for a name.
		// See interp/nestedtable.go (#6778).
		return table, true
	}
	built, ok := r.literalInto(name, NewArray(0), 0, parsed, false)
	if !ok {
		return Element{}, false
	}
	// An empty literal is an empty *array* and not a nil one: `a=(x y z);
	// a[1]=()` leaves three elements there, the middle one reading back as a
	// newline between two parens. A nil Nested would have made it a string.
	if built == nil {
		built = NewArray(0)
	}
	return Element{Nested: built}, true
}

// storeArrayElement puts a whole value into one element of an indexed array,
// promoting a name that holds a string and appending where the operator says
// so.
//
// Not setArrayElem with an Element argument: that path asks
// subscriptSplicesCharacters, which is the dialect where a subscript on a
// string names a character — a question this construct never reaches, since
// the one dialect that nests promotes the string instead. `s=abc; s[1]=(p q)`
// is `typeset -a s=(abc (p q) )` there and not a splice into `abc`.
func (r *Runner) storeArrayElement(name string, idx int, subject string, value Element, appendTo bool) {
	a := r.elementsOfName(name, idx)
	if r.unspecified {
		return
	}
	pos, within := r.elemPos(a, idx)
	if !within {
		if idx < 0 && r.ask(r.sem().NegativeSubscriptPastTheStartInserts,
			"a negative subscript past the first element placing one in front of it") {
			r.storeArray(name, insertAtTheFront(a, value))
			return
		}
		if r.unspecified {
			return
		}
		r.fatal("%s\n", Wording(r.diag().BadArraySubscript,
			"%[1]s[%[2]s]: bad array subscript", name, subject))
		return
	}
	a.Set(pos, nestedAppended(a.Get(pos), value, appendTo))
	r.storeArray(name, a)
}

// storeAssocElement is the same write into a keyed table.
//
// A **produced** table is written through its own hook and never into the
// stored one, which is setAssocElem's rule and not a nicety: a stored table
// shadows the producer, so one assignment would turn a live view into a
// snapshot taken at that instant. The hook takes a string, so what it is
// handed is the element's scalar reading — the same bytes every other reader
// of a nested element gets. Reaching the producer with a flattened value beats
// storing the whole one where nothing will ever read it again.
func (r *Runner) storeAssocElement(name, key string, value Element) {
	if write, produced := r.dynamicAssocWriters[name]; produced {
		write(r, key, value.scalar(), true)
		return
	}
	a := r.assocsAt(name)
	if a == nil {
		a = AssocArray{}
		r.ownAssocs()
		r.assocsPut(name, a)
	}
	if key == "" {
		// The same warning every keyed store makes under the empty key —
		// `a[""]=(x y)` and a literal's `[""]=(p)` included. See
		// Runner.warnEmptyTableKeyTraced (#6684).
		r.warnEmptyTableKeyTraced()
	}
	r.ownAssocs()
	a = r.assocsAt(name)
	if _, had := a[key]; !had {
		r.assocKeySetChanged(name)
	}
	a[key] = value
	r.sweepElementCompounds(name)
	// Written to, so the name leaves the declared-only set — the same note
	// setAssocElem makes, and for the same reason.
	r.compoundWasAssigned(name)
	r.nameIsBack(name)
}

// nestedAppended is what `a[i]+=(p)` leaves, against what `a[i]=(p)` leaves.
//
// Measured, and the two halves do not follow from each other:
//
//	a=(x y); a[1]+=(p)               typeset -a a=(x (p) )
//	a=(x y); a[1]=(p q); a[1]+=(r)   typeset -a a=(x (p q r) )
//
// So the operator appends only where there is a nested array to append to. An
// element holding a *string* is replaced outright rather than becoming the
// first element of a new nested array — the `y` in the first row is gone, not
// nested — which is the row a symmetry argument gets wrong.
//
// The nested array is copied rather than written through, because an element
// read out of the store may be the one a saved scope is holding: see
// clonetables.go, where the outer maps are cloned a level at a time.
func nestedAppended(held, value Element, appendTo bool) Element {
	if appendTo && held.Table != nil && value.Table != nil {
		// A table joined by a table: the keys written land beside the ones
		// already there. See interp/nestedtable.go (#6778).
		return Element{Table: tableJoined(held.Table, value.Table)}
	}
	if !appendTo || held.Nested == nil {
		return value
	}
	out := NewArray(held.Nested.Len() + value.Nested.Len())
	for k, v := range held.Nested.All() {
		out.Set(k, v)
	}
	next := out.pastTheEnd()
	for _, k := range value.Nested.subscripts() {
		out.Set(next, value.Nested.Get(k))
		next++
	}
	return Element{Nested: out}
}

// listedElement is one element as a listing writes it: the quoted string, or
// the nested array spelled out.
//
// Nesting can only reach a listing in the one dialect whose axis builds it, so
// there is no question to ask here — an element that holds an array is written
// as an array wherever it turns up.
func (r *Runner) listedElement(e Element, place ListedValuePlace) string {
	if e.Kind == ElementDeclaredAndEmpty {
		// Declared and holding nothing, which is the one state whose
		// *listing* is the only place it differs from the value it looks
		// like: `[k]=` where an assigned empty string is `[k]=''`. No axis,
		// for the reason nestTrailingSpace carries none — only one column
		// can produce the state at all. See ElementDeclaredAndEmpty.
		return ""
	}
	if e.Kind == ElementHoldsACompound {
		// The compound's own body between its own parentheses, which is the
		// same writer `typeset -p c` uses over a bare name: the members are
		// joined with `;` and the last one takes no terminator, against the
		// blank-separated elements of the nested array standing beside it in
		// the same spelling. Measured, ksh93u+ 2012-08-01:
		//
		//	a[1]=(p=1 q=2)   typeset -a a=([1]=(p=1;q=2))
		//	b[1]=(x y)       typeset -a b=([1]=(x y) )
		//
		// and the trailing blank the second row has is nestTrailingSpace's,
		// which asks about the *nested array* an element holds and so
		// answers no for this one without being told.
		return "(" + r.compoundVariableBody(e.Str, true) + ")"
	}
	if e.Table != nil {
		return r.nestedTableListing(e.Table)
	}
	if e.Nested == nil {
		if e.listed != "" {
			// A float table's element at a precision of its own, which
			// only the listing writes. See keyedFloatElementListed.
			return r.declareQuoted(e.listed, place)
		}
		return r.declareQuoted(e.Str, place)
	}
	return r.nestedListing(e.Nested)
}

// nestedListing is a nested array as `typeset -p` writes it.
//
// The gap rule is the outer array's, reached by the same test: measured,
// `a=(x y); a[1]=([2]=z)` lists as `typeset -a a=(x ([2]=z) )`, so a nested
// array with a hole in it writes its subscripts exactly as a top-level one
// does. Written recursively rather than one level deep, because nothing in the
// construct stops at one.
func (r *Runner) nestedListing(a Array) string {
	subs := a.subscripts()
	gaps := r.arrayHasGaps(a)
	elems := make([]string, 0, len(subs))
	for _, i := range subs {
		if gaps {
			elems = append(elems, fmt.Sprintf("[%d]=%s", i, r.listedElement(a.Get(i), ListedValueAlone)))
		} else {
			elems = append(elems, r.listedElement(a.Get(i), ListedValueInAList))
		}
	}
	return "(" + strings.Join(elems, " ") + nestTrailingSpace(a.lastElement()) + ")"
}

// nestTrailingSpace is the one oddity in ksh93's listing of a nested array: a
// list whose **last** element holds a non-empty array is written with a space
// before the closing paren, and one whose last element is anything else is
// not.
//
// Measured rather than reasoned, on ksh93u+ 2012-08-01 through `od -c`, and it
// took six rows to state — every one of them is a row a simpler rule gets
// wrong:
//
//	a=(x y);   a[1]=(p q)              typeset -a a=(x (p q) )
//	a=(x y);   a[0]=(p q)              typeset -a a=((p q) y)
//	a=(1 2 3); a[1]=(p q)              typeset -a a=(1 (p q) 3)
//	a=(x y);   a[1]=()                 typeset -a a=(x ())
//	a=(x y);   a[1]=(p q); a[0]=(m n)  typeset -a a=((m n) (p q) )
//	a=(x y);   a[5]=(p q)              typeset -a a=([0]=x [1]=y [5]=(p q) )
//
// A rule that gave every nested element a trailing space writes two spaces in
// the fifth row; a rule that gave the list one unconditionally writes it in
// the second, third and fourth.
//
// Takes the last element rather than the list, so that the indexed and the
// keyed listing share the rule instead of each carrying a copy of it — a table
// nests too: `typeset -A h; h[a,b]=(x y)` is `typeset -A h=([a,b]=(x y) )`.
//
// No axis: only the dialect that nests can produce an element this answers
// for, so no other column can reach it.
func nestTrailingSpace(last Element, some bool) string {
	if some && (last.Nested.Len() > 0 || len(last.Table) > 0) {
		return " "
	}
	return ""
}

// lastElement is the element a listing writes last, and whether there is one.
func (a Array) lastElement() (Element, bool) {
	subs := a.subscripts()
	if len(subs) == 0 {
		return Element{}, false
	}
	return a.Get(subs[len(subs)-1]), true
}

// lastElement is the same for a keyed table, under the last key this
// implementation lists — which is its own sorted order and not the shell's,
// since none of them promises one. See AssocArray.keys.
func (a AssocArray) lastElement() (Element, bool) {
	keys := a.keys()
	if len(keys) == 0 {
		return Element{}, false
	}
	return a[keys[len(keys)-1]], true
}

// keyedNestedAppended is what `a[k]+=(p)` leaves under a table's key, which
// is not what the same operator leaves in an indexed array's element: a
// string already under the key becomes the first word rather than being
// replaced. Measured 2026-10-15 on ksh93u+ 2012-08-01:
//
//	typeset -A t; t[n]+=(w); t[n]+=(v)    [n]=(w v)
//	typeset -A t; t[s]=str; t[s]+=(q)     [s]=(str q)
//	typeset -A t; t[e]+=(q)               [e]=(q)
//	a=(x y); a[1]+=(p)                    a=(x (p) ) — see nestedAppended
//
// This kept only the words written, losing what the key held either way.
func keyedNestedAppended(t AssocArray, key string, value Element) Element {
	held, had := t[key]
	if !had {
		return value
	}
	if held.Nested == nil && held.Table == nil {
		held = Element{Nested: ArrayOf(Scalar(held.Str))}
	}
	return nestedAppended(held, value, true)
}
