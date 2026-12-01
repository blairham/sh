// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A reference declaration whose name carries a subscript is refused as the
// array's in ksh93 — named by its base, and as frozen first where the base
// is — and as the operand's in bash.
//
// Measured 2026-12-01 under `-c` on ksh93u+ 2012-08-01 and bash 5.3.20
// (#7204).
func TestASubscriptedReferenceNameIsRefusedAsTheArrays(t *testing.T) {
	for _, tc := range []struct{ dialect, src, want string }{
		{"ksh", `typeset -A a; typeset -n 'a[k]=1'`, "typeset: a: reference variable cannot be an array"},
		{"ksh", `typeset -a a; typeset -n 'a[1]=1'`, "typeset: a: reference variable cannot be an array"},
		{"ksh", `typeset -n q[1]=x`, "typeset: q: reference variable cannot be an array"},
		{"ksh", `typeset -A a; readonly a; typeset -n 'a[k]=1'`, "typeset: a: is read only"},
		{"bash", `declare -n 'x[3]=y'`, "declare: x[3]: reference variable cannot be an array"},
		{"bash", `declare -A x; readonly x; declare -n 'x[k]=y'`, "declare: x[k]: reference variable cannot be an array"},
	} {
		t.Run(tc.dialect+"/"+tc.src, func(t *testing.T) {
			out, _, err := presets[tc.dialect].Combined(t, dialecttest.Base{Dir: t.TempDir()}, tc.src)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("answered %q, want it to contain %q", out, tc.want)
			}
		})
	}
}
