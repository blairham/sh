// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A prefix value that will not expand, in front of a declaration whose
// operand is a compound body, ends the script here as it does in front of a
// word operand. Measured 2026-12-28 on ksh93u+, five runs each from `-c` and
// from a script file: every row below writes the complaint and nothing after
// it, at status 1. The scalar row is the control that already held; the
// compound rows carried on at 0 (#8052).
func TestAPrefixThatWillNotExpandEndsTheScriptInFrontOfACompoundOperand(t *testing.T) {
	for _, src := range []string{
		"v=$((1/0)) typeset c=1; echo after",
		"v=$((1/0)) typeset c=(a=1); echo after",
		"v=$((1/0)) readonly c=(a=1); echo after",
		"v=$((1/0)) command typeset c=(a=1); echo after",
		"f() { v=$((1/0)) typeset c=(a=1); echo in; }; f; echo after",
		"v=1 w=$((1/0)) typeset c=(a=1); echo after",
	} {
		out, st, _ := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, src)
		if !strings.Contains(out, "1/0: divide by zero") {
			t.Errorf("%q: out = %q, want the division's complaint", src, out)
		}
		if strings.Contains(out, "after") || strings.Contains(out, "in\n") || st != 1 {
			t.Errorf("%q: out = %q, status %d, want the script ended at 1", src, out, st)
		}
	}
	// The member values are still expanded and stored when the prefix
	// expands, so the give-up is the failure's and not the route's.
	out, _, err := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()},
		"v=1 typeset c=(a=$v); echo \"${c.a}\"")
	if err != nil || out != "1\n" {
		t.Errorf("the control: out = %q, err = %v, want %q", out, err, "1\n")
	}
}
