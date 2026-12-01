// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// Quoting written inside an unquoted expansion's subscript counts for the
// word in ksh93, as a quoted null in front of the expansion would; bash does
// not count it.
//
// Measured 2026-12-01 under `-c` on ksh93u+ 2012-08-01 and bash 5.3.20
// (#7209).
func TestAQuotedSubscriptKeepsTheEmptyField(t *testing.T) {
	const fields = `; printf '[%s]' "$@"; echo "<$#>"`
	for _, tc := range []struct{ dialect, src, want string }{
		{"ksh", `typeset -A a; a[k]=; set -- ${a["k"]}` + fields, "[]<1>\n"},
		{"ksh", `typeset -A a; a[k]=; set -- ${a['k']}` + fields, "[]<1>\n"},
		{"ksh", `typeset -A a; a[k]=; k=k; set -- ${a["$k"]}` + fields, "[]<1>\n"},
		{"ksh", `b=(""); set -- ${b["0"]}` + fields, "[]<1>\n"},
		{"ksh", `typeset -A a; a[k]=" a "; set -- ${a["k"]}` + fields, "[][a]<2>\n"},
		{"ksh", `typeset -A a; a[k]="x y"; set -- ${a["k"]}` + fields, "[x][y]<2>\n"},
		// Controls: no quoting in the brackets, and the column that does
		// not count it.
		{"ksh", `typeset -A a; a[k]=; set -- ${a[k]}` + fields, "[]<0>\n"},
		{"bash", `declare -A a; a[k]=; set -- ${a["k"]}` + fields, "[]<0>\n"},
	} {
		t.Run(tc.dialect+"/"+tc.src, func(t *testing.T) {
			out, _, err := presets[tc.dialect].Combined(t, dialecttest.Base{Dir: t.TempDir()}, tc.src)
			if err != nil {
				t.Fatal(err)
			}
			if out != tc.want {
				t.Errorf("answered %q, want %q", out, tc.want)
			}
		})
	}
}
