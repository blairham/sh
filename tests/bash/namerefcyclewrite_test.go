// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"strings"
	"testing"
)

// A write or an unset through a name-reference cycle says and costs what the
// operation decides: a bare assignment warns once and is a failed assignment,
// ending the script the way a readonly reassignment does; a declaration of the
// name warns twice and goes on at 0; `unset` warns twice and goes on at 0.
//
// Measured 2026-12-27 on bash 5.3.20, `-c`, five runs a row, every run
// identical (#7879). See Runner.cycleWriteRefused.
func TestAWriteThroughACycleCostsWhatTheOperationSays(t *testing.T) {
	const cycle = "declare -n a=b b=a; "
	for _, tc := range []struct {
		name, src string
		warns     int
		tail      string // what the output ends with after the warnings
		status    int
	}{
		{"assigned", cycle + "a=1; echo after", 1, "", 1},
		{"appended", cycle + "a+=1; echo after", 1, "", 1},
		{"three names", "declare -n a=b b=c c=a; a=1; echo after", 1, "", 1},
		{"in a function", cycle + "f(){ a=1; echo inf; }; f; echo after", 1, "", 1},
		{"in a subshell", cycle + "(a=1; echo sub); echo after $?", 1, "after 1\n", 0},
		{"in an eval", cycle + "eval a=1; echo after $?", 1, "after 1\n", 0},
		{"declared", cycle + "declare a=1; echo after $?", 2, "after 0\n", 0},
		{"declared, appended", cycle + "declare a+=1; echo after $?", 2, "after 0\n", 0},
		{"typeset", cycle + "typeset a=1; echo after $?", 2, "after 0\n", 0},
		{"unset", cycle + "unset a; echo after $?", 2, "after 0\n", 0},
		{"unset two", cycle + "unset a b; echo after $? ${a-u} ${b-u}", 2, "after 0 u u\n", 0},
		{"unset, three names", "declare -n a=b b=c c=a; unset a; echo after $?", 2, "after 0\n", 0},
		// Controls: `unset -n` takes the reference itself and says nothing,
		// and a cycle of a function's own references still lets the line
		// after a write run.
		{"unset -n", cycle + "unset -n a; echo after $?", 0, "after 0\n", 0},
		{
			// Its sentence is #7891's, so only what runs is asserted.
			"a function's own cycle",
			"g(){ declare -n a=y y=a; a=1; echo body; }; g 2>/dev/null; echo after",
			0, "body\nafter\n", 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, st := answersRun(t, tc.src)
			if got := strings.Count(out, "warning: a: circular name reference"); tc.warns >= 0 && got != tc.warns {
				t.Errorf("%s\n warned %d times, want %d:\n%s", tc.src, got, tc.warns, out)
			}
			rest := out
			if i := strings.LastIndex(out, "circular name reference\n"); i >= 0 {
				rest = out[i+len("circular name reference\n"):]
			}
			if rest != tc.tail || st != tc.status {
				t.Errorf("%s\n= %q at %d, want %q at %d (whole output %q)", tc.src, rest, st, tc.tail, tc.status, out)
			}
		})
	}
}
