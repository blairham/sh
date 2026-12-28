// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A `typeset` of a dotted name inside a `function` body declares the name
// where its first segment lives, not as a local of the call: under the root,
// under `.sh`, or under a variable the running call did not make local, it is
// the shell's own. Measured 2026-12-28 on ksh93u+ 2012-08-01, `-c`, five runs
// a row, every run identical (#8002).
//
// **Whose cell the first segment is decides**, and the minimal pair is the
// caller's-local row against the integer control: `typeset -i a.b=2` in a
// body that made `a` local stays the call's, and `typeset a.b=2` in a body
// that did not lands in the shell's scope even when its caller made `a`
// local.

func runKshDotted(t *testing.T, src string) (string, int) {
	t.Helper()
	out, st, err := preset.CombinedWithPrelude(t, dialecttest.Base{Dir: t.TempDir()}, src)
	if err != nil {
		t.Fatalf("run %q: %v", src, err)
	}
	return out, st
}

func TestADottedDeclarationInAFunctionIsTheShellsOwn(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{
			"under the root, under .sh and under a global",
			`function f { typeset .foo=loc; typeset .sh.q=l2; typeset a.b=3; }; .foo=g; a=1; f; echo "${.foo} ${.sh.q} ${a.b}"`,
			"loc l2 3\n",
		},
		{
			"the shell's own .sh.version",
			`function f { typeset .sh.version=loc; }; f; echo "${.sh.version}"`,
			"loc\n",
		},
		{
			"an unset inside reaches the shell's",
			`function f { typeset .q=1; unset .q; }; .q=g; f; echo "${.q-unset}"`,
			"unset\n",
		},
		{
			"a caller's local is not the running call's",
			`function g { typeset a.b=2; }; function f { typeset a=1; g; }; a=0; f; echo "[${a.b}]"`,
			"[2]\n",
		},
		// The control: the running call's own local keeps its member.
		{
			"under the call's own local",
			`function f { typeset a=1; typeset a.b=2; echo "in ${a.b}"; }; f; echo "[${a.b}]"`,
			"in 2\n[]\n",
		},
		// And its attribute stays with the call: the shell's a.b is not
		// made an integer. A rule that sent every dotted name out reads
		// `[4]` here.
		{
			"an attribute under the call's own local",
			`a=0; function f { typeset a=1; typeset -i a.b=2; }; f; a.b=3+1; echo "[${a.b}]"`,
			"[3+1]\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, st := runKshDotted(t, tc.src)
			if out != tc.want || st != 0 {
				t.Errorf("%s = %q (status %d), want %q", tc.src, out, st, tc.want)
			}
		})
	}
}

// The readonly attribute goes with the name to the shell's scope, so an
// assignment after the call is refused and ends the -c script.
func TestADottedReadonlyDeclaredInAFunctionStaysReadonly(t *testing.T) {
	src := `function f { typeset -r .ro=1; }; f; .ro=2; echo "st=$?"`
	out, st := runKshDotted(t, src)
	if !strings.Contains(out, ".ro: is read only") || strings.Contains(out, "st=") || st == 0 {
		t.Errorf("%s = %q (status %d), want the readonly refusal and nothing after", src, out, st)
	}
}
