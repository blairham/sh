// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// The name ksh93 yields for `${!a[sub]}` carries the subscript as it
// resolved: the expanded word with its quoting removed, and for an indexed
// array the index the arithmetic came to.
//
// Measured 2026-12-02 on ksh93u+ under `-c` (#7497).
func TestAYieldedNameCarriesTheResolvedSubscript(t *testing.T) {
	for _, tc := range []struct {
		src, want string
	}{
		{`typeset -A a; a[""]=v; echo "${!a[""]=x}" "${!a[""]}"`, "a[] a[]\n"},
		{`typeset -A a; echo "${!a["x"]}" "${!a['y']}" "${!a[$'z']}"`, "a[x] a[y] a[z]\n"},
		{`typeset -A a; echo "${!a["x y"]}" "${!a[x"y"z]}" "${!a[a\ b]}"`, "a[x y] a[xyz] a[a b]\n"},
		{`typeset -a b; echo "${!b["1"]}" "${!b[1+1]}" "${!b[ 2 ]}"`, "b[1] b[2] b[2]\n"},
		{`b[3]=x; typeset -a e; echo "${!b[1+1]}" "${!e[1+1]}"`, "b[2] e[2]\n"},
		// The controls: no arithmetic over a name that is no indexed array,
		// and the whole-array spellings still list the keys.
		{`s=1; typeset -i n=3; echo "${!s[1+1]}" "${!n[1+1]}" "${!u[1+1]}"`, "s[1+1] n[1+1] u[1+1]\n"},
		{`typeset -A a; a[k]=1; b=(p q); echo "${!a[@]}" "${!b[@]}"`, "k 0 1\n"},
		// An empty key the table does not hold is `(null)`, by any route
		// and behind any operator; one it does hold is empty. The pair
		// holds the key fixed and moves only whether it is there (#7562).
		{`typeset -A a; e=; echo "${!a[""]}" "${!a[""]:-d}" "${!a[$e]-d}"`, "a[(null)] a[(null)] a[(null)]\n"},
		{`typeset -A a; a[k]=1; echo "${!a[""]}"`, "a[(null)]\n"},
		{`typeset -A a; a[""]=1; echo "${!a[""]}" "${!a[""]:-d}"`, "a[] a[]\n"},
		{`typeset -A a; echo "${!a[""]=x}" "${!a[" "]}" "${!u[""]}"`, "a[] a[ ] u[]\n"},
	} {
		t.Run(tc.src, func(t *testing.T) {
			out, _, err := presets["ksh"].Combined(t,
				dialecttest.Base{Dir: t.TempDir(), Route: interp.RouteCommandString}, tc.src+"\n")
			if err != nil {
				t.Fatal(err)
			}
			if out != tc.want {
				t.Errorf("answered %q, want %q", out, tc.want)
			}
		})
	}
}
