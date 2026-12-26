// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// prefixElementBaseForAChild is the environment entry a program is handed for
// the array that an element write in its prefix wrote, and false where it is
// handed none. a is the entry. Asked where the walk has held the element, so
// ex, the shell the walk holds the prefix in, reads as the child's would.
//
// Measured 2026-12-25 on ksh93u+ 2012-08-01, `-c`:
//
//	b=(x y z); b[1]=Z /usr/bin/printenv b          x
//	b=(x y z); b[0]=Z /usr/bin/printenv b          Z
//	typeset -A h=([k]=v [j]=w); h[j]=Z …printenv h Z
//	b=(x y z); b[1]=Z /usr/bin/env; typeset -p b   b=x, then (x y z)
//
// So the name goes to the child exported, and with what the array reads as
// once the prefix is written: element 0 of an indexed array, or for a table
// the element the prefix just wrote. Neither the export nor the write is the
// shell's afterwards. zsh 5.9.3 hands the child nothing. See
// Semantics.SubscriptedPrefixHandsAProgramItsArray (#7669).
func (r *Runner) prefixElementBaseForAChild(ex *Runner, a *syntax.Assign) (string, bool) {
	base, key := "", ""
	if prefixIsSubscripted(a) {
		base = ex.inTurnName(a)
		if ex.assocDeclared(base) {
			// The key the walk read, and nothing where it has not read one:
			// the element was not held, so there is nothing to read back.
			s := ex.prefixSubscriptReadFor(a)
			if s == nil || !s.placed || !s.keyed {
				return "", false
			}
			key = s.text
		}
	} else {
		// A reference aimed at an element, whose place the reference holds.
		target, cycle, aimed := ex.namerefWalk(a.Name)
		if cycle || !aimed {
			return "", false
		}
		b, sub, element := ex.indirectElement(target)
		if !element {
			return "", false
		}
		base, key = b, sub
	}
	if !r.ask(r.sem().SubscriptedPrefixHandsAProgramItsArray,
		"an element write in front of a program handing it the array's name") {
		return "", false
	}
	if ex.assocDeclared(base) {
		e, ok := ex.assocsAt(base)[key]
		if !ok || e.Nested != nil || e.Table != nil {
			return "", false
		}
		return base + "=" + e.scalar(), true
	}
	// An indexed array's own reading, which is element 0 and is nothing at
	// all where that element is unset: `unset b; b[1]=Z env` hands no `b`.
	v, ok := ex.getVar(base)
	if !ok {
		return "", false
	}
	return base + "=" + v, true
}
