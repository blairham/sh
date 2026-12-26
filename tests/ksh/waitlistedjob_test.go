// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// **The route that reported a finished job decides whether its pid still
// answers `wait`, and in ksh93 a listing is the route that remembers** — see
// interp.Semantics.WaitRemembersAListedJob (#7680), the mirror of dash. The
// pair holds the job and the fact that it was reported, and changes only what
// reported it: after a `wait %1` the pid is not a child, and after a `jobs`
// listing it answers 3. The monitor is on because ksh93 drops a finished job
// before a listing can reach it otherwise. Measured 2026-12-25 under `-c` on
// ksh93u+ 2012-08-01, which writes these two lines. The listing is repeated
// until it reports the job as done, rather than timed.
func TestAListedJobsPidStillAnswersWait(t *testing.T) {
	out, _ := runKsh(t, t.TempDir(), `set -m
(exit 3) & p=$!
wait %1; wait $p 2>/dev/null; echo "after a wait=$?"
(exit 3) & p=$!
until jobs >"$PWD/listing" && /usr/bin/grep -q Done "$PWD/listing"; do :; done
wait $p; echo "after a listing=$?"`)
	if want := "after a wait=127\nafter a listing=3\n"; out != want {
		t.Errorf("got %q, want %q", out, want)
	}
}
