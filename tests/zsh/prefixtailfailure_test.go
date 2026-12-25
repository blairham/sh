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

// TestAHeldPrefixLineIsWrittenWhereTheProgramIsTheShell pins #7590: a traced
// prefix whose `${x?word}` fails in front of a program writes its held line
// exactly where the program is the one the shell would become rather than
// fork — the last command of a `-c` string — because there the failure is the
// shell's own and ends it. Anywhere something follows, the line is dropped and
// the shell carries on at 1.
//
// Measured 2026-12-25 on zsh 5.9.3, `zsh -f -c`. What decides is the shell
// becoming the program, not the failure nor the word: the same `nosuch`
// with `; echo after` behind it writes no line, and a builtin in the same
// place writes it on both sides for its own reason. A division ends nothing
// and is the control for the failure's kind.
func TestAHeldPrefixLineIsWrittenWhereTheProgramIsTheShell(t *testing.T) {
	t.Parallel()
	// The line is still open when the shell stops, so it has no newline.
	const held = "+zsh:1> a=1 b="
	cases := []struct {
		name, src, errs string
		status          int
	}{
		// The program is the shell's last command.
		{"a missing program", `set -x; a=1 b=${x?boom} nosuch`, "zsh:1: x: boom\n" + held, 1},
		{"command handing over a program", `set -x; a=1 b=${x?boom} command true`, "zsh:1: x: boom\n" + held, 1},
		{"after a command", `set -x; true; a=1 b=${x?boom} nosuch`, "+zsh:1> true\nzsh:1: x: boom\n" + held, 1},
		{"in a group", `set -x; { a=1 b=${x?boom} nosuch; }`, "zsh:1: x: boom\n" + held, 1},
		{"in an if", `set -x; if true; then a=1 b=${x?boom} nosuch; fi`, "+zsh:1> true\nzsh:1: x: boom\n" + held, 1},
		{"in a subshell not forked", `set -x; (a=1 b=${q?b} nosuch)`, "zsh:1: q: b\n" + held, 1},
		// The control that holds the route fixed: a builtin writes it too.
		{"a builtin", `set -x; a=1 b=${x?boom} true`, "zsh:1: x: boom\n" + held, 1},

		// Something follows: the shell would fork, and goes on.
		{
			"a command after", `set -x; a=1 b=${x?boom} nosuch; echo after $?`,
			"zsh:1: x: boom\n+zsh:1> echo after 1\n", 0,
		},
		{"an and-list", `set -x; a=1 b=${x?boom} nosuch && echo x`, "zsh:1: x: boom\n", 1},
		{"an or-list", `set -x; a=1 b=${x?boom} nosuch || echo x`, "zsh:1: x: boom\n+zsh:1> echo x\n", 0},
		{
			"an exit trap", `trap "echo T >&2" EXIT; set -x; a=1 b=${x?boom} nosuch`,
			"zsh:1: x: boom\n+zsh:1> echo T\nT\n", 1,
		},
		{
			"a subshell with a command after", `set -x; (a=1 b=${q?b} nosuch); echo after`,
			"zsh:1: q: b\n+zsh:1> echo after\n", 0,
		},
		{
			"a command substitution", `set -x; x=$( a=1 b=${q?b} nosuch )`,
			"+zsh:1> x=zsh:1: q: b\n+zsh:1> x='' \n", 1,
		},
		// A division does not end the shell, so nothing is the shell's own.
		{"a division", `set -x; a=1 b=$((1/0)) nosuch`, "zsh:1: division by zero\n", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var out, errs bytes.Buffer
			code := driver.MainArgs(zshWriting(&out, &errs), []string{"zsh", "-f", "-c", c.src})
			if errs.String() != c.errs || code != c.status {
				t.Errorf("%s\n  said %q at %d\n  want %q at %d", c.src, errs.String(), code, c.errs, c.status)
			}
		})
	}

	// A script file is not a `-c` string, and zsh writes no line there.
	path := filepath.Join(t.TempDir(), "s.zsh")
	if err := os.WriteFile(path, []byte("set -x; a=1 b=${x?boom} nosuch\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	code := driver.MainArgs(zshWriting(&out, &errs), []string{"zsh", "-f", path})
	if want := path + ":1: x: boom\n"; errs.String() != want || code != 1 {
		t.Errorf("a script file said %q at %d, want %q at 1", errs.String(), code, want)
	}
}
