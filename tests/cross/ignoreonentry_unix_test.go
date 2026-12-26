// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cross_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/blairham/sh/driver"
	"github.com/blairham/sh/internal/testenv"
)

// ignoreOnEntryShell names the dialect a re-executed copy of this test binary
// runs as, and ignoreOnEntryScript the script it runs: set, it means "you are
// the shell".
const (
	ignoreOnEntryShell  = "SH_TEST_IGNORE_ON_ENTRY_SHELL"
	ignoreOnEntryScript = "SH_TEST_IGNORE_ON_ENTRY_SCRIPT"
)

// What a shell that is not interactive does with HUP and INT when its parent
// started it with them ignored (#7721). See interp/ignoreonentry.go and
// Semantics.TrapOverAnIgnoreOnEntry.
//
// Measured 2026-12-26 under `-c`, each shell in a process group of its own,
// started by a parent that ignores the signal: /bin/dash, GNU bash 5.3.20,
// ksh93u+, zsh 5.9.3, and BusyBox ash 1.37.0 in the pinned alpine image.
// Every row was also run with the parent leaving the signal at its default,
// where every column runs the handler and dies of the untrapped signal; the
// first row's control below is that half, and it is what says the parent's
// ignore is the thing deciding.
func TestATrapOverASignalIgnoredOnEntry(t *testing.T) {
	if name := os.Getenv(ignoreOnEntryShell); name != "" {
		refuseACoreDump()
		sh := echoShells()[name]
		os.Exit(driver.MainArgs(sh, []string{sh.Name, "-c", os.Getenv(ignoreOnEntryScript)}))
	}
	dialects := []string{"bash", "ksh", "dash", "ash", "zsh"}

	// The control first: with the parent leaving HUP at its default, the
	// untrapped signal ends every dialect, so a run that writes `alive`
	// below is the parent's ignore at work and nothing else.
	for _, name := range dialects {
		ws, out := runIgnoringOnEntry(t, name, false, "kill -s HUP $$; echo alive")
		if out == "alive\n" || !ws.Signaled() && ws.ExitStatus() == 0 {
			t.Fatalf("%s: with HUP at its default, `kill -s HUP $$` ended %v writing %q; "+
				"the probe cannot tell an ignore on entry from none", name, ws, out)
		}
	}

	all := func(out string) map[string]string {
		m := map[string]string{}
		for _, name := range dialects {
			m[name] = out
		}
		return m
	}
	for _, c := range []struct {
		name, script string
		want         map[string]string
	}{
		{
			"an untrapped signal sent by the script",
			"kill -s HUP $$; echo alive\nkill -s INT $$; echo alive",
			all("alive\nalive\n"),
		},
		{
			"the listing before any trap",
			"trap",
			map[string]string{"bash": "trap -- '' SIGHUP\ntrap -- '' SIGINT\n", "ksh": "", "dash": "", "ash": "", "zsh": ""},
		},
		{
			"a handler",
			"trap 'echo H' HUP; trap; kill -s HUP $$; echo after",
			map[string]string{
				"bash": "trap -- '' SIGHUP\ntrap -- '' SIGINT\nafter\n",
				"ksh":  "trap -- '' HUP\nafter\n",
				"dash": "trap -- 'echo H' HUP\nafter\n",
				"ash":  "trap -- 'echo H' HUP\nafter\n",
				"zsh":  "trap -- 'echo H' HUP\nH\nafter\n",
			},
		},
		{
			"a handler for INT",
			"trap 'echo H' INT; kill -s INT $$; echo after",
			map[string]string{"bash": "after\n", "ksh": "after\n", "dash": "after\n", "ash": "after\n", "zsh": "H\nafter\n"},
		},
		{
			"a handler and then a reset",
			"trap 'echo H' HUP; trap - HUP; trap; echo listed; kill -s HUP $$; echo after",
			map[string]string{
				"bash": "trap -- '' SIGHUP\ntrap -- '' SIGINT\nlisted\nafter\n",
				"ksh":  "trap -- '' HUP\nlisted\nafter\n",
				"dash": "listed\nafter\n",
				"ash":  "listed\nafter\n",
				// The reset hands HUP back to its default, and this shell's
				// untrapped HUP is an exit at 1.
				"zsh": "listed\n",
			},
		},
		{
			"a reset alone",
			"trap - HUP; trap; echo listed",
			map[string]string{
				"bash": "trap -- '' SIGHUP\ntrap -- '' SIGINT\nlisted\n",
				"ksh":  "listed\n", "dash": "listed\n", "ash": "listed\n", "zsh": "listed\n",
			},
		},
		{
			"a handler in a subshell",
			"(trap 'echo H' HUP; trap)",
			map[string]string{
				"bash": "trap -- '' SIGHUP\ntrap -- '' SIGINT\n",
				"ksh":  "trap -- '' HUP\n",
				"dash": "trap -- 'echo H' HUP\n",
				"ash":  "trap -- 'echo H' HUP\n",
				"zsh":  "trap -- 'echo H' HUP\n",
			},
		},
		{
			"a child started after a handler",
			"trap 'echo H' HUP; /bin/sh -c 'kill -s HUP $$; echo childok'",
			map[string]string{"bash": "childok\n", "ksh": "childok\n", "dash": "childok\n", "ash": "childok\n", "zsh": ""},
		},
	} {
		for _, name := range dialects {
			t.Run(c.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				ws, out := runIgnoringOnEntry(t, name, true, c.script)
				if ws.Signaled() {
					t.Errorf("killed by %v, having written %q", ws.Signal(), out)
				}
				if out != c.want[name] {
					t.Errorf("wrote %q, want %q", out, c.want[name])
				}
			})
		}
	}
}

// runIgnoringOnEntry runs script in the dialect named, as a copy of this test
// binary started by /bin/sh with HUP and INT ignored (or, with ignoring
// false, put back at their default), in a process group of its own, and
// reports how it ended and what it wrote to its standard output.
func runIgnoringOnEntry(t *testing.T, dialect string, ignoring bool, script string) (syscall.WaitStatus, string) {
	t.Helper()
	wrapper := `trap - HUP INT; exec "$@"`
	if ignoring {
		wrapper = `trap '' HUP INT; exec "$@"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", wrapper, "sh",
		os.Args[0], "-test.run=^TestATrapOverASignalIgnoredOnEntry$")
	cmd.Env = testenv.WithoutRaceExitPause(
		append(os.Environ(), ignoreOnEntryShell+"="+dialect, ignoreOnEntryScript+"="+script),
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatalf("did not finish: %q", stdout.String())
	}
	ws, _ := cmd.ProcessState.Sys().(syscall.WaitStatus)
	return ws, stdout.String()
}
