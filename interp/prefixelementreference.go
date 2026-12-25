// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strconv"

	"github.com/blairham/sh/syntax"
)

// A prefix entry written through a name reference aimed at an element.
//
// `typeset -n u=b[1]; u=Z y=${b[1]} cmd` stores `Z` into `b[1]` on every
// route whose store goes through the reference, and the entries behind it
// read the element it wrote. Measured 2026-12-25 against ksh93u+ 2012-08-01
// (`/bin/ksh`), `-c`, with `b=(x y z)` first (#7592):
//
//	typeset -n u=b[1]; u=Z y=${b[1]} f             y=Z   f a POSIX-form function
//	… u=Z y=$u eval 'echo $y'                      Z
//	… u=Z y="${b[*]}" /usr/bin/printenv y          x Z z
//	typeset -A a=([k]=v); typeset -n u='a[k]';
//	  u=Z y=${a[k]} eval 'echo $y'                 Z
//	… u+=Z y=${b[1]} eval 'echo $y'                yZ
//	typeset -n u=b[5]; u=Z y="${b[*]}" eval …      x y z Z
//	i=1; typeset -n u='b[i]'; i=2; u=Z y="${b[*]}" eval …   x Z z
//
// The last row is the reference's own settling, not the hold's: the target
// was recorded as `b[1]` when the reference was aimed
// (Semantics.NamerefTargetResolvedWhenAimed), so the place is a literal and
// nothing is evaluated here.
//
// And where the prefix is a cell of the command's own, which no reference
// reaches — the same routes the trace writes as the word the script spelled
// (interp/xtracenameref.go) — the entries behind read the element unwritten:
//
//	function f { …; }; … u=Z y=${b[1]} f           y=y
//	… u=Z y=${b[1]} true                           y
//
// So does a reference aimed at a character of a string, `s=abc; typeset -n
// u=s[1]; u=Z y=$s eval …` being `abc`, and that is left to the store as it
// was. The column that makes the prefix a fresh cell takes the reference
// letter off before any store (interp/namerefprefix.go), so bash 5.3.20
// reads `y` in every row above, and is not reached here.

// holdPrefixThroughAnElementReference holds what an entry written through a
// reference aimed at an element of a stored array or table puts there, for the
// entries behind it, and reports whether it did. See above.
// joined is the entry's value with an append already joined.
func (r *Runner) holdPrefixThroughAnElementReference(h *heldPrefix, a *syntax.Assign, joined string) bool {
	if !h.route.set || h.route.scoped || h.route.kind.kind == prefixBeforeRegularBuiltin || !r.isNameref(a.Name) {
		return false
	}
	target, cycle, aimed := r.namerefWalk(a.Name)
	if cycle || !aimed {
		return false
	}
	base, sub, element := r.indirectElement(target)
	if !element || r.prefixEntryIsFresh(a.Name) {
		return false
	}
	if r.foldsElements(base) {
		return false
	}
	// The value comes joined already — an append read the element through
	// the reference — so it is placed as a plain write.
	plain := *a
	plain.Append = false
	if r.assocDeclared(base) {
		r.holdPrefixElementAt(h, &plain, base, true, sub, 0, joined)
		return true
	}
	if _, stored := r.arraysLookup(base); !stored {
		return false
	}
	idx, err := strconv.Atoi(sub)
	if err != nil {
		return false
	}
	r.holdPrefixElementAt(h, &plain, base, false, "", idx, joined)
	return true
}
