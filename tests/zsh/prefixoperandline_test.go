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

// A substitution in a declaration's operand behind a prefix continues the
// prefix's line, which is still open while the operands expand: each
// operand's substitution writes the whole prefix ahead of its own first line,
// and a child's handed `x=` goes out once. Measured 2026-12-28 on zsh 5.9.3
// (`-f`), five runs each from `-c` and from a script file. This shell wrote
// the operand's substitution line bare (#8082). The last row is the control:
// with no prefix there is nothing on the line.
func TestASubstitutionInTheOperandContinuesThePrefixLine(t *testing.T) {
	const p = "+zsh:1> "
	for _, c := range []struct{ src, want string }{
		{
			"set -x; v=1 typeset c=$(echo t >&2)",
			p + "v=1 " + p + "echo t\nt\n" + p + "v=1 " + p + "typeset c=''\n",
		},
		{
			"set -x; v=1 w=$(echo s >&2) typeset c=$(echo t >&2)",
			p + "v=1 w=" + p + "echo s\ns\n" + p + "v=1 w='' " + p + "echo t\nt\n" +
				p + "v=1 w='' " + p + "typeset c=''\n",
		},
		{
			"set -x; v=1 w=$(echo s >&2) typeset c=1 d=$(echo t >&2)",
			p + "v=1 w=" + p + "echo s\ns\n" + p + "v=1 w='' " + p + "echo t\nt\n" +
				p + "v=1 w='' " + p + "typeset c=1 d=''\n",
		},
		{
			"set -x; v=1 typeset c=$(echo t >&2) d=$(echo u >&2)",
			p + "v=1 " + p + "echo t\nt\n" + p + "v=1 " + p + "echo u\nu\n" +
				p + "v=1 " + p + "typeset c='' d=''\n",
		},
		{
			"set -x; v=1 typeset -a c=($(echo t >&2))",
			p + "v=1 " + p + "echo t\nt\n" + p + "v=1 " + p + "typeset -a c=( )\n",
		},
		{
			"set -x; x=$( v=1 w=$(echo s >&2) export c=$(echo t >&2) )",
			p + "x=" + p + "v=1 w=" + p + "echo s\ns\n" + p + "v=1 w='' " + p + "echo t\nt\n" +
				p + "v=1 w='' " + p + "export c=''\n" + p + "x='' \n",
		},
		{
			"set -x; x=$( v=1 typeset c=$(echo t >&2) d=$(echo u >&2) )",
			p + "x=" + p + "v=1 " + p + "echo t\nt\n" + p + "v=1 " + p + "echo u\nu\n" +
				p + "v=1 " + p + "typeset c='' d=''\n" + p + "x='' \n",
		},
		{
			"set -x; typeset c=$(echo t >&2)",
			p + "echo t\nt\n" + p + "typeset c=''\n",
		},
	} {
		out, st, _ := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, c.src)
		if out != c.want || st != 0 {
			t.Errorf("%q:\n got %q, status %d\nwant %q, status 0", c.src, out, st, c.want)
		}
	}
}

// An operand that will not expand behind a prefix leaves the prefix's line
// where it got to — the whole prefix and the space behind it, with no
// newline — and the shell writes it as it stops, whichever operand failed and
// however. Measured 2026-12-28 on zsh 5.9.3 (`-f`), five runs each from `-c`
// and from a script file. This shell dropped the line (#8087). The last three
// rows are controls this shell already answered: no prefix, an operand that
// expands, and a prefix entry that fails.
func TestAFailedOperandHoldsThePrefixLine(t *testing.T) {
	const p = "+zsh:1> "
	const div = "zsh:1: division by zero\n"
	for _, c := range []struct {
		src, want string
		status    int
	}{
		{"set -x; v=1 w=2 typeset c=$((1/0))", div + p + "v=1 w=2 ", 0},
		{"set -x; v=1 typeset c=${u?boom}", "zsh:1: u: boom\n" + p + "v=1 ", 1},
		{
			"set -x; v=1 typeset c=$(echo t >&2) d=$((1/0))",
			p + "v=1 " + p + "echo t\nt\n" + div + p + "v=1 ", 0,
		},
		{"set -x; v=1 typeset c=1 d=$((1/0)) e=2", div + p + "v=1 ", 0},
		{"set -x; v=1 typeset c=$((1/0)); echo after", div + p + "v=1 ", 0},
		{"set -x; v=1 export c=$((1/0))", div + p + "v=1 ", 0},
		{"set -x; v=1 typeset c+=$((1/0))", div + p + "v=1 ", 0},
		{"set -x; v=1 typeset -a c=($((1/0)))", div + p + "v=1 ", 0},
		{
			"set -x; f() { v=1 local c=$((1/0)); }; f; echo after",
			p + "f\nf: division by zero\n+f:0> v=1 ", 0,
		},
		{
			"set -x; { v=1 typeset c=$((1/0)) } always { TRY_BLOCK_ERROR=0 }; echo after",
			div + p + "v=1 " + p + "TRY_BLOCK_ERROR=0 \n" + p + "echo after\nafter\n", 0,
		},
		{"set -x; ( v=1 typeset c=$((1/0)) ); echo y", div + p + "v=1 " + p + "echo y\ny\n", 0},
		{"set -x; ( v=1 typeset c=${u?boom} ); echo y", "zsh:1: u: boom\n" + p + "echo y\ny\n", 0},
		{"set -x; typeset c=$((1/0))", div, 0},
		{
			"set -x; v=1 typeset c=$(exit 3)",
			p + "v=1 " + p + "exit 3\n" + p + "v=1 " + p + "typeset c=''\n", 0,
		},
		{"set -x; v=1 w=$((1/0)) typeset c=1", div + p + "v=1 w=", 1},
	} {
		out, st, _ := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, c.src)
		if out != c.want || st != c.status {
			t.Errorf("%q:\n got %q, status %d\nwant %q, status %d", c.src, out, st, c.want, c.status)
		}
	}
}
