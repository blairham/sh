// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"strings"
	"testing"
)

// **A handled SIGPIPE runs once at each write the builtin's stream tried and
// failed, and once more after it where the stream was left holding text**
// (#7347, #7529). Measured on zsh 5.9.2 and again on 5.9.3 under `-f -c`: a
// word and a newline is the handler, the handler, the builtin's own sentence,
// the shell's, the handler; the same word with no newline is one handler and
// the shell's sentence alone, at status 0. The trap is written inside the
// element, where it is that element's table and never the test process's
// disposition — see disarmPipe. stdiostreamwrite_test.go pins the stream
// without a pipe or a timer.
func TestAHandledBrokenPipeRunsTwiceAtTheWrite(t *testing.T) {
	disarmPipe(t)
	run := func(write string) []string {
		src := `big=$(printf %070000d 0); { trap 'echo H >&2' PIPE; sleep 0.2; ` +
			write + `; echo after >&2; } | true`
		raw := strings.Split(strings.TrimSpace(runZshC(src)), "\n")
		lines := make([]string, 0, len(raw))
		for _, l := range raw {
			lines = append(lines, strings.Replace(l, "write error: broken pipe", "E", 1))
		}
		return lines
	}
	for _, c := range []struct{ write, want string }{
		{`echo "$big"`, "H|H|zsh:echo:1: E|zsh:1: E|H|after"},
		{`print -r -- "$big"`, "H|H|zsh:print:1: E|zsh:1: E|H|after"},
		{`printf '%s\n' "$big"`, "H|H|zsh:printf:1: E|zsh:1: E|H|after"},
		{`echo "$big"; echo "$big"`, "H|H|zsh:echo:1: E|zsh:1: E|H|H|H|zsh:echo:1: E|zsh:1: E|H|after"},
		{`echo -n "$big"`, "H|zsh:1: E|after"},
		{`print -n "$big"`, "H|zsh:1: E|after"},
		{`printf %s "$big"`, "H|zsh:1: E|after"},
	} {
		if got := strings.Join(run(c.write), "|"); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.write, got, c.want)
		}
	}
}
