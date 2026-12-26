// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"strings"
	"testing"
)

// When the handler of a trapped signal that another process sends while a
// command substitution runs runs, in each dialect —
// interp.Semantics.HandlersRunAsASubstitutionEnds (#7175). Every row is the
// script below run verbatim from -c on 2026-10-31, three runs a row with one
// answer, and the wanted output is what the real shell printed: zsh 5.9.2,
// ksh93u+ 2012-08-01, bash 5.3.20 and 3.2.57, dash 0.5.12, and BusyBox ash
// 1.37.0 in the pinned alpine image.
//
// The signal comes from the script's background job, which is another process
// in every one of them, while the first substitution waits on p; the job then
// lets it go on. The substitution after it writes `E` as it is expanded, so
// `T` before `E` says the handler ran as the one the signal landed in ended.
// That one ends at 3, after an `$(exit 4)` that follows `false`, so `$?` in
// the handler says whose status it was shown: the substitution's in ksh93,
// the one from before it — 4, not the statement's 1 — in zsh, and the
// command's in the columns that wait for it.
const signalLandsInASubstitution = `mkfifo p q; trap 'echo "T st=$?"' INT; ` +
	`(read y <q; kill -INT $$; echo >p) & ` +
	`false; echo Y "$(exit 4)" "$(echo >q; read z <p; exit 3)" "$(echo E >&2)"; echo "after st=$?"; wait`

func TestAHandlerRunsAsASubstitutionEndsWhereTheShellsRunIt(t *testing.T) {
	t.Parallel()
	const afterTheCommand = "E\nY   \nT st=0\nafter st=0\n"
	for _, r := range []struct{ dialect, want string }{
		{"zsh", "T st=4\nE\nY   \nafter st=0\n"},
		{"ksh", "T st=3\nE\nY   \nafter st=0\n"},
		{"bash", afterTheCommand},
		{"dash", afterTheCommand},
		{"ash", afterTheCommand},
	} {
		t.Run(r.dialect, func(t *testing.T) {
			t.Parallel()
			if got := runReleasingFifos(t, presets[r.dialect], signalLandsInASubstitution); got != r.want {
				t.Errorf("got %q, want %q", got, r.want)
			}
		})
	}
}

// Whether that handler runs while the substitution's body is still running,
// in each dialect — interp.Semantics.HandlersRunWhileASubstitutionsBodyRuns
// (#7224). Every row was run from -c on 2026-12-26, and the wanted output is
// what the real shell printed: zsh 5.9.3, ksh93u+ 2012-08-01, bash 5.3.20 and
// dash. BusyBox ash 1.37.0, in the pinned alpine image, answered the first two
// rows as bash and dash do, with the body's line on stderr.
//
// The background job sends the signal once the body has written to q, and
// lets the body go on. The body then waits up to a second for the file the
// handler creates, and says whether it saw it: `i=1` says the handler ran
// while the body ran. Here the arrival is recorded before the job writes to p,
// so the first look finds the file and nothing waits on a clock.
func TestAHandlerRunsWhileASubstitutionsBodyRunsWhereTheShellsRunIt(t *testing.T) {
	t.Parallel()
	const (
		head = `mkfifo p q; trap 'echo T$?; : >done' USR1; ` +
			`(read y <q; kill -USR1 $$; echo >p) & false; `
		body = `echo >q; read z <p; i=0; ` +
			`until [ -e done ] || [ $i -ge 50 ]; do sleep 0.02; i=$((i+1)); done; echo i=$((i<50))`
		tail = `; wait; echo after`
	)
	for _, c := range []struct {
		src string
		// others is bash's, dash's and ash's answer.
		zsh, ksh, others string
	}{
		{
			head + `echo Y "$(` + body + `)"` + tail,
			"T1 Y i=1 after", "T0 Y i=0 after", "Y i=0 T0 after",
		},
		{
			head + `x=$(` + body + `); echo Y $x` + tail,
			"T1 Y i=1 after", "T0 Y i=0 after", "T0 Y i=0 after",
		},
		// The `$?` zsh's handler sees is the one from before the
		// substitution, which an earlier one in the same command set.
		{
			head + `echo Y "$(exit 4)" "$(` + body + `)"` + tail,
			"T4 Y i=1 after", "T0 Y i=0 after", "Y i=0 T0 after",
		},
	} {
		wants := map[string]string{"zsh": c.zsh, "ksh": c.ksh}
		for _, d := range []string{"bash", "dash", "ash"} {
			wants[d] = c.others
		}
		for dialect, want := range wants {
			t.Run(dialect+"/"+c.src, func(t *testing.T) {
				t.Parallel()
				got := strings.Join(strings.Fields(runReleasingFifos(t, presets[dialect], c.src)), " ")
				if got != want {
					t.Errorf("got %q, want %q", got, want)
				}
			})
		}
	}
}
