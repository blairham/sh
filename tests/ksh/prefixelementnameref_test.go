// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A subscripted prefix entry written through a name reference is the target's
// element, and the entries behind it see it under either name. Measured
// 2026-12-22 on ksh93u+ 2012-08-01 (`/bin/ksh`) under `env -i
// PATH=/usr/bin:/bin`. This shell refused to read a referenced entry's
// subscript in turn, so nothing was held through one: `r[1]=Q y=${b[1]} f`
// showed the body `y=y` (#7016). See interp/prefixsubscriptinturn.go.
//
// The controls are rows this shell answered already: the element stays after a
// function, and a frozen target is refused before anything is seen.
func TestAPrefixElementThroughAReferenceIsSeenBehindIt(t *testing.T) {
	const setup = `typeset -A a; b=(x y z); i=1; f() { echo "f y=$y"; }; typeset -n r=b q=a`
	for _, c := range []struct {
		name, src, want string
		status          int
	}{
		{"read through the target", `r[1]=Q y=${b[1]} f`, "f y=Q\n", 0},
		{"read through the reference", `r[1]=Q y=${r[1]} f`, "f y=Q\n", 0},
		{"to a program", `r[1]=Q y=${b[1]} /usr/bin/printenv y`, "Q\n", 0},
		{"a key", `q[k]=1 y=${a[k]} f`, "f y=1\n", 0},
		{"an append", `r[1]+=Q y=${r[1]} f`, "f y=yQ\n", 0},
		{"a chain", `typeset -n c=r; c[2]=W y="${b[*]}" f`, "f y=x y W\n", 0},
		{"a declaration's operand", `r[1]=Q typeset y=${b[1]}; echo "y=$y"`, "y=Q\n", 0},
		{"the subscript steps once", `r[i++]=Q y=$i:${b[1]} f; echo "i=$i"`, "f y=2:Q\ni=2\n", 0},
		// Controls.
		{"the element stays after a function", `r[1]=Q f; echo "${b[*]}"`, "f y=\nx Q z\n", 0},
		{"a frozen target", `readonly b; r[1]=Q y=${b[1]} f; echo after $?`, "ksh: line 2: b: is read only\n", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, st := runKsh(t, t.TempDir(), setup+"\n"+c.src)
			if st != c.status || out != c.want {
				t.Errorf("got %q (status %d), want %q at %d", out, st, c.want, c.status)
			}
		})
	}
}
