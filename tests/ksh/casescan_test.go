// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"strings"
	"testing"
)

// The read that finds where an unquoted `$( )` ends with its line takes a
// `case` for one only by the words in front of it (#7106). Where it does not,
// the first arm's `)` closes the substitution and the rest of the line is
// refused before anything on it runs. Measured 2026-12-26 on ksh93u+
// 2012-08-01 at /bin/ksh with `-c`, standard input on the null device; each
// row is that run's output and status.
func TestACaseInACommandSubstitutionIsReadByItsPosition(t *testing.T) {
	const semis = "syntax error at line 1: `;;' unexpected"
	for _, c := range []struct {
		src, out, err string
		status        int
	}{
		// The minimal pair: the `;` in front of the `case` is all that
		// differs.
		{"echo A; echo $(if :; then case x in x) echo y;; esac; fi)", "", semis, 3},
		{"echo A; echo $(if :; then :; case x in x) echo y;; esac; fi)", "A\ny\n", "", 0},
		{"echo $(for i in 1; do case $i in 1) echo one;; esac; done)", "", semis, 3},
		{"echo $(if case x in x) echo y;; esac; then :; fi)", "", semis, 3},
		{"echo $(if :; then echo a; else case x in x) echo y;; esac; fi)", "", semis, 3},
		{"echo $(function f { case x in x) echo y;; esac; }; f)", "", semis, 3},
		{"echo $(while { case x in x) echo y;; esac; }; do break; done)", "", semis, 3},
		{"for i in 1; do echo $(for j in 1; do case y in y) echo z;; esac; done); done", "", semis, 3},
		// The innermost subshell is what the arm's `)` closes there.
		{"echo $( (if :; then case x in x) echo y;; esac; fi) )", "", "syntax error at line 1: `)' unexpected", 3},
		// Recognized: after an operator, `while`, `!`, a brace, a function's
		// `()`, or at the start of the body.
		{"echo $(case x in x) echo y;; esac)", "y\n", "", 0},
		{"echo $(if :; then : | case x in x) echo y;; esac; fi)", "y\n", "", 0},
		{"echo $(while case x in x) echo y;; esac; do break; done)", "y\n", "", 0},
		{"echo $(! case x in x) echo y;; esac)", "y\n", "", 0},
		{"echo $(if :; then { case x in x) echo y;; esac; }; fi)", "y\n", "", 0},
		{"echo $(f() { case x in x) echo y;; esac; }; f)", "y\n", "", 0},
		{"echo $(if :; then\ncase x in x) echo y;; esac; fi)", "y\n", "", 0},
		// The arm's own `(` balances; after a `;;` a pattern is expected.
		{"echo $(if :; then case x in (x) echo y;; esac; fi)", "y\n", "", 0},
		{"echo $(if :; then case x in (x) echo y;; z) :;; esac; fi)", "y\n", "", 0},
		// Read whole: quoted, and backquoted.
		{`echo "$(if :; then case x in x) echo y;; esac; fi)"`, "y\n", "", 0},
		{"echo `if :; then case x in x) echo y;; esac; fi`", "y\n", "", 0},
		// A `}` after a name in a pattern list opened with `(`.
		{"echo $( { case x in (}) echo y;; esac; } )", "", semis, 3},
		{"echo $(case x in (a}) echo y;; esac; echo k)", "", semis, 3},
		{"echo $(case x in x) echo y;; (a}) :;; esac; echo k)", "", semis, 3},
		{"echo $(if :; then :; case x in (}) echo y;; esac; fi)", "", semis, 3},
		{"echo $( ( case x in (}) echo y;; esac ) )", "", "syntax error at line 1: `)' unexpected", 3},
		{"echo $(case x in (*}) echo y;; esac; echo k)", "k\n", "", 0},
		{"echo $(case x in (a\\}) echo y;; esac; echo k)", "k\n", "", 0},
		{"echo $(case x in (${x}|x) echo y;; esac; echo k)", "y k\n", "", 0},
	} {
		// Through the front end, because most of these are refused by the
		// parse of the line rather than by a run.
		out, st := runKshCloser(t, c.src)
		bad := st != c.status
		if c.err != "" {
			bad = bad || !strings.HasPrefix(out, c.out) ||
				!strings.HasSuffix(strings.TrimSuffix(out, "\n"), c.err)
		} else {
			bad = bad || out != c.out
		}
		if bad {
			t.Errorf("%q: %q (status %d), want %q then %q at %d", c.src, out, st, c.out, c.err, c.status)
		}
	}
}
