// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package syntax

import (
	"errors"
	"testing"
)

// The read that finds where an unquoted `$( )` ends with its line takes a
// `case` for one only by the words in front of it, in the dialect that
// answers [Dialect.CaseInACommandSubstitutionIsReadByItsPosition] — and where
// it does not know an arm's `)` ends a pattern, that `)` closes the
// substitution and what follows is read as the rest of the line (#7106).

func caseByPosition() Dialect {
	d := Core()
	d.CaseInACommandSubstitutionIsReadByItsPosition = true
	return d
}

// readLine parses src as a whole line and returns what it refused.
func readLine(src string, d Dialect) error {
	p := NewParser(src, d)
	p.Parse()
	return p.Err()
}

// refusedAt reports whether err is the line refusing tok.
func refusedAt(err error, tok string) bool {
	var se *Error
	return errors.As(err, &se) && se.Kind == ErrUnexpected && se.Token == tok
}

func TestACaseTheLineReadDoesNotKnowClosesTheSubstitutionAtItsArm(t *testing.T) {
	for _, c := range []struct{ src, tok string }{
		// Straight after a keyword that leaves the reading off.
		{"echo $(if :; then case x in x) echo y;; esac; fi)", ";;"},
		{"echo $(if case x in x) echo y;; esac; then :; fi)", ";;"},
		{"echo $(if false; then :; else case x in x) echo y;; esac; fi)", ";;"},
		{"echo $(if false; then :; elif case x in x) :;; esac; then :; fi)", ";;"},
		{"echo $(for i in 1; do case $i in 1) echo one;; esac; done)", ";;"},
		{"echo $(while :; do case x in x) echo y;; esac; break; done)", ";;"},
		{"echo $(time case x in x) echo y;; esac)", ";;"},
		{"x=$(if :; then case x in x) echo y;; esac; fi); echo $x", ";;"},
		{"echo $(if :; then case x in x|z) echo y;; esac; fi)", ";;"},
		// A function's body after `function NAME` is not one either.
		{"echo $(function f { case x in x) echo y;; esac; }; f)", ";;"},
		// A newline is an operator, so the keyword has to touch the `case`.
		{"echo $(if :\nthen case x in x) echo y;; esac; fi)", ";;"},
		// A brace after `while` or `!` takes the reading away again.
		{"echo $(while { case x in x) echo y;; esac; }; do break; done)", ";;"},
		{"echo $(! { case x in x) echo y;; esac; })", ";;"},
		// The innermost subshell open in the body is what the `)` closes.
		{"echo $( (if :; then case x in x) echo y;; esac; fi) )", ")"},
	} {
		if err := readLine(c.src, caseByPosition()); !refusedAt(err, c.tok) {
			t.Errorf("%q: %v, want `%s' refused", c.src, err, c.tok)
		}
		// The same line in a dialect that does not answer the question.
		if err := readLine(c.src, Core()); err != nil {
			t.Errorf("%q without the rule: %v, want it read", c.src, err)
		}
	}
}

func TestACaseTheLineReadKnowsReadsWhole(t *testing.T) {
	for _, src := range []string{
		"echo $(case x in x) echo y;; esac)",
		// An operator in front of it, of any kind.
		"echo $(if :; then :; case x in x) echo y;; esac; fi)",
		"echo $(if :; then : | case x in x) echo y;; esac; fi)",
		"echo $(if :; then : && case x in x) echo y;; esac; fi)",
		"echo $(if :; then\ncase x in x) echo y;; esac; fi)",
		"echo $( ( case x in x) echo y;; esac ) )",
		"echo $(case a in a) case x in x) echo y;; esac;; esac)",
		// The keywords that keep it on, and a brace after one that leaves it
		// off.
		"echo $(while case x in x) echo y;; esac; do break; done)",
		"echo $(until case x in x) false;; esac; do break; done)",
		"echo $(! case x in x) echo y;; esac)",
		"echo $(if :; then ! case x in x) echo y;; esac; fi)",
		"echo $(if :; then { case x in x) echo y;; esac; }; fi)",
		"echo $(f() { case x in x) echo y;; esac; }; f)",
		"echo $(function f\n{ case x in x) echo y;; esac; }; f)",
		// The arm's own `(` balances the `)`.
		"echo $(if :; then case x in (x) echo y;; esac; fi)",
		// After a `;;` the read knows a pattern is coming.
		"echo $(if :; then case x in (x) echo y;; z) :;; esac; fi)",
		// Quoted, the body is read whole; so is a process substitution's.
		`echo "$(if :; then case x in x) echo y;; esac; fi)"`,
		"cat <(if :; then case x in x) echo y;; esac; fi)",
		"echo `if :; then case x in x) echo y;; esac; fi`",
	} {
		if err := readLine(src, caseByPosition()); err != nil {
			t.Errorf("%q: %v, want it read", src, err)
		}
	}
}

func TestABraceAfterANameInAKnownPatternListClosesTheSubstitution(t *testing.T) {
	for _, src := range []string{
		"echo $(case x in (}) echo y;; esac; echo k)",
		"echo $(case x in (a}) echo y;; esac; echo k)",
		"echo $(case x in (a_1}b) echo y;; esac; echo k)",
		"echo $(case x in (}|a) echo y;; esac; echo k)",
		"echo $(case x in (a | b}) echo y;; esac; echo k)",
		"echo $(case x in x) echo y;; (a}) :;; esac; echo k)",
		"echo $({ case x in (}) echo y;; esac; })",
	} {
		if err := readLine(src, caseByPosition()); !refusedAt(err, ";;") {
			t.Errorf("%q: %v, want `;;' refused", src, err)
		}
		if err := readLine(src, Core()); err != nil {
			t.Errorf("%q without the rule: %v, want it read", src, err)
		}
	}
	for _, src := range []string{
		// Not after a name, quoted, or not in a list opened with `(`.
		"echo $(case x in (.}) echo y;; esac; echo k)",
		"echo $(case x in (*}) echo y;; esac; echo k)",
		"echo $(case x in (a\\}) echo y;; esac; echo k)",
		`echo $(case x in ("}") echo y;; esac; echo k)`,
		"echo $(case x in ('}') echo y;; esac; echo k)",
		"echo $(case x in (${x}) echo y;; esac; echo k)",
		"echo $(case x in a}) echo y;; esac; echo k)",
	} {
		if err := readLine(src, caseByPosition()); err != nil {
			t.Errorf("%q: %v, want it read", src, err)
		}
	}
}

// The state table, word by word, against the prefixes it was fitted to.
func TestTheCaseScanStateFollowsTheWordsInFrontOfIt(t *testing.T) {
	word := func(s string) Token { return Token{Kind: TokWord, Text: s} }
	for _, c := range []struct {
		words []string
		want  bool
	}{
		{nil, true},
		{[]string{"if"}, false},
		{[]string{"if", "if"}, true},
		{[]string{"if", "if", "{"}, false},
		{[]string{"if", "{"}, true},
		{[]string{"if", "{", "{"}, true},
		{[]string{"while"}, true},
		{[]string{"while", "{"}, false},
		{[]string{"while", "{", "{"}, false},
		{[]string{"while", "if", "{"}, false},
		{[]string{"while", "{", "xx", "{"}, false},
		{[]string{"{"}, true},
		{[]string{"xx"}, false},
		{[]string{"xx", "yy"}, true},
		{[]string{"function", "f", "{"}, false},
		{[]string{"function", "f", "{", "{"}, false},
		{[]string{"time", "!"}, true},
		{[]string{"!", "time"}, false},
	} {
		var s caseScanState
		for _, w := range c.words {
			s = s.after(word(w))
		}
		if got := s.recognizesCase(); got != c.want {
			t.Errorf("%q: recognized %v, want %v", c.words, got, c.want)
		}
		// And an operator puts it back where it starts.
		if !s.after(Token{Kind: TokSemi}).recognizesCase() {
			t.Errorf("%q then `;`: not recognized", c.words)
		}
	}
}
