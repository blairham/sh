// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// listedHead is a script printing `typeset -p name` up to and including the
// `=`, so a row about a value that varies — a pid, a random draw, the clock —
// is deterministic.
func listedHead(name string) string {
	return `x=$(typeset -p ` + name + `); print -r -- "${x%%=*}="`
}

// A local's own `-i` letter decides its base, and a local of a name silent to
// `typeset -p` is listed (#7813).
//
// The integer half: `-i` alone is no base and `-i N` is N, over the base ten a
// produced integer states and over the base a keeps-the-outer-value local
// brings in with the outer binding. A local declared without the letter keeps
// the slot's base ten. Minimal pair: `f(){ local SECONDS; typeset -p SECONDS }`
// lists `-i10` and `f(){ local -i SECONDS; typeset -p SECONDS }` lists `-i`.
//
// The listing half: LINENO and PPID write nothing to `typeset -p NAME` at the
// top level, and a function's local of either is listed.
//
// Every want was measured 2026-12-26 under `env -i PATH=/usr/bin:/bin`,
// `zsh -f -c`, on zsh 5.9.3 and on the pinned zsh 5.9.2 image, which agree on
// each row.
func TestALocalsIntegerLetterOwnsItsBase(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ src, want string }{
		{`f(){ local -i SECONDS; ` + listedHead("SECONDS") + `; }; f`, "typeset -i SECONDS=\n"},
		{`f(){ local -i SECONDS; local -i SECONDS; ` + listedHead("SECONDS") + `; }; f`, "typeset -i SECONDS=\n"},
		{`f(){ local -F SECONDS; typeset -i SECONDS; ` + listedHead("SECONDS") + `; }; f`, "typeset -i SECONDS=\n"},
		{`f(){ local -i RANDOM; ` + listedHead("RANDOM") + `; }; f`, "typeset -i RANDOM=\n"},
		{`f(){ local -i HISTSIZE; typeset -p HISTSIZE; }; f; typeset -p HISTSIZE`, "typeset -i HISTSIZE=30\ntypeset -i10 HISTSIZE=30\n"},
		{`f(){ local -i SAVEHIST; typeset -p SAVEHIST; }; f`, "typeset -i SAVEHIST=0\n"},
		{`f(){ local -i 16 HISTSIZE; print $HISTSIZE; typeset -p HISTSIZE; }; f`, "16#1E\ntypeset -i16 HISTSIZE=30\n"},
		{`f(){ local -i 16 SAVEHIST; print $SAVEHIST; typeset -p SAVEHIST; }; f`, "16#0\ntypeset -i16 SAVEHIST=0\n"},
		{`typeset -i 16 HISTSIZE; f(){ local -i HISTSIZE; typeset -p HISTSIZE; }; f`, "typeset -i HISTSIZE=30\n"},
		// The controls: no letter keeps the slot's base, the top level keeps
		// the stated base, and a letter on a local that already stands with
		// no letter of its own is not a fresh declaration.
		{`f(){ local SECONDS; ` + listedHead("SECONDS") + `; }; f`, "typeset -i10 SECONDS=\n"},
		{`typeset -i SECONDS; ` + listedHead("SECONDS"), "typeset -i10 SECONDS=\n"},
		{`f(){ local SECONDS; typeset -i SECONDS; ` + listedHead("SECONDS") + `; }; f`, "typeset -i10 SECONDS=\n"},
		{`f(){ local HISTSIZE; typeset -p HISTSIZE; }; f`, "typeset -i10 HISTSIZE=30\n"},
		{`typeset -i 16 HISTSIZE; f(){ local HISTSIZE; typeset -p HISTSIZE; }; f`, "typeset -i16 HISTSIZE=30\n"},
		// The listing half, and its control at the top level.
		{`f(){ local LINENO; ` + listedHead("LINENO") + `; }; f`, "typeset -i10 -r LINENO=\n"},
		{`f(){ local -i LINENO; ` + listedHead("LINENO") + `; }; f`, "typeset -ir LINENO=\n"},
		{`f(){ local PPID; ` + listedHead("PPID") + `; }; f`, "typeset -i10 -r PPID=\n"},
		{`f(){ local -i 16 PPID; ` + listedHead("PPID") + `; }; f`, "typeset -i16 -r PPID=\n"},
		{`typeset -p LINENO PPID; print end`, "end\n"},
	} {
		if got, _ := runZsh(t, t.TempDir(), c.src); got != c.want {
			t.Errorf("%s\n got %q\nwant %q", c.src, got, c.want)
		}
	}
}
