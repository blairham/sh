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

// plainQuotedPatternScript compares subjects with pattern operands that are
// all double-quoted plain text and reads, with `==`, `=` and `!=`: values
// holding every character a pattern reads — a star, a question mark, a
// bracket with a range and a negation, a bar, a parenthesis, a hash, a tilde,
// a quote, a backslash — beside the subject they would match as a pattern,
// an empty value, a long one, a multibyte one, a table element and text
// joined to reads; then the operands the comparison declines — an unset name,
// a byte that is not a whole character, an unquoted read, a single-quoted
// word and an escape.
const plainQuotedPatternScript = `t() { [[ "$1" == "$2" ]] && echo -n 1 || echo -n 0; [[ "$1" = "$2" ]] && echo -n 1 || echo -n 0; [[ "$1" != "$2" ]] && echo 1 || echo 0; }
for pair in 'abc|a*' 'abc|abc' 'abc|a?c' 'abc|[a-c]bc' 'abc|[!x]bc' 'a|a|b' 'ab|(a|b)' 'x#|x#' '~|~' "a'b|a'b" 'a\b|a\b' 'a\b|ab' '|' 'ABC|abc' 'é|é' 'é|?' '-|-' 'a-c|[a-c]'; do
  t "${pair%%|*}" "${pair#*|}"
done
long=$(printf '%0500d' 0); t "$long" "$long"; t "${long}x" "$long"
typeset -A m; m[k]='a*'; s='a*'; [[ $s == "${m[k]}" ]] && echo el-yes || echo el-no
[[ aXb == "a${s%\*}"X"b" ]] && echo join-yes || echo join-no
v=abc; [[ abc == "a${v#a}" ]] && echo read-yes || echo read-no
[[ abc == "$nosuch" ]] && echo unset-yes || echo unset-no
x=$'\xc3'; [[ $'\xc3' == "$x" ]] && echo part-yes || echo part-no; [[ $'\xc3\xa9' == "$x"* ]] && echo partstar-yes || echo partstar-no
p='a*'; [[ abc == $p ]] && echo bare-yes || echo bare-no; [[ abc == 'a*' ]] && echo single-yes || echo single-no
[[ abc == a\* ]] && echo esc-yes || echo esc-no
(set -u; [[ abc == "$nosuch" ]]; echo "<$?>")
echo pattern-end
`

// plainQuotedPatternRun runs plainQuotedPatternScript under sem with the
// literal comparison held on or off, case folded or not, and returns what it
// printed, its status and how many operands were compared as literals.
func plainQuotedPatternRun(t *testing.T, sem Semantics, fold, on bool) (string, int, int) {
	t.Helper()
	d := syntax.Core()
	d.PatternAlternation = true
	f, err := syntax.Parse(plainQuotedPatternScript, d)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	was := SetPlainQuotedPatternShortcutForTest(on)
	defer SetPlainQuotedPatternShortcutForTest(was)
	var out strings.Builder
	r := plainParamRunner(t, sem, &out)
	r.Dialect = &d
	r.SetMatchOption(MatchFoldsCase, fold)
	st, rerr := r.Run(context.Background(), f)
	if rerr != nil {
		return out.String() + "unsupported: " + rerr.Error(), -1, PlainQuotedPatternsForTest(r)
	}
	return out.String(), st, PlainQuotedPatternsForTest(r)
}

// TestAQuotedPatternOperandIsComparedAsTheMatcherDoes runs
// plainQuotedPatternScript with the comparison of an all-quoted pattern
// operand as a literal on and off, under two vectors with and without case
// folded, and requires byte-identical output and status (#6423). It also
// requires the comparison to be taken with it on unless case is folded, never
// with it off, and the script to have reached the rows the comparison leans
// on.
//
// The switch is a package variable and these rows hold it, so they run one
// after another rather than side by side.
func TestAQuotedPatternOperandIsComparedAsTheMatcherDoes(t *testing.T) {
	base := testSemantics()
	base.DeclareOptions = "aAilnprux"
	ranged := base
	ranged.QuotedDashInABracketIsARange = Yes
	// A backslash escapes only the pattern characters, so the escapes the
	// full road writes before every other character are read as text.
	ranged.PatternEscapeReaches = `-=!*?[]()|^~#<>`
	for name, sem := range map[string]Semantics{"base": base, "ranged": ranged} {
		for _, fold := range []bool{false, true} {
			label := name
			if fold {
				label += ", folded"
			}
			t.Run(label, func(t *testing.T) {
				full, fullStatus, fullReads := plainQuotedPatternRun(t, sem, fold, false)
				short, shortStatus, reads := plainQuotedPatternRun(t, sem, fold, true)
				if short != full || shortStatus != fullStatus {
					t.Errorf("with the literal comparison:\n%s(status %d)\nwithout it:\n%s(status %d)",
						short, shortStatus, full, fullStatus)
				}
				if fullReads != 0 {
					t.Errorf("the literal comparison was taken %d times with it off; want none", fullReads)
				}
				// Measured: 58 of the script's operands are the literal
				// comparison's.
				want := 58
				if fold {
					want = 0
				}
				if reads < want || (fold && reads != 0) {
					t.Errorf("the literal comparison was taken %d times; want at least %d\n%s", reads, want, full)
				}
				for _, row := range []string{"001\n110\n", "el-yes\n", "read-yes\n", "pattern-end\n"} {
					if !strings.Contains(full, row) {
						t.Errorf("the script did not reach %q:\n%s", row, full)
					}
				}
			})
		}
	}
}
