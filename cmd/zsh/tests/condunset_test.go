// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package tests_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// **A name `set -u` refuses inside `[[ ]]` is one more operand that would not
// expand, and the condition finishes over it** — the door
// TestAConditionFinishesAfterAnOperandFailsToExpand grades for `${(P)…}`.
// Measured 2026-12-01 on zsh 5.9.2 (`/opt/homebrew/bin/zsh -f`, `env -i
// PATH=/usr/bin:/bin`, standard input on the null device): under `-c` the
// complaint is written and the shell ends with the condition's own status; a
// script file ends at 1. Ours ended at 1 on both routes (#7139). `${x?}` and a
// plain `echo $nosuch` are the controls, 1 on both routes before and after.
func TestAnUnsetOperandFinishesTheCondition(t *testing.T) {
	const refused = "nosuch: parameter not set"
	for _, c := range []struct {
		src       string
		cmd, file int
		out       string
	}{
		{`[[ -z $nosuch ]]`, 0, 1, refused},
		{`[[ -n $nosuch ]]`, 1, 1, refused},
		{`[[ $nosuch = "" ]]`, 0, 1, refused},
		{`[[ -n "" || -z $nosuch ]]`, 0, 1, refused},
		{`[[ -z $nosuch && -z "" ]]`, 1, 1, refused},
		{`[[ a$nosuch = a ]]`, 0, 1, refused},
		{`[[ -z $1 ]]`, 0, 1, "1: parameter not set"},
		{`if [[ -z $nosuch ]]; then echo RAN; fi`, 0, 1, refused},
		{`[[ -z ${x?} ]]`, 1, 1, "x: parameter not set"},
		{`echo $nosuch`, 1, 1, refused},
	} {
		src := "set -u; " + c.src + "; echo NEXT"
		check := func(how, out string, code, want int) {
			t.Helper()
			if code != want || !strings.Contains(out, c.out) || strings.Contains(out, "NEXT") || strings.Contains(out, "RAN") {
				t.Errorf("%s %s\n got %q at %d, want %q at %d", how, c.src, out, code, c.out, want)
			}
		}
		out, code := runFinishing(t, "zsh", "-fc", src)
		check("-c", out, code, c.cmd)
		f := filepath.Join(t.TempDir(), "s.zsh")
		if err := os.WriteFile(f, []byte(src+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, code = runFinishing(t, "zsh", "-f", f)
		check("file", out, code, c.file)
	}
}
