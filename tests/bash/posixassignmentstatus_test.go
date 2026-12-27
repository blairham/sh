// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blairham/sh/driver"
)

// Under POSIX mode a refused assignment ends the shell, and from a command
// string it ends it at 127 — the number a failed expansion ends a `-c` string
// at — where a script file ends at 1. **The form decides**: an assignment
// takes the string's number, and a declaration a special builtin refused
// keeps the ordinary 1.
//
// Each row is a transcript measured 2026-12-27 on GNU bash 5.3.20 (and the
// first row on 3.2.57), `-c` with `X` as `$0`, `set -o posix; readonly r;` in
// front, five runs a row with every run identical; and the same line as a
// script file. Before this every `-c` row ended at 1 (#7912).
//
// The minimal pair is `r=2` (127) against `export r=2` (1), over the same
// frozen name on the same route.
func TestPosixModeEndsARefusedAssignmentAtTheStringsStatus(t *testing.T) {
	t.Parallel()
	const ro = "r: readonly variable\n"
	for _, c := range []struct {
		name, src, said string
		cCode           int
	}{
		{"a bare assignment", `r=2; echo after`, ro, 127},
		{"an append", `r+=2; echo after`, ro, 127},
		{"an element", `r[1]=2; echo after`, ro, 127},
		{"an array literal", `r=(2); echo after`, ro, 127},
		{"a for loop's name", `for r in 1; do :; done; echo after`, ro, 127},
		{"a default expansion", `: ${r=3}; echo after`, ro, 127},
		{"an arithmetic store", `echo $((r=1)); echo after`, ro, 127},
		{"inside a function", `f(){ r=2; }; f; echo after`, ro, 127},
		{"inside eval", `eval r=2; echo after`, ro, 127},
		{"inside a group", `{ r=2; }; echo after`, ro, 127},
		{"a reference cycle", `declare -n a=b b=a; a=1; echo after`, "warning: a: circular name reference\n", 127},
		{"pair: export", `export r=2; echo after`, ro, 1},
		{"pair: readonly", `readonly r=2; echo after`, ro, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			src := "set -o posix; readonly r; " + c.src
			var both bytes.Buffer
			code := driver.MainArgs(bashShell(&both, &both), []string{"bash", "-c", src})
			if want := "bash: line 1: " + c.said; both.String() != want || code != c.cCode {
				t.Errorf("-c: %q at %d, want %q at %d", both.String(), code, want, c.cCode)
			}
			dir := t.TempDir()
			path := filepath.Join(dir, "p.sh")
			if err := os.WriteFile(path, []byte(src+"\necho next\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			both.Reset()
			code = driver.MainArgs(bashShell(&both, &both), []string{"bash", path})
			got := strings.ReplaceAll(both.String(), dir+string(filepath.Separator), "")
			if want := "p.sh: line 1: " + c.said; got != want || code != 1 {
				t.Errorf("file: %q at %d, want %q at 1", got, code, want)
			}
		})
	}
}

// The boundary is the failed expansion's: a subshell that dies of the refusal
// leaves 1 and its parent carries on, and without the mode the line is given
// up at 1. Measured with the rows above.
func TestARefusedAssignmentsStatusStopsAtASubshellAndOutsideTheMode(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ src, wantOut string }{
		{"set -o posix; readonly r; (r=2); echo sub $?", "sub 1\n"},
		{"set -o posix; readonly r; x=$(r=2); echo sub $?", "sub 1\n"},
	} {
		var out, errs bytes.Buffer
		code := driver.MainArgs(bashShell(&out, &errs), []string{"bash", "-c", c.src})
		if out.String() != c.wantOut || code != 0 {
			t.Errorf("%q: %q at %d, want %q at 0", c.src, out.String(), code, c.wantOut)
		}
	}
	var out, errs bytes.Buffer
	code := driver.MainArgs(bashShell(&out, &errs), []string{"bash", "-c", "readonly r; r=2; echo after"})
	if code != 1 || out.Len() != 0 {
		t.Errorf("without the mode: %q at %d, want nothing at 1", out.String(), code)
	}
}
