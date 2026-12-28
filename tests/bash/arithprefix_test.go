// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"bytes"
	"testing"

	"github.com/blairham/sh/driver"
)

// TestAnArithmeticRefusalQuotesWhatItConsumed holds the expression bash
// quotes in front of an arithmetic refusal. An evaluation failure quotes the
// whole expression; a refused numeral quotes it up to the numeral that was
// refused, wherever that was written — not up to the first place its spelling
// appears (#7954).
//
// Measured 2026-12-27 on GNU bash 5.3.20, `-c` with `X` as `$0`, five runs a
// row with every run identical.
func TestAnArithmeticRefusalQuotesWhatItConsumed(t *testing.T) {
	t.Parallel()
	const (
		div  = ": division by 0 (error token is \"0\")\n"
		base = ": value too great for base (error token is "
	)
	rows := []struct{ name, src, want string }{
		{"a sum before the division", `let "10 + 1/0"`, "let: 10 + 1/0" + div},
		{"a sum spelled without the token", `let "11 + 1/0"`, "let: 11 + 1/0" + div},
		{"a spaced element store", `let "a[0] = 1/0"`, "let: a[0] = 1/0" + div},
		{"a spaced compound element store", `let "a[0] += 1/0"`, "let: a[0] += 1/0" + div},
		{"an unspaced element store", `let "a[0]=1/0"`, "let: a[0]=1/0" + div},
		{"a name holding the token", `let "x0 = 1/0"`, "let: x0 = 1/0" + div},
		{"a dividend that is the token", `let "0/0"`, "let: 0/0" + div},
		{"a remainder", `let "10%0"`, "let: 10%0" + div},
		{"the expansion", `echo $(( 10 + 1/0 ))`, "10 + 1/0 : division by 0 (error token is \"0 \")\n"},
		{"a numeral inside a longer one", `let "108 + 08"`, "let: 108 + 08" + base + "\"08\")\n"},
		{"a numeral inside a name", `let "x08 + 08"`, "let: x08 + 08" + base + "\"08\")\n"},
		{"a based numeral inside a longer one", `let "18#9 + 8#9"`, "let: 18#9 + 8#9" + base + "\"8#9\")\n"},
		{"the first of two refused numerals", `let "08 + 08"`, "let: 08" + base + "\"08\")\n"},
		{"a refused numeral after a sum", `let "1 + 08"`, "let: 1 + 08" + base + "\"08\")\n"},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			var both bytes.Buffer
			driver.MainArgs(bashShell(&both, &both), []string{"bash", "-c", row.src, "X"})
			if want := "X: line 1: " + row.want; both.String() != want {
				t.Errorf("%s\n%q, want %q", row.src, both.String(), want)
			}
		})
	}
}
