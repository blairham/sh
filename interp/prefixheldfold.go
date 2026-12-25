// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// A prefix entry over a name carrying a **numeric** letter is seen by the
// entries behind it as the number the letter makes of it, in the shell whose
// store keeps the letter. Measured 2026-12-25 on zsh 5.9.3 (`-f -c` under `env
// -i PATH=/usr/bin:/bin`):
//
//	typeset -i n=12; n=3+4 typeset z=$n           z=7
//	typeset -F f=1.5; f=9 typeset z=$f            z=9.0000000000
//	typeset -i n=12; n[2]=3+4 typeset z=$n        z=7
//	typeset -i n=12; n[2]=9 y=$n env              y=9
//	typeset -i n; i=0; n=i++ typeset y=$i:$n      y=1:0, and i=1
//	typeset -i n=12; n=0x10 typeset z=$n          z=16#10, n=12 afterwards
//	typeset -i n=12; set -x; n=3+4 y=$n f         `+zsh:1> n=3+4 y=7`, f sees 7
//
// This shell held the entry's raw text, so `z` was `3+4`, and held nothing at
// all for a subscripted entry, whose subscript zsh ignores over a numeric name
// (see Runner.numericSlice). Where the route stores as it walks, the store
// had folded it already and the rows agreed; where a walk holds the prefix
// ahead of the store — the walk in front of a declaration's operands, the
// trace walk, a subscript read in turn — they did not (#7591).
//
// **The letter the route's store sees decides**, and three shells give three
// answers. A program's store keeps the letter in zsh and ksh93u+ alike: `set
// -x; n=3+4 y=$n /usr/bin/env` shows `y=7` in both, which this shell also got
// wrong under the trace. Every other ksh93 prefix takes the numeric letter off
// first — `typeset -i v=1; v=2+2 y=$v command typeset -p y` is `y=2+2` there,
// and `v=2+2 command typeset -p v` lists `v=2+2` — which is
// Semantics.PersistingPrefixMakesATypedNameAPlainScalar, read here for the
// non-program routes. And bash's prefix is a fresh cell with no letter at all:
// `declare -i n=12; n=3+4 y=$n eval 'echo $y'` is `3+4` in bash 5.3 and 3.2,
// `set -o posix` included, where the kept prefix is `declare -ix n="7"`
// afterwards. So the hold folds where Runner.prefixStoreFoldsThroughTheLetters
// says the store does, and not in a ksh93 route that is not a program's.
//
// **The fold is made once, in walk order**, and the store takes its result.
// The letter evaluates arithmetic, learns an integer base and records a float's
// exact number, so folding the raw text in the hold and again in the store
// would step `n=i++`'s `i` twice. The hold folds — after saving the name, so
// what the fold taught the name is put back with the value — and records the
// text it came to; the store is handed that text in place of the raw one. A
// folded text folds to itself (`7`, `16#10`, `9.0000000000`) and teaches the
// base the raw one taught, so the store's own fold changes nothing, and the
// one thing the text cannot carry — a float's exact number — goes with it as
// an arriving float. See Runner.floatArrivesAsANumber.

// prefixHeldFold is what the hold's fold made of one entry, for the store
// that follows to take rather than fold again.
type prefixHeldFold struct {
	assign *syntax.Assign
	// name is the name the fold was made over, which a reference makes
	// different from the word written.
	name string
	// raw is the text the fold was handed: the store takes the record only
	// for that same text, so a hook that rewrote the value in between is
	// folded by the store as it always was.
	raw    string
	folded string
	// exact is the number behind a float's folded text.
	exact   float64
	isFloat bool
}

// prefixHoldFolds reports whether a prefix entry's value over name is held as
// the number the name's letter makes of it. See above.
func (r *Runner) prefixHoldFolds(h *heldPrefix, a *syntax.Assign, name string) bool {
	if !h.route.set {
		// A walk that does not know the route cannot know what its store
		// does, and holds the text, as every walk did.
		return false
	}
	if _, isFloat := r.floatPrecision[name]; !isFloat && !r.attrHas(name, attrInteger) {
		return false
	}
	if !r.prefixStoreFoldsThroughTheLetters(a) {
		return false
	}
	return h.route.kind.kind == prefixBeforeExternal ||
		r.sem().PersistingPrefixMakesATypedNameAPlainScalar != Yes
}

// holdPrefixFolded holds an entry over a numeric name as the number its letter
// makes of raw, and records the fold for the store. A value the letter will
// not take has said so, the walk's failure record says it, and nothing is
// held.
func (r *Runner) holdPrefixFolded(h *heldPrefix, a *syntax.Assign, name, raw string) {
	h.undo = append(h.undo, r.saveVar(name))
	before := r.expandErr || r.ctl != controlNone
	folded, ok := r.attributeFolded(name, raw)
	if !ok {
		if !before && !r.expandErr && r.ctl == controlNone {
			r.expandErr = true
		}
		return
	}
	rec := prefixHeldFold{assign: a, name: name, raw: raw, folded: folded}
	if c, isFloat := r.storedFloatRecord(name, folded); isFloat {
		rec.exact, rec.isFloat = c.value, true
	}
	r.prefixHeldFolds = append(r.prefixHeldFolds, rec)
	h.hold(r, name, folded)
}

// prefixFoldTaken is the value a prefix entry's store hands on: what the
// hold's fold made of raw where one was made, and raw otherwise. The undo
// clears the float's arriving number, and is run once the store is made.
func (r *Runner) prefixFoldTaken(a *syntax.Assign, raw string) (string, func()) {
	for _, rec := range r.prefixHeldFolds {
		if rec.assign != a || rec.raw != raw {
			continue
		}
		if rec.isFloat {
			return rec.folded, r.floatArrivesAsANumber(rec.name, rec.folded, rec.exact)
		}
		return rec.folded, func() {}
	}
	return raw, func() {}
}

// An element written by a prefix entry into an array whose letters rewrite
// what is written is seen by the entries behind it rewritten, where the
// store keeps the letters. Measured 2026-12-25 on ksh93u+ 2012-08-01, `-c`,
// with `typeset -ia n=(1 2 3)` first (#7017):
//
//	n[1]=4+4 y=${n[1]} eval 'echo $y'              8
//	n[1]=4+4 typeset y=${n[1]}                     y=8
//	n[1]=4+4 y=${n[1]} /usr/bin/printenv y         8
//	i=0; n[1]=i++ y=$i:${n[1]} eval 'echo $y'      1:0, and i=1
//	typeset -ua u=(a b c); u[1]=q y=${u[1]} eval …  Q
//	typeset -iA h=([a]=1); h[a]=3+3 y=${h[a]} …    6
//	set -x; n[1]=4+4 y=${n[1]} :                   `+ y=8`
//
// Unlike a whole-name entry, an element entry keeps the array's letters on
// every ksh93 route — PersistingPrefixMakesATypedNameAPlainScalar is about the
// name, and an element write does not replace it (see
// Runner.persistingPrefixResetsATypedName) — so the fold is held wherever the
// store folds through the letters. A `function`-form call's scoped cell is not
// that: `function g { …; }; n[1]=4+4 y=${n[1]} g` shows `y=4+4`, as it did.
// The fold is made once and handed to the store, as above. An append joins
// before the letters see it and is left to the store.

// holdPrefixElementFolded holds the element a subscripted entry writes into
// an array whose letters rewrite it, rewritten, and reports whether it did.
// The place is the one the walk read: keyed, the key; otherwise the index.
func (r *Runner) holdPrefixElementFolded(h *heldPrefix, a *syntax.Assign, name string, s *prefixSubscriptRead,
	part string,
) bool {
	if !h.route.set || h.route.scoped || a.Append || !r.prefixStoreFoldsThroughTheLetters(a) {
		return false
	}
	before := r.expandErr || r.ctl != controlNone
	// Located as the expansion of the value would be: the fold is the
	// value's, and a refusal is the shell's where the prefix is kept.
	spoken := r.speakForAPrefixValue()
	folded, ok := r.elementValueFolded(name, part)
	spoken()
	if !ok {
		if !before && !r.expandErr && r.ctl == controlNone {
			r.expandErr = true
		}
		return true
	}
	r.prefixHeldFolds = append(r.prefixHeldFolds, prefixHeldFold{assign: a, name: name, raw: part, folded: folded})
	r.holdPrefixElementAt(h, a, name, s.keyed, s.text, s.idx, folded)
	return true
}
