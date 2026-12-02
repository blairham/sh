// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// **`[[ -v name[sub] ]]` on a set scalar evaluates the subscript, and reads
// the scalar as element 0 in bash and ksh93** —
// Semantics.SetTestReadsAScalarAsElementZero (#7473). Measured 2026-12-02
// under `-c`: GNU bash 5.3.20, ksh93u+ 2012-08-01 and zsh 5.9.2. The `i` in
// each row is the evaluation, which every column does; the status is the
// split. A name holding nothing reads no subscript in zsh, which the last row
// holds.
func TestASetTestOnAScalarEvaluatesItsSubscript(t *testing.T) {
	for _, c := range []struct {
		src            string
		bashKsh, zshOn string
	}{
		{`x=; i=0; [[ -v x[i++] ]]; echo "st=$? i=$i"`, "st=0 i=1\n", "st=1 i=1\n"},
		{`x=a; i=5; [[ -v x[i++] ]]; echo "st=$? i=$i"`, "st=1 i=6\n", "st=1 i=6\n"},
		{`x=a; [[ -v x[1] ]]; echo "st=$?"`, "st=1\n", "st=1\n"},
		{`x=a; test -v "x[0]"; echo "st=$?"`, "st=0\n", "st=1\n"},
		{`unset x; i=0; [[ -v x[i++] ]]; echo "st=$? i=$i"`, "st=1 i=1\n", "st=1 i=0\n"},
	} {
		for name, want := range map[string]string{"bash": c.bashKsh, "ksh": c.bashKsh, "zsh": c.zshOn} {
			out, _, err := presets[name].Combined(t, dialecttest.Base{Dir: t.TempDir()}, c.src)
			if err != nil {
				t.Fatal(err)
			}
			if out != want {
				t.Errorf("%s: %s: got %q, want %q", name, c.src, out, want)
			}
		}
	}
}
