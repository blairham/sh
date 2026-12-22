// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// An external command's assignment prefix is expanded in the child that runs
// it: a side effect in a value stays there, and a subscript the literal
// refuses costs the child. Measured 2026-10-16 on zsh 5.9.2, `-f`, under `env
// -i PATH=/usr/bin:/bin` — see Semantics.PrefixExpandsInTheExternalCommandsChild
// (#6784, #6783).
func TestAnExternalCommandsPrefixExpandsInItsChild(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ src, want string }{
		{`i=1; y=$((i++)) /usr/bin/true; echo $i`, "1\n"},
		{`unset i; y=${i::=5} /usr/bin/true; echo "[$i]"`, "[]\n"},
		{`i=1; x=(${$((i++))}) /usr/bin/true; echo $i`, "1\n"},
		{`i=1; x=([i++]=a) /usr/bin/true; echo $i`, "1\n"},
		{`x=([0]=a) /usr/bin/true; echo after $?`, "zsh:1: bad subscript for direct array assignment: 0\nafter 1\n"},
		{`x=([1/0]=a) /usr/bin/true; echo after $?`, "zsh:1: division by zero\nafter 1\n"},
		// The entries behind still see it, in the child.
		{`i=1; x=([i++]=a) y=$i:${x[1]} /usr/bin/printenv y; echo $i`, "2:a\n1\n"},
		// The control: a builtin's prefix is expanded in this shell.
		{`i=1; y=$((i++)) true; echo $i`, "2\n"},
	} {
		out, _ := runZsh(t, t.TempDir(), tc.src)
		if out != tc.want {
			t.Errorf("%s\n got %q\nwant %q", tc.src, out, tc.want)
		}
	}
}

// And `set -x` does not change it: the walk that writes the prefix's line
// expands in the same copy, so a step in a value is still the child's and an
// element write is held there for the entries behind it. Measured 2026-12-22
// on zsh 5.9.2, `-f -c`, under `env -i PATH=/usr/bin:/bin` (#7015).
func TestATracedProgramsPrefixExpandsInItsChild(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ src, want string }{
		{
			`set -x; i=1; y=$((i++)) /usr/bin/true; echo "i=$i"`,
			"+zsh:1> i=1 \n+zsh:1> y=1 /usr/bin/true\n+zsh:1> echo 'i=1'\ni=1\n",
		},
		{`b=(x y z); set -x; b[1]=Q y=${b[1]} /usr/bin/printenv y`, "+zsh:1> b[1]=Q y=Q /usr/bin/printenv y\nQ\n"},
		{
			`b=(x y z); i=1; set -x; b[i++]=Q y=$i /usr/bin/printenv y; echo "i=$i"`,
			"+zsh:1> b[i++]=Q y=2 /usr/bin/printenv y\n2\n+zsh:1> echo 'i=1'\ni=1\n",
		},
		{
			`set -x; unset j; y=${j::=5} /usr/bin/true; echo "[$j]"`,
			"+zsh:1> unset j\n+zsh:1> y=5 /usr/bin/true\n+zsh:1> echo '[]'\n[]\n",
		},
		{
			`set -x; i=1; y=$((i++)) command /usr/bin/true; echo $i`,
			"+zsh:1> i=1 \n+zsh:1> y=1 /usr/bin/true\n+zsh:1> echo 1\n1\n",
		},
		// The controls: a builtin's prefix and a function's are this shell's.
		{`set -x; i=1; y=$((i++)) :; echo $i`, "+zsh:1> i=1 \n+zsh:1> y=1 +zsh:1> :\n+zsh:1> echo 2\n2\n"},
		{
			`f() { :; }; set -x; i=1; y=$((i++)) f; echo $i`,
			"+zsh:1> i=1 \n+zsh:1> y=1 +zsh:1> f\n+f:0> :\n+zsh:1> echo 2\n2\n",
		},
	} {
		out, _ := runZsh(t, t.TempDir(), tc.src)
		if out != tc.want {
			t.Errorf("%s\n got %q\nwant %q", tc.src, out, tc.want)
		}
	}
}
