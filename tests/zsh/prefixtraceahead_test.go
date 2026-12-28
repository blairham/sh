// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A traced prefix's trace stays on the stream the trace had before the
// command's redirections opened: the line the prefix holds open, and every
// line a substitution's child writes into it. Only the child's own output
// goes where the redirections send it. Measured 2026-12-28 on zsh 5.9.3
// (`-f`), five runs each from `-c` and from a script file; this shell wrote
// the child's lines into the redirected stream, and with no command word lost
// the whole prefix line there too (#8099). See interp/prefixtraceahead.go.
func TestAPrefixsTraceStaysAheadOfTheRedirections(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ src, want string }{
		// The issue's row, and the child's output landing in the file.
		{
			"set -x; v=$(echo t >&2) true 2>/dev/null; set +x",
			"+zsh:1> v=+zsh:1> echo t\n+zsh:1> v='' +zsh:1> true\n+zsh:1> set +x\n",
		},
		{
			`set -x; v=$(echo t >&2) true 2>err; set +x; echo "err=[$(<err)]"`,
			"+zsh:1> v=+zsh:1> echo t\n+zsh:1> v='' +zsh:1> true\n+zsh:1> set +x\nerr=[t]\n",
		},
		// Two substitutions, one behind a plain value, and one nested.
		{
			"set -x; v=$(echo t >&2) w=$(echo u >&2) true 2>/dev/null; set +x",
			"+zsh:1> v=+zsh:1> echo t\n+zsh:1> v='' w=+zsh:1> echo u\n" +
				"+zsh:1> v='' w='' +zsh:1> true\n+zsh:1> set +x\n",
		},
		{
			"set -x; v=$(w=$(echo t >&2) true) true 2>/dev/null; set +x",
			"+zsh:1> v=+zsh:1> w=+zsh:1> echo t\n+zsh:1> w='' +zsh:1> true\n" +
				"+zsh:1> v='' +zsh:1> true\n+zsh:1> set +x\n",
		},
		{
			`set -x; v=$(echo t >&2) w=$(print -u2 -r -- "$v") true 2>err; set +x; echo "err=[$(<err)]"`,
			"+zsh:1> v=+zsh:1> echo t\n+zsh:1> v='' w=+zsh:1> print -u2 -r -- ''\n" +
				"+zsh:1> v='' w='' +zsh:1> true\n+zsh:1> set +x\nerr=[t]\n",
		},
		// Every kind of command behind the prefix.
		{
			"f() { :; }; set -x; v=$(echo t >&2) f 2>/dev/null; set +x",
			"+zsh:1> v=+zsh:1> echo t\n+zsh:1> v='' +zsh:1> f\n+zsh:1> set +x\n",
		},
		{
			"set -x; v=$(echo t >&2) /usr/bin/true 2>/dev/null; set +x",
			"+zsh:1> v=+zsh:1> echo t\n+zsh:1> v='' /usr/bin/true\n+zsh:1> set +x\n",
		},
		{
			"set -x; v=$(echo t >&2) builtin true 2>/dev/null; v=$(echo u >&2) command true 2>/dev/null; set +x",
			"+zsh:1> v=+zsh:1> echo t\n+zsh:1> v='' +zsh:1> true\n" +
				"+zsh:1> v=+zsh:1> echo u\n+zsh:1> v='' true\n+zsh:1> set +x\n",
		},
		{
			"set -x; v=$(echo t >&2) local x 2>/dev/null; v=$(echo u >&2) export y 2>/dev/null; set +x",
			"+zsh:1> v=+zsh:1> echo t\n+zsh:1> v='' +zsh:1> local x\n" +
				"+zsh:1> v=+zsh:1> echo u\n+zsh:1> v='' +zsh:1> export y\n+zsh:1> set +x\n",
		},
		{
			"g() { set -x; v=$(echo t >&2) true 2>/dev/null; set +x; }; g",
			"+g:0> v=+g:0> echo t\n+g:0> v='' +g:0> true\n+g:0> set +x\n",
		},
		// The child turning the trace off partway.
		{
			"set -x; v=$(print -u2 t; set +x; print -u2 u) true 2>/dev/null; set +x",
			"+zsh:1> v=+zsh:1> print -u2 t\n+zsh:1> set +x\n+zsh:1> v='' +zsh:1> true\n+zsh:1> set +x\n",
		},
		// Every way of aiming 2: a duplicate, a closed one, and the last
		// of several.
		{
			`set -x; exec 3>err3; v=$(echo t >&2) true 2>&3; exec 3>&-; set +x; echo "err3=[$(<err3)]"`,
			"+zsh:1> v=+zsh:1> echo t\n+zsh:1> v='' +zsh:1> true\n+zsh:1> set +x\nerr3=[t]\n",
		},
		{
			"set -x; v=$(echo t >&2) true 2>&-; set +x",
			"+zsh:1> v=+zsh:1> v='' +zsh:1> true\n+zsh:1> set +x\n",
		},
		{
			`set -x; v=$(echo t >&2) true 2>&- 2>err; set +x; echo "err=[$(<err)]"`,
			"+zsh:1> v=+zsh:1> echo t\n+zsh:1> v='' +zsh:1> true\n+zsh:1> set +x\nerr=[t]\n",
		},
		{
			`set -x; v=$(echo t >&2) true 2>err 2>&-; set +x; echo "err=[$(<err)]"`,
			"+zsh:1> v=+zsh:1> v='' +zsh:1> true\n+zsh:1> set +x\nerr=[]\n",
		},
		// No command word.
		{
			"set -x; v=$(echo t >&2) 2>/dev/null; set +x",
			"+zsh:1> v=+zsh:1> echo t\n+zsh:1> v='' \n+zsh:1> set +x\n",
		},
		{
			`set -x; v=1 w=$(echo t >&2) 2>err >out; set +x; echo "err=[$(<err)] out=[$(<out)]"`,
			"+zsh:1> v=1 w=+zsh:1> echo t\n+zsh:1> v=1 w='' \n+zsh:1> set +x\nerr=[t] out=[]\n",
		},
		// Controls this shell already answered: no redirection of 2, no
		// prefix, an untraced shell whose child traces, and a declaration.
		{
			"set -x; v=$(echo t >&2) true; set +x",
			"+zsh:1> v=+zsh:1> echo t\nt\n+zsh:1> v='' +zsh:1> true\n+zsh:1> set +x\n",
		},
		{
			"set -x; v=$(echo t >&2) true >/dev/null; set +x",
			"+zsh:1> v=+zsh:1> echo t\nt\n+zsh:1> v='' +zsh:1> true\n+zsh:1> set +x\n",
		},
		{
			"set -x; : $(echo t >&2) 2>/dev/null; set +x",
			"+zsh:1> echo t\nt\n+zsh:1> :\n+zsh:1> set +x\n",
		},
		{
			`v=$(set -x; echo t >&2) true 2>err; echo "err=[$(<err)]"`,
			"err=[+zsh:1> echo t\nt]\n",
		},
		{
			`v=$(set -x; echo t >&2) 2>err; echo "err=[$(<err)]"`,
			"err=[+zsh:1> echo t\nt]\n",
		},
		{
			"set -x; v=$(echo t >&2) typeset c=1 2>/dev/null; set +x",
			"+zsh:1> v=+zsh:1> echo t\n+zsh:1> v='' +zsh:1> typeset c=1\n+zsh:1> set +x\n",
		},
	} {
		out, st, _ := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, c.src)
		if out != c.want || st != 0 {
			t.Errorf("%q:\n got %q, status %d\nwant %q, status 0", c.src, out, st, c.want)
		}
	}
}
