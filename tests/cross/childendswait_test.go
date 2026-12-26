// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"strconv"
	"syscall"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A trapped `CHLD` arriving while `wait` waits, and whether each dialect's
// wait comes back for it — interp.Semantics' ChildConditionEndsAWait (#7714).
//
// Measured 2026-12-26 under `-c`, each shell in a process group of its own,
// `trap 'echo C' CHLD` in front of each row, S1 and S6 being `/bin/sleep` 0.1
// and 0.6:
//
//	                                        dash      BusyBox ash 1.37.0  bash 5.3.20, ksh93u+, zsh 5.9.3
//	S1 & p=$!; S6 & q=$!; wait $q; echo $?  C 148     C 145               C C 0
//	S1 & p=$!; S6 & q=$!; wait $p; echo $?  C 0       C 145               C 0
//
// The two rows hold the arrival fixed and change only which job the wait is
// on: dash comes back only for a job still running, ash for the arrival.
func TestATrappedChildConditionEndsAWaitInEachDialectsWay(t *testing.T) {
	cut := strconv.Itoa(128 + int(syscall.SIGCHLD))
	const two = "trap 'echo C' CHLD\n/bin/sleep 0.1 & p=$!\n/bin/sleep 1 & q=$!\n"
	for _, row := range []struct {
		name, src string
		want      map[string]string
	}{
		{
			"the job still running",
			two + "wait $q; echo $?\nwait; echo $?\n",
			map[string]string{
				"bash": "C\nC\n0\n0\n", "ksh": "C\nC\n0\n0\n", "zsh": "C\nC\n0\n0\n",
				"dash": "C\n" + cut + "\nC\n0\n",
				"ash":  "C\n" + cut + "\nC\n" + cut + "\n",
			},
		},
		{
			"the job that ended",
			two + "wait $p; echo $?\nwait; echo $?\n",
			map[string]string{
				"bash": "C\n0\nC\n0\n", "ksh": "C\n0\nC\n0\n", "zsh": "C\n0\nC\n0\n",
				"dash": "C\n0\nC\n0\n",
				"ash":  "C\n" + cut + "\nC\n" + cut + "\n",
			},
		},
	} {
		for name, want := range row.want {
			t.Run(row.name+"/"+name, func(t *testing.T) {
				out, st, err := presets[name].Combined(t, dialecttest.Base{Dir: t.TempDir()}, row.src)
				if err != nil {
					t.Fatal(err)
				}
				if out != want || st != 0 {
					t.Errorf("got %q at %d, want %q at 0", out, st, want)
				}
			})
		}
	}
}
