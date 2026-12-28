// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A declaration's redirections are open by the time its first assignment
// operand expands, and so is everything walked from there: the prefix walked
// ahead of that operand, and every word written behind it. The words written
// ahead of it expand first. Measured 2026-12-28 on zsh 5.9.3 (`-f`), five runs
// each from `-c` and from a script file; this shell expanded every word
// before it opened anything, so each complaint and letter reached the stderr
// the command started with (#8089). See interp/declarationredirsahead.go.
func TestADeclarationsRedirectionsOpenAtItsFirstAssignment(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src, want string
		status    int
	}{
		// The issue's two rows.
		{"typeset c=$((1/0)) 2>/dev/null; echo after", "", 0},
		{"v=$((1/0)) typeset c=1 2>/dev/null; echo after", "", 1},
		// Every declaration.
		{"f() { local c=$((1/0)) 2>/dev/null; }; f; echo st=$?", "", 0},
		{"export c=$((1/0)) 2>/dev/null; echo after", "", 0},
		{"readonly c=$((1/0)) 2>/dev/null; echo after", "", 0},
		{"integer c=$((1/0)) 2>/dev/null; echo after", "", 0},
		{"float c=$((1/0)) 2>/dev/null; echo after", "", 0},
		{"declare c=$((1/0)) 2>/dev/null; echo after", "", 0},
		{"typeset c+=$((1/0)) 2>/dev/null; echo after", "", 0},
		{"typeset -a c=($((1/0))) 2>/dev/null; echo after", "", 0},
		{"typeset c=${u?boom} 2>/dev/null; echo after", "", 1},
		// A substitution's own stderr, and the order of the words.
		{`typeset c=$(echo s >&2) 2>/dev/null; echo "c=[$c]"`, "c=[]\n", 0},
		{"typeset a$(echo W >&2) c=1 2>/dev/null; echo after", "W\nafter\n", 0},
		{"typeset c=1 a$(echo W >&2) 2>/dev/null; echo after", "after\n", 0},
		{"typeset -a c=(1) a$(echo W >&2) 2>/dev/null; echo after", "after\n", 0},
		{"typeset -a b$(echo W >&2) c=(1) 2>/dev/null; echo after", "W\nafter\n", 0},
		{
			"v=$(echo P >&2) typeset a$(echo W >&2) c=$(echo A >&2) 2>/dev/null; echo after",
			"W\nafter\n", 0,
		},
		{"typeset c=$(echo A >&2) 2>/dev/null >$(echo R >&2; echo /dev/null); echo after", "after\n", 0},
		// A file is made before the operand expands, and a failed open
		// leaves it unexpanded.
		{`typeset c=$([ -e f ] && echo yes) >f; echo "c=[$c]"`, "c=[yes]\n", 0},
		{
			"typeset c=$(echo A >&2) >/nope/x; echo st=$?",
			"zsh:1: no such file or directory: /nope/x\nst=1\n", 0,
		},
		// The trace stays on the stream the command started with.
		{
			"set -x; v=1 typeset c=$(echo t >&2) 2>/dev/null; set +x",
			"+zsh:1> v=1 +zsh:1> echo t\n+zsh:1> v=1 +zsh:1> typeset c=''\n+zsh:1> set +x\n", 0,
		},
		{"set -x; v=1 typeset c=$((1/0)) 2>/dev/null; echo after", "+zsh:1> v=1 ", 0},
		// Controls this shell already answered: no assignment operand, not a
		// declaration, an ordinary prefix, and an argument.
		{"typeset $((1/0)) 2>/dev/null; echo after", "zsh:1: division by zero\n", 1},
		{"builtin typeset c=$((1/0)) 2>/dev/null; echo after", "zsh:1: division by zero\n", 1},
		{"v=$((1/0)) true 2>/dev/null; echo after", "", 1},
		{"echo $((1/0)) 2>/dev/null; echo after", "zsh:1: division by zero\n", 1},
		{"typeset $(echo W >&2)w c=1 2>/dev/null; echo after", "W\nafter\n", 0},
	} {
		out, st, _ := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, c.src)
		if out != c.want || st != c.status {
			t.Errorf("%q:\n got %q, status %d\nwant %q, status %d", c.src, out, st, c.want, c.status)
		}
	}
}
