// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"slices"
	"strings"
)

// A local declaration takes the name's **members** with it.
//
// A compound variable's members are ordinary names spelled with a dot — see
// compoundvariable.go, which is the whole of that design — and a declaration
// that makes `c` local therefore has a second job: `c.a`, `c.b.q` and every
// other name under `c.` are part of what the declaration displaces. Shadowing
// the bare name alone left the members in the shell's own tables, so a
// function writing `typeset c=(a=1)` wrote `c.a` into its **caller's** scope
// and, worse, took the caller's members away first — silently, at status 0.
//
// Measured on ksh93u+ 2012-08-01, 2026-09-19, `env -i PATH=/usr/bin:/bin
// LC_ALL=C /bin/ksh x.sh` over a script file with stdin on `/dev/null`:
//
//	c=(z=9); function f { typeset c=(a=1); }; f      out=[${c.a}][${c.z}] → [][9]
//	function f { typeset c=(a=1); }; f               ${c.a} empty, ${c+yes} empty
//	c=(z=9); function f { typeset c; c.a=1; }; f     [][9]
//	c=(z=9); function f { typeset -C c; … }          ${c.z} empty inside, 9 after
//	a=1; a.b=2; function f { typeset a=5; … }        ${a.b} empty inside, 2 after
//	c=(z=(q=7)); function f { typeset c=(a=1); }; f  ${c.z.q} is 7 after
//
// The last two are what say the rule is about the **prefix** and not about the
// compound mark: a plain scalar with a child has its child shadowed too, and a
// member nested two deep comes back with the rest. So what a declaration
// shadows is the name *and the namespace under it*.
//
// The controls that say the rule is no wider than that, measured in the same
// run and answered correctly both before this file and after it:
//
//	c=(z=9); function f { c.a=1; }; f                [1][9] — no declaration
//	c=(z=9); f() { typeset c=(a=1); }; f             [1][]  — POSIX-style f()
//	a=(9 9 9); function f { typeset a=(1 2); }; f    (9 9 9) — an array literal
//	s=keep; function f { typeset s=new; }; f         keep   — a scalar
//
// The second is the one that keeps this honest: `typeset` in a `f() { … }`
// body is not local in ksh93 at all (Semantics.TypesetLocalNeedsKeywordFunction),
// so nothing here may fire for it — and nothing does, because it hangs off
// Runner.shadow, which that axis already turns away (#3824).

// noteMemberName records that this shell has a name with a member separator in
// it, or a compound variable to hold one.
//
// A sticky flag and not a count, because it gates work rather than describing
// state: once a member name has existed, a declaration has to ask the question
// even if `unset` has since taken the name away. It is read on the hot path —
// Runner.shadow runs for every name every declaration in every dialect
// touches — and is false for the whole of bash, zsh, dash and ash, which have
// no spelling that could set it.
//
// A name that **begins** with the separator does not set it. That spelling is
// a namespace's own — ksh93's `.sh.version`, or a name a dialect keeps out of a
// script's reach, as zsh's option store `.zsh.setopt` is — and a declaration
// never takes such a name's members with it: measured on ksh93u+ 2012-08-01,
// 2026-10-05, `.foo=x; .foo.bar=1; function f { typeset .foo=2; print
// ${.foo.bar}; }; f` prints `1` inside the call, where the same shape on `c`
// and `c.a` prints nothing. So it is no evidence that a member exists, and
// counting it was what held the flag on in every zsh session: that dialect
// writes its option store on the first `setopt`, and from then on every
// `local` in the shell walked every name it held — about thirty microseconds
// a declaration with two thousand parameters, against the reference's tenth
// of one. See isMemberParent.
func (r *Runner) noteMemberName(name string) {
	if !r.memberNamesInUse && isMemberName(name) {
		r.memberNamesInUse = true
	}
}

// isMemberName is whether a name is spelled as some other name's member: a
// separator, with a parent in front of it that is not itself a namespace.
func isMemberName(name string) bool {
	return name != "" && name[0] != memberSep[0] && strings.Contains(name, memberSep)
}

// isMemberParent is whether a declaration of this name takes the names under
// it along. Every name can, except one spelled as a namespace — see
// noteMemberName for the measurement.
func isMemberParent(name string) bool {
	return name != "" && name[0] != memberSep[0]
}

// shadowCompoundNamespace is the second half of Runner.shadow: the members
// under the name are shadowed with it, and the fresh binding starts empty.
//
// Each member is shadowed through Runner.shadow itself rather than through a
// record of its own, which is what makes the rest of the machinery work
// without knowing this file exists: a shadowed member is an ordinary shadowed
// name, so the scope's exit puts it back, `unset` of a caller's local finds
// it, and the static seal a ksh93 `function` call puts up reads past it.
//
// Empty rather than inherited, which is measured: `c=(z=9); function f {
// typeset -C c; print "${c.z}"; }` writes an empty line there, so the body
// does not see the caller's members through its own declaration.
func (r *Runner) shadowCompoundNamespace(sc *scope, name string) {
	sc.setFlag(flagMemberNamespace, name, true)
	sc.rememberCompoundMark(name, r.compoundVariable[name])
	delete(r.compoundVariable, name)
	for _, m := range r.liveNamesUnder(name) {
		r.ownNameInNamespace(sc, m)
		// Recursive, and it terminates: the guard in Runner.shadow lets a
		// name through once per scope, and every name reached here is longer
		// than the one that reached it. A nested compound's own members are
		// therefore shadowed by the call this one makes for it.
		r.shadow(m)
		r.varsDel(m)
		r.arraysDel(m)
		r.dropAssocTable(m)
		r.attrClear(m, attrRemoved)
	}
}

// liveNamesUnder lists every name the stores hold under the namespace, at any
// depth. The name itself is not among them.
//
// Wider than Runner.compoundDescendants, deliberately: that one is for reading
// a compound's members and skips a name `unset` has hidden, while this one is
// for *displacing* everything under the prefix and a hidden name is part of
// what has to come back.
func (r *Runner) liveNamesUnder(name string) []string {
	prefix := compoundMemberPrefix(name)
	seen := map[string]bool{}
	add := func(k string) {
		if len(k) > len(prefix) && strings.HasPrefix(k, prefix) {
			seen[k] = true
		}
	}
	for k := range r.varsRange() {
		add(k)
	}
	for k := range r.arraysRange() {
		add(k)
	}
	for k := range r.assocsRange() {
		add(k)
	}
	for k := range r.compoundVariable {
		add(k)
	}
	for k := range r.attrNames(attrRemoved) {
		add(k)
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	return out
}

// localizeMemberWrite makes a member local to the scope that owns its
// namespace, before the write that would otherwise create it outside.
//
// This is what a member the *body* creates needs, and the headline case is
// exactly that: `function f { typeset c=(a=1); }` shadows `c` when nothing
// called `c.a` exists yet, so `c.a` is made by the body and has nothing saved
// for it. Without this the name outlived the call — `${c.a}` read `1` and
// `${c+yes}` read `yes` in the caller, where ksh93 has both empty.
//
// Called from the five stores a name can be written through, which is the same
// list Runner.compoundVariableRetyped hangs off and for the same reason: the
// store is the authority and there are five of them.
func (r *Runner) localizeMemberWrite(name string) {
	if !isMemberName(name) {
		// The overwhelming majority of names, and the whole of four dialects:
		// a name with no separator in it can be under no namespace. Nor can
		// one spelled as a namespace, whose parents are all namespaces too
		// and are never taken along by a declaration — see noteMemberName.
		return
	}
	r.noteMemberName(name)
	if len(r.scopes) == 0 {
		return
	}
	if r.memberWriteLocalizedInTheOwningScope(name) {
		return
	}
	r.sealMemberAWriteMakes(name)
}

// memberWriteLocalizedInTheOwningScope makes name local to the scope whose
// declaration owns one of its parents, and reports whether there was one.
//
// The scope is the one a declaration in the running body would take, which
// is the nearest keyword call's where the running call has no scope of its
// own (Runner.declareInTheKeywordCallersScope). **Whose scope the body runs
// in decides**: measured 2026-12-28 on ksh93u+ 2012-08-01, `-c` and script
// files, five runs a row, every run identical (#8029):
//
//	a=0; g() { a.b=2; }; function f { typeset a=1; g;
//	  echo "f [${a.b}]"; }; f; echo "[${a.b}]"           f [2], then []
//	a=0; function g { a.b=2; }; function f { typeset a=1; g;
//	  echo "f [${a.b}]"; }; f; echo "[${a.b}]"           f [], then [2]
//	a=0; g() { a.b=2; }; function f { g; echo "f [${a.b}]"; }; f
//	  echo "[${a.b}]"                                    f [2], then [2]
//
// The POSIX-form g runs in f's scope, so its write is f's own member, as
// the same line written in f's body is, and it goes when f returns; through
// two POSIX-form calls the same, and a keyword caller of f sees nothing
// either. The keyword g has a scope of its own and writes past f's local to
// the shell's a (Runner.sealMemberAWriteMakes). With no local a in f the
// member is the shell's.
func (r *Runner) memberWriteLocalizedInTheOwningScope(name string) bool {
	defer r.declareInTheKeywordCallersScope()()
	sc := r.scopes[len(r.scopes)-1]
	for i := 1; i < len(name); i++ {
		if name[i] != memberSep[0] {
			continue
		}
		parent := name[:i]
		if !sc.flag(flagMemberNamespace, parent) && !r.claimNamespaceHere(parent) {
			continue
		}
		r.ownNameInNamespace(sc, name)
		r.shadow(name)
		sc.rememberCompoundMark(name, r.compoundVariable[name])
		return true
	}
	return false
}

// sealMemberAWriteMakes puts a member a sealed call is about to create
// behind the seal its parent already stands behind, so the caller that made
// the parent local does not see it and the shell's own name keeps it.
//
// **Whose parent the member is decides**, and not which call wrote it.
// Measured 2026-12-28 on ksh93u+ 2012-08-01, `-c`, five runs a row, every
// run identical (#8015):
//
//	a=0; function g { a.b=2; }; function f { typeset a=1; g;
//	  echo "f [${a.b}]"; }; f; echo "[${a.b}]"           f [], then [2]
//	a=0; a.b=7; function g { a.b=2; }; function f { typeset a=1; g;
//	  echo "f [${a.b}]"; }; f; echo "[${a.b}]"           f [], then [2]
//	a=0; function g { a.c=2; }; function f { typeset a=1; a.b=5; g;
//	  echo "f [${a.b}] [${a.c}]"; }; f; echo "[${a.b}] [${a.c}]"
//	                                                     f [5] [], then [] [2]
//	a=0; function g { a.b=2; }; function f { g; echo "f [${a.b}]"; }; f
//	                                                     f [2]: no local a
//
// g reads past f's local a to the shell's own, so a member g writes is a
// member of the shell's own a: f, whose a is its own, sees nothing under
// it, and the shell's a.b is there after f returns. The second row is the
// member that already existed, which the seal already covered; the first
// is the same member made during the call, which no seal had a copy of.
//
// The member is shadowed in the scope that holds the parent, saving what
// the shell's own name has now, and sealed in the call whose seal stands
// in front of the parent, holding what the caller sees: nothing. The
// return of that call then hands the write to the holder's saved copy, as
// it does for every sealed name. See Runner.sealCallerLocals.
//
// Where the holder is itself a sealed call that made the parent local, the
// same goes one seal further out, and on until a holder stands behind no
// seal: `function h { typeset a=H; g; }` called from f's body, with g
// writing `a.b=2`, leaves h and f both reading nothing and the shell's a.b
// at 2, measured in the same run.
func (r *Runner) sealMemberAWriteMakes(name string) {
	sealer, holder, parent := r.sealStandingInFrontOfAParent(name)
	if sealer == nil {
		return
	}
	now := r.captureBinding(name)
	for sealer != nil && holder.record(name) == nil {
		idx := slices.Index(r.scopes, holder)
		if idx < 0 {
			break
		}
		r.installBinding(name, now)
		// Runner.shadow makes its record in the innermost scope, so the
		// scopes above the holder are set aside for the length of the call.
		above := r.scopes
		r.scopes = r.scopes[:idx+1]
		r.ownNameInNamespace(holder, name)
		r.shadow(name)
		holder.rememberCompoundMark(name, r.compoundVariable[name])
		r.scopes = above
		r.varsDel(name)
		r.arraysDel(name)
		r.dropAssocTable(name)
		delete(r.compoundVariable, name)
		r.attrClear(name, attrRemoved)
		sealer.sealed[name] = sealedName{holder: holder, held: r.captureBinding(name)}
		sealer = nil
		if sn, sealed := holder.sealed[parent]; sealed {
			if _, already := holder.sealed[name]; !already {
				sealer, holder = holder, sn.holder
			}
		}
	}
	r.installBinding(name, now)
}

// sealStandingInFrontOfAParent answers the call whose seal stands in front
// of one of name's parents, the scope that holds that parent, and the
// parent, where no call nearer than that seal has a parent or the member of
// its own.
func (r *Runner) sealStandingInFrontOfAParent(name string) (sealer, holder *scope, parent string) {
	for i := len(r.scopes) - 1; i >= 0; i-- {
		sc := r.scopes[i]
		if _, sealed := sc.sealed[name]; sealed || sc.shadows(name) {
			return nil, nil, ""
		}
		for j := 1; j < len(name); j++ {
			if name[j] != memberSep[0] {
				continue
			}
			p := name[:j]
			if sn, sealed := sc.sealed[p]; sealed {
				return sc, sn.holder, p
			}
			if sc.shadows(p) {
				return nil, nil, ""
			}
		}
	}
	return nil, nil, ""
}

// restoreCompoundNamespace puts a namespace back the way the scope found it:
// whatever the call left under the prefix goes, and the compound mark the
// caller's name carried comes back.
//
// The members themselves are *not* put back here. Each one was shadowed as a
// name of its own, so each one is in the scope's list and is restored by the
// ordinary loop — this is only the sweep for what the call created and the
// mark, which no other record carries.
func (r *Runner) restoreCompoundNamespace(sc *scope, name string) {
	if sc.flag(flagMemberNamespace, name) {
		for _, m := range r.liveNamesUnder(name) {
			if sc.namespaceOwned[m] {
				// The scope has a copy of this one and the list will put it
				// back. Asked of namespaceOwned rather than of the records,
				// because restoreShadowedName deletes its records as it goes
				// and the list is in no order: a member restored before its
				// parent had already lost its entry there, and the sweep
				// deleted the caller's value it had just put back. That was
				// order-dependent and so was intermittent — rows with two
				// members passed while rows with one failed.
				continue
			}
			r.varsDel(m)
			r.arraysDel(m)
			r.dropAssocTable(m)
			delete(r.compoundVariable, m)
			r.attrClear(m, attrRemoved)
		}
		sc.setFlag(flagMemberNamespace, name, false)
	}
	if was, ok := sc.boolRecord(recCompoundMarkBefore, name); ok {
		if was {
			if r.compoundVariable == nil {
				r.compoundVariable = map[string]bool{}
			}
			r.compoundVariable[name] = true
		} else {
			delete(r.compoundVariable, name)
		}
		sc.dropRecord(recCompoundMarkBefore, name)
	}
}

// ownNameInNamespace records that this scope holds a copy of one member.
//
// Separate from the scope's other records because it must outlive them:
// restoreShadowedName deletes what it restores, and the namespace sweep runs
// against a list in no particular order, so the question "did this scope
// shadow that member" has to survive the member's own restore.
func (r *Runner) ownNameInNamespace(sc *scope, name string) {
	if sc.namespaceOwned == nil {
		sc.namespaceOwned = map[string]bool{}
	}
	sc.namespaceOwned[name] = true
}

// claimNamespaceHere makes the innermost scope own the namespace under a name
// it has already shadowed, for the case where there was nothing under it when
// the declaration ran.
//
// That case is the issue's second reduction: `function f { typeset c=(a=1); };
// f` shadows a name with no members, and `c.a` is made by the **body**. With
// no namespace recorded there was nothing to say the new member belonged to
// the call, and it outlived it — `${c.a}` read `1` in the caller where ksh93
// has it empty.
//
// It reports whether the scope owns the namespace afterwards, which is false
// for a name no declaration in this scope shadowed — a bare `c.a=1` in a
// function body with no `typeset` is a write to the shell's own name, measured
// and unchanged.
func (r *Runner) claimNamespaceHere(parent string) bool {
	if len(r.scopes) == 0 {
		return false
	}
	sc := r.scopes[len(r.scopes)-1]
	if sc.flag(flagMemberNamespace, parent) {
		return true
	}
	if !sc.shadows(parent) {
		return false
	}
	r.shadowCompoundNamespace(sc, parent)
	return true
}

// rememberCompoundMark records whether a name was a compound variable at the
// moment this scope displaced it.
//
// Written directly rather than through setBool, which deletes on false: absent
// and false are different answers here, exactly as they are for
// recSavedReadonly. Absent means this scope never shadowed the name;
// **false** means it shadowed one that was not a compound, and is what takes
// back a mark the *call* added — `function f { typeset c=(a=1); }; f` must
// leave the caller with no `c` at all, and a record that collapsed the two
// left it holding `typeset -C c=()`.
func (sc *scope) rememberCompoundMark(name string, was bool) {
	if sc.holds(recCompoundMarkBefore, name) {
		return
	}
	sc.putRecord(recCompoundMarkBefore, name, was)
}
