// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// quotedSubscriptKeepsTheField reports an unquoted parameter expansion whose
// subscript was written with quoting in it, in the dialect where that quoting
// counts for the word: an empty result is then one empty field and not none.
//
// Measured 2026-12-01 on ksh93u+ 2012-08-01, `-c`, with `typeset -A a;
// a[k]=`: `set -- ${a["k"]}; echo $#` is 1, and so are `${a['k']}`,
// `${a["$k"]}`, a missing key, `${a[""]}` over an empty key, `${b["0"]}` over
// `b=("")` and `${a["k"]:-}`; `${a[k]}`, `${b[0]}` and an empty `${x}` are 0.
// The value is split and matched all the same — `a[k]="x y"` is 2 fields —
// and a leading separator in it makes a field of its own: `a[k]=" a "` is
// `[][a]`, exactly what `""$v` gives. So the quoting behaves as a quoted null
// written in front of the expansion, which is how it is modeled. bash 5.3.20
// and zsh 5.9.2 answer 0 for every empty row (#7209).
func (r *Runner) quotedSubscriptKeepsTheField(s syntax.Span) bool {
	if s.Kind != syntax.ParamExp || s.Param == nil || s.Quoting != syntax.Unquoted {
		return false
	}
	if r.sem().QuotedSubscriptKeepsTheField != Yes {
		return false
	}
	w := s.Param.Subscript()
	if w == nil {
		return false
	}
	for _, sp := range w.Spans {
		if sp.Quoting != syntax.Unquoted {
			return true
		}
	}
	return false
}
