// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// `$?` in a later word of a command, after a `$( … )` in an earlier one. dash
// and BusyBox ash read the status from before the command; bash, ksh93 and zsh
// read what the substitution left. The command's own status is the
// substitution's everywhere, and a command that finishes ends the hold.
//
// Measured 2026-12-25 under `-c`: dash 0.5.12 and BusyBox ash 1.37.0 against
// bash 5.3.20, bash 3.2.57, ksh93u+ and zsh 5.9.3 (#7573).
// Semantics.StatusSkipsTheCommandsOwnSubstitutions.
func TestStatusAfterASubstitutionInAnEarlierWord(t *testing.T) {
	for _, tc := range []struct {
		src       string
		held, own string
	}{
		{`false; echo $(exit 3) out=$?`, "out=1\n", "out=3\n"},
		{`echo $(exit 3) out=$?`, "out=0\n", "out=3\n"},
		{`false; echo "$(exit 3)$?"`, "1\n", "3\n"},
		{`false; echo $(exit 3) ` + "`exit 4`" + ` $?`, "1\n", "4\n"},
		{`false; x=$(exit 3) y=$?; echo $y`, "1\n", "3\n"},
		{`false; export z=$(exit 3) w=$?; echo $w`, "1\n", "3\n"},
		{`false; echo $(exit 3) >f$?; echo f*`, "f1\n", "f3\n"},
		{`false; for i in $(exit 3) $?; do echo $i; done`, "1\n", "3\n"},
		{`false; case $(exit 3) in *) echo $?;; esac`, "1\n", "3\n"},
		{`false; echo $(exit 3) $(echo $?)`, "1\n", "3\n"},
		{`false; f() { echo $?; }; f $(exit 3)`, "0\n", "3\n"},
		{`false; x=$(exit 3) eval 'echo $?'`, "1\n", "3\n"},
		// The controls: what the command itself ends with, and a command
		// that finishes, read the same everywhere.
		{`false; x=$(exit 3); echo $?`, "3\n", "3\n"},
		{`false; case $(exit 3) in *) true; echo $?;; esac`, "0\n", "0\n"},
		{`false; true $(exit 3) && echo $?`, "0\n", "0\n"},
		{`false; x=$(exit 3) echo $?`, "1\n", "1\n"},
	} {
		for dialect, want := range map[string]string{
			"dash": tc.held, "ash": tc.held,
			"bash": tc.own, "ksh": tc.own, "zsh": tc.own, "posix": tc.own,
		} {
			if dialect == "posix" && strings.Contains(tc.src, "x=$(exit 3) e") {
				// The posix preset refuses an assignment prefix on a
				// builtin, which is a question of its own.
				continue
			}
			t.Run(dialect+"/"+tc.src, func(t *testing.T) {
				out, _, err := presets[dialect].Combined(t, dialecttest.Base{Dir: t.TempDir()}, tc.src+"\n")
				if err != nil {
					t.Fatal(err)
				}
				if out != want {
					t.Errorf("answered %q, want %q", out, want)
				}
			})
		}
	}
}
