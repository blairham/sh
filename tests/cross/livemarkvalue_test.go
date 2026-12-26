// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A value holding U+FDEF — the code point liveMark is spelled in — is text in
// a quoted pattern, in every dialect. Read as a live mark it left the `?`
// after it live, so `case xay in "$x")` matched `x\ufdef?y` and `${v#"$x"}`
// trimmed what it should not have, where every reference keeps the value's
// five characters as text (#7602). The rows hold the value fixed and move
// only where it is read.
func TestAValueHoldingALiveMarkIsTextInAQuotedPattern(t *testing.T) {
	const value = "x\uFDEF?y"
	src := `read -r x <v
case xay in "$x") echo case-matched;; *) echo case-text;; esac
v=xay; echo "trim=${v#"$x"}"
y=$x; [ "$y" = "$x" ] && echo same
case "$x" in "$x") echo self;; esac`
	want := "case-text\ntrim=xay\nsame\nself\n"
	for name, p := range presets {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "v"), []byte(value+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			out, _, err := p.Combined(t, dialecttest.Base{Dir: dir}, src)
			if err != nil {
				t.Fatal(err)
			}
			if out != want {
				t.Errorf("got %q, want %q", out, want)
			}
		})
	}
}
