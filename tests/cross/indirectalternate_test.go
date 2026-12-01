// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// Where `${!name}` yields a name, `+` and `:+` behind it give their word,
// since a name is always set and never empty; through a bare reference both
// columns that have one agree. Under `set -u` an unset written name is
// refused behind `-` and `+` and not behind `=` or `?`.
//
// Measured 2026-12-01 under `-c` on ksh93u+ 2012-08-01 and bash 5.3.20
// (#7210).
func TestAnOperatorBehindAYieldedName(t *testing.T) {
	for _, tc := range []struct{ dialect, src, want string }{
		{"ksh", `v=1; echo "<${!v+x}>" "<${!v:+x}>"`, "<x> <x>\n"},
		{"ksh", `unset v; echo "<${!v+x}>"`, "<x>\n"},
		{"ksh", `typeset -A a; echo "<${!a[k]+x}>" "<${!a[k]-d}>"`, "<x> <a[k]>\n"},
		{"ksh", `typeset -n r=v; v=1; echo "<${!r+x}>" "<${!r-d}>"`, "<x> <v>\n"},
		{"bash", `declare -n r=v; v=1; echo "<${!r+x}>" "<${!r-d}>"`, "<x> <v>\n"},
		{"ksh", `set -u; unset v; (echo "<${!v+x}>") 2>/dev/null; echo "st=$?"; echo "<${!v=d}>" "<${!v?m}>"`, "st=1\n<v> <v>\n"},
		// Control: an indirection bash resolves is the target's question.
		{"bash", `v=w; unset w; echo "<${!v+x}>" "<${!v-d}>"`, "<> <d>\n"},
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
