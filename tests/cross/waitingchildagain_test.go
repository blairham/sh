// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// Several children that end while `CHLD` is already waiting, and how often
// each dialect then runs its handler — interp.Semantics'
// WaitingChildConditionArrivingAgainRunsOnce (#7242).
//
// Measured 2026-12-25 under `-c`, each shell in a process group of its own,
// `trap 'echo C' CHLD` in front of each row:
//
//	                          dash, BusyBox ash 1.37.0   bash 5.3.20   ksh93u+, zsh 5.9.3
//	two-element pipeline      C after                    C C after     after
//	two commands, two lines   C C after                  C C after     after
//
// The second row is the control: a turn between the two children makes them
// two wherever a foreground child counts, so what the first row measures is
// the waiting and not the number of children. ksh93 and zsh count no
// foreground child at all (ChildConditionCountsEveryReapedChild).
func TestAChildConditionArrivingAgainWhileItWaitsRunsInEachDialectsWay(t *testing.T) {
	const none, once, twice = "after\n", "C\nafter\n", "C\nC\nafter\n"
	for _, row := range []struct {
		name, src string
		want      map[string]string
	}{
		{
			"one pipeline",
			"trap 'echo C' CHLD\n/bin/echo x | /bin/cat >/dev/null\necho after\n",
			map[string]string{"bash": twice, "dash": once, "ash": once, "ksh": none, "zsh": none},
		},
		{
			"a turn between",
			"trap 'echo C' CHLD\n/bin/echo x >/dev/null\n/bin/echo y >/dev/null\necho after\n",
			map[string]string{"bash": twice, "dash": twice, "ash": twice, "ksh": none, "zsh": none},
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
