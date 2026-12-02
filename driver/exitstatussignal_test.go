// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package driver_test

import (
	"syscall"
	"testing"
)

// **`exit 256+N` ends the shell by signal N in the dialect that reads it so**
// — Semantics.ExitPastTheByteDiesBySignal. Measured 2026-12-01 on ksh93u+
// 2012-08-01, each in a session of its own: `exit 271` dies of TERM, `exit
// 257` of HUP, and an EXIT trap's `exit 271` of TERM too; bash 5.3.20 exits 15
// and 1 (#7142). The rows past the table and the masked ones are the control:
// `exit 288` is 32 and `exit 300` is 44 in both, and a later `exit 0` in the
// EXIT trap leaves 0.
func TestAnExitPastTheByteDiesBySignal(t *testing.T) {
	dieRunningAsAShell()
	if testing.Short() {
		t.Skip("starts the shell as a process")
	}
	t.Setenv(dyingExitPastTheByte, "1")
	const name = "TestAnExitPastTheByteDiesBySignal"
	killedBy(t, name, "exit 271", syscall.SIGTERM)
	killedBy(t, name, "exit 257", syscall.SIGHUP)
	killedBy(t, name, `trap "exit 271" EXIT; true`, syscall.SIGTERM)
	// A subshell's 271 is a status the shell holds whole, so handing it to
	// `exit` is `exit 271`: ksh93u+ dies of TERM, measured 2026-12-02 three
	// times running (#7468). This row read 15 while the status was masked.
	killedBy(t, name, "(exit 271); exit $?", syscall.SIGTERM)
	for _, c := range []struct {
		src  string
		want int
	}{
		{"exit 288", 32},
		{"exit 300", 44},
		{`trap "exit 0" EXIT; exit 271`, 0},
	} {
		ws, out := waitStatusOfAShell(t, name, c.src)
		if ws.Signaled() || ws.ExitStatus() != c.want || out != "" {
			t.Errorf("%s: signaled=%v status=%d out=%q, want status %d and nothing written",
				c.src, ws.Signaled(), ws.ExitStatus(), out, c.want)
		}
	}
}
