// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// TestAnAppendInFrontOfExecReachesTheReplacement pins this shell's answer to
// Semantics.AppendPrefixReachesExecsReplacement: `b+=Q` in front of `exec`
// hands the replacing program `b`, as `b=Q` does, where ksh93 hands nothing.
// Measured 2026-12-25 on GNU bash 5.3.20, `-c` (#7682).
func TestAnAppendInFrontOfExecReachesTheReplacement(t *testing.T) {
	const pe = "/usr/bin/printenv"
	const st = `; echo "[$?]"`
	path := map[string]string{"PATH": "/usr/bin:/bin"}
	for _, c := range []struct{ name, src, want string }{
		{"an assignment", `b=x; (b=Q exec ` + pe + ` b)` + st, "Q\n[0]\n"},
		{"an append", `b=x; (b+=Q exec ` + pe + ` b)` + st, "xQ\n[0]\n"},
		{"an append onto an array", `b=(x y); (b+=Q exec ` + pe + ` b)` + st, "xQ\n[0]\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _ := runBashWithEnv(t, path, c.src)
			if out != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
			}
		})
	}
}
