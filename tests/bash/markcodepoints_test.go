// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"fmt"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// U+F8F8 through U+F8FF are ordinary characters in a value. They were this
// interpreter's in-band marks once, and `$'\uf8f8'` came out empty (#7442).
// Measured 2026-12-25 on bash 5.3.20 under `LANG=en_US.UTF-8`: for each code
// point from U+F8F7 to U+F900, `x=$'\uNNNN'` is one character and `"a${x}b"`
// writes the three bytes of it between the two letters.
func TestTheTopOfThePrivateUseAreaIsText(t *testing.T) {
	t.Parallel()
	for code := 0xF8F7; code <= 0xF900; code++ {
		t.Run(fmt.Sprintf("U+%04X", code), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			src := fmt.Sprintf(`x=$'\u%04x'; printf '%%s %%s' "${#x}" "a${x}b"`, code)
			out, _, err := preset.Combined(t, dialecttest.Base{
				Dir: dir, Vars: map[string]string{"PATH": dir, "LC_ALL": "en_US.UTF-8"},
			}, src)
			if err != nil {
				t.Fatalf("run %q: %v", src, err)
			}
			if want := "1 a" + string(rune(code)) + "b"; out != want {
				t.Errorf("got %q, want %q", out, want)
			}
		})
	}
}
