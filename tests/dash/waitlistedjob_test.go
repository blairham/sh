// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package dash_test

import "testing"

// **The route that reported a finished job decides whether its pid still
// answers `wait`, and in dash a listing is the route that forgets** — see
// interp.Semantics.WaitRemembersAListedJob (#7680). The pair holds the job and
// the fact that it was reported, and changes only what reported it: a `wait
// %1` leaves the pid answering 3, a `jobs` listing leaves it not a child.
// Measured 2026-12-25 under `-c` on /bin/dash, and the same in BusyBox ash
// 1.37.0. The listing is repeated until it reports the job as done, rather
// than timed.
func TestAListedJobsPidIsNotAChild(t *testing.T) {
	out, _ := runDash(t, t.TempDir(), `(exit 3) & p=$!
wait %1; wait $p; echo "after a wait=$?"
(exit 3) & p=$!
until jobs >"$PWD/listing" && /usr/bin/grep -q Done "$PWD/listing"; do :; done
wait $p 2>/dev/null; echo "after a listing=$?"`)
	if want := "after a wait=3\nafter a listing=127\n"; out != want {
		t.Errorf("got %q, want %q", out, want)
	}
}
