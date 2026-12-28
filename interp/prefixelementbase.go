// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"slices"

	"github.com/blairham/sh/syntax"
)

// placeAPrefixElementForAChild is an element write in front of a program, in
// ex, the shell the walk holds the prefix in: held as the element it writes
// where placeable says its subscript is read in turn and the subscript places,
// which the entries behind it read in the child (#6985), and the array's name
// appended to env in the column that hands the child one. It returns env.
func (r *Runner) placeAPrefixElementForAChild(ex *Runner, held *heldPrefix, a *syntax.Assign, part string,
	placeable bool, env []string,
) []string {
	if placeable && ex.placePrefixSubscript(a, false) {
		ex.holdPrefixElement(held, a, part)
	}
	if entry, ok := r.prefixElementBaseForAChild(ex, a); ok {
		env = append(env, entry)
	}
	return env
}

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
	var base string
	key := ""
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

// prefixNamesNoReplacementIsHanded is those of held, the names a builtin's
// prefix is holding, that the program `exec` replaces this shell with is not
// handed by being in the prefix: every entry for the name is an element
// write, a store of an array, or an append where the dialect hands none.
// Such a name reaches the replacement only by having been exported, which
// the environment itself already says. See Runner.prefixReachesTheReplacement.
//
// Measured 2026-12-25 on ksh93u+ 2012-08-01, `-c`, the program
// `/usr/bin/printenv b` in a subshell behind each prefix:
//
//	b=(x y z); b[1]=Z exec          nothing   (a program run directly: x)
//	b=(x y z); b[0]=W exec          nothing
//	b=(x y z); b=W exec             W         (the array is (W y z) either way)
//	b=(x y z); b=(p q) exec         nothing
//	b=(x y z); export b; b[1]=Z exec  x
//	b=(x y z); b=Q b[1]=Z exec      Q
//
// So it is the entry and not the array that decides: `b[0]=W` and `b=W` leave
// the same array behind, and only the second is handed. zsh 5.9.3 hands
// nothing for `b[1]=Z exec` or `b=(p q) exec` either, and nothing for a
// scalar `+=` that appends an element to an array; bash refuses the element
// write and keeps an array literal in a prefix as a string. The scalar `+=`
// is where the columns part — see Semantics.AppendPrefixReachesExecsReplacement.
func (r *Runner) prefixNamesNoReplacementIsHanded(assigns []*syntax.Assign, held []string) []string {
	var unhanded, handed []string
	for _, a := range assigns {
		if a.Operand {
			continue
		}
		name, _ := r.prefixEntryName(a.Name, heldExportRoute{})
		if !slices.Contains(held, name) {
			continue
		}
		if r.prefixEntryHandsAReplacement(a) {
			handed = append(handed, name)
			continue
		}
		unhanded = append(unhanded, name)
	}
	return slices.DeleteFunc(unhanded, func(name string) bool {
		return slices.Contains(handed, name)
	})
}

// prefixEntryHandsAReplacement reports whether a, one entry of an `exec`'s
// prefix, puts its name in the replacement's environment. See
// Runner.prefixNamesNoReplacementIsHanded.
func (r *Runner) prefixEntryHandsAReplacement(a *syntax.Assign) bool {
	if prefixIsSubscripted(a) || a.IsArray || r.prefixStoresAnArray(a) {
		return false
	}
	if a.Append {
		return r.ask(r.sem().AppendPrefixReachesExecsReplacement,
			"an append in front of `exec` handing the replacement its name")
	}
	return true
}
