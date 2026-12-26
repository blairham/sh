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

// **A background job a signal ended is reported at the shell's next read**
// (#7645). bash 5.3 writes the notice a `wait` naming the job would write,
// and does so before the next line of the program runs, located at the line
// after the last one the shell ran. If a `wait` or `jobs` has already
// reported the job, the read writes nothing. A TERM and a trapped signal write
// nothing. Under `-c`, with nothing left to read, nothing is written.
//
// Measured 2026-12-25 under `-c` on GNU bash 5.3.20, K being `/bin/sh -c 'exec
// 3>F; kill -USR1 $$'` with F a fifo. The shell's `read r <F` returns once K
// has died, so K's end comes before the line that follows. Every row is what
// bash wrote, PIDs aside. Before this change, this shell wrote no notice on
// any row except the two where a `wait $!` or `jobs` reports the job. dash,
// ksh93u+ and zsh 5.9.2 write no notice on any row.
func TestABackgroundJobASignalEndedIsReportedAtTheNextRead(t *testing.T) {
	const k = `/bin/sh -c 'exec 3>@fifo@; kill -USR1 $$'`
	const term = `/bin/sh -c 'exec 3>@fifo@; kill $$'`
	// K has ended once the read returns, and a program the shell then runs
	// and reaps in the foreground is how bash learns of it at the latest.
	const ended = `read r <@fifo@; /usr/bin/true`
	usr1 := "User defined signal 1"
	if runtime.GOOS == "darwin" {
		usr1 += ": " + strconv.Itoa(int(syscall.SIGUSR1))
	}
	notice := func(line int) string {
		return fmt.Sprintf("bash: line %d: PID %-27s%s\n", line, usr1, k)
	}
	pids := regexp.MustCompile(`(?m)^(bash: line [0-9]+: |     ) *[0-9]+ `)
	for _, c := range []struct{ name, script, out, errs string }{
		{"the next line", k + ` & ` + ended + "; echo a\necho b", "a\nb\n", notice(2)},
		{"nothing after it", k + ` & ` + ended + "; echo a", "a\n", ""},
		{"blank lines after it", k + ` & ` + ended + "\n\n\necho b", "b\n", notice(2)},
		{"a later line", k + " &\n" + ended + "\necho b", "b\n", notice(3)},
		{"a function", "f() { " + k + ` & ` + ended + "; echo in; }\nf\necho b", "in\nb\n", notice(3)},
		{
			"a pipeline", `: | ` + k + ` & ` + ended + "\necho b", "b\n",
			fmt.Sprintf("bash: line 2: PID %-27s:\n     PID %-27s| %s\n", "Done", usr1, k),
		},
		{"after a bare wait", k + ` & ` + ended + "; wait\necho b", "b\n", notice(2)},
		// A bare `wait` kept it because `$!` names it, so a listing after the
		// wait reports it and the read does not. With `$!` naming a job that
		// was running at the wait instead, the wait let it go in silence. See
		// interp.Semantics.BareWaitKeepsTheLastJobThatEndedBeforeIt (#7679).
		{"listed after a bare wait", k + ` & ` + ended + "; wait; jobs\necho b", fmt.Sprintf("[1]+  %-27s%s\nb\n", usr1, k), ""},
		{"a bare wait after a later job", k + ` & ` + ended + "; /bin/sleep 1 & wait\necho b", "b\n", ""},
		{
			"a wait for its pid on the next line", k + ` & p=$!; ` + ended + "\nwait $p; echo st=$?",
			"st=" + strconv.Itoa(128+int(syscall.SIGUSR1)) + "\n", notice(2),
		},
		// Reported already, so the read has nothing to say.
		{"a wait for its pid on the line", k + ` & ` + ended + "; wait $!\necho b", "b\n", notice(1)},
		{"jobs on the line", k + ` & ` + ended + "; jobs\necho b", fmt.Sprintf("[1]+  %-27s%s\nb\n", usr1, k), ""},
		// The deaths nobody reports.
		{"terminated", term + ` & ` + ended + "\necho b", "b\n", ""},
		{"trapped", `trap 'echo T' USR1; ` + k + ` & ` + ended + "\necho b", "b\n", ""},
		{"a subshell", `( ` + k + ` & ` + ended + "; echo in )\necho b", "in\nb\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			fifo := t.TempDir() + "/fifo"
			if err := syscall.Mkfifo(fifo, 0o600); err != nil {
				t.Fatal(err)
			}
			at := func(s string) string { return strings.ReplaceAll(s, "@fifo@", fifo) }
			ws, out, errs := runInAGroup(t, "bash", at(c.script))
			if ws.Signaled() || ws.ExitStatus() != 0 {
				t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
			}
			if out != at(c.out) {
				t.Errorf("wrote %q, want %q (stderr %q)", out, at(c.out), errs)
			}
			if got := pids.ReplaceAllString(errs, "${1}PID "); got != at(c.errs) {
				t.Errorf("wrote\n%s\nwant\n%s", got, at(c.errs))
			}
		})
	}
	// And the dialects with no such notice write none.
	for _, dialect := range []string{"dash", "ksh", "zsh"} {
		t.Run(dialect, func(t *testing.T) {
			fifo := t.TempDir() + "/fifo"
			if err := syscall.Mkfifo(fifo, 0o600); err != nil {
				t.Fatal(err)
			}
			script := strings.ReplaceAll(k+` & `+ended+"; echo a\necho b", "@fifo@", fifo)
			ws, out, errs := runInAGroup(t, dialect, script)
			if ws.Signaled() || ws.ExitStatus() != 0 || out != "a\nb\n" || errs != "" {
				t.Errorf("ended %v and wrote %q, %q; want a and b alone", ws, out, errs)
			}
		})
	}
}
