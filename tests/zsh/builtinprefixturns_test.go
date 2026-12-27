// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// TestBuiltinNamesTheBuiltinOnEveryTurnOfALoop runs `builtin NAME` beside the
// function of the same name, a second builtin, a name that is no builtin and
// a builtin `disable` put aside, twice round a loop. The runner keeps its last
// two builtin lookups (#6423), and `builtin NAME` is the line that asks about
// two names in turn, so a kept answer that outlived a table write, or was
// handed back for the wrong name, shows here as the wrong command running.
//
// Measured 2026-12-26 on zsh 5.9.3 under `env -i PATH=/usr/bin:/bin zsh -f -c`.
func TestBuiltinNamesTheBuiltinOnEveryTurnOfALoop(t *testing.T) {
	const src = `print() { echo "fn:$*"; }
for i in 1 2; do builtin print -r -- "b$i"; builtin true; print x$i; builtin nosuch; echo "st=$?"; done
disable echo
builtin echo hi; echo "st=$?"
enable echo
builtin echo back
`
	const want = `b1
fn:x1
zsh:2: no such builtin: nosuch
st=1
b2
fn:x2
zsh:2: no such builtin: nosuch
st=1
zsh:4: no such builtin: echo
st=1
back
`
	// On a PATH, because the disabled `echo` is found there.
	if got, _ := runZshOnPath(t, t.TempDir(), src); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
