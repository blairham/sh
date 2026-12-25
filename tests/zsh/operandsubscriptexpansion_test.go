// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"strings"
	"testing"
)

// A `$(( ))` that fails while a builtin operand's subscript is expanded is
// written once and ends the shell, as this shell's failed expansions do. It
// was written three times: the round's failure, the marker a refused store
// stopped with, and then the subscript's own reading of what the round left
// (`bad math expression: empty string`). Measured 2026-12-25 on zsh 5.9.3
// under `-c`, `readonly r=1` first and an `echo` behind (#7633).
func TestAFailedExpansionInAnOperandsSubscriptIsWrittenOnce(t *testing.T) {
	t.Parallel()
	const src = `readonly r=1; read 'x[$((r=5))]' <<< v; echo same`
	if out, st := runZsh(t, t.TempDir(), src); out != "zsh:1: read-only variable: r\n" || st != 1 {
		t.Errorf("%s\n got %q (status %d)\nwant one refusal (status 1)", src, out, st)
	}
	for _, c := range []string{
		`read 'x[$((1+))]' <<< v`,
		`printf -v 'x[$((1+))]' v`,
		`typeset 'x[$((1+))]=v'`,
	} {
		src := "readonly r=1; " + c + "; echo same"
		out, st := runZsh(t, t.TempDir(), src)
		if strings.Count(out, "bad math expression") != 1 || strings.Contains(out, "same") || st != 1 {
			t.Errorf("%s\n got %q (status %d)\nwant one sentence and the shell ended at 1", src, out, st)
		}
	}
}
