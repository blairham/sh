// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cross_test

import (
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// **A program a job's body reaches only through a compound command is a child
// the job's fork reports, in bash** (#7653). bash's fork execs a body that is
// the program itself, a `( … )` whose list ends on one, and the last command
// of a function a tail call enters; the end of a brace group, an `if` or the
// job's own `&&` list it runs as a child, writes that program's own notice as
// it reaps it, and exits at 128+N. The last element of a backgrounded pipeline
// is that element's fork, asked the same question. ksh93u+, dash and zsh exec
// the program in every one of these places, so the job is the program there.
//
// The compound decides, not the program's place in the source: each pair below
// holds the program at the end of the job's body and changes only whether a
// compound stands between them.
//
// Measured 2026-12-25 under `-c` on GNU bash 5.3.20, each row followed by
// `echo st=$?`, K being `/bin/sh -c 'kill -USR1 $$'`. Every row is what bash
// wrote, PIDs aside. Before this change, this shell wrote the job's notice
// naming the whole statement on the brace group, `if`, `&&` and function rows,
// and nothing at all on the pipeline rows.
func TestAProgramAJobsGroupEndsOnIsReportedAsAChild(t *testing.T) {
	const k = `/bin/sh -c 'kill -USR1 $$'`
	usr1 := "User defined signal 1"
	if runtime.GOOS == "darwin" {
		usr1 += ": " + strconv.Itoa(int(syscall.SIGUSR1))
	}
	died := "st=" + strconv.Itoa(128+int(syscall.SIGUSR1)) + "\n"
	notice := func(command string) string {
		return fmt.Sprintf("bash: line 1: PID %-27s%s\n", usr1, command)
	}
	pids := regexp.MustCompile(`(?m)^(bash: line [0-9]+: |     ) *[0-9]+ `)
	for _, c := range []struct{ name, script, out, errs string }{
		// K's own notice, and the job exits at 158.
		{"a brace group", `{ K; } & wait $!`, died, notice(k)},
		{"a brace group, a bare wait", `{ K; } & wait; echo a`, "a\nst=0\n", notice(k)},
		{"the job's own and-or list", `true && K & wait $!`, died, notice(k)},
		{"an if", `if :; then K; fi & wait $!`, died, notice(k)},
		{"a brace group in parentheses", `( { K; } ) & wait $!`, died, notice(k)},
		{"a brace group a function ends on", `f() { { K; }; }; f & wait $!`, died, notice(k)},
		{"a pipeline's last element", `: | { K; } & wait $!`, died, notice(k)},
		{"a pipeline's last element, a bare wait", `: | { K; } & wait; echo b`, "b\nst=0\n", notice(k)},
		{"a pipeline's last element, not its end", `: | { K; echo y; } & wait $!`, "y\nst=0\n", notice(k)},
		// The job's notice: the fork exec'd K.
		{"parentheses", `( K ) & wait $!`, died, notice("( " + k + " )")},
		{"an and-or list in parentheses", `( true && K ) & wait $!`, died, notice("( true && " + k + " )")},
		{"a statement and a program in parentheses", `( :; K ) & wait $!`, died, notice("( :; " + k + " )")},
		{"a function's last command", `f() { :; K; }; f & wait $!`, died, notice("f")},
		{"an and-or list a function ends on", `f() { true && K; }; f & wait $!`, died, notice("f")},
		// But an and-or list after another statement is not exec'd: the
		// number of statements decides, against the two rows just above
		// holding the and-or list fixed (#7696).
		{"an and-or list after a statement in parentheses", `( :; true && K ) & wait $!`, died, notice(k)},
		{"an and-or list after a statement a function ends on", `f() { :; true && K; }; f & wait $!`, died, notice(k)},
	} {
		t.Run(c.name, func(t *testing.T) {
			script := strings.ReplaceAll(c.script, "K", k) + "; echo st=$?"
			ws, out, errs := runInAGroup(t, "bash", script)
			if ws.Signaled() || ws.ExitStatus() != 0 {
				t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
			}
			if out != c.out {
				t.Errorf("wrote %q, want %q (stderr %q)", out, c.out, errs)
			}
			if got := pids.ReplaceAllString(errs, "${1}PID "); got != c.errs {
				t.Errorf("wrote\n%s\nwant\n%s", got, c.errs)
			}
		})
	}
	// And the program outlives the job's fork: a `kill $!` ends the fork and
	// leaves the program running, which is how bash keeps it. The program
	// says it started through one fifo, waits on a second, and answers on a
	// third, so nothing here is timed.
	t.Run("a kill leaves the program running", func(t *testing.T) {
		dir := t.TempDir()
		for _, f := range []string{"/started", "/go", "/alive"} {
			if err := syscall.Mkfifo(dir+f, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		prog := `/bin/sh -c 'echo >D/started; read x <D/go; echo alive >D/alive'`
		script := strings.ReplaceAll(`{ `+prog+`; } & read r <D/started; kill $!; wait $!; echo st=$?; `+
			`echo >D/go; read a <D/alive; echo $a`, "D", dir)
		ws, out, errs := runInAGroup(t, "bash", script)
		if ws.Signaled() || ws.ExitStatus() != 0 || errs != "" {
			t.Errorf("ended %v (stderr %q), want an exit at 0 and nothing on stderr", ws, errs)
		}
		if want := "st=" + strconv.Itoa(128+int(syscall.SIGTERM)) + "\nalive\n"; out != want {
			t.Errorf("wrote %q, want %q", out, want)
		}
	})
	// The dialects whose fork execs the program report the job, at the wait.
	for _, c := range []struct{ dialect, errs string }{
		{"ksh", "ksh: wait: PID: User signal 1\n"},
		{"dash", usr1 + "\n"},
		{"zsh", ""},
	} {
		t.Run(c.dialect, func(t *testing.T) {
			ws, out, errs := runInAGroup(t, c.dialect, `{ `+k+`; } & wait $!; echo st=$?`)
			wantOut := died
			if c.dialect == "ksh" {
				wantOut = "st=" + strconv.Itoa(256+int(syscall.SIGUSR1)) + "\n"
			}
			errs = regexp.MustCompile(`[0-9]+: User`).ReplaceAllString(errs, "PID: User")
			if ws.Signaled() || ws.ExitStatus() != 0 || out != wantOut || errs != c.errs {
				t.Errorf("ended %v and wrote %q, %q; want %q, %q", ws, out, errs, wantOut, c.errs)
			}
		})
	}
}
