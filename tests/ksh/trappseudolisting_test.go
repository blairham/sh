// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// `trap -p` on DEBUG or ERR, and the empty action on either. Measured
// 2026-12-28 on ksh93u+ 2012-08-01, `-c`, five runs a row, every run
// identical (#8021).

func checkKshTrapRows(t *testing.T, rows []struct{ name, src, want string }) {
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

// **Whether the condition is a signal decides the quoting.** See
// interp.Semantics.TrapBareListingQuotesAPseudoCondition.
func TestABareListingQuotesAPseudoConditionsAction(t *testing.T) {
	checkKshTrapRows(t, []struct{ name, src, want string }{
		{"DEBUG", `trap "echo T" DEBUG; trap -p DEBUG`, "T\n'echo T'\n"},
		{"ERR with a quote in it", `trap "echo 'q'" ERR; trap -p ERR`, "$'echo \\'q\\''\n"},
		{"ERR with a newline in it", `trap $'a\nb' ERR; trap -p ERR`, "$'a\\nb'\n"},
		{
			"the empty action a function body hands back",
			`trap "echo T" DEBUG; function f { trap "echo U" DEBUG; }; f; trap -p DEBUG`,
			"T\nT\n''\n",
		},
		// The controls: a signal's action and EXIT's are written as set.
		{"a signal", `trap 'echo T' USR1; trap -p USR1`, "echo T\n"},
		{"EXIT", `trap 'echo T' EXIT; trap -p EXIT; echo .`, "echo T\n.\nT\n"},
	})
}

// **Whether the condition is a pseudo-condition decides.** See
// interp.Semantics.EmptyActionTakesAPseudoTrapAway.
func TestAnEmptyActionTakesAPseudoTrapAway(t *testing.T) {
	checkKshTrapRows(t, []struct{ name, src, want string }{
		{"DEBUG", `trap "echo T" DEBUG; trap "" DEBUG; echo a; trap; trap -p DEBUG; echo .`, "T\na\n.\n"},
		{"ERR", `trap "echo T" ERR; trap "" ERR; false; trap; echo .`, ".\n"},
		// The controls: EXIT and a signal keep the empty action.
		{"EXIT", `trap "" EXIT; trap`, "trap -- '' EXIT\n"},
		{"a signal", `trap "" USR1; trap`, "trap -- '' USR1\n"},
	})
}
