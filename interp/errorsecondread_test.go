// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"strings"
	"testing"

	. "github.com/blairham/sh/interp"
)

// runSecondRead runs src with one answer to
// Semantics.ErrorOperatorReadsABareSubscriptAgain, beside the aimed `?`
// operator and the subject that names the array, which is the column it
// sits behind. An EXIT trap prints `i`, so the count of evaluations is
// read on every row, refused or not.
func runSecondRead(t *testing.T, again Answer, src string) string {
	t.Helper()
	out, _ := runGrammar(t, `trap 'echo "i=$i"' EXIT; `+src, nil, func(r *Runner) {
		sem := *r.Semantics
		elementAxes(&sem)
		sem.ErrorOperatorSeesOnlyTheBareElement = Yes
		sem.ErrorOperatorReadsABareSubscriptAgain = again
		r.Semantics = &sem
		r.Diagnostics = &Diagnostics{
			UnboundVariable:         "%s: parameter not set",
			ParamErrorMessage:       "%[1]s: %[2]s",
			ParamErrorNamesTheArray: true,
			ParamNull:               "parameter null",
		}
	})
	return out
}

// A subscript whose first evaluation names the bare element is evaluated
// again, and a second answer naming any other element refuses with the
// brackets as written and the unset word, whatever either element holds.
// The rows hold the spelling fixed and move where the first evaluation
// lands, and hold the refusal fixed across a post- and a pre-increment
// (#7197).
func TestTheErrorOperatorReadsABareSubscriptAgain(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, src, yes, no string }{
		{
			"the first landing on the bare element", `i=0; : ${x[i++]:?}`,
			"x[i++]: parameter not set\ni=2\n", "x: parameter not set\ni=1\n",
		},
		{
			"the colon-less form, with a word", `i=0; : ${x[i++]?boom}`,
			"x[i++]: boom\ni=2\n", "x: boom\ni=1\n",
		},
		{
			"a pre-increment landing there too", `i=-1; : ${x[++i]:?}`,
			"x[++i]: parameter not set\ni=1\n", "x: parameter not set\ni=0\n",
		},
		{
			"over elements that are all set", `x=(a b c); i=0; echo ${x[i++]:?}`,
			"x[i++]: parameter not set\ni=2\n", "a\ni=1\n",
		},
		{
			"the first landing elsewhere reads once", `x=(a b c); i=1; echo ${x[i++]?}`,
			"b\ni=2\n", "b\ni=2\n",
		},
		{
			"a second read landing on the bare element again", `i=0; : ${x[i]:?}`,
			"x: parameter not set\ni=0\n", "x: parameter not set\ni=0\n",
		},
		{
			"a substitution in the brackets runs once", `i=0; : ${x[$((i++))]:?}`,
			"x: parameter not set\ni=1\n", "x: parameter not set\ni=1\n",
		},
		{
			"and `-` is the operator control", `x=(a b c); i=0; echo ${x[i++]:-d}`,
			"a\ni=1\n", "a\ni=1\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, ans := range []struct {
				a    Answer
				want string
			}{{Yes, tc.yes}, {No, tc.no}} {
				out := runSecondRead(t, ans.a, tc.src)
				if got := stripShellName(out); got != ans.want {
					t.Errorf("answer %v: got %q, want %q", ans.a, got, ans.want)
				}
			}
		})
	}
}

// stripShellName drops whatever a diagnostic is prefixed with, so a row
// compares what the refusal says rather than who said it.
func stripShellName(out string) string {
	lines := strings.SplitAfter(out, "\n")
	for i, l := range lines {
		if j := strings.Index(l, "x"); j > 0 && strings.Contains(l[:j], ":") {
			lines[i] = l[j:]
		}
	}
	return strings.Join(lines, "")
}
