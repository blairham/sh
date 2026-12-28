// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"context"
	"strings"
	"testing"

	. "github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// plainArithSpanScript puts each expansion the plain read takes inside arithmetic
// — `${+m[key]}`, `${m[key]}`, `${m[key]-text}`, `${#name}` and a bare name —
// in `(( ))`, `$(( ))`, a C-style `for` and an array subscript, beside the
// neighbors it declines: an absent key, an empty key, an element whose value
// is an expression or holds a bracket, a quote or a backslash, an indexed
// array, a scalar, a produced table, a reference, an unset name under `set
// -u`, an operator, and a subscript of its own inside a subscript the script
// wrote.
//
// Shapes that fail are run in a subshell, so a refusal is part of the output
// both runs must agree on and the script carries on.
const plainArithSpanScript = `p() { printf '[%s]' "$@"; echo; }
typeset -A m; m[a]=1; m[b]=2; m[e]=; m[x]='1+2'; m[y]='a[1]'; m[q]="'3'"; m[s]='4\5'
k=a; n=5; s=abc; w='2*3'
(( ${+m[a]} )); p $? $(( ${+m[a]} + ${+m[zz]} )) $(( ${+m[$k]} * 10 ))
p $(( ${m[a]} + ${m[b]} )) $(( ${m[$k]} )) $(( ${m[zz]-7} )) $(( ${m[e]-9} + 0 ))
p $(( ${#s} )) $(( ${#s} > 2 )) $(( $n + 1 )) $(( ${n} * $n ))
p $(( ${m[x]} * 2 )) $(( $w + 1 )); (p $(( ${m[y]} ))); echo "<$?>"
(p $(( ${m[q]} ))); echo "<$?>"; (p $(( ${m[s]} ))); echo "<$?>"
m[b1]='\'; m[b2]='\\'; m[b3]='1\*2'; m[b4]='1\'; b5='\\\'
for k in b1 b2 b3 b4; do (p $(( ${m[$k]} ))); echo "<$?>"; done; (p $(( $b5 ))); echo "<$?>"
(p $(( ${+m[]} ))); echo "<$?>"; (p $(( ${m[zz]} + 1 ))); echo "<$?>"
a=(5 6 7); p $(( ${a[1]} + ${+a[1]} )) $(( ${#a} )); p $(( ${+s} )) $(( ${+nosuch} ))
p $(( ${+TABLE[0]} )) $(( ${TABLE[0]-0} ))
command eval 'typeset -n ref=m'; command eval 'p $(( ${+ref[a]} ))'; echo "<$?>"
p $(( ${m[a]:-3} )) $(( ${#m[a]} )) $(( ${m[a]:+4} ))
typeset -A c; c[1]=one; i=1; p $(( ${+c[$i]} )) $(( a[${+m[a]}] ))
t=0; for (( j = 0; j < ${#s}; j++ )); do (( t += ${+m[a]} + ${m[b]} )); done; p $t
(set -u; p $(( $nosuch + 1 ))); echo "<$?>"; (set -u; p $(( ${#nosuch} ))); echo "<$?>"
echo arith-end
`

// plainArithSpanVectors are the answers the script is run under: the base vector,
// and one where an expansion's result is taken as a pattern, which the read
// leaves to the full road.
func plainArithSpanVectors() map[string]Semantics {
	base := testSemantics()
	base.DeclareOptions = "aAilnprux"
	base.GlobExpansionResults = No
	globbed := base
	globbed.GlobExpansionResults = Yes
	return map[string]Semantics{
		"base":    base,
		"globbed": globbed,
	}
}

// plainArithSpanRun runs plainArithSpanScript under sem with the plain read held on
// or off, and returns what it printed, its status and how many expansions came
// by the plain read.
func plainArithSpanRun(t *testing.T, sem Semantics, on bool) (string, int, int) {
	t.Helper()
	d := syntax.Core()
	d.ParamSetTestFlag = true
	f, err := syntax.Parse(plainArithSpanScript, d)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	was := SetPlainArithSpanShortcutForTest(on)
	defer SetPlainArithSpanShortcutForTest(was)
	var out strings.Builder
	r := plainParamRunner(t, sem, &out)
	r.Dialect = &d
	st, rerr := r.Run(context.Background(), f)
	if rerr != nil {
		return out.String() + "unsupported: " + rerr.Error(), -1, PlainArithReadsForTest(r)
	}
	return out.String(), st, PlainArithReadsForTest(r)
}

// TestAPlainArithmeticExpansionAnswersAsTheFullRoadDoes runs plainArithSpanScript
// with the plain read of an expansion inside arithmetic on and off, under each
// vector, and requires byte-identical output and status (#6423). It also
// requires the read to be taken with it on, unless the vector leaves every
// expansion to the full road, and never with it off, and the script to have
// reached the rows the comparison leans on.
//
// The switch is a package variable and these rows hold it, so they run one
// after another rather than side by side.
func TestAPlainArithmeticExpansionAnswersAsTheFullRoadDoes(t *testing.T) {
	for name, sem := range plainArithSpanVectors() {
		t.Run(name, func(t *testing.T) {
			full, fullStatus, fullReads := plainArithSpanRun(t, sem, false)
			short, shortStatus, reads := plainArithSpanRun(t, sem, true)
			if short != full || shortStatus != fullStatus {
				t.Errorf("with the plain read:\n%s(status %d)\nwithout it:\n%s(status %d)",
					short, shortStatus, full, fullStatus)
			}
			if fullReads != 0 {
				t.Errorf("the plain read was taken %d times with it off; want none", fullReads)
			}
			// Measured: 26 of the script's expansions are the plain read's.
			want := 26
			if name == "globbed" {
				want = 0
			}
			if reads < want || (want == 0 && reads != 0) {
				t.Errorf("the plain read was taken %d times; want at least %d\n%s", reads, want, full)
			}
			for _, row := range []string{"[0][1][10]\n", "[3][1][7][0]\n", "[3][1][6][25]\n", "arith-end\n"} {
				if !strings.Contains(full, row) {
					t.Errorf("the script did not reach %q:\n%s", row, full)
				}
			}
		})
	}
}
