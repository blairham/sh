// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/blairham/sh/syntax"
)

// localOptionsCountScript is LOCAL_OPTIONS against every kind of option
// writer, with calls that move nothing (`h`) between the writes: those are the
// calls whose save reuses the bits it read last, and the restores that find
// the write count unmoved and do nothing (#6423). Each row is a writer kind —
// setopt, `set` letters and names, emulate with and without -L, the `options`
// parameter, a nested call, a trap function, a return, ERR_RETURN, a
// subshell, `set -x`, the option turned off before the return, the option on
// globally, bindkey — and rows 6b and 10 are the two that a missed count
// would get wrong: a write at the top level after a save, and a subshell's.
const localOptionsCountScript = `h() { : }
f1() { setopt localoptions extendedglob }
f1; [[ -o extendedglob ]] && print 1 leak || print 1 ok
f2() { setopt localoptions; set -C; set -o nounset; set +o bgnice }
f2; print 2 ${-//[^Cu]/}; [[ -o bgnice ]] && print 2 bgnice
f3() { emulate -L sh; h }
f3; print 3 $(emulate)
f4() { setopt localoptions; options[nullglob]=on; h }
f4; [[ -o nullglob ]] && print 4 leak || print 4 ok
g5() { setopt kshglob }
f5() { setopt localoptions; g5; [[ -o kshglob ]] && print 5 in }
f5; [[ -o kshglob ]] && print 5 leak || print 5 out
f6() { setopt localoptions nullglob; h; h }
f6; [[ -o nullglob ]] && print 6 leak || print 6 ok
setopt nullglob; h
f6b() { setopt localoptions; unsetopt nullglob; h }
f6b; [[ -o nullglob ]] && print 6b kept || print 6b lost
unsetopt nullglob
TRAPUSR1() { setopt localoptions markdirs }
kill -USR1 $$; [[ -o markdirs ]] && print 7 leak || print 7 ok
f8() { setopt localoptions nullglob; return 3 }
f8; print 8 $?; [[ -o nullglob ]] && print 8 leak || print 8 ok
f9() { setopt localoptions errreturn nullglob; false; print never }
f9; [[ -o nullglob ]] && print 9 leak || print 9 ok; [[ -o errreturn ]] && print 9 err
h; (setopt nullglob; h); f10() { setopt localoptions; h }
f10; [[ -o nullglob ]] && print 10 leak || print 10 ok
f11() { setopt localoptions; emulate sh }
f11; print 11 $(emulate); emulate zsh
f12() { setopt localoptions; set -x; set +x } 2>/dev/null
f12; [[ -o xtrace ]] && print 12 leak || print 12 ok
f13() { setopt localoptions; unsetopt localoptions; setopt nullglob }
f13; [[ -o nullglob ]] && print 13 leak || print 13 ok; unsetopt nullglob
setopt localoptions
f14() { setopt nullglob; h }
f14; [[ -o nullglob ]] && print 14 leak || print 14 ok
f15() { unsetopt localoptions }
f15; [[ -o localoptions ]] && print 15 on || print 15 off
unsetopt localoptions
f16() { setopt localoptions; bindkey -v; h }
f16; [[ -o vi ]] && print 16 vi || print 16 novi
f17() { emulate -L zsh; setopt nullglob; f6; h }
f17; [[ -o nullglob ]] && print 17 leak || print 17 ok
f18() { setopt localoptions; unsetopt glob; h }
f18; [[ -o glob ]] && print 18 glob || print 18 noglob
`

// Measured 2026-12-27 against zsh 5.9.3 (aarch64-apple-darwin27.2.0), `zsh
// -f` on the script above, with an empty environment.
const localOptionsCountWant = `1 ok
2
2 bgnice
3 zsh
4 ok
5 out
6 ok
6b kept
7 ok
8 3
8 ok
9 ok
10 ok
11 sh
12 ok
13 leak
14 ok
15 on
16 novi
17 ok
18 glob
`

// Every kind of option writer is put back by LOCAL_OPTIONS around calls that
// reuse a saved table, as real zsh puts it back. Taking the count out of
// SetMatchOption fails rows 14 and 17 here, beside the source scan in
// optionwriters_test.go.
func TestLocalOptionsRestoresAfterEveryKindOfWriter(t *testing.T) {
	r := optionStateRunner(t)
	var out bytes.Buffer
	r.Stdout = &out
	f, err := syntax.Parse(localOptionsCountScript, Dialect())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != localOptionsCountWant {
		t.Errorf("got\n%s\nwant\n%s", got, localOptionsCountWant)
	}
	if !strings.Contains(out.String(), "18 glob") {
		t.Error("the script stopped before its last row")
	}
}

// A call that moves no option reuses the saved bits instead of reading every
// option again, and a return under LOCAL_OPTIONS that finds nothing moved
// writes nothing. Both are what the count is for.
func TestASaveWithNothingMovedReusesTheBits(t *testing.T) {
	r := optionStateRunner(t)
	first := saveOptionState(r)
	gen := r.OptionGeneration()
	if _, ok := r.CachedOptionBits(); !ok {
		t.Fatal("the first save kept no bits")
	}
	second := saveOptionState(r)
	if second.on != first.on {
		t.Errorf("a save with nothing moved read %v, want %v", second.on, first.on)
	}
	second.restore(r)
	if got := r.OptionGeneration(); got != gen {
		t.Errorf("a restore with nothing moved moved the count from %d to %d", gen, got)
	}
	// And a write between the two is seen.
	_ = zshOptions[zshOptionIndex["nullglob"]].set(r, true)
	if _, ok := r.CachedOptionBits(); ok {
		t.Error("the kept bits survived an option write")
	}
	third := saveOptionState(r)
	if !third.on.on(zshOptionIndex["nullglob"]) {
		t.Error("a save after `setopt nullglob` reads it off")
	}
	first.restore(r)
	if zshOptions[zshOptionIndex["nullglob"]].get(r) {
		t.Error("the restore did not put nullglob back")
	}
}
