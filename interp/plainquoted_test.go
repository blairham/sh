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

// plainQuotedScript puts double-quoted words in the three places
// plainQuotedValue answers — an assignment's value, an array literal's element
// and a condition's operand — in front of every state the route must answer
// exactly as the full road does or leave to it: values that would split, glob,
// tilde-expand or hold brackets, a backslash, an empty and an unset name,
// arrays, references, produced parameters with a side effect on every read,
// attributes folded on read, positional parameters past the end, quoted text
// holding a backslash or a dollar, mixed quoting, and an unset name under
// `set -u`.
//
// Shapes a vector refuses are run through `command eval`, so a refusal is
// part of the output both runs must agree on and the script carries on.
const plainQuotedScript = `p() { printf '[%s]' "$@"; echo; }
v=abc w='a b' g='/dev/nul?' t='~/x' br='a[1]' bs='a\b' e= c='x]'
x="$v"; p "$x"; x="$w"; p "$x"; x="$g"; p "$x"; x="$t"; p "$x"; x="$bs"; p "$x"
x="$v $w|$g"; p "$x"; x="lit"; p "$x"; x="$e"; p "$x"; x="$nosuch"; p "$x"
x="a=b:~/q"; p "$x"; x=pre"$v"; p "$x"; x="$v"post; p "$x"; x=$v"$w"; p "$x"
x="a\$v"; p "$x"; x="\\$v"; p "$x"; x="${v}"; p "$x"; x="${v:-d}"; p "$x"
a=( "$v" "$w" "$g" "$e" "$nosuch" "x $v y" "$t" ); p "${a[@]}"; p ${#a[@]}
a=( "$bs" "$br" lit"$v" "a\$v" ); p "${a[@]}"
command eval 'typeset -A m; m=( k "$w" "$v" "$g" )'; p "${m[k]}" "${m[abc]}"
command eval 'typeset -A n; n=( [k]="$w" )'; p "${n[k]}"
[[ "$v" == abc ]] && echo eq1; [[ "$w" == "a b" ]] && echo eq2; [[ "$g" == /dev/null ]] || echo noglob
[[ "$e" == "" ]] && echo empty; [[ -n "$w" ]] && echo nonempty; [[ -z "$nosuch" ]] && echo unset
[[ "$v $w" == "abc a b" ]] && echo two; [[ "$br" == "a[1]" ]] && echo bracket; [[ "$c" == "x]" ]] && echo close
[[ "$bs" == 'a\b' ]] && echo backslash; [[ "$t" == '~/x' ]] && echo tilde
command eval 'arr=(1 2 3)'; x="$arr"; p "$x"; a=( "$arr" ); p "${a[@]}"; [[ "$arr" == 1* ]] && echo arr
i=4; command eval 'typeset -n ref=i'; x="$ref"; p "$x"; a=( "$ref" ); p "${a[@]}"; [[ "$ref" == 4 ]] && echo ref
x="$COUNT"; p "$x"; a=( "$COUNT" "$COUNT" ); p "${a[@]}"; [[ "$COUNT" == 1111 ]] && echo count
x="$SPACED"; p "$x"; x="$LIST"; p "$x"; a=( "$LIST" ); p "${a[@]}"
command eval 'typeset -u up=abc'; x="$up"; p "$x"; a=( "$up" ); p "${a[@]}"; [[ "$up" == ABC ]] && echo up
command eval 'typeset -i n2=3+4'; x="$n2"; p "$x"
f() { local l="$1" k="$2 $3" z="$9"; p "$l" "$k" "$z"; a=( "$1" "$9" ); p "${a[@]}"; [[ "$2" == 'q r' ]] && echo pos; }; f pos1 'q r' ''
set -- one 'two three'; x="$1"; p "$x"; x="$2-$1"; p "$x"; x="$7"; p "$x"
IFS=b; x="$v"; p "$x"; a=( "$v" ); p "${a[@]}"; unset IFS
set -f; a=( "$g" ); p "${a[@]}"; set +f
set -x; x="$v"; a=( "$v" ); [[ "$v" == abc ]]; set +x
(set -u; x="$nosuch"; p "$x") 2>/dev/null; echo "<$?>"
(set -u; a=( "$nosuch" ); p "${a[@]}") 2>/dev/null; echo "<$?>"
(set -u; [[ "$nosuch" == x ]]; echo inner) 2>/dev/null; echo "<$?>"
`

// TestAPlainQuotedWordAnswersAsTheFullRoadDoes runs plainQuotedScript with
// plainQuotedValue on and off, and requires the same output and status (#6423).
func TestAPlainQuotedWordAnswersAsTheFullRoadDoes(t *testing.T) {
	f, err := syntax.Parse(plainQuotedScript, syntax.Core())
	if err != nil {
		t.Fatal(err)
	}
	for name, sem := range plainParamVectors() {
		t.Run(name, func(t *testing.T) {
			run := func(on bool) (string, int) {
				was := SetPlainQuotedShortcutForTest(on)
				defer SetPlainQuotedShortcutForTest(was)
				var out strings.Builder
				r := plainParamRunner(t, sem, &out)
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
				"[a b]\n", "[/dev/nul?]\n", "[~/x]\n", "[abc a b|/dev/nul?]\n",
				"[abc][a b][/dev/nul?][][][x abc y][~/x]\n", "[7]\n",
				"eq1\n", "eq2\n", "noglob\n", "two\n", "bracket\n", "close\n", "backslash\n",
				"tilde\n", "[pos1][q r ][]\n", "pos\n", "[two three-one]\n",
				"+ x=abc\n", "<2>\n",
			} {
				if !strings.Contains(full, row) {
					t.Errorf("the script did not reach %q:\n%s", row, full)
				}
			}
		})
	}
}

// TestThePlainQuotedRouteIsReached says which words plainQuotedValue answers
// itself, so the comparison above is known to compare the route with the full
// road rather than the full road with itself.
func TestThePlainQuotedRouteIsReached(t *testing.T) {
	sem := plainParamVectors()["first element"]
	var out strings.Builder
	r := plainParamRunner(t, sem, &out)
	f, err := syntax.Parse("v=abc; w='a b'; g='/dev/nul?'; arr=(a b); set -- one\n", syntax.Core())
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
		{`"$v"`, "abc", true},
		{`"${v}"`, "abc", true},
		{`"$w"`, "a b", true},
		{`"$g"`, "/dev/nul?", true},
		{`"$v $w|"`, "abc a b|", true},
		{`"lit"`, "lit", true},
		{`"$1"`, "one", true},
		{`"$2"`, "", false},
		{`"$nosuch"`, "", false},
		{`"$arr"`, "", false},
		{`"$COUNT"`, "", false},
		{`"${v:-d}"`, "", false},
		{`"${#v}"`, "", false},
		{`"a\$v"`, "", false},
		{`x"$v"`, "", false},
		{`$v`, "", false},
	} {
		g, err := syntax.Parse("x="+c.word+"\n", syntax.Core())
		if err != nil {
			t.Fatalf("%s: %v", c.word, err)
		}
		a := g.Stmts[0].Expr.(*syntax.Pipeline).Cmds[0].(*syntax.SimpleCmd).Assigns[0]
		got, taken := PlainQuotedValueForTest(r, a.Value)
		if taken != c.taken || got != c.want {
			t.Errorf("%s: answered %q, %v; want %q, %v", c.word, got, taken, c.want, c.taken)
		}
		// And a value the route answers is a plain store too, rather than one
		// the full road's thirty questions are asked about first.
		if c.taken && !StoresAPlainScalarForTest(r, a) {
			t.Errorf("%s: the route answers it, and the plain store does not take it", c.word)
		}
	}
}

// plainUnsplitScript puts unquoted bare reads in a condition's operand, the one
// place plainUnsplitParamValue answers, over the values plainParamValue's
// alphabet refuses: empty, spaced, quoted, globbing, tilde-led, bracketed and
// backslashed, read as strings and as arithmetic, with IFS moved, under `set
// -u`, `set -x` and `set -f`, and through the names the route leaves alone.
const plainUnsplitScript = `v=abc w='a b' q="it's \"q\"" g='/dev/nul?' t='~/x' br='a[1]' bs='a\b' e= c='x]' n=' 7 '
[[ $v == abc ]] && echo eq1; [[ $w == "a b" ]] && echo eq2; [[ $q == "it's \"q\"" ]] && echo quotes
[[ $g == /dev/null ]] || echo noglob; [[ $g == '/dev/nul?' ]] && echo literal; [[ $t == '~/x' ]] && echo tilde
[[ -n $e ]] || echo empty; [[ -z $e ]] && echo zero; [[ $e == "" ]] && echo blank; [[ -n $nosuch ]] || echo unset
[[ $br == 'a[1]' ]] && echo bracket; [[ $c == 'x]' ]] && echo close; [[ $bs == 'a\b' ]] && echo backslash
[[ $w < b ]] && echo less; [[ $w != "a b" ]] || echo ne; [[ -e $g ]] || echo nofile
[[ $n -eq 7 ]] && echo arith; a=(5 6); [[ $br -eq 6 ]] && echo subscript
command eval '[[ $w -eq 1 ]]'; echo "<$?>"
[[ $1 == "" ]] && echo nopos; set -- 'p q' ''; [[ $1 == 'p q' ]] && echo pos; [[ -z $2 ]] && echo pos2
command eval 'arr=(1 2 3)'; [[ $arr == 1* ]] && echo arr; [[ $COUNT == 1 ]] && echo count; [[ $SPACED == 's 2' ]] && echo spaced
i='x y'; command eval 'typeset -n ref=i'; [[ $ref == 'x y' ]] && echo ref
command eval 'typeset -u up="a b"'; [[ $up == 'A B' ]] && echo up
IFS=b; [[ $v == abc ]] && echo ifs; [[ $w == 'a b' ]] && echo ifs2; unset IFS
set -f; [[ $g == '/dev/nul?' ]] && echo noglobopt; set +f
set -x; [[ $w == 'a b' ]]; set +x
(set -u; [[ $nosuch == x ]]; echo inner) 2>/dev/null; echo "<$?>"
w0=$(printf 'a\0b') m0=$(printf 'a\357\267\250]b'); [[ $w0 == $w0 ]] && echo nulsame; [[ $m0 == $m0 ]] && echo marksame
`

// TestAnUnquotedReadInAConditionAnswersAsTheFullRoadDoes runs plainUnsplitScript
// with the route on and off, under vectors that glob an expansion's result and
// vectors that do not, and requires the same output and status (#6423).
func TestAnUnquotedReadInAConditionAnswersAsTheFullRoadDoes(t *testing.T) {
	f, err := syntax.Parse(plainUnsplitScript, syntax.Core())
	if err != nil {
		t.Fatal(err)
	}
	for name, sem := range plainParamVectors() {
		for _, glob := range []Answer{No, Yes} {
			sem := sem
			sem.GlobExpansionResults = glob
			t.Run(name+"/glob "+glob.String(), func(t *testing.T) {
				run := func(on bool) (string, int) {
					was := SetPlainQuotedShortcutForTest(on)
					defer SetPlainQuotedShortcutForTest(was)
					var out strings.Builder
					r := plainParamRunner(t, sem, &out)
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
				for _, row := range []string{
					"eq1\n", "eq2\n", "quotes\n", "literal\n", "empty\n", "zero\n", "blank\n",
					"bracket\n", "close\n", "backslash\n", "less\n", "arith\n", "subscript\n",
					"pos\n", "pos2\n", "ref\n", "up\n", "ifs\n", "ifs2\n", "<2>\n", "nulsame\n", "marksame\n",
				} {
					if !strings.Contains(full, row) {
						t.Errorf("the script did not reach %q:\n%s", row, full)
					}
				}
			})
		}
	}
}

// TestTheUnquotedConditionRouteIsReached says which words
// plainUnsplitParamValue answers itself, and that it answers none where the
// dialect globs an expansion's result.
func TestTheUnquotedConditionRouteIsReached(t *testing.T) {
	for _, glob := range []Answer{No, Yes} {
		sem := plainParamVectors()["first element"]
		sem.GlobExpansionResults = glob
		var out strings.Builder
		r := plainParamRunner(t, sem, &out)
		f, err := syntax.Parse("v=abc; w='a b'; e=; g='/dev/nul?'; arr=(a b); set -- 'o p'\n", syntax.Core())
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
			{`$v`, "abc", true},
			{`${w}`, "a b", true},
			{`$e`, "", true},
			{`$g`, "/dev/nul?", true},
			{`$1`, "o p", true},
			{`$2`, "", false},
			{`$nosuch`, "", false},
			{`$arr`, "", false},
			{`$COUNT`, "", false},
			{`${v:-d}`, "", false},
			{`"$w"`, "", false},
			{`x$v`, "", false},
		} {
			g, err := syntax.Parse("x="+c.word+"\n", syntax.Core())
			if err != nil {
				t.Fatalf("%s: %v", c.word, err)
			}
			a := g.Stmts[0].Expr.(*syntax.Pipeline).Cmds[0].(*syntax.SimpleCmd).Assigns[0]
			want, wantTaken := c.want, c.taken
			if glob == Yes {
				want, wantTaken = "", false
			}
			got, taken := PlainUnsplitParamValueForTest(r, a.Value)
			if taken != wantTaken || got != want {
				t.Errorf("glob %v, %s: answered %q, %v; want %q, %v", glob, c.word, got, taken, want, wantTaken)
			}
		}
	}
}
