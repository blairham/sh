// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// A prefix entry over a numeric name is seen by the entries behind it as the
// number the letter makes of it, subscripted or not, and the letter evaluates
// the value once. Measured 2026-12-25 on zsh 5.9.3, `-f -c`, under `env -i
// PATH=/usr/bin:/bin`. This shell held the raw text, and nothing at all for a
// subscripted entry, wherever a walk holds the prefix ahead of its store
// (#7591). See interp/prefixheldfold.go.
func TestAPrefixOverANumericNameIsSeenFolded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ src, want string }{
		{`typeset -i n=12; n=3+4 typeset z=$n; echo "z=$z n=$n"`, "z=7 n=12\n"},
		{`typeset -F f=1.5; f=9 typeset z=$f; echo "z=$z f=$f"`, "z=9.0000000000 f=1.5000000000\n"},
		{`typeset -F f=1.5; f[2]=9 typeset z=$f; echo "z=$z f=$f"`, "z=9.0000000000 f=9.0000000000\n"},
		{`typeset -i n=12; n[2]=9 typeset z=$n; echo "z=$z n=$n"`, "z=9 n=9\n"},
		{`typeset -i n=12; n[2]=3+4 typeset z=$n; echo "z=$z n=$n"`, "z=7 n=7\n"},
		{`typeset -i n=12; n[2]=9 y=$n /usr/bin/printenv y`, "9\n"},
		// Once: the step is made in walk order and not again by the store.
		{`typeset -i n; i=0; n=i++ typeset y=$i:$n; echo "$y i=$i n=$n"`, "1:0 i=1 n=0\n"},
		{`typeset -i n=12; i=1; n[i++]=5 typeset z=$n:$i; echo "z=$z i=$i n=$n"`, "z=5:2 i=2 n=5\n"},
		// The base the text teaches is the store's, and goes with the prefix.
		{`typeset -i n=12; n=0x10 typeset z=$n; typeset -p n z`, "typeset -i n=12\ntypeset z='16#10'\n"},
		// A float keeps every digit it was assigned, not only the ones shown.
		{`typeset -F 3 f=1; f=1.0/3 y=$((f*3)) eval 'echo $y $f'`, "1. 0.333\n"},
		// Under the trace, in front of a builtin, a function and a program.
		{`typeset -i n=12; set -x; n=3+4 y=$n true`, "+zsh:1> n=3+4 y=7 +zsh:1> true\n"},
		{
			`typeset -i n=12; f() { echo "f y=$y"; }; set -x; n=3+4 y=$n f 2>/dev/null`,
			"+zsh:1> n=3+4 y=7 +zsh:1> f\nf y=7\n",
		},
		{`typeset -i n=12; set -x; n=3+4 y=$n /usr/bin/printenv y`, "+zsh:1> n=3+4 y=7 /usr/bin/printenv y\n7\n"},
		{
			`typeset -F f=1.5; set -x; f=9 y=$f /usr/bin/printenv y`,
			"+zsh:1> f=9 y=9.0000000000 /usr/bin/printenv y\n9.0000000000\n",
		},
		// A value the letter will not take is said once.
		{
			`typeset -i n=12; n=1+ y=2 typeset z=$n; echo after`,
			"zsh:1: bad math expression: operand expected at end of string\n",
		},
		// The controls: a route that stores as it walks, and an append.
		{`typeset -i n=12; f() { echo "f y=$y"; }; n=3+4 y=$n f`, "f y=7\n"},
		{`typeset -i n=12; n+=3 typeset z=$n; echo "z=$z n=$n"`, "z=15 n=12\n"},
	} {
		out, _ := runZsh(t, t.TempDir(), tc.src)
		if out != tc.want {
			t.Errorf("%s\n got %q\nwant %q", tc.src, out, tc.want)
		}
	}
}
