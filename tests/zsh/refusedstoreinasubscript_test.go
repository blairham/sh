// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// A store refused inside an element's brackets in `(( ))` is written once and
// leaves the construct's own 2. The marker the evaluation stopped with used to
// come out as a second complaint. Measured 2026-12-25 on zsh 5.9.3 under `-c`
// (#7193).
func TestAStoreRefusedInAnArithmeticSubscriptIsWrittenOnce(t *testing.T) {
	t.Parallel()
	const src = `readonly r=1; (( x[r=5] = 2 )); echo "same $?"`
	const want = "zsh:1: read-only variable: r\nsame 2\n"
	if out, st := runZsh(t, t.TempDir(), src); out != want || st != 0 {
		t.Errorf("%s\n got %q (status %d)\nwant %q (status 0)", src, out, st, want)
	}
}
