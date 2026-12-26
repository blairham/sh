// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import "testing"

// TestABackgroundedPipelinesJobIsItsLastElement: in ksh93 a backgrounded
// pipeline that is its job's whole body ends with its last element, as a
// foreground one does, and the job is that last element alone. A bare `wait`,
// `wait $!` and `wait %1` do not wait for the first element, and `kill %1`
// does not reach it. bash waits for every element. See
// interp.Semantics.PipelineEndsWithItsLastElement (#7235).
//
// The first element is outlivesTheLast, which ends only once the shell has
// created `go`. Measured 2026-12-26 from -c, three runs a row, ksh93u+
// 2012-08-01 and bash 5.3.20; the `kill %1` row ran with a 0.2 s pause before
// the kill, without which ksh93 sometimes kills before its first element has
// started, and a 0.5 s pause at the end, without which ksh93 exits before the
// element writes. This shell holds the `&` until the job's last element has
// started, and joins a left element when it ends, so neither pause is needed
// here.
func TestABackgroundedPipelinesJobIsItsLastElement(t *testing.T) {
	t.Parallel()
	for _, r := range []struct{ name, dialect, src, want string }{
		{
			"a bare wait", "ksh",
			outlivesTheLast + ` | : & wait; echo after; : >go`,
			"after\nfirst\n",
		},
		{
			"wait for $!", "ksh",
			outlivesTheLast + ` | : & wait $!; echo "w=$?"; : >go`,
			"w=0\nfirst\n",
		},
		{
			"wait for %1", "ksh",
			outlivesTheLast + ` | : & wait %1; echo "w=$?"; : >go`,
			"w=0\nfirst\n",
		},
		{
			"kill %1 reaches the last element", "ksh",
			outlivesTheLast + ` | /bin/sleep 5 & kill %1; wait; echo w; : >go`,
			"w\nfirst\n",
		},
		{
			"bash, a bare wait", "bash",
			outlivesTheLast + ` | : & wait; echo after; : >go`,
			"first\nafter\n",
		},
		{
			"bash, wait for $!", "bash",
			outlivesTheLast + ` | : & wait $!; echo "w=$?"; : >go`,
			"first\nw=0\n",
		},
	} {
		t.Run(r.name, func(t *testing.T) {
			t.Parallel()
			if got := runToAFile(t, presets[r.dialect], r.src); got != r.want {
				t.Errorf("got %q, want %q", got, r.want)
			}
		})
	}
}
