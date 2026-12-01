// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"os"
	"path/filepath"
	"testing"
)

// TestAReadWriteOpenCutsTheFileWhenTheCommandSucceeds: `<>;` opens as `<>`
// does, and when the command ends at status 0 the file is cut at the offset
// its descriptor reached; at any other status it is left as the command left
// it. A simple command that is an external program cuts nothing, and the
// same program inside a compound command, a function or an early pipeline
// element does (#7218). Measured 2026-12-01 on ksh93u+ 2012-08-01, `-c`,
// every row, over `f` holding `abcdef\n`. See
// syntax.Dialect.TruncateOnSuccessRedirect.
func TestAReadWriteOpenCutsTheFileWhenTheCommandSucceeds(t *testing.T) {
	for _, c := range []struct{ name, src, out, file string }{
		// The issue's own rows.
		{"cut at the offset", `echo hi <>;f; echo st=$?`, "st=0\n", "hi\n"},
		{"a failure leaves it", `false 1<>;f; echo st=$?`, "st=1\n", "abcdef\n"},

		{"a compound that fails", `{ echo ab; false; } 1<>;f; echo st=$?`, "st=1\n", "ab\ndef\n"},
		{"a compound that succeeds", `{ echo ab; true; } 1<>;f`, "", "ab\n"},
		{"a read moves the offset", `read -r -n 2 x 0<>;f; echo "[$x]"`, "[ab]\n", "ab"},
		{"a descriptor nothing wrote", `echo hi 3<>;f`, "hi\n", ""},
		{"a subshell", `(echo z) 1<>;f`, "", "z\n"},
		{"a function that fails", `f2() { echo w; return 3; }; f2 1<>;f; echo st=$?`, "st=3\n", "w\ncdef\n"},
		{"a space after the operator", `echo hi <>; f`, "", "hi\n"},

		// An external program run as the simple command itself cuts nothing.
		{"a program", `/bin/echo xy 1<>;f`, "", "xy\ndef\n"},
		{"a program behind command", `command /bin/echo z 1<>;f`, "", "z\ncdef\n"},
		{"a program in braces", `{ /bin/echo z; } 1<>;f`, "", "z\n"},
		{"a program in a function", `f3() { /bin/echo z; }; f3 1<>;f`, "", "z\n"},
		{"a program early in a pipeline", `/bin/echo z 1<>;f | cat`, "", "z\n"},
		{"a program last in a pipeline", `: </dev/null | /bin/echo z 1<>;f`, "", "z\ncdef\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "f")
			if err := os.WriteFile(path, []byte("abcdef\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			out, st := runKsh(t, dir, "PATH=/usr/bin:/bin; "+c.src)
			if out != c.out || st != 0 {
				t.Errorf("got %q status %d, want %q at 0", out, st, c.out)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.file {
				t.Errorf("file holds %q, want %q", got, c.file)
			}
		})
	}
}
