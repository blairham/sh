// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// Each stored assignment fires the DEBUG trap again, naming itself as
// `name=value` in `${.sh.command}`. Where it is stored decides its place: in
// front of a regular builtin or a program after the redirections, in front of
// a special builtin or a function ahead of the command's own firing.
// Measured 2026-12-28 on ksh93u+ 2012-08-01, `-c` and a script, five runs a
// row, every run identical (#8019). See
// interp.Semantics.DebugTrapFiresForEachPrefixAssignment.
func TestADebugTrapFiresForEachPrefixAssignment(t *testing.T) {
	const c = `trap 'print -r -- "C=[${.sh.command}] x=$x"' DEBUG; `
	checkKshDebugRows(t, []kshDebugRow{
		{
			"a regular builtin: itself, the redirection, then each entry",
			c + `x=1 y=2 true 2>/dev/null`,
			"C=[true] x=\nC=[2> /dev/null] x=\nC=[x=1] x=1\nC=[y=2] x=1\n", 0,
		},
		{"a program", c + `x=1 /bin/echo hi`, "C=[/bin/echo hi] x=\nC=[x=1] x=1\nhi\n", 0},
		{
			"a special builtin: the entries first",
			c + `x=1 : 2>/dev/null`,
			"C=[x=1] x=1\nC=[:] x=1\nC=[2> /dev/null] x=1\n", 0,
		},
		{
			"eval",
			c + `x=1 eval "print \$x"`,
			"C=[x=1] x=1\nC=[eval 'print $x'] x=1\nC=[print 1] x=1\n1\n", 0,
		},
		{
			"a POSIX function: the entries first",
			c + `f() { :; }; x=1 f 2>/dev/null`,
			"C=[x=1] x=1\nC=[f] x=1\nC=[2> /dev/null] x=1\nC=[:] x=1\n", 0,
		},
		// The entry is the call's own, so the action sees the caller's value.
		// ksh93u+ dies of a segmentation fault after that second firing; the
		// body's own firing that follows here is this shell's.
		{"a keyword function", c + `function g { :; }; x=1 g`, "C=[g] x=\nC=[x=1] x=\nC=[:] x=1\n", 0},
		{"a value written as it is", c + `x="a b" true`, "C=[true] x=\nC=[x=a b] x=a b\n", 0},
		{"assignments alone, one each", c + `x=1 y=2`, "C=[x=1] x=1\nC=[y=2] x=1\n", 0},
		{"an append names its part", c + `x=b; x+=a`, "C=[x=b] x=b\nC=[x+=a] x=ba\n", 0},
		{"an array", c + `arr=(1 "a b")`, "C=[arr=( 1 a b )] x=\n", 0},
		{"through command", c + `x=1 command true`, "C=[true] x=\nC=[x=1] x=1\n", 0},
		{"command -- is not named", c + `command -- true`, "C=[true] x=\n", 0},
		// The controls: command -v is named, and an entry is still taken
		// back after a regular builtin.
		{"command -v", c + `command -v print`, "C=[command -v print] x=\nprint\n", 0},
		{"taken back", `x=1 true; print "[$x]"`, "[]\n", 0},
	})
}
