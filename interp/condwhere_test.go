// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"testing"

	"github.com/blairham/sh/syntax"
)

// condWhereRunner is a Runner that reads the extended pattern operators, so a
// whole-subject match goes through the plan extendedPatternOptsIn builds.
func condWhereRunner() *Runner {
	d := syntax.Core()
	d.PatternAlternation = true
	sem := PosixSemantics()
	sem.BracketCaretNegates = Yes
	// testrunner:bare — the matcher is the subject. Nothing here opens a
	// file, runs a command or reaches a directory.
	r := &Runner{Semantics: &sem, Dialect: &d}
	r.SetMatchOption(ExtendedPatternOperators, true)
	return r
}

// condWherePatterns are whole-subject questions with operators in them, so
// none of them answers on plainPatternMatch's route and every one reaches the
// matchWhere: alternation, a closure, a bracket, a capture plan, a negation,
// and a pattern that matches nothing.
var condWherePatterns = []struct{ pattern, subject string }{
	{`a*(b|c)`, `axxc`},
	{`a*(b|c)`, `axxd`},
	{`(#b)(a)(b)#`, `abbb`},
	{`[[:alpha:]]##`, `word`},
	{`[[:alpha:]]##`, `w0rd`},
	{`^*.txt`, `notes.md`},
	{`(foo|bar)*`, `barn`},
	{`x(y|z)#`, ``},
}

// TestABorrowedMatchWhereAnswersAsAFreshOne holds the two routes
// matchPatternChecked has for its matchWhere and refusal flag to one answer:
// the Runner's own, lent while no other match holds it, and a fresh pair,
// which is what a match reached while one is lent gets. Each pattern is asked
// twice on the lent route, so a matchWhere the previous question left behind
// is part of what is checked (#6423).
func TestABorrowedMatchWhereAnswersAsAFreshOne(t *testing.T) {
	r := condWhereRunner()
	for _, c := range condWherePatterns {
		r.condWhereBusy = true
		wantM, wantOK := r.matchPatternChecked(c.pattern, c.subject, patternInACondition, true)
		r.condWhereBusy = false
		for round := range 2 {
			m, ok := r.matchPatternChecked(c.pattern, c.subject, patternInACondition, true)
			if m != wantM || ok != wantOK {
				t.Errorf("%q against %q, lent, round %d: (%v, %v); fresh gives (%v, %v)",
					c.pattern, c.subject, round, m, ok, wantM, wantOK)
			}
			if r.condWhereBusy {
				t.Fatalf("%q against %q: the matchWhere is still lent after the match returned", c.pattern, c.subject)
			}
		}
	}
	// And a question asked after every other one still gets the answer it
	// gets on its own, so nothing one match left in the lent matchWhere is
	// read by the next.
	fresh := condWhereRunner()
	for _, c := range condWherePatterns {
		wantM, wantOK := fresh.matchPatternChecked(c.pattern, c.subject, patternInACondition, true)
		fresh = condWhereRunner()
		m, ok := r.matchPatternChecked(c.pattern, c.subject, patternInACondition, true)
		if m != wantM || ok != wantOK {
			t.Errorf("%q against %q after the others: (%v, %v); on a fresh Runner (%v, %v)",
				c.pattern, c.subject, m, ok, wantM, wantOK)
		}
	}
}

// TestAWholeSubjectMatchAllocatesNoMatchWhere counts what one condition's
// pattern costs once its plan is known: the matchWhere and the refusal flag
// are lent by the Runner, so a match that is asked again allocates neither.
// Before they were lent it allocated both on every question.
func TestAWholeSubjectMatchAllocatesNoMatchWhere(t *testing.T) {
	freshProgramCache(t)
	r := condWhereRunner()
	const pattern, subject = `a*(b|c)`, `axxc`
	ask := func() {
		if m, _ := r.matchPatternChecked(pattern, subject, patternInACondition, true); !m {
			t.Fatalf("%q does not match %q", pattern, subject)
		}
	}
	// Asked until the pattern's program is kept, which takes more than one
	// question, so that both counts below are of the same steady state.
	for range 500 {
		ask()
	}
	lent := testing.AllocsPerRun(50, ask)
	r.condWhereBusy = true
	fresh := testing.AllocsPerRun(50, ask)
	r.condWhereBusy = false
	if fresh < lent+2 {
		t.Fatalf("a lent match allocates %v and a fresh one %v; lending should save the matchWhere and the flag", lent, fresh)
	}
}
