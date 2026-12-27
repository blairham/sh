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

// plainElementScript reads table elements in every place plainElementRead
// answers — a word that is split and matched, an assignment's value, a
// condition's operand and a double-quoted span — over values the alphabet of a
// split word refuses (spaced, globbing, tilde-led, bracketed, backslashed,
// quoted, empty, multi-line), keys written as literals and as bare reads, keys
// the table has not got with and without a `-` word, and the neighbors the
// route leaves to the full road: `:-`, a quoted key, an indexed array, a
// reference, a produced table that counts its reads and one marked pure, IFS
// moved, `set -u`, `set -x` and `set -f`.
//
// Shapes a vector refuses are run through `command eval`, so a refusal is part
// of the output both runs must agree on and the script carries on.
const plainElementScript = `p() { printf '[%s]' "$@"; echo; }
command eval 'typeset -A m'
m[plain]=abc m[sp]='a b' m[g]='/dev/nul?' m[t]='~/x' m[br]='a[1]' m[bs]='a\b' m[e]= m[q]="it's \"q\""
m[nl]='one
two' m[c]='x]' m[dash-k]=dk m[a.b:c/d+e]=odd
k=sp ek= nk=nosuch
p ${m[plain]} ${m[sp]} ${m[g]} ${m[$k]} ${m[nosuch]} ${m[nosuch]-dflt} ${m[nosuch]-} ${m[dash-k]} ${m[a.b:c/d+e]}
x=${m[plain]}; p "$x"; x=${m[sp]}; p "$x"; x=${m[g]}; p "$x"; x=${m[t]}; p "$x"; x=${m[br]}; p "$x"
x=${m[bs]}; p "$x"; x=${m[e]}; p "$x"; x=${m[q]}; p "$x"; x=${m[nl]}; p "$x"; x=${m[$k]}; p "$x"
x=${m[nosuch]}; p "$x"; x=${m[nosuch]-dflt}; p "$x"; x=${m[nosuch]-}; p "$x"; x=${m[e]-dflt}; p "$x"
x=${m[e]:-dflt}; p "$x"; x=${m[$nk]-d2}; p "$x"; x=pre${m[sp]}post; p "$x"; x=${m["sp"]}; p "$x"
x="${m[sp]}"; p "$x"; x="${m[nosuch]-}"; p "$x"; x="<${m[g]}|${m[$k]}>"; p "$x"; x="${m[nl]}"; p "$x"
[[ ${m[sp]} == "a b" ]] && echo eq1; [[ ${m[g]} == /dev/null ]] || echo noglob; [[ ${m[t]} == '~/x' ]] && echo tilde
[[ ${m[br]} == 'a[1]' ]] && echo bracket; [[ ${m[c]} == 'x]' ]] && echo close; [[ ${m[bs]} == 'a\b' ]] && echo backslash
[[ -z ${m[e]} ]] && echo empty; [[ -z ${m[nosuch]} ]] && echo absent; [[ ${m[nosuch]-z} == z ]] && echo dflt
[[ "${m[sp]}" == "${m[$k]-}" ]] && echo quoted; [[ ${m[nl]} == *two ]] && echo multiline; [[ ${m[q]} == *\"q\" ]] && echo quotes
command eval '[[ ${m[$ek]} == "" ]]'; echo "<$?>"; command eval 'x=${m[$ek]-e}'; p "$x"
command eval 'arr=(a "b c" d)'; x=${arr[1]}; p "$x"; [[ ${arr[1]} == "b c" ]] && echo indexed
i=plain; command eval 'typeset -n ref=m'; x=${ref[$i]}; p "$x"; [[ ${ref[sp]} == "a b" ]] && echo ref
x=${COUNTED[a]}; p "$x"; x=${COUNTED[a]}; p "$x"; [[ ${COUNTED[a]} == 'a 111' ]] && echo counted; x="${COUNTED[a]}"; p "$x"
p ${COUNTED[a]}; [[ -n ${COUNTED[a]} ]]; x=${COUNTED[a]}; p "$x"
x=${PURE[a]}; p "$x"; x=${PURE[zz]-none}; p "$x"; [[ ${PURE[a]} == pure:a ]] && echo pure; x="${PURE[b c]}"; p "$x"
IFS=b; p ${m[plain]}; x=${m[plain]}; p "$x"; unset IFS
set -f; p ${m[g]}; set +f; p ${m[g]}
set -x; x=${m[sp]}; [[ ${m[plain]} == abc ]]; set +x
(set -u; x=${m[nosuch]}; p "$x") 2>/dev/null; echo "<$?>"
(set -u; x=${m[nosuch]-ok}; p "$x") 2>/dev/null; echo "<$?>"
(set -u; [[ ${m[nosuch]} == x ]]; echo inner) 2>/dev/null; echo "<$?>"
f() { local l=${m[$1]} z="${m[$2]-}"; p "$l" "$z"; }; f sp nosuch
`

// TestAPlainElementReadAnswersAsTheFullRoadDoes runs plainElementScript with
// plainElementRead on and off, under vectors that glob an expansion's result
// and vectors that do not, and requires the same output and status (#6423).
func TestAPlainElementReadAnswersAsTheFullRoadDoes(t *testing.T) {
	f, err := syntax.Parse(plainElementScript, syntax.Core())
	if err != nil {
		t.Fatal(err)
	}
	for name, sem := range plainParamVectors() {
		for _, glob := range []Answer{No, Yes} {
			sem := sem
			sem.GlobExpansionResults = glob
			t.Run(name+"/glob "+glob.String(), func(t *testing.T) {
				run := func(on bool) (string, int) {
					was := SetPlainElementShortcutForTest(on)
					defer SetPlainElementShortcutForTest(was)
					var out strings.Builder
					r := plainElementRunner(t, sem, &out)
					st, err := r.Run(context.Background(), f)
					if err != nil {
						t.Fatalf("shortcut %v: %v", on, err)
					}
					return out.String(), st
				}
				full, fullStatus := run(false)
				short, shortStatus := run(true)
				if short != full || shortStatus != fullStatus {
					t.Errorf("with the shortcut:\n%s(status %d)\nwithout it:\n%s(status %d)",
						short, shortStatus, full, fullStatus)
				}
				// The rows the comparison leans on, so a script that stopped
				// early compares nothing.
				for _, row := range []string{
					"[a b]\n", "[/dev/nul?]\n", "[~/x]\n", "[a[1]]\n", "[one\ntwo]\n", "[dflt]\n",
					"eq1\n", "noglob\n", "tilde\n", "bracket\n", "backslash\n", "absent\n", "dflt\n",
					"quoted\n", "multiline\n", "quotes\n", "indexed\n", "ref\n", "pure\n", "[pure:a]\n",
					"[none]\n", "[a b][]\n", "counted\n",
				} {
					if !strings.Contains(full, row) {
						t.Errorf("the script did not reach %q:\n%s", row, full)
					}
				}
			})
		}
	}
}

// plainElementRunner is plainParamRunner with two produced tables: COUNTED,
// whose every read moves a count, and PURE, marked as reading only.
func plainElementRunner(t *testing.T, sem Semantics, out *strings.Builder) *Runner {
	t.Helper()
	r := plainParamRunner(t, sem, out)
	count := 0
	r.SetDynamicAssoc("COUNTED", func(*Runner) AssocArray { return AssocArray{} })
	r.SetDynamicAssocElement("COUNTED", func(_ *Runner, key string) (string, bool) {
		count++
		// A space, so a split word's alphabet declines the value after
		// reading it: a read the route made and then handed on shows as a
		// count the full road never reached.
		return key + " " + strings.Repeat("1", count), true
	})
	r.SetDynamicAssoc("PURE", func(*Runner) AssocArray { return AssocArray{} })
	r.SetDynamicAssocElement("PURE", func(_ *Runner, key string) (string, bool) {
		if key == "zz" {
			return "", false
		}
		return "pure:" + key, true
	})
	r.MarkDynamicAssocElementPure("PURE")
	return r
}

// TestThePlainElementRouteIsReached says which reads plainElementRead answers
// itself, so the comparison above is known to compare the route with the full
// road rather than the full road with itself.
func TestThePlainElementRouteIsReached(t *testing.T) {
	sem := plainParamVectors()["first element"]
	var out strings.Builder
	r := plainElementRunner(t, sem, &out)
	f, err := syntax.Parse("typeset -A m; m[k]='a b' m[p]=abc m[e]=; key=k; arr=(x y)\n", syntax.Core())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		word, want string
		taken      bool
	}{
		{`${m[k]}`, "a b", true},
		{`${m[$key]}`, "a b", true},
		{`${m[p]}`, "abc", true},
		{`${m[e]}`, "", true},
		{`${m[zz]-d}`, "d", true},
		{`${m[zz]-}`, "", true},
		{`${PURE[a]}`, "pure:a", true},
		{`${m[zz]}`, "", false},
		{`${m[k]:-d}`, "", false},
		{`${m["k"]}`, "", false},
		{`${COUNTED[a]}`, "", false},
		{`${PURE[zz]}`, "", false},
		{`${arr[1]}`, "", false},
		{`${m[k]-$key}`, "", false},
	} {
		g, err := syntax.Parse("x="+c.word+"\n", syntax.Core())
		if err != nil {
			t.Fatalf("%s: %v", c.word, err)
		}
		a := g.Stmts[0].Expr.(*syntax.Pipeline).Cmds[0].(*syntax.SimpleCmd).Assigns[0]
		got, taken := PlainElementReadForTest(r, a.Value)
		if taken != c.taken || got != c.want {
			t.Errorf("%s: answered %q, %v; want %q, %v", c.word, got, taken, c.want, c.taken)
		}
	}
}
