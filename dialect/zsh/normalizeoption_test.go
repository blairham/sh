// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import (
	"strings"
	"testing"
)

// TestNormalizeOptionAnswersAsLowerCaseLessUnderscores holds normalizeOption's
// one-pass loop (#6423) to the two library calls it replaced, for every name
// in the table and the spellings a script writes them in: upper case, with
// underscores, negated, past the loop's stack buffer, and with a byte outside
// ASCII, which the loop hands back to the library calls.
func TestNormalizeOptionAnswersAsLowerCaseLessUnderscores(t *testing.T) {
	old := func(name string) string { return strings.ReplaceAll(strings.ToLower(name), "_", "") }
	names := []string{
		"", "_", "__", "A", "NO_", "Extended_Glob", "WARN_CREATE_GLOBAL", "no_auto_pushd",
		"a_very_long_option_name_that_is_well_past_thirty_two_bytes", "ÉXTENDED_glob", "extended_glob\u0130",
	}
	for i := range zshOptions {
		base := zshOptions[i].base
		names = append(names, base, strings.ToUpper(base), "no_"+base, "NO"+strings.ToUpper(base))
		for j := 1; j < len(base); j += 3 {
			names = append(names, base[:j]+"_"+base[j:])
		}
	}
	for _, name := range names {
		if got, want := normalizeOption(name), old(name); got != want {
			t.Errorf("normalizeOption(%q) = %q, want %q", name, got, want)
		}
	}
}
