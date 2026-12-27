// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package syntax

import (
	"errors"
	"testing"
)

// A process substitution's body goes with the read that holds it in the
// dialect that answers [Dialect.ProcessSubstitutionBodyReadWithItsLine], even
// though a `$( )` body waits for the run there (#7106).

// procSubstWithItsLine is the grammar these rows need, named by the rules.
func procSubstWithItsLine() Dialect {
	d := closeBraceInBody()
	d.ProcessSubstitutionBodyReadWithItsLine = true
	return d
}

// At the line, the process substitution is gathered for the shell to read
// before the line runs, and a `$( )` beside it is not.
func TestAProcessSubstitutionIsGatheredWithItsLine(t *testing.T) {
	kinds := func(src string, d Dialect) []SpanKind {
		t.Helper()
		p := NewParser(src, d)
		f := p.Parse()
		if err := p.Err(); err != nil {
			t.Fatalf("%q: %v", src, err)
		}
		out := make([]SpanKind, 0, len(f.Substitutions))
		for _, s := range f.Substitutions {
			out = append(out, s.Kind)
		}
		return out
	}
	for _, c := range []struct {
		src  string
		want []SpanKind
	}{
		{"echo <(fi)", []SpanKind{ProcSubstIn}},
		{"echo hi > >(fi)", []SpanKind{ProcSubstOut}},
		{"false && cat <(fi)", []SpanKind{ProcSubstIn}},
		{"echo $(fi)", nil},
		{"echo $(fi) <(fi)", []SpanKind{ProcSubstIn}},
	} {
		got := kinds(c.src, procSubstWithItsLine())
		if len(got) != len(c.want) || (len(got) > 0 && got[0] != c.want[0]) {
			t.Errorf("%q: gathered %v, want %v", c.src, got, c.want)
		}
		// A dialect that reads every body when it runs gathers nothing.
		if got := kinds(c.src, closeBraceInBody()); len(got) != 0 {
			t.Errorf("%q without the rule: gathered %v, want nothing", c.src, got)
		}
	}
}

// A `$( )` body read as it runs reads a process substitution in it as part of
// itself: what the process substitution refuses is that read's refusal, and
// the brace rule of that read — with the groups it has open — reaches inside.
func TestAProcessSubstitutionInABodyReadAsItRunsIsPartOfThatRead(t *testing.T) {
	for _, c := range []struct{ src, token string }{
		{"echo <(echo })", "}"},
		{"echo <(echo }x)", "}"},
		{"cat <(echo a })", "}"},
		{"echo <(echo {; echo })", "}"},
		{"echo hi > >(echo })", "}"},
		{"cat <(cat <(echo }))", "}"},
		{"echo <(echo }); echo after", "}"},
		{"cat <(fi)", "fi"},
	} {
		err := readBodyAsItRuns(c.src, procSubstWithItsLine(), true)
		var se *Error
		if !errors.As(err, &se) || se.Kind != ErrUnexpected || se.Token != c.token {
			t.Errorf("%q: %v, want `%s' refused", c.src, err, c.token)
		}
		// The read with the line, which never asks: the process
		// substitution's refusal reaches the line through the gathering.
		if err := readBodyAsItRuns(c.src, procSubstWithItsLine(), false); err != nil {
			t.Errorf("%q read with its line: %v, want it read", c.src, err)
		}
		// And a dialect that reads the process substitution on its own.
		if err := readBodyAsItRuns(c.src, closeBraceInBody(), true); err != nil {
			t.Errorf("%q without the rule: %v, want it read", c.src, err)
		}
	}
	for _, src := range []string{
		// Not at the start of a word, or quoted.
		"echo <(echo x})",
		`cat <(echo "}")`,
		// A group open in the process substitution, or around it in the body.
		"echo <({ echo }; })",
		"{ cat <(echo }); }",
		"{ cat <(echo }); }; echo z",
		// A `$( )` inside is a read of its own, refused when it runs.
		"cat <(echo $(echo }))",
	} {
		if err := readBodyAsItRuns(src, procSubstWithItsLine(), true); err != nil {
			t.Errorf("%q: %v, want it read", src, err)
		}
	}
}
