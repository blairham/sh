// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// A key's value holding the code points the subscript reader stands a quote
// in as is stored as it was. The key `"$x"` is read with its quotes stood in
// and put back, and a value's own U+E000, U+E001 and U+E002 were put back as
// a quote, an apostrophe and a backslash. zsh 5.9.3 under -f stores
// `"a\ue000b\ue001c\ue002d\ue003e"` for both routes below (#7602).
func TestAKeyValueHoldingQuoteStandInsIsKept(t *testing.T) {
	t.Parallel()
	v := "a\uE000b\uE001c\uE002d\uE003e"
	got, _, errs := runZshUTF8(t, "typeset -A h; x=$'a\\ue000b\\ue001c\\ue002d\\ue003e'\n"+
		"typeset -g 'h[\"$x\"]'=1; print -r -- ${(k)h}\nh=(); read 'h[q\"$x]' <<< R; print -r -- ${(k)h}\n")
	if want := `"` + v + "\"\nq\"" + v + "\n"; got != want || errs != "" {
		t.Errorf("got %q (stderr %q), want %q", got, errs, want)
	}
	// Control: the quotes the key writes are still put back.
	got, _, _ = runZshUTF8(t, "typeset -A h; b=X; typeset -g 'h[c\"$b]'=1; print -r -- ${(k)h}\n")
	if want := "c\"X\n"; got != want {
		t.Errorf("control: got %q, want %q", got, want)
	}
}
