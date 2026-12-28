// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/blairham/sh/driver"
)

// `${.sh.subshell}` is the depth of the subshells ksh93 runs without forking,
// and **whether the subshell is a process decides it**: parentheses, `$( … )`
// and `${ …; }` add one, a background job, a pipeline element and a process
// substitution start from none, and a subshell that starts a job, sets a limit
// or moves its standard output for good becomes a process and reads 0.
// Parentheses a process ends on are that process. Measured 2026-12-28 on
// ksh93u+ 2012-08-01 under `-c`, five runs a row, every run identical. See
// interp.Runner.SubshellCount.
func TestTheSubshellCountIsTheSubshellsRunInPlace(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		// The minimal pair for the tail: the same parentheses, with and
		// without something after them.
		{`(echo "${.sh.subshell}")`, "0\n"},
		{`(echo "${.sh.subshell}"); :`, "1\n"},
		{`( ( echo "${.sh.subshell}" ) ); :`, "2\n"},
		{`( ( echo "${.sh.subshell}" ) )`, "0\n"},
		{`true && (echo "${.sh.subshell}")`, "0\n"},
		{`for i in 1; do (echo "${.sh.subshell}"); done`, "1\n"},
		{`trap "echo t" EXIT; (echo "${.sh.subshell}")`, "1\nt\n"},
		{`! (echo "${.sh.subshell}")`, "1\n"},
		// Substitutions run in place.
		{`echo "$(echo ${.sh.subshell})"`, "1\n"},
		{`echo "$( (echo ${.sh.subshell}) )"`, "2\n"},
		{`echo "${ echo ${.sh.subshell}; }"`, "1\n"},
		{`echo "${ (echo ${.sh.subshell}); }"`, "2\n"},
		// The minimal pair for a fork: braces backgrounded, and braces run.
		{`{ echo "${.sh.subshell}"; } & wait`, "0\n"},
		{`{ ( echo "${.sh.subshell}" ); :; } & wait`, "1\n"},
		{`{ :; (echo "${.sh.subshell}"); } & wait`, "0\n"},
		{`(echo "${.sh.subshell}") & wait`, "0\n"},
		{`{ echo "${.sh.subshell}"; } | { read l; echo "$l"; }`, "0\n"},
		{`echo x | (echo "${.sh.subshell}"); :`, "1\n"},
		{`echo "$(echo x | (echo ${.sh.subshell}))"`, "2\n"},
		{`echo "$( { echo ${.sh.subshell}; } | { read l; echo "$l"; } )"`, "1\n"},
		{`echo "$( { (echo ${.sh.subshell}); :; } | { read l; echo "$l"; } )"`, "1\n"},
		// What makes a subshell run in place a process.
		{`( echo "${.sh.subshell}"; : & echo "${.sh.subshell}"; (echo "${.sh.subshell}") ); :`, "1\n0\n1\n"},
		{`echo "$( (echo ${.sh.subshell}) & wait)"`, "0\n"},
		{`( : |& echo "${.sh.subshell}" ); :`, "0\n"},
		{`( exec >/dev/null; echo "${.sh.subshell}" >&2 ); :`, "0\n"},
		{`( exec 3>/dev/null; echo "${.sh.subshell}" ); :`, "1\n"},
		{`echo "$(echo hi >/dev/null; echo ${.sh.subshell})"`, "0\n"},
		{`( ulimit -S -c "$(ulimit -S -c)"; echo "${.sh.subshell}" ); :`, "0\n"},
		{`( ulimit -c >/dev/null; echo "${.sh.subshell}" ); :`, "1\n"},
		// And a write lasts until a subshell starts or ends.
		{`.sh.subshell=5; echo "${.sh.subshell}"`, "5\n"},
		{`.sh.subshell=2+3; echo "$? ${.sh.subshell}"`, "0 5\n"},
		{`.sh.subshell=5; { echo "${.sh.subshell}"; } & wait`, "5\n"},
		{`.sh.subshell=5; (echo "${.sh.subshell}")`, "5\n"},
		{`.sh.subshell=5; echo "$(echo ${.sh.subshell})"; echo "${.sh.subshell}"`, "1\n0\n"},
		{`(.sh.subshell=5; echo "${.sh.subshell}"; (echo "${.sh.subshell}"); echo "${.sh.subshell}"); :`, "5\n2\n1\n"},
		{`function f { .sh.subshell=4; }; f; echo "${.sh.subshell}"`, "4\n"},
	} {
		var out, errs bytes.Buffer
		driver.MainArgs(kshShell(&out, &errs), []string{"ksh", "-c", c.src})
		if got := out.String() + errs.String(); got != c.want {
			t.Errorf("%s: %q, want %q", c.src, got, c.want)
		}
	}
}

// A script file has no last command, so parentheses at its end run in place:
// the same line reads 0 under `-c` and 1 from a file, measured.
func TestTheSubshellCountHasNoTailInAScriptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.ksh")
	if err := os.WriteFile(path, []byte(":\n(echo \"${.sh.subshell}\")\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	driver.MainArgs(kshShell(&out, &errs), []string{"ksh", path})
	if got := out.String() + errs.String(); got != "1\n" {
		t.Errorf("got %q, want the parentheses counted", got)
	}
}
