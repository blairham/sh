// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// emptyArraySliceReadsNothing reports a slice of a named array that holds no
// elements, in the dialect whose substring of a parameter with no value reads
// neither its offset nor its length: the result is empty and nothing is
// evaluated. See Semantics.SubstringOfAnUnsetNameEvaluatesNothing, which is
// the same answer for the scalar form.
//
// Measured 2026-12-01 under `-c`: `i=0; : ${x[@]:i++}; echo $i` and `:
// "${x[@]:i++:2}"` are 0 in bash 5.3.20 with `x` never created, after
// `declare -a x` and after `x=()`, and 1 in ksh93u+; `x=(); : ${x[@]:1/0}` is
// quiet at 0 in bash and the division refusal in ksh93 (#7195). The
// positional list is not this: `set --; : ${@:i++}` reads its offset in bash
// as well.
func (r *Runner) emptyArraySliceReadsNothing(e *syntax.ParamExpr, elems []string) bool {
	if len(elems) != 0 || e.Name == "@" || e.Name == "*" || rangeIsLiteral(e) {
		return false
	}
	return r.ask(r.sem().SubstringOfAnUnsetNameEvaluatesNothing,
		"a substring of an unset parameter reading its offset and length")
}
