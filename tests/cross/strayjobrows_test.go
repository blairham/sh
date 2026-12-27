// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"regexp"
	"testing"
)

// TestAnElementAForegroundPipelineLeavesRunningIsAJobRow: in ksh93 each
// element a foreground pipeline leaves running is a child the shell knows
// as a job. A listing shows it as `Running <command unknown>`, numbered in
// turn with the jobs `&` starts. No job spec reaches it, `$!` is not its,
// and once it has ended it leaves the table the way an unreported `&` job
// does there: through a listing, or at the next program the shell waits for.
// bash waits for every element, so it has nothing to list. See
// interp.Semantics.PipelineEndsWithItsLastElement (#7235).
//
// Measured 2026-12-26 from -c on ksh93u+ 2012-08-01, three runs a row, every
// run the same. The first element is outlivesTheLast, which ends only once
// the shell has created `go`.
func TestAnElementAForegroundPipelineLeavesRunningIsAJobRow(t *testing.T) {
	t.Parallel()
	const (
		running = "  Running                 <command unknown>\n"
		row     = "[1] +" + running
		two     = "[2] +" + running + "[1] -" + running
	)
	for _, r := range []struct{ name, dialect, src, want string }{
		{
			"listed while it runs", "ksh",
			outlivesTheLast + ` | :; jobs; : >go; wait; echo end`,
			row + "first\nend\n",
		},
		{
			"one row for each element left", "ksh",
			outlivesTheLast + ` | ` + outlivesTheLast + ` | :; jobs; : >go; wait; echo end`,
			two + "first\nfirst\nend\n",
		},
		{
			"numbered before the next & job", "ksh",
			outlivesTheLast + ` | :; : & jobs; : >go; wait; echo end`,
			two + "first\nend\n",
		},
		{
			"no job spec reaches it", "ksh",
			outlivesTheLast + ` | :; jobs %1; echo "j=$?"; jobs %+; echo "j=$?"; : >go; wait`,
			"ksh: jobs: no such job\nj=1\nksh: jobs: no such job\nj=1\nfirst\n",
		},
		{
			"wait %1 does not wait for it", "ksh",
			outlivesTheLast + ` | :; wait %1; echo "w=$?"; : >go; wait`,
			"w=0\nfirst\n",
		},
		{
			"$! is not its", "ksh",
			outlivesTheLast + ` | :; echo "[$!]"; : >go; wait`,
			"[]\nfirst\n",
		},
		{
			"a bare wait waits and leaves it for one listing", "ksh",
			outlivesTheLast + ` | :; : >go; wait; jobs; jobs; echo end`,
			"first\n" + row + "end\n",
		},
		{
			"a program waited for lets it go", "ksh",
			outlivesTheLast + ` | :; : >go; wait; /usr/bin/true; jobs; echo end`,
			"first\nend\n",
		},
		{
			"bash waits, and lists nothing", "bash",
			`{ /bin/sleep 0.2; echo first >&2; } | :; jobs; echo end`,
			"first\nend\n",
		},
	} {
		t.Run(r.name, func(t *testing.T) {
			t.Parallel()
			got := runToAFile(t, presets[r.dialect], r.src)
			if got != r.want {
				t.Errorf("got %q, want %q", got, r.want)
			}
		})
	}
}

// TestAnElementLeftRunningListsItsProcessID: `jobs -l` and `jobs -p` write
// the row with a number, as for any job. Measured with the rows above:
// one line each.
func TestAnElementLeftRunningListsItsProcessID(t *testing.T) {
	t.Parallel()
	long := regexp.MustCompile(`^\[1\] \+ [0-9]+\t Running {17}<command unknown>\nfirst\n$`)
	got := runToAFile(t, presets["ksh"], outlivesTheLast+` | :; jobs -l; : >go; wait`)
	if !long.MatchString(got) {
		t.Errorf("jobs -l: got %q", got)
	}
	ids := regexp.MustCompile(`^[0-9]+\nfirst\n$`)
	got = runToAFile(t, presets["ksh"], outlivesTheLast+` | :; jobs -p; : >go; wait`)
	if !ids.MatchString(got) {
		t.Errorf("jobs -p: got %q", got)
	}
}
