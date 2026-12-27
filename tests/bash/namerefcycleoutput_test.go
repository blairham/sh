// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"strings"
	"testing"
)

// A builtin's output parameter, a loop variable or an arithmetic store that is
// a reference into a cycle costs what the route decides. `read`, `printf -v`
// and a `for` or `select` variable are refused as a freeze refuses them, with
// the cycle's sentence: one warning, and the freeze's status and give-up.
// `getopts` is the freeze's route too, at 1 rather than 2. An arithmetic store
// says the warning twice and fails nothing.
//
// Measured 2026-12-27 on bash 5.3.20, `-c`, five runs a row, every run
// identical (#7891). See Runner.outputParameterIsACycle.
func TestAnOutputThroughACycleCostsWhatTheRouteSays(t *testing.T) {
	const cycle = "declare -n a=b b=a; "
	for _, tc := range []struct {
		name, src string
		warns     int
		tail      string // what the output ends with after the warnings
	}{
		{"read", cycle + "read a <<< x; echo after $?", 1, "after 1\n"},
		{"read, a name after it", cycle + "read a z <<< 'x y'; echo after $? ${z-u}", 1, "after 2 u\n"},
		{"read, a name before it", cycle + "read z a <<< 'x y'; echo after $? ${z-u}", 1, "after 1 x\n"},
		{"printf -v", cycle + "printf -v a x; echo after $?", 1, "after 1\n"},
		{"getopts", cycle + "getopts x: a -x v; echo after $? $OPTARG $OPTIND", 1, "after 1 v 3\n"},
		{"getopts, an illegal option", cycle + "getopts :x a -y; echo after $? $OPTARG", 1, "after 1 y\n"},
		{"for", cycle + "for a in c; do echo body; done; echo after $?", 1, "after 1\n"},
		{"for, in a list", cycle + "for a in c; do echo body; done && echo and || echo or", 1, "or\n"},
		{"for, in a function", cycle + "f(){ for a in c; do echo body; done; echo inf $?; }; f", 1, "inf 1\n"},
		{"select", cycle + "select a in c; do echo body; break; done <<< 1 2>/dev/null; echo after $? $REPLY", 0, "after 1 1\n"},
		{"let", cycle + "let a=1; echo after $?", 2, "after 0\n"},
		{"let, incremented", cycle + "let a++; echo after $?", 3, "after 1\n"},
		{"an arithmetic command", cycle + "((a+=1)); echo after $?", 3, "after 0\n"},
		{"an arithmetic expansion", cycle + "echo $((a=3)); echo after $?", 2, "3\nafter 0\n"},
		// Controls: a reference that reaches a variable is written through
		// or re-aimed as before, and `read -a` makes the name an array
		// instead, which is not this route.
		{"read, not a cycle", "declare -n r=v; read r <<< x; echo after $? $v", 0, "after 0 x\n"},
		{"for, not a cycle", "declare -n r=v; for r in w; do echo body; done; declare -p r", 0, "body\ndeclare -n r=\"w\"\n"},
		{"read -a", cycle + "read -a a <<< x; echo after $?", 1, "after 0\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, st := answersRun(t, tc.src)
			if got := strings.Count(out, "warning: a: circular name reference"); got != tc.warns {
				t.Errorf("%s\n warned %d times, want %d:\n%s", tc.src, got, tc.warns, out)
			}
			rest := out
			if i := strings.LastIndex(out, "circular name reference\n"); i >= 0 {
				rest = out[i+len("circular name reference\n"):]
			}
			if rest != tc.tail || st != 0 {
				t.Errorf("%s\n= %q at %d, want %q at 0 (whole output %q)", tc.src, rest, st, tc.tail, out)
			}
		})
	}
}
