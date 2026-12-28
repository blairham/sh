// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strings"
	"sync"
	"sync/atomic"

	"github.com/blairham/sh/syntax"
)

// The references read at run time, kept per text so that a text is parsed
// once rather than at every lookup.
//
// A `(P)` expansion, a nameref whose value carries a subscript, and the
// readers of a subscripted operand all read a resolved text such as
// `reply[2]` or `a[(r)x]` as the parameter expansion it spells, through
// Runner.reference, which built a parser and parsed it at every lookup. On F-Sy-H's highlighter the texts are a handful of names held
// in variables and read again for every word of the buffer (#6423).
//
// What a text parses to is a fact about the text and the grammar reading it,
// so the key is arithTreeCache's: the text, the dialect pointer (a runner
// swaps its dialect rather than writing it; see dialectmove.go), and the
// arithmetic order, which the subscript is read in.
//
// Kept only for a text of ASCII bytes with no `$`, backquote or `<` in it: no
// character is the locale's to delimit, no expansion is spelled inside the
// subscript, and nothing could open a here-document or a process
// substitution. A text the reader refuses is not kept, so its refusal is
// answered exactly as before.
//
// Process-wide and shared by every runner, so a kept expansion is never
// written: every caller of Runner.reference copies what it changes.
var referenceCache sync.Map // referenceKey -> *syntax.ParamExpr

// referenceCacheSize counts the entries; at referenceCacheLimit the cache is
// emptied and starts again, for arithTreeCacheSize's reason.
var referenceCacheSize atomic.Int64

const referenceCacheLimit = 4096

type referenceKey struct {
	text  string
	d     *syntax.Dialect
	prec  syntax.ArithPrecedencePolicy
	moved bool
}

// keptReference is the expansion text was read as, if it is kept, and the
// key to keep it under if it is not yet. keep is false for a text the cache
// does not hold.
func (r *Runner) keptReference(text string) (e *syntax.ParamExpr, k referenceKey, keep bool) {
	if !isASCII(text) || strings.ContainsAny(text, "$`<") {
		return nil, k, false
	}
	k = referenceKey{text: text, d: r.Dialect, prec: r.arithPrecedence, moved: r.arithPrecedenceMoved}
	if v, ok := referenceCache.Load(k); ok {
		// What building a dialect for the parse would have recorded. See
		// Runner.arithReadInAnotherOrder.
		r.noteTheArithReadingOrder()
		e, _ = v.(*syntax.ParamExpr)
	}
	return e, k, true
}

// keepReference adds one entry, emptying the cache first when it is full.
func keepReference(k referenceKey, e *syntax.ParamExpr) {
	if referenceCacheSize.Load() >= referenceCacheLimit {
		referenceCache.Clear()
		referenceCacheSize.Store(0)
	}
	if _, loaded := referenceCache.LoadOrStore(k, e); !loaded {
		referenceCacheSize.Add(1)
	}
}
