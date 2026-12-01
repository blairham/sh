// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// **An `exit` in a file sourced with operands leaves them for the EXIT trap
// in BusyBox ash** — Semantics.ExitLeavesASourcedFilesOperands. Measured
// 2026-12-01: BusyBox v1.37.0 prints `1=inner` and ksh93u+ prints `1=top`;
// ours printed `1=top` for ash (#7135). A `.` left by reaching its end is the
// control, `1=top` in both.
func TestAnExitInASourcedFileLeavesItsOperands(t *testing.T) {
	for _, tc := range []struct{ name, file, want string }{
		{"ash", "echo in=$1\nexit 0\n", "in=inner\n1=inner\n"},
		{"ksh", "echo in=$1\nexit 0\n", "in=inner\n1=top\n"},
		{"ash", "echo in=$1\n", "in=inner\n1=top\n"},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "incP.sh"), []byte(tc.file), 0o600); err != nil {
			t.Fatal(err)
		}
		src := "trap 'echo 1=$1' EXIT\nset -- top\n. ./incP.sh inner\n"
		out, _, err := presets[tc.name].Combined(t, dialecttest.Base{Dir: dir}, src)
		if err != nil {
			t.Fatal(err)
		}
		if out != tc.want {
			t.Errorf("%s with %q: got %q, want %q", tc.name, tc.file, out, tc.want)
		}
	}
}
