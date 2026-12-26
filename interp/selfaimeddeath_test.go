// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	. "github.com/blairham/sh/interp"
)

// selfAimedSem is killSem with the two answers this file is about, and the
// 256-plus encoding where a case asks for it so that a status the death made
// cannot be mistaken for one a command left.
func selfAimedSem(nextCommand, functionKilled Answer) Semantics {
	s := exitTrapDeathSem(No, No)
	s.SelfAimedDeathIsTakenAtTheNextCommand = nextCommand
	s.DeathInAFunctionEndsTheCallAsKilled = functionKilled
	return s
}

// The `$?` the EXIT trap reads after the shell sent itself a fatal signal is
// what `kill` and the `!` around it left in one dialect, and the status the
// `kill` began with in the other (#7062).
//
// Measured 2026-10-30, `trap 'echo "bye $?"' EXIT; (exit 7)` and then the
// line, each shell in a process group of its own: bash 5.3, bash 3.2 and bash
// called `sh` take the death at the next command and read the first column;
// ksh93 takes it as `kill` returns and reads the second. None of them runs
// what follows the `kill`, and every one dies of TERM. This shell wrote `bye
// 143` in all of them.
func TestTheExitTrapOfASelfAimedDeathReadsWhereTheShellTookIt(t *testing.T) {
	const trap = `trap 'echo "bye $?"' EXIT; (exit 7); `
	for _, tc := range []struct {
		name, src string
		yes, no   string
	}{
		{"kill", "kill -TERM $$; echo after", "bye 0\n", "bye 7\n"},
		{"a negated kill", "! kill -TERM $$; echo after", "bye 1\n", "bye 7\n"},
		{"an and list", "kill -TERM $$ && echo and; echo after", "bye 0\n", "bye 7\n"},
		{"after false", "false; kill -TERM $$; echo after", "bye 0\n", "bye 1\n"},
		{"the last command", "kill -TERM $$", "bye 0\n", "bye 7\n"},
		// What the shell held as `kill` ran is the substitution's.
		{"a substitution in the operands", "kill -TERM $(exit 4) $$; echo after", "bye 0\n", "bye 4\n"},
		// The next command is after the `!` in the first and before it in
		// the second, so the group ending is what decides.
		{"a negated group", "! { kill -TERM $$; }; echo after", "bye 1\n", "bye 7\n"},
		{"a negated group that goes on", "! { kill -TERM $$; echo in; }; echo after", "bye 0\n", "bye 7\n"},
		// The definition is the command before the `kill` here, and leaves 0.
		{"a negated call", "f() { kill -TERM $$; }; ! f; echo after", "bye 1\n", "bye 0\n"},
		// A copy's: the shell held 7 when it made the copy, and the copy
		// ran on to 0 under this vector's SubshellRunsOnAfterSignalingTheShell.
		{"a subshell", "(kill -TERM $$); echo after", "bye 7\n", "bye 0\n"},
		{"a substitution", "x=$(kill -TERM $$); echo after", "bye 7\n", "bye 0\n"},
		{"a subshell after true", "true && (kill -TERM $$; exit 4); echo after", "bye 0\n", "bye 4\n"},
		// The end of a text the shell reads takes it, before the `!` around
		// the command that read it: bash 5.3 writes `bye 0` and `bye 1`
		// here where a function's body gives `bye 1` for the same `!`, and
		// bash 3.2 waits for the next command (#7146).
		{"a negated eval", "! eval 'kill -TERM $$'; echo after", "bye 0\n", "bye 7\n"},
		{"a negated eval of a negated kill", "! eval '! kill -TERM $$'; echo after", "bye 1\n", "bye 7\n"},
		{"an eval in a group", "! { eval 'kill -TERM $$'; }; echo after", "bye 0\n", "bye 7\n"},
		{
			"a trap action", "trap '(exit 4); kill -TERM $$' USR1; ! kill -USR1 $$; echo after",
			"bye 0\n", "bye 4\n",
		},
	} {
		for _, answer := range []Answer{Yes, No} {
			t.Run(tc.name+"/"+answer.String(), func(t *testing.T) {
				want := leaving{out: tc.no, status: 143, died: syscall.SIGTERM}
				if answer == Yes {
					want.out = tc.yes
				}
				sem := selfAimedSem(answer, No)
				sem.SignalHandlerSeesTheNegatedStatus = No
				sem.SignalHandlerSeesEarlierStatus = No
				got, _ := leavingBy(t, trap+tc.src, sem, 0, false)
				if got != want {
					t.Errorf("ended %+v, want %+v", got, want)
				}
			})
		}
	}
}

// `kill` finishes its operands when the shell has caught the signal it sent
// itself to run an EXIT trap, and complains about the one after `$$` that
// names nothing; with no EXIT trap the shell dies as it sends, and the
// complaint never comes. Measured 2026-10-30 with `kill -TERM $$ 99999999`:
// bash 5.3, bash 3.2 and ksh93 write it with the trap and not without, and
// zsh and dash, which run no EXIT trap on a death, write it in neither (#7062).
func TestKillFinishesItsOperandsWhenTheShellCaughtItsOwnSignal(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		complains bool
		want      leaving
	}{
		{
			name:      "with an EXIT trap",
			src:       `trap 'echo "bye $?"' EXIT; kill -TERM $$ 99999999; echo after`,
			complains: true,
			want:      leaving{out: "bye 0\n", status: 143, died: syscall.SIGTERM},
		},
		{
			name: "without one",
			src:  `kill -TERM $$ 99999999; echo after`,
			want: leaving{status: 143, died: syscall.SIGTERM},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// KillStatusAnySuccess, so that the status `kill` returns is not
			// itself the evidence: one target answered, and that is 0.
			sem := selfAimedSem(Yes, No)
			sem.KillStatus = KillStatusAnySuccess
			got, _ := leavingBy(t, tc.src, sem, 0, false)
			if complained := strings.Contains(got.errs, "99999999"); complained != tc.complains {
				t.Errorf("complained about the second operand: %v, want %v (%q)", complained, tc.complains, got.errs)
			}
			got.errs = ""
			if got != tc.want {
				t.Errorf("ended %+v, want %+v", got, tc.want)
			}
		})
	}
}

// Inside a function the EXIT trap of a death reads the status of a command
// killed by the signal in one dialect, however the death came, and what it
// would have read at the top in the others (#7062).
//
// Measured 2026-10-30, `trap 'echo "bye $?"' EXIT` and the line, each shell in
// a process group of its own: ksh93 writes `bye 271` for a `kill` in the
// function, two calls deep, from a `( … )` in it, and from `/bin/kill` in
// another process while the function waits for a program, and `bye 7` for the
// same `kill` at the top; bash 5.3 and 3.2 write what they write at the top.
// Taken as `kill` returns here, ksh93's way, so the call is still standing
// when the death is; `offer` is a builtin and leaves 0 behind it.
func TestADeathInAFunctionReadsAsTheCallKilledInOneDialect(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		outside   bool
		yes, no   string
	}{
		{
			name: "kill", src: "f() { (exit 7); kill -TERM $$; echo inf; }; f; echo after",
			yes: "bye 271\n", no: "bye 7\n",
		},
		{
			name: "two calls deep", src: "g() { (exit 7); kill -TERM $$; }; f() { g; }; f; echo after",
			yes: "bye 271\n", no: "bye 7\n",
		},
		{
			name: "a subshell's kill", src: "f() { (exit 7); (kill -TERM $$); echo inf; }; f; echo after",
			yes: "bye 271\n", no: "bye 0\n",
		},
		{
			name: "from outside", src: "f() { (exit 7); offer; echo inf; }; f; echo after", outside: true,
			yes: "bye 271\n", no: "bye 0\n",
		},
		{name: "at the top", src: "(exit 7); kill -TERM $$; echo after", yes: "bye 7\n", no: "bye 7\n"},
	} {
		for _, answer := range []Answer{Yes, No} {
			t.Run(tc.name+"/"+answer.String(), func(t *testing.T) {
				sem := selfAimedSem(No, answer)
				sem.SignalDeathStatusIsTwoFiftySix = Yes
				want := leaving{out: tc.no, status: 143, died: syscall.SIGTERM}
				if answer == Yes {
					want.out = tc.yes
				}
				got, _ := leavingBy(t, `trap 'echo "bye $?"' EXIT; `+tc.src, sem, syscall.SIGTERM, tc.outside)
				if got != want {
					t.Errorf("ended %+v, want %+v", got, want)
				}
			})
		}
	}
}

// A death that lands while a `.` file runs reads, in the dialect where a death
// in a function reads as the call killed, the bare signal number where no
// `eval` text encloses the file, and 256 plus it where one does — and in the
// other dialects what it would read at the top (#7146).
//
// Measured 2026-12-26 on ksh93u+ 2012-08-01, `trap 'echo "bye $?"' EXIT;
// (exit 7)` and the line, each shell in a process group of its own: `. ./f`
// with `kill -TERM $$` in f is `bye 15`, with USR2 `bye 31` on macOS, `eval '.
// ./f'` is `bye 271`, `f() { . ./f; }; f` is `bye 15`, and a file whose own
// `eval` sources f is `bye 15`. bash 5.3 and 3.2 write `bye 0` for the first.
// From outside, with the shell in a loop the file runs, the file is `bye 15`
// and `eval` around it `bye 271`.
func TestADeathInASourcedFileReadsTheSignalNumberInOneDialect(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	kill := write("kill", "kill -TERM $$\n")
	usr2 := write("usr2", "kill -USR2 $$\n")
	copied := write("copy", "(kill -TERM $$)\n")
	evaled := write("eval", "eval '. "+kill+"'\n")
	offer := write("offer", "offer; echo inf\n")
	offerLast := write("offerlast", "offer\n")
	for _, tc := range []struct {
		name, src string
		sig       syscall.Signal
		outside   bool
		yes, no   string
	}{
		{name: "a file", src: ". " + kill, yes: "bye 15\n", no: "bye 7\n"},
		{
			name: "another signal", src: ". " + usr2, sig: syscall.SIGUSR2,
			yes: fmt.Sprintf("bye %d\n", int(syscall.SIGUSR2)), no: "bye 7\n",
		},
		{name: "inside an eval", src: "eval '. " + kill + "'", yes: "bye 271\n", no: "bye 7\n"},
		{name: "inside a function", src: "f() { (exit 7); . " + kill + "; }; f", yes: "bye 15\n", no: "bye 7\n"},
		{name: "an eval inside the file", src: ". " + evaled, yes: "bye 15\n", no: "bye 7\n"},
		// The copy is the file's last command, so its death is the shell's
		// before the file ends.
		{name: "a subshell's kill", src: ". " + copied, yes: "bye 15\n", no: "bye 0\n"},
		{name: "from outside", src: ". " + offer, outside: true, yes: "bye 15\n", no: "bye 0\n"},
		// Landing in the file's last command, so the file is still standing
		// when the death is taken, at its end rather than after it (#7730).
		{name: "from outside in the last command", src: ". " + offerLast, outside: true, yes: "bye 15\n", no: "bye 0\n"},
		{
			name: "from outside inside an eval", src: "eval '. " + offer + "'", outside: true,
			yes: "bye 271\n", no: "bye 0\n",
		},
	} {
		for _, answer := range []Answer{Yes, No} {
			t.Run(tc.name+"/"+answer.String(), func(t *testing.T) {
				sig := tc.sig
				if sig == 0 {
					sig = syscall.SIGTERM
				}
				sem := selfAimedSem(No, answer)
				sem.SignalDeathStatusIsTwoFiftySix = Yes
				want := leaving{out: tc.no, status: 128 + int(sig), died: sig}
				if answer == Yes {
					want.out = tc.yes
				}
				src := `trap 'echo "bye $?"' EXIT; (exit 7); ` + tc.src + "; echo after"
				got, _ := leavingBy(t, src, sem, sig, tc.outside)
				if got != want {
					t.Errorf("ended %+v, want %+v", got, want)
				}
			})
		}
	}
}

// A death that lands while a trap action other than EXIT's runs reads, in the
// dialect where a death in a function reads as the call killed, as the action
// killed by the signal — unless the action has called a function or read a `.`
// file of its own, or the signal is INT, where it reads the status the action
// began with. A `.` file the action runs inside decides first. The other
// dialects read what they would read at the top (#7730).
//
// Measured 2026-12-26 on ksh93u+ 2012-08-01, `-c`, a script file and standard
// input alike, `trap 'echo "bye $?"' EXIT; (exit 7)` and the line: the rows'
// `yes` column. See Runner.deathInATrapActionShows. Taken as `kill` returns
// here, ksh93's way; `offer` is a builtin and leaves 0 behind it.
func TestADeathInATrapActionReadsAsACallInOneDialect(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	kill := write("kill", "(exit 3); kill -TERM $$\n")
	usr1 := write("usr1", "kill -USR1 $$\n:\n")
	for _, tc := range []struct {
		name, src string
		sig       syscall.Signal
		outside   bool
		yes, no   string
	}{
		{name: "a signal's action", src: "trap 'kill -TERM $$' USR1; kill -USR1 $$", yes: "bye 271\n", no: "bye 0\n"},
		{
			name: "a status in the action", src: "trap '(exit 4); kill -TERM $$' USR1; kill -USR1 $$",
			yes: "bye 271\n", no: "bye 4\n",
		},
		{name: "an ERR action", src: "trap 'kill -TERM $$' ERR; (exit 5)", yes: "bye 271\n", no: "bye 5\n"},
		{
			name: "an eval in the action", src: `trap 'eval "kill -TERM \$\$"' USR1; kill -USR1 $$`,
			yes: "bye 271\n", no: "bye 0\n",
		},
		// The copy is the action's last command, so its death is the
		// shell's before the action ends.
		{name: "a subshell's kill", src: "trap '(kill -TERM $$)' USR1; kill -USR1 $$", yes: "bye 271\n", no: "bye 0\n"},
		{
			name: "from outside in the last command", src: "trap 'offer' ERR; (exit 5)", outside: true,
			yes: "bye 271\n", no: "bye 0\n",
		},
		// INT, or a call or a file the action entered: the status the action
		// began with, which is what `kill -USR1` left. An ERR action ends
		// instead: see TestADeathInAnErrActionEndsTheActionInOneDialect.
		{
			name: "an interrupt", src: "trap '(exit 4); kill -INT $$' USR1; (exit 5); kill -USR1 $$",
			sig: syscall.SIGINT, yes: "bye 0\n", no: "bye 4\n",
		},
		{
			name: "a call in the action",
			src:  "g() { (exit 3); kill -TERM $$; }; trap '(exit 4); g' USR1; (exit 5); kill -USR1 $$",
			yes:  "bye 0\n", no: "bye 3\n",
		},
		{
			name: "a file in the action", src: "trap '. " + kill + "' USR1; (exit 5); kill -USR1 $$",
			yes: "bye 0\n", no: "bye 3\n",
		},
		// Inside a call, and the action's call still decides.
		{
			name: "a call in the action inside a call",
			src:  "g() { (exit 3); kill -TERM $$; }; trap g USR1; f() { kill -USR1 $$; :; }; (exit 5); f",
			yes:  "bye 0\n", no: "bye 3\n",
		},
		// A `.` file outside the action decides first, as it decides alone.
		{name: "inside a file", src: "trap 'kill -TERM $$' USR1; . " + usr1, yes: "bye 15\n", no: "bye 0\n"},
		{
			name: "inside an eval'd file", src: "trap 'kill -TERM $$' USR1; eval '. " + usr1 + "'",
			yes: "bye 271\n", no: "bye 0\n",
		},
	} {
		for _, answer := range []Answer{Yes, No} {
			t.Run(tc.name+"/"+answer.String(), func(t *testing.T) {
				sig := tc.sig
				if sig == 0 {
					sig = syscall.SIGTERM
				}
				sem := selfAimedSem(No, answer)
				sem.SignalDeathStatusIsTwoFiftySix = Yes
				// The rest the lines ask, answered as ksh93 answers them.
				sem.TrapHasErrCondition = Yes
				sem.SignalHandlerSeesEarlierStatus = No
				sem.SourcedFileRunsWhatItParsed = No
				want := leaving{out: tc.no, status: 128 + int(sig), died: sig}
				if answer == Yes {
					want.out = tc.yes
				}
				src := `trap 'echo "bye $?"' EXIT; (exit 7); ` + tc.src + "; echo after"
				got, _ := leavingBy(t, src, sem, sig, tc.outside)
				if got != want {
					t.Errorf("ended %+v, want %+v", got, want)
				}
			})
		}
	}
}

// A death that lands in an ERR action, inside a function or a `.` file the
// action entered or by INT, ends the action rather than the shell in the
// dialect where a death in a function reads as the call killed: nothing after
// it in the action runs, and the command that failed goes on as after any ERR
// action. The other dialects die of it (#7749).
//
// Measured 2026-12-26 on ksh93u+ 2012-08-01, `-c`, a script file and standard
// input alike, `trap 'echo "bye $?"' EXIT` and the line: the rows' `yes`
// column, with no death. See Runner.endTheErrActionOnADeath.
func TestADeathInAnErrActionEndsTheActionInOneDialect(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	kill := write("kill", "(exit 3); kill -TERM $$; echo inf\n")
	fails := write("fails", "false; echo \"inf $?\"\n")
	const g = "g() { (exit 3); kill -TERM $$; echo ing; }; "
	for _, tc := range []struct {
		name, src string
		sig       syscall.Signal
		outside   bool
		yes       leaving
		no        string
	}{
		{
			name: "a call in the action", src: g + `trap 'g; echo in' ERR; false; echo "after $?"`,
			yes: leaving{out: "after 1\nbye 0\n"}, no: "bye 3\n",
		},
		{
			name: "an interrupt", src: `trap '(exit 4); kill -INT $$; echo in' ERR; false; echo "after $?"`,
			sig: syscall.SIGINT, yes: leaving{out: "after 1\nbye 0\n"}, no: "bye 4\n",
		},
		{
			name: "a file in the action", src: "trap '. " + kill + `; echo in' ERR; false; echo "after $?"`,
			yes: leaving{out: "after 1\nbye 0\n"}, no: "bye 3\n",
		},
		{
			name: "inside a call", src: g + `trap g ERR; h() { false; echo "inh $?"; }; h; echo "after $?"`,
			yes: leaving{out: "inh 1\nafter 0\nbye 0\n"}, no: "bye 3\n",
		},
		{
			name: "inside a file", src: g + "trap g ERR; . " + fails + `; echo "after $?"`,
			yes: leaving{out: "inf 1\nafter 0\nbye 0\n"}, no: "bye 3\n",
		},
		{
			name: "the last command", src: g + "trap g ERR; (exit 5)",
			yes: leaving{out: "bye 5\n", status: 5}, no: "bye 3\n",
		},
		{
			name: "from outside", src: `h() { offer; echo inh; }; trap h ERR; false; echo "after $?"`, outside: true,
			yes: leaving{out: "after 1\nbye 0\n"}, no: "bye 0\n",
		},
	} {
		for _, answer := range []Answer{Yes, No} {
			t.Run(tc.name+"/"+answer.String(), func(t *testing.T) {
				sig := tc.sig
				if sig == 0 {
					sig = syscall.SIGTERM
				}
				sem := errActionDeathSem(answer)
				want := leaving{out: tc.no, status: 128 + int(sig), died: sig}
				if answer == Yes {
					want = tc.yes
				}
				src := `trap 'echo "bye $?"' EXIT; ` + tc.src
				got, _ := leavingBy(t, src, sem, sig, tc.outside)
				if got != want {
					t.Errorf("ended %+v, want %+v", got, want)
				}
			})
		}
	}
}

// The shell still dies of a death in an ERR action where it has caught
// nothing — no EXIT trap — and where `set -e` stops it for the failure the
// action ran for: ksh93u+ dies of TERM for `trap g ERR; false; echo after` with
// no EXIT trap, and for `set -e; trap g ERR; (exit 5)` with one, g sending
// TERM (#7749).
func TestADeathInAnErrActionStillEndsTheShellWhereNothingCatchesIt(t *testing.T) {
	const g = "g() { kill -TERM $$; }; trap g ERR; "
	for _, src := range []string{
		g + "false; echo after",
		`trap 'echo "bye $?"' EXIT; set -e; ` + g + "(exit 5); echo after",
	} {
		t.Run(src, func(t *testing.T) {
			got, _ := leavingBy(t, src, errActionDeathSem(Yes), syscall.SIGTERM, false)
			if got.died != syscall.SIGTERM || strings.Contains(got.out, "after") {
				t.Errorf("ended %+v, want killed by TERM before `after`", got)
			}
		})
	}
}

// Under `set -e` the shell stops for the failure an ERR action ran for, and
// a death that ended the action decides how: the innermost text the death
// landed in, a function or a `.` file the action entered, and whether the
// signal is INT. A function, or INT, reads as killed — 256 plus the signal,
// and the shell dies of it; a `.` file reads as the signal's number, and the
// shell exits with it (#7757).
//
// Measured 2026-12-26 on ksh93u+ 2012-08-01, `-c`, a script file and standard
// input alike, `trap 'echo "bye $?"' EXIT; set -e` and the line. See
// Runner.errActionDeathShows.
func TestADeathInAnErrActionUnderErrexitStopsWithWhatItLeft(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	term := write("term", "kill -TERM $$; echo inf\n")
	hup := write("hup", "kill -HUP $$\n")
	intr := write("int", "kill -INT $$\n")
	calls := write("calls", "g\n")
	fails := write("fails", "false; echo inf\n")
	const g = "g() { kill -TERM $$; echo ing; }; "
	exits := func(n int) leaving { return leaving{out: "bye " + strconv.Itoa(n) + "\n", status: n} }
	dies := func(sig syscall.Signal) leaving {
		return leaving{out: "bye " + strconv.Itoa(256+int(sig)) + "\n", status: 128 + int(sig), died: sig}
	}
	for _, tc := range []struct {
		name, src string
		want      leaving
	}{
		{name: "a call", src: g + "trap 'g; echo in' ERR; (exit 5); echo after", want: dies(syscall.SIGTERM)},
		{name: "a file", src: "trap '. " + term + "; echo in' ERR; (exit 5); echo after", want: exits(15)},
		{name: "a file sending HUP", src: "trap '. " + hup + "' ERR; (exit 5)", want: exits(1)},
		{name: "a file in an eval", src: `trap 'eval ". ` + term + `"' ERR; (exit 5)`, want: exits(15)},
		// The signal held, the innermost text changed: a file calling g.
		{name: "a file calling a call", src: g + "trap '. " + calls + "' ERR; (exit 5)", want: dies(syscall.SIGTERM)},
		{name: "a call reading a file", src: "g() { . " + term + "; }; trap g ERR; (exit 5)", want: exits(15)},
		// The text held, the signal changed: INT reads as killed in a file.
		{name: "a file sending INT", src: "trap '. " + intr + "' ERR; (exit 5)", want: dies(syscall.SIGINT)},
		{name: "an interrupt", src: "trap 'kill -INT $$; echo in' ERR; false; echo after", want: dies(syscall.SIGINT)},
		{
			name: "inside a call", src: "trap '. " + term + "' ERR; h() { false; echo inh; }; h; echo after",
			want: exits(15),
		},
		{name: "inside a file", src: "trap '. " + term + "' ERR; . " + fails + "; echo after", want: exits(15)},
		{name: "set -e in the action", src: "set +e; trap 'set -e; . " + term + "' ERR; false; echo after", want: exits(15)},
		{
			name: "set +e in the action", src: g + `trap 'set +e; g' ERR; false; echo "after $?"`,
			want: leaving{out: "after 1\nbye 0\n"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sig := tc.want.died
			if sig == 0 {
				sig = syscall.SIGTERM
			}
			// What else the stop asks, answered as ksh93 answers it.
			sem := errActionDeathSem(Yes)
			sem.HangupIsAnOrderlyExit = No
			sem.StopInsideACallRunsTheExitTrapInsideIt = No
			sem.ExitTrapRunsInsideTheExitingText = No
			sem.ErrexitStopShowsTheExitTrapTheCallsWithoutTheirLocals = No
			src := `trap 'echo "bye $?"' EXIT; set -e; ` + tc.src
			got, _ := leavingBy(t, src, sem, sig, false)
			if got != tc.want {
				t.Errorf("ended %+v, want %+v", got, tc.want)
			}
		})
	}
}

// Under `set -e` a death the shell's own `kill` sends it, outside any trap
// action, follows the same rule: the innermost function or `.` file decides,
// an `eval` between not counted. A `.` file reads as the signal's number and
// the shell exits with it; a function, or INT, reads as killed. With `set -e`
// off, or suppressed around the `.`, the shell dies as it did (#7760).
//
// Measured 2026-12-26 on ksh93u+ 2012-08-01, `-c`, a script file and standard
// input alike, `trap 'echo "bye $?"' EXIT` and the line. See
// Runner.deathUnderErrexitShows.
func TestASelfAimedDeathUnderErrexitStopsWithWhatItLeft(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	term := write("term", "kill -TERM $$; echo inf\n")
	hup := write("hup", "kill -HUP $$\n")
	intr := write("int", "kill -INT $$\n")
	calls := write("calls", "g\n")
	const g = "g() { kill -TERM $$; echo ing; }; "
	exits := func(n int) leaving { return leaving{out: "bye " + strconv.Itoa(n) + "\n", status: n} }
	dies := func(shown int, sig syscall.Signal) leaving {
		return leaving{out: "bye " + strconv.Itoa(shown) + "\n", status: 128 + int(sig), died: sig}
	}
	for _, tc := range []struct {
		name, src string
		want      leaving
	}{
		{name: "a file", src: "set -e; . " + term + "; echo after", want: exits(15)},
		{name: "a file sending HUP", src: "set -e; . " + hup, want: exits(1)},
		{name: "a file in an eval", src: `set -e; eval ". ` + term + `"`, want: exits(15)},
		{name: "a call reading a file", src: "set -e; f() { . " + term + "; }; f", want: exits(15)},
		{name: "set -e in the file", src: ". " + write("late", "set -e; kill -TERM $$\n") + "; echo after", want: exits(15)},
		// The signal held, the innermost text changed: a file calling g.
		{name: "a file calling a call", src: "set -e; " + g + ". " + calls, want: dies(271, syscall.SIGTERM)},
		{name: "a call", src: "set -e; " + g + "g; echo after", want: dies(271, syscall.SIGTERM)},
		// The text held, the signal changed: INT reads as killed in a file.
		{name: "a file sending INT", src: "set -e; . " + intr, want: dies(258, syscall.SIGINT)},
		// The text and the signal held, `set -e` off or suppressed.
		{name: "without set -e", src: ". " + term + "; echo after", want: dies(15, syscall.SIGTERM)},
		{name: "an eval without set -e", src: `eval ". ` + term + `"`, want: dies(271, syscall.SIGTERM)},
		{name: "a tested file", src: "set -e; if . " + term + "; then :; fi", want: dies(15, syscall.SIGTERM)},
		{
			name: "set +e in the file", src: "set -e; . " + write("off", "set +e; kill -TERM $$\n"),
			want: dies(15, syscall.SIGTERM),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sig := tc.want.died
			if sig == 0 {
				sig = syscall.SIGTERM
			}
			sem := errActionDeathSem(Yes)
			sem.HangupIsAnOrderlyExit = No
			sem.StopInsideACallRunsTheExitTrapInsideIt = No
			sem.ExitTrapRunsInsideTheExitingText = No
			sem.ErrexitStopShowsTheExitTrapTheCallsWithoutTheirLocals = No
			got, _ := leavingBy(t, `trap 'echo "bye $?"' EXIT; `+tc.src, sem, sig, false)
			if got != tc.want {
				t.Errorf("ended %+v, want %+v", got, tc.want)
			}
		})
	}
}

// Under `set -e`, live and not suppressed around a `( … )` the shell runs in
// its own process, a death the copy's `kill` sends the shell is taken as the
// shell's own is, in the dialect that takes its own as `kill` returns: the
// EXIT trap reads what the copy held as its `kill` ran, wherever the copy
// stands, unless the signal is INT. With `set -e` off, suppressed, or the
// copy a substitution, it reads the copy's death as before (#7762).
//
// Measured 2026-12-26 on ksh93u+ 2012-08-01, `-c`, five runs each, `trap
// 'echo "bye $?"' EXIT` and the line. See Runner.copysSelfAimedDeathShows.
func TestACopysDeathUnderErrexitReadsWhatTheCopyHeld(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "kc")
	if err := os.WriteFile(file, []byte("! true; (kill -TERM $$); echo inf\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dies := func(shown int, sig syscall.Signal) leaving {
		return leaving{out: "bye " + strconv.Itoa(shown) + "\n", status: 128 + int(sig), died: sig}
	}
	for _, tc := range []struct {
		name, src string
		want      leaving
	}{
		{name: "a subshell", src: "set -e; ! true; (kill -TERM $$); echo after", want: dies(1, syscall.SIGTERM)},
		// The copy held, `set -e` changed: off, and suppressed around it.
		{name: "without set -e", src: "! true; (kill -TERM $$); echo after", want: dies(271, syscall.SIGTERM)},
		{name: "an and list", src: "set -e; ! true; (kill -TERM $$) && :; echo after", want: dies(271, syscall.SIGTERM)},
		{name: "set -e in the copy", src: "! true; (set -e; kill -TERM $$)", want: dies(271, syscall.SIGTERM)},
		// `set -e` held, what the copy held at its `kill` changed.
		{name: "true in the copy", src: "set -e; ! true; (true; kill -TERM $$)", want: dies(0, syscall.SIGTERM)},
		{name: "false in the copy", src: "set -e; (! true; kill -TERM $$)", want: dies(1, syscall.SIGTERM)},
		{name: "a substitution in the operands", src: "set -e; (kill -TERM $(exit 4) $$)", want: dies(4, syscall.SIGTERM)},
		{name: "set +e in the copy", src: "set -e; ! true; (set +e; kill -TERM $$)", want: dies(0, syscall.SIGTERM)},
		{name: "a nested copy", src: "set -e; ! true; ( (kill -TERM $$) )", want: dies(1, syscall.SIGTERM)},
		{name: "a pipeline's last element", src: "set -e; : | (! true; kill -TERM $$)", want: dies(1, syscall.SIGTERM)},
		// Wherever the copy stands.
		{name: "in a function", src: "set -e; g() { ! true; (kill -TERM $$); }; g", want: dies(1, syscall.SIGTERM)},
		{name: "in a file", src: "set -e; . " + file, want: dies(1, syscall.SIGTERM)},
		{name: "in a file in an eval", src: `set -e; eval ". ` + file + `"`, want: dies(1, syscall.SIGTERM)},
		// The signal changed: INT reads as killed.
		{name: "HUP", src: "set -e; ! true; (kill -HUP $$)", want: dies(1, syscall.SIGHUP)},
		{name: "INT", src: "set -e; ! true; (kill -INT $$)", want: dies(258, syscall.SIGINT)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sem := errActionDeathSem(Yes)
			sem.HangupIsAnOrderlyExit = No
			sem.SubshellRunsOnAfterSignalingTheShell = No
			sem.ErrExitEntersACommandSubstitution = Yes
			sem.StopInsideACallRunsTheExitTrapInsideIt = No
			sem.ExitTrapRunsInsideTheExitingText = No
			sem.ErrexitStopShowsTheExitTrapTheCallsWithoutTheirLocals = No
			got, _ := leavingBy(t, `trap 'echo "bye $?"' EXIT; `+tc.src, sem, tc.want.died, false)
			if got != tc.want {
				t.Errorf("ended %+v, want %+v", got, tc.want)
			}
		})
	}
}

// A death a copy's `kill` sends the shell is taken as the copy ends, in the
// dialect that answers a copy inside its own redirections, so the EXIT trap
// reads what the copy ended with even where an `if`, a `!` or a `while`
// around it changes `$?` before the next command. Where the copy is answered
// at a later moment the death still waits for the next command (#7764).
//
// Measured 2026-12-26 on ksh93u+ 2012-08-01, five runs each under `-c`, as a
// script file and on standard input, `trap 'echo "bye $?"' EXIT` and the
// line; USR1 read 286 there, 256 plus its number on macOS. See
// Runner.noteACopysArrival.
func TestACopysDeathIsTakenAsTheCopyEnds(t *testing.T) {
	dies := func(shown int, sig syscall.Signal) leaving {
		return leaving{out: "bye " + strconv.Itoa(shown) + "\n", status: 128 + int(sig), died: sig}
	}
	for _, tc := range []struct {
		name, src string
		moment    CopysSignalMoment
		want      leaving
	}{
		// The copy held, whether the compound around it changes `$?` varied.
		{"a group", "{ (kill -TERM $$); }", CopysSignalInsideItsRedirections, dies(271, syscall.SIGTERM)},
		{"an if", "if (kill -TERM $$); then :; fi", CopysSignalInsideItsRedirections, dies(271, syscall.SIGTERM)},
		{"a group in an if", "if { (kill -TERM $$); }; then :; fi", CopysSignalInsideItsRedirections, dies(271, syscall.SIGTERM)},
		{"after exit 5", "(exit 5); if (kill -TERM $$); then :; fi", CopysSignalInsideItsRedirections, dies(271, syscall.SIGTERM)},
		{"a negation", "! true; ! (kill -TERM $$)", CopysSignalInsideItsRedirections, dies(271, syscall.SIGTERM)},
		{"a negation in an if", "if ! (kill -TERM $$); then echo then; fi", CopysSignalInsideItsRedirections, dies(271, syscall.SIGTERM)},
		{"a while", "while (kill -TERM $$); do :; done", CopysSignalInsideItsRedirections, dies(271, syscall.SIGTERM)},
		{"HUP", "if (kill -HUP $$); then :; fi", CopysSignalInsideItsRedirections, dies(257, syscall.SIGHUP)},
		{"USR1", "if (kill -USR1 $$); then :; fi", CopysSignalInsideItsRedirections, dies(256+int(syscall.SIGUSR1), syscall.SIGUSR1)},
		{"INT", "if (kill -INT $$); then :; fi", CopysSignalInsideItsRedirections, dies(258, syscall.SIGINT)},
		// The moment varied: a later one leaves the death to the next command.
		{"an if, answered as a command ends", "if (kill -TERM $$); then :; fi", CopysSignalAsACommandEnds, dies(0, syscall.SIGTERM)},
		{"a negation, answered as a command ends", "! (kill -TERM $$)", CopysSignalAsACommandEnds, dies(0, syscall.SIGTERM)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sem := errActionDeathSem(Yes)
			sem.HangupIsAnOrderlyExit = No
			sem.SubshellRunsOnAfterSignalingTheShell = No
			sem.CopysSignalIsAnswered = tc.moment
			got, _ := leavingBy(t, `trap 'echo "bye $?"' EXIT; `+tc.src, sem, tc.want.died, false)
			if got != tc.want {
				t.Errorf("ended %+v, want %+v", got, tc.want)
			}
		})
	}
}

// errActionDeathSem is selfAimedSem answered as ksh93 answers the rest of
// what an ERR action's death asks, with answer for whether a death in a
// function reads as the call killed.
func errActionDeathSem(answer Answer) Semantics {
	sem := selfAimedSem(No, answer)
	sem.SignalDeathStatusIsTwoFiftySix = Yes
	sem.TrapHasErrCondition = Yes
	sem.ErrTrapRunsInsideFunctions = Yes
	sem.ErrTrapRefiresForTheCommandItFiredInside = ErrTrapAlwaysRefires
	sem.SourcedFileRunsWhatItParsed = No
	return sem
}
