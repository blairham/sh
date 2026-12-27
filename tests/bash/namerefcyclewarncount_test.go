// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"strings"
	"testing"
)

// A read through a name-reference cycle warns as many times as the shape of
// the expansion says, whatever the shape of the cycle and however many times
// this engine looks the name up.
//
// Measured 2026-12-27 on bash 5.3.20, `-c`, five runs a row, every run
// identical (#7877): one for the read, one more where a subscript names
// elements, two more for `@a`. The same figures for a two-name cycle, a
// three-name one, and two `local -n` in a function. See
// interp/cyclewarnings.go.
func TestACycleWarnsAsOftenAsTheExpansionSays(t *testing.T) {
	for _, cycle := range []struct{ name, pre, post string }{
		{"two names", "declare -n a=b b=a; ", ""},
		{"three names", "declare -n a=b b=c c=a; ", ""},
		{"two locals", "f(){ local -n a=b; local -n b=a; ", "; }; f"},
	} {
		for _, tc := range []struct {
			expr string
			want int
		}{
			{"$a", 1},
			{"${a:1}", 1},
			{"${a[0]}", 2},
			{"${a[@]}", 2},
			{`"${a[@]}"`, 2},
			{"${a[@]:1}", 2},
			{`"${a[@]:1:1}"`, 2},
			{"${a[@]: -1}", 2},
			{"${#a[@]}", 1},
			{"${#a[1]}", 1},
			{"${!a[@]}", 1},
			{"${a@a}", 3},
			{"${a[@]@a}", 4},
			// Two expansions are two counts.
			{"$a$a", 2},
		} {
			t.Run(cycle.name+"/"+tc.expr, func(t *testing.T) {
				src := cycle.pre + ": " + tc.expr + cycle.post + "; echo end"
				out, _ := answersRun(t, src)
				if got := strings.Count(out, "warning: a: circular name reference"); got != tc.want {
					t.Errorf("%s\n warned %d times, want %d:\n%s", src, got, tc.want, out)
				}
				if !strings.HasSuffix(out, "end\n") {
					t.Errorf("%s\n= %q, want it to go on", src, out)
				}
			})
		}
	}
}
