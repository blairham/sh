// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A program's prefix entry over a numeric name is seen by the entries behind
// it as the number the letter makes of it, under `set -x` as without it; every
// other prefix takes the letter off, so the entries behind see the text.
// Measured 2026-12-25 on ksh93u+ 2012-08-01 (`/bin/ksh -c`) under `env -i
// PATH=/usr/bin:/bin`. The traced walk held the raw text and handed the
// program `y=3+4` (#7591). See interp/prefixheldfold.go.
func TestAProgramsPrefixOverANumericNameIsSeenFolded(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"traced, integer", `typeset -i n=12; set -x; n=3+4 y=$n /usr/bin/printenv y`, "+ /usr/bin/printenv y\n+ n=3+4\n+ y=7\n7\n"},
		{
			"traced, float", `typeset -F f=1.5; set -x; f=9 y=$f /usr/bin/printenv y`,
			"+ /usr/bin/printenv y\n+ f=9\n+ y=9.0000000000\n9.0000000000\n",
		},
		{"untraced", `typeset -i n=12; n=3+4 y=$n /usr/bin/printenv y`, "7\n"},
		// Controls: the letter comes off in front of anything but a program.
		{"a builtin", `typeset -i n=12; set -x; n=3+4 y=$n true`, "+ true\n+ n=3+4\n+ y=3+4\n"},
		{"through command", `typeset -i v=1; v=2+2 y=$v command typeset -p y`, "y=2+2\n"},
		{"a declaration", `typeset -i n=12; n=3+4 typeset z=$n; echo "z=$z n=$n"`, "z=3+4 n=3+4\n"},
		{"a function", `typeset -i n=12; function f { echo "f y=$y"; }; n=3+4 y=$n f`, "f y=3+4\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _ := runKsh(t, t.TempDir(), c.src)
			if out != c.want {
				t.Errorf("got %q, want %q", out, c.want)
			}
		})
	}
}
