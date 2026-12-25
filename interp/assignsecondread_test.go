// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"strings"
	"testing"

	. "github.com/blairham/sh/interp"
)

// runStoreWhereLanded runs src with one answer to
// Semantics.AssignOperatorStoresWhereTheReadLanded. An EXIT trap prints `i`
// and the first four elements, so the count of evaluations and where the
// store went are read on every row, refused or not.
func runStoreWhereLanded(t *testing.T, landed Answer, src string) string {
	t.Helper()
	const report = `trap 'printf "i=%s" "$i"; for k in 0 1 2 3; do printf " %s" "${x[k]--}"; done; echo' EXIT; `
	out, _ := runGrammar(t, report+src, nil, func(r *Runner) {
		sem := *r.Semantics
		sem.AssignOperatorStoresWhereTheReadLanded = landed
		r.Semantics = &sem
		var d Diagnostics
		if r.Diagnostics != nil {
			d = *r.Diagnostics
		}
		d.BadSubstitutionNames = NamesTheWholeWord
		d.BadSubstitutionAtRun = "%s: bad substitution"
		r.Diagnostics = &d
	})
	return out
}

// fromTheWord drops whatever a diagnostic is prefixed with ahead of the word
// it names, so a row compares the refusal rather than who made it.
func fromTheWord(out string) string {
	lines := strings.SplitAfter(out, "\n")
	for i, l := range lines {
		if j := strings.Index(l, "${"); j > 0 && strings.HasSuffix(l, "bad substitution\n") {
			lines[i] = l[j:]
		}
	}
	return strings.Join(lines, "")
}

// The `=` operators store where the operator's test read, and evaluate the
// subscript a second time only where that read named the bare element — a
// second answer naming any other element is a bad substitution, whatever the
// element holds. No evaluates the subscript again for the store. The rows
// hold the spelling fixed and move where the first evaluation lands, and
// count `i` on each (#7652).
func TestTheAssignOperatorStoresWhereTheReadLanded(t *testing.T) {
	t.Parallel()
	const refused = "${x[i++]:=v}: bad substitution\n"
	for _, tc := range []struct{ name, src, yes, no string }{
		{
			"the first landing elsewhere is stored there", `i=1; echo ${x[i++]:=v}`,
			"v\ni=2 - v - -\n", "v\ni=3 - - v -\n",
		},
		{
			"over an array that has the bare element", `x=(a); i=1; echo ${x[i++]:=v}`,
			"v\ni=2 a v - -\n", "v\ni=3 a - v -\n",
		},
		{
			"the first landing on the bare element", `i=0; echo ${x[i++]:=v}`,
			refused + "i=2 - - - -\n", "v\ni=2 - v - -\n",
		},
		{
			"the colon-less form", `i=0; echo ${x[i++]=v}`,
			"${x[i++]=v}: bad substitution\ni=2 - - - -\n", "v\ni=2 - v - -\n",
		},
		{
			"over elements that are all set", `x=(a b c); i=0; echo ${x[i++]:=v}`,
			refused + "i=2 a b c -\n", "a\ni=1 a b c -\n",
		},
		{
			"a second read landing on the bare element again", `i=0; echo ${x[i]:=v}`,
			"v\ni=0 v - - -\n", "v\ni=0 v - - -\n",
		},
		{
			"the word is read before the store", `i=1; echo ${x[i++]:=$i}`,
			"2\ni=2 - 2 - -\n", "2\ni=3 - - 2 -\n",
		},
		{
			"and `-` is the operator control", `i=1; echo ${x[i++]:-d}`,
			"d\ni=2 - - - -\n", "d\ni=2 - - - -\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, ans := range []struct {
				a    Answer
				want string
			}{{Yes, tc.yes}, {No, tc.no}} {
				out := runStoreWhereLanded(t, ans.a, tc.src)
				if got := fromTheWord(out); got != ans.want {
					t.Errorf("answer %v: got %q, want %q", ans.a, got, ans.want)
				}
			}
		})
	}
}

// The colon form of an aimed `?` calls an element the colon-less form would
// call set null rather than unset: only the bare element of a name with no
// value is `parameter not set` (#7652).
func TestTheAimedColonErrorOperatorCallsAMissedElementNull(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, src, yes, no string }{
		{"a missing element of an unset name", `: ${x[3]:?}`, "x: parameter null\ni=\n", "x: parameter not set\ni=\n"},
		{"of an array", `x=(a); : ${x[3]:?}`, "x: parameter null\ni=\n", "x: parameter not set\ni=\n"},
		{"by arithmetic", `i=3; : ${x[i]:?}`, "x: parameter null\ni=3\n", "x: parameter not set\ni=3\n"},
		{"reached once", `i=1; : ${x[i++]:?}`, "x: parameter null\ni=2\n", "x: parameter not set\ni=2\n"},
		{"the bare element, the control", `: ${x[0]:?}`, "x: parameter not set\ni=\n", "x: parameter not set\ni=\n"},
		{"an empty element, the control", `x=(""); : ${x[0]:?}`, "x: parameter null\ni=\n", "x: parameter null\ni=\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, ans := range []struct {
				a    Answer
				want string
			}{{Yes, tc.yes}, {No, tc.no}} {
				out, _ := runGrammar(t, `trap 'echo "i=$i"' EXIT; `+tc.src, nil, func(r *Runner) {
					sem := *r.Semantics
					elementAxes(&sem)
					sem.ErrorOperatorSeesOnlyTheBareElement = ans.a
					sem.ErrorOperatorReadsABareSubscriptAgain = No
					r.Semantics = &sem
					r.Diagnostics = &Diagnostics{
						UnboundVariable:         "%s: parameter not set",
						ParamErrorMessage:       "%[1]s: %[2]s",
						ParamErrorNamesTheArray: true,
						ParamNull:               "parameter null",
					}
				})
				if got := stripShellName(out); got != ans.want {
					t.Errorf("answer %v: got %q, want %q", ans.a, got, ans.want)
				}
			}
		})
	}
}
