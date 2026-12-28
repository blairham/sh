// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A reference target that ends in a dot has an empty last member, so it has no
// parent whatever stands before the dot — and a dotted name with nothing under
// it is taken, which is how a namespace is aimed at. Measured 2026-12-28
// against ksh93u+ 2012-08-01 (`/bin/ksh`) from script files, five runs a row,
// every run identical. This shell called all of them an invalid variable name
// (#7974).
//
// What stands before the dot decides and whether it exists does not: the pair
// is `zz.` with `zz` set and `nosuch.` with nothing by that name, which ksh93
// answers alike. The last rows hold the bad names that must stay bad names.
func TestATargetEndingInADotHasNoParent(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, src, want string
		status          int
	}{
		{"the row", `zz=1; typeset -n c=zz.; echo st=$?`, "p.sh[1]: typeset: zz.: no parent\n", 1},
		{"the pair: nothing by that name", `typeset -n c=nosuch.; echo st=$?`, "p.sh[1]: typeset: nosuch.: no parent\n", 1},
		{"the shell's own namespace", `typeset -n x=.sh.; echo st=$?`, "p.sh[1]: typeset: .sh.: no parent\n", 1},
		{"a dotted name that is not there", `typeset -n c=.nosuch.; echo st=$?`, "p.sh[1]: typeset: .nosuch.: no parent\n", 1},
		{"empty members before the last", `typeset -n c=a...; echo st=$?`, "p.sh[1]: typeset: a...: no parent\n", 1},
		{"a compound's member", `zz=(b=1); typeset -n c=zz.b.; echo st=$?`, "p.sh[1]: typeset: zz.b.: no parent\n", 1},
		{"in a function", `function f { typeset -n c=q.; echo in=$?; }; f; echo st=$?`, "p.sh[1]: f[1]: typeset: q.: no parent\nst=1\n", 0},
		{"a namespace", `namespace foo { y=1; }; typeset -n x=.foo; echo st=$?`, "st=0\n", 0},
		{"a dotted name with no namespace", `typeset -n x=.nosuch; echo st=$?; x=3; echo "<$x>"`, "st=0\n<3>\n", 0},
		{"a bad first name", `typeset -n c=1a.; echo st=$?`, "p.sh[1]: typeset: 1a.: invalid variable name\n", 1},
		{"an empty member inside", `typeset -n c=a..b; echo st=$?`, "p.sh[1]: typeset: a..b: invalid variable name\n", 1},
		{"a bad dotted name", `typeset -n c=.1a; echo st=$?`, "p.sh[1]: typeset: .1a: invalid variable name\n", 1},
		{"a dot alone", `typeset -n c=.; echo st=$?`, "p.sh[1]: typeset: .: invalid variable name\n", 1},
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
