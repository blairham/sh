// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// TestARegularBuiltinsPrefixFollowsTheReference pins the other column of
// interp.Semantics.PrefixToARegularBuiltinFollowsAReference: a prefix over a
// name reference in front of a regular builtin writes through it to the
// target, as it does in front of every other command, where ksh93 makes the
// builtin a cell of its own (#7650). Measured 2026-12-25 on bash 5.3.20, `-c`.
func TestARegularBuiltinsPrefixFollowsTheReference(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, want string }{
		{"read sees IFS written", `declare -n u=IFS; u=, read a b <<< "p,q"; echo "a=$a"`, "a=p\n"},
		{"and it is given back", `declare -n u=IFS; u=, read a b <<< "p,q"; declare -p u; echo "[$IFS]"`, "declare -n u=\"IFS\"\n[ \t\n]\n"},
		{"an element reference is a fresh cell", `b=(x y z); declare -n u=b[1]; u=Z /usr/bin/printenv u`, "Z\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			out, _ := runBash(t, t.TempDir(), c.src)
			if out != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
			}
		})
	}
}
