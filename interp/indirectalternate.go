// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// In the dialect whose `${!name}` yields the name it was written on
// (Semantics.IndirectionYieldsName), an operator written behind the
// indirection acts on that name. A name is always set and never empty, so
// `${!name+word}` and `${!name:+word}` give the word, and `-`, `=` and `?` —
// with or without the colon — never fire and give the name.
//
// Measured 2026-12-01 on ksh93u+ 2012-08-01, `-c`: `v=1; echo "<${!v+x}>"`
// is `<x>`, and so are `unset v` with `+`, `${!v:+x}`, `${!a[k]+x}` over a
// table holding the key and over one that does not, `${!a[5]+x}` past an
// indexed array's end and `${!r+x}` through a reference; `${!a[k]-d}`,
// `${!a[k]=d}` and `${!a[k]?m}` are `<a[k]>` (#7210).
//
// No axis of its own: it is what IndirectionYieldsName means once an operator
// is present, and the dialects that resolve the indirection never reach it.
// The bare reference spelling is the one place both kinds meet, and there the
// two columns agree: with `r` a reference to `v`, `${!r+x}` and `${!r:+x}`
// are `<x>` in bash 5.3.20 and ksh93u+ alike, set or not, where `${!r-d}` is
// the target's name.

// indirectNameRefusedUnderNounset is `set -u` on a written name that is not
// set, behind `-` or `+`: the operators that read the name's set-ness refuse
// it as a bare `${!v}` does, where `=` and `?` — which would assign it or
// report it themselves — do not. checkNounset passes every operator, so this
// asks it about the bare spelling.
//
// Measured 2026-12-01 on ksh93u+ 2012-08-01, `-c`, `set -u; unset v`:
// `${!v-d}`, `${!v:-d}`, `${!v+x}` and `${!v:+x}` are `v: parameter not set`;
// `${!v=d}`, `${!v:=d}`, `${!v?m}` and `${!v:?m}` are `v` (#7210).
func (r *Runner) indirectNameRefusedUnderNounset(e *syntax.ParamExpr) bool {
	if !r.nounset || (e.Op != syntax.ParamDefault && e.Op != syntax.ParamAlternate) {
		return false
	}
	bare := *e
	bare.Op = syntax.ParamNone
	r.checkNounset(&bare)
	return r.expandErr || r.ctl == controlExit
}
