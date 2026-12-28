// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// A declaration whose operand names an array element rather than a variable.
//
// `typeset a[1]=v` was accepted and did nothing: the operand was split at its
// `=`, `a[1]` was handed to the variable store as if the brackets were part of
// the name, and every read of `${a[1]}` afterwards was empty at status 0.
// Measured 2026-09-07 — bash 5.3, bash-as-sh, bash 3.2, ksh93u+ and zsh 5.9.2
// all create the element, and a plain `a[1]=v` on a line of its own was
// already right here, so the divergence was the declaration builtin's own
// path and not the array store's (#1203).
//
// What the declaration does to the *variable* beside writing the element is a
// different question, and the panel gives it more than one answer — see
// Semantics.SubscriptedOperandTakesALocalDeclaration and its two neighbors.
// An element is not a name, so a shell that would have to freeze, type or
// localize the whole array refuses the operand instead.

// declareElement writes the element a declaration's subscripted operand names.
//
// The attributes and the scope are applied to the *base* name, which is the
// variable they are about: `typeset -x a[1]=v` exports `a` and writes the
// element, and `typeset -A m; typeset m[k]=v` places a key in the table rather
// than an element numbered by whatever `k` evaluates to.
// Nothing comes back: a refusal has already set r.unspecified or ended the
// script, and a readonly name that will not take the write has already left
// r.assignFailed for the builtin's own status to read. A status of its own
// would have to be merged with those three at every call site and could only
// disagree with them.
// leading are the subscripts written *before* sub, where the dialect lets a
// declaration's operand carry a chain — `typeset a[1][2]=v`, whose value goes
// at 2 of the array held in element 1. Nil is one subscript, which is every
// operand in every other dialect. See interp/chainassign.go, which the plain
// `a[1][2]=v` spelling reaches by the other route; the two have to agree,
// since ksh93 answers them identically.
//
// appends is the `+` of `typeset a[1]+=v`, and it joins what the element held
// rather than replacing it — the same store the bare `a[1]+=v` statement
// reaches, which is why this hands the work to the same two calls. Whether
// the operand is read at all is
// Semantics.DeclarationTakesASubscriptedAppendOperand, answered before the
// operand became a name; by here it is a store and not a question. Nothing
// arrives with it set unless it was written, so the columns that refuse the
// operator never reach the join.
func (r *Runner) declareElement(
	base string,
	leading []string,
	sub, value string,
	appends bool,
	f *declareFlags,
	shadows bool,
) {
	// **A name that is already a reference**, which is settled in front of
	// everything else here because it decides what the rest of the operand is
	// even about: one column takes the attribute off and writes the element
	// on the name itself, the other leaves the reference standing and writes
	// through it. See namerefUnderASubscriptedOperand.
	//
	// Ahead of the subscript's own text for the same reason bash puts its
	// warning ahead of everything the operand could report: the question is
	// about the name, and the element does not exist yet.
	r.namerefUnderASubscriptedOperand(base)
	if r.unspecified || r.ctl == controlExit {
		return
	}
	// In the dialect whose local starts fresh, the shadow comes first, so
	// that everything below asks about the new cell rather than the outer
	// one: its kind, its value and its freeze are none of them the outer
	// name's. See Semantics.SubscriptedOperandLocalStartsFresh.
	fresh, shadowed := false, false
	if shadows && !f.global && r.sem().SubscriptedOperandLocalStartsFresh == Yes {
		fresh, _ = r.shadowTypeset(base)
		if r.unspecified {
			return
		}
		shadowed = true
		if fresh {
			r.startTheLocalFresh(base)
		}
	}
	// The refusals of the element come ahead of the round, so they read the
	// subscript as it reached the builtin and nothing in it runs. Measured
	// 2026-12-26 on zsh 5.9.3 under `-c` with `i=0` in front: `readonly
	// "x[\$((i++))]=v"` writes `x[$((i++))]: can't create readonly array
	// elements` and leaves i at 0, and so do `integer`, `typeset -A` and a
	// `typeset` in a function that would make the array local, each with its
	// own sentence quoting the text unexpanded; with `$((1+))` in place of
	// `$((i++))` they write that sentence and not the arithmetic's, at 1.
	//
	// A freeze that writes nothing of its own comes after it: bash 5.3.20's
	// `declare -r 'x[$((i++))]=v'` leaves i at 1 and the array frozen (#7728).
	frozenFirst := f.readonly && !f.readonlyOff && r.sem().ReadonlyElement == ReadonlyElementFrozenFirst
	if !frozenFirst && r.elementDeclarationRefused(base, sub, f, shadows) {
		return
	}
	// In front of everything else below, because what the subscript *is*
	// decides which element the rest is about: a text that a second round
	// turns into `x y` names that key everywhere after this line, the store's
	// complaints included. See declarationSubscriptText.
	sub = r.declarationSubscriptText(base, sub)
	if r.unspecified || r.givingUpAlready() {
		// Or the round failed to expand: see expandedSubscriptText (#7633).
		// That failure leaves the refused store's number, as `typeset
		// 'x[1+]=v'` does. See failedRoundIsARefusedStore.
		if r.failedRoundIsARefusedStore() {
			r.storeRefusalEndedTheDeclaration()
		}
		return
	}
	if frozenFirst && r.elementDeclarationRefused(base, sub, f, shadows) {
		return
	}
	// Behind the attribute refusals, which is measured — zsh's `readonly
	// 'a[]'=v` is the readonly sentence and not this one — and in front of
	// everything the operand does, since a refused operand writes no element
	// and takes no attribute. See emptyDeclarationSubscript.
	if r.emptyDeclarationSubscript(base, sub, true) {
		return
	}
	// Before the attributes land, because whether the table letter on *this*
	// command reaches *this* command's subscript is a dialect's answer and
	// not an ordering the engine may pick — see
	// Semantics.TableLetterReachesItsOwnOperandsSubscript.
	tableBefore := r.assocDeclared(base)
	// Ahead of the shadow, because the shadow is what hides the answer: a
	// local cell is not frozen just because the caller's was, so a check
	// behind it asks about a cell nothing has ever frozen and takes the
	// write. `readonly q; f(){ local q[0]=v; }` was silently 0 here and
	// `local: q: readonly variable` at 1 in the reference — an assignment to
	// a frozen name, accepted.
	//
	// The whole-name spelling beside it already asked first, which is why
	// `local q=v` over the same name refused and only the subscripted form
	// went through. Measured 2026-09-23 on bash 5.3.20, four shapes inside a
	// function and all four refused: `local q[0]=v` and `declare q[0]=v`
	// over a frozen scalar, `local a[0]=z` over a frozen array, and
	// `declare t[k]=z` over a frozen table. At the top level, where no
	// shadow is taken, this shell already refused all four — which is what
	// says it is the shadow and not the subscript (#4163).
	if len(leading) > 0 && r.diag().FrozenElementRefusalNamesTheElement && r.freezeRefuses(base, assignedByDeclaration) {
		// A chain, named by its first element as it resolved: `readonly r;
		// typeset r[1+1][2]=z` is `r[2]: is read only`. See
		// Diagnostics.FrozenElementRefusalNamesTheElement (#6734).
		if root, ok := r.declaredChainRoot(base, leading[0], tableBefore); ok {
			r.refuseReadonlySpokenAs(base, base+"["+root+"]", assignedByDeclaration)
		}
		return
	}
	if tableBefore && r.freezeRefuses(base, assignedByDeclaration) {
		// What the refusal leaves behind, ahead of the refusal. See
		// interp/refusedstoretrace.go.
		r.refusedTableStoreKeepsTheKey(base, sub)
	}
	if r.refuseReadonly(base, assignedByDeclaration) {
		// By the base's name, which is the same rule `unset a[0]` follows.
		return
	}
	if shadows && !f.global && !shadowed {
		// The array the element belongs to is what becomes local, and it has
		// to become local before the element is written or the write lands
		// on the caller's array and the shadow puts an empty one over it.
		fresh, _ = r.shadowTypeset(base)
		if r.unspecified {
			return
		}
	}
	// After the shadow, for the reason biDeclare gives: these are the local
	// array's attributes and not the caller's (#1673).
	//
	// Where the dialect records them at all: one column gives a subscripted
	// operand's letters to nothing, so `typeset -x a[1]=v` there lists the
	// name without the `x` while a whole-name `typeset -x a=(p q)` lists it
	// with one. See Semantics.SubscriptedOperandCarriesTheAttributes.
	if *f != (declareFlags{}) {
		// Asked only where there is a letter to record. `typeset a[1]=v`
		// names no attribute at all, so the two answers cannot part over it
		// and a dialect need not have one.
		if !r.ask(r.sem().SubscriptedOperandCarriesTheAttributes,
			"a subscripted operand's declaration recording its letters on the name") {
			f = &declareFlags{}
		}
		if r.unspecified {
			return
		}
	}
	r.applyAttributes(base, f)
	// And the cell that shadow made holds none of the caller's elements, so
	// the subscript this declaration writes is the only one in it: measured,
	// `arr=(a b c); f(){ local arr[1]=z; }` lists `([1]="z")` and the same
	// line at the top level lists all three with `b` replaced. See
	// freshcell.go.
	// hasValue is true so the kind-change axis is not asked here: a
	// subscripted operand always carries one, and what a declaration with a
	// value does to a name already the *other* kind of compound is a
	// question of its own that the panel splits differently — see
	// compoundKindChanged.
	r.markCompoundForAnElementDeclaration(base, fresh, f)
	// The store's own complaints do not name the builtin, where the refusals
	// above do: measured, `export a[0]=v` and `typeset a[0]=v` in the shell
	// whose arrays start at one both say `a: assignment to invalid subscript
	// range` with no builtin in the location, and `readonly a[1]=v` from the
	// same shell says `readonly:` in it. Put aside and given back, the way
	// badSubscriptOperand and the readonly refusal already do it.
	//
	// The name is recorded rather than only put aside, because the one
	// complaint in here that is the *language's* still wants it: ksh93 writes
	// `typeset: b c: arithmetic syntax error` for an unevaluable subscript
	// and located it as the builtin's, where `typeset` lost its name entirely
	// here. See Runner.badSubscriptToADeclaration, which is the only reader —
	// the region's other refusals are the store's own and keep the shell's
	// location in that column too (#3496).
	outer := r.inBuiltin
	r.inBuiltin, r.declarationSpeaker = "", outer
	defer func() {
		r.inBuiltin, r.declarationSpeaker = outer, ""
		r.storeRefusalEndedTheDeclaration()
	}()
	if len(leading) > 0 {
		// A chain, whose first subscript is leading[0] and whose value lands
		// under sub inside what the links before it named. The walk is
		// interp/chainassign.go's, shared with the plain `a[1][2]=v`
		// spelling that reaches it by the other route.
		r.declareChainedElement(base, leading, sub, value, appends, tableBefore)
		if f.readonly && !f.readonlyOff {
			r.markReadonly(base)
		}
		return
	}
	key, evaluated, isKey := r.subscriptedOperandKey(base, sub, tableBefore)
	switch {
	case r.unspecified:
		return
	case isKey && !evaluated:
		r.setDeclaredAssocElem(base, key, value, appends)
	case isKey:
		// A table whose letter arrived too late to be read: the subscript was
		// evaluated as an expression and the number it came to is the key.
		idx, err := r.subscriptValue(sub)
		if err != nil {
			r.badSubscriptToADeclaration(sub, err)
			return
		}
		r.setDeclaredAssocElem(base, itoa(idx), value, appends)
	default:
		// A pair names a span where the comma is a range, exactly as on the
		// left of a plain assignment: measured on zsh 5.9.2 with
		// `a=(p q r s)`, `typeset "a[2,3]"=W` is `p W s` and `typeset
		// "a[1,0]"=W` is `W p q r s`, where reading the comma as the
		// arithmetic operator wrote element 3 and refused `1,0` (#5440).
		if from, to, outcome := r.subscriptSpan(sub, appends); outcome == spanReported {
			return
		} else if outcome == spanResolved && r.spanReplacesElements(base) {
			elems, _ := r.arrayElemsOfTheName(base)
			r.spliceElementSpan(base, sub, elems, from, to, []string{value})
			if r.unspecified || r.ctl == controlExit {
				return
			}
			break
		} else if outcome == spanResolved && r.subscriptSplicesCharacters(base) {
			// And over a string, a span of its characters: `s=abcd;
			// typeset "s[2,3]"=XY` is `aXYd`. No refusal for a span below
			// the first character here: the one such pair is `0,0`, whose
			// ends agree and which the single subscript answers.
			r.spliceCharacterSpan(base, from, to, value, false)
			break
		}
		idx, err := r.subscriptValue(sub)
		if err != nil {
			r.badSubscriptToADeclaration(sub, err)
			return
		}
		refusal := r.elementStoreRefusal(func() {
			if appends {
				// The statement's own store: `typeset a[1]+=q` joins what
				// the element holds exactly as `a[1]+=q` does, through the
				// name's attributes — measured on the column that takes it,
				// `typeset -i a; a[1]=2; typeset a[1]+=3` is 5.
				r.appendArrayElem(base, idx, sub, value)
			} else {
				r.setArrayElem(base, idx, sub, value)
			}
		})
		if refusal != "" {
			// Out of range, and the declaration decides what that costs.
			// The store's sentence, from the shell's location: ksh93 writes
			// `a: subscript out of range` with no builtin in front of it.
			r.status = r.badSubscriptGivesUp(r.sem().OutOfRangeElementToADeclaration,
				"how much a declaration gives up for an operand's subscript out of range", refusal)
			r.assignFailed = true
			return
		}
		if r.unspecified || r.ctl == controlExit {
			return
		}
	}
	if f.readonly && !f.readonlyOff {
		r.markReadonly(base)
	}
}

// setDeclaredAssocElem stores a declaration's keyed element, joining what the
// key held where the operand carried the append operator.
//
// Through appendedValue rather than with `+`, because the name's attributes
// decide which join this is — the same route Runner.appendOverCompound takes
// for the whole name. A refused join has already reported itself and leaves
// the key as it was.
func (r *Runner) setDeclaredAssocElem(base, key, value string, appends bool) {
	if appends {
		v, ok := r.appendedValue(base, r.assocsAt(base)[key].scalar(), value)
		if !ok {
			return
		}
		value = v
	}
	r.setAssocElem(base, key, value)
}

// storeRefusalEndedTheDeclaration is the status a declaration leaves behind
// when the *store* refused its element and ended the shell.
//
// One dialect leaves 0 there where every other refusal it makes leaves 1,
// with byte-identical stderr and nothing after it running either way, so what
// moves is the number alone (#1770).
//
// **Where that 0 is raised back to 1 is not the route**, which is what this
// used to test: a subshell in a *script file* leaves 0 there and an `&&` list
// under `-c` leaves 1, so both halves of `Route == RouteCommandString` were
// wrong (#3504). Runner.refusalZeroIsRaisedBackToOne holds the three places
// that raise it, measured, and is shared with the two sites next door rather
// than restated here.
//
// Called from the one place the builtin's name is put aside, and that is the
// whole of the scoping. The region exists because zsh's store complains
// without naming a builtin where the builtin's own refusals name one, and the
// route split follows exactly the same line: every refusal raised inside the
// region moves and every one raised outside it — the readonly refusal, the
// three inconsistent-type ones, a name that is not a name — stays at 1. A
// rule written instead as "a bad subscript" or as "a declaration that ends
// the script" would have taken all six of those with it.
//
// Both fields, for the reason setArrayOperands gives: controlExit is what Run
// reports and the builtin's own return value is read separately, so a caller
// looking at either has to see the same answer. declareElement returns
// nothing, so r.status is the whole of it here.
func (r *Runner) storeRefusalEndedTheDeclaration() {
	r.refusalLeavesZero(r.sem().StoreRefusalOfADeclaredElementLeavesZero,
		"a declaration whose store refused its element leaving 0 behind", r.status)
}

// elementDeclarationRefused asks the three axes a declaration of an element
// runs into, and reports the refusal where the dialect has one.
//
// Three questions rather than one, because they are three different things a
// declaration does to the variable and the panel does not answer them
// together: measured 2026-09-07, zsh 5.9.2 refuses all three and bash 5.3 and
// ksh93u+ take the integer attribute and the local scope, while the readonly
// one splits three ways and only two of the three are answered here.
func (r *Runner) elementDeclarationRefused(base, sub string, f *declareFlags, shadows bool) bool {
	d := r.diag()
	// Ahead of the other three, which is measured rather than arbitrary: in
	// the one shell that refuses, `typeset -rA m[k]=v` answers with this
	// sentence and not the readonly one. The guard is what keeps the three
	// from ordering into a cycle — see
	// Semantics.SubscriptedOperandTakesTheContainerAttribute.
	if (f.array || f.assoc) && !f.remove && !r.typeLetterTakesTheCompoundLetter(f) &&
		!r.ask(r.sem().SubscriptedOperandTakesTheContainerAttribute,
			"a container attribute on a declaration of one array element") {
		if !r.unspecified {
			r.refuseElementDeclaration(base, sub, d.ContainerElementRefusal)
		}
		return true
	}
	if r.unspecified {
		return true
	}
	if f.readonly && !f.readonlyOff {
		switch r.readonlyElementPolicy() {
		case ReadonlyElementRefused:
			r.refuseElementDeclaration(base, sub, d.ReadonlyElementRefusal)
			return true
		case ReadonlyElementFrozenFirst:
			r.freezeBeforeTheElementWrite(base, *f)
			return true
		case ReadonlyElementWritten:
		default:
			return true
		}
	}
	if f.integer && !f.remove &&
		!r.ask(r.sem().SubscriptedOperandTakesTheIntegerAttribute,
			"an integer attribute on a declaration of one array element") {
		if !r.unspecified {
			r.refuseElementDeclaration(base, sub, d.IntegerElementRefusal)
		}
		return true
	}
	// **Only where a local would have to be made.** The question the axis
	// asks is whether a subscripted operand may *create* the local, and a
	// name this call has already declared local is not that question: the
	// element goes into the local that is already standing, exactly as a bare
	// `array[1]=a` statement would put it there.
	//
	// Measured 2026-09-28 on zsh 5.9.2 under `-f` from a script file:
	// `f(){ local -a array; typeset array[1]=a array[2]=b; print $array }` is
	// `a b` there and was this refusal here. The controls are what make it a
	// rule about the **local** rather than about the element, and they are
	// the rows that already agreed:
	//
	//	f(){ typeset array[1]=a }                	refused, both
	//	array=(1 2); f(){ typeset array[1]=X }   	refused, both — a global
	//	                                          	is not a local of this call
	//	g(){ typeset array[1]=a }
	//	f(){ local -a array; g }                 	refused, both — the local
	//	                                          	belongs to the caller
	//	typeset array[1]=a                       	taken, both — no scope at all
	//
	// So the refusal turns on one thing: whether *this* call has the name.
	// localCell is that question and is the same one shadowTypeset asks
	// before taking a second copy of a name a function declared twice.
	//
	// The **innermost** scope and not any live one, which the third row above
	// pins: a callee refuses over its caller's local. A brace group is not a
	// scope and does not change the answer — `f(){ local -a array; { typeset
	// array[1]=a } }` is `a` in the reference — and a subshell carries the
	// scopes it was forked with, so the element lands inside it and the outer
	// call sees nothing, which is the subshell and not this rule (#5106).
	return r.localElementDeclarationRefused(base, sub, f, shadows)
}

// subscriptedLiteralOperandRefused reports whether a literal written through
// a subscript on this line, `local b[1]=(p q)`, is refused before the
// utility brings its bare name into being, having said so.
//
// It asks the question a subscripted scalar operand asks: measured
// 2026-10-16 on zsh 5.9.2 `-f`, `f(){ local b[1]=(p q) }; f` and the same
// under `typeset` are `f:local: b[1]: can't create local array elements`
// and the script ends, where over a local the call already made the literal
// splices and at the top level it is taken. The operand reaches the
// utility as the bare name, so the literal is looked up to find it was one.
func (r *Runner) subscriptedLiteralOperandRefused(name string, f *declareFlags) bool {
	for _, op := range r.arrayOperands {
		a := op.assign
		if a.Name != name || a.Index == nil || len(a.Leading) > 0 || a.Members != nil {
			continue
		}
		return r.localElementDeclarationRefused(name, a.IndexText, f, true)
	}
	return false
}

// localElementDeclarationRefused is the last of those questions on its own,
// for the operand that writes a literal through a subscript and reaches the
// utility as a bare name: whether naming one element may make the array a
// local of this call. See elementDeclarationRefused for the rows.
func (r *Runner) localElementDeclarationRefused(base, sub string, f *declareFlags, shadows bool) bool {
	if shadows && !f.global && len(r.scopes) > 0 && !r.localCell(base) &&
		!r.ask(r.sem().SubscriptedOperandTakesALocalDeclaration,
			"a declaration of one array element making the array local") {
		if !r.unspecified {
			r.refuseElementDeclaration(base, sub, r.diag().LocalElementRefusal)
		}
		return true
	}
	return false
}

// declarationSubscriptText is the subscript a declaration's operand names,
// after the round of expansion Semantics.DeclarationOperandExpandsItsSubscript
// records.
//
// The operand arrives as one string — `typeset 'a[$k]'=v`, or the same word
// produced by a value — so the brackets were never lexed and the `$k` between
// them is three characters. Two columns expand them here and one reads them as
// the key; the axis is where that is written down, together with the rows.
//
// The cheap test comes first and runs nothing, so the ordinary `typeset
// a[1]=v` and `typeset 'a[k]'=v` never put the question. The axis then comes
// before the expansion rather than after it, which is the order that matters:
// a subscript holding `$(cmd)` must not run cmd in a dialect whose answer is
// that the text stands as written.
func (r *Runner) declarationSubscriptText(base, sub string) string {
	if !subscriptTextCouldExpand(sub) {
		return sub
	}
	if !r.ask(r.sem().DeclarationOperandExpandsItsSubscript,
		"a declaration's operand expanding a subscript that reached it as text") {
		return sub
	}
	// Reassembled rather than expanded on its own, because
	// expandedSubscriptText reads a whole `name[sub]`: that is the one route
	// from text to the parameter expansion it spells, and it is what makes
	// the two sites' second round the same round.
	if key, again := r.expandedSubscriptText(base + "[" + sub + "]"); again {
		return key
	}
	return sub
}

// subscriptedOperandKey is the key a subscripted operand's element goes under,
// where the base names a table — the text between the brackets, or the number
// the text evaluates to.
//
// A table declared *earlier* takes the key everywhere: `typeset -A m; typeset
// m[k]=v` stores under `k` in bash and ksh93 alike. The question is only about
// the letter written on the same command as the operand, and there the two
// part — measured 2026-09-12 on bash 5.3.15 and ksh93u+ 2012-08-01:
//
//	typeset -A m[k]=v      bash declare -A m=([k]="v")   ksh93 typeset -A m=([0]=v)
//	k=7; typeset -A m[k]=v bash declare -A m=([k]="v")   ksh93 typeset -A m=([7]=v)
//	typeset -A m[1+1]=v    bash declare -A m=([1+1]="v") ksh93 typeset -A m=([2]=v)
//
// #1380's re-measurement read the first row as ksh93 *discarding* the
// subscript and storing under `0`. The second and third rows say otherwise and
// cannot agree by accident: `0` was the value of the unset name `k`, and with
// `k=7` the key is `7`. The subscript is evaluated because the letter has not
// landed yet, which is the same ordering answer ReadonlyElement records for
// the freeze and not a rule about tables at all.
//
// Asked only where the letter is what made the difference. A base that was
// already a table, and a base that is not one either way, raise no question
// between the two readings.
// The three results are the key, whether it had to be *evaluated* to become
// one, and whether the base is a table at all.
func (r *Runner) subscriptedOperandKey(base, sub string, tableBefore bool) (key string, evaluated, isKey bool) {
	if tableBefore {
		return sub, false, true
	}
	if !r.assocDeclared(base) {
		return "", false, false
	}
	if r.ask(r.sem().TableLetterReachesItsOwnOperandsSubscript,
		"a table letter reaching the subscript of an operand on its own command") {
		return sub, false, true
	}
	// Still a table — the letter did land — so the element goes in it under
	// the number rather than beside it in an indexed array the name does not
	// have. ksh93 lists `typeset -A m=([7]=v)` for `k=7; typeset -A m[k]=v`,
	// which is the table holding the key `7`.
	return "", true, !r.unspecified
}

// freezeBeforeTheElementWrite is ReadonlyElementFrozenFirst: the container the
// letters name is declared, the freeze lands on it, and the element write is
// then lost to the freeze the same declaration has just applied.
//
// The order is the whole of it. Every other declaration here writes and then
// freezes, which is why this cannot be reached by moving a line: the write has
// to be *given up* rather than deferred, and the container still has to exist
// afterwards.
//
// f.array unless a table was asked for, because bash makes a subscripted
// operand's base an indexed array whether or not a container letter was
// written — `typeset -r a[1]=v` lists `declare -ar a=()` — and promotes a
// scalar it finds into element 0 rather than discarding it.
//
// Reported through the store's refusal rather than the builtin's, and at
// status 0: `typeset -r a[1]=v` says `a: readonly variable` where an
// already-frozen `typeset a[1]=v` says `typeset: a: readonly variable` at 1.
func (r *Runner) freezeBeforeTheElementWrite(base string, f declareFlags) {
	if !f.assoc {
		f.array = true
	}
	r.applyAttributes(base, &f)
	r.markCompoundForAnElementDeclaration(base, false, &f)
	if r.unspecified {
		return
	}
	r.markReadonly(base)
	outer := r.inBuiltin
	r.inBuiltin = ""
	defer func() { r.inBuiltin = outer }()
	r.diagf("%s\n", Wording(r.diag().ReadonlyVariable, "%s: readonly variable", base))
}

// refuseElementDeclaration reports the refusal and ends the script.
//
// Fatal, in the one shell that has these: measured, `readonly a[1]=v` and
// `typeset -r a[1]=v` each print their line and nothing after them runs, in a
// file and through `-c` alike. The complaint names the operand as it was
// written rather than the base, which is the opposite of what a readonly
// refusal names — a refusal to *create* is about the element.
func (r *Runner) refuseElementDeclaration(base, sub, wording string) {
	r.diagf("%s\n", Wording(wording, "%[1]s[%[2]s]: cannot declare an array element", base, sub))
	// The status is the dialect's own answer for a fatal error rather than a
	// number of this refusal's: setFatalStatus is what fatalQuiet consults,
	// and a status set in front of it was simply overwritten.
	r.fatalQuiet()
}

// readonlyElementPolicy is the dialect's answer for a declaration that would
// freeze the array its operand names an element of.
func (r *Runner) readonlyElementPolicy() ReadonlyElementPolicy {
	p := r.sem().ReadonlyElement
	if p == ReadonlyElementUnspecified {
		r.diagf("%s\n", r.unanswered("a declaration of one array element freezing the whole array"))
		r.status = 2
		r.unspecified = true
	}
	return p
}

// namerefUnderASubscriptedOperand settles what a declaration's **subscripted**
// operand does to a name that is already a reference.
//
// Nothing comes back, for the reason declareElement itself gives: where the
// attribute is taken off there is an ordinary name left and the operand
// carries on over it, and where the reference stands and refuses, the refusal
// has already ended the script. The caller reads r.ctl, which is the same
// thing every other refusal in this file leaves behind.
//
// `typeset -n xref; typeset -a xref[1]=one` is two answers, and the aimed
// shape is where they really part rather than only in the words. Measured
// 2026-09-23 from script files under `env -i` with a scratch HOME, against
// bash 5.3.20 and 5.3.15 — which agree — and ksh93u+ 2012-08-01:
//
//	array=(p q); typeset -n xref=array; typeset -a xref[1]=one
//	  bash    warning: xref: removing nameref attribute, and `xref` *is*
//	          the array afterwards while `array` still holds (p q)
//	  ksh93   `xref` is still the reference and `array` is (p one)
//
// So one column takes the attribute off and lands the element on the name,
// and the other writes through — which is
// Semantics.NamerefDroppedByASubscriptedOperand, asked here because here is
// where a subscripted operand meets a reference and nowhere else does.
//
// The **unaimed** shape is where this shell was wrong in both columns at
// once: `typeset -n xref; typeset -a xref[1]=one` aimed the reference at
// `one`, where bash takes the attribute off and writes the element and ksh93
// answers `xref: no reference name` and ends the script at 1. Nobody aims a
// reference with a subscript, and the refusal below is the ordinary
// unaimed-use one — the cost is the script, which is what a *write* through
// an unaimed reference costs everywhere else here. See
// Diagnostics.NamerefUnaimedUse.
//
// The plain statement `xref[1]=one` is a different road and keeps the
// reference in both columns; the literal `xref=([1]=one)` is a third, and
// there the drop is the shell's own with only the sentence per dialect — see
// Diagnostics.NamerefArrayLiteralDropsTheAttribute.
func (r *Runner) namerefUnderASubscriptedOperand(base string) {
	if !r.isNameref(base) {
		return
	}
	if r.ask(r.sem().NamerefDroppedByASubscriptedOperand,
		"a declaration's subscripted operand taking a name reference's attribute off") {
		if w := r.diag().NamerefArrayLiteralDropsTheAttribute; w != "" {
			r.DiagnoseAsTheShellf("%s\n", Wording(w, "warning: %[1]s: removing nameref attribute", base))
		}
		r.unsetNameref(base)
		return
	}
	if r.unspecified {
		return
	}
	if aimless, unaimed := r.unaimedReferenceBase(base); unaimed {
		r.refuseUnaimedReference(aimless, "")
		r.fatalQuiet()
	}
}
