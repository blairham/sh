// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cross_test

import (
	"os/exec"
	"strings"
	"testing"
)

// A `( … )` or `$( … )` the shell runs in its own process, whose body has
// started a child, taking a trapped signal it sends the shell, read through
// each preset: interp.Semantics.SubshellThatStartedAChildKeepsOnlyItsLastArrival
// (#7225).
//
// In ksh93 the body's first child — a program, a pipeline, a background job —
// decides: after it, the body's own `kill $$` no longer ends it, the handler
// runs as one for a signal from another process does, and the arrival is lost
// to a later child or subshell, or to a later arrival, unless the child was a
// background job. Measured 2026-12-26 under `-c` with ksh93u+ 2012-08-01, bash
// 5.3.20, zsh 5.9.3 and dash, and BusyBox ash 1.37.0 in
// alpine@sha256:28bd5fe8b56d1bd048e5babf5b10710ebe0bae67db86916198a6eec434943f8b
// with `/bin/true` as the program. Every row was run in every shell, and the
// wanted output is what each one wrote.
//
// Every signal is the body's own `kill $$`, so nothing here waits on a clock
// or on another process. Each row sends a second USR1 once the command is
// over, so a lost handler is shown to leave the trap set.
func TestASubshellThatStartedAChildKeepsOnlyItsLastArrival(t *testing.T) {
	p, err := exec.LookPath("true")
	if err != nil {
		t.Skipf("no true program: %v", err)
	}
	const (
		trap  = `trap 'echo T' USR1; trap 'echo T2' USR2; false; `
		again = `; kill -USR1 $$; echo after`
	)
	for _, c := range []struct {
		src string
		// ksh is ksh93's answer, zsh zsh's, and others every other column's.
		ksh, zsh, others string
	}{
		// The pair the rule is keyed on: the same arrival and the same child
		// after it, with and without a child before it.
		{
			`echo Y "$(kill -USR1 $$; P)"`,
			"Y T T after", "T Y T after", "Y T T after",
		},
		{
			`echo Y "$(P; kill -USR1 $$; P)"`,
			"Y T after", "T Y T after", "Y T T after",
		},
		// The body runs on, and the handler runs as the substitution ends.
		{
			`echo Y "$(P; kill -USR1 $$; echo hi)"`,
			"T Y hi T after", "T Y hi T after", "Y hi T T after",
		},
		// A subshell after it loses it too; a group does not.
		{
			`echo Y "$(P; kill -USR1 $$; (:))"`,
			"Y T after", "T Y T after", "Y T T after",
		},
		{
			`echo Y "$(P; kill -USR1 $$; { :; })"`,
			"T Y T after", "T Y T after", "Y T T after",
		},
		// A pipeline is a child; a program inside a subshell is not the
		// body's.
		{
			`echo Y "$(: | :; kill -USR1 $$; P)"`,
			"Y T after", "T Y T after", "Y T T after",
		},
		{
			`echo Y "$( (P); kill -USR1 $$; P)"`,
			"Y T T after", "T Y T after", "Y T T after",
		},
		// After a background job nothing is lost.
		{
			`echo Y "$(P & wait; kill -USR1 $$; P)"`,
			"T Y T after", "T Y T after", "Y T T after",
		},
		// A later arrival loses the earlier one. zsh's own order for two
		// arrivals, `T2 T`, is a question of its own and is left out.
		{
			`echo Y "$(P; kill -USR1 $$; kill -USR2 $$; :)"`,
			"T2 Y T after", "", "Y T T2 T after",
		},
		// The same in parentheses, against the ones that started no child.
		// `st` is 1 where they ended killed, at 256 plus the signal's
		// number, which is not the same number on every platform.
		{
			`(P; kill -USR1 $$; echo in); echo "st $(($? > 256))"`,
			"in T st 0 T after", "in T st 0 T after", "in T st 0 T after",
		},
		{
			`(P; kill -USR1 $$; echo in; (:); echo in2); echo "st $(($? > 256))"`,
			"in in2 st 0 T after", "in in2 T st 0 T after", "in in2 T st 0 T after",
		},
		{
			`(kill -USR1 $$; echo in); echo "st $(($? > 256))"`,
			"T st 1 T after", "in T st 0 T after", "in T st 0 T after",
		},
	} {
		src := trap + strings.ReplaceAll(c.src, "P", p) + again
		wants := map[string]string{"ksh": c.ksh}
		if c.zsh != "" {
			wants["zsh"] = c.zsh
		}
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
