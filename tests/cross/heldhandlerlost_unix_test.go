// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cross_test

import (
	"strings"
	"testing"
)

// A handler held past a command substitution, for a trapped signal that
// substitution sent the shell, meeting another subshell before it runs, read
// through each preset: interp.Semantics.
// HandlerHeldPastASubstitutionIsLostToASubshell (#7225).
//
// ksh93 loses the handler when a later substitution with a body, or a `( … )`
// a compound's word held it for, begins first. bash, dash and BusyBox ash run
// it after the command. zsh runs it as the substitution ends. Measured
// 2026-12-25 under `-c` with ksh93u+ 2012-08-01, bash 5.3.20, zsh 5.9.3 and
// dash, and BusyBox ash 1.37.0 in
// alpine@sha256:28bd5fe8b56d1bd048e5babf5b10710ebe0bae67db86916198a6eec434943f8b.
// Every row was run in every shell, and the wanted output is what each one wrote.
//
// The signal is the substitution's own `kill $$`, so nothing here waits on a
// clock or on another process. Each row sends a second USR1 once the command
// is over, so a lost handler is shown to leave the trap set.
func TestAHandlerHeldPastASubstitutionIsLostWhereTheShellsLoseIt(t *testing.T) {
	const (
		trap  = `trap 'echo T' USR1; `
		k     = `$(kill -USR1 $$)`
		again = `; kill -USR1 $$; echo after`
	)
	for _, c := range []struct {
		src string
		// ksh is ksh93's answer, zsh zsh's, and others every other column's.
		ksh, zsh, others string
	}{
		// The pair the rule is keyed on: a later substitution with a body
		// loses it, and the same place holding `$((1))`, which runs nothing
		// in a subshell, does not.
		{
			trap + `echo Y "` + k + `" "$(:)"` + again,
			"Y T after", "T Y T after", "Y T T after",
		},
		{
			trap + `echo Y "` + k + `" $((1))` + again,
			"Y 1 T T after", "T Y 1 T after", "Y 1 T T after",
		},
		{
			trap + `x=` + k + ` y=` + "`:`" + again,
			"T after", "T T after", "T T after",
		},
		// A substitution with no body runs nothing to lose it to.
		{
			trap + `echo Y "` + k + `" "$( )"` + again,
			"Y T T after", "T Y T after", "Y T T after",
		},
		// One nested inside the substitution that sent the signal begins
		// before that one is over.
		{
			trap + `echo Y "$(kill -USR1 $$; echo "$(:)")"` + again,
			"Y T T after", "T Y T after", "Y T T after",
		},
		// The second substitution loses the first one's handler and holds
		// its own.
		{
			trap + `echo Y "` + k + `" "` + k + `"` + again,
			"Y T T after", "T T Y T after", "Y T T after",
		},
		// A `( … )` a compound's word held it for, against a `{ … }` there.
		{
			trap + `case ` + k + ` in *) (:); echo c2;; esac` + again,
			"c2 T after", "T c2 T after", "T c2 T after",
		},
		{
			trap + `case ` + k + ` in *) { :; }; echo c2;; esac` + again,
			"T c2 T after", "T c2 T after", "T c2 T after",
		},
	} {
		wants := map[string]string{"ksh": c.ksh, "zsh": c.zsh}
		for _, d := range []string{"bash", "dash", "ash"} {
			wants[d] = c.others
		}
		for dialect, want := range wants {
			t.Run(dialect+"/"+c.src, func(t *testing.T) {
				ws, out, errs := runInAGroup(t, dialect, c.src)
				if ws.Signaled() || ws.ExitStatus() != 0 {
					t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
				}
				if got := strings.Join(strings.Fields(out), " "); got != want {
					t.Errorf("wrote %q, want %q (stderr %q)", got, want, errs)
				}
			})
		}
	}
}
