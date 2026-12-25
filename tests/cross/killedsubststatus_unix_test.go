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

// `$?` in a later word of a command, after a `$( … )` a trapped signal ended:
// ksh93 shows the status from before that substitution, where every other
// column shows what the substitution left — 256 plus the signal's number in
// ksh93, 128 plus it in bash and zsh, and dash's own status from before the
// command (Semantics.StatusSkipsTheCommandsOwnSubstitutions). The command
// itself still ends at the killed status. The handler prints nothing, so
// what is graded is `$?` alone.
//
// Measured 2026-12-25 under `-c`, each shell leading its own process group,
// against ksh93u+ 2012-08-01, bash 5.3.20, bash 3.2.57, zsh 5.9.3 and dash
// (#7608). Semantics.StatusSkipsASubstitutionItsSignalEnded.
func TestStatusPastASubstitutionASignalEndedWhereTheShellsReadIt(t *testing.T) {
	usr1 := int(syscall.SIGUSR1)
	died := strconv.Itoa(128 + usr1)
	ksh := strconv.Itoa(256 + usr1)
	const quiet = `trap : USR1; `
	for _, c := range []struct {
		src                  string
		ksh, bash, zsh, dash string
	}{
		{`false; echo $(kill -USR1 0; echo in1) out=$?`, "out=1", "out=" + died, "out=" + died, "out=1"},
		{`false; echo $(kill -USR1 $$; exit 3) out=$?`, "out=1", "out=3", "out=3", "out=1"},
		// The status from before that substitution, not the command's.
		{`false; echo $(exit 4) $(kill -USR1 0) o=$?`, "o=4", "o=" + died, "o=" + died, "o=1"},
		{
			`false; x=$(exit 4) y=$(kill -USR1 0) z=$?; echo z=$z st=$?`,
			"z=4 st=" + ksh, "z=" + died + " st=" + died, "z=" + died + " st=" + died, "z=1 st=" + died,
		},
		{`false; x=$(kill -USR1 0) y=$(echo $?); echo y=$y`, "y=1", "y=" + died, "y=" + died, "y=1"},
		{`false; echo hi >@dir@/f$(kill -USR1 0)$?; cd @dir@ && echo f*`, "f1", "f" + died, "f" + died, "f1"},
		{`false; case $(kill -USR1 0) in *) echo c=$?;; esac`, "c=1", "c=" + died, "c=" + died, "c=1"},
		// The controls: the signal decides, not the status, and the command
		// that held the substitution ends at the killed status.
		{`false; echo $(exit 3) out=$?`, "out=3", "out=3", "out=3", "out=1"},
		{`false; x=$(kill -USR1 0); echo st=$?`, "st=" + ksh, "st=" + died, "st=" + died, "st=" + died},
	} {
		for dialect, want := range map[string]string{"ksh": c.ksh, "bash": c.bash, "zsh": c.zsh, "dash": c.dash} {
			t.Run(dialect+"/"+c.src, func(t *testing.T) {
				src := strings.ReplaceAll(quiet+c.src, "@dir@", "'"+t.TempDir()+"'")
				ws, out, errs := runInAGroup(t, dialect, src)
				if ws.Signaled() || ws.ExitStatus() != 0 {
					t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
				}
				if out != want+"\n" {
					t.Errorf("wrote %q, want %q (stderr %q)", out, want+"\n", errs)
				}
			})
		}
	}
}

// When the handler runs for a trapped signal a `$( … )` sent the shell: zsh
// runs it as the substitution ends, before the command that held it, showing
// the status from before the substitution; ksh93, bash and dash run it after
// that command.
//
// Measured 2026-12-25 under `-c`, each shell leading its own process group,
// against zsh 5.9.3, ksh93u+ 2012-08-01, bash 5.3.20, bash 3.2.57 and dash
// (#7608). Semantics.HandlersForASubstitutionsOwnSignalRunAsItEnds.
func TestAHandlerForASubstitutionsOwnSignalRunsWhereTheShellsRunIt(t *testing.T) {
	usr1 := int(syscall.SIGUSR1)
	died := strconv.Itoa(128 + usr1)
	ksh := strconv.Itoa(256 + usr1)
	const trap = `trap 'echo T' USR1; `
	for _, c := range []struct {
		src                  string
		zsh, ksh, bash, dash string
	}{
		{
			trap + `echo $(kill -USR1 0; echo in1) out=$?`,
			"T\nout=" + died, "out=0\nT", "out=" + died + "\nT", "out=0\nT",
		},
		{
			trap + `false; echo $(kill -USR1 $$; echo in1) out=$?`,
			"T\nin1 out=0", "out=1\nT", "in1 out=0\nT", "in1 out=1\nT",
		},
		{
			`trap 'echo T$?' USR1; false; echo $(kill -USR1 0) o=$?`,
			"T1\no=" + died, "o=1\nT0", "o=" + died + "\nT0", "o=1\nT0",
		},
		// The handler's own command does not take the assignment's status
		// from it.
		{
			trap + `x=$(kill -USR1 0); echo st=$?`,
			"T\nst=" + died, "T\nst=" + ksh, "T\nst=" + died, "T\nst=" + died,
		},
		// The command's own redirection is in place as the substitution ends.
		{trap + `x=$(kill -USR1 $$) >/dev/null; echo b`, "b", "T\nb", "T\nb", "T\nb"},
	} {
		for dialect, want := range map[string]string{"zsh": c.zsh, "ksh": c.ksh, "bash": c.bash, "dash": c.dash} {
			t.Run(dialect+"/"+c.src, func(t *testing.T) {
				ws, out, errs := runInAGroup(t, dialect, c.src)
				if ws.Signaled() || ws.ExitStatus() != 0 {
					t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
				}
				if out != want+"\n" {
					t.Errorf("wrote %q, want %q (stderr %q)", out, want+"\n", errs)
				}
			})
		}
	}
}
