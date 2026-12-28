// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/blairham/sh/driver"
)

// A refused `select` store ends the shell here, as a bare assignment over the
// same frozen name does. Measured 2026-12-27 on zsh 5.9.2, `-f`, from a script
// file, three runs with every run identical: the refusal and nothing after it,
// at 1 (#7913). See Semantics.SelectRefusedStoreEndsOnlyTheLoop.
func TestZshSelectIntoAFrozenNameEndsTheShell(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "s.zsh")
	src := "readonly a\nselect a in c; do :; done <<< 1; echo \"end $?\"\necho next $?\n"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	sh := zshShell()
	sh.Stdout, sh.Stderr = &out, &errs
	if code := driver.MainArgs(sh, []string{"zsh", "-f", path}); out.String() != "" || code != 1 {
		t.Errorf("out %q at %d, want nothing at 1 (err %q)", out.String(), code, errs.String())
	}
}

// And on the status the loop found rather than the fatal one: **the loop
// decides the status**. Measured 2026-12-27 on zsh 5.9.3, `-f`, reply `1`,
// five runs a row with every run identical, after `readonly v=x`: nothing in
// front ends `-c` at 0 and a file at 1, `(exit 3)` in front ends both at 3,
// a subshell around it leaves `top 0`, an `always` half reads the 3, and a
// `for` around the `select` ends at 1 — while `for v in a` in place of the
// `select` ends at 1 with `(exit 3)` in front (#7942). See
// Semantics.SelectRefusedStoreKeepsTheStatus.
func TestZshSelectIntoAFrozenNameKeepsTheStatus(t *testing.T) {
	t.Parallel()
	const sel = "select v in a b; do echo body; break; done <<< 1"
	for _, c := range []struct {
		name, src string
		file      bool
		out       string
		code      int
	}{
		{"-c, nothing in front", "readonly v=x; " + sel + "; echo after", false, "", 0},
		{"a file, nothing in front", "readonly v=x; " + sel + "; echo after", true, "", 1},
		{"-c, 3 in front", "readonly v=x; (exit 3); " + sel + "; echo after", false, "", 3},
		{"a file, 3 in front", "readonly v=x; (exit 3); " + sel + "; echo after", true, "", 3},
		{"-c, a function's 4", "readonly v=x; f(){ return 4; }; f; " + sel, false, "", 4},
		{"-c, in a function", "readonly v=x; g(){ " + sel + "; }; g; echo after", false, "", 0},
		{"-c, in a subshell", "readonly v=x; ( " + sel + " ); echo \"top $?\"", false, "top 0\n", 0},
		{"a file, in a subshell", "readonly v=x; ( " + sel + " ); echo \"top $?\"", true, "top 0\n", 0},
		{"-c, an always half", "readonly v=x; { (exit 3); " + sel + "; } always { echo \"in=$?\"; }", false, "in=3\n", 3},
		{"-c, in a for", "readonly v=x; for i in 1; do (exit 3); " + sel + "; done; echo after", false, "", 1},
		{"a file, in a for", "readonly v=x; for i in 1; do (exit 3); " + sel + "; done; echo after", true, "", 1},
		{"-c, a for loop's own store", "readonly v=x; (exit 3); for v in a; do :; done; echo after", false, "", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			args := []string{"zsh", "-f", "-c", c.src}
			if c.file {
				path := filepath.Join(t.TempDir(), "s.zsh")
				if err := os.WriteFile(path, []byte(c.src+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				args = []string{"zsh", "-f", path}
			}
			var out, errs bytes.Buffer
			sh := zshShell()
			sh.Stdout, sh.Stderr = &out, &errs
			if code := driver.MainArgs(sh, args); out.String() != c.out || code != c.code {
				t.Errorf("out %q at %d, want %q at %d (err %q)", out.String(), code, c.out, c.code, errs.String())
			}
		})
	}
}
