// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A reference aimed by something other than its declaration says a member
// path with no parent has no parent, as the declaration does. Measured
// 2026-12-28 against ksh93u+ 2012-08-01 (`/bin/ksh`), under `-c` and from a
// script file, five runs a row, every run identical. This shell said
// `invalid variable name` on every one of these routes (#8026).
//
// What stands before the final dot decides: the pair is `x=zz.q` with no `zz`,
// which has no parent, against `x=1a.q`, which is a bad name in both shells.
func TestAReferenceAimedByAssignmentHasNoParent(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, src, want string
		status          int
	}{
		{"the row", `typeset -n x; x=zz.q; echo st=$?`, "p.sh: line 1: zz.q: no parent\n", 1},
		{"a trailing dot", `typeset -n x; x=zz.; echo st=$?`, "p.sh: line 1: zz.: no parent\n", 1},
		{"the shell's own namespace", `typeset -n x; x=.sh.; echo st=$?`, "p.sh: line 1: .sh.: no parent\n", 1},
		{"a namespace that is not there", `typeset -n x; x=.nosuch.q; echo st=$?`, "p.sh: line 1: .nosuch.q: no parent\n", 1},
		{"a longer path", `typeset -n x; x=a.b.c; echo st=$?`, "p.sh: line 1: a.b.c: no parent\n", 1},
		{"an append", `typeset -n x; x+=zz.q; echo st=$?`, "p.sh: line 1: zz.q: no parent\n", 1},
		{"a for loop", `typeset -n x; for x in zz.q; do echo body; done; echo st=$?`, "p.sh: line 1: zz.q: no parent\n", 1},
		{"in a function", `function f { typeset -n x; x=zz.q; echo in=$?; }; f; echo st=$?`, "p.sh[1]: f: line 1: zz.q: no parent\nst=1\n", 0},
		{"the pair: a bad name", `typeset -n x; x=1a.q; echo st=$?`, "p.sh: line 1: 1a.q: invalid variable name\n", 1},
		{"an empty member inside", `typeset -n x; x=a..b; echo st=$?`, "p.sh: line 1: a..b: invalid variable name\n", 1},
		{"a parent that is there", `zz=1; typeset -n x; x=zz.q; echo st=$?`, "st=0\n", 0},
		{"a namespace", `typeset -n x; x=.foo; echo st=$?`, "st=0\n", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, st := runKshFile(t, c.src+"\n")
			if got != c.want || st != c.status {
				t.Errorf("got %q at %d, want %q at %d", got, st, c.want, c.status)
			}
		})
	}
}
