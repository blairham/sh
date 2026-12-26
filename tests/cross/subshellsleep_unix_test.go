// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cross_test

import (
	"os/exec"
	"strings"
	"testing"
)

// A `( … )` or `$( … )` the shell runs in its own process, whose builtin
// `sleep` a trapped signal from another process interrupts, read through each
// preset: interp.Semantics.SubshellEndsWhereAnArrivalInterruptsItsSleep
// (#7770).
//
// In ksh93 the subshell ends there, as a command killed by the signal, and
// the handler runs once the command holding it is over. Measured 2026-12-26
// under `-c` with ksh93u+ 2012-08-01, bash 5.3.20, zsh 5.9.3 and dash, five
// runs each, and BusyBox ash 1.37.0 in
// alpine@sha256:28bd5fe8b56d1bd048e5babf5b10710ebe0bae67db86916198a6eec434943f8b,
// three runs each, with `/bin/true` as the program; every run the same.
//
// The sender is the script's own background job, which waits for the body to
// open a fifo on descriptor 3 and then lets 0.1 s pass before `kill`, so the
// signal lands well inside the one-second `sleep`. The rows were measured
// with a two-second `sleep` and no pause in every column, and ksh93 and bash
// gave the same answers in this exact shape, five runs each. Descriptor 3 because a
// redirection of standard output forks the substitution in ksh93: see
// TestASubstitutionForksWhereItsBodyRedirectsItsOutput. The other columns
// have no builtin `sleep` and run the subshell in a child, so only the first
// two rows are run there.
func TestASubshellEndsWhereAnArrivalInterruptsItsSleep(t *testing.T) {
	p, err := exec.LookPath("true")
	if err != nil {
		t.Skipf("no true program: %v", err)
	}
	k, err := exec.LookPath("kill")
	if err != nil {
		t.Skipf("no kill program: %v", err)
	}
	s, err := exec.LookPath("sleep")
	if err != nil {
		t.Skipf("no sleep program: %v", err)
	}
	const after = `; wait; echo after`
	for _, c := range []struct {
		src string
		// ksh is ksh93's answer; others every other column's, and empty
		// where the row is run in ksh alone.
		ksh, zsh, others string
	}{
		// The rest of the body does not run, and the handler waits for
		// the command.
		{
			`echo Y "$(: 3>q; sleep 1; echo rest)"`,
			"Y T after", "T Y rest after", "Y rest T after",
		},
		// Parentheses end as killed: 256 plus the signal's number, which
		// is not the same number on every platform.
		{
			`(: 3>q; sleep 1; echo rest); echo "st $(($? > 256))"`,
			"T st 1 after", "rest T st 0 after", "rest T st 0 after",
		},
		// The pair for the next test: the same `sleep` with its standard
		// output redirected runs on, and with its standard error does not.
		{`echo Y "$(: 3>q; sleep 1 >/dev/null; echo rest)"`, "T Y rest after", "", ""},
		{`echo Y "$(: 3>q; sleep 1 2>/dev/null; echo rest)"`, "Y T after", "", ""},
		// A body that started a child takes it as any process's arrival.
		{`echo Y "$(P; : 3>q; sleep 1; echo rest)"`, "T Y rest after", "", ""},
	} {
		wants := map[string]string{"ksh": c.ksh}
		if c.others != "" {
			wants["zsh"] = c.zsh
			for _, d := range []string{"bash", "dash", "ash"} {
				wants[d] = c.others
			}
		}
		for dialect, want := range wants {
			t.Run(dialect+"/"+c.src, func(t *testing.T) {
				// Each row waits out a second of `sleep` in the columns
				// that do not end it, so they run side by side, each with
				// a fifo of its own.
				t.Parallel()
				src := `cd '` + t.TempDir() + `' || exit 9; trap 'echo T' USR1; mkfifo q; ` +
					`(read x <q; ` + s + ` 0.1; ` + k + ` -USR1 $$) & ` +
					strings.ReplaceAll(c.src, "P", p) + after
				ws, out, errs := runInAGroup(t, dialect, src)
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

// A `$( … )` the shell runs in its own process, whose body redirects its own
// standard output and then sends the shell a trapped signal, read through
// each preset: interp.Semantics.SubstitutionForksWhereItsBodyRedirectsItsOutput
// (#7770).
//
// In ksh93 the redirection forks the substitution: its own `kill $$` no
// longer ends it, and the handler runs as it ends. Measured 2026-12-26 under
// `-c` with ksh93u+ 2012-08-01, bash 5.3.20, zsh 5.9.3 and dash, and BusyBox
// ash 1.37.0 in the image above, five runs each and the same every time.
// Every signal is the body's own `kill $$`, so nothing here waits on a clock.
func TestASubstitutionForksWhereItsBodyRedirectsItsOutput(t *testing.T) {
	p, err := exec.LookPath("true")
	if err != nil {
		t.Skipf("no true program: %v", err)
	}
	const (
		trap  = `trap 'echo T' USR1; `
		after = `; echo after`
	)
	for _, c := range []struct {
		src string
		// ksh is ksh93's answer, zsh zsh's, and others every other column's.
		ksh, zsh, others string
	}{
		// The pair the rule is keyed on: standard output against standard
		// error.
		{
			`echo Y "$(echo hi >/dev/null; kill -USR1 $$; echo rest)"`,
			"T Y rest after", "T Y rest after", "Y rest T after",
		},
		{
			`echo Y "$(echo hi 2>/dev/null; kill -USR1 $$; echo rest)"`,
			"Y hi T after", "T Y hi rest after", "Y hi rest T after",
		},
		// A redirection in a subshell inside the body is not the body's.
		{
			`echo Y "$( (echo hi >/dev/null); kill -USR1 $$; echo rest)"`,
			"Y T after", "T Y rest after", "Y rest T after",
		},
		// Nor does it fork parentheses.
		{
			`(echo hi >/dev/null; kill -USR1 $$; echo in); echo "st $(($? > 256))"`,
			"T st 1 after", "in T st 0 after", "in T st 0 after",
		},
		// `exec` redirects the rest of the body. Its `rest` goes to the
		// null device in every column; the order is what moves.
		{
			`echo Y "$(exec >/dev/null; kill -USR1 $$; echo rest)"`,
			"T Y after", "T Y after", "Y T after",
		},
		// Forked before its first child, nothing is lost to a later one;
		// a redirection after a child forks nothing, and the later program
		// loses the arrival as it would with none.
		{
			`echo Y "$(echo hi >/dev/null; P; kill -USR1 $$; P)"`,
			"T Y after", "T Y after", "Y T after",
		},
		{
			`echo Y "$(P; kill -USR1 $$; echo hi >/dev/null; P)"`,
			"Y after", "T Y after", "Y T after",
		},
	} {
		src := trap + strings.ReplaceAll(c.src, "P", p) + after
		wants := map[string]string{"ksh": c.ksh, "zsh": c.zsh}
		for _, d := range []string{"bash", "dash", "ash"} {
			wants[d] = c.others
		}
		for dialect, want := range wants {
			t.Run(dialect+"/"+c.src, func(t *testing.T) {
				ws, out, errs := runInAGroup(t, dialect, src)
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
