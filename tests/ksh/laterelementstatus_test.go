// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// TestALaterPipelineElementReadsAZeroStatus: every element of a pipeline
// after the first reads `$?` as 0, whatever ran before the pipeline, and the
// first element reads the status before it (#7253). Measured 2026-12-01 on
// ksh93u+ 2012-08-01, `-c`, every row. See
// interp.Semantics.LaterPipelineElementsReadAZeroStatus.
func TestALaterPipelineElementReadsAZeroStatus(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		// The issue's own rows.
		{"the last element", `(exit 7); true | echo $?`, "0\n"},
		{"braces", `(exit 7); false | { echo $?; }`, "0\n"},

		{"a middle element", `(exit 7); true | echo $? | cat`, "0\n"},
		{"parentheses", `(exit 7); true | ( echo $? )`, "0\n"},
		{"a function", `f() { echo $?; }; (exit 7); true | f`, "0\n"},
		{"an assignment", `(exit 7); true | x=$?; echo $x`, "0\n"},
		{"after a program", `(exit 7); /bin/echo | echo $?`, "0\n"},
		{"negated", `(exit 7); ! true | echo $?; :`, "0\n"},
		{"in a substitution", `(exit 7); x=$( true | echo $? ); echo $x`, "0\n"},
		{"after false", `false; true | echo $?`, "0\n"},

		// The controls: the first element, and the pipeline's own status.
		{"the first element", `(exit 7); echo $? | cat`, "7\n"},
		{"the first and the last", `(exit 7); echo $? | { read v; echo $v $?; }`, "7 0\n"},
		{"what the pipeline leaves", `(exit 7); true | false; echo $?`, "1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if out, st := runKsh(t, t.TempDir(), "PATH=/usr/bin:/bin; "+c.src); out != c.want || st != 0 {
				t.Errorf("got %q status %d, want %q at 0", out, st, c.want)
			}
		})
	}
}
