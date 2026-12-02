// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/blairham/sh/interp"
)

// Semantics.BackgroundBodyExecsPastAnIgnoreItSet, every answer, over a body
// that sets an ignore and ends on a program that puts the signal back to its
// default: exec'd, the program is the job and USR1 kills it; kept, the fork
// stands in front of it with the ignore and the program runs on. A handler the
// body set keeps the fork under every answer, which is the control (#7252).
func TestABodysOwnIgnoreExecsItsProgramByTheAxis(t *testing.T) {
	const perl = "/usr/bin/perl"
	if _, err := os.Stat(perl); err != nil {
		t.Skipf("no %s to put a signal back to its default: %v", perl, err)
	}
	restoreDispositionsAfter(t, []string{"USR1"})
	usr1 := strconv.Itoa(128 + int(syscall.SIGUSR1))
	// The program says when it has put the signal back, so the kill is never
	// sent before the reset it is about.
	const program = perl + ` -e '$SIG{USR1}="DEFAULT"; open F, ">ready"; close F; ` +
		`select undef, undef, undef, 0.7; print "woke\n"'`
	body := func(trap, open, end string) string {
		return open + " trap " + trap + " USR1; " + program + "; " + end + " &\n" +
			"until [ -e ready ]; do /bin/sleep 0.01; done\nkill -USR1 $!\n"
	}
	never, parens, always := interp.BodyExecsPastAnIgnoreItSetNever,
		interp.BodyExecsPastAnIgnoreItSetInParentheses, interp.BodyExecsPastAnIgnoreItSetAlways
	for _, tc := range []struct {
		name   string
		answer interp.BodyExecsPastAnIgnoreItSet
		src    string
		execs  bool
	}{
		{"braces, always", always, body("''", "{", "}"), true},
		{"braces, in parentheses", parens, body("''", "{", "}"), false},
		{"braces, never", never, body("''", "{", "}"), false},
		{"parentheses, always", always, body("''", "(", ")"), true},
		{"parentheses, in parentheses", parens, body("''", "(", ")"), true},
		{"parentheses, never", never, body("''", "(", ")"), false},
		{"a handler, always", always, body("'echo h'", "{", "}"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _ := runUnderBashWith(t, tc.src+"wait $!\necho st=$?\necho done\n", func(r *interp.Runner) {
				ownsTheProcess(r)
				r.Semantics.BackgroundBodyExecsPastAnIgnoreItSet = tc.answer
			})
			if !strings.Contains(out, "done") {
				t.Fatalf("never ran to its end: %q", out)
			}
			if got := strings.Contains(out, "woke"); got == tc.execs {
				t.Errorf("the program ran on = %v, want %v: %q", got, !tc.execs, out)
			}
			if killed := strings.Contains(out, "st="+usr1+"\n"); killed != tc.execs {
				t.Errorf("the job died of USR1 = %v, want %v: %q", killed, tc.execs, out)
			}
		})
	}
}

// Semantics.BackgroundBodyExecsPastAHandlerItSet, both answers, over a body
// that sets a handler and ends on a program that puts the signal back to its
// default: exec'd, the program is the job and USR1 kills it; kept, the fork
// stands in front of it, the program runs on, and the handler runs once it is
// done. An EXIT trap keeps the fork under either answer, which is the control
// (#7507).
func TestABodysOwnHandlerExecsItsProgramByTheAxis(t *testing.T) {
	const perl = "/usr/bin/perl"
	if _, err := os.Stat(perl); err != nil {
		t.Skipf("no %s to put a signal back to its default: %v", perl, err)
	}
	restoreDispositionsAfter(t, []string{"USR1"})
	usr1 := strconv.Itoa(128 + int(syscall.SIGUSR1))
	const program = perl + ` -e '$SIG{USR1}="DEFAULT"; open F, ">ready"; close F; ` +
		`select undef, undef, undef, 0.7; print "woke\n"'`
	body := func(traps, open, end string) string {
		return open + " " + traps + " " + program + "; " + end + " &\n" +
			"until [ -e ready ]; do /bin/sleep 0.01; done\nkill -USR1 $!\n"
	}
	for _, tc := range []struct {
		name   string
		answer interp.Answer
		src    string
		execs  bool
	}{
		{"braces, yes", interp.Yes, body("trap 'echo h' USR1;", "{", "}"), true},
		{"braces, no", interp.No, body("trap 'echo h' USR1;", "{", "}"), false},
		{"parentheses, yes", interp.Yes, body("trap 'echo h' USR1;", "(", ")"), true},
		{"parentheses, no", interp.No, body("trap 'echo h' USR1;", "(", ")"), false},
		{"an EXIT trap too, yes", interp.Yes, body("trap 'echo h' USR1; trap 'echo x' EXIT;", "{", "}"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _ := runUnderBashWith(t, tc.src+"wait $!\necho st=$?\necho done\n", func(r *interp.Runner) {
				ownsTheProcess(r)
				r.Semantics.BackgroundBodyExecsPastAHandlerItSet = tc.answer
			})
			if !strings.Contains(out, "done") {
				t.Fatalf("never ran to its end: %q", out)
			}
			if got := strings.Contains(out, "woke"); got == tc.execs {
				t.Errorf("the program ran on = %v, want %v: %q", got, !tc.execs, out)
			}
			if killed := strings.Contains(out, "st="+usr1+"\n"); killed != tc.execs {
				t.Errorf("the job died of USR1 = %v, want %v: %q", killed, tc.execs, out)
			}
		})
	}
}
