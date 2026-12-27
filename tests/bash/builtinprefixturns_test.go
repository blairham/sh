// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// TestBuiltinNamesTheBuiltinOnEveryTurnOfALoop runs `builtin NAME` beside the
// function of the same name, a second builtin, a name that is no builtin and
// a builtin `enable -n` put aside, twice round a loop. The runner keeps its
// last two builtin lookups (#6423), and `builtin NAME` is the line that asks
// about two names in turn, so a kept answer that outlived a table write, or
// was handed back for the wrong name, shows here as the wrong command running.
//
// Measured 2026-12-26 against GNU bash 5.3.20 from a script file under
// `env -i PATH=/usr/bin:/bin`, byte for byte apart from the file's path.
func TestBuiltinNamesTheBuiltinOnEveryTurnOfALoop(t *testing.T) {
	const src = `printf() { echo "fn:$*"; }
for i in 1 2; do builtin printf '%s\n' "b$i"; builtin true; printf x$i; builtin nosuch; echo "st=$?"; done
enable -n echo
builtin echo hi; echo "st=$?"
enable echo
builtin echo back
`
	const want = `b1
fn:x1
f.sh: line 2: builtin: nosuch: not a shell builtin
st=1
b2
fn:x2
f.sh: line 2: builtin: nosuch: not a shell builtin
st=1
f.sh: line 4: builtin: echo: not a shell builtin
st=1
back
`
	if got := runBashFileCombined(t, src); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
