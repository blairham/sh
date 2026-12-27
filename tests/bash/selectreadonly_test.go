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

// A `select` loop storing into a frozen name ends the loop at 1 and the shell
// carries on, as a `for` loop's refused store does — **the route decides the
// cost**, and `select`'s store is a loop's, not a bare assignment's.
//
// Each row is a transcript measured 2026-12-27 on GNU bash 5.3.20, `-c` with
// `X` as `$0`, `readonly a;` in front, five runs a row with every run
// identical. Before this every row ended the `-c` string at 1 with nothing
// after the refusal (#7913).
//
// The minimal pair is `read a <<< 1` against `select a in c … <<< 1` over the
// same frozen name: both reach `end 1`.
func TestSelectIntoAFrozenNameEndsOnlyTheLoop(t *testing.T) {
	t.Parallel()
	const menu = "1) c\n#? bash: line 1: a: readonly variable\n"
	for _, c := range []struct{ name, src, wantOut, wantErr string }{
		{"the loop", `select a in c; do echo body; done <<< 1; echo "end $?"`, "end 1\n", menu},
		{"a reply out of range", `select a in c; do echo body; done <<< x; echo "end $?"`, "end 1\n", menu},
		{"behind &&", `select a in c; do :; done <<< 1 && echo and || echo or`, "or\n", menu},
		{
			"inside a function", `f(){ select a in c; do echo body; done <<< 1; echo "inf $?"; }; f; echo "end $?"`,
			"inf 1\nend 0\n", menu,
		},
		{"inside a subshell", `(select a in c; do :; done <<< 1; echo "in $?"); echo "sub $?"`, "in 1\nsub 0\n", menu},
		{"control: for", `for a in 1; do echo body; done; echo "end $?"`, "end 1\n", "bash: line 1: a: readonly variable\n"},
		{"pair: read", `read a <<< 1; echo "end $?"`, "end 1\n", "bash: line 1: a: readonly variable\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var out, errs bytes.Buffer
			code := driver.MainArgs(bashShell(&out, &errs), []string{"bash", "-c", "readonly a; " + c.src})
			if out.String() != c.wantOut || errs.String() != c.wantErr || code != 0 {
				t.Errorf("out %q err %q at %d, want %q %q at 0", out.String(), errs.String(), code, c.wantOut, c.wantErr)
			}
		})
	}
	// From a script file the line after it runs at 0, as bash's does.
	dir := t.TempDir()
	path := filepath.Join(dir, "s.sh")
	src := "readonly a\nselect a in c; do :; done <<< 1; echo \"end $?\"\necho next $?\n"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	code := driver.MainArgs(bashShell(&out, &errs), []string{"bash", path})
	if out.String() != "end 1\nnext 0\n" || code != 0 {
		t.Errorf("file: %q at %d, want end 1, next 0 at 0", out.String(), code)
	}
	// Under POSIX mode the refusal is fatal, at the command string's 127, as
	// `a=2` is: Semantics.SelectRefusedStoreEndsOnlyTheLoop is No here.
	out.Reset()
	errs.Reset()
	code = driver.MainArgs(bashShell(&out, &errs), []string{
		"bash", "-c", `set -o posix; readonly a; select a in c; do :; done <<< 1; echo "end $?"`,
	})
	if out.Len() != 0 || code != 127 || !strings.Contains(errs.String(), "a: readonly variable") {
		t.Errorf("posix: out %q err %q at %d, want the refusal alone at 127", out.String(), errs.String(), code)
	}
}
