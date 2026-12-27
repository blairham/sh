// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"bytes"
	"testing"

	"github.com/blairham/sh/driver"
)

// A refused `select` store ends the loop at 1 here and the shell carries on,
// where a bare assignment and a `for` loop over the same frozen name end the
// shell. Transcripts measured 2026-12-27 on ksh93u+, `-c`, `readonly a;` in
// front, five runs a row with every run identical. Before this the `select`
// row ended the shell at 1 too (#7913). See
// Semantics.SelectRefusedStoreEndsOnlyTheLoop.
func TestKshSelectIntoAFrozenNameEndsOnlyTheLoop(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, src, wantOut string
		wantCode           int
	}{
		{"select", `select a in c; do :; done <<< 1; echo "end $?"`, "end 1\n", 0},
		{
			"select inside a function", `f(){ select a in c; do echo body; done <<< 1; echo "inf $?"; }; f; echo "end $?"`,
			"inf 1\nend 0\n", 0,
		},
		{"control: for", `for a in 1; do :; done; echo "end $?"`, "", 1},
		{"control: an assignment", `a=2; echo "end $?"`, "", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var out, errs bytes.Buffer
			code := driver.MainArgs(kshShell(&out, &errs), []string{"ksh", "-c", "readonly a; " + c.src})
			if out.String() != c.wantOut || code != c.wantCode {
				t.Errorf("out %q at %d, want %q at %d (err %q)", out.String(), code, c.wantOut, c.wantCode, errs.String())
			}
		})
	}
}
