// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// `trap "" DEBUG` keeps the empty action, and the listing shows it. Measured
// 2026-12-28 on zsh 5.9.3, `-f -c`, five runs a row, every run identical
// (#8021). See interp.Semantics.EmptyActionTakesAPseudoTrapAway.
func TestAnEmptyActionKeepsAPseudoTrap(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"DEBUG", `trap "" DEBUG; trap`, "trap -- '' DEBUG\n"},
		{"ZERR", `trap "" ZERR; trap`, "trap -- '' ZERR\n"},
	} {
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
