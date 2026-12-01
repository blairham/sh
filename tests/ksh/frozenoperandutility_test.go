// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"strings"
	"testing"
)

// A declaration operand the utility reads itself — quoted, or produced by an
// expansion — over a frozen name is the utility's to refuse: under its
// redirections, after its trace line, and naming the builtin. An assignment
// word is refused ahead of the utility, on the shell's own standard error and
// unnamed (#7205). Measured 2026-12-01 on ksh93u+ 2012-08-01, `-c`.
func TestAFrozenOperandTheUtilityReadsIsTheUtilitysRefusal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		src, want string
		unnamed   bool
	}{
		{`readonly b=1; typeset 'b=2'`, "typeset: b: is read only", false},
		{`readonly b=1; export 'b=2'`, "export: b: is read only", false},
		{`readonly b=1; x=b=2; typeset $x`, "typeset: b: is read only", false},
		{`readonly b=1; typeset 'b+=2'`, "typeset: b: is read only", false},
		{`typeset -A m; readonly m; typeset 'm+=x'`, "typeset: m: is read only", false},
		{`typeset -r s1=1; typeset +r 's1=5'`, "typeset: s1: is read only", false},
		// The assignment word, which the shell stores ahead of the utility.
		{`readonly b=1; typeset b=2`, ": b: is read only", true},
	} {
		out, _ := runKshWithPrelude(t, tc.src)
		if !strings.Contains(out, tc.want) || tc.unnamed && strings.Contains(out, "typeset:") {
			t.Errorf("%s\n got %q\nwant it to contain %q", tc.src, out, tc.want)
		}
	}
	// Under the utility's redirection the refusal goes where it does.
	if out, _ := runKshWithPrelude(t, `readonly q=1; typeset 'q=4' 2>/dev/null; echo after`); out != "" {
		t.Errorf("the redirected refusal wrote %q, want nothing", out)
	}
	// After the utility's trace line.
	out, _ := runKshWithPrelude(t, `readonly q=1; set -x; typeset 'q=4'`)
	if i, j := strings.Index(out, "+ typeset q=4"), strings.Index(out, "typeset: q: is read only"); i < 0 || j < i {
		t.Errorf("the trace and the refusal came out as %q", out)
	}
}
