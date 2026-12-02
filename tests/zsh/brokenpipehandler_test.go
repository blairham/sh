// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"strings"
	"testing"
)

// **A handled SIGPIPE runs twice at a builtin's failed write, and once more
// after it** (#7347). Measured 2026-12-01 on zsh 5.9.2 under `-f -c`: the
// handler, the handler, the builtin's own sentence, the shell's, the handler.
// The trap is written inside the element, where it is that element's table
// and never the test process's disposition — see disarmPipe.
//
// Keyed on the output ending in a newline: the same bytes written without one
// draw one handler before the shell's sentence alone, a separate shape, and
// the control below holds that this change does not reach it.
func TestAHandledBrokenPipeRunsTwiceAtTheWrite(t *testing.T) {
	disarmPipe(t)
	run := func(write string) []string {
		src := `big=$(printf %070000d 0); { trap 'echo H >&2' PIPE; sleep 0.2; ` +
			write + `; echo after >&2; } | true`
		var lines []string
		for _, l := range strings.Split(strings.TrimSpace(runZshC(src)), "\n") {
			lines = append(lines, strings.Replace(l, "write error: broken pipe", "E", 1))
		}
		return lines
	}
	for _, c := range []struct{ write, want string }{
		{`echo "$big"`, "H|H|zsh:echo:1: E|zsh:1: E|H|after"},
		{`print -r -- "$big"`, "H|H|zsh:print:1: E|zsh:1: E|H|after"},
		{`printf '%s\n' "$big"`, "H|H|zsh:printf:1: E|zsh:1: E|H|after"},
		{`echo "$big"; echo "$big"`, "H|H|zsh:echo:1: E|zsh:1: E|H|H|H|zsh:echo:1: E|zsh:1: E|H|after"},
	} {
		if got := strings.Join(run(c.write), "|"); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.write, got, c.want)
		}
	}
	// Control: no newline, and no handler at the write.
	if got := run(`echo -n "$big"`); len(got) == 0 || got[0] == "H" {
		t.Errorf("echo -n: %q, want no handler ahead of the report", got)
	}
}
