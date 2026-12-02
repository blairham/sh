// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package ksh_test

import (
	"bytes"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/blairham/sh/driver"
)

// **A program a `name()` function's job ends with gets its own notice as well
// as the job's** (#7437). ksh93 does not exec into a function declared that
// way, so the program is one the job ran and waited for; a `function name`
// body is exec'd into, and only the job's notice is written. Measured
// 2026-12-02 under `-c` against ksh93u+, in a process group of its own, K
// being `/bin/sh -c 'kill -USR1 $$'`; every row is what ksh93 wrote.
func TestAParenFunctionJobsProgramGetsItsOwnNotice(t *testing.T) {
	const k = `/bin/sh -c 'kill -USR1 $$'`
	for _, c := range []struct {
		name, src string
		notices   int // the program's own, beside the job's at `wait`
	}{
		{"a name() call", `f() { ` + k + `; }; f & wait $!; echo st=$?`, 1},
		{"a name() call in a group", `g() { ` + k + `; }; { g; } & wait $!; echo st=$?`, 1},
		{"a name() call in parentheses", `f() { ` + k + `; }; ( f ) & wait $!; echo st=$?`, 1},
		{"control: a function keyword call", `function f { ` + k + `; }; f & wait $!; echo st=$?`, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out, errs bytes.Buffer
			sh := kshShell(&out, &errs)
			sh.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
			driver.MainArgs(sh, []string{"ksh", "-c", c.src})
			// 256 plus the signal's number, which is the platform's.
			if got, want := out.String(), "st="+strconv.Itoa(256+int(syscall.SIGUSR1))+"\n"; got != want {
				t.Errorf("stdout = %q, want %q", got, want)
			}
			lines := strings.Split(strings.TrimSuffix(errs.String(), "\n"), "\n")
			var own, job int
			for _, l := range lines {
				switch {
				case strings.Contains(l, "wait:") && strings.HasSuffix(l, "User signal 1"):
					job++
				case strings.HasSuffix(l, "User signal 1"):
					own++
				}
			}
			if job != 1 || own != c.notices || len(lines) != 1+c.notices {
				t.Errorf("stderr = %q, want the job's notice and %d of the program's", errs.String(), c.notices)
			}
		})
	}
}
