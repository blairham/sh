// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// TestAHereStringLandsOnTheNumberInFrontOfIt — a here-string on 1 or 2 makes
// that stream readable and not writable, so a write to it fails; on any other
// number it lasts for the command alone and gives back what was there. bash
// 5.3.20 `-c`, measured 2026-12-28.
//
// The standard-error row grades the status alone: bash reports that write
// error only after the next command has run, which this shell does not do
// yet (#8084), and the row is about where the here-string landed.
func TestAHereStringLandsOnTheNumberInFrontOfIt(t *testing.T) {
	const writeErr = "bash: line 1: echo: write error: Bad file descriptor\n"
	const unchecked = "\x00"
	for _, c := range []struct{ name, src, out, errs string }{
		{"onto standard output", `echo hi 1<<<x; echo "a=$?"`, "a=1\n", writeErr},
		{"onto standard error", `echo err 2<<<x >&2; echo "b=$?"`, "b=1\n", unchecked},
		{
			"onto a number, for the command alone", `true 3<<<x; read -u 3 v; echo "c=$? v=$v"`,
			"c=1 v=\n", "bash: line 1: read: 3: invalid file descriptor: Bad file descriptor\n",
		},
		{
			"over a number exec holds", `exec 3<<<outer; read -u 3 v 3<<<inner; read -u 3 w; echo "d=$v/$w"`,
			"d=inner/outer\n", "",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, errs := runBashSplit(t, c.src+"\n")
			if out != c.out || (c.errs != unchecked && errs != c.errs) {
				t.Errorf("out %q err %q, want %q and %q", out, errs, c.out, c.errs)
			}
		})
	}
}
