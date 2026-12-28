// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"

	"github.com/blairham/sh/syntax"
)

// prefixToTheCallsOwnLocal reports whether a prefix assignment to name, in
// front of a builtin or a function, is kept with the export attribute because
// the name is a local of the running `function` body. See
// Semantics.PrefixToTheCallsOwnLocalPersists (#7997).
//
// Asked only of a `function` body's own local. A name the body does not hold
// is given back in every column, so there is nothing to decide for it. A
// POSIX-form body that a `function` body runs reads that body's scope, as a
// declaration in it does: measured, `function g { f; }; f() { typeset y=1;
// y=2 true; typeset -p y; }; g` lists `typeset -x y=2`.
func (r *Runner) prefixToTheCallsOwnLocal(name string) bool {
	defer r.declareInTheKeywordCallersScope()()
	if len(r.scopes) == 0 {
		return false
	}
	top := r.scopes[len(r.scopes)-1]
	if !top.keyword || !top.shadowsValue(name) {
		return false
	}
	return r.ask(r.sem().PrefixToTheCallsOwnLocalPersists,
		"a prefix to a function body's own local persisting")
}

// ownFrozenLocalRefusesTheBuiltinsPrefix reports whether a regular builtin's
// prefix is refused because one of its frozen names is the running `function`
// body's own local, which the prefix would be kept over. A readonly name the
// body does not hold is no refusal there, which is
// Semantics.PrefixToARegularBuiltinIsRefused.
//
// **Whose frozen name it is decides.** Measured 2026-12-28 on ksh93u+
// 2012-08-01 from a script file, five runs, every run identical, with the
// body on lines 2 to 6 and the call on line 9 (#8004):
//
//	typeset -r v=1          (line 2, in `function m`)
//	v=2 true; echo $?       q.sh[9]: m[3]: v: is read only, then 1
//	v=3 echo hi             q.sh[9]: m[4]: v: is read only, no hi
//	v=5 m2                  q.sh[9]: m: line 5: v: is read only, and m
//	                        ends at 1 (m2 a `function` too)
//	typeset -r y=1; y=2 true; echo $?    (at the top level) 0
//
// The refusal of a regular builtin's prefix is located as the builtin speaks,
// `m[3]:` where the function's is `m: line 5:`, and costs the command what a
// refused prefix costs it in front of a program. ksh93 locates the same way a
// prefix value that fails before a builtin; see
// interp/prefixfailurelocation.go.
func (r *Runner) ownFrozenLocalRefusesTheBuiltinsPrefix(frozen []string, p prefixCommand) bool {
	if p.kind != prefixBeforeRegularBuiltin {
		return false
	}
	for _, name := range frozen {
		if r.attrHas(name, attrReadonly) && r.prefixToTheCallsOwnLocal(name) {
			return true
		}
	}
	return false
}

// storeAKeptOwnLocalPrefix makes the store of a prefix kept over a `function`
// body's own local and exports the name it landed on. A reference with no
// target is aimed by the store and is the name exported, where an aimed one
// is written through and its target is. Measured 2026-12-28 on ksh93u+
// 2012-08-01 (#7997):
//
//	v=7; function f { typeset -n x; x=v echo hi; typeset -p v x; }; f
//	                                      v=7, typeset -n -x x=v
//	w=1; function f { typeset -n x=w; x=v echo hi; typeset -p w x; }; f
//	                                      typeset -x w=v, typeset -n x=w
func (r *Runner) storeAKeptOwnLocalPrefix(ctx context.Context, a *syntax.Assign, landsOn string, fresh bool) {
	exported := landsOn
	if _, _, aimed := r.namerefWalk(a.Name); r.isNameref(a.Name) && !aimed {
		exported = a.Name
	}
	outer := r.storingAKeptOwnLocalPrefix
	r.storingAKeptOwnLocalPrefix = true
	r.prefixStore(ctx, a, landsOn, true, fresh)
	r.storingAKeptOwnLocalPrefix = outer
	r.exportedPut(exported, true)
}
