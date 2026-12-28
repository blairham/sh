// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// Each redirection fires the DEBUG trap again once its target is open and
// before it is installed, naming itself in `${.sh.command}`. Measured
// 2026-12-28 on ksh93u+ 2012-08-01, `-c` and a script, five runs a row, every
// run identical (#8019). See interp.Semantics.DebugTrapFiresForEachRedirection.
func TestADebugTrapFiresForEachRedirection(t *testing.T) {
	const c = `trap 'print -r -- "C=[${.sh.command}]"' DEBUG; `
	const e = `trap 'print -u2 -r -- "E=[${.sh.command}]"' DEBUG; `
	checkKshDebugRows(t, []kshDebugRow{
		{"an output file", c + `echo a >/dev/null`, "C=[echo a]\nC=[1> /dev/null]\n", 0},
		{
			"two, the second under the first",
			c + `echo b 2>/dev/null >&2`,
			"C=[echo b]\nC=[2> /dev/null]\nC=[1>& 2]\n", 0,
		},
		{"an input file", c + `read v </dev/null`, "C=[read v]\nC=[0< /dev/null]\n", 1},
		{"append and read-write", c + `echo a >>/dev/null 3<>/dev/null`, "C=[echo a]\nC=[1>> /dev/null]\n", 0},
		{"a target written back as one field", c + `echo a >"s p"`, "C=[echo a]\nC=[1> 's p']\n", 0},
		// The action runs under the streams the redirection found: the firing
		// for `2>/dev/null` reaches standard error, and the one for `2>&1`
		// after it does not.
		{"standard error as it was", e + `echo a 2>/dev/null 2>&1`, "E=[echo a]\nE=[2> /dev/null]\na\n", 0},
		// And the next target is expanded after the firing.
		{
			"the next target waits",
			`i=0; trap 'print -r -- "C=[${.sh.command}] i=$i"' DEBUG; echo a 2>/dev/null >g$((i+=1))`,
			"C=[echo a] i=0\nC=[2> /dev/null] i=0\nC=[1> g1] i=1\n", 0,
		},
		{"a compound command's own", c + `{ :; } 2>/dev/null >&2`, "C=[2> /dev/null]\nC=[1>& 2]\n", 0},
		{"a function definition's, at the call", c + `f() { :; } >/dev/null; f`, "C=[f]\nC=[1> /dev/null]\n", 0},
		{"exec's", c + `exec 3>/dev/null`, "C=[exec]\nC=[3> /dev/null]\n", 0},
		{
			"an action that exits ends the command",
			`trap 'case ${.sh.command} in 2*) exit 7;; esac' DEBUG; echo a 2>&1; print after`,
			"", 7,
		},
		// The controls: a here-string fires nothing, and neither does a
		// redirection that fails.
		{"a here-string", c + `read v <<<hi; print $v`, "C=[read v]\nC=[print hi]\nhi\n", 0},
		{
			"a failed open",
			c + `echo hi >nodir/f`,
			"C=[echo hi]\nksh: nodir/f: cannot create [No such file or directory]\n", 1,
		},
		{"no trap", `echo a 2>/dev/null; echo b >/dev/null`, "a\n", 0},
	})
}
