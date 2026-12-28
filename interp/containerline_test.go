// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	. "github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// emptyShadowContainerScript declares container operands — `local -a` here,
// respelled `local -A` by the test — over the states the route must answer as
// the full road does or leave to it: fresh valueless names; outer names that
// are set, exported, typed, frozen, arrays or tables; a name in the
// environment; `set -a`; a redeclaration on the same line and on a later one;
// a valued operand, a literal, a bad name and `--` on the line, each of which
// hands the rest to the full road; the bare word, which lists; a body that
// fills, retypes, exports, freezes and unsets what it declared; nested calls
// declaring the same name; a second call reusing the scope's records; and the
// return putting every one of them back. Shapes a vector may refuse are run
// through `command eval`.
const emptyShadowContainerScript = `p() { printf '[%s]' "$@"; echo; }
show() { for n; do typeset -p "$n" 2>&1 || echo "$n:absent"; done; }
ov=7; ex=8; export ex; typeset -i ti=3; command eval 'ta=(1 2)'; command eval 'typeset -A tt; tt[k]=v'
command eval 'readonly ro=5'
f() {
  local -a a b c d
  p "<${a-unset}>" "<${#b[@]}>" "<${c[0]-unset}>"
  show a b c d
  command eval 'a=(x y)'; command eval 'b[k]=2'; command eval 'c=word'; command eval 'd+=(z)'
  p "<${#a[@]}>" "<${b[@]-}>" "<${c-}>" "<${d[@]-}>"
  local -a ov ex ti ta tt BORN
  p "<${ov-unset}>" "<${ex-unset}>" "<${ti-unset}>" "<${BORN-unset}>"
  show ov ex ti ta tt BORN
  command eval 'local -a ro'; echo "<ro $?>"
  local -a a; local -a g h; local -a k k
  show a g h k
  export h; command eval 'readonly g'; unset k; command eval 'typeset -i e; e=1+1'
  case "$(export -p)" in *" h"*) echo h-exported;; *) echo h-not;; esac
  set -a; local -a sa sb; command eval 'sb=(3)'; set +a
  case "$(export -p)" in *sb*) echo sb-exported;; *) echo sb-not;; esac
  command eval 'local -a v1 v2=w v3'; show v1 v2 v3
  command eval 'local -a l1 l2=(1 2) l3'; show l1 l2 l3
  (local -a n1 1bad n2; echo "<bad $?>"; show n1 n2); echo "<after bad $?>"
  local -a -- m1 m2; show m1 m2
  local -a >/dev/null; echo "<bare $?>"
  inner
  p "<${#a[@]}>" "<${ii-unset}>"
}
inner() { local -a a ii; command eval 'a=(9)'; command eval 'ii=(1 1)'; p "${a[@]-}" "${#ii[@]}"; deeper; }
deeper() { local -a a; p "<${#a[@]}>"; command eval 'typeset -u a; a=up'; show a; }
f 3; f 4
show a b c d e g h k ov ex ti ta tt sa sb ii v1 v2 l1 n1 m1
p "<${ov-unset}>" "<${ex-unset}>" "<${#ta[@]}>"
k() { local -a x; unset x; local -a x; show x; local -a y; unset y; y=2; show y; }; k; show x y
cnt() { local -a n; n+=(1); p "${#n[@]}"; }; cnt; cnt; show n
echo container-script-end
`

// TestAContainerOperandLeavesTheCellTheFullRoadLeaves compares what a
// valueless container operand leaves in the name's cell — slots, attributes
// and the scalar view — with the route on and off, under every vector.
//
// The script-level comparison above cannot see it: in a dialect where a
// valueless declaration sets the name, the route stores the container's empty
// view and the declared-empty mark itself (Runner.declareAnEmptyContainerView),
// and dropping both left every `typeset -p`, `${(t)…}`, `${+…}`, append,
// export, retype and unset-then-declare reading the same, measured against the
// zsh dialect. A cell that differs is still a difference a later change could
// surface, so the state is compared directly (#6423).
func TestAContainerOperandLeavesTheCellTheFullRoadLeaves(t *testing.T) {
	src := `f() { local -a a b; local -A m; local -a c; cellstate a b m c; }
f; cellstate a b m c
`
	prog, err := syntax.Parse(src, syntax.Core())
	if err != nil {
		t.Fatal(err)
	}
	for vname, sem := range emptyShadowVectors() {
		sem.DeclareOptions = "aAgilnprux"
		t.Run(vname, func(t *testing.T) {
			run := func(on bool) (string, int) {
				was := SetEmptyShadowShortcutForTest(on)
				defer SetEmptyShadowShortcutForTest(was)
				var out strings.Builder
				dg := PosixDiagnostics()
				r := newTestRunner(t, &Runner{
					Stdout: &out, Stderr: &out, Semantics: &sem, Diagnostics: &dg, Name: "testsh",
					Dir: t.TempDir(),
				})
				r.SetLocalInheritsTheOuterValue(vname == "inherits outer")
				r.Register("cellstate", func(r *Runner, _ context.Context, args []string) int {
					for _, n := range args {
						fmt.Fprintln(r.Stdout, CellStateForTest(r, n))
					}
					return 0
				})
				if _, err := r.Run(context.Background(), prog); err != nil {
					t.Fatal(err)
				}
				return out.String(), EmptyShadowsForTest(r)
			}
			full, _ := run(false)
			short, taken := run(true)
			if short != full {
				t.Errorf("with the route:\n%swithout it:\n%s", short, full)
			}
			if vname != "inherits outer" && taken < 4 {
				t.Errorf("the route took %d operands; want 4", taken)
			}
		})
	}
}

// TestAContainerLineAnswersAsTheFullRoadDoes runs emptyShadowContainerScript
// spelled `local -a` and `local -A` with the route for an operand over
// nothing on and off, and again with only the line's own route off, under
// every vector, and requires the same output and status. A line of one
// container letter over plain names takes biLocal's line route, and its
// operands land the container through markDeclaredCompound as the full road
// lands it (#6423).
func TestAContainerLineAnswersAsTheFullRoadDoes(t *testing.T) {
	for _, letter := range []string{"-a", "-A"} {
		src := strings.ReplaceAll(emptyShadowContainerScript, "local -a", "local "+letter)
		prog, err := syntax.Parse(src, syntax.Core())
		if err != nil {
			t.Fatal(err)
		}
		for vname, sem := range emptyShadowVectors() {
			sem.DeclareOptions = "aAgilnprux"
			inherits := vname == "inherits outer"
			atLeast := 20
			if inherits {
				atLeast = 0
			}
			rows := []string{"[<unset>][<0>][<unset>]", "container-script-end\n"}
			t.Run(fmt.Sprintf("%s/%s", letter, vname), func(t *testing.T) {
				emptyShadowCompare(t, prog, sem, inherits, atLeast, rows)
			})
			t.Run(fmt.Sprintf("%s/%s/line", letter, vname), func(t *testing.T) {
				plainLineCompare(t, prog, sem, inherits, atLeast, rows)
			})
			// And the command's own route, which takes such a line ahead
			// of simpleCommand, with the utility's line route on and off.
			for _, line := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/%s/command/%v", letter, vname, line), func(t *testing.T) {
					declarationCommandCompare(t, prog, sem, inherits, line, routeBar{atLeast, -1}, rows)
				})
			}
		}
	}
}
