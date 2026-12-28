// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A program's prefix over a function's own unaimed reference runs the program
// in bash, whatever the value names: the shape ksh93 refuses (#8004).
// Measured 2026-12-28 on bash 5.3.20, `-c`, five runs a row, every run
// identical. See interp.Semantics.ProgramsPrefixAimingTheCallsOwnReferenceIsRefused.
func TestAProgramsPrefixOverAnUnaimedLocalReferenceRuns(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{
			"aimed at itself",
			`x=5; f() { local -n x; x=x /bin/echo RAN; echo "st=$?"; declare -p x; }; f`,
			"RAN\nst=0\ndeclare -n x\n",
		},
		{
			"aimed at a name that is nowhere",
			`x=5; f() { local -n x; x=y /bin/echo RAN; echo "st=$?"; }; f`,
			"RAN\nst=0\n",
		},
		{
			"aimed at a local, from a function-keyword body",
			`x=5; function f { local -n x; local y=1; x=y /bin/echo RAN; echo "st=$?"; }; f`,
			"RAN\nst=0\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, st, err := preset.CombinedWithPrelude(t, dialecttest.Base{Dir: t.TempDir()}, tc.src)
			if err != nil {
				t.Fatalf("run %q: %v", tc.src, err)
			}
			if out != tc.want || st != 0 {
				t.Errorf("%s = %q (status %d), want %q", tc.src, out, st, tc.want)
			}
		})
	}
}
