// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// A read of an element that ends the script ends it before the operator
// behind it runs: ksh93 writes `subscript out of range` once for
// `${a[-5]:=x}`, where bash's read only reports and goes on to the store's
// own refusal, so it writes two lines.
//
// Measured 2026-12-25 on ksh93u+ 2012-08-01 and bash 5.3.20 from a script
// file (#7548).
func TestAnElementReadThatGivesUpRunsNoOperator(t *testing.T) {
	for _, tc := range []struct {
		dialect, src, want string
		status             int
	}{
		{"ksh", `a=(1); : ${a[-5]:=x}; echo same`, "ksh: line 2: a: subscript out of range\n", 1},
		{"ksh", `a=(1); : ${a[-5]=x}; echo same`, "ksh: line 2: a: subscript out of range\n", 1},
		{"ksh", `a=(1); : ${a[-5]:?m}; echo same`, "ksh: line 2: a: subscript out of range\n", 1},
		{"ksh", `a=(1); echo "${a[-5]:=x}"; echo same`, "ksh: line 2: a: subscript out of range\n", 1},
		{"ksh", `a=(1); (: ${a[-5]:=x}; echo in); echo "same $?"`, "ksh: line 2: a: subscript out of range\nsame 1\n", 0},
		// The control: the read that reports and carries on reaches the
		// store, which refuses in words of its own.
		{"bash", `a=(1); : ${a[-5]:=x}; echo same`, "bash: line 2: a: bad array subscript\nbash: line 2: a[-5]: bad array subscript\n", 2},
		{"bash", `a=(1); : ${a[-5]:?m}; echo same`, "bash: line 2: a: bad array subscript\nbash: line 2: a[-5]: m\n", 1},
	} {
		t.Run(tc.dialect+"/"+tc.src, func(t *testing.T) {
			out, st, err := presets[tc.dialect].Combined(t,
				dialecttest.Base{Dir: t.TempDir(), Route: interp.RouteScriptFile}, "\n"+tc.src+"\n")
			if err != nil {
				t.Fatal(err)
			}
			if got := out; got != tc.want || st != tc.status {
				t.Errorf("answered %q at %d, want %q at %d", got, st, tc.want, tc.status)
			}
		})
	}
}
