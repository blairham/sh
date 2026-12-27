// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"slices"
	"strings"
)

// What a parameter *is*, for a dialect that reports on the shell's own.
//
// The core keeps the attribute tables and names none of them to a script.
// One shell publishes them as an association from every name to a
// hyphen-joined description, another prints them as letters after `declare
// -p`, and a third has no way to ask at all — so the wording belongs to the
// dialect the same way every other wording does, and what the core owes it
// is the facts.
//
// This is the same seam as ListedOptions and exists for the same reason: the
// tables are unexported, a dialect package cannot read them, and copying
// them out would give two answers to one question.

// ParameterKind is what a name holds.
//
// One kind per name, and the container wins over the numeric attribute —
// measured, `typeset -ia ia; ia=(1 2)` describes as an array and not as
// anything integer, as does the float spelling. So an integer array is
// ArrayParameter, and IntegerParameter is only ever a scalar's.
type ParameterKind int

const (
	// ScalarParameter is a name holding one value, which is every name
	// carrying none of the other four.
	ScalarParameter ParameterKind = iota
	// ArrayParameter is an indexed array, of whatever element attribute.
	ArrayParameter
	// AssocParameter is an associative array.
	AssocParameter
	// IntegerParameter is a scalar carrying the integer attribute.
	IntegerParameter
	// FloatParameter is a scalar carrying the floating-point attribute.
	FloatParameter
)

// ParameterJustification is which side of a fixed width a name's value is
// kept on, for the three letters that present a value in a set number of
// characters — `typeset -L`, `-R` and `-Z`.
//
// The *fill* is a second fact and not a third value here: a right-justified
// name pads with blanks or with zeros and both are right-justified, which is
// the split interp/fieldwidth.go already carries and which one shell's type
// word spells out as `right_blanks` against `right_zeros`.
type ParameterJustification int

const (
	// NoJustification is a name carrying none of the three letters.
	NoJustification ParameterJustification = iota
	// LeftJustified keeps the left of the value and pads on the right.
	LeftJustified
	// RightJustified keeps the right of the value and pads on the left.
	RightJustified
)

// ParameterAttributes is everything the runner knows about one name.
//
// Deliberately not a set of letters: the letters are a dialect's spelling of
// these, and two shells spell the same attribute differently. Nor is there a
// field for an attribute this runner does not track — a field answering false
// for something never recorded would read as a measurement rather than as a
// gap.
type ParameterAttributes struct {
	Kind ParameterKind
	// Local is a name a declaration in *some* live function scope shadowed,
	// so the cell is that call's and goes away with it. A caller's local
	// read from a callee is local: the binding the read reaches is still a
	// call's.
	Local    bool
	Exported bool
	Readonly bool
	// Lower and Upper are the case attributes, which fold a value on the way
	// in rather than on the way out.
	Lower bool
	Upper bool
	// Unique is an array that keeps no duplicate.
	Unique bool
	// Justified is the width attribute's side, and ZeroFilled is whether the
	// name carries the zero-fill letter. Two fields because the two facts are
	// independent — see [ParameterJustification] — and because the shell that
	// publishes them writes `right_blanks` and `right_zeros` as two words for
	// one side.
	//
	// **Carrying the letter is not the same as padding with zeros**, and the
	// pair that shows it is the one where the fill stands beside a *left*
	// justification: there the pad is blanks and the value's leading zeros
	// come off instead, and the shell still names the letter. Measured on zsh
	// 5.9.2, `typeset -L5 -Z5 v=00700` is `700  ` and `${(t)v}` is
	// `scalar-left-right_zeros` (#4798).
	Justified  ParameterJustification
	ZeroFilled bool
	// Tied is one half of a scalar-and-array pair that share a value.
	Tied bool
	// Traced is the trace attribute — `typeset -t`, which one shell writes
	// back as the word `tag`.
	//
	// The letter changes nothing about the name's value and the only reader
	// is the DEBUG trap, so it is here for the same reason Unique and
	// HideValue are: it is a property of the *name* that a listing and a type
	// query both describe. It was reachable from a listing before it was
	// reachable from here — `typeset -t v=1; typeset -p v` already wrote
	// `typeset -t v=1` byte for byte — which is what said the attribute was
	// recorded and only the description could not see it (#4872).
	Traced bool
	// HideValue withholds a name's *value* from a listing — the name is
	// declared, holds what it holds and reads back exactly as it would
	// without the letter, and only a listing that would have written
	// `=value` writes the bare name instead. `-H` in the one shell that
	// spells it, which calls the attribute `hideval`.
	HideValue bool
	// Hidden hides the parameter's specialness from a *function scope*: a
	// local declaration of a name carrying it is an ordinary parameter
	// rather than the special one it is spelled like. `-h` there, and the
	// shell calls this one `hide`.
	//
	// Two letters and two attributes, which is measured rather than assumed:
	// a parameter given only `-H` describes as `hideval` and not as `hide`,
	// and one given both describes as `hide-hideval`. Recording them as one
	// bit told a script switching on the word about the wrong letter (#2042).
	Hidden bool
	// Provided is the shell's own rather than a script's: a parameter whose
	// value is produced on being read, one the shell has registered a
	// refusal for, or one a dialect has said outright is its own — see
	// [Runner.MarkShellOwnParameter], which is the third source and the only
	// one that is a statement rather than a shape. It is the closest thing
	// the core has to "this name is not a variable somebody assigned", and a
	// dialect that calls such a name special is reading this.
	Provided bool
}

// ParameterAttributes reports what a name carries, and whether the shell has
// the name at all.
//
// A name it does not have answers false, which is what lets a script's
// `${+parameters[nosuch]}` be 0 without the dialect keeping a second list of
// what exists.
func (r *Runner) ParameterAttributes(name string) (ParameterAttributes, bool) {
	if !r.ParameterIsDescribed(name) {
		return ParameterAttributes{}, false
	}
	a := ParameterAttributes{
		Kind: r.parameterKind(name),
		// Either a declaration in *some* live scope shadowed the name, or a
		// call opened it and said so — see Runner.MarkLocal. The scope stack
		// cannot answer for the second, because a produced parameter arrives
		// and leaves without one being entered.
		//
		// Every scope and not the innermost: the word describes the binding a
		// read reaches, and a caller's local is that binding for every frame
		// under it. See Runner.localDescribesTheBinding, which also records
		// why a listing is deliberately left answering something else, and
		// why a name displaced only because the other half of one of the
		// shell's own ties was declared is not one of them.
		Local: r.localDescribesTheBinding(name) || r.localMarked[name],
		// isExported rather than the table, because the table is a
		// tri-state and a name the *environment* supplied is spoken for by
		// neither entry: reading it directly reported `$PATH` as an ordinary
		// scalar, where the shell being described calls it exported.
		Exported:  r.isExported(name),
		Readonly:  r.attrHas(name, attrReadonly),
		Lower:     r.attrHas(name, attrLower),
		Upper:     r.attrHas(name, attrUpper),
		Unique:    r.attrHas(name, attrUnique),
		Traced:    r.attrHas(name, attrTraced),
		HideValue: r.attrHas(name, attrHidden),
		// A **private** binding carries both of the last two words without
		// either having been written on the declaration, and that is
		// measured rather than reasoned from. zsh 5.9.2, 2026-09-27, inside
		// a function:
		//
		//	private v=1;    ${(t)v}   scalar-local-hide-special
		//	private -i n=5; ${(t)n}   integer-local-hide-special
		//	private -a a;   ${(t)a}   array-local-hide-special
		//	private -A m;   ${(t)m}   association-local-hide-special
		//	private -x e=1; ${(t)e}   scalar-local-export-hide-special
		//	local l=1;      ${(t)l}   scalar-local     ← the control
		//
		// So the shell being modeled builds a private out of the two
		// attributes this engine already has words for: `hide`, which says a
		// local declaration of the name is an ordinary parameter, and
		// `special`, which says the name is the shell's own rather than a
		// script's. The control row is what makes the pair a statement about
		// `private` and not about every local.
		//
		// Answered here rather than by *setting* the two: writing
		// `hideInScope` would suspend producers and move the freeze — see
		// hideinscope.go, where the letter has real work behind it — for a
		// binding that needs none of it, and marking the name shell-own would
		// put it in tables the shell walks. What the word reports is a
		// description, and a description is what this function is.
		Hidden: r.attrHas(name, attrHideInScope) || r.privateHere(name),
		// The three shapes, less the names a dialect has said outright are
		// not its own — see Runner.MarkParameterNotTheShellsOwn, which is
		// the statement that overrides the shape rather than a fourth source
		// beside it.
		//
		// Asked of the *word* and not of existence, which is the whole of
		// why parameterIsProvided sits beside this: a produced name a
		// dialect has said is not its own is still a name the shell has, and
		// folding the statement into the guard below made three of them stop
		// existing.
		Provided: (r.parameterIsProvided(name) || r.shellOwnWhileSet[name]) && !r.notShellOwn[name],
	}
	a.Tied = r.tieDescribesTheBinding(name)
	if w, ok := r.fieldWidth[name]; ok {
		// A width a *value* has not taught yet is still the attribute: the
		// letter is what the name carries, and the number is what a listing
		// writes. Measured on zsh 5.9.2, `typeset -L v; print ${(t)v}` is
		// `scalar-left` from a name holding nothing at all.
		switch w.letter {
		case 0:
			// A fill that has lost its justification, which only the other
			// column can reach and which justifies nothing — see
			// interp.fieldWidth (#4841).
		case 'L':
			a.Justified = LeftJustified
		default:
			a.Justified = RightJustified
		}
		a.ZeroFilled = w.zeroFillLetter()
	}
	return a, true
}

// ParameterIsDescribed reports whether [Runner.ParameterAttributes] answers
// for a name, without building the description: the half of that function a
// caller enumerating names needs, which is what lets `${(k)parameters}` list
// the table without describing every parameter in it. ParameterAttributes
// asks this first, so the two cannot disagree.
func (r *Runner) ParameterIsDescribed(name string) bool {
	if name == "" {
		return false
	}
	declared := r.attrHas(name, attrDeclaredBare) || r.attrHas(name, attrDeclaredHoldingNothing)
	if r.removedForDescription(name) && !declared {
		// Removed, unless what removed it was a declaration hiding an outer
		// value behind a binding of its own that holds nothing — which is a
		// name the shell has, and is described (#5157).
		return false
	}
	// A name a declaration brought into being holding nothing is described
	// all the same, which is measured: on zsh 5.9.2 under `setopt
	// typesettounset`, `f() { local var; print ${(t)var}; }` is `scalar-local`
	// and `typeset top; print ${(t)top}` is `scalar`, with `${+var}` at 0 in
	// both. An `unset` of the local is not that state — `local v; unset v`
	// leaves `${(t)v}` empty — and neither is a POSIX_BUILTINS `readonly RO`,
	// which leaves no record at all (#5157).
	return declared || r.parameterExists(name) || r.parameterIsProvided(name)
}

// parameterKind is the one kind a name has, container first.
//
// The association is tested for *membership* in the two tables rather than
// through assocFor, which produces a dynamic one's value on being asked.
// Producing it here is a loop: the table a dialect builds out of these
// answers is itself a produced association, so describing it asked it to
// describe itself and the shell hung rather than failing.
func (r *Runner) parameterKind(name string) ParameterKind {
	if _, ok := r.assocsLookup(name); ok {
		return AssocParameter
	}
	if _, ok := r.assocProducersLookup(name); ok {
		return AssocParameter
	}
	if _, ok := r.arraysLookup(name); ok {
		return ArrayParameter
	}
	if _, ok := r.arrayProducersLookup(name); ok {
		return ArrayParameter
	}
	// The pipeline status is an array in both shells that name it, and it
	// reaches none of the tables above — see
	// Runner.namesTheProducedPipelineStatus.
	if r.namesTheProducedPipelineStatus(name) {
		return ArrayParameter
	}
	if _, ok := r.floatPrecision[name]; ok {
		return FloatParameter
	}
	if r.attrHas(name, attrInteger) {
		return IntegerParameter
	}
	// A produced parameter is in none of the tables above — that is what
	// makes it produced — and the fact it would need is already stated
	// beside its producer. [ProducedDeclaration] carries Integer and Float
	// because a *listing* needs the letters (#2451); the type word needs the
	// same two, and asking the tables alone answered `scalar` for every one
	// of them where zsh names the type (#2552):
	//
	//	${(t)RANDOM}         integer-special
	//	${(t)ARGC}           integer-readonly-special
	//	${(t)EPOCHREALTIME}  float-readonly-hide-hideval-special
	//
	// Last rather than first, so a name that somehow carries a real
	// attribute record keeps the answer that record gives: this adds a
	// source for a name that had none and overrides nothing.
	if d, ok := r.producedDeclaration(name); ok {
		if d.Float {
			return FloatParameter
		}
		if d.Integer {
			return IntegerParameter
		}
	}
	return ScalarParameter
}

// parameterExists reports whether anything but an attribute record puts the
// name in the shell.
//
// An attribute alone is not enough on its own — `readonly` and the case
// tables can hold a name that was never assigned — but a value, a container
// or the inherited environment is.
func (r *Runner) parameterExists(name string) bool {
	if _, ok := r.varsLookup(name); ok {
		return true
	}
	if _, ok := r.arraysLookup(name); ok {
		return true
	}
	if _, ok := r.assocsLookup(name); ok {
		return true
	}
	if _, ok := r.inheritedValue(name); ok {
		return true
	}
	return false
}

// ParameterIsNamed reports whether one name is among the ones
// [Runner.ParameterNames] yields.
//
// The same union, asked of a name. It exists for the reason
// [Runner.FunctionIsListed] does — a dialect answering `${parameters[PATH]}`
// needs to know about `PATH`, and enumerating and sorting every name in the
// shell to find out is the work SetDynamicAssocElement was added to avoid —
// and it is the more dangerous of the two, because the union is over seven
// tables and a helper that forgot one would answer *no* for a name that is
// plainly there. TestTheTwoReadingsOfParameterNamesAgree is what holds them
// together.
func (r *Runner) ParameterIsNamed(name string) bool {
	if name == "" || r.removedForDescription(name) || r.engineOwns(name) {
		return false
	}
	if _, ok := r.varsLookup(name); ok {
		return true
	}
	if _, ok := r.arraysLookup(name); ok {
		return true
	}
	if _, ok := r.assocsLookup(name); ok {
		return true
	}
	if _, ok := r.inheritedValue(name); ok {
		return true
	}
	if _, ok := r.producersLookup(name); ok {
		return true
	}
	if _, ok := r.arrayProducersLookup(name); ok {
		return true
	}
	if _, ok := r.assocProducersLookup(name); ok {
		return true
	}
	return r.namesTheProducedPipelineStatus(name)
}

// ParameterNames is every name a report on this shell's parameters covers,
// sorted.
//
// Wider than declarableNames, which is a *listing*: that one leaves out the
// produced parameters on the grounds that a value made up on each read is
// not state a listing could carry, and that is right for a listing and wrong
// here. A report on what the shell has must name what the shell has, and
// `$funcstack` is as real to the script asking as `$PATH` is.
func (r *Runner) ParameterNames() []string {
	// Laid down first, because settling a name can make one and the
	// candidates below are keyed on how many have been made.
	r.settleEveryFirstUse()
	candidates := r.parameterNameCandidates()
	out := make([]string, 0, len(candidates)+1)
	for _, c := range candidates {
		if r.removedForDescription(c.name) || r.engineOwns(c.name) {
			continue
		}
		// Six of the seven tables are a cell's slots; the seventh is what
		// the shell was born with, minus what `unset` took, and a removed
		// name has been turned away just above.
		if cell := r.cell(c.name); (cell != nil && cell.has != 0) || c.born {
			out = append(out, c.name)
		}
	}
	// And the fourth, which is one name and is the dialect's rather than a
	// table's. A union over seven tables that forgot it answered *no* for a
	// name the same shell expands (#4865).
	if name := r.pipeStatusName; r.namesTheProducedPipelineStatus(name) &&
		!r.removedForDescription(name) && !r.engineOwns(name) {
		if i, found := slices.BinarySearch(out, name); !found {
			out = slices.Insert(out, i, name)
		}
	}
	return out
}

// parameterNameCandidate is one name ParameterNames may yield, and whether
// the shell was born with it.
type parameterNameCandidate struct {
	name string
	born bool
}

// parameterNames is the sorted list ParameterNames filters, and what it was
// built from. See Runner.parameterNameCandidates.
type parameterNames struct {
	list      []parameterNameCandidate
	cellsMade uint64
	env       []string
	valid     bool
}

// parameterNameCandidates is every name that has a cell or is in what the
// shell was born with, sorted and without repeats: a superset of what
// ParameterNames yields, which that function narrows to the names that
// stand at the moment it is asked.
//
// Kept between reads, because building and sorting it was most of what a
// prompt theme paid on every `${(k)parameters}` or
// `${#parameters[(I)PREFIX_*]}` — a thousand names, a set to take out the
// repeats and a sort, to count two (#6363). Being a superset is what lets it
// be kept with nothing to maintain: an `unset`, a scope popping, a producer
// withdrawn or a name compacted out of the store only leaves a name here that
// the filter turns away, so only a name *arriving* can make it stale. A name
// arrives in the store only through cellFor, which counts it in cellsMade,
// and in the environment only by the Env field being handed a different
// slice. Both are the key.
//
// The list is never written once built, so a clone that starts from a copy
// of this runner shares it safely and makes its own the first time it adds a
// name of its own.
func (r *Runner) parameterNameCandidates() []parameterNameCandidate {
	k := &r.paramNames
	if k.valid && k.cellsMade == r.cellsMade && sameSlice(k.env, r.Env) {
		return k.list
	}
	born := map[string]bool{}
	for _, kv := range r.Env {
		if name, _, ok := strings.Cut(kv, "="); ok && name != "" {
			born[name] = true
		}
	}
	list := make([]parameterNameCandidate, 0, len(r.cellSlab)+len(born))
	for i := range r.cellSlab {
		name := r.cellSlab[i].name
		if name == "" {
			continue
		}
		list = append(list, parameterNameCandidate{name: name, born: born[name]})
		delete(born, name)
	}
	for name := range born {
		list = append(list, parameterNameCandidate{name: name, born: true})
	}
	slices.SortFunc(list, func(a, b parameterNameCandidate) int { return strings.Compare(a.name, b.name) })
	*k = parameterNames{list: list, cellsMade: r.cellsMade, env: r.Env, valid: true}
	return list
}

// parameterIsProvided is the *shape*: a name whose value is produced on being
// read, one the shell has registered a refusal for, one a dialect has said
// outright is its own, or one a `private` opened.
//
// Split out from [ParameterAttributes.Provided] because the two questions it
// used to answer at once came apart. It says whether the shell **has** the
// name, which is what the guard at the end of ParameterAttributes asks; the
// field says whether the name is the shell's **own**, which a dialect renders
// as `special` and which [Runner.MarkParameterNotTheShellsOwn] can take back.
// Folding the second into the first made three produced names report as
// absent.
// **A producer with a presence predicate is asked it**, which is what makes
// a name that is registered and not yet there report as absent rather than
// as an empty scalar. Measured 2026-09-27: `${(t)ZSH_SCRIPT}` in zsh 5.9.2
// under `-c` is nothing at all and `${+ZSH_SCRIPT}` is 0, where a registered
// producer alone answered `scalar` here — so a script asking
// `${ZSH_SCRIPT-nope}` off a script file would have got the empty string
// from a name the reference does not have.
func (r *Runner) parameterIsProvided(name string) bool {
	if r.DynamicParameter(name) {
		return r.dynamicParameterIsThere(name)
	}
	return r.AbsentParameter(name) || r.shellOwnParameter(name) || r.privateHere(name)
}
