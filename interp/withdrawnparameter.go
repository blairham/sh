// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// A **withdrawn parameter** is one this shell has and a dialect's module
// selection has taken out of the tables. The name reads as an ordinary unset
// one: no value, no count, not set, and assignable.
//
// It is the parameter half of what [Runner.SetBuiltinWithdrawn] does for a
// builtin, and the two seams differ in the one way the shell they model does.
// A withdrawn builtin *refuses* — `command not found` is what zsh says — so
// keeping the name out of the lookup is enough. A withdrawn parameter says
// nothing at all. Measured against zsh 5.9.2, 2026-09-10, with `zmodload
// zsh/parameter; zmodload -F zsh/parameter -p:functions` and one function
// defined:
//
//	${#functions}         0
//	${+functions}         0
//	${functions[f]}       (empty)
//	${(k)functions}       (empty)
//	status                0 throughout
//
// So [Runner.SetAbsentParameter] is the wrong seam and not merely an inexact
// one: that one refuses by name, which is right for a parameter this shell
// has *not got* and would be a diagnostic where the shell being modeled is
// silent. The difference is which question the shell is answering — "I never
// had this" against "you asked me to put it down".
//
// **Readonly and hidden come off with it**, which is measured rather than
// tidied. `zmodload -F zsh/parameter -p:parameters; parameters=(a b)` assigns
// in real zsh and prints `a b`; ours answered `read-only variable:
// parameters`, because the produced table is marked readonly so that a write
// cannot shadow its own producer. With the producer gone there is nothing to
// shadow, and the mark would make an ordinary name refuse an ordinary
// assignment.
//
// The producers are kept rather than discarded, because the selection moves
// in both directions — `+p:functions` and a plain `zmodload` of the module
// each put it back — and a dialect that had to re-register would need a
// second table of feature names to producers, which is the first thing to
// drift from the registrations it copies. That is the same reasoning the
// builtin half records, and it is the reason this is one record per name
// rather than a set of names.
//
// The state is per-Runner and is cloned into a subshell with the tables it
// was taken out of, so a selection made inside `( … )` is the subshell's.

// withdrawnParameter is everything a withdrawal took out of the tables, so
// that putting the name back needs nothing to have been remembered elsewhere.
//
// A nil function means the name was not in that table, which needs no flag
// beside it because nothing registers a nil producer. The two reason strings
// do need one: an absent parameter's sentence may legitimately be empty.
type withdrawnParameter struct {
	scalar      func(*Runner) string
	array       func(*Runner) []string
	assoc       func(*Runner) AssocArray
	element     func(*Runner, string) (string, bool)
	writeScalar func(*Runner, string)
	writeArray  func(*Runner, []string)
	writeAssoc  func(*Runner, string, string, bool)

	absent      string
	wasAbsent   bool
	elemsReason string
	hadElems    bool

	readonly bool
	hidden   bool
}

// SetParameterWithdrawn takes a name out of the parameter tables, or puts it
// back. What was in them is kept either way.
func (r *Runner) SetParameterWithdrawn(name string, withdrawn bool) {
	if withdrawn == r.ParameterWithdrawn(name) {
		return
	}
	if !withdrawn {
		r.restoreParameter(name)
		return
	}
	// A producer a hidden local is standing over is not in the tables: the
	// scope took it out and will put it back when it ends. Withdrawing
	// without it captured nothing and left the scope to restore the module's
	// parameter after the module had given it up — measured on zsh 5.9.2,
	// `f(){ local EPOCHSECONDS=5; zmodload -F zsh/datetime -p:EPOCHSECONDS }`
	// leaves the name unset once f returns, and `+p:EPOCHSECONDS` brings it
	// back; here it stayed produced, and the `+p` then refused it as taken.
	// The same happens to a first load inside such a function (#5158). So the
	// withdrawal takes the producer from wherever it is.
	for _, sc := range r.scopes {
		r.resumeProducer(sc, name)
	}
	// And the freeze, for the same reason: a local standing over the name
	// has set the readonly mark aside to put back when it ends, so the
	// *global's* mark is the one the outermost such scope saved rather than
	// the one in the table now. Measured on zsh 5.9.2 with `zsh/datetime`
	// loaded, `g(){ local EPOCHSECONDS=x; zmodload -u zsh/datetime }; g;
	// EPOCHSECONDS=(a b)` assigns the array at 0; here the scope froze the
	// name again on its way out and the assignment was refused (#5158).
	//
	// The value-hiding mark is set aside the same way, with the other
	// attributes a declaration displaces, and goes the same way: without
	// it the name came back from the call as an ordinary array that still
	// listed as `array-hideval`.
	frozen, hidden := r.attrHas(name, attrReadonly), r.attrHas(name, attrHidden)
	for _, sc := range r.scopes {
		if was, ok := sc.boolRecord(recSavedReadonly, name); ok {
			frozen = was
			sc.putRecord(recSavedReadonly, name, false)
			break
		}
	}
	for _, sc := range r.scopes {
		if was, ok := sc.savedAttributes(name); ok {
			hidden = was.hidden
			was.hidden = false
			sc.saveAttributes(name, was)
			break
		}
	}
	w := withdrawnParameter{
		scalar:      r.producersAt(name),
		array:       r.arrayProducersAt(name),
		assoc:       r.assocProducersAt(name),
		element:     r.dynamicAssocElements[name],
		writeScalar: r.dynamicWriters[name],
		writeArray:  r.dynamicArrayWriters[name],
		writeAssoc:  r.dynamicAssocWriters[name],
		readonly:    frozen,
		hidden:      hidden,
	}
	w.absent, w.wasAbsent = r.absentParams[name]
	w.elemsReason, w.hadElems = r.absentElements[name]
	r.producersDel(name)
	r.arrayProducersDel(name)
	r.assocProducersDel(name)
	delete(r.dynamicAssocElements, name)
	delete(r.dynamicWriters, name)
	delete(r.dynamicArrayWriters, name)
	delete(r.dynamicAssocWriters, name)
	delete(r.absentParams, name)
	delete(r.absentElements, name)
	r.attrClear(name, attrReadonly)
	r.attrClear(name, attrHidden)
	if r.withdrawnParams == nil {
		r.withdrawnParams = map[string]withdrawnParameter{}
	}
	r.withdrawnParams[name] = w
}

// restoreParameter puts a withdrawn name back into every table it came out of.
func (r *Runner) restoreParameter(name string) {
	w := r.withdrawnParams[name]
	if w.scalar != nil {
		r.producersPut(name, w.scalar)
	}
	if w.array != nil {
		r.arrayProducersPut(name, w.array)
	}
	if w.assoc != nil {
		r.assocProducersPut(name, w.assoc)
	}
	if w.element != nil {
		putBack(&r.dynamicAssocElements, name, w.element)
	}
	if w.writeScalar != nil {
		putBack(&r.dynamicWriters, name, w.writeScalar)
	}
	if w.writeArray != nil {
		putBack(&r.dynamicArrayWriters, name, w.writeArray)
	}
	if w.writeAssoc != nil {
		putBack(&r.dynamicAssocWriters, name, w.writeAssoc)
	}
	if w.wasAbsent {
		r.SetAbsentParameter(name, w.absent)
	}
	if w.hadElems {
		r.SetAbsentElements(name, w.elemsReason)
	}
	if w.readonly {
		r.MarkReadonly(name)
	}
	if w.hidden {
		r.MarkHidden(name)
	}
	delete(r.withdrawnParams, name)
}

// putBack restores one table entry, allocating the table if the withdrawal
// emptied it.
//
// Whether the name was in the table is the caller's test and deliberately not
// this one's: a function value read out of a nil map is a *typed* nil, and
// `any(v) == nil` is false for one — an interface holding a nil function is
// not a nil interface. Putting that back registers a producer nothing can
// call, which is a nil dereference at the first read rather than at the
// restore, and was exactly the shape this seam produced before the checks
// moved to the caller.
func putBack[V any](table *map[string]V, name string, value V) { //nolint:gocritic // makes the map when nil
	if *table == nil {
		*table = map[string]V{}
	}
	(*table)[name] = value
}

// ParameterWithdrawn reports whether a name has been taken out of the tables.
//
// A dialect's module loader asks it beside [Runner.DynamicParameter], which
// answers about the *live* tables on purpose: `${(t)functions}` on a withdrawn
// name must say what it says for any other unset name, and the loader's
// question — does this shell have the feature — is a different one. The same
// split the builtin half makes, where [Runner.KnownBuiltin] goes on saying yes
// for a name that is not currently in the lookup.
func (r *Runner) ParameterWithdrawn(name string) bool {
	_, ok := r.withdrawnParams[name]
	return ok
}

// WithdrawnParameterTaken reports whether a withdrawn name has since been
// given a value of the script's, so that putting the producer back would
// stand it over a parameter that already exists.
//
// [Runner.SetParameterWithdrawn] restores unconditionally on purpose, and
// this is the other half of that decision rather than a softening of it:
// whether a restore is *allowed* is the module loader's question, because
// only the loader knows what a module is and how its shell words the refusal.
// This answers the one part of it that is this package's — is the name free —
// and the set-ness is [Runner.parameterIsSet], the same call `${name+word}`
// makes, so a name holding the empty string counts as taken exactly as it
// does everywhere else.
//
// False for a name that was never withdrawn, which is not the same question:
// a producer that is still in the tables is not being put back.
func (r *Runner) WithdrawnParameterTaken(name string) bool {
	if !r.ParameterWithdrawn(name) {
		return false
	}
	set, err := r.parameterIsSet(name)
	return err == nil && set
}
