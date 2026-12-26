// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cross_test

import (
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// A background body killed by TERM while it waits for a program runs its own
// EXIT trap before `wait` answers, in the dialects that run one on a death,
// and runs none in the rest (#7566).
//
// Measured 2026-12-25 under `-c`, each shell in a process group of its own,
// TERM sent to `$!` once the program had opened the fifo: bash 5.3.20, bash
// 3.2.57 and ksh93u+ write h before the status, zsh 5.9.3 and dash write no
// h. See interp/exittrapinabody.go.
func TestAKilledBodyRunsItsExitTrapWhereTheDialectDoes(t *testing.T) {
	const wait = `/bin/sh -c 'echo r > @fifo@; exec /bin/sleep 2'`
	const then = ` read x < @fifo@; kill -TERM $!; wait $!; echo st=$?`
	for _, c := range []struct {
		dialect, name, script, out string
	}{
		{"bash", "braces", `{ trap 'echo h' EXIT; ` + wait + `; echo after; } &` + then, "h\nst=143\n"},
		{"bash", "parentheses", `( trap 'echo h' EXIT; ` + wait + ` ) &` + then, "h\nst=143\n"},
		// The trap's own program is waited for: the death is set aside
		// while the trap runs.
		{
			"bash", "a program in the trap",
			`{ trap '/bin/sleep 0.1; echo h $?' EXIT; ` + wait + `; } &` + then, "h 0\nst=143\n",
		},
		{"ksh", "braces", `{ trap 'echo h' EXIT; ` + wait + `; echo after; } &` + then, "h\nst=271\n"},
		{"zsh", "braces", `{ trap 'echo h' EXIT; ` + wait + `; echo after; } &` + then, "st=143\n"},
		{"dash", "braces", `{ trap 'echo h' EXIT; ` + wait + `; echo after; } &` + then, "st=143\n"},
	} {
		t.Run(c.dialect+"/"+c.name, func(t *testing.T) {
			_, out, _ := runInAGroup(t, c.dialect, withAFifo(t, c.script))
			if out != c.out {
				t.Errorf("wrote %q, want %q", out, c.out)
			}
		})
	}
}

// A background body killed by TERM while it waits for a copy of its own — a
// pipeline, a `( … )`, a substitution — runs its EXIT trap too (#7676): at
// once, leaving the program running, except inside a `( … )` or `$( … )` in
// the dialect that holds a death to the end of one
// (SignalDeathWaitsForAnUnforkedSubshell), where the program and the
// subshell end first.
//
// Measured 2026-12-25 under `-c`, each shell in a process group of its own,
// with these scripts: bash 5.3.20 and ksh93u+ write what each row wants; zsh
// 5.9.3 and dash write no h. bash 3.2.57 holds the death for a substitution,
// which no dialect models. See interp/exittrapinabody.go.
//
// The program waits on the fifo rather than on a clock, so the order is the
// shell's alone. Where the trap runs at once, the program is let go only once
// `wait` has answered and is waited for after; where the death is held, it is
// let go first, since the body ends only after it.
func TestAKilledBodyRunsItsExitTrapInACopyItWaitsFor(t *testing.T) {
	const p = `/bin/sh -c 'echo r > @fifo@; read y < @fifo@; echo woke; echo d > @fifo@'`
	const atOnce = ` 3>&1 & read x < @fifo@; kill -TERM $!; wait $!; echo st=$?; echo go > @fifo@; read z < @fifo@`
	const held = ` 3>&1 & read x < @fifo@; kill -TERM $!; echo go > @fifo@; read z < @fifo@; wait $!; echo st=$?`
	body := func(b string) string { return `{ trap 'echo h' EXIT; ` + b + `; echo after; }` }
	term := int(syscall.SIGTERM)
	// The status `wait` reads for the job: 128 plus the signal, and 256 plus
	// it in the dialect that reads a death so (SignalDeathStatusIsTwoFiftySix).
	st, st256 := "st="+strconv.Itoa(128+term), "st="+strconv.Itoa(256+term)
	for _, c := range []struct {
		dialect, name, script, out string
	}{
		{"bash", "pipeline", body(p+` | cat`) + atOnce, "h\n" + st + "\nwoke\n"},
		{"bash", "the program last", body(`: | `+p) + atOnce, "h\n" + st + "\nwoke\n"},
		{"bash", "parentheses", body(`( `+p+` )`) + atOnce, "h\n" + st + "\nwoke\n"},
		{"bash", "substitution", body(`x=$(`+p+` >&3)`) + atOnce, "h\n" + st + "\nwoke\n"},
		{"bash", "pipeline in a substitution", body(`x=$(`+p+` | cat >&3)`) + atOnce, "h\n" + st + "\nwoke\n"},
		// The same constructs in the dialect that holds the death for a
		// subshell: the pipeline is not one.
		{"ksh", "pipeline", body(p+` | cat`) + atOnce, "h\n" + st256 + "\nwoke\n"},
		{"ksh", "parentheses", body(`( `+p+` )`) + held, "woke\nh\n" + st256 + "\n"},
		{"ksh", "substitution", body(`x=$(`+p+` >&3)`) + held, "woke\nh\n" + st256 + "\n"},
		{"ksh", "pipeline in a substitution", body(`x=$(`+p+` | cat >&3)`) + held, "woke\nh\n" + st256 + "\n"},
		{"zsh", "pipeline", body(p+` | cat`) + atOnce, st + "\nwoke\n"},
		{"dash", "pipeline", body(p+` | cat`) + atOnce, st + "\nwoke\n"},
	} {
		t.Run(c.dialect+"/"+c.name, func(t *testing.T) {
			_, out, _ := runInAGroup(t, c.dialect, withAFifo(t, c.script))
			if out != c.out {
				t.Errorf("wrote %q, want %q", out, c.out)
			}
		})
	}
}

// A background body killed while it waits shows its EXIT trap the status the
// interrupted command began with, as the shell at the top does for a death
// from outside, and not the 128 plus the signal its given-up wait came back
// with (#7694). A pipeline reads what
// Semantics.DeathDuringAPipelineShowsTheStatusBeforeIt says, a function call
// what Semantics.DeathInAFunctionEndsTheCallAsKilled says, and a `( … )`
// holding the death to its end what it left.
//
// Measured 2026-12-25 under `-c`, each shell in a process group of its own,
// with these scripts: bash 5.3.20 and ksh93u+ write what each row wants, and
// bash 3.2.57 what the bash rows want but for the pipeline, where it reads 0.
// The signal does not decide it: HUP, USR1 and ALRM read as TERM does. See
// Runner.takeTheBodysDeath.
func TestAKilledBodysExitTrapReadsTheStatusTheCommandBeganWith(t *testing.T) {
	const p = `/bin/sh -c 'echo r > @fifo@; read y < @fifo@; echo woke; echo d > @fifo@'`
	const atOnce = ` & read x < @fifo@; kill -%s $!; wait $!; echo st=$?; echo go > @fifo@; read z < @fifo@`
	const held = ` & read x < @fifo@; kill -%s $!; echo go > @fifo@; read z < @fifo@; wait $!; echo st=$?`
	body := func(b string) string { return `{ trap 'echo h $?' EXIT; ` + b + `; echo after; }` }
	term, hup := int(syscall.SIGTERM), int(syscall.SIGHUP)
	st, st256 := "st="+strconv.Itoa(128+term), "st="+strconv.Itoa(256+term)
	for _, c := range []struct {
		dialect, name, sig, script, then, out string
	}{
		{"bash", "a program", "TERM", body(`(exit 7); ` + p), atOnce, "h 7\n" + st + "\nwoke\n"},
		// The same program, after a different status: that status is what
		// decides the reading.
		{"bash", "a program after true", "TERM", body(`true; ` + p), atOnce, "h 0\n" + st + "\nwoke\n"},
		{"bash", "a program, by HUP", "HUP", body(`(exit 7); ` + p), atOnce, "h 7\nst=" + strconv.Itoa(128+hup) + "\nwoke\n"},
		// The command, not the statement: the `true` began this one.
		{"bash", "after &&", "TERM", body(`(exit 3); true && ` + p), atOnce, "h 0\n" + st + "\nwoke\n"},
		{"bash", "parentheses", "TERM", body(`(exit 3); ( ` + p + ` )`), atOnce, "h 3\n" + st + "\nwoke\n"},
		{"bash", "pipeline", "TERM", body(`(exit 3); ` + p + ` | cat`), atOnce, "h 3\n" + st + "\nwoke\n"},
		{"bash", "function", "TERM", body(`f() { (exit 3); ` + p + `; }; f`), atOnce, "h 3\n" + st + "\nwoke\n"},
		{"ksh", "a program", "TERM", body(`(exit 7); ` + p), atOnce, "h 7\n" + st256 + "\nwoke\n"},
		{"ksh", "pipeline", "TERM", body(`(exit 3); ` + p + ` | cat`), atOnce, "h 0\n" + st256 + "\nwoke\n"},
		{"ksh", "parentheses", "TERM", body(`(exit 3); ( ` + p + ` )`), held, "woke\nh 0\n" + st256 + "\n"},
		{
			"ksh", "function", "TERM", body(`f() { (exit 3); ` + p + `; }; f`), atOnce,
			"h " + strconv.Itoa(256+term) + "\n" + st256 + "\nwoke\n",
		},
	} {
		t.Run(c.dialect+"/"+c.name, func(t *testing.T) {
			script := c.script + strings.ReplaceAll(c.then, "%s", c.sig)
			_, out, _ := runInAGroup(t, c.dialect, withAFifo(t, script))
			if out != c.out {
				t.Errorf("wrote %q, want %q", out, c.out)
			}
		})
	}
}

// A bare and-or list killed while it waits for its last program runs its
// EXIT trap, reading the status that program began with, in the dialect that
// otherwise runs none for such a list (BackgroundAndOrListSkipsItsExitTrap):
// the death is the one way out that keeps it. No moment between commands
// comes after the program, so the death is taken as the job ends.
//
// Measured 2026-12-25 under `-c`, each shell in a process group of its own:
// bash 5.3.20 and ksh93u+ write what each row wants (#7699).
func TestAKilledAndOrListRunsItsExitTrap(t *testing.T) {
	const p = `/bin/sh -c 'echo r > @fifo@; read y < @fifo@; echo woke; echo d > @fifo@'`
	const then = ` & read x < @fifo@; kill -TERM $!; wait $!; echo st=$?; echo go > @fifo@; read z < @fifo@`
	term := int(syscall.SIGTERM)
	st, st256 := "st="+strconv.Itoa(128+term), "st="+strconv.Itoa(256+term)
	for _, c := range []struct {
		dialect, name, script, out string
	}{
		{"bash", "the tail", `trap 'echo h $?' EXIT && ` + p, "h 0\n" + st + "\nwoke\n"},
		{"bash", "after a failure", `trap 'echo h $?' EXIT && (exit 3) || ` + p, "h 3\n" + st + "\nwoke\n"},
		{"ksh", "the tail", `trap 'echo h $?' EXIT && ` + p, "h 0\n" + st256 + "\nwoke\n"},
	} {
		t.Run(c.dialect+"/"+c.name, func(t *testing.T) {
			_, out, _ := runInAGroup(t, c.dialect, withAFifo(t, c.script+then))
			if out != c.out {
				t.Errorf("wrote %q, want %q", out, c.out)
			}
		})
	}
}
