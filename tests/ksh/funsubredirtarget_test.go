// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/dialect/ksh"
	"github.com/blairham/sh/syntax"
)

// A `}` straight behind a plain redirection target closes a `${ cmd;}` body,
// as one behind a `{name}` does, and the body is refused when it runs: what
// stood before it on the line has run and nothing of the body has. A target
// is plain when it is one to four letters, digits or `_`, then at most one
// `#`, and the `}` touches it; a fifth name byte, a second `#`, a `#` before
// the last byte, a blank, a quote, a `$`, a `/` or a `.` in between, a
// here-document operator,
// or a `{` anywhere in the body leaves the `}` an ordinary character and the
// `${` unterminated. Measured 2026-12-26 on ksh93u+ 2012-08-01 at /bin/ksh
// with `-c` (#6728).
func TestABodyClosedBehindARedirectionTargetIsRefusedWhenItRuns(t *testing.T) {
	const refused = "syntax error at line 1: `end of file' unexpected"
	for _, body := range []string{
		"echo a >x", "echo a >>x", "echo a <x", "echo a <>x", "echo a &>x",
		"echo a 2>x", "echo a >&2", "echo a 2>&1", "echo a > x", "echo a>x",
		"echo a >x#", ": >x", "true && echo a >x", "echo a >x;echo b >y",
		"echo a >abcd", "echo a >abcd#", "echo a >&10", "echo a > abcd",
	} {
		src := "echo before; echo ${ " + body + "}; echo after"
		out, st := runKsh(t, t.TempDir(), src)
		if !strings.HasPrefix(out, "before\n") || strings.Contains(out, "after") ||
			!strings.HasSuffix(strings.TrimSuffix(out, "\n"), refused) || st != 3 {
			t.Errorf("%q: %q (status %d), want before then %q (status 3)", src, out, st, refused)
		}
	}
	// The controls: the `}` not straight behind a plain target, a
	// here-document operator, and a `{` in the body. Each leaves the `${`
	// unterminated, refused before anything runs.
	for _, body := range []string{
		"echo a >x y", "echo a >x.y", `echo a >"x"`, "echo a >x$y", "echo a <<x",
		"echo a <<<x", "echo a >&-", "echo $(echo a >x)", "echo {a,b} >x",
		"echo a >abcde", "echo a >12345", "echo a >abcde#", "echo a >a#b",
		"echo a >a##", "echo a >&12345", "echo a > abcde", "echo a <abcde",
	} {
		src := "echo before; echo ${ " + body + "}; echo after\n"
		_, err := syntax.Parse(src, ksh.Dialect())
		if err == nil {
			t.Errorf("%q parsed, want `{' unmatched", src)
			continue
		}
		if got, want := diagTable(ksh.Diagnostics()).ParseFailure(err), "syntax error at line 1: `{' unmatched"; got != want {
			t.Errorf("%q:\n got %q\nwant %q", src, got, want)
		}
	}
	// And a blank in front of the brace closes it as any other body.
	if out, st := runKsh(t, t.TempDir(), "echo ${ echo a >x; }; read v <x; echo $v"); out != "\na\n" || st != 0 {
		t.Errorf("a blank before the brace: %q (status %d)", out, st)
	}
}
