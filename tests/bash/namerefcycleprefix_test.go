// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"regexp"
	"testing"
)

// cycleWarningLine is a cycle's warning, whoever says it and wherever it is
// located, so a row can say which name was warned about and where in the
// output, and nothing else about the line.
var cycleWarningLine = regexp.MustCompile(`(?m)^.*warning: ([a-z]): circular name reference$`)

// An assignment prefix over a name in a nameref cycle warns once, ahead of
// its value, and never costs the command. Its entry is a cell of the
// command's own with no reference in it, so an entry behind it whose cycle
// ran through it follows its reference into that cell, for a write and for a
// read alike, and warns about nothing.
//
// Measured 2026-12-27 on bash 5.3.20, `-c`, five runs a row, every run
// identical (#7891). See interp/namerefprefix.go.
func TestAPrefixOverACycleWarnsOnceAheadOfItsValue(t *testing.T) {
	const cycle = "declare -n a=b b=a; "
	const after = "; echo end $?"
	for _, tc := range []struct {
		name, src, want string
	}{
		{"a regular builtin", cycle + "a=1 true" + after, "W a\nend 0\n"},
		{"a program", cycle + "a=1 /usr/bin/true" + after, "W a\nend 0\n"},
		{"a special builtin", cycle + "a=1 :" + after, "W a\nend 0\n"},
		{"eval", cycle + "a=1 eval :" + after, "W a\nend 0\n"},
		{"a function", cycle + "f(){ :; }; a=1 f" + after, "W a\nend 0\n"},
		{"an append", cycle + "a+=1 true" + after, "W a\nend 0\n"},
		{"through command", cycle + "a=1 command true" + after, "W a\nend 0\n"},
		{"ahead of its value", cycle + "a=$(echo s >&2) true" + after, "W a\ns\nend 0\n"},
		{"ahead of its trace", cycle + "set -x; a=1 true; set +x" + after, "W a\n+ a=1\n+ true\n+ set +x\nend 0\n"},
		{"a child's entry", cycle + `a=1 /usr/bin/env | grep "^[ab]="` + after, "W a\na=1\nend 0\n"},
		{"a second entry follows into the first", cycle + `a=1 b=2 /usr/bin/env | grep "^[ab]="` + after, "W a\na=2\nend 0\n"},
		{"in either order", cycle + `b=2 a=1 /usr/bin/env | grep "^[ab]="` + after, "W b\nb=1\nend 0\n"},
		{"a read follows into the first", cycle + `a=1 c=$b /usr/bin/env | grep "^[abc]=" | sort` + after, "W a\na=1\nc=1\nend 0\n"},
		{"a function's view", cycle + "f(){ declare -p a b; }; a=1 b=2 f" + after, "W a\ndeclare -x a=\"2\"\ndeclare -n b=\"a\"\nend 0\n"},
		{"a function reads through the first", cycle + `f(){ echo "in $c"; }; a=1 c=$b f` + after, "W a\nin 1\nend 0\n"},
		// Controls: the take-back puts both references back, and a reference
		// that is not in a cycle hands the child its target, warning nothing.
		{"the references come back", cycle + "a=1 b=2 /usr/bin/true; declare -p a b" + after, "W a\ndeclare -n a=\"b\"\ndeclare -n b=\"a\"\nend 0\n"},
		{"not a cycle", `declare -n r=v; r=1 /usr/bin/env | grep "^[rv]="` + after, "v=1\nend 0\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, st := answersRun(t, tc.src)
			got := cycleWarningLine.ReplaceAllString(out, "W $1")
			if got != tc.want || st != 0 {
				t.Errorf("%s\n= %q at %d, want %q at 0", tc.src, got, st, tc.want)
			}
		})
	}
}
