// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"testing"

	. "github.com/blairham/sh/interp"
)

// No reads a subscript's brackets again from their text for the store, so a
// substitution in them runs a second time, after the word; Yes stores where
// the read landed and runs it once. Each substitution appends a mark to a
// file, and the EXIT trap prints the marks and the first three elements. The
// rows hold the brackets fixed and move only whether the store happens —
// `:-`, and `:=` over an element that is set, are the controls (#7664).
func TestTheAssignOperatorReexpandsTheBracketsForTheStore(t *testing.T) {
	t.Parallel()
	const s = `$(printf s >>"$f"; echo 1)`
	for _, tc := range []struct{ name, src, yes, no string }{
		{"the colon form fires", `: ${x[` + s + `]:=v}`, "s - v -", "ss - v -"},
		{"the colon-less form fires", `: ${x[` + s + `]=v}`, "s - v -", "ss - v -"},
		{"a backquoted substitution", ": ${x[`printf s >>\"$f\"; echo 1`]:=v}", "s - v -", "ss - v -"},
		{
			"the word comes first, and the store lands where the second expansion does",
			`n=0; : ${x[$(printf s$n >>"$f"; echo $n)]:=$((n=2))}`, "s0 2 - -", "s0s2 - - 2",
		},
		{"an arithmetic substitution", `i=0; : ${x[$((i++))]:=v}; printf i$i >>"$f"`, "i1 v - -", "i2 - v -"},
		{"an element that is set, the control", `x=(a b); : ${x[` + s + `]:=v}`, "s a b -", "s a b -"},
		{"the default operator, the control", `: ${x[` + s + `]:-v}`, "s - - -", "s - - -"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, ans := range []struct {
				a    Answer
				want string
			}{{Yes, tc.yes}, {No, tc.no}} {
				f := t.TempDir() + "/marks"
				const report = `trap 'read -r m <"$f"; printf "%s" "$m"; for k in 0 1 2; do printf " %s" "${x[k]--}"; done; echo' EXIT; `
				out, _ := runGrammar(t, `f=`+f+`; : >"$f"; `+report+tc.src, nil, func(r *Runner) {
					sem := *r.Semantics
					sem.AssignOperatorStoresWhereTheReadLanded = ans.a
					r.Semantics = &sem
				})
				if want := ans.want + "\n"; out != want {
					t.Errorf("answer %v: got %q, want %q", ans.a, out, want)
				}
			}
		})
	}
}
