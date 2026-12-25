// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cross_test

import (
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// **Whether the `!` in front of a background job reaches the job's status**
// (#7644). In bash and zsh a `!` that is the whole of the job's statement is
// left out of the status `wait` and `jobs` report; in dash and ksh93 it
// inverts it, as the standard has it. Inside a list or a brace group every
// shell inverts, so the job's statement being the negated pipeline decides
// it, and the "a brace group" and "a list" rows hold the `!` fixed and move
// that alone.
//
// Measured 2026-12-25 under `-c` on GNU bash 5.3.20, bash 3.2.57, zsh 5.9.2,
// dash and ksh93u+. Before this change every dialect here inverted.
func TestANegatedBackgroundJobsStatus(t *testing.T) {
	const three = `/bin/sh -c 'exit 3'`
	usr1 := strconv.Itoa(128 + int(syscall.SIGUSR1))
	type row struct{ name, script, out string }
	// What every shell agrees on: the `!` inside something larger.
	common := []row{
		{"a brace group", `{ ! ` + three + `; } & wait $!; echo $?`, "0\n"},
		{"a list", `! ` + three + ` && echo x & wait $!; echo $?`, "x\n0\n"},
		{"a bare wait", `! ` + three + ` & wait; echo $?`, "0\n"},
	}
	// And what the two halves of the panel split on.
	unnegated := []row{
		{"wait for its pid", `! ` + three + ` & wait $!; echo $?`, "3\n"},
		{"wait for its job", `! ` + three + ` & wait %1; echo $?`, "3\n"},
		{"a pipeline", `! ` + three + ` | /bin/cat & wait $!; echo $?`, "0\n"},
		{"true", `! true & wait $!; echo $?`, "0\n"},
		{"a killed pipeline", `! : | /bin/sh -c 'kill -USR1 $$' & wait $!; echo $?`, usr1 + "\n"},
	}
	negated := []row{
		{"wait for its pid", `! ` + three + ` & wait $!; echo $?`, "0\n"},
		{"wait for its job", `! ` + three + ` & wait %1; echo $?`, "0\n"},
		{"a pipeline", `! ` + three + ` | /bin/cat & wait $!; echo $?`, "1\n"},
		{"true", `! true & wait $!; echo $?`, "1\n"},
	}
	for _, d := range []struct {
		dialect string
		rows    []row
	}{
		{"bash", unnegated}, {"zsh", unnegated}, {"dash", negated}, {"ksh", negated},
	} {
		for _, c := range append(append([]row{}, common...), d.rows...) {
			t.Run(d.dialect+"/"+c.name, func(t *testing.T) {
				_, out, _ := runInAGroup(t, d.dialect, c.script)
				if out != c.out {
					t.Errorf("%s: stdout %q, want %q", c.script, out, c.out)
				}
			})
		}
	}
	// And the listing `jobs` writes for the job once it has ended: bash
	// names the status the `!` was left out of. The job's end is ordered by
	// a fifo it holds open, and the foreground program after the read is
	// what reaps it.
	for _, c := range []struct{ dialect, want string }{
		{"bash", "[1]+  Exit 3 "},
		{"dash", "[1] + Done "},
	} {
		t.Run(c.dialect+"/jobs", func(t *testing.T) {
			fifo := filepath.Join(t.TempDir(), "f")
			if err := syscall.Mkfifo(fifo, 0o600); err != nil {
				t.Fatal(err)
			}
			script := `! /bin/sh -c 'exec 3>` + fifo + `; exit 3' & read r <` + fifo + `; /usr/bin/true; jobs`
			_, out, _ := runInAGroup(t, c.dialect, script)
			if !strings.HasPrefix(out, c.want) {
				t.Errorf("%s: stdout %q, want it to start %q", script, out, c.want)
			}
		})
	}
}
