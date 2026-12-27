// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"bytes"
	"testing"

	"github.com/blairham/sh/driver"
)

// A walk through name references gives up after eight steps, and a walk that
// gives up is answered exactly as a cycle is — on every route, at every cost —
// with the depth sentence about the name the script wrote. **The depth
// decides**, and whether the chain loops does not: a reference chained into a
// cycle is past the depth, a chain of nine references is too, a cycle of nine
// names is the depth's and a cycle of eight is still the circle's.
//
// Each row is a transcript measured 2026-12-27 on GNU bash 5.3.20, `-c` with
// `X` as `$0`, five runs a row with every run identical. Before this a chain
// into a cycle said nothing and wrote nowhere, and a chain of nine references
// wrote its target (#7910).
//
// The minimal pair is the first two rows: the same cycle, written through a
// member (circular, about `a`) and through a reference into it (depth, about
// `c`).
func TestANamerefWalkPastEightStepsIsAnsweredAsACycle(t *testing.T) {
	t.Parallel()
	const (
		into  = "declare -n a=b b=a c=a; "
		chain = "v=1; declare -n r1=r2 r2=r3 r3=r4 r4=r5 r5=r6 r6=r7 r7=r8 r8=r9 r9=v; "
		eight = "v=1; declare -n r1=r2 r2=r3 r3=r4 r4=r5 r5=r6 r6=r7 r7=r8 r8=v; "
		cyc9  = "declare -n r1=r2 r2=r3 r3=r4 r4=r5 r5=r6 r6=r7 r7=r8 r8=r9 r9=r1; "
		cyc8  = "declare -n r1=r2 r2=r3 r3=r4 r4=r5 r5=r6 r6=r7 r7=r8 r8=r1; "
		dc    = "X: line 1: warning: c: maximum nameref depth (8) exceeded\n"
		dr    = "X: line 1: warning: r1: maximum nameref depth (8) exceeded\n"
		ca    = "X: line 1: warning: a: circular name reference\n"
		cr    = "X: line 1: warning: r1: circular name reference\n"
	)
	for _, c := range []struct {
		name, src, want string
		code            int
	}{
		{"pair: a member", into + `a=1; echo end`, ca, 1},
		{"pair: a reference into the cycle", into + `c=1; echo end`, dc, 1},
		{"a read", into + `echo "[$c]"; echo end $?`, dc + "[]\nend 0\n", 0},
		{"a declaration", into + `declare c=1; echo end $?`, dc + dc + "end 0\n", 0},
		{"an export", into + `export c=1; echo end $?`, dc + dc + dc + "end 1\n", 0},
		{"read", into + `read c <<< v; echo end $?`, dc + "end 1\n", 0},
		{"printf -v", into + `printf -v c x; echo end $?`, dc + "end 1\n", 0},
		{"unset", into + `unset c; declare -p c; echo end $?`, dc + dc + "X: line 1: declare: c: not found\nend 1\n", 0},
		{"an array literal", into + `c=(1); declare -p c`, dc + "declare -a c=([0]=\"1\")\n", 0},
		{"an element", into + `c[1]=z; declare -p c`, dc + dc + "declare -a c=([1]=\"z\")\n", 0},
		{"a subshell", into + `(c=1); echo sub $?`, dc + "sub 1\n", 0},
		{"eval", into + `eval c=1; echo end $?`, dc + "end 1\n", 0},
		{"a for loop", into + `for c in q; do echo body; done; echo end $?`, dc + "end 1\n", 0},
		{"let", into + `let c=1; echo end $?`, dc + dc + "end 0\n", 0},
		{"a prefix", into + `c=1 true; echo end $?`, dc + "end 0\n", 0},
		{"a function", into + `f(){ c=1; echo inf; }; f; echo end`, dc, 1},
		{"posix mode", into + `set -o posix; c=1; echo end`, dc, 127},
		{"a longer chain into it", `declare -n c=d d=a a=b b=a; c=1; echo end`, dc, 1},
		{"a chain of nine: write", chain + `r1=new; echo end`, dr, 1},
		{"a chain of nine: read", chain + `echo "[$r1]"; echo end $?`, dr + "[]\nend 0\n", 0},
		{"a chain of nine from its second", chain + `r2=new; echo "v=$v"`, "v=new\n", 0},
		{"a chain of eight", eight + `r1=new; echo "v=$v"`, "v=new\n", 0},
		{"a cycle of nine", cyc9 + `r1=1; echo end`, dr, 1},
		{"a cycle of eight", cyc8 + `r1=1; echo end`, cr, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var both bytes.Buffer
			code := driver.MainArgs(bashShell(&both, &both), []string{"bash", "-c", c.src, "X"})
			if got := both.String(); got != c.want || code != c.code {
				t.Errorf("%q at %d, want %q at %d", got, code, c.want, c.code)
			}
		})
	}
}
