// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// The prefix walked ahead of a declaration's operand writes each entry's line
// as the entry is performed, so a value that will not expand complains after
// the lines of the entries in front of it, and the entry that failed has no
// line. Measured 2026-12-28 on ksh93u+ 2012-08-01 (`/bin/ksh`), five runs
// each from `-c` and from a script file, `echo after` behind each. This shell
// wrote every line after the complaint, the failed entry's with an empty
// value (#8065).
func TestAFailedPrefixEntryIsTracedInTurnAheadOfTheOperand(t *testing.T) {
	const fail = "ksh: 1/0: divide by zero\n"
	for _, c := range []struct{ name, src, want string }{
		{"typeset", `set -x; v=1 w=$((1/0)) typeset c=1`, "+ v=1\n" + fail},
		{"the first entry", `set -x; v=$((1/0)) typeset c=1`, fail},
		{"two in front", `set -x; v=1 w=2 x=$((1/0)) typeset c=1`, "+ v=1\n+ w=2\n" + fail},
		{"export", `set -x; v=1 w=$((1/0)) export c=1`, "+ v=1\n" + fail},
		{"readonly", `set -x; v=1 w=$((1/0)) readonly c=1`, "+ v=1\n" + fail},
		{"an array literal", `set -x; v=1 w=$((1/0)) typeset -a c=(1 2)`, "+ v=1\n" + fail},
		{"a compound body", `set -x; v=1 w=$((1/0)) typeset c=(a=1)`, "+ v=1\n" + fail},
		{"a value that unwinds", `set -x; v=1 w=${u?boom} typeset c=1`, "+ v=1\nksh: u: boom\n"},
		{
			"a substitution in front",
			`set -x; v=$(echo s >&2) w=$((1/0)) typeset c=1`,
			"+ echo s\n+ 1>& 2\ns\n+ v=''\n" + fail,
		},
		{
			"a substitution behind, which now runs after the line in front",
			`set -x; v=1 w=$(echo s >&2) typeset c=1`,
			"+ v=1\n+ echo s\n+ 1>& 2\ns\n+ w=''\n+ c=1\n+ typeset c\n+ echo after\nafter\n",
		},
		// Already answered: no operand, so the ordinary walk performs it.
		{"no operand to write", `set -x; v=1 w=$((1/0)) typeset c`, "+ v=1\n" + fail},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _, _ := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, c.src+"\necho after")
			if out != c.want {
				t.Errorf("got %q, want %q", out, c.want)
			}
		})
	}
}
