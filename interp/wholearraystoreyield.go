// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// firedWholeArrayStoreRereads is the whole-array spelling of an assigning
// expansion whose store has just been made, rewritten to the plain read of
// the same list, in the dialect where that read is what the expansion yields.
// It reports false wherever the word is the answer: an element spelling, an
// indirection, a store that failed, and every dialect that substitutes the
// word. See Semantics.AFiredWholeArrayStoreYieldsTheList.
//
// Asked only once the store has landed and only where the two readings come
// to different text, which is the one place the columns disagree: a store
// one column refuses never reaches the question, an element spelling is the
// word in all of them, and a list that is now just the word — an unset name
// made a scalar, an empty array given one element — reads back as the word
// either way. `unset a; "${a[@]:=d}"` is `d` in every shell that stores.
func (r *Runner) firedWholeArrayStoreRereads(e *syntax.ParamExpr, word string) (*syntax.ParamExpr, bool) {
	if e.Indirect || e.Length || !r.wholeArrayIndex(e) {
		return nil, false
	}
	if r.unspecified || r.expansionHasFailed() {
		return nil, false
	}
	if elems, _, ok := r.wholeListElements(e); !ok || len(elems) == 1 && elems[0] == word {
		return nil, false
	}
	if !r.ask(r.sem().AFiredWholeArrayStoreYieldsTheList,
		"a fired `${a[@]:=word}` yielding the array read again") {
		return nil, false
	}
	listed := *e
	listed.Op, listed.Arg, listed.Colon = syntax.ParamNone, nil, false
	return &listed, true
}

// storeThenReadTheWholeArray is the field half of
// firedWholeArrayStoreRereads: a fired `"${a[@]:=word}"` that yields the
// array read again yields it as the array's own fields, one per element,
// which the scalar path's one joined value cannot carry — measured
// 2026-12-25 on ksh93u+, `a=("" ""); for w in "${a[@]:=x}"` is two words,
// `x` and the empty one (#7606).
//
// So the store is made here, through the scalar path that already knows how
// to make it, and the node handed back is the plain read the list path then
// answers. stop says the store failed, which has been reported and leaves no
// fields. Both are nil and false wherever the scalar path's answer stands,
// and that is decided without asking the axis, because the dialects that
// substitute the word are already right there.
func (r *Runner) storeThenReadTheWholeArray(e *syntax.ParamExpr) (listed *syntax.ParamExpr, stop bool) {
	if e.Op != syntax.ParamAssign || e.Indirect || e.Length || e.Prefix != 0 ||
		r.sem().AFiredWholeArrayStoreYieldsTheList != Yes || !r.wholeArrayIndex(e) {
		return nil, false
	}
	if !r.testFires(e) {
		return nil, false
	}
	failedBefore := r.expansionHasFailed()
	r.expandParam(e)
	if r.unspecified || r.expansionFailedHere(failedBefore) {
		return nil, true
	}
	read := *e
	read.Op, read.Arg, read.Colon = syntax.ParamNone, nil, false
	return &read, false
}
