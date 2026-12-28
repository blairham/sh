// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// scopesPastTheSeal is the stretch of the call stack whose saved copies of
// name can be the shell's own cell: all of it, or, where a call reading past
// its callers' locals sealed name, the scopes from the innermost such call
// up (see interp/staticscope.go).
//
// For as long as a seal stands, the shell's own name is the binding the seal
// put in place, so the scopes below it hold callers' locals and a copy the
// seal writes back over at the return. A write left there was lost. Measured
// 2026-12-28 on ksh93u+ 2012-08-01 from script files, five runs a row, every
// run identical (#7980):
//
//	x=5; function g { typeset x=L; f; echo "g=$x"; }
//	function f { typeset -n x=x; echo "in=$x"; x=7; }; g; echo "out=$x"
//	                                      in=5, g=L, out=7
//
// where this shell wrote `out=5`. The same holds for `unset x`, an append, an
// element, `read`, a reference to the self reference, and a third call.
func (r *Runner) scopesPastTheSeal(name string) []*scope {
	for i := len(r.scopes) - 1; i >= 0; i-- {
		if _, ok := r.scopes[i].sealed[name]; ok {
			return r.scopes[i:]
		}
	}
	return r.scopes
}
