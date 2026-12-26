// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cross_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/blairham/sh/driver"
	"github.com/blairham/sh/internal/pty"
	"github.com/blairham/sh/internal/testenv"
	"github.com/blairham/sh/interp"
)

// groupKillShell names the dialect a re-executed copy of this test binary runs
// as, and groupKillScript the script it runs: set, it means "you are the
// shell".
const (
	groupKillShell  = "SH_TEST_GROUP_KILL_SHELL"
	groupKillScript = "SH_TEST_GROUP_KILL_SCRIPT"
)

// **A subshell that signals the process group it shares with the shell dies
// of it**, and the shell runs its own handler before the next command
// (#7165).
//
// Measured 2026-11-01, each shell in a process group of its own, against bash
// 5.3.20, bash 3.2.57, ksh93u+ 2012-08-01, zsh 5.9.2 and dash:
//
//	trap 'echo T' USR1; (kill -USR1 0; echo in); echo out=$?
//	        T, out=158 (ksh93 out=286); bash 5.3 writes `User defined
//	        signal 1: 30  ( kill -USR1 0; echo in )` first, bare, and dash
//	        `User defined signal 1: 30`; zsh and ksh93 write nothing
//	…with `kill -USR1 -$$`                       the same
//	(kill -USR1 0; echo in); echo out=$?         nothing: killed by USR1
//	trap 'echo T' USR1; { kill -USR1 0; echo in; }; echo out=$?
//	        T, in, out=0 — a group is the shell itself
//	trap 'echo T' USR1; (trap 'echo S' USR1; kill -USR1 0; echo in); echo out=$?
//	        S, in, T, out=0; ksh93 crashes on its own trap, and is left out
//
// This shell wrote `in` for every subshell row, and `T` after `out=0` in
// three dialects. Each signal number here is the platform's: 30 for USR1 on
// macOS, 10 on Linux, so the notice is checked for its shape and not its
// digits.
//
// **And every subshell around the sender dies of it too**, because each is a
// member of the same group with the shell's handled signals back at their
// defaults (#7245). Measured 2026-11-01 the same way:
//
//	trap 'echo T' USR1; ( (kill -USR1 0; echo in2); echo in1 ); echo out=$?
//	        T, out=158 in all five (ksh93 out=286); bash 5.3 writes the
//	        notice bare for the outer parentheses, dash the words alone
//	…with a third level, `( ( (…; echo in3); echo in2 ); echo in1 )`
//	        the same
//	trap 'echo T' USR1; ( trap 'echo S' USR1; (kill -USR1 0; echo in2); echo in1 )
//	        S, in1, T, out=0: the subshell that traps it runs its handler and
//	        carries on; ksh93 crashes on its own trap, and is left out
//	trap 'echo T' USR1; : | { (kill -USR1 0; echo in2); echo in1; }
//	        T, out=158 in bash and dash, whose last element is forked; T,
//	        in1, out=0 in zsh and ksh93, whose last element is the shell
//	( (kill -USR1 0; echo in2); echo in1 ); echo out=$?
//	        nothing: the whole group is killed by USR1
//
// Here, before, every enclosing body ran on and wrote `in1` (and `in2`), and
// bash wrote the notice located, from the outer parentheses.
func TestASubshellThatSignalsItsOwnGroupDiesOfIt(t *testing.T) {
	if name := os.Getenv(groupKillShell); name != "" {
		refuseACoreDump()
		if syscall.Getpgrp() != os.Getpid() {
			// `kill 0` from the test's own group would reach `go test`.
			os.Exit(125)
		}
		sh := echoShells()[name]
		if name == monitoredDash {
			sh = monitoredDashShell()
		}
		os.Exit(driver.MainArgs(sh, []string{sh.Name, "-c", os.Getenv(groupKillScript)}))
	}
	usr1 := int(syscall.SIGUSR1)
	died := "out=" + strconv.Itoa(128+usr1) + "\n"
	const trapped = `trap 'echo T' USR1; `
	type want struct {
		out string
		// notice is what stderr holds: "" for nothing, "bare" for the words
		// and the command with no location, "words" for the words alone.
		notice string
	}
	for _, c := range []struct {
		name, script, command string
		want                  map[string]want
	}{
		{
			"to group 0", trapped + `(kill -USR1 0; echo in); echo out=$?`, "( kill -USR1 0; echo in )",
			map[string]want{
				"bash": {"T\n" + died, "bare"},
				"zsh":  {"T\n" + died, ""},
				"dash": {"T\n" + died, "words"},
				"ksh":  {"T\nout=" + strconv.Itoa(256+usr1) + "\n", ""},
			},
		},
		{
			"to the group by its number", trapped + `(kill -USR1 -$$; echo in); echo out=$?`, "( kill -USR1 -$$; echo in )",
			map[string]want{
				"bash": {"T\n" + died, "bare"},
				"zsh":  {"T\n" + died, ""},
				"dash": {"T\n" + died, "words"},
				"ksh":  {"T\nout=" + strconv.Itoa(256+usr1) + "\n", ""},
			},
		},
		{
			"a group is the shell", trapped + `{ kill -USR1 0; echo in; }; echo out=$?`, "",
			map[string]want{
				"bash": {"T\nin\nout=0\n", ""},
				"zsh":  {"T\nin\nout=0\n", ""},
				"dash": {"T\nin\nout=0\n", ""},
				"ksh":  {"T\nin\nout=0\n", ""},
			},
		},
		{
			"a subshell with a handler of its own",
			trapped + `(trap 'echo S' USR1; kill -USR1 0; echo in); echo out=$?`, "",
			map[string]want{
				"bash": {"S\nin\nT\nout=0\n", ""},
				"zsh":  {"S\nin\nT\nout=0\n", ""},
				"dash": {"S\nin\nT\nout=0\n", ""},
			},
		},
		{
			"the subshell around it", trapped + `( (kill -USR1 0; echo in2); echo in1 ); echo out=$?`,
			"( ( kill -USR1 0; echo in2 ); echo in1 )",
			map[string]want{
				"bash": {"T\n" + died, "bare"},
				"zsh":  {"T\n" + died, ""},
				"dash": {"T\n" + died, "words"},
				"ksh":  {"T\nout=" + strconv.Itoa(256+usr1) + "\n", ""},
			},
		},
		{
			"two subshells around it",
			trapped + `( ( (kill -USR1 0; echo in3); echo in2 ); echo in1 ); echo out=$?`,
			"( ( ( kill -USR1 0; echo in3 ); echo in2 ); echo in1 )",
			map[string]want{
				"bash": {"T\n" + died, "bare"},
				"zsh":  {"T\n" + died, ""},
				"dash": {"T\n" + died, "words"},
				"ksh":  {"T\nout=" + strconv.Itoa(256+usr1) + "\n", ""},
			},
		},
		{
			// The notice is the inner parentheses', written by the outer
			// ones, which report a child they start as that child (#7310).
			"a subshell around it with a handler of its own",
			trapped + `( trap 'echo S' USR1; (kill -USR1 0; echo in2); echo in1 ); echo out=$?`,
			"( kill -USR1 0; echo in2 )",
			map[string]want{
				"bash": {"S\nin1\nT\nout=0\n", "bare"},
				"zsh":  {"S\nin1\nT\nout=0\n", ""},
				"dash": {"S\nin1\nT\nout=0\n", "words"},
			},
		},
		{
			// bash names the pipeline, the job the element was part of
			// (#7311).
			"a pipeline element around it", trapped + `: | { (kill -USR1 0; echo in2); echo in1; }; echo out=$?`,
			": | { ( kill -USR1 0; echo in2 ); echo in1; }",
			map[string]want{
				"bash": {"T\n" + died, "bare"},
				"zsh":  {"T\nin1\nout=0\n", ""},
				"dash": {"T\n" + died, "words"},
				"ksh":  {"T\nin1\nout=0\n", ""},
			},
		},
		{
			// The element signals the group itself, and the shell reports it
			// as it reports parentheses that do (#7311).
			"the last element of a pipeline", trapped + `: | { kill -USR1 0; echo in1; }; echo out=$?`,
			": | { kill -USR1 0; echo in1; }",
			map[string]want{
				"bash": {"T\n" + died, "bare"},
				"dash": {"T\n" + died, "words"},
			},
		},
		{
			// An element that is not the last: bash remarks on none, dash on
			// every one (#7311). Semantics.ReportsAnyKilledPipelineElement.
			//
			// `kill 0` reaches every member of the group, so a last element
			// already running when it is sent dies of it too, in the
			// reference shells as here: dash then remarks twice and the
			// status is 158 (#7559). Whether it was running used to be a
			// race the first element nearly always won. So the last element
			// ignores the signal before it says, through a fifo, that it is
			// ready, and the first sends nothing until it has heard;
			// `/bin/cat` inherits the ignore. Measured 2026-12-25 against
			// dash and bash 5.3.20 and 3.2.57, with and without a delay in
			// front of the kill: T, out=0 every time. The last element keeps
			// the fifo open rather than writing and closing it: on darwin a
			// reader blocked opening a fifo can miss a writer that opens and
			// closes at once, and then waits forever (#7732). Measured again
			// so on 2026-12-26, dash and bash 5.3.20: T, out=0.
			"an element that is not the last",
			trapped + `{ read r <@fifo@; kill -USR1 0; echo in1; } | ` +
				`{ trap '' USR1; exec 3>@fifo@; echo >&3; /bin/cat; }; echo out=$?`, "",
			map[string]want{
				"bash": {"T\nout=0\n", ""},
				"dash": {"T\nout=0\n", "words"},
			},
		},
		{
			// A command substitution: dash and ash remark on it as on
			// parentheses, bash, ksh93 and zsh do not (#7522).
			// Semantics.ReportsAKilledCommandSubstitution.
			"a command substitution", trapped + `x=$(kill -USR1 0; echo in1); echo "x=$x $?"`, "",
			map[string]want{
				"bash": {"T\nx= " + strconv.Itoa(128+usr1) + "\n", ""},
				"zsh":  {"T\nx= " + strconv.Itoa(128+usr1) + "\n", ""},
				"dash": {"T\nx= " + strconv.Itoa(128+usr1) + "\n", "words"},
				"ksh":  {"T\nx= " + strconv.Itoa(256+usr1) + "\n", ""},
			},
		},
		{
			// The body around it dies of the same signal while it waits, so
			// only the shell at the top says anything, once (#7522).
			"a command substitution around it",
			trapped + `x=$(x=$(kill -USR1 0; echo in2); echo in1); echo "x=$x $?"`, "",
			map[string]want{
				"bash": {"T\nx= " + strconv.Itoa(128+usr1) + "\n", ""},
				"dash": {"T\nx= " + strconv.Itoa(128+usr1) + "\n", "words"},
			},
		},
	} {
		for dialect, w := range c.want {
			t.Run(dialect+"/"+c.name, func(t *testing.T) {
				ws, out, errs := runInAGroup(t, dialect, withAFifo(t, c.script))
				if ws.Signaled() || ws.ExitStatus() != 0 {
					t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
				}
				if out != w.out {
					t.Errorf("wrote %q, want %q (stderr %q)", out, w.out, errs)
				}
				checkGroupKillNotice(t, errs, w.notice, c.command)
			})
		}
	}
	// And untrapped, the whole group dies of it, the shell included, with
	// nothing written: no `in`, no `out=`, and no notice for the subshell
	// from a shell that is dead.
	for _, dialect := range []string{"bash", "zsh", "dash", "ksh"} {
		for name, script := range map[string]string{
			"untrapped":                         `(kill -USR1 0; echo in); echo out=$?`,
			"untrapped, with a subshell around": `( (kill -USR1 0; echo in2); echo in1 ); echo out=$?`,
		} {
			t.Run(dialect+"/"+name, func(t *testing.T) {
				ws, out, errs := runInAGroup(t, dialect, script)
				if !ws.Signaled() || ws.Signal() != syscall.SIGUSR1 {
					t.Errorf("ended %v, want killed by USR1", ws)
				}
				if out != "" || errs != "" {
					t.Errorf("wrote %q and %q, want nothing", out, errs)
				}
			})
		}
	}
}

// A program a pipeline element runs, killed by a signal, is reported as the
// program wherever the element stands: the notice names the program and not
// the element around it, and a not-last element's program is reported too.
// Only an element that is itself the program is the job component the
// not-last question is about (#7524).
//
// Measured 2026-12-02 under `-c`, each shell the leader of its own process
// group, with P standing for `/bin/sh -c 'kill -USR1 $$'`:
//
//	: | { P; echo in1; }         bash names P; ksh93 and dash report; zsh nothing
//	{ P; echo in1; } | cat       the same: a not-last element's program
//	( P; echo in1 ) | cat        the same
//	P | cat                      bash and ksh93 nothing; dash reports
//
// where this shell named the whole element on the first and wrote nothing for
// the second and third in bash and ksh.
func TestAProgramAPipelineElementRanIsReportedAsTheProgram(t *testing.T) {
	const prog = `/bin/sh -c 'kill -USR1 $$'`
	for _, c := range []struct {
		name, script string
		named        map[string]bool // reported, by dialect; absent means nothing
	}{
		{
			"the last element", `: | { ` + prog + `; echo in1; }; echo out=$?`,
			map[string]bool{"bash": true, "ksh": true, "dash": true},
		},
		{
			"a not-last element", `{ ` + prog + `; echo in1; } | cat; echo out=$?`,
			map[string]bool{"bash": true, "ksh": true, "dash": true},
		},
		{
			"a not-last parentheses element", `( ` + prog + `; echo in1 ) | cat; echo out=$?`,
			map[string]bool{"bash": true, "ksh": true, "dash": true},
		},
		{
			"a not-last element in three", `{ ` + prog + `; echo in1; } | cat | cat; echo out=$?`,
			map[string]bool{"bash": true, "ksh": true, "dash": true},
		},
		// The control: the element is the program, which only dash reports.
		{
			"an element that is the program", prog + ` | cat; echo out=$?`,
			map[string]bool{"dash": true},
		},
	} {
		for _, dialect := range []string{"bash", "zsh", "dash", "ksh"} {
			t.Run(dialect+"/"+c.name, func(t *testing.T) {
				ws, out, errs := runInAGroup(t, dialect, c.script)
				if ws.Signaled() || ws.ExitStatus() != 0 {
					t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
				}
				if !strings.HasSuffix(out, "out=0\n") {
					t.Errorf("wrote %q, want it to end at out=0", out)
				}
				switch {
				case !c.named[dialect]:
					if errs != "" {
						t.Errorf("wrote %q to stderr, want nothing", errs)
					}
				case dialect == "bash":
					// Located, and naming the program rather than the element.
					if !strings.HasSuffix(errs, "  "+prog+"\n") || strings.Contains(errs, "{") ||
						strings.Count(errs, "\n") != 1 {
						t.Errorf("wrote %q, want one notice naming %s", errs, prog)
					}
				default:
					if strings.Count(errs, "\n") != 1 || !strings.Contains(errs, "signal 1") {
						t.Errorf("wrote %q, want one notice for the program", errs)
					}
				}
			})
		}
	}
}

// **A program a function pipeline element runs is reported where the element's
// fork waited for it, and not where the fork became it** (#7534). bash keeps
// the fork of a not-last element that is a group, an `if` or a function call,
// so the program it ends on is one the element ran and gets its own notice.
// ksh93 execs that program, following a call into a function declared with the
// `function` keyword and not one declared `name()`, so the element is the
// program and, being not the last, is not reported — as `K | cat` is not.
//
// Measured 2026-12-25 under `-c`, each shell the leader of its own process
// group, K being `/bin/sh -c 'kill -USR1 $$'`; every row is what the real
// shells wrote: GNU bash 5.3.20, /bin/dash, ksh93u+ and zsh 5.9.2, which
// reports no killed command at all. Here ksh wrote K's notice on every row
// that ksh93 leaves silent.
func TestAProgramAFunctionPipelineElementRanIsReported(t *testing.T) {
	const k = `/bin/sh -c 'kill -USR1 $$'`
	for _, c := range []struct {
		name, script string
		named        map[string]bool // reported, by dialect; absent means nothing
		noDash       bool            // the `function` keyword, which dash refuses
	}{
		{
			"a name() call", `f() { ` + k + `; }; f | cat; echo out=$?`,
			map[string]bool{"bash": true, "ksh": true, "dash": true},
			false,
		},
		{
			"a function keyword call", `function f { ` + k + `; }; f | cat; echo out=$?`,
			map[string]bool{"bash": true},
			true,
		},
		{
			"a keyword call that goes on", `function f { ` + k + `; echo y; }; f | cat; echo out=$?`,
			map[string]bool{"bash": true, "ksh": true},
			true,
		},
		{
			"a keyword call into a name() call", `f() { ` + k + `; }; function g { f; }; g | cat; echo out=$?`,
			map[string]bool{"bash": true, "ksh": true},
			true,
		},
		{
			"a keyword call in parentheses", `function f { ` + k + `; }; ( f ) | cat; echo out=$?`,
			map[string]bool{"bash": true},
			true,
		},
		{
			"a group", `{ ` + k + `; } | cat; echo out=$?`,
			map[string]bool{"bash": true, "dash": true},
			false,
		},
		{
			"an if", `if true; then ` + k + `; fi | cat; echo out=$?`,
			map[string]bool{"bash": true, "dash": true},
			false,
		},
		{
			"a negated program", `{ ! ` + k + `; } | cat; echo out=$?`,
			map[string]bool{"bash": true, "ksh": true, "dash": true},
			false,
		},
		{
			"a group holding an EXIT trap", `{ trap 'echo t' EXIT; ` + k + `; } | cat; echo out=$?`,
			map[string]bool{"bash": true, "ksh": true, "dash": true},
			false,
		},
		// The control: the element is the program, which only dash reports.
		{
			"an element that is the program", k + ` | cat; echo out=$?`,
			map[string]bool{"dash": true},
			false,
		},
	} {
		for _, dialect := range []string{"bash", "zsh", "dash", "ksh"} {
			if c.noDash && dialect == "dash" {
				continue
			}
			t.Run(dialect+"/"+c.name, func(t *testing.T) {
				ws, out, errs := runInAGroup(t, dialect, c.script)
				if ws.Signaled() || ws.ExitStatus() != 0 {
					t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
				}
				if !strings.HasSuffix(out, "out=0\n") {
					t.Errorf("wrote %q, want it to end at out=0", out)
				}
				switch {
				case !c.named[dialect]:
					if errs != "" {
						t.Errorf("wrote %q to stderr, want nothing", errs)
					}
				case dialect == "bash":
					if !strings.HasSuffix(errs, "  "+k+"\n") || strings.Count(errs, "\n") != 1 {
						t.Errorf("wrote %q, want one notice naming %s", errs, k)
					}
				default:
					if strings.Count(errs, "\n") != 1 || !strings.Contains(errs, "signal 1") {
						t.Errorf("wrote %q, want one notice for the program", errs)
					}
				}
			})
		}
	}
}

// **A negated program at a background job's end is one the job ran, not the
// job**: its fork has the status still to invert, so it waits rather than
// execs (#7534). Measured 2026-12-25 under `-c`, each shell the leader of its
// own process group, K being `/bin/sh -c 'kill -USR1 $$'`: `{ ! K; } & wait
// $!` writes K's notice and st=0 in GNU bash 5.3.20, dash and ksh93u+, where
// this shell wrote the job's notice — naming the whole group in bash, and at
// `wait` in ksh.
func TestANegatedProgramEndingAJobIsReportedAsTheProgram(t *testing.T) {
	const k = `/bin/sh -c 'kill -USR1 $$'`
	for _, dialect := range []string{"bash", "dash", "ksh"} {
		t.Run(dialect, func(t *testing.T) {
			ws, out, errs := runInAGroup(t, dialect, `{ ! `+k+`; } & wait $!; echo st=$?`)
			if ws.Signaled() || ws.ExitStatus() != 0 {
				t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
			}
			if out != "st=0\n" {
				t.Errorf("wrote %q, want st=0", out)
			}
			if strings.Count(errs, "\n") != 1 || strings.Contains(errs, "wait:") || strings.Contains(errs, "{") {
				t.Errorf("wrote %q, want one notice for the program", errs)
			}
			if dialect == "bash" && !strings.HasSuffix(errs, "  "+k+"\n") {
				t.Errorf("wrote %q, want the notice to name %s", errs, k)
			}
		})
	}
}

// A command killed by a signal the shell traps is reported with neither the
// location nor the process id, in bash 5.3 — the notice the subshell above
// gets. Measured 2026-11-01: `trap 'echo T' USR1; /bin/sh -c 'kill -USR1 $$'`
// is bare there, and the same line with USR2 trapped instead is the located
// notice with the process id. The pair holds the command fixed and moves only
// whether the shell traps the signal that killed it.
func TestACommandKilledByASignalTheShellTrapsIsReportedBare(t *testing.T) {
	const command = `/bin/sh -c 'kill -USR1 $$'`
	for _, c := range []struct {
		name, trap string
		bare       bool
	}{
		{"trapped", `trap 'echo T' USR1; `, true},
		{"another signal trapped", `trap 'echo T' USR2; `, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, errs := runInAGroup(t, "bash", c.trap+command)
			if c.bare {
				checkGroupKillNotice(t, errs, "bare", command)
				return
			}
			if !strings.HasPrefix(errs, "bash: ") || !strings.HasSuffix(errs, command+"\n") {
				t.Errorf("wrote %q, want the located notice for %s", errs, command)
			}
		})
	}
}

// **A pipeline's last element that dies itself is the pipeline's death, and
// the shell's own trap decides its notice** (#7597). Where the element is the
// program, or parentheses whose fork became it, the shell reaps that process
// as the pipeline's job: with the signal trapped, bash 5.3 writes the bare
// notice naming the whole pipeline. A program a group or a function element
// ran is the element fork's child, which the fork reports against its own
// traps — a subshell's, reset — so that notice is located and names the
// program. Whether the shell received the signal does not decide it: K kills
// only itself.
//
// Measured 2026-12-25 under `-c`, the shell the leader of its own process
// group, on GNU bash 5.3.20, K being `/bin/sh -c 'kill -USR1 $$'`; every row
// is what it wrote (the status is 128 plus the signal's number), and on the first five this shell wrote the located notice
// naming K, and on the sixth the notice named `! : | K`. With USR2 trapped
// instead, bash lists `: | K` as a two-line job, which is #7575's.
func TestAPipelinesLastElementThatDiesIsReportedAsThePipeline(t *testing.T) {
	const k = `/bin/sh -c 'kill -USR1 $$'`
	const trapped = `trap 'echo T' USR1; `
	// 158 here, 138 on Linux, where USR1 is 10.
	died := "out=" + strconv.Itoa(128+int(syscall.SIGUSR1)) + "\n"
	for _, c := range []struct {
		name, script, out string
		bare              string // the command the bare notice names; empty means located, naming K
	}{
		{"the program", `: | ` + k + `; echo out=$?`, died, `: | ` + k},
		{"three elements", `: | : | ` + k + `; echo out=$?`, died, `: | : | ` + k},
		{"parentheses whose fork became it", `: | ( ` + k + ` ); echo out=$?`, died, `: | ( ` + k + ` )`},
		{"in a list", `: | ` + k + ` && echo y; echo out=$?`, died, `: | ` + k},
		{"in a function", `f() { : | ` + k + `; echo out=$?; }; f`, died, `: | ` + k},
		{"negated", `! : | ` + k + `; echo out=$?`, "out=0\n", `: | ` + k},
		// And the two the element fork reports itself.
		{"a group", `: | { ` + k + `; }; echo out=$?`, died, ""},
		{"a function", `f() { ` + k + `; }; : | f; echo out=$?`, died, ""},
		// The issue's own spelling: the group kill reaches the shell too,
		// and its handler runs, which changes nothing about the notice. The
		// last element holds the fifo open, so the read cannot miss it
		// (#7732); measured so 2026-12-26 on bash 5.3.20.
		{
			"a group kill reaching the shell",
			`{ read r <@fifo@; kill -USR1 0; } | /bin/sh -c 'exec 3>@fifo@; echo >&3; exec /bin/cat'; echo out=$?`,
			"T\n" + died,
			`{ read r < @fifo@; kill -USR1 0; } | /bin/sh -c 'exec 3>@fifo@; echo >&3; exec /bin/cat'`,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			script := withAFifo(t, trapped+c.script)
			ws, out, errs := runInAGroup(t, "bash", script)
			if ws.Signaled() || ws.ExitStatus() != 0 {
				t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
			}
			if out != c.out {
				t.Errorf("wrote %q, want %q (stderr %q)", out, c.out, errs)
			}
			if c.bare == "" {
				if !strings.HasPrefix(errs, "bash: line 1: ") || !strings.HasSuffix(errs, "  "+k+"\n") ||
					strings.Count(errs, "\n") != 1 {
					t.Errorf("wrote %q, want the located notice for %s", errs, k)
				}
				return
			}
			// The fifo's path, as withAFifo spelled it into the script.
			want := c.bare
			if strings.Contains(want, "@fifo@") {
				path := script[strings.Index(script, "<")+1:]
				path = path[:strings.Index(path, ";")]
				want = strings.ReplaceAll(want, "@fifo@", path)
			}
			checkGroupKillNotice(t, errs, "bare", want)
		})
	}
}

// **A pipeline whose last element is the program a signal ended, untrapped,
// is listed as the job** (#7575). bash 5.3 writes a row per element once it
// has reaped them all: the first located, with the first element's state —
// `Done`, `Exit N`, or the words for the signal that ended it — and the rest
// indented under it after a bar, a state the first row already wrote left
// blank. SIGTERM is the one signal it writes bare, and there the notice names
// the whole pipeline.
//
// Measured 2026-12-25 under `-c`, the shell the leader of its own process
// group, on GNU bash 5.3.20, K being `/bin/sh -c 'kill -USR1 $$'`; every row
// is what it wrote, PIDs aside, and on every row but the last this shell
// wrote the located notice naming K alone, on the TERM row naming K's
// program alone.
func TestAPipelinesLastElementThatDiesIsListedAsTheJob(t *testing.T) {
	const k = `/bin/sh -c 'kill -USR1 $$'`
	const k2 = `/bin/sh -c 'kill -USR2 $$'`
	const term = `/bin/sh -c 'kill $$'`
	// The words for a signal, as the host has them: `User defined signal 1:
	// 30` here and `User defined signal 1` on Linux, where USR1 is 10.
	words := func(sig syscall.Signal, base string) string {
		if runtime.GOOS == "darwin" {
			return base + ": " + strconv.Itoa(int(sig))
		}
		return base
	}
	usr1 := words(syscall.SIGUSR1, "User defined signal 1")
	usr2 := words(syscall.SIGUSR2, "User defined signal 2")
	died := "out=" + strconv.Itoa(128+int(syscall.SIGUSR1)) + "\n"
	// A row of the listing, PIDs masked: the first located, the rest
	// indented, and a blank state two columns short of the field.
	first := func(state, cmd string) string { return fmt.Sprintf("bash: line 1: PID %-27s%s\n", state, cmd) }
	row := func(state, cmd string) string { return fmt.Sprintf("     PID %-27s| %s\n", state, cmd) }
	same := func(cmd string) string { return "     PID " + strings.Repeat(" ", 25) + "| " + cmd + "\n" }
	pids := regexp.MustCompile(`(?m)^(bash: line 1: |     ) *[0-9]+ `)
	for _, c := range []struct{ name, script, out, errs string }{
		{"one before it", `: | ` + k, died, first("Done", ":") + row(usr1, k)},
		{"two before it", `: | : | ` + k, died, first("Done", ":") + same(":") + row(usr1, k)},
		{"one that failed", `false | ` + k, died, first("Exit 1", "false") + row(usr1, k)},
		{
			"three states", `true | /bin/sh -c 'exit 3' | ` + k, died,
			first("Done", "true") + row("Exit 3", `/bin/sh -c 'exit 3'`) + row(usr1, k),
		},
		{"one a signal ended", k2 + ` | ` + k, died, first(usr2, k2) + row(usr1, k)},
		{"the same signal twice", k + ` | ` + k, died, first(usr1, k) + same(k)},
		{"a group that exited", `{ exit 4; } | ` + k, died, first("Exit 4", "{ exit 4; }") + row(usr1, k)},
		{"parentheses whose fork became it", `: | ( ` + k + ` )`, died, first("Done", ":") + row(usr1, "( "+k+" )")},
		{"negated", `! : | ` + k, "out=0\n", first("Done", ":") + row(usr1, k)},
		{"in a list", `: | ` + k + ` && echo y`, died, first("Done", ":") + row(usr1, k)},
		{"in a function", `f() { : | ` + k + `; }; f`, died, first("Done", ":") + row(usr1, k)},
		// The first element still running when K dies: it writes into the
		// pipe until the pipe is full, and K never reads, so its write fails
		// — and the cat exits 1 — only once K's death has left the pipe no
		// reader. The listing waits for it all the same. Not a fifo K opens
		// and dies holding: on darwin a reader blocked opening a fifo can
		// miss a writer that opens and closes at once, and then waits
		// forever (#7732). Measured 2026-12-26 on bash 5.3.20, 20 of 20.
		{
			"one still running when it dies",
			`{ trap '' PIPE; /bin/cat /dev/zero 2>/dev/null; } | ` + k, died,
			first("Exit 1", "{ trap '' PIPE; /bin/cat /dev/zero 2> /dev/null; }") + row(usr1, k),
		},
		// The program a group element ran is the element fork's child, which
		// reports it itself.
		{"a group", `: | { ` + k + `; }`, died, "bash: line 1: PID " + fmt.Sprintf("%-27s%s\n", usr1, k)},
		// And the signal written bare, naming the pipeline.
		{
			"terminated", `: | ` + term, "out=" + strconv.Itoa(128+int(syscall.SIGTERM)) + "\n",
			fmt.Sprintf("%-27s%s\n", words(syscall.SIGTERM, "Terminated"), `: | `+term),
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			script := withAFifo(t, c.script+`; echo out=$?`)
			want := c.errs
			if strings.Contains(want, "@fifo@") {
				// The fifo's path, as withAFifo spelled it into the script.
				path := script[strings.Index(script, "<")+1:]
				path = path[:strings.Index(path, ";")]
				want = strings.ReplaceAll(want, "@fifo@", path)
			}
			ws, out, errs := runInAGroup(t, "bash", script)
			if ws.Signaled() || ws.ExitStatus() != 0 {
				t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
			}
			if out != c.out {
				t.Errorf("wrote %q, want %q (stderr %q)", out, c.out, errs)
			}
			if got := pids.ReplaceAllString(errs, "${1}PID "); got != want {
				t.Errorf("wrote\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// **A backgrounded pipeline its last element's death ended is listed by the
// `wait` that reaps it** (#7618). bash 5.3 writes the same rows it writes for
// the pipeline in the foreground, located at the line of the `wait` rather
// than where the pipeline ends; a TERM and a trapped signal, which a `wait`
// keeps quiet about, write nothing.
//
// Measured 2026-12-25 under `-c`, the shell the leader of its own process
// group, on GNU bash 5.3.20, K being `/bin/sh -c 'kill -USR1 $$'`; every row
// is what it wrote, PIDs aside, where this shell wrote nothing on any row.
func TestABackgroundPipelinesLastElementThatDiesIsListedByWait(t *testing.T) {
	const k = `/bin/sh -c 'kill -USR1 $$'`
	words := func(sig syscall.Signal, base string) string {
		if runtime.GOOS == "darwin" {
			return base + ": " + strconv.Itoa(int(sig))
		}
		return base
	}
	usr1 := words(syscall.SIGUSR1, "User defined signal 1")
	died := "out=" + strconv.Itoa(128+int(syscall.SIGUSR1)) + "\n"
	first := func(line int, state, cmd string) string {
		return fmt.Sprintf("bash: line %d: PID %-27s%s\n", line, state, cmd)
	}
	row := func(state, cmd string) string { return fmt.Sprintf("     PID %-27s| %s\n", state, cmd) }
	same := func(cmd string) string { return "     PID " + strings.Repeat(" ", 25) + "| " + cmd + "\n" }
	pids := regexp.MustCompile(`(?m)^(bash: line [0-9]+: |     ) *[0-9]+ `)
	listing := first(1, "Done", ":") + row(usr1, k)
	for _, c := range []struct{ name, script, out, errs string }{
		// Every row names the job. A bare `wait` reports only a job it reaps
		// itself, in bash as here, and one that ended before the `wait` began
		// is not that: when K's end comes is K's start-up against the shell's
		// next command, which nothing a script can write orders. See
		// TestABareWaitListsAKilledPipelineAtMostOnce for that route.
		{"wait for its pid", `: | ` + k + ` & wait $!`, died, listing},
		{"wait for the job", `false | ` + k + ` & wait %1`, died, first(1, "Exit 1", "false") + row(usr1, k)},
		{"the wait on the next line", `: | ` + k + ` &` + "\n" + `wait $!`, died, first(2, "Done", ":") + row(usr1, k)},
		{"two before it", `: | : | ` + k + ` & wait $!`, died, first(1, "Done", ":") + same(":") + row(usr1, k)},
		{"parentheses whose fork became it", `: | ( ` + k + ` ) & wait $!`, died, first(1, "Done", ":") + row(usr1, "( "+k+" )")},
		{"two jobs", `: | ` + k + ` & p=$!; : | ` + k + ` & wait $p $!`, died, listing + listing},
		{"listed once", `: | ` + k + ` & wait $!; wait`, "out=0\n", listing},
		// The signals a `wait` says nothing about.
		{"terminated", `: | /bin/sh -c 'kill $$' & wait $!`, "out=" + strconv.Itoa(128+int(syscall.SIGTERM)) + "\n", ""},
		{"trapped", `trap 'echo T' USR1; : | ` + k + ` & wait $!`, died, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			ws, out, errs := runInAGroup(t, "bash", c.script+`; echo out=$?`)
			if ws.Signaled() || ws.ExitStatus() != 0 {
				t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
			}
			if out != c.out {
				t.Errorf("wrote %q, want %q (stderr %q)", out, c.out, errs)
			}
			if got := pids.ReplaceAllString(errs, "${1}PID "); got != c.errs {
				t.Errorf("wrote\n%s\nwant\n%s", got, c.errs)
			}
		})
	}
}

// **A bare `wait` lists a backgrounded pipeline its last element's death
// ended at most once, and only as a named `wait` would** (#7618). Which of
// the two it writes is not the script's to decide: bash 5.3 lists the job
// when K is still running as the `wait` begins, and writes nothing when K's
// end was collected before it — `: | K & /bin/sleep 0.3; wait` writes
// nothing, every run. No process can learn that a builtin has begun, so no
// fifo orders K's end after it; this asserts what holds either way.
//
// Measured 2026-12-25 under `-c` on GNU bash 5.3.20, K being `/bin/sh -c
// 'kill -USR1 $$'`, or K with a `sleep 0.3` before its kill: the listing,
// out=0; with the sleep before the `wait` instead, out=0 alone. A TERM and a
// trapped USR1 write nothing on either side of the race.
func TestABareWaitListsAKilledPipelineAtMostOnce(t *testing.T) {
	const k = `/bin/sh -c 'kill -USR1 $$'`
	usr1 := "User defined signal 1"
	if runtime.GOOS == "darwin" {
		usr1 += ": " + strconv.Itoa(int(syscall.SIGUSR1))
	}
	listing := fmt.Sprintf("bash: line 1: PID %-27s:\n     PID %-27s| %s\n", "Done", usr1, k)
	pids := regexp.MustCompile(`(?m)^(bash: line [0-9]+: |     ) *[0-9]+ `)
	for _, c := range []struct {
		name, script string
		errs         []string
	}{
		{"a bare wait", `: | ` + k + ` & wait`, []string{"", listing}},
		{"terminated", `: | /bin/sh -c 'kill $$' & wait`, []string{""}},
		{"trapped", `trap 'echo T' USR1; : | ` + k + ` & wait`, []string{""}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ws, out, errs := runInAGroup(t, "bash", c.script+`; echo out=$?`)
			if ws.Signaled() || ws.ExitStatus() != 0 {
				t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
			}
			if out != "out=0\n" {
				t.Errorf("wrote %q, want %q (stderr %q)", out, "out=0\n", errs)
			}
			if got := pids.ReplaceAllString(errs, "${1}PID "); !slices.Contains(c.errs, got) {
				t.Errorf("wrote\n%s\nwant one of %q", got, c.errs)
			}
		})
	}
}

// **Under `shopt -s lastpipe`, a program the last element runs and a signal
// kills is reported at the shell's next read** (#7617). bash 5.3 writes that
// program's own notice — never the job listing — before the next line of the
// program runs, located at the line after the pipeline's; under `-c` with
// nothing after it, nothing at all. A subshell inside the element reaps what
// it ran and reads no line, and a `wait` lets the notice go.
//
// Measured 2026-12-25 under `-c`, the shell the leader of its own process
// group, on GNU bash 5.3.20, K being `/bin/sh -c 'kill -USR1 $$'`; every row
// is what it wrote, PIDs aside. Here, every row with lastpipe on wrote the
// job listing, or K's located notice, as K ended, at line 1.
func TestUnderLastpipeAKilledProgramWaitsForTheNextRead(t *testing.T) {
	const k = `/bin/sh -c 'kill -USR1 $$'`
	const lp = "shopt -s lastpipe; "
	words := func(sig syscall.Signal, base string) string {
		if runtime.GOOS == "darwin" {
			return base + ": " + strconv.Itoa(int(sig))
		}
		return base
	}
	usr1 := words(syscall.SIGUSR1, "User defined signal 1")
	died := "out=" + strconv.Itoa(128+int(syscall.SIGUSR1)) + "\n"
	notice := func(line int, cmd string) string {
		return fmt.Sprintf("bash: line %d: PID %-27s%s\n", line, usr1, cmd)
	}
	pids := regexp.MustCompile(`(?m)^(bash: line [0-9]+: |     ) *[0-9]+ `)
	for _, c := range []struct{ name, script, out, errs string }{
		{"nothing after it", lp + `: | ` + k + `; echo out=$?`, died, ""},
		{"the next line", lp + `: | ` + k + "\necho next", "next\n", notice(2, k)},
		{"the rest of its line first", lp + `: | ` + k + "; echo a\necho b", "a\nb\n", notice(2, k)},
		{"blank lines after it", lp + `: | ` + k + "\n\n\necho next", "next\n", notice(2, k)},
		{"inside a loop", lp + "for i in 1 2; do\n: | " + k + "\ndone\necho next", "next\n", notice(4, k) + notice(4, k)},
		{"a function", lp + `f() { ` + k + `; }; : | f` + "\necho next", "next\n", notice(2, k)},
		{"a group", lp + `: | { ` + k + `; echo x; }` + "\necho next", "x\nnext\n", notice(2, k)},
		{"parentheses whose fork became it", lp + `: | ( ` + k + ` )` + "\necho next", "next\n", notice(2, "( "+k+" )")},
		{
			"trapped", lp + `trap 'echo T' USR1; : | ` + k + "\necho next", "next\n",
			fmt.Sprintf("%-27s%s\n", usr1, k),
		},
		{
			"terminated", lp + `: | /bin/sh -c 'kill $$'` + "\necho next", "next\n",
			fmt.Sprintf("%-27s%s\n", words(syscall.SIGTERM, "Terminated"), `/bin/sh -c 'kill $$'`),
		},
		// The notices nobody writes.
		{"parentheses that reaped it", lp + `: | ( ` + k + `; echo x )` + "\necho next", "x\nnext\n", ""},
		{"a subshell around the pipeline", lp + `( : | ` + k + ` )` + "\necho next", "next\n", ""},
		{"let go by a wait", lp + `: | ` + k + "; wait\necho next", "next\n", ""},
		// And without lastpipe, the listing as the pipeline ends.
		{
			"no lastpipe", `: | ` + k + "\necho next", "next\n",
			fmt.Sprintf("bash: line 1: PID %-27s:\n     PID %-27s| %s\n", "Done", usr1, k),
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			ws, out, errs := runInAGroup(t, "bash", c.script)
			if ws.Signaled() || ws.ExitStatus() != 0 {
				t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
			}
			if out != c.out {
				t.Errorf("wrote %q, want %q (stderr %q)", out, c.out, errs)
			}
			if got := pids.ReplaceAllString(errs, "${1}PID "); got != c.errs {
				t.Errorf("wrote\n%s\nwant\n%s", got, c.errs)
			}
		})
	}
}

// **Under the monitor, a `( … )` or a background job is a process group of its
// own**, so a group kill inside it reaches that group and not the shell, whose
// handler does not run (#7246).
//
// Measured 2026-11-01, each shell in a process group of its own and no
// terminal, against bash 5.3.20 and bash 3.2.57, and on a pseudo-terminal
// against zsh 5.9.2 and dash, which agree with bash where they grant `set -m`
// and cannot be reached here because they do not grant it without one:
//
//	set -m; trap 'echo T' USR1; (kill -USR1 0; echo in); echo out=$?
//	        the bare notice, out=158, no T; here, before: T as well
//	…with `(set +m; …)` inside                   the same: the fork decides
//	trap 'echo T' USR1; (set -m; kill -USR1 0; echo in); echo out=$?
//	        T, out=158: forked without the monitor, in the shell's group
//	…with `kill -USR1 -$BASHPID`                 the first row; here,
//	        before: in, out=0
//	…with `kill -USR1 -$$`                        in, T, out=0: the shell's
//	        group, which the body is not in; here, before: T, out=158
//	set -m; trap 'echo T' USR1; ( (kill -USR1 0; echo in2); echo in1 )
//	        the bare notice for the outer parentheses, out=158, no T
//	set -m; trap 'echo T' USR1; (kill -USR1 0; echo in) & wait $!
//	        out=158, nothing else; here, before: T as well
//	set -m; trap 'echo T' USR1; : | (kill -USR1 0; echo in); echo out=$?
//	        the pipeline's bare notice, out=158, no T; here, before: the
//	        located notice for the parentheses (#7527)
//	set -m; (kill -USR1 0; echo in); echo out=$?   and TERM
//	        the notice, out=158 (143); here, before: nothing, the whole
//	        shell killed
//
// ksh93u+ runs a `( … )` in its own process, so there is no job to be a group
// and it writes T and out=286 as without the monitor; its background job is a
// group of its own, and writes no T.
func TestAJobForkedUnderTheMonitorIsAGroupOfItsOwn(t *testing.T) {
	usr1 := int(syscall.SIGUSR1)
	died := "out=" + strconv.Itoa(128+usr1) + "\n"
	diedKsh := "out=" + strconv.Itoa(256+usr1) + "\n"
	const trapped = `set -m; trap 'echo T' USR1; `
	for _, c := range []struct {
		name, dialect, script, out, notice, command string
	}{
		{
			"bash/to group 0", "bash", trapped + `(kill -USR1 0; echo in); echo out=$?`,
			died, "bare", "( kill -USR1 0; echo in )",
		},
		{
			"bash/the monitor turned off inside", "bash", trapped + `(set +m; kill -USR1 0; echo in); echo out=$?`,
			died, "bare", "( set +m; kill -USR1 0; echo in )",
		},
		{
			"bash/the monitor turned on inside", "bash",
			`trap 'echo T' USR1; (set -m; kill -USR1 0; echo in); echo out=$?`,
			"T\n" + died, "bare", "( set -m; kill -USR1 0; echo in )",
		},
		{
			"bash/to the body's own group", "bash", trapped + `(kill -USR1 -$BASHPID; echo in); echo out=$?`,
			died, "bare", "( kill -USR1 -$BASHPID; echo in )",
		},
		{
			"bash/to the shell's group", "bash", trapped + `(kill -USR1 -$$; echo in); echo out=$?`,
			"in\nT\nout=0\n", "", "",
		},
		{
			"bash/the subshell around it", "bash", trapped + `( (kill -USR1 0; echo in2); echo in1 ); echo out=$?`,
			died, "bare", "( ( kill -USR1 0; echo in2 ); echo in1 )",
		},
		{
			"bash/a background job", "bash", trapped + `(kill -USR1 0; echo in) & wait $!; echo out=$?`,
			died, "", "",
		},
		{
			"bash/untrapped TERM", "bash", `set -m; (kill -TERM 0; echo in); echo out=$?`,
			"out=143\n", unchecked, "",
		},
		{
			// Parentheses that are a pipeline element are its process, and
			// the shell reports the job, which is the pipeline, bare: as it
			// does without the monitor (#7311). Measured 2026-12-02 on bash
			// 5.3.20; here, before: the located notice for the parentheses
			// (#7527).
			"bash/a pipeline element", "bash", trapped + `: | (kill -USR1 0; echo in); echo out=$?`,
			died, "bare", ": | ( kill -USR1 0; echo in )",
		},
		{
			"bash/a pipeline element with TERM", "bash", `set -m; : | (kill -TERM 0; echo in); echo out=$?`,
			"out=143\n", unchecked, "",
		},
		{
			// The control: a handler of the parentheses' own keeps them
			// alive, and nothing is reported.
			"bash/a pipeline element with a handler of its own", "bash",
			`set -m; : | (trap 'echo S' USR1; kill -USR1 0; echo in); echo out=$?`,
			"S\nin\nout=0\n", "", "",
		},
		{
			"ksh/to group 0", "ksh", trapped + `(kill -USR1 0; echo in); echo out=$?`,
			"T\n" + diedKsh, "", "",
		},
		{
			"ksh/to the shell's group", "ksh", trapped + `(kill -USR1 -$$; echo in); echo out=$?`,
			"T\n" + diedKsh, "", "",
		},
		{
			// The notice is `wait`'s, which is not this row's question.
			"ksh/a background job", "ksh", trapped + `(kill -USR1 0; echo in) & wait $!; echo out=$?`,
			diedKsh, unchecked, "",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			ws, out, errs := runInAGroup(t, c.dialect, c.script)
			if ws.Signaled() || ws.ExitStatus() != 0 {
				t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
			}
			if out != c.out {
				t.Errorf("wrote %q, want %q (stderr %q)", out, c.out, errs)
			}
			checkGroupKillNotice(t, errs, c.notice, c.command)
		})
	}
	// Untrapped, the subshell dies of it and the shell, which is not in its
	// group, writes the located notice and carries on.
	t.Run("bash/untrapped", func(t *testing.T) {
		const command = "( kill -USR1 0; echo in )"
		ws, out, errs := runInAGroup(t, "bash", `set -m; `+command+`; echo out=$?`)
		if ws.Signaled() || ws.ExitStatus() != 0 {
			t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
		}
		if out != died {
			t.Errorf("wrote %q, want %q (stderr %q)", out, died, errs)
		}
		if !strings.Contains(errs, ": line 1: ") || !strings.Contains(errs, "User defined signal 1") ||
			!strings.HasSuffix(errs, command+"\n") {
			t.Errorf("wrote %q, want the located notice for %s", errs, command)
		}
	})
}

// **Under the monitor a pipeline is a group of its own in four dialects, and a
// `<(…)` in one** — the two splits #7246 left, each an axis
// (Semantics.MonitoredPipelineIsAGroupOfItsOwn, #7318;
// Semantics.MonitoredProcessSubstitutionIsAGroupOfItsOwn, #7306).
//
// Measured 2026-11-01 on a pseudo-terminal, where zsh and dash grant `set -m`,
// and with no terminal for bash and ksh93, each shell in a process group of
// its own, against bash 5.3.20, zsh 5.9.2, dash and ksh93u+ 2012-08-01:
//
//	set -m; trap 'echo T' USR1; : | (kill -USR1 0; echo in); echo out=$?
//	        bash, zsh, dash: out=158, no T; ksh93: T, out=286; here,
//	        before: T in every dialect
//	…the element first, `( … ) | /bin/cat`        bash: out=0, no T
//	…without `set -m`                              T in every column
//	…untrapped                                     bash: out=158; here,
//	        before: the whole shell killed
//	…`: | { kill -USR1 -$BASHPID; echo in k=$?; }`  bash: no such process,
//	        in k=1: a later element leads no group; here, before: k=0
//	…`{ kill -USR1 -$BASHPID; … } | /bin/cat`      bash: out=0, the
//	        first element leads the group; here, before: in k=0
//	set -m; cat <( p=$BASHPID; kill -0 -- -$p; echo k=$? )
//	        bash: no such process, k=1; zsh, with $sysparams[pid]: k=0;
//	        here, before: k=0 in both
//	set -m; trap 'echo T' USR1; cat <(kill -USR1 0; echo in); echo after
//	        bash, ksh93: T; zsh: no T; here, before: T in all three
//
// The notices are not this test's question: a pipeline element's is a gap of
// its own, and ksh93's for the `cat` its group kill also reached is #7238's.
func TestAMonitoredPipelineOrProcessSubstitutionIsAGroupInOneDialect(t *testing.T) {
	usr1 := int(syscall.SIGUSR1)
	died := "out=" + strconv.Itoa(128+usr1) + "\n"
	const trapped = `set -m; trap 'echo T' USR1; `
	const procSubKill = trapped + `/bin/cat <(kill -USR1 0; echo in); echo after`
	for _, c := range []struct {
		name, dialect, script, out string
		// terminal runs the shell on a pseudo-terminal, which is what zsh and
		// dash grant `set -m` on.
		terminal bool
	}{
		{"bash/the last element", "bash", trapped + `: | (kill -USR1 0; echo in); echo out=$?`, died, false},
		{"bash/the first element", "bash", trapped + `(kill -USR1 0; echo in) | /bin/cat; echo out=$?`, "out=0\n", false},
		{
			"bash/without the monitor", "bash", `trap 'echo T' USR1; : | (kill -USR1 0; echo in); echo out=$?`,
			"T\n" + died, false,
		},
		{"bash/untrapped", "bash", `set -m; : | (kill -USR1 0; echo in); echo out=$?`, died, false},
		{
			"bash/a later element's own number", "bash",
			trapped + `: | { kill -USR1 -$BASHPID; echo in k=$?; }; echo out=$?`, "in k=1\nout=0\n", false,
		},
		{
			"bash/the first element's own number", "bash",
			trapped + `{ kill -USR1 -$BASHPID; echo in k=$?; } | /bin/cat; echo out=$?`, "out=0\n", false,
		},
		{
			"ksh/the last element", "ksh", trapped + `: | (kill -USR1 0; echo in); echo out=$?`,
			"T\nout=" + strconv.Itoa(256+usr1) + "\n", false,
		},
		{"zsh/the last element", "zsh", trapped + `: | (kill -USR1 0; echo in); echo out=$?`, died, true},
		{"dash/the last element", "dash", trapped + `: | (kill -USR1 0; echo in); echo out=$?`, died, true},
		{
			"bash/a process substitution's own number", "bash",
			`set -m; /bin/cat <( p=$BASHPID; kill -0 -- -$p; echo k=$? ); echo outer $?`, "k=1\nouter 0\n", false,
		},
		{"bash/a process substitution's group kill", "bash", procSubKill, "T\nafter\n", false},
		{
			"zsh/a process substitution's own number", "zsh",
			`zmodload zsh/system; set -m; /bin/cat <( p=$sysparams[pid]; kill -0 -$p; echo k=$? ); echo outer $?`,
			"k=0\nouter 0\n", true,
		},
		{"zsh/a process substitution's group kill", "zsh", procSubKill, "after\n", true},
		{"ksh/a process substitution's group kill", "ksh", procSubKill, "T\nafter\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			run := runInAGroup
			if c.terminal {
				run = runOnATerminal
			}
			ws, out, errs := run(t, c.dialect, c.script)
			if ws.Signaled() || ws.ExitStatus() != 0 {
				t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
			}
			if out != c.out {
				t.Errorf("wrote %q, want %q (stderr %q)", out, c.out, errs)
			}
		})
	}
}

// **A `$( … )` leads no process group, under the monitor or not**, so a kill
// aimed at its own number as a group is refused as one that is not there
// (#7324). Not a split: no shell forks it as a job.
//
// Measured 2026-11-01, bash 5.3.20 with no terminal and the shell in a process
// group of its own, zsh 5.9.2 on a pseudo-terminal, where it grants `set -m`:
//
//	set -m; echo $( p=$BASHPID; kill -0 -- -$p; echo k=$? ); echo outer $?
//	        bash: no such process, k=1, outer 0; zsh, with
//	        $sysparams[pid]: no such process, k=1; here, before: k=0 in both
//	…without `set -m`                       the same, and here too
//	…with `( … )` for `$( … )`              k=0 in both: a job's group
//	set -m; ( set -m; echo $( p=$BASHPID; kill -0 -- -$p; echo k=$? ); : )
//	        bash: no such process, k=1; here, before: k=0
//	…with `( … )` for `$( … )`              k=0: with job control back on
//	        inside, a `( … )` leads a group and a `$( … )` still none
//	set -m; trap 'echo T' USR1; echo "x$(kill -USR1 0; echo in)y"; echo out=$?
//	        bash: xy, T, out=0 — the shell's group, with the monitor as
//	        without it; here the same, before and after
//
// dash agrees, with the number read back from a child, and ksh93u+ forks no
// `$( … )` at all; neither has a parameter that names the body's own number,
// so neither is reachable here.
func TestACommandSubstitutionLeadsNoGroupUnderTheMonitor(t *testing.T) {
	bashRefusal := regexp.MustCompile(`^bash: line 1: kill: \(-[0-9]+\) - No such process\n$`)
	zshRefusal := regexp.MustCompile(`^zsh:kill:1: kill -[0-9]+ failed: no such process\n$`)
	const (
		bashOwn = `p=$BASHPID; kill -0 -- -$p; echo k=$?`
		zshOwn  = `p=$sysparams[pid]; kill -0 -$p; echo k=$?`
		zshSet  = `zmodload zsh/system; set -m; `
	)
	for _, c := range []struct {
		name, dialect, script, out string
		// refusal is the shape stderr must have, nil for nothing at all.
		refusal  *regexp.Regexp
		terminal bool
	}{
		{
			"bash/its own number", "bash", `set -m; echo $( ` + bashOwn + ` ); echo outer $?`,
			"k=1\nouter 0\n", bashRefusal, false,
		},
		{
			"bash/without the monitor", "bash", `echo $( ` + bashOwn + ` ); echo outer $?`,
			"k=1\nouter 0\n", bashRefusal, false,
		},
		{
			"bash/a subshell's own number", "bash", `set -m; ( ` + bashOwn + ` ); echo outer $?`,
			"k=0\nouter 0\n", nil, false,
		},
		{
			"bash/inside a subshell that turns the monitor on", "bash",
			`set -m; ( set -m; echo $( ` + bashOwn + ` ); : ); echo outer $?`, "k=1\nouter 0\n", bashRefusal, false,
		},
		{
			"bash/a subshell inside one that turns the monitor on", "bash",
			`set -m; ( set -m; ( ` + bashOwn + ` ); : ); echo outer $?`, "k=0\nouter 0\n", nil, false,
		},
		{
			"bash/a group kill to 0", "bash",
			`set -m; trap 'echo T' USR1; echo "x$(kill -USR1 0; echo in)y"; echo out=$?`, "xy\nT\nout=0\n", nil, false,
		},
		{
			"zsh/its own number", "zsh", zshSet + `echo $( ` + zshOwn + ` ); echo outer $?`,
			"k=1\nouter 0\n", zshRefusal, true,
		},
		{
			"zsh/a subshell's own number", "zsh", zshSet + `( ` + zshOwn + ` ); echo outer $?`,
			"k=0\nouter 0\n", nil, true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			run := runInAGroup
			if c.terminal {
				run = runOnATerminal
			}
			ws, out, errs := run(t, c.dialect, c.script)
			if ws.Signaled() || ws.ExitStatus() != 0 {
				t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
			}
			if out != c.out {
				t.Errorf("wrote %q, want %q (stderr %q)", out, c.out, errs)
			}
			if c.refusal == nil && errs != "" {
				t.Errorf("wrote %q to stderr, want nothing", errs)
			}
			if c.refusal != nil && !c.refusal.MatchString(errs) {
				t.Errorf("wrote %q to stderr, want the refusal %s", errs, c.refusal)
			}
		})
	}
}

// **A body forked inside a forked body leads no process group, unless the
// body that forks it turned the monitor on itself** (#7329). A fork keeps the
// option and runs no job control under it, so the noun is the monitor of the
// shell that forks, and only the shell itself and a body that ran `set -m`
// after its own fork have one.
//
// Measured 2026-11-01, bash 5.3.20 with `$BASHPID` and 3.2.57 with the number
// read back from a child (`p=$(exec /bin/sh -c 'echo $PPID')`), with no
// terminal and the shell in a process group of its own, zsh 5.9.2 with
// `$sysparams[pid]` on a pseudo-terminal, which agree in every row:
//
//	set -m; ( ( p=<pid>; kill -0 -- -$p; echo k=$? ); : ); echo outer $?
//	        no such process, k=1; here, before: k=0
//	set -m; ( set -m; ( … ); : )                 k=0: a job again
//	( set -m; ( … ); : ), no `set -m` outside     k=0
//	set -m; ( set +m; ( … ); : )                 no such process, k=1
//	set -m; ( set +m; set -m; ( … ); : )         k=0
//	set -m; ( ( … ) & wait; : )                  k=1; here, before: k=0
//	set -m; ( { …; } | /bin/cat; : )             k=1; here, before: k=0
//	set -m; ( set -m; ( ( … ); : ); : )          k=1: the middle body did not
//	        turn it on; here, before: k=0
//	set -m; echo $( ( … ) )                      k=1; here, before: k=0
//	set -m; ( … ) & wait, and ( … ) | /bin/cat   k=0: the parentheses are
//	        the fork, not a body inside it
//
// bash keeps `m` in `$-` at every depth, and zsh drops it below the first.
// dash agrees on the first row and turns job control back on for none of the
// others: `set -m; ( set -m; ( … ); : )` is no such process there, with the
// number read back from a child, and `set -m; trap 'echo T' USR1; ( set -m; (
// kill -USR1 0; echo in2 ); echo in1 )` reaches both bodies, where bash and
// zsh write `in1` and out=0. Neither shape is reachable here in dash, which
// has no parameter for the body's own number, and the group kill is #7331's.
func TestABodyForkedInsideAForkedBodyLeadsAGroupOnlyUnderItsOwnMonitor(t *testing.T) {
	bashRefusal := regexp.MustCompile(`^bash: line 1: kill: \(-[0-9]+\) - No such process\n$`)
	zshRefusal := regexp.MustCompile(`^zsh:kill:1: kill -[0-9]+ failed: no such process\n$`)
	const (
		bashOwn = `p=$BASHPID; kill -0 -- -$p; echo k=$?`
		zshOwn  = `p=$sysparams[pid]; kill -0 -$p; echo k=$?`
		zshSet  = `zmodload zsh/system; `
		outer   = `; echo outer $?`
	)
	for _, c := range []struct {
		name, dialect, script, out string
		// refusal is the shape stderr must have, nil for nothing at all.
		refusal  *regexp.Regexp
		terminal bool
	}{
		{
			"bash/a subshell's subshell", "bash", `set -m; ( ( ` + bashOwn + ` ); : )` + outer,
			"k=1\nouter 0\n", bashRefusal, false,
		},
		{
			"bash/the monitor turned on again inside", "bash", `set -m; ( set -m; ( ` + bashOwn + ` ); : )` + outer,
			"k=0\nouter 0\n", nil, false,
		},
		{
			"bash/the monitor turned on inside alone", "bash", `( set -m; ( ` + bashOwn + ` ); : )` + outer,
			"k=0\nouter 0\n", nil, false,
		},
		{
			"bash/the monitor turned off inside", "bash", `set -m; ( set +m; ( ` + bashOwn + ` ); : )` + outer,
			"k=1\nouter 0\n", bashRefusal, false,
		},
		{
			"bash/a background job inside", "bash", `set -m; ( ( ` + bashOwn + ` ) & wait; : )` + outer,
			"k=1\nouter 0\n", bashRefusal, false,
		},
		{
			"bash/a pipeline inside", "bash", `set -m; ( { ` + bashOwn + `; } | /bin/cat; : )` + outer,
			"k=1\nouter 0\n", bashRefusal, false,
		},
		{
			"bash/a body that did not turn it on itself", "bash",
			`set -m; ( set -m; ( ( ` + bashOwn + ` ); : ); : )` + outer, "k=1\nouter 0\n", bashRefusal, false,
		},
		{
			"bash/a background subshell", "bash", `set -m; ( ` + bashOwn + ` ) & wait` + outer,
			"k=0\nouter 0\n", nil, false,
		},
		{
			"bash/a subshell as a pipeline's first element", "bash", `set -m; ( ` + bashOwn + ` ) | /bin/cat` + outer,
			"k=0\nouter 0\n", nil, false,
		},
		{
			"zsh/a subshell's subshell", "zsh", zshSet + `set -m; ( ( ` + zshOwn + ` ); : )` + outer,
			"k=1\nouter 0\n", zshRefusal, true,
		},
		{
			"zsh/the monitor turned on again inside", "zsh",
			zshSet + `set -m; ( set -m; ( ` + zshOwn + ` ); : )` + outer, "k=0\nouter 0\n", nil, true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			run := runInAGroup
			if c.terminal {
				run = runOnATerminal
			}
			ws, out, errs := run(t, c.dialect, c.script)
			if ws.Signaled() || ws.ExitStatus() != 0 {
				t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
			}
			if out != c.out {
				t.Errorf("wrote %q, want %q (stderr %q)", out, c.out, errs)
			}
			if c.refusal == nil && errs != "" {
				t.Errorf("wrote %q to stderr, want nothing", errs)
			}
			if c.refusal != nil && !c.refusal.MatchString(errs) {
				t.Errorf("wrote %q to stderr, want the refusal %s", errs, c.refusal)
			}
		})
	}
}

// unchecked is a row whose stderr is not this test's question: a notice for
// a body other than the parentheses the shell ran — the inner parentheses,
// named by the ones around them, or a pipeline element — which is a gap of
// its own (#7310, #7311).
const unchecked = "unchecked"

// checkGroupKillNotice checks stderr for the shape of notice want names.
func checkGroupKillNotice(t *testing.T, errs, want, command string) {
	t.Helper()
	switch want {
	case unchecked:
	case "":
		if errs != "" {
			t.Errorf("wrote %q to stderr, want nothing", errs)
		}
	case "bare":
		// The words padded to twenty-seven columns, then the command, and no
		// location or process id in front.
		words, rest, ok := strings.Cut(errs, "  ")
		if !ok || strings.HasPrefix(errs, "bash") || !strings.HasPrefix(words, "User defined signal 1") ||
			strings.TrimLeft(rest, " ") != command+"\n" || len(errs)-len(command)-1 < 27 {
			t.Errorf("wrote %q, want the bare notice for %s", errs, command)
		}
	case "words":
		if !strings.HasPrefix(errs, "User defined signal 1") || strings.Count(errs, "\n") != 1 ||
			strings.Contains(errs, "(") {
			t.Errorf("wrote %q, want the words for the signal alone", errs)
		}
	}
}

// withAFifo hands script a named pipe of its own in place of every @fifo@,
// for a row whose elements have to wait on one another. A script without
// one is returned as it is.
func withAFifo(t *testing.T, script string) string {
	t.Helper()
	if !strings.Contains(script, "@fifo@") {
		return script
	}
	path := t.TempDir() + "/fifo"
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(script, "@fifo@", "'"+path+"'")
}

// runInAGroup runs this test binary as the dialect's shell running script, as
// the leader of a process group of its own, and reports how it ended and what
// it wrote to each stream.
func runInAGroup(t *testing.T, dialect, script string) (ws syscall.WaitStatus, out, errs string) {
	t.Helper()
	return runInAGroupWith(t, dialect, script, nil)
}

// runOnATerminal is runInAGroup with the shell on a pseudo-terminal of its
// own, as the leader of a session the terminal belongs to, which is where zsh
// and dash grant `set -m`. Only its input is the terminal, so what it writes
// is read back as runInAGroup reads it.
func runOnATerminal(t *testing.T, dialect, script string) (ws syscall.WaitStatus, out, errs string) {
	t.Helper()
	control, terminal, err := pty.Open()
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	defer control.Close()
	defer terminal.Close()
	return runInAGroupWith(t, dialect, script, func(cmd *exec.Cmd) {
		cmd.Stdin = terminal
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	})
}

// runInAGroupWith is runInAGroup with setup, when given, making the last
// changes to the command before it starts.
func runInAGroupWith(
	t *testing.T, dialect, script string, setup func(*exec.Cmd),
) (ws syscall.WaitStatus, out, errs string) {
	t.Helper()
	const deadline = 30 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestASubshellThatSignalsItsOwnGroupDiesOfIt$")
	cmd.Env = testenv.WithoutRaceExitPause(append(os.Environ(), groupKillShell+"="+dialect, groupKillScript+"="+script))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	if setup != nil {
		setup(cmd)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// The whole group, so nothing the shell started outlives the test.
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	_ = cmd.Wait()
	if ctx.Err() != nil {
		// What it wrote before the kill is all there is to say where it
		// stuck, so it goes in the report.
		t.Fatalf("%s: still running after %v; stdout %q, stderr %q", script, deadline, o.String(), e.String())
	}
	ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ok {
		t.Fatal("no wait status")
	}
	return ws, o.String(), e.String()
}

// monitoredDash names dash with `set -m` granted without a terminal, which the
// real one grants only on a pseudo-terminal: the rows that need the monitor on
// inside a forked body can then run in this harness's group (#7331).
const monitoredDash = "dash-monitor"

// monitoredDashShell is the dash dialect with MonitorNeedsATerminal answered no
// and nothing else moved.
func monitoredDashShell() driver.Shell {
	sh := dashShell()
	sh.Semantics.MonitorNeedsATerminal = interp.No
	return sh
}

// `set -m` inside a body the shell forked turns job control on there in bash
// and zsh, so a group kill inside a `( … )` the body forks after it reaches
// that `( … )`'s group alone; dash turns it on in no forked body, and the kill
// reaches the outer body too (#7331). Measured 2026-12-01, bash 5.3.20 with no
// terminal and the shell in a process group of its own, dash on a
// pseudo-terminal, `set -m; trap 'echo T' USR1` in front of each line.
func TestSetMInAForkedBodyMakesItsSubshellsJobs(t *testing.T) {
	usr1 := int(syscall.SIGUSR1)
	died := "out=" + strconv.Itoa(128+usr1) + "\n"
	const trapped = `set -m; trap 'echo T' USR1; `
	for _, c := range []struct {
		name, dialect, script, out string
	}{
		{"bash/set -m inside", "bash", trapped + `( set -m; ( kill -USR1 0; echo in2 ); echo in1 ); echo out=$?`, "in1\nout=0\n"},
		{
			"bash/a level further in", "bash",
			trapped + `( set -m; ( ( kill -USR1 0; echo in3 ); echo in2 ); echo in1 ); echo out=$?`,
			"in1\nout=0\n",
		},
		{"bash/no set -m inside", "bash", trapped + `( ( kill -USR1 0; echo in2 ); echo in1 ); echo out=$?`, died},
		{"dash/set -m inside", monitoredDash, trapped + `( set -m; ( kill -USR1 0; echo in2 ); echo in1 ); echo out=$?`, died},
		{"dash/no set -m inside", monitoredDash, trapped + `( ( kill -USR1 0; echo in2 ); echo in1 ); echo out=$?`, died},
	} {
		t.Run(c.name, func(t *testing.T) {
			ws, out, errs := runInAGroup(t, c.dialect, c.script)
			if ws.Signaled() || ws.ExitStatus() != 0 {
				t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
			}
			if out != c.out {
				t.Errorf("wrote %q, want %q (stderr %q)", out, c.out, errs)
			}
		})
	}
}

// Under the monitor a `( … )` standing as a later element of a pipeline is
// that element's fork, in the pipeline's group, and leads none: its own number
// names no group, as the braces' does not. The first element leads the
// pipeline's group, and its own number names it (#7332). Measured 2026-12-01
// on bash 5.3.20 with no terminal, the shell in a process group of its own.
func TestALaterPipelineElementsParenthesesLeadNoGroup(t *testing.T) {
	const probe = `p=$BASHPID; kill -0 -- -$p 2>/dev/null; echo k=$?`
	for _, c := range []struct{ name, script, out string }{
		{"the last element", `set -m; : | ( ` + probe + ` ); echo outer $?`, "k=1\nouter 0\n"},
		{"a middle element", `set -m; : | ( ` + probe + ` ) | /bin/cat; echo outer $?`, "k=1\nouter 0\n"},
		{"the braces", `set -m; : | { ` + probe + `; }; echo outer $?`, "k=1\nouter 0\n"},
		{"the first element", `set -m; ( ` + probe + ` ) | /bin/cat; echo outer $?`, "k=0\nouter 0\n"},
		{"a job", `set -m; ( ` + probe + ` ) & wait; echo outer $?`, "k=0\nouter 0\n"},
		// Parentheses inside the element's, after a `set -m` there, are a job
		// of their own and lead their group (#7331).
		{"a job inside the element", `set -m; : | ( set -m; ( ` + probe + ` ) ); echo outer $?`, "k=0\nouter 0\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ws, out, errs := runInAGroup(t, "bash", c.script)
			if ws.Signaled() || ws.ExitStatus() != 0 {
				t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
			}
			if out != c.out {
				t.Errorf("wrote %q, want %q (stderr %q)", out, c.out, errs)
			}
		})
	}
}
