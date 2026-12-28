// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A name reference may be aimed at a member of the shell's own `.sh` or of a
// namespace: a path that begins with a dot is a member path whose parent is
// its first segment, dot included. Measured 2026-12-27 against ksh93u+
// 2012-08-01 (`/bin/ksh`) from script files, five runs a row, every run
// identical. This shell refused every one of them as an invalid variable name
// (#7952).
//
// The minimal pair is the first two rows: the parent `.sh` is there and is
// taken, the parent `.nosuch` is not and is the member path's own refusal.
// The version string is this shell's own, so the rows compare the reference's
// reading with the name's rather than with a length.
func TestAReferenceTakesADottedMemberOfTheShellOrANamespace(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, src, want string
		status          int
	}{
		{"the row", `typeset -n x=.sh.version; [[ $x == "${.sh.version}" ]] && echo same; echo st=$?`, "same\nst=0\n", 0},
		{"the pair: no such parent", `typeset -n x=.nosuch.y; echo st=$?`, "p.sh[1]: typeset: .nosuch.y: no parent\n", 1},
		{"in a function", `function f { typeset -n x=.sh.version; [[ $x == "${.sh.version}" ]] && echo same; }; f`, "same\n", 0},
		{"in a POSIX-form function", `f() { typeset -n x=.sh.version; [[ $x == "${.sh.version}" ]] && echo same; }; f`, "same\n", 0},
		{"the listing", `typeset -n x=.sh.version; typeset -p x`, "typeset -n x=.sh.version\n", 0},
		{"the indirection", `typeset -n x=.sh.version; echo ${!x}`, ".sh.version\n", 0},
		{"aimed by an assignment", `typeset -n x; x=.sh.version; [[ $x == "${.sh.version}" ]] && echo same`, "same\n", 0},
		{"a member the namespace lacks", `typeset -n x=.sh.nosuch; echo "st=$? <$x>"`, "st=0 <>\n", 0},
		{"a namespace's member", `namespace foo { y=1; }; typeset -n x=.foo.y; echo "st=$? <$x>"`, "st=0 <1>\n", 0},
		{"a dotted name the script assigned", `.foo=x; .foo.bar=1; typeset -n r=.foo.bar; echo "st=$? <$r>"`, "st=0 <1>\n", 0},
		{"a level read through it", `function f { typeset -n x=.sh.level; echo "<$x>"; }; f`, "<1>\n", 0},
		{"a bad segment is still a bad name", `typeset -n x=.sh.1bad; echo st=$?`, "p.sh[1]: typeset: .sh.1bad: invalid variable name\n", 1},
		{"two dots", `typeset -n x=..sh; echo st=$?`, "p.sh[1]: typeset: ..sh: invalid variable name\n", 1},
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
