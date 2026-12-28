// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "strings"

// dottedNameIsDeclaredWhereItsParentIs reports whether a declaration of name
// in a function makes no local of its own because name is dotted and its
// first segment is not a local of the running call: the name is a member of
// what it names, and is declared there, which is the shell's own scope.
//
// **Whose cell the first segment is decides.** Measured 2026-12-28 on ksh93u+
// 2012-08-01, `-c`, five runs a row, every run identical (#8002):
//
//	function f { typeset .foo=loc; typeset .sh.q=l2; typeset a.b=3; }
//	.foo=g; a=1; f; echo "${.foo} ${.sh.q} ${a.b}"      loc l2 3
//	function f { typeset .sh.version=loc; }; f; echo "${.sh.version}"
//	                                                     loc
//	function f { typeset -r .ro=1; }; f; .ro=2          .ro: is read only
//	function f { typeset .q=1; unset .q; }; .q=g; f; echo "${.q-unset}"
//	                                                     unset
//	function f { typeset a=1; typeset a.b=2; echo "in ${a.b}"; }; f
//	echo "[${a.b}]"                                      in 2, then []
//	function g { typeset a.b=2; }
//	function f { typeset a=1; g; echo "f ${a.b}"; }; a=0; f; echo "[${a.b}]"
//	                                                     f, then [2]
//
// So a name under the root (`.foo`), under `.sh`, or under a variable the
// call did not make local lands in the shell's own scope, and one under the
// call's own local is the call's. The last row is the one that says *the
// running call's* local: g's `a` is the shell's, not its caller's.
func (r *Runner) dottedNameIsDeclaredWhereItsParentIs(name string) bool {
	first, _, dotted := strings.Cut(name, memberSep)
	if !dotted || len(r.scopes) == 0 {
		return false
	}
	if first == "" {
		// Under the root: `.foo`, `.sh.q`.
		return true
	}
	return !r.scopes[len(r.scopes)-1].shadowsValue(first)
}
