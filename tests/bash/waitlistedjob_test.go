// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"strings"
	"testing"
)

// listUntilFinished lists the jobs until a listing reports the job as
// finished, which is the listing that lets it go. A loop rather than a timer:
// every `jobs` before the job ends lists it as running and keeps it, and the
// `grep` after each one is the foreground reap that lets the shell notice the
// end.
//
// The deadline only matters when something is broken: a passing run leaves at
// the first listing that reports the end. A listing that let the job go
// without reporting it once made this loop spin until the package timed out
// (#7919), so it now gives up after a minute and says so, and the test fails
// on that output instead.
const listUntilFinished = `until jobs >"$PWD/listing" && /usr/bin/grep -q -E 'Exit|Done' "$PWD/listing"; do
	if [ "$SECONDS" -ge 60 ]; then echo "no listing reported the job as finished"; break; fi
done
`

// **A `wait` naming a job a `jobs` listing already reported answers the job's
// status, in bash** — see interp.Semantics.WaitRemembersAListedJob (#7680).
// Measured 2026-12-25 under `-c` on GNU bash 5.3.20 and /bin/bash 3.2.57:
// `/usr/bin/false & p=$!; /bin/sleep 0.3; jobs; wait $p` answers 1, and a
// second `wait $p` answers 1 again; a job started after the listing changes
// neither. Before this change, this shell said the pid was not a child and
// answered 127.
func TestWaitAnswersAJobAListingReported(t *testing.T) {
	out, st := runBash(t, t.TempDir(), `(exit 3) & p=$!
`+listUntilFinished+`wait $p; echo "listed=$?"
wait $p; echo "again=$?"
/usr/bin/false & q=$!
`+strings.ReplaceAll(listUntilFinished, "listing", "listing2")+`/usr/bin/true & wait $q; echo "with a new job=$?"`)
	if want := "listed=3\nagain=3\nwith a new job=1\n"; out != want || st != 0 {
		t.Errorf("got %q (status %d), want %q", out, st, want)
	}
}
