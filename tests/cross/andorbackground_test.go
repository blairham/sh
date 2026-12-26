// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// In zsh an `&` ending an and-or list makes a job of the last pipeline
// alone: the commands before it run in the shell itself, so what they set
// stays set, an EXIT trap they set is the shell's, and a list that stops short
// starts no job and leaves its own status. bash, ksh93 and dash make the whole
// list the job.
//
// Measured 2026-12-25 under `-c` on zsh 5.9.3, bash 5.3.20, ksh93u+ and dash
// (#7531). See interp.Semantics.AmpersandBindsToTheLastPipeline.
func TestAnAmpersandBindsToTheLastPipelineInOneDialect(t *testing.T) {
	const set = "x=0; x=1 && : & wait; echo x=$x"
	for _, tc := range []struct {
		dialect, src, want string
	}{
		{"zsh", set, "x=1\n"},
		{"zsh", "x=0; x=1 && x=2 && : & wait; echo x=$x", "x=2\n"},
		{"zsh", "x=0; { x=1; false; } || : & wait; echo x=$x", "x=1\n"},
		{"zsh", "x=0; x=1 && : | : & wait; echo x=$x", "x=1\n"},
		{"zsh", "x=0; x=1 && : &! wait; echo x=$x", "x=1\n"},
		{"zsh", `trap "echo X" EXIT && echo in & wait; echo out`, "in\nout\nX\n"},
		{"zsh", "false && /bin/echo no & echo st=$? bang=$!", "st=1 bang=0\n"},
		{"zsh", "true || /bin/echo no & echo st=$? bang=$!", "st=0 bang=0\n"},
		{"zsh", "x=1 && /bin/echo job & wait; echo st=$?", "job\nst=0\n"},
		// The pair: the same list in braces is one command, which is the
		// job whole.
		{"zsh", "x=0; { x=1 && :; } & wait; echo x=$x", "x=0\n"},
		{"zsh", "x=0; { x=1; } & wait; echo x=$x", "x=0\n"},
		// And the shells that make the whole list the job.
		{"bash", set, "x=0\n"},
		{"ksh", set, "x=0\n"},
		{"dash", set, "x=0\n"},
		{"bash", "false && /bin/echo no & echo st=$?", "st=0\n"},
		{"dash", `trap "echo X" EXIT && echo in & wait; echo out`, "in\nX\nout\n"},
	} {
		t.Run(tc.dialect+"/"+tc.src, func(t *testing.T) {
			out, _, err := presets[tc.dialect].Combined(t,
				dialecttest.Base{Dir: t.TempDir(), Route: interp.RouteCommandString}, tc.src+"\n")
			if err != nil {
				t.Fatal(err)
			}
			if out != tc.want {
				t.Errorf("answered %q, want %q", out, tc.want)
			}
		})
	}
}

// What the job of such a list is listed as: its last pipeline, not the list.
func TestTheJobOfAListBoundAtItsLastPipelineListsThatPipeline(t *testing.T) {
	out, _, err := presets["zsh"].Combined(t,
		dialecttest.Base{Dir: t.TempDir(), Route: interp.RouteCommandString},
		"x=1 && /bin/sleep 0.3 & jobs; wait\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := "[1]  + running    /bin/sleep 0.3\n"; out != want {
		t.Errorf("answered %q, want %q", out, want)
	}
}

// In bash 5.3 a `&` job whose body is a bare and-or list runs no EXIT trap set
// in the job's own process, however the list ends, `exit` included; ksh93,
// dash and ash run it. The bare list decides: the same list in braces, a lone
// command, a `!` pipeline or a pipeline in its place runs the trap in bash too,
// and so does a `( … )` or pipeline element inside the list, a process of its
// own.
//
// Measured 2026-12-25 under `-c` on bash 5.3.20, ksh93u+, dash and BusyBox ash
// in the pinned alpine image (#7699). See
// interp.Semantics.BackgroundAndOrListSkipsItsExitTrap.
func TestABackgroundAndOrListsExitTrapInOneDialect(t *testing.T) {
	const list = `trap "echo X" EXIT && echo in & wait; echo out`
	for _, tc := range []struct {
		dialect, src, want string
	}{
		{"bash", list, "in\nout\n"},
		{"bash", `trap "echo X" EXIT || echo in & wait; echo out`, "out\n"},
		{"bash", `true && trap "echo X" EXIT & wait; echo out`, "out\n"},
		{"bash", `{ trap "echo X" EXIT; } && echo in & wait; echo out`, "in\nout\n"},
		{"bash", `f() { trap "echo X" EXIT; }; true && f & wait; echo out`, "out\n"},
		{"bash", `trap "echo X" EXIT && exit 3 & wait; echo out`, "out\n"},
		// The pair: the same list in braces is one command, and runs it.
		{"bash", `{ trap "echo X" EXIT && echo in; } & wait; echo out`, "in\nX\nout\n"},
		{"bash", `! trap "echo X" EXIT & wait; echo out`, "X\nout\n"},
		{"bash", `trap "echo X" EXIT | /bin/cat & wait; echo out`, "X\nout\n"},
		{"bash", `trap "echo X" EXIT & wait; echo out`, "X\nout\n"},
		// A process of its own inside the list runs its own.
		{"bash", `true && trap "echo X" EXIT | /bin/cat & wait; echo out`, "X\nout\n"},
		{"bash", `true && ( trap "echo X" EXIT; echo in ) & wait; echo out`, "in\nX\nout\n"},
		// And the shells that run it.
		{"ksh", list, "in\nX\nout\n"},
		{"ksh", `trap "echo X" EXIT && exit 3 & wait; echo out`, "X\nout\n"},
		{"dash", list, "in\nX\nout\n"},
		{"ash", list, "in\nX\nout\n"},
	} {
		t.Run(tc.dialect+"/"+tc.src, func(t *testing.T) {
			out, _, err := presets[tc.dialect].Combined(t,
				dialecttest.Base{Dir: t.TempDir(), Route: interp.RouteCommandString}, tc.src+"\n")
			if err != nil {
				t.Fatal(err)
			}
			if out != tc.want {
				t.Errorf("answered %q, want %q", out, tc.want)
			}
		})
	}
}
