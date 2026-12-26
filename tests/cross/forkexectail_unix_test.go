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

// **Whether the fork of a `( … )` execs an and-or list's tail is decided by
// how many statements the list holds, in bash** (#7696). A list that is one
// and-or list execs its right, so a death of that program is the
// parentheses' own and the notice names them; a list of several statements
// execs its last only when that statement stands alone, so an and-or list
// after another statement runs its program as a child and the notice names
// the program.
//
// Each pair holds one thing fixed: the and-or list `true && K`, with and
// without a statement before it, and the statement `:` before it, with and
// without the and-or list around K.
//
// Measured 2026-12-25 under `-c` on GNU bash 5.3.20, each row followed by
// `echo st=$?`, K being `/bin/sh -c 'kill -USR1 $$'`. Every row is what bash
// wrote, PIDs aside. Before this change, this shell named the parentheses on
// every row.
func TestAnAndOrTailAfterAStatementInParenthesesIsNotExecd(t *testing.T) {
	const k = `/bin/sh -c 'kill -USR1 $$'`
	usr1 := "User defined signal 1"
	if runtime.GOOS == "darwin" {
		usr1 += ": " + strconv.Itoa(int(syscall.SIGUSR1))
	}
	notice := func(line int, command string) string {
		return fmt.Sprintf("bash: line %d: PID %-27s%s\n", line, usr1, command)
	}
	pids := regexp.MustCompile(`(?m)^(bash: line [0-9]+: ) *[0-9]+ `)
	for _, c := range []struct{ name, script, errs string }{
		{"an and-or list alone", `( true && K )`, notice(1, "( true && "+k+" )")},
		{"an and-or list after a statement", `( :; true && K )`, notice(1, k)},
		{"a program after a statement", `( :; K )`, notice(1, "( :; "+k+" )")},
		{"an and-or list after a statement on a line of its own", "( :\ntrue && K )", notice(2, k)},
		{"a longer and-or list after a statement", `( :; true || false && K )`, notice(1, k)},
		{"a statement after an and-or list", `( true && :; K )`, notice(1, "( true && :; "+k+" )")},
		{"as a pipeline's last element", `: | ( :; true && K )`, notice(1, k)},
	} {
		t.Run(c.name, func(t *testing.T) {
			script := strings.ReplaceAll(c.script, "K", k) + "; echo st=$?"
			ws, out, errs := runInAGroup(t, "bash", script)
			if ws.Signaled() || ws.ExitStatus() != 0 {
				t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
			}
			if want := "st=" + strconv.Itoa(128+int(syscall.SIGUSR1)) + "\n"; out != want {
				t.Errorf("wrote %q, want %q (stderr %q)", out, want, errs)
			}
			if got := pids.ReplaceAllString(errs, "${1}PID "); got != c.errs {
				t.Errorf("wrote\n%s\nwant\n%s", got, c.errs)
			}
		})
	}
}
