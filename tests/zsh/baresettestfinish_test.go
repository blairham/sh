// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"testing"

	"github.com/blairham/sh/interp"
)

// A bare `-v` reached while a `[[ ]]` finishes over an earlier operand's
// failure answers whether the parameter its operand names, as written, is
// set. On `-c` the shell's exit status is the condition's own answer. Measured
// 2026-12-26 on zsh 5.9.3 with `x=1; a=(p q); set -- z` in front: a set name,
// positional or special parameter gives 0. An unset one, or any quoting of a
// set one, gives 1. A negation flips the answer. Here every row was 1, and
// `! -v x` was 0 (#7804). The script-file route stops the script at status 1
// whatever the condition came to, and stays the control.
func TestABareSetTestInAFinishingConditionAsksAboutTheWrittenName(t *testing.T) {
	t.Parallel()
	const prefix = `x=1; a=(p q); set -- z; [[ -n $((1+)) || `
	for _, c := range []struct {
		operand string
		want    int
	}{
		{`-v x`, 0},
		{`-v PATH`, 0},
		{`-v 1`, 0},
		{`-v ?`, 0},
		{`-v -`, 0},
		{`( -v x )`, 0},
		{`-v y[$((1+))] || -v x`, 0},
		{`-v y || -v x`, 0},
		{`! -v x`, 1},
		{`-v y`, 1},
		{`-v 2`, 1},
		{`-v "x"`, 1},
		{`-v 'x'`, 1},
		{`-v \x`, 1},
		{`-v x""`, 1},
		{`-v $x`, 1},
	} {
		src := prefix + c.operand + ` ]]`
		if _, st := runZshRoute(t, t.TempDir(), src, interp.RouteCommandString); st != c.want {
			t.Errorf("%s on -c: status %d, want %d", src, st, c.want)
		}
		if _, st := runZshRoute(t, t.TempDir(), src, interp.RouteScriptFile); st != 1 {
			t.Errorf("%s in a script file: status %d, want 1", src, st)
		}
	}
}
