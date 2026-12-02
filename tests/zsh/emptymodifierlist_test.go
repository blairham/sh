// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// **An unknown modifier over an empty array is refused as it is over a full
// one** (#7477). Measured 2026-12-02 on zsh 5.9.2 under `-f -c`; every row is
// what zsh wrote. The refusal ends the line, so nothing after it runs; the
// modifiers that exist are quiet over nothing.
func TestAnUnknownModifierOverAnEmptyArrayIsRefused(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`x=(); i=0; : ${x[@]:i++}; echo $i`, "zsh:1: unrecognized modifier `i'\n"},
		{`x=(); echo ${x[@]:1:i}`, "zsh:1: unrecognized modifier `i'\n"},
		{`x=(); echo ${x[@]:zz}`, "zsh:1: unrecognized modifier `z'\n"},
		{`x=(); echo x${x[@]:t}y`, "xy\n"},
		{`x=(); echo ${x[@]:1:h}.`, ".\n"},
	} {
		if got := runZshC(c.src); got != c.want {
			t.Errorf("%s: got %q, want %q", c.src, got, c.want)
		}
	}
}
