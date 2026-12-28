// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A substitution in a prefix value in front of a declaration with an operand
// continues the prefix's open trace line, as it does in front of any other
// command. Measured 2026-12-28 on zsh 5.9.3 (`-f`), five runs each from `-c`
// and from a script file. This shell wrote the substitution's line bare, and
// a child's handed `x=` on the declaration's own line (#8072). The last three
// rows are controls this shell already answered: no operand, a plain command,
// and a handed line with no substitution in the prefix.
func TestASubstitutionInAPrefixContinuesTheLineAheadOfTheOperand(t *testing.T) {
	const p = "+zsh:1> "
	for _, c := range []struct{ src, want string }{
		{
			"set -x; v=1 w=$(echo s >&2) typeset c=1",
			p + "v=1 w=" + p + "echo s\ns\n" + p + "v=1 w='' " + p + "typeset c=1\n",
		},
		{
			"set -x; v=$(echo a >&2) w=$(echo b >&2) typeset c=1",
			p + "v=" + p + "echo a\na\n" + p + "v='' w=" + p + "echo b\nb\n" +
				p + "v='' w='' " + p + "typeset c=1\n",
		},
		{
			"set -x; v=1 w=$(echo s >&2) x=2 export c=1 d=2",
			p + "v=1 w=" + p + "echo s\ns\n" + p + "v=1 w='' x=2 " + p + "export c=1 d=2\n",
		},
		{
			"set -x; v=1 w=$(echo s >&2) typeset -a c=(1 2)",
			p + "v=1 w=" + p + "echo s\ns\n" + p + "v=1 w='' " + p + "typeset -a c=( 1 2 )\n",
		},
		{
			"set -x; x=$( v=1 w=$(echo s >&2) typeset c=1 )",
			p + "x=" + p + "v=1 w=" + p + "echo s\ns\n" + p + "v=1 w='' " + p + "typeset c=1\n" +
				p + "x='' \n",
		},
		{
			"set -x; v=1 w=$(echo s >&2) typeset c",
			p + "v=1 w=" + p + "echo s\ns\n" + p + "v=1 w='' " + p + "typeset c\n",
		},
		{
			"set -x; v=1 w=$(echo s >&2) true",
			p + "v=1 w=" + p + "echo s\ns\n" + p + "v=1 w='' " + p + "true\n",
		},
		{
			"set -x; x=$( v=1 typeset c=1 )",
			p + "x=" + p + "v=1 " + p + "typeset c=1\n" + p + "x='' \n",
		},
	} {
		out, st, _ := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, c.src)
		if out != c.want || st != 0 {
			t.Errorf("%q:\n got %q, status %d\nwant %q, status 0", c.src, out, st, c.want)
		}
	}
}
