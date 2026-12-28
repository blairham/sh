// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A prefix value that will not expand in front of a declaration ends the
// script at 1 whatever the declaration's operands are, where a value in the
// operand itself leaves the status alone. Measured 2026-12-28 on zsh 5.9.3
// (`-f`), five runs each from `-c` and from a script file: every prefixed row
// writes the division and exits 1, and the two operand rows exit 0 and 3.
// This shell exited 0, or at the status in front, wherever an operand had a
// value to expand (#8066).
func TestAPrefixThatWillNotExpandEndsADeclarationAtOne(t *testing.T) {
	for _, src := range []string{
		"v=$((1/0)) typeset c=1",
		"v=$((1/0)) typeset c",
		"v=$((1/0)) local c=1",
		"v=$((1/0)) export c=1",
		"v=$((1/0)) readonly c=1",
		"v=$((1/0)) integer c=1",
		"v=$((1/0)) float c=1",
		"v=$((1/0)) typeset c+=1",
		"v=1 w=$((1/0)) typeset c=1 d=2",
		"(exit 3); v=$((1/0)) typeset c=1",
		"v=$(exit 4)$((1/0)) typeset c=1",
		"f() { v=$((1/0)) local c=1; echo in; }; f",
	} {
		out, st, _ := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, src+"\necho after")
		if !strings.Contains(out, "division by zero") {
			t.Errorf("%q: out = %q, want the division's complaint", src, out)
		}
		if strings.Contains(out, "after") || strings.Contains(out, "in\n") || st != 1 {
			t.Errorf("%q: out = %q, status %d, want the script ended at 1", src, out, st)
		}
	}
	// The controls: the same division in the operand keeps the status.
	for src, want := range map[string]int{
		"typeset c=$((1/0))":           0,
		"(exit 3); typeset c=$((1/0))": 3,
	} {
		_, st, _ := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, src+"\necho after")
		if st != want {
			t.Errorf("%q: status %d, want %d", src, st, want)
		}
	}
}

// The walk stops at the entry that failed, so nothing behind it — another
// entry or the operand — is expanded. Measured 2026-12-28 on zsh 5.9.3: none
// of these writes `X` (#8066).
func TestAPrefixThatWillNotExpandExpandsNothingBehindIt(t *testing.T) {
	for _, src := range []string{
		"v=$((1/0)) w=$(echo X >&2) typeset c=1",
		"v=$((1/0)) typeset c=$(echo X >&2)",
		"v=$((1/0)) typeset c=1 d=$(echo X >&2)",
	} {
		out, _, _ := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, src)
		if strings.Contains(out, "X") {
			t.Errorf("%q: out = %q, want nothing behind the failed entry expanded", src, out)
		}
	}
}

// Under `set -x` the line the walk reached is written after the complaint,
// with no newline, as it is in front of any other command. Measured
// 2026-12-28 on zsh 5.9.3: `+zsh:1> v=1 w=` behind the division for each
// (#8066).
func TestAPrefixThatWillNotExpandLeavesItsLineInFrontOfADeclaration(t *testing.T) {
	for _, src := range []string{
		"set -x; v=1 w=$((1/0)) typeset c=1",
		"set -x; v=1 w=$((1/0)) export c=1",
		"set -x; v=1 w=$((1/0)) typeset -a c=(1)",
		"set -x; v=1 w=$((1/0)) typeset c",
	} {
		out, _, _ := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, src)
		at := strings.Index(out, "division by zero")
		if at < 0 || !strings.HasSuffix(out, "> v=1 w=") {
			t.Errorf("%q: out = %q, want the complaint and then `v=1 w=` with no newline", src, out)
		}
	}
}
