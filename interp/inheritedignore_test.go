// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"os"
	"os/signal"
	"strings"
	"syscall"
	"testing"

	"github.com/blairham/sh/interp"
)

// Semantics.SubshellPassesAnInheritedIgnoreOn, both answers, through a shell
// that owns its process: Yes hands the ignore a subshell only inherited to the
// commands it starts, No keeps it for the subshell and gives them the default.
// The subshell's own ignore reaches them under either answer, which is the
// control (#7088).
func TestASubshellsInheritedIgnoreReachesItsCommandsByTheAxis(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skipf("no /bin/sh to raise a signal at itself: %v", err)
	}
	restoreDispositionsAfter(t, []string{"USR1"})
	const probe = "/bin/sh -c 'kill -USR1 $$; echo alive-$((6*7))'"
	for _, tc := range []struct {
		name     string
		passes   interp.Answer
		src      string
		survives bool
	}{
		{"inherited, passed on", interp.Yes, "trap '' USR1; (" + probe + ")", true},
		{"inherited, withheld", interp.No, "trap '' USR1; (" + probe + ")", false},
		{"inherited, withheld in a substitution", interp.No, "trap '' USR1; x=$(" + probe + "); echo \"$x\"", false},
		{"inherited, withheld two subshells down", interp.No, "trap '' USR1; ( (" + probe + ") )", false},
		{"the subshell's own, under No", interp.No, "(trap '' USR1; " + probe + ")", true},
		{"the top level's own, under No", interp.No, "trap '' USR1; " + probe, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _ := runUnderBashWith(t, tc.src+"\necho ran\n", func(r *interp.Runner) {
				ownsTheProcess(r)
				r.Semantics.SubshellPassesAnInheritedIgnoreOn = tc.passes
			})
			if !strings.Contains(out, "ran") {
				t.Fatalf("%s: never ran to its end: %q", tc.src, out)
			}
			if got := strings.Contains(out, "alive-42"); got != tc.survives {
				t.Errorf("%s: the child survived = %v, want %v (wrote %q)", tc.src, got, tc.survives, out)
			}
			if signal.Ignored(syscall.SIGUSR1) {
				t.Errorf("%s: left the process ignoring SIGUSR1", tc.src)
			}
		})
	}
}

// A pipeline element under SubshellPassesAnInheritedIgnoreOn's No: in the
// dialect whose element keeps the parent's traps, the shell's ignore is the
// element's own and reaches the commands it starts, in any position and in
// braces; `( … )` inside the element and a pipeline run in the background are
// subshells the ignore was only inherited through, and withhold it. Under
// PipelineElementKeepsTheTraps' No every row withholds, which is the control
// (#7251).
func TestAPipelineElementHandsOnTheShellsIgnore(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skipf("no /bin/sh to raise a signal at itself: %v", err)
	}
	restoreDispositionsAfter(t, []string{"USR1"})
	const probe = "/bin/sh -c 'kill -USR1 $$; echo alive-$((6*7)) >&2'"
	for _, tc := range []struct {
		name     string
		keeps    interp.Answer
		src      string
		survives bool
	}{
		{"an early element", interp.Yes, "trap '' USR1; " + probe + " | /bin/cat", true},
		{"the last element", interp.Yes, "trap '' USR1; : | " + probe, true},
		{"braces in an element", interp.Yes, "trap '' USR1; { " + probe + "; } | /bin/cat", true},
		{"parentheses in an element", interp.Yes, "trap '' USR1; ( " + probe + " ) | /bin/cat", false},
		{"a pipeline in the background", interp.Yes, "trap '' USR1; { " + probe + "; } | /bin/cat & wait", false},
		{"an element of a subshell", interp.Yes, "trap '' USR1; ( " + probe + " | /bin/cat )", false},
		{"an element, under No", interp.No, "trap '' USR1; " + probe + " | /bin/cat", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _ := runUnderBashWith(t, tc.src+"\necho ran\n", func(r *interp.Runner) {
				ownsTheProcess(r)
				r.Semantics.SubshellPassesAnInheritedIgnoreOn = interp.No
				r.Semantics.PipelineElementKeepsTrapListing = interp.Yes
				r.Semantics.PipelineElementKeepsTheTraps = tc.keeps
			})
			if !strings.Contains(out, "ran") {
				t.Fatalf("%s: never ran to its end: %q", tc.src, out)
			}
			if got := strings.Contains(out, "alive-42"); got != tc.survives {
				t.Errorf("%s: the child survived = %v, want %v (wrote %q)", tc.src, got, tc.survives, out)
			}
		})
	}
}
