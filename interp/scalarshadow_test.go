// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"strings"
	"testing"

	. "github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// plainScalarShadowScript declares locals over names an enclosing function
// has already bound to a plain scalar — set, empty, declared without a value,
// assigned after the declaration — and over globals holding one: valueless,
// valued, valued from the name itself, with the integer letter, twice on one
// line and again on a later one, three calls deep, then unset, retyped,
// exported and frozen inside the scope, and every return putting the outer
// binding back. Shapes a vector may refuse run through `command eval`.
const plainScalarShadowScript = `p() { printf '[%s]' "$@"; echo; }
show() { for _q; do typeset -p "$_q" 2>&1 || echo "$_q:absent"; done; }
gs=global; ge=; gd=1; unset gd
in1() {
  local s e v w=$w n
  p "<${s-unset}>" "<${e-unset}>" "<${v-unset}>" "<${w-unset}>" "<${n-unset}>"
  show s e v w n
  s=in1; local -i n=2+3; local v=a v=b; show s n v
  in2; show s e v w n
  unset s; local s; show s; command eval 'typeset -u e; e=up'; export v; command eval 'readonly w'
  show s e v w
  case "$(export -p)" in *" v="*) echo v-exported;; *) echo v-not;; esac
}
in2() { local s=deep e w; p "<$s>" "<${e-unset}>" "<${w-unset}>"; in3; p "<$s>"; }
in3() { local s; s=three; local e=$s; show s e; local -i n=2+3 w; w=4*2; show n w; }
out() {
  local s=outer e= v w=wv n=7
  in1; p "<$s>"; show s e v w n
  local gs ge; p "<${gs-unset}>" "<${ge-unset}>"
  in1; show s e v w n gs ge
}
out; out; show s e v w n gs ge gd
set -a; sa() { local s=1; sb; }; sb() { local s t=2; show s t; case "$(export -p)" in *" s="*) echo s-exported;; *) echo s-not;; esac; }; sa; set +a
ee() { local x; ee2; show x; }; ee2() { local x; show x; x=set; }; ee; show x
`

// plainScalarShadowRows are lines from the start, the middle and the end of
// plainScalarShadowScript's output, so a comparison covers the whole script.
var plainScalarShadowRows = []string{"[<deep>]", "[<outer>]", "v-", "s-", "x:absent"}

// TestAPlainScalarShadowAnswersAsTheFullRoadDoes runs plainScalarShadowScript,
// and emptyShadowScript, with the route for a `local` operand over a plain
// scalar on and off — the route over nothing left on either way — and
// requires the same output and status under every vector the empty shadow is
// graded under, the route taken where a local does not inherit the outer
// value and nowhere else (#6423).
func TestAPlainScalarShadowAnswersAsTheFullRoadDoes(t *testing.T) {
	for _, src := range []struct {
		name, script string
		rows         []string
		atLeast      int
	}{
		{"scalar", plainScalarShadowScript, plainScalarShadowRows, 20},
		{"empty", emptyShadowScript, emptyShadowRows, 4},
	} {
		prog, err := syntax.Parse(src.script, syntax.Core())
		if err != nil {
			t.Fatal(err)
		}
		for vname, sem := range emptyShadowVectors() {
			t.Run(src.name+"/"+vname, func(t *testing.T) {
				inherits := vname == "inherits outer"
				run := declarationRouteRun(t, prog, sem, inherits, SetPlainScalarShadowShortcutForTest,
					func(r *Runner) (int, int) { return PlainScalarShadowsForTest(r), 0 })
				full, fullStatus, fullTaken, _ := run(false)
				short, shortStatus, taken, _ := run(true)
				if short != full || shortStatus != fullStatus {
					t.Errorf("with the route:\n%s(status %d)\nwithout it:\n%s(status %d)", short, shortStatus, full, fullStatus)
				}
				switch {
				case fullTaken != 0:
					t.Errorf("the route took %d operands with it off; want none", fullTaken)
				case !inherits && taken < src.atLeast:
					t.Errorf("the route took %d operands; want at least %d", taken, src.atLeast)
				case inherits && taken != 0:
					t.Errorf("the route took %d operands for a local inheriting the outer value; want none", taken)
				}
				for _, row := range src.rows {
					if !strings.Contains(full, row) {
						t.Errorf("the script did not reach %q:\n%s", row, full)
					}
				}
			})
		}
	}
}
