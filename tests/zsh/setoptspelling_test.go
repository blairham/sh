// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"strings"
	"testing"
)

// `setopt` reads a spelling the same way the second time it meets it as the
// first: case folded, underscores ignored, one `no` negating, a compat name
// taken to its entry, and a name that is no option refused. The loop runs
// every spelling twice because the second pass is answered from what the
// first resolved (#6423), so a kept answer that lost the `no` turns
// `setopt no_glob` into `setopt glob` on the second pass only.
//
// Measured 2026-12-27 against zsh 5.9.3 (aarch64-apple-darwin27.2.0), `zsh
// -f -c` on the script below.
func TestASetoptSpellingReadsTheSameTwice(t *testing.T) {
	const src = `s() { [[ -o $1 ]] && print -rn -- "$1=on " || print -rn -- "$1=off "; }
for p in 1 2; do
setopt no_glob; s glob; unsetopt NO_GLOB; s glob
setopt No_Nomatch; s nomatch; setopt nomatch; s nomatch
unsetopt nomatch; s nomatch; setopt NOMATCH; s nomatch
setopt nophysical; s chaselinks; unsetopt nophysical; s chaselinks
setopt bogus_name; print $?
done`
	const pass = "glob=off glob=on nomatch=off nomatch=on nomatch=off nomatch=on " +
		"chaselinks=off chaselinks=on 1\n"
	const refusal = "zsh:setopt:7: no such option: bogus_name\n"
	out, status, errs := runZshUTF8(t, src)
	if out != pass+pass || status != 0 || errs != strings.Repeat(refusal, 2) {
		t.Errorf("got %q at %d (stderr %q), want %q at 0 (stderr %q)",
			out, status, errs, pass+pass, strings.Repeat(refusal, 2))
	}
}
