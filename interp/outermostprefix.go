// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "strconv"

// LocationOutsideTheFunction is the prefix a complaint carries in the dialect
// whose builtin names the shell's own place rather than the function's: empty
// outside a `function`-form body, and inside one the shell's name — with the
// line the outermost call stands on where a script is being read.
//
// Measured 2026-12-01 on ksh93u+ 2012-08-01: `function f { builtin foo; }; f`
// is `SH: builtin: foo: not found` under `-c` with `$0` SH, and
// `s.sh[2]: builtin: foo: not found` for a script calling it on line 2 —
// where `cd` in the same body is `SH: f[1]: cd: …`, and `builtin foo` at the
// top level or in a `name()` body has no prefix at all. Under `-c` the line
// is named past the first, as `SH[2]: ` (#7013).
func (r *Runner) LocationOutsideTheFunction() string {
	if _, ok := r.innermostKeywordFunction(r.frames); !ok {
		return ""
	}
	name := r.name()
	if len(r.frames) > 0 {
		// The line the outermost call stands on, which a command string
		// leaves out on its first line: `true` then the call on line 2 of
		// `-c` is `SH[2]: builtin: …`, and the call alone is `SH: …`.
		if line := r.frames[0].Line; line > 1 || r.Route == RouteScriptFile {
			name += "[" + strconv.Itoa(line) + "]"
		}
	}
	return name + ": "
}
