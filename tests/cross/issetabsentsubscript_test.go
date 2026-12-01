// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// **`-v` on a name holding nothing still reads the subscript in bash and
// ksh93, and does not in zsh** — Semantics.SetTestReadsAnAbsentNamesSubscript.
// Measured 2026-12-01 under `-c`, `x` never created: bash 5.3.20 and ksh93u+
// print `st=1 i=1` for both spellings, zsh 5.9.2 prints `st=1 i=0`; this shell
// printed `st=1 i=0` in all three (#7196). The array that exists is the
// control, read in every dialect.
func TestASetTestOnAnAbsentNameReadsItsSubscript(t *testing.T) {
	rows := []struct{ src, yes, no string }{
		{`i=0; [[ -v x[i++] ]]; echo "st=$? i=$i"`, "st=1 i=1\n", "st=1 i=0\n"},
		{`i=0; test -v "x[i++]"; echo "st=$? i=$i"`, "st=1 i=1\n", "st=1 i=0\n"},
		{`x=(a); i=0; [[ -v x[i++] ]]; echo "i=$i"`, "i=1\n", "i=1\n"},
	}
	for name, reads := range map[string]bool{"bash": true, "ksh": true, "zsh": false} {
		for _, c := range rows {
			want := c.no
			if reads {
				want = c.yes
			}
			out, _, err := presets[name].Combined(t, dialecttest.Base{Dir: t.TempDir()}, c.src+"\n")
			if err != nil {
				t.Fatal(err)
			}
			if out != want {
				t.Errorf("%s: %s: got %q, want %q", name, c.src, out, want)
			}
		}
	}
}
