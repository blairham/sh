// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// `command` in front of a program is transparent to the program's prefix: the
// child expands it and owns its failure, exactly as it does without the
// `command`. And without `posixbuiltins` the word reaches no builtin, so
// `command true` is a program as well. Measured 2026-12-22 on zsh 5.9.3,
// `-f`, under `env -i PATH=/usr/bin:/bin` (#6988). See
// Runner.commandsProgramTakesTheChildsRoute.
func TestCommandInFrontOfAProgramExpandsThePrefixInTheChild(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ src, want string }{
		{`y=$((i++)) command /usr/bin/true; echo $i`, "1\n"},
		{`y=$((i++)) command -p /usr/bin/true; echo $i`, "1\n"},
		{`y=$((i++)) command -- /usr/bin/true; echo $i`, "1\n"},
		// And `-p` still searches the default PATH, for the program alone.
		{`PATH=/nowhere; y=$((i++)) command -p ls / >/dev/null; echo $? $i`, "0 1\n"},
		{`unset j; y=${j::=5} command /usr/bin/true; echo "[$j]"`, "[]\n"},
		{`x=([i++]=a) command /usr/bin/true; echo $i`, "1\n"},
		{`x=([0]=a) command /usr/bin/true; echo after $?`, "zsh:1: bad subscript for direct array assignment: 0\nafter 1\n"},
		{`b[1/0]=v command /usr/bin/true; echo after $?`, "zsh:1: division by zero\nafter 1\n"},
		{`x=([i++]=a) y=$i:${x[1]} command /usr/bin/printenv y; echo $i`, "2:a\n1\n"},
		// A builtin's name is a program to this `command`.
		{`PATH=/usr/bin:/bin; y=$((i++)) command true; echo $i`, "1\n"},
		// The controls: with the option the builtin is this shell's, and
		// `-v` runs nothing.
		{`setopt posixbuiltins; y=$((i++)) command true; echo $i`, "2\n"},
		{`y=$((i++)) command -v /usr/bin/true >/dev/null; echo $i`, "2\n"},
	} {
		out, _ := runZsh(t, t.TempDir(), "b=(x y z); i=1; "+tc.src)
		if out != tc.want {
			t.Errorf("%s\n got %q\nwant %q", tc.src, out, tc.want)
		}
	}
}
