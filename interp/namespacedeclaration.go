// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "strings"

// namespaceDeclarationOperands moves a declaration's operand names into the
// namespace whose body is running, as a plain assignment's name already is.
// Measured 2026-12-28 on ksh93u+ 2012-08-01 (`/bin/ksh`), under `-c` and from
// a script file, five runs a row, every run identical:
//
//	namespace foo { typeset -i n; }; typeset -p .foo.n        typeset -i .foo.n
//	namespace foo { typeset -i n=3; n=n+1; }; typeset -p .foo.n
//	                                                          typeset -i .foo.n=4
//	namespace foo { typeset -n r=a; }; typeset -p .foo.r      typeset -n .foo.r=.foo.a
//	namespace foo { typeset -n r=.sh.version; }; typeset -p .foo.r
//	                                                          typeset -n .foo.r=.sh.version
//
// Here the value landed on the member and the attribute on the plain name,
// so `n=n+1` stored the text, and a valueless declaration or a reference made
// a global (#8042). A reference's target is a name too and moves the same
// way, while a dotted one is left where it is, which is namespaceWriteName's
// own rule.
//
// The moved names come back as a set, because the reference and export
// letters refuse a dotted operand the script wrote and must not refuse one
// written as a plain name: `typeset -n .foo.r=.sh.version` is `is not an
// identifier` in ksh93u+ outside the body, the same as here.
//
// Every name the dialect would not move is handed back unchanged, so outside a
// namespace body, which is every line of five of the six columns, this is
// one comparison.
func (r *Runner) namespaceDeclarationOperands(args []string, f declareFlags) ([]string, map[string]bool) {
	if r.namespace == "" || f.function || f.funcNames {
		return args, nil
	}
	var out []string
	var moved map[string]bool
	for i, a := range args {
		name, value, hasValue, appends := r.declarationOperand(a)
		member := r.namespaceWriteName(name)
		if member == name {
			continue
		}
		if out == nil {
			out = append([]string(nil), args...)
			moved = map[string]bool{}
		}
		moved[member] = true
		if r.literalOperands[name] {
			// The array literal this operand names is written after the
			// builtin returns, through the assignment, which moves its name
			// on its own; it is looked up under the name the builtin holds.
			r.literalOperands[member] = true
		}
		if f.nameref && hasValue {
			value = r.namespaceReferenceTarget(value)
		}
		out[i] = member + operandTail(a, name, value, hasValue, appends)
	}
	if out == nil {
		return args, nil
	}
	return out, moved
}

// namespaceReferenceTarget is the name a reference declared in a namespace
// body points at: the member where there is one, the plain name where that is
// there and the member is not, and the member otherwise. Measured 2026-12-28
// on ksh93u+ 2012-08-01, five runs a row, `typeset -p .foo.r` after each:
//
//	namespace foo { typeset -n r=x; }               typeset -n .foo.r=.foo.x
//	x=5; namespace foo { typeset -n r=x; }          typeset -n .foo.r=x
//	x=5; namespace foo { x=6; typeset -n r=x; }     typeset -n .foo.r=.foo.x
//	typeset -i x; namespace foo { typeset -n r=x; } typeset -n .foo.r=x
//	function x { :; }; namespace foo { typeset -n r=x; }
//	                                                typeset -n .foo.r=.foo.x
//
// So a declared name with no value counts as there and a function does not.
// A dotted target, or one with a subscript, is not a name the region moves.
func (r *Runner) namespaceReferenceTarget(target string) string {
	if !isNamespaceName(target) {
		return target
	}
	member := namespaceMemberName(r.namespace, target)
	if !r.namespaceMemberStands(member) && r.namespaceMemberStands(target) {
		return target
	}
	return member
}

// namespaceReferenceByItsPath is what a reference that is a namespace's
// member reads as when the script names it by its dotted path: the name it
// points at, not the value there. Inside the body the namespace is left off
// the front of that name. Measured 2026-12-28 on ksh93u+ 2012-08-01, five runs
// a row:
//
//	namespace foo { typeset -n r=a; a=1; echo "[${.foo.r}]"; }   [a]
//	… ; echo "[${.foo.r}] [${#.foo.r}] [${.foo.r+set}]"          [.foo.a] [6] [set]
//	x=5; namespace foo { typeset -n r=x; }; echo "[${.foo.r}]"   [x]
//	namespace foo { typeset -n r; }; echo "[${.foo.r+set}]"      [], and no refusal
//
// `$r` inside the body, and a second reference aimed at `.foo.r`, still read
// through it to `1`: only the path as written answers with the name.
func (r *Runner) namespaceReferenceByItsPath(name string) (value string, set, ok bool) {
	if len(r.namespaces) == 0 || len(name) < 2 || name[0] != '.' {
		return "", false, false
	}
	ns, _, member := r.splitNamespaceMember(name)
	if !member {
		return "", false, false
	}
	target, isRef := r.nameref[name]
	if !isRef {
		return "", false, false
	}
	if r.namespace == ns {
		target = strings.TrimPrefix(target, "."+ns+".")
	}
	return target, target != "", true
}

// operandTail is what follows the name in a declaration operand, rebuilt
// around a value that may have moved.
func operandTail(operand, name, value string, hasValue, appends bool) string {
	if !hasValue {
		return strings.TrimPrefix(operand, name)
	}
	if appends {
		return "+=" + value
	}
	return "=" + value
}
