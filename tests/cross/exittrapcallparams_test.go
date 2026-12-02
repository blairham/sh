// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// **The EXIT trap an `exit` inside a function runs sees the script's own
// parameters in dash and ash, and the call's in bash** —
// Semantics.ExitTrapInsideACallSeesTheScriptsParameters (#7465). Measured
// 2026-12-02 on script files: dash, BusyBox ash 1.37.0 in the pinned alpine
// image, GNU bash 5.3.20. The call's locals are visible in all three, which
// the `v=` column holds, and it is the script's list and not the caller's:
// a nested call and a `set --` inside one change nothing in dash and ash.
func TestTheExitTrapInsideACallSeesTheScriptsParameters(t *testing.T) {
	for _, c := range []struct{ name, src, script, call string }{
		{"a call", `trap 'echo 1=$1 n=$# v=$v' EXIT; set -- top; f() { local v=L; exit 0; }; f a b`, "1=top n=1 v=L\n", "1=a n=2 v=L\n"},
		{"a nested call", `trap 'echo 1=$1 n=$#' EXIT; set -- top; g() { exit 0; }; f() { g b c; }; f a`, "1=top n=1\n", "1=b n=2\n"},
		{"set -- inside the call", `trap 'echo 1=$1 n=$#' EXIT; set -- top; f() { set -- new; exit 0; }; f a`, "1=top n=1\n", "1=new n=1\n"},
	} {
		for name, want := range map[string]string{"dash": c.script, "ash": c.script, "bash": c.call} {
			out, _, err := presets[name].Combined(t, dialecttest.Base{Dir: t.TempDir()}, c.src)
			if err != nil {
				t.Fatal(err)
			}
			if out != want {
				t.Errorf("%s, %s: got %q, want %q", c.name, name, out, want)
			}
		}
	}
}
