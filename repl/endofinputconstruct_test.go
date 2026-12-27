// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package repl

import (
	"fmt"
	"strings"
	"testing"

	"github.com/blairham/sh/syntax"
)

// constructAtEndSession runs a session on a pipe holding text, and answers what it
// wrote to its output and to its diagnostics.
func constructAtEndSession(t *testing.T, text string, ends bool, lineOnly ...bool) (ran, said string) {
	t.Helper()
	var out, errs strings.Builder
	r := newTestRunner(map[string]string{"PS1": "$ ", "PS2": "> "})
	r.Stdout = &out
	s := Shell{
		Runner:                               r,
		In:                                   strings.NewReader(text),
		Out:                                  &out,
		Err:                                  &errs,
		Leaving:                              "exit",
		EndOfInputInAConstructEndsTheSession: ends,
		EndOfInputEndsAContinuedHeredocLine:  len(lineOnly) > 0 && lineOnly[0],
	}
	if _, err := s.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	return out.String(), errs.String()
}

// Every shell in the panel but bash, when the end of input meets a construct
// still being typed, runs or refuses it and goes round for one more prompt;
// on a pipe that prompt meets the end again, and that is what ends the
// session. Measured 2026-10-06 under `-i` on a pipe with `PS1='P> '`: zsh
// 5.9.2, dash, ksh93u+ and busybox ash all write `P> ` once more after the
// output in each row below (#6263). See
// interp.Semantics.EndOfInputInAConstructEndsTheSession.
func TestTheEndOfInputInAConstructGoesRoundOnceMore(t *testing.T) {
	for _, c := range []struct{ name, text, ran, said string }{
		{"a here-document", "cat <<EOF\nhi\n", "hi\n", "$ > > $ exit\n"},
		{"a line continued", "echo one \\\n", "one\n", "$ > $ exit\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ran, said := constructAtEndSession(t, c.text, false)
			if ran != c.ran || said != c.said {
				t.Errorf("output %q and diagnostics %q, want %q and %q", ran, said, c.ran, c.said)
			}
		})
	}
	t.Run("a construct refused", func(t *testing.T) {
		_, said := constructAtEndSession(t, "if true; then\n", false)
		if !strings.HasPrefix(said, "$ > ") || !strings.HasSuffix(said, "\n$ exit\n") {
			t.Errorf("diagnostics %q, want the refusal and then one more prompt", said)
		}
	})
}

// bash ends the session instead — without its word when the construct ran,
// with it when it was refused — and goes round only after a here-document the
// input ran out inside. Measured 2026-10-06 on bash 5.3.20 under `--norc -i`
// on a pipe and through a pseudo-terminal alike (#6263).
func TestTheEndOfInputInAConstructEndsABashSession(t *testing.T) {
	for _, c := range []struct{ name, text, ran, said string }{
		{"a here-document goes round", "cat <<EOF\nhi\n", "hi\n", "$ > > $ exit\n"},
		{"a line continued leaves without the word", "echo one \\\n", "one\n", "$ > "},
		{"a here-document beside a line continued goes round", "cat <<EOF; echo x \\\n", "x\n", "$ > $ exit\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ran, said := constructAtEndSession(t, c.text, true)
			if ran != c.ran || said != c.said {
				t.Errorf("output %q and diagnostics %q, want %q and %q", ran, said, c.ran, c.said)
			}
		})
	}
	t.Run("a construct refused leaves with the word", func(t *testing.T) {
		_, said := constructAtEndSession(t, "if true; then\n", true)
		if !strings.HasPrefix(said, "$ > ") || !strings.HasSuffix(said, "\nexit\n") || strings.Contains(said, "\n$ ") {
			t.Errorf("diagnostics %q, want the refusal and then the word, with no prompt between", said)
		}
	})
}

// The same three bash rows with the line editor reading the pipe, which is the
// other loop Run has: bash measured through a pseudo-terminal answers as it
// does on a pipe (#6263), and the word it leaves with is decided in the same
// place on both routes.
func TestTheEndOfInputInAConstructEndsABashSessionUnderTheEditor(t *testing.T) {
	for _, c := range []struct {
		name, text string
		word       bool
	}{
		{"a here-document goes round", "cat <<EOF\nhi\n", true},
		{"a line continued leaves without the word", "echo one \\\n", false},
		{"a construct refused leaves with the word", "if true; then\n", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out, errs strings.Builder
			in := strings.NewReader(c.text)
			r := newTestRunner(map[string]string{"PS1": "$ ", "PS2": "> "})
			r.Stdout = &out
			r.Stdin = in
			s := Shell{
				Runner: r, In: in, Out: &out, Err: &errs,
				Leaving:                              "exit",
				EditorWithoutATerminal:               true,
				EndOfInputInAConstructEndsTheSession: true,
			}
			if _, err := s.Run(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(errs.String(), "exit"); got != c.word {
				t.Errorf("diagnostics %q: the word written is %v, want %v", errs.String(), got, c.word)
			}
		})
	}
}

// In bash the end of input on a here-document body line a backslash-newline
// continued ends that line only: one more continuation prompt is drawn, and
// the next end of input ends the body. Measured 2026-10-06, bash 5.3.20 on a
// pipe under `--norc -i`, `cat <<EOF` then `hi \\`: `> hi \\`, `> `, `> `,
// then the warning and `hi ` — and at a terminal it takes two ^D. zsh 5.9.2,
// dash, ksh93u+ and ash draw one `> ` there, as a line outside a body does in
// bash too (#6273). See interp.Semantics.EndOfInputEndsAContinuedHeredocLine.
func TestTheEndOfInputOnAContinuedHeredocLine(t *testing.T) {
	for _, c := range []struct {
		name, text string
		lineOnly   bool
		ran, said  string
	}{
		{"bash ends the line and asks again", "cat <<EOF\nhi \\\n", true, "hi \n", "$ > > > $ exit\n"},
		{"the others end the body", "cat <<EOF\nhi \\\n", false, "hi ", "$ > > $ exit\n"},
		{"a quoted body has no continuation", "cat <<'EOF'\nhi \\\n", true, "hi \\\n", "$ > > $ exit\n"},
		{"nor has a line outside a body", "echo one \\\n", true, "one\n", "$ > "},
	} {
		t.Run(c.name, func(t *testing.T) {
			ran, said := constructAtEndSession(t, c.text, true, c.lineOnly)
			if ran != c.ran || said != c.said {
				t.Errorf("output %q and diagnostics %q, want %q and %q", ran, said, c.ran, c.said)
			}
		})
	}
}

// heredocAtEndSession is constructAtEndSession for bash's reading of an end of
// input inside a here-document's body, with each warning written as the
// document's delimiter and the line it names, so where it lands is visible.
func heredocAtEndSession(t *testing.T, text string, oneBody bool) (ran, said string) {
	t.Helper()
	var out, errs strings.Builder
	r := newTestRunner(map[string]string{"PS1": "$ ", "PS2": "> "})
	r.Stdout = &out
	s := Shell{
		Runner:                               r,
		In:                                   strings.NewReader(text),
		Out:                                  &out,
		Err:                                  &errs,
		Leaving:                              "exit",
		EndOfInputInAConstructEndsTheSession: true,
		EndOfInputEndsAContinuedHeredocLine:  true,
		EndOfInputEndsOneHeredocBody:         oneBody,
		Remark: func(rk syntax.Remark) string {
			if rk.Kind != syntax.RemarkHeredocAtEOF {
				return ""
			}
			return fmt.Sprintf("[%s at %d]\n", rk.Token, rk.At.Line)
		},
	}
	if _, err := s.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	return out.String(), errs.String()
}

// In bash the end of input inside a here-document's body ends that body only:
// its warning is written, and a continuation prompt is drawn for whatever the
// command still needs — the next document on the line, or the rest of the
// construct the documents are in. Measured 2026-10-07, bash 5.3.20 under
// `--norc -i` on a pipe, `cat <<E1 <<E2` / `a`: `> a`, `> ` and E1's warning,
// `> ` and E2's warning, then the prompt. zsh 5.9.2 and dash end every
// document at the one end of input (#6287). See
// interp.Semantics.EndOfInputEndsOneHeredocBody.
func TestTheEndOfInputInAHeredocEndsOnlyThatBody(t *testing.T) {
	for _, c := range []struct {
		name, text string
		oneBody    bool
		ran, said  string
	}{
		{"bash asks again for the second document", "cat <<E1 <<E2\na\n", true, "", "$ > > [E1 at 1]\n> [E2 at 2]\n$ exit\n"},
		{"the others end both at once", "cat <<E1 <<E2\na\n", false, "", "$ > > [E1 at 1]\n[E2 at 2]\n$ exit\n"},
		{"a second command's document too", "cat <<E1; cat <<E2\na\n", true, "a\n", "$ > > [E1 at 1]\n> [E2 at 2]\n$ exit\n"},
		{"one document is unchanged", "cat <<E1\na\n", true, "a\n", "$ > > [E1 at 1]\n$ exit\n"},
		{"with a line continued into the end", "cat <<E1 <<E2\na \\\n", true, "", "$ > > > [E1 at 1]\n> [E2 at 3]\n$ exit\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ran, said := heredocAtEndSession(t, c.text, c.oneBody)
			if ran != c.ran || said != c.said {
				t.Errorf("output %q and diagnostics %q, want %q and %q", ran, said, c.ran, c.said)
			}
		})
	}
	// And a construct still open once its documents are over is asked for
	// and then refused, as though no document had been in it — which in bash
	// ends the session with the word. Measured 2026-10-07 at a terminal:
	// `if true; then cat <<E1`, `a`, ^D, ^D draws E1's warning, `> `, the
	// refusal and `exit`.
	t.Run("a construct the documents are in", func(t *testing.T) {
		_, said := heredocAtEndSession(t, "if true; then cat <<E1\na\n", true)
		if !strings.HasPrefix(said, "$ > > [E1 at 1]\n> ") || !strings.HasSuffix(said, "\nexit\n") ||
			strings.Contains(said, "\n$ ") {
			t.Errorf("diagnostics %q, want the warning, a prompt, the refusal and the word", said)
		}
	})
}
