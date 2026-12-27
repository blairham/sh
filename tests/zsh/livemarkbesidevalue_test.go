// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// A `:s` replacement's live marks are read only in the expansion that wrote
// them. A value expanded later in the same word keeps its own mark code
// points. With `t=xQy`, `y=${t:s/Q/?/}$x` used to strip x's U+FDEF along with
// the marks, so `${#y}` was 5. Measured 2026-12-26 on zsh 5.9.3 under `-f`
// with each value read from a file: every row below is 6 for every code point
// from U+FDE7 to U+FDEF. The value in front of the marks, the value inside a
// `:-` operand beside them, and the value in quotes beside them were already
// 6 here and are rows so they stay that way (#7602). The control is the
// replacement's `?` still globbing in the same word.
func TestAValueBesideALiveMarkKeepsItsMarkCodePoints(t *testing.T) {
	t.Parallel()
	// A UTF-8 locale, so a length counts the code point as one character.
	const src = `LC_ALL=en_US.UTF-8; read -r x <v; t=xQy; y=${t:s/Q/?/}$x; z=$x${t:s/Q/?/}; ` +
		`w=${u:-${t:s/Q/?/}$x}; q=${t:s/Q/?/}"$x"; echo ${#y} ${#z} ${#w} ${#q}; ` +
		`echo ${t:s/Q/?/} ${u:-${t:s/Q/?/}}`
	for c := '\uFDE7'; c <= '\uFDEF'; c++ {
		t.Run(fmt.Sprintf("U+%X", c), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "v"), []byte("a"+string(c)+"b\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{"xay", "xby"} {
				if err := os.WriteFile(filepath.Join(dir, f), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got, _ := runZsh(t, dir, src); got != "6 6 6 6\nxay xby xay xby\n" {
				t.Errorf("got %q, want %q", got, "6 6 6 6\nxay xby xay xby\n")
			}
		})
	}
}
