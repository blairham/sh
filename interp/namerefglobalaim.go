// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strings"

	"github.com/blairham/sh/syntax"
)

// A `function` body's own reference that is named like a global, aimed by a
// value at something of the call's own.
//
// ksh93 refuses that one aim and no other: with `x=5` at the top level, `function
// f { typeset -n x; x=nosuch; }` is `x: global reference cannot refer to local
// variable` and the call ends at 1, where the same body with no `x` at the top
// level aims the reference and goes on. A target the shell's own scope already
// holds is taken either way — `x=y` with `y=7` reads 7 — and one the call made
// local is refused, so what the target is decides only once a global of the
// reference's name has been found. The rows are in
// Semantics.GlobalNamedReferenceAimsOnlyOutward (#7951).

// refusedAsALocalAimOfAGlobalsName refuses aiming name at value, and reports
// whether it did, where name is the running `function` body's own unaimed
// reference, the shell's own scope has a name name, and value resolves to
// something of the call's own: the reference itself, a local of the call, or a
// name that is nowhere yet and would be made here.
func (r *Runner) refusedAsALocalAimOfAGlobalsName(name, value string) bool {
	if r.sem().GlobalNamedReferenceAimsOnlyOutward != Yes || len(r.scopes) == 0 || r.storingAKeptOwnLocalPrefix {
		// A prefix kept over the body's own reference aims it without the
		// refusal: measured, `x=5; function f { typeset -n x; x=x echo hi;
		// typeset -p x; echo "in=$x"; }; f` is `hi`, `typeset -n -x x=x`,
		// `in=5`, where `x=x :` is refused (#7997).
		return false
	}
	sc := r.scopes[len(r.scopes)-1]
	if !sc.keyword || !sc.shadowsValue(name) {
		return false
	}
	// What the call's declaration displaced is the shell's own name, because
	// a `function` body is sealed from its callers' locals: a caller's local
	// of the name does not count, measured with `function g { typeset x=1;
	// f; }` taking the aim.
	if !bindingNamesSomething(bindingFromScope(sc, name)) {
		return false
	}
	base := aimedBaseName(value)
	if base == "" {
		// A name with a leading dot is the shell's own namespace and never a
		// local of the call.
		return false
	}
	if base != name && !sc.shadowsValue(base) && r.nameIsHeldAnywhere(base) {
		return false
	}
	// Spoken as the shell whatever made the write: `typeset x=nosuch` and
	// `export x=nosuch` are `f: line 1: x: …` with no builtin's name, as the
	// bare assignment is.
	r.DiagnoseAsTheShellf("%s\n", Wording(r.diag().NamerefGlobalReachesALocal,
		"%[1]s: global reference cannot refer to local variable", name))
	r.assignFailed = true
	r.fatalQuiet()
	return true
}

// programsPrefixAimsTheCallsOwnReferenceInward refuses a prefix in front of a
// program, and reports whether it did, where the prefix's name is the running
// `function` body's own unaimed reference and its value names the reference
// itself, a local of the call, or a name that is nowhere yet: anything but a
// name the shell's own scope holds. The sentence is the global aim's, the
// program is not run, the status is 1 and the body goes on with the reference
// still unaimed. See Semantics.ProgramsPrefixAimingTheCallsOwnReferenceIsRefused.
func (r *Runner) programsPrefixAimsTheCallsOwnReferenceInward(a *syntax.Assign, value string) bool {
	if a.Index != nil || len(r.scopes) == 0 {
		return false
	}
	sc := r.scopes[len(r.scopes)-1]
	if target, ok := r.nameref[a.Name]; !ok || target != "" || !sc.keyword || !sc.shadowsValue(a.Name) {
		return false
	}
	base := aimedBaseName(value)
	if base == "" || (base != a.Name && !sc.shadowsValue(base) && r.nameIsHeldAnywhere(base)) {
		// A name the shell's own scope holds, which the reference could
		// refer out to.
		return false
	}
	if !r.ask(r.sem().ProgramsPrefixAimingTheCallsOwnReferenceIsRefused,
		"a program's prefix aiming a function body's own reference at its own") {
		return false
	}
	r.DiagnoseAsTheShellf("%s\n", Wording(r.diag().NamerefGlobalReachesALocal,
		"%[1]s: global reference cannot refer to local variable", a.Name))
	r.status = 1
	return true
}

// bindingNamesSomething reports whether a saved binding says the name was
// there at all — a value, either table, an export or any letter. `typeset x`,
// `typeset -i x` and `export x` each count, measured (#7951).
func bindingNamesSomething(b staticBinding) bool {
	return b.valueExists || b.arrayExists || b.assocExists ||
		(b.exportedSaid && b.exported) || b.readonly ||
		b.attrs != (nameAttributes{})
}

// nameIsHeldAnywhere reports whether the runner has a name: a value, a value
// it was born with, a produced parameter, or any letter on it.
func (r *Runner) nameIsHeldAnywhere(name string) bool {
	return r.declaredNameHolds(name) || bindingNamesSomething(r.captureBinding(name))
}

// aimedBaseName is the name an aim's value is about: the word in front of a
// subscript, and "" for one that begins with a dot. A member path is kept
// whole, because a member is a name of its own: `x=c.a` over a global
// compound `c` is taken, measured.
func aimedBaseName(value string) string {
	if strings.HasPrefix(value, ".") {
		return ""
	}
	if i := strings.IndexByte(value, '['); i >= 0 {
		return value[:i]
	}
	return value
}
