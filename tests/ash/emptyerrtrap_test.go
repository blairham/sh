// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ash_test

import "testing"

// `trap "" ERR` keeps the empty action, and the listing shows it. Measured
// 2026-12-28 in the digest-pinned alpine image, BusyBox v1.37.0, five runs,
// every run identical (#8021). See
// interp.Semantics.EmptyActionTakesAPseudoTrapAway.
func TestAnEmptyActionKeepsTheErrTrap(t *testing.T) {
	src := `trap "" ERR; trap; echo .`
	if out, st := run(t, src); out != "trap -- '' ERR\n.\n" || st != 0 {
		t.Errorf("%s = %q (status %d), want the empty action listed", src, out, st)
	}
}
