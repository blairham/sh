// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// `trap -P` on DEBUG or ERR, and the empty action on either. Measured
// 2026-12-28 on bash 5.3.20, `-c`, five runs a row, every run identical
// (#8021).

func checkBashTrapRows(t *testing.T, rows []struct{ name, src, want string }) {
	t.Helper()
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			out, st, err := preset.CombinedWithPrelude(t, dialecttest.Base{Dir: t.TempDir()}, tc.src)
			if err != nil {
				t.Fatalf("run %q: %v", tc.src, err)
			}
			if out != tc.want || st != 0 {
				t.Errorf("%s = %q (status %d), want %q", tc.src, out, st, tc.want)
			}
		})
	}
}

// `-P` writes a pseudo-condition's action as it was set. See
// interp.Semantics.TrapBareListingQuotesAPseudoCondition.
func TestTrapPWritesAPseudoConditionsActionBare(t *testing.T) {
	checkBashTrapRows(t, []struct{ name, src, want string }{
		{"DEBUG", `trap 'echo T' DEBUG; trap -P DEBUG`, "T\necho T\n"},
		{"ERR with a quote in it", `trap "echo 'q'" ERR; trap -P ERR`, "echo 'q'\n"},
	})
}

// `trap "" DEBUG` keeps the empty action. See
// interp.Semantics.EmptyActionTakesAPseudoTrapAway.
func TestAnEmptyActionKeepsAPseudoTrap(t *testing.T) {
	checkBashTrapRows(t, []struct{ name, src, want string }{
		{"DEBUG", `trap "" DEBUG; trap`, "trap -- '' DEBUG\n"},
		{"ERR", `trap "" ERR; trap`, "trap -- '' ERR\n"},
	})
}
