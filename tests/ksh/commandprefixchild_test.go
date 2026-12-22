// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// `command` in front of a program is transparent to the program's prefix: the
// child expands it, reads its subscript, and owns its failure, exactly as it
// does without the `command`. Measured 2026-12-22 on ksh93u+ 2012-08-01 from
// script files under `env -i PATH=/usr/bin:/bin` (#6988). See
// Runner.commandsProgramTakesTheChildsRoute.
func TestCommandInFrontOfAProgramExpandsThePrefixInTheChild(t *testing.T) {
	const warn = "ksh: line 2: warning: adding empty subscript\n"
	for _, c := range []struct{ name, src, want string }{
		{"a value's side effect", `y=$((i++)) command /usr/bin/true; echo $i`, "1\n"},
		{"after --", `y=$((i++)) command -- /usr/bin/true; echo $i`, "1\n"},
		{"under -p", `y=$((i++)) command -p /usr/bin/true; echo $i`, "1\n"},
		{"an assigning expansion", `unset j; y=${j:=5} command /usr/bin/true; echo "[$j]"`, "[]\n"},
		{"a subscript's side effect", `b[i++]=Q command /usr/bin/true; echo $i`, "1\n"},
		{"the entries behind see it", `b[i++]=Q y=$i:${b[1]} command /usr/bin/printenv y; echo $i`, "2:Q\n1\n"},
		{
			"a subscript that will not evaluate, located as the shell's",
			`b[1/0]=v command /usr/bin/true; echo after $?`, "ksh: line 2: 1/0: divide by zero\nafter 1\n",
		},
		{
			"a value that will not expand, located as the shell's",
			`y=$((1/0)) command /usr/bin/true; echo after $?`, "ksh: line 2: 1/0: divide by zero\nafter 1\n",
		},
		{
			"the trace reads the subscript in the child",
			`set -x; a[""]=1 command /usr/bin/true; set +x; typeset -p a`,
			"+ command /usr/bin/true\n" + warn + "+ a['']=1\ntypeset -A a=()\n",
		},
		{
			"traced, the side effect is the child's",
			`set -x; y=$((i++)) command /usr/bin/true; set +x; echo $i`, "+ command /usr/bin/true\n+ y=1\n1\n",
		},
		// The controls: a builtin behind `command` is this shell's, and so
		// is `-v`, which runs nothing.
		{"a builtin behind command", `y=$((i++)) command true; echo $i`, "2\n"},
		{"command -v", `y=$((i++)) command -v /usr/bin/true >/dev/null; echo $i`, "2\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _ := runKsh(t, t.TempDir(), "typeset -A a; b=(x y z); i=1\n"+c.src)
			if out != c.want {
				t.Errorf("got %q, want %q", out, c.want)
			}
		})
	}
}
