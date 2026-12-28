// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"sort"
	"strings"
)

// A namespace's own name reads as the names of its members: sorted in byte
// order, joined by one space, each without the namespace in front of it.
// Measured 2026-12-28 on ksh93u+ 2012-08-01 (`/bin/ksh`), under `-c` and from
// a script file, five runs a row, every run identical:
//
//	namespace foo { b=2; a=1; }; echo "[${.foo}]"           [a b]
//	namespace foo { B=1; a=2; _c=3; Z=4; }                  [B Z _c a]
//	namespace foo { c=(x=1 y=2); d=1; }                     [c c.x c.y d]
//	namespace foo { typeset -i n; m=1; }                    [m n]
//	namespace foo { typeset -n r=a; a=1; }                  [a r]
//	namespace foo { a=1; function g { :; }; }               [a]
//	namespace foo { namespace in { q=1; }; a=1; }           [a]
//	namespace foo { a=1; }; .foo.b=2                        [a]
//	namespace foo { a=1; }; unset .foo.a                    [] and set
//	namespace foo { :; }; echo "[${.foo+set}]"              [set]
//
// A compound member brings its own members with it, a declared name with no
// value counts, and a reference counts as itself. A function and a nested
// namespace's members do not, and nor does a member written from outside
// every block: what decides is whether a namespace body made the name, which
// is why namespaceMade is a record of its own rather than a prefix scan of
// the stores. A name a body made and something later unset is left out
// while it holds nothing, and is listed again once it holds something,
// wherever that write happens:
//
//	namespace foo { a=1; }; unset .foo.a; .foo.a=2          [a]
//
// The namespace itself is set from the moment a block for it has run, with
// members or without, so `${.foo+set}` is `set` and `[[ -v .foo ]]` is 0.
// Before this it read as an unset name (#8027).
func (r *Runner) namespaceListing(name string) (string, bool) {
	if len(r.namespaces) == 0 || len(name) < 2 || name[0] != '.' {
		return "", false
	}
	if !r.namespaces[name[1:]] {
		return "", false
	}
	prefix := name + "."
	seen := map[string]bool{}
	for k := range r.namespaceMade {
		if !strings.HasPrefix(k, prefix) || !r.namespaceMemberStands(k) {
			continue
		}
		seen[k] = true
		if r.isCompoundVariable(k) {
			for _, d := range r.compoundDescendants(k) {
				seen[d] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, strings.TrimPrefix(k, prefix))
	}
	sort.Strings(out)
	return strings.Join(out, " "), true
}

// namespaceMemberStands reports whether a member a body made is there now:
// holding a value, declared with no value, or a reference.
func (r *Runner) namespaceMemberStands(k string) bool {
	if _, ok := r.nameref[k]; ok {
		// Ahead of the removed mark, which a reference's own cell carries.
		return true
	}
	if r.attrHas(k, attrRemoved) {
		return false
	}
	if r.isCompoundVariable(k) || r.declaredNameHolds(k) {
		return true
	}
	// A declared name with no value counts only where it carries a letter:
	// `typeset -i n` lists and a bare `typeset n` does not. The bookkeeping
	// marks a declaration leaves on the cell are not letters.
	if r.attrsOf(k)&attributeLetters != 0 || r.isExported(k) {
		return true
	}
	if _, ok := r.floatPrecision[k]; ok {
		return true
	}
	_, ok := r.fieldWidth[k]
	return ok
}

// attributeLetters are the cell marks a declaration letter makes, as against
// the bookkeeping the store keeps about how a name was declared.
const attributeLetters = attrInteger | attrFloatExponent | attrLower | attrUpper |
	attrUnique | attrHidden | attrTraced | attrReadonly | attrExportOn

// recordNamespaceMember notes a member key a namespace body wrote.
func (r *Runner) recordNamespaceMember(member string) {
	if r.namespaceMade == nil {
		r.namespaceMade = map[string]bool{}
	}
	r.namespaceMade[member] = true
}

// forgetNamespaceMembers drops the record of a namespace's members, for
// `unset .ns`, which takes the namespace away with them.
func (r *Runner) forgetNamespaceMembers(name string) {
	prefix := name + "."
	for k := range r.namespaceMade {
		if strings.HasPrefix(k, prefix) {
			delete(r.namespaceMade, k)
		}
	}
}
